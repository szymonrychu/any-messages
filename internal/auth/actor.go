package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/kagent"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/scope"
)

// AgentAudience is the audience a kagent actorJwt must carry for any-messages.
const AgentAudience = "any-messages"

// AgentResolver resolves the actorJwt of a kagent session (kagent.IdentityResolver).
type AgentResolver interface {
	Resolve(ctx context.Context, token string) (kagent.Identity, error)
}

// actorSubjectPrefix starts the subject of every actorJwt (actor/<namespace>/<name>).
const globalProject = "global"

const actorSubjectPrefix = "actor/"

// isActorToken reports whether a bearer token claims to be a kagent session's
// actorJwt. The claim only routes the token; nothing else is read from it.
func isActorToken(tok string) bool {
	var c jwt.MapClaims
	if _, _, err := jwt.NewParser().ParseUnverified(tok, &c); err != nil {
		return false
	}
	sub, _ := c["sub"].(string)
	return strings.HasPrefix(sub, actorSubjectPrefix)
}

// bearer is the bearer token of r, "" when there is none.
func bearer(r *http.Request) string {
	scheme, raw, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return raw
}

// Actors authenticates kagent sessions by their actorJwt on the in-cluster
// agents listener, and nothing else: a token that is not an actor token is
// refused there.
type Actors struct {
	Resolver AgentResolver
	Tenancy  config.Tenancy
	Live     *config.Live
	Scope    scope.Source
}

func (a Actors) tenancy() config.Tenancy {
	if a.Live != nil {
		return a.Live.Load()
	}
	return a.Tenancy
}

// Authenticate is an api.Authenticator. The principal is named
// "<namespace>/<agent>", carries the session (member id "session:<id>"), no
// groups and so the member role only, in the agent's tenant (AgentTenant); an
// agent mapped to a list of grants is in the tenant of its session's project,
// which a grant must name, with the reader role for a read grant.
func (a Actors) Authenticate(r *http.Request) (messages.Principal, error) {
	raw := bearer(r)
	if raw == "" {
		return messages.Principal{}, unauthenticated("missing token")
	}
	if !isActorToken(raw) {
		return messages.Principal{}, unauthenticated("only kagent session tokens are accepted here")
	}
	id, err := a.Resolver.Resolve(r.Context(), raw)
	switch {
	case errors.Is(err, kagent.ErrUnknownAgent):
		return messages.Principal{}, unauthenticated("unknown session")
	case err != nil || id.Session == "":
		return messages.Principal{}, messages.Refused(messages.ErrUnavailable, "the identity of the agent cannot be checked")
	}
	agent := id.Namespace + "/" + id.Name
	p := messages.Principal{Subject: "session:" + id.Session, Name: agent, Session: id.Session, Groups: []string{}}
	t := a.tenancy()
	entry, mapped := t.Agents[agent]
	switch {
	case len(entry.Grants) > 0:
		p.TenantID, p.ReadOnly, err = a.bound(r.Context(), t, agent, id, entry.Grants)
	case a.Live != nil && !mapped:
		p.TenantID, err = a.unpinned(r.Context(), t, agent, id)
	default:
		p.TenantID, err = AgentTenant(t, agent)
	}
	if err != nil {
		return messages.Principal{}, err
	}
	return p, nil
}

func (a Actors) sessionProject(ctx context.Context, agent string, id kagent.Identity) (string, error) {
	if a.Scope == nil {
		return "", messages.Refused(messages.ErrUnavailable, "the project of the session cannot be checked")
	}
	project, err := a.Scope.Project(ctx, id.Session, id.ExpiresAt)
	switch {
	case errors.Is(err, scope.ErrUnknownSession):
		return "", messages.Refused(messages.ErrForbidden, fmt.Sprintf("session of agent %s is not bound to a project", agent))
	case err != nil:
		return "", messages.Refused(messages.ErrUnavailable, "the project of the session cannot be checked")
	}
	return project, nil
}

func (a Actors) bound(ctx context.Context, t config.Tenancy, agent string, id kagent.Identity, grants []config.AgentGrant) (messages.TenantID, bool, error) {
	project, err := a.sessionProject(ctx, agent, id)
	if err != nil {
		return "", false, err
	}
	if project == globalProject {
		project = t.DefaultTenant
	}
	i := slices.IndexFunc(grants, func(g config.AgentGrant) bool { return g.Tenant == project })
	if i < 0 || !declared(t, project) {
		return "", false, messages.Refused(messages.ErrForbidden, fmt.Sprintf("agent %s has no grant in project %s", agent, project))
	}
	return messages.TenantID(project), grants[i].Role == "read", nil
}

func (a Actors) unpinned(ctx context.Context, t config.Tenancy, agent string, id kagent.Identity) (messages.TenantID, error) {
	project, err := a.sessionProject(ctx, agent, id)
	if err != nil {
		return "", err
	}
	if !declared(t, project) {
		return "", messages.Refused(messages.ErrForbidden, fmt.Sprintf("project %s of the session of agent %s is not a live tenant", project, agent))
	}
	return messages.TenantID(project), nil
}
