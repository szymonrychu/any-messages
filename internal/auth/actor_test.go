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
