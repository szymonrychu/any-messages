package auth_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/szymonrychu/any-messages/internal/auth"
	"github.com/szymonrychu/any-messages/internal/auth/authtest"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/kagent"
	"github.com/szymonrychu/any-messages/internal/messages"
)

type fakeResolver map[string]kagent.Identity

func (f fakeResolver) Resolve(_ context.Context, token string) (kagent.Identity, error) {
	if id, ok := f[token]; ok {
		return id, nil
	}
	return kagent.Identity{}, kagent.ErrUnknownAgent
}

func TestActorTokensOnlyOnTheAgentsListener(t *testing.T) {
	iss := authtest.New(t)
	tenancy := config.Tenancy{DefaultTenant: "default"}
	actor := iss.Token(t, map[string]any{"sub": "actor/agents/implementor", "aud": []any{"any-messages", "kagent-agent-info"}})
	req := func() *http.Request {
		r, _ := http.NewRequest("POST", "http://any-messages/mcp", nil)
		r.Header.Set("Authorization", "Bearer "+actor)
		return r
	}

	public := newVerifier(t, iss, config.Claims{}, tenancy, same)
	if _, err := public.Authenticate(req()); !errors.Is(err, messages.ErrUnauthenticated) {
		t.Fatalf("public listener: err = %v, want unauthenticated", err)
	}

	agents := auth.Actors{Resolver: fakeResolver{actor: {Namespace: "agents", Name: "implementor", Session: "s1"}}, Tenancy: tenancy}
	p, err := agents.Authenticate(req())
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "agents/implementor" || p.MemberID() != "session:s1" || p.TenantID != "default" {
		t.Fatalf("principal = %+v", p)
	}
	var a messages.Access
	if !a.Allows(p, messages.RoleMember) || a.Allows(p, messages.RoleAdmin) {
		t.Fatalf("principal %+v must be a member and not an admin", p)
	}
}

func TestUnpinnedAgentLandsInTheLiveTenantOfItsSession(t *testing.T) {
	iss := authtest.New(t)
	tok := iss.Token(t, map[string]any{"sub": "actor/agents/free", "aud": []any{"any-messages"}})
	live := config.NewLive(config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{{Name: "default", Groups: []string{"g"}}, {Name: "b", Groups: []string{"g"}}}})
	scopes := fakeScope{"s1": "b"}
	actors := auth.Actors{
		Resolver: fakeResolver{tok: {Namespace: "agents", Name: "free", Session: "s1"}},
		Live:     live,
		Scope:    scopes,
	}
	req := func() *http.Request {
		r, _ := http.NewRequest("POST", "http://any-messages/mcp", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		return r
	}
	p, err := actors.Authenticate(req())
	if err != nil || p.TenantID != "b" || p.ReadOnly {
		t.Fatalf("principal = %+v, err = %v", p, err)
	}

	scopes["s1"] = "default"
	if p, err = actors.Authenticate(req()); err != nil || p.TenantID != "default" {
		t.Fatalf("a changed scope answer must move the next session: %+v, %v", p, err)
	}

	scopes["s1"] = "gone"
	if _, err = actors.Authenticate(req()); !errors.Is(err, messages.ErrForbidden) {
		t.Fatalf("a project that is not live: err = %v, want forbidden", err)
	}

	scopes["s1"] = "b"
	live.Store(config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{{Name: "default", Groups: []string{"g"}}}})
	if _, err = actors.Authenticate(req()); !errors.Is(err, messages.ErrForbidden) {
		t.Fatalf("a removed tenant: err = %v, want forbidden", err)
	}

	actors.Scope = nil
	if _, err = actors.Authenticate(req()); !errors.Is(err, messages.ErrUnavailable) {
		t.Fatalf("without a scope client: err = %v, want unavailable", err)
	}
}

func TestPinnedAgentIsNotResolvedBySessionWithTheFeedOn(t *testing.T) {
	iss := authtest.New(t)
	tok := iss.Token(t, map[string]any{"sub": "actor/agents/pinned", "aud": []any{"any-messages"}})
	live := config.NewLive(config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{{Name: "default", Groups: []string{"g"}}, {Name: "b", Groups: []string{"g"}}},
		Agents: map[string]config.AgentTenants{"agents/pinned": {Tenant: "default"}}})
	actors := auth.Actors{Resolver: fakeResolver{tok: {Namespace: "agents", Name: "pinned", Session: "s1"}}, Live: live, Scope: fakeScope{"s1": "b"}}
	r, _ := http.NewRequest("POST", "http://any-messages/mcp", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	p, err := actors.Authenticate(r)
	if err != nil || p.TenantID != "default" {
		t.Fatalf("a pinned agent stays in its tenant: %+v, %v", p, err)
	}
}

func TestGlobalBoundSessionActsInTheDefaultTenant(t *testing.T) {
	iss := authtest.New(t)
	tok := iss.Token(t, map[string]any{"sub": "actor/kagent/dreamer", "aud": []any{"any-messages"}})
	authn := func(grants []config.AgentGrant) (messages.Principal, error) {
		live := config.NewLive(config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{{Name: "default", Groups: []string{"g"}}, {Name: "b", Groups: []string{"g"}}},
			Agents: map[string]config.AgentTenants{"kagent/dreamer": {Grants: grants}}})
		actors := auth.Actors{Resolver: fakeResolver{tok: {Namespace: "kagent", Name: "dreamer", Session: "s1"}}, Live: live, Scope: fakeScope{"s1": "global"}}
		r, _ := http.NewRequest("POST", "http://any-messages/mcp", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		return actors.Authenticate(r)
	}
	p, err := authn([]config.AgentGrant{{Tenant: "default", Role: "write"}})
	if err != nil || p.TenantID != "default" {
		t.Fatalf("a global-bound session with a default grant lands in default: %+v, %v", p, err)
	}
	if _, err := authn([]config.AgentGrant{{Tenant: "b", Role: "write"}}); !errors.Is(err, messages.ErrForbidden) {
		t.Fatalf("a global-bound agent without a default grant is refused: %v", err)
	}
}
