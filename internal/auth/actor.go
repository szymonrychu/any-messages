package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v5"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/kagent"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// AgentAudience is the audience a kagent actorJwt must carry for any-messages.
const AgentAudience = "any-messages"

// AgentResolver resolves the actorJwt of a kagent session (kagent.IdentityResolver).
type AgentResolver interface {
	Resolve(ctx context.Context, token string) (kagent.Identity, error)
}

// actorSubjectPrefix starts the subject of every actorJwt (actor/<namespace>/<name>).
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
}

// Authenticate is an api.Authenticator. The principal is named
// "<namespace>/<agent>", carries the session (member id "session:<id>"), no
// groups and so the member role only, in the agent's tenant (AgentTenant).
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
	tenant, err := AgentTenant(a.Tenancy, agent)
	if err != nil {
		return messages.Principal{}, err
	}
	return messages.Principal{Subject: "session:" + id.Session, Name: agent, Session: id.Session, TenantID: tenant, Groups: []string{}}, nil
}
