package auth_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/auth"
	"github.com/szymonrychu/any-messages/internal/auth/authtest"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/scope"
)

func same(p messages.Principal) messages.Principal { return p }

func newVerifier(t *testing.T, iss *authtest.Issuer, c config.Claims, ten config.Tenancy, resolve func(messages.Principal) messages.Principal, opts ...auth.Option) *auth.Verifier {
	t.Helper()
	v, err := auth.New(context.Background(), config.Auth{OIDC: config.OIDC{Issuer: iss.URL, Audience: authtest.Audience}, Claims: c}, ten, resolve, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func authenticate(v *auth.Verifier, header, tenant string) (messages.Principal, error) {
	r, _ := http.NewRequest("GET", "http://example.com/", nil)
	if header != "" {
		r.Header.Set("Authorization", header)
	}
	if tenant != "" {
		r.Header.Set(messages.TenantHeader, tenant)
	}
	return v.Authenticate(r)
}

// unsigned builds a compact JWT with header alg and, for HS256, an HMAC keyed
// with key; for "none" the signature is empty.
func unsigned(t *testing.T, alg string, key []byte, claims map[string]any) string {
	t.Helper()
	enc := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	in := enc(map[string]string{"alg": alg, "kid": "k1"}) + "." + enc(claims)
	if alg == "none" {
		return in + "."
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(in))
	return in + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func TestValidTokenMapsSubjectAndGroups(t *testing.T) {
	iss := authtest.New(t)
	v := newVerifier(t, iss, config.Claims{Groups: "realm_access.roles", GroupsPrefix: "/", GroupsMap: map[string]string{"idp-editors": "writers"}},
		config.Tenancy{DefaultTenant: "default"}, same)
	tok := iss.Token(t, map[string]any{"realm_access": map[string]any{"roles": []any{"/idp-editors", "readers", "*", ""}}})
	for _, scheme := range []string{"Bearer ", "bearer "} {
		p, err := authenticate(v, scheme+tok, "")
		if err != nil {
			t.Fatal(err)
		}
		if p.Subject != "alice" || p.TenantID != "default" || !slices.Equal(p.Groups, []string{"writers", "readers"}) || p.Admin || p.AllGroups {
			t.Fatalf("principal = %+v", p)
		}
	}
}

func TestRejectsExpiredWrongAudienceWrongIssuer(t *testing.T) {
	iss, other := authtest.New(t), authtest.New(t)
	v := newVerifier(t, iss, config.Claims{}, config.Tenancy{DefaultTenant: "default"}, same)
	now := time.Now()
	full := map[string]any{"iss": iss.URL, "aud": authtest.Audience, "sub": "alice", "exp": now.Add(time.Hour).Unix()}
	for _, tc := range []struct {
		name, header, reason string
	}{
		{"no token", "", "missing token"},
		{"basic auth", "Basic YTpi", "missing token"},
		{"not a jwt", "Bearer abc", "malformed token"},
		{"claims not json", "Bearer " + iss.Sign("not json"), "malformed token"},
		{"expired beyond skew", "Bearer " + iss.Token(t, map[string]any{"exp": now.Add(-time.Minute).Unix()}), "expired"},
		{"no exp", "Bearer " + iss.Token(t, map[string]any{"exp": nil}), "expired"},
		{"not yet valid", "Bearer " + iss.Token(t, map[string]any{"nbf": now.Add(time.Hour).Unix()}), "not yet valid"},
		{"wrong audience", "Bearer " + iss.Token(t, map[string]any{"aud": "someone-else"}), "bad audience"},
		{"wrong issuer", "Bearer " + iss.Token(t, map[string]any{"iss": "https://idp.example.com"}), "bad issuer"},
		{"foreign signing key", "Bearer " + other.Token(t, map[string]any{"iss": iss.URL}), "bad signature"},
		{"alg none", "Bearer " + unsigned(t, "none", nil, full), "unsupported algorithm"},
		{"alg HS256", "Bearer " + unsigned(t, "HS256", []byte("k1"), full), "unsupported algorithm"},
		{"no sub", "Bearer " + iss.Token(t, map[string]any{"sub": nil}), "missing subject"},
		{"ID token typ", "Bearer " + iss.Token(t, map[string]any{"typ": "ID"}), "not an access token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := authenticate(v, tc.header, "")
			var ue *messages.Unauthenticated
			if !errors.Is(err, messages.ErrUnauthenticated) || !errors.As(err, &ue) || ue.Reason != tc.reason {
				t.Fatalf("err = %v, want unauthenticated %q", err, tc.reason)
			}
			for _, leak := range []string{"someone-else", "idp.example.com", "alice", iss.URL} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("err %q carries the token or claim value %q", err, leak)
				}
			}
		})
	}
}

func TestTenantSelection(t *testing.T) {
	iss := authtest.New(t)
	claims := config.Claims{Groups: "groups", GroupsMap: map[string]string{"idp-acme": "acme-users"}}
	multi := newVerifier(t, iss, claims, config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{
		{Name: "acme", Groups: []string{"acme-users", "acme-admins"}},
		{Name: "beta", Groups: []string{"beta-users"}},
	}}, same)
	withDefault := newVerifier(t, iss, claims, config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{
		{Name: "default", Groups: []string{"acme-users"}},
		{Name: "p1", Groups: []string{"acme-users"}},
	}}, same)
	single := newVerifier(t, iss, claims, config.Tenancy{DefaultTenant: "default"}, same)
	for _, tc := range []struct {
		name    string
		v       *auth.Verifier
		groups  []any
		header  string
		tenant  messages.TenantID // empty: messages.ErrForbidden
		granted []messages.TenantID
	}{
		{name: "one grant", v: multi, groups: []any{"idp-acme"}, tenant: "acme", granted: []messages.TenantID{"acme"}},
		{name: "several with header", v: multi, groups: []any{"acme-admins", "beta-users"}, header: "beta", tenant: "beta", granted: []messages.TenantID{"acme", "beta"}},
		{name: "several without header", v: multi, groups: []any{"acme-admins", "beta-users"}, granted: []messages.TenantID{"acme", "beta"}},
		{name: "several without header lands in default tenant", v: withDefault, groups: []any{"acme-users"}, tenant: "default", granted: []messages.TenantID{"default", "p1"}},
		{name: "header not granted", v: multi, groups: []any{"acme-users"}, header: "beta", granted: []messages.TenantID{"acme"}},
		{name: "no grant", v: multi, groups: []any{"others"}},
		{name: "no tenants config", v: single, groups: []any{"beta-users"}, header: "beta", tenant: "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := authenticate(tc.v, "Bearer "+iss.Token(t, map[string]any{"groups": tc.groups}), tc.header)
			if tc.tenant == "" {
				if !errors.Is(err, messages.ErrForbidden) {
					t.Fatalf("err = %v, want ErrForbidden", err)
				}
			} else if err != nil || p.TenantID != tc.tenant {
				t.Fatalf("principal = %+v, %v; want tenant %q", p, err, tc.tenant)
			}
			mapped := tc.v.MapClaims(map[string]any{"groups": tc.groups}, "alice")
			if got := tc.v.Tenants(mapped.Groups); !slices.Equal(got, tc.granted) {
				t.Fatalf("Tenants = %v, want %v", got, tc.granted)
			}
		})
	}
}

func TestResolveSetsAdmin(t *testing.T) {
	iss := authtest.New(t)
	resolve := func(p messages.Principal) messages.Principal { p.Admin = slices.Contains(p.Groups, "admins"); return p }
	v := newVerifier(t, iss, config.Claims{Groups: "groups"}, config.Tenancy{DefaultTenant: "default"}, resolve)
	for groups, admin := range map[string]bool{"admins": true, "readers": false} {
		p, err := authenticate(v, "Bearer "+iss.Token(t, map[string]any{"groups": groups}), "")
		if err != nil || p.Admin != admin {
			t.Fatalf("groups %q: principal = %+v, %v; want admin %v", groups, p, err, admin)
		}
	}
}

// clock is a settable test clock.
type clock struct{ t atomic.Int64 }

func (c *clock) now() time.Time { return time.Unix(0, c.t.Load()) }

// countKeys counts the requests that are not discovery (the JWKS fetches) and
// fails them while fail is set (a 503 or, with netErr, a network error).
type countKeys struct {
	n      atomic.Int32
	fail   atomic.Bool
	netErr bool
}

func (c *countKeys) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/.well-known/openid-configuration") {
		return http.DefaultTransport.RoundTrip(r)
	}
	c.n.Add(1)
	switch {
	case !c.fail.Load():
		return http.DefaultTransport.RoundTrip(r)
	case c.netErr:
		return nil, errors.New("connection refused")
	default:
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable",
			Header: http.Header{}, Body: http.NoBody, Request: r}, nil
	}
}

// floored builds a verifier for iss on a test clock with a counting key
// transport, and a call that authenticates one token.
func floored(t *testing.T, iss *authtest.Issuer, keys *countKeys) (*clock, func(string) error) {
	t.Helper()
	c := &clock{}
	c.t.Store(time.Now().UnixNano())
	v := newVerifier(t, iss, config.Claims{}, config.Tenancy{DefaultTenant: "default"}, same, auth.WithClock(c.now), auth.WithTransport(keys))
	return c, func(tok string) error {
		_, err := authenticate(v, "Bearer "+tok, "")
		return err
	}
}

// eventually retries f for up to 2s until it returns nil. go-oidc clears its
// in-flight key fetch only after waking the waiters, so a call right after a
// fetch can briefly share the finished fetch instead of starting one.
func eventually(f func() error) (err error) {
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if err = f(); err == nil || time.Now().After(deadline) {
			return err
		}
	}
}

func TestJWKSRefetchFloor(t *testing.T) {
	t.Run("rotation picked up once the floor passes", func(t *testing.T) {
		iss, keys := authtest.New(t), &countKeys{}
		c, call := floored(t, iss, keys)
		if err := call(iss.Token(t, nil)); err != nil {
			t.Fatal(err)
		}
		iss.Rotate(t)
		rotated := iss.Token(t, nil)
		if err := call(rotated); !errors.Is(err, messages.ErrUnauthenticated) {
			t.Fatalf("new kid within the floor: err = %v, want unauthenticated", err)
		}
		c.t.Add(int64(auth.KeyRefetchFloor))
		if err := eventually(func() error { return call(rotated) }); err != nil {
			t.Fatalf("new kid once the floor passed: %v", err)
		}
		if n := keys.n.Load(); n != 2 {
			t.Fatalf("key set fetched %d times, want 2", n)
		}
	})
	t.Run("forged signatures refetch once per floor", func(t *testing.T) {
		iss, other, keys := authtest.New(t), authtest.New(t), &countKeys{}
		_, call := floored(t, iss, keys)
		if err := call(iss.Token(t, nil)); err != nil {
			t.Fatal(err)
		}
		forged := other.Token(t, map[string]any{"iss": iss.URL})
		for range 5 {
			if err := call(forged); !errors.Is(err, messages.ErrUnauthenticated) {
				t.Fatalf("forged token: err = %v, want unauthenticated", err)
			}
		}
		if n := keys.n.Load(); n != 1 {
			t.Fatalf("key set fetched %d times within the floor, want 1", n)
		}
	})
	for name, netErr := range map[string]bool{"5xx": false, "network error": true} {
		t.Run("failed fetch floored on "+name, func(t *testing.T) {
			iss, keys := authtest.New(t), &countKeys{netErr: netErr}
			keys.fail.Store(true)
			c, call := floored(t, iss, keys)
			for range 5 {
				if err := call(iss.Token(t, nil)); !errors.Is(err, messages.ErrUnauthenticated) {
					t.Fatalf("issuer down: err = %v, want unauthenticated", err)
				}
			}
			if n := keys.n.Load(); n != 1 {
				t.Fatalf("down issuer asked %d times within the floor, want 1", n)
			}
			keys.fail.Store(false)
			c.t.Add(int64(auth.KeyRefetchFloor))
			if err := eventually(func() error { return call(iss.Token(t, nil)) }); err != nil {
				t.Fatalf("issuer back after the floor: %v", err)
			}
		})
	}
}

// agentVerifier builds a verifier whose auth.agent_clients lists the given map.
func agentVerifier(t *testing.T, iss *authtest.Issuer, clients map[string]string, ten config.Tenancy, resolve func(messages.Principal) messages.Principal) *auth.Verifier {
	t.Helper()
	v, err := auth.New(context.Background(), config.Auth{
		OIDC:         config.OIDC{Issuer: iss.URL, Audience: authtest.Audience},
		Claims:       config.Claims{Groups: "groups"},
		AgentClients: clients,
	}, ten, resolve)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func withAgent(t *testing.T, v *auth.Verifier, tok string, agent []string, tenant string) (messages.Principal, error) {
	t.Helper()
	r, _ := http.NewRequest("GET", "http://example.com/", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	for _, a := range agent {
		r.Header.Add(messages.AgentHeader, a)
	}
	if tenant != "" {
		r.Header.Set(messages.TenantHeader, tenant)
	}
	return v.Authenticate(r)
}

var listed = map[string]string{"agent-proxy": "agents"}

func TestAgentHeader(t *testing.T) {
	iss := authtest.New(t)
	tests := []struct {
		name      string
		clients   map[string]string
		claims    map[string]any
		header    []string
		wantAgent string
		wantName  string
	}{
		{"listed azp", listed, map[string]any{"azp": "agent-proxy"}, []string{"implementor"}, "implementor", "agents"},
		{"listed azp, digits and hyphens", listed, map[string]any{"azp": "agent-proxy"}, []string{"a1-b2"}, "a1-b2", "agents"},
		{"unlisted azp", listed, map[string]any{"azp": "other"}, []string{"implementor"}, "", "alice"},
		{"azp missing", listed, map[string]any{}, []string{"implementor"}, "", "alice"},
		{"azp not a string", listed, map[string]any{"azp": []any{"agent-proxy"}}, []string{"implementor"}, "", "alice"},
		{"empty map", map[string]string{}, map[string]any{"azp": "agent-proxy"}, []string{"implementor"}, "", "alice"},
		{"nil map", nil, map[string]any{"azp": "agent-proxy"}, []string{"implementor"}, "", "alice"},
		{"space and capital", listed, map[string]any{"azp": "agent-proxy"}, []string{"Bad Name"}, "", "agents"},
		{"capital", listed, map[string]any{"azp": "agent-proxy"}, []string{"Implementor"}, "", "agents"},
		{"leading hyphen", listed, map[string]any{"azp": "agent-proxy"}, []string{"-x"}, "", "agents"},
		{"64 characters", listed, map[string]any{"azp": "agent-proxy"}, []string{strings.Repeat("a", 64)}, "", "agents"},
		{"63 characters", listed, map[string]any{"azp": "agent-proxy"}, []string{strings.Repeat("a", 63)}, strings.Repeat("a", 63), "agents"},
		{"empty header", listed, map[string]any{"azp": "agent-proxy"}, []string{""}, "", "agents"},
		{"no header", listed, map[string]any{"azp": "agent-proxy"}, nil, "", "agents"},
		{"two headers", listed, map[string]any{"azp": "agent-proxy"}, []string{"one", "two"}, "", "agents"},
		{"newline", listed, map[string]any{"azp": "agent-proxy"}, []string{"a\nb"}, "", "agents"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := agentVerifier(t, iss, tt.clients, config.Tenancy{DefaultTenant: "default"}, same)
			p, err := withAgent(t, v, iss.Token(t, tt.claims), tt.header, "")
			if err != nil {
				t.Fatalf("a bad or forged header must not be an error: %v", err)
			}
			if p.Agent != tt.wantAgent || p.Name != tt.wantName {
				t.Fatalf("agent %q name %q, want agent %q name %q", p.Agent, p.Name, tt.wantAgent, tt.wantName)
			}
		})
	}
}

func TestAgentHeaderChangesNoRights(t *testing.T) {
	iss := authtest.New(t)
	ten := config.Tenancy{Tenants: []config.TenantConfig{{Name: "acme", Groups: []string{"eng"}}, {Name: "beta", Groups: []string{"ops"}}}}
	resolve := func(p messages.Principal) messages.Principal { p.Admin = slices.Contains(p.Groups, "admins"); return p }
	v := agentVerifier(t, iss, listed, ten, resolve)
	for _, groups := range [][]string{{"eng"}, {"eng", "admins"}, {"ops", "eng"}} {
		tok := iss.Token(t, map[string]any{"azp": "agent-proxy", "groups": groups})
		tenant := ""
		if len(groups) == 2 && groups[0] == "ops" {
			tenant = "beta"
		}
		with, err1 := withAgent(t, v, tok, []string{"implementor"}, tenant)
		without, err2 := withAgent(t, v, tok, nil, tenant)
		if err1 != nil || err2 != nil {
			t.Fatalf("errors %v, %v", err1, err2)
		}
		if with.TenantID != without.TenantID || with.Admin != without.Admin || !slices.Equal(with.Groups, without.Groups) || with.AllGroups != without.AllGroups || with.Subject != without.Subject {
			t.Fatalf("with %+v, without %+v", with, without)
		}
	}
	// The header cannot pick a tenant or fix a missing selection.
	tok := iss.Token(t, map[string]any{"azp": "agent-proxy", "groups": []string{"eng", "ops"}})
	if _, err := withAgent(t, v, tok, []string{"implementor"}, ""); !errors.Is(err, messages.ErrForbidden) {
		t.Fatalf("several tenants without selection: %v, want ErrForbidden", err)
	}
	if _, err := withAgent(t, v, iss.Token(t, map[string]any{"azp": "agent-proxy", "groups": []string{"eng"}}), []string{"implementor"}, "beta"); !errors.Is(err, messages.ErrForbidden) {
		t.Fatalf("ungranted tenant: %v, want ErrForbidden", err)
	}
	// A forged header on an unverified token gets nothing: the token is rejected.
	if _, err := withAgent(t, v, "not.a.token", []string{"implementor"}, ""); !errors.Is(err, messages.ErrUnauthenticated) {
		t.Fatalf("bad token: %v", err)
	}
}

func TestAgentClientFlag(t *testing.T) {
	iss := authtest.New(t)
	tests := []struct {
		name    string
		clients map[string]string
		claims  map[string]any
		header  []string
		want    bool
	}{
		{"listed with header", listed, map[string]any{"azp": "agent-proxy"}, []string{"implementor"}, true},
		{"listed without header", listed, map[string]any{"azp": "agent-proxy"}, nil, true},
		{"listed with bad header", listed, map[string]any{"azp": "agent-proxy"}, []string{"Bad Name"}, true},
		{"unlisted azp", listed, map[string]any{"azp": "other"}, []string{"implementor"}, false},
		{"missing azp", listed, map[string]any{}, []string{"implementor"}, false},
		{"empty map", map[string]string{}, map[string]any{"azp": "agent-proxy"}, []string{"implementor"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := agentVerifier(t, iss, tt.clients, config.Tenancy{DefaultTenant: "default"}, same)
			p, err := withAgent(t, v, iss.Token(t, tt.claims), tt.header, "")
			if err != nil || p.AgentClient != tt.want {
				t.Fatalf("AgentClient = %v, %v; want %v", p.AgentClient, err, tt.want)
			}
		})
	}
	// A web login maps claims through MapClaims, which never sets the flag.
	v := agentVerifier(t, iss, listed, config.Tenancy{DefaultTenant: "default"}, same)
	if p := v.MapClaims(map[string]any{"azp": "agent-proxy", "groups": []any{"eng"}}, "alice"); p.AgentClient || p.Agent != "" || p.Name != "alice" {
		t.Fatalf("MapClaims = %+v", p)
	}
}

func TestPrincipalName(t *testing.T) {
	iss := authtest.New(t)
	v := agentVerifier(t, iss, nil, config.Tenancy{DefaultTenant: "default"}, same)
	for _, tt := range []struct {
		claims map[string]any
		want   string
	}{
		{map[string]any{"preferred_username": "alice.liddell"}, "alice.liddell"},
		{map[string]any{}, "alice"},
		{map[string]any{"preferred_username": ""}, "alice"},
		{map[string]any{"preferred_username": 5}, "alice"},
	} {
		p, err := authenticate(v, "Bearer "+iss.Token(t, tt.claims), "")
		if err != nil || p.Name != tt.want {
			t.Errorf("claims %v: name %q, %v; want %q", tt.claims, p.Name, err, tt.want)
		}
	}
}

func TestPreferredUsernameIsAPlainName(t *testing.T) {
	iss := authtest.New(t)
	v := agentVerifier(t, iss, listed, config.Tenancy{DefaultTenant: "default"}, same)
	tests := []struct{ name, username, want string }{
		{"forged agent look", "agents (reviewer)", "alice"},
		{"exact agent name", "agents", "alice"},
		{"agent name other case", "Agents", "alice"},
		{"line feed", "bob\nadmin", "alice"},
		{"escape code", "bob\x1b[31m", "alice"},
		{"65 characters", strings.Repeat("a", 65), "alice"},
		{"64 characters", strings.Repeat("a", 64), strings.Repeat("a", 64)},
		{"space", "bob smith", "alice"},
		{"brackets", "bob(x)", "alice"},
		{"plain", "bob.smith", "bob.smith"},
		{"polish", "zażółć-gęślą", "zażółć-gęślą"},
		{"email", "jan.kowalski+x@example.com", "jan.kowalski+x@example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := authenticate(v, "Bearer "+iss.Token(t, map[string]any{"preferred_username": tt.username}), "")
			if err != nil || p.Name != tt.want {
				t.Fatalf("name %q, %v; want %q", p.Name, err, tt.want)
			}
			agent, err := withAgent(t, v, iss.Token(t, map[string]any{"azp": "agent-proxy", "preferred_username": tt.username}), []string{"reviewer"}, "")
			if err != nil {
				t.Fatal(err)
			}
			// A person can never be shown like an agent.
			if p.By() == agent.By() || p.By() == "agents" {
				t.Fatalf("person By %q equals agent By %q", p.By(), agent.By())
			}
		})
	}
}

type fakeScope map[string]string

func (f fakeScope) Project(_ context.Context, session string, _ time.Time) (string, error) {
	if p, ok := f[session]; ok {
		return p, nil
	}
	return "", scope.ErrUnknownSession
}

func TestAgentBoundToAProjectTakesItsTenantAndRoleFromTheSessionScope(t *testing.T) {
	iss := authtest.New(t)
	tenancy := config.Tenancy{DefaultTenant: "default",
		Tenants: []config.TenantConfig{{Name: "a", Groups: []string{"g"}}, {Name: "b", Groups: []string{"g"}}, {Name: "c", Groups: []string{"g"}}},
		Agents:  map[string]config.AgentTenants{"agents/chat": {Grants: []config.AgentGrant{{Tenant: "a", Role: "write"}, {Tenant: "b", Role: "read"}}}}}
	actor := iss.Token(t, map[string]any{"sub": "actor/agents/chat", "aud": []any{"any-messages", "kagent-agent-info"}})
	sessions := map[string]string{"sa": "a", "sb": "b", "sc": "c", "sg": "global", "sx": "a"}
	authenticate := func(session string) (messages.Principal, error) {
		resolver := fakeResolver{actor: {Namespace: "agents", Name: "chat", Session: session}}
		r, _ := http.NewRequest("POST", "http://any-messages/mcp", nil)
		r.Header.Set("Authorization", "Bearer "+actor)
		return auth.Actors{Resolver: resolver, Tenancy: tenancy, Scope: fakeScope(sessions)}.Authenticate(r)
	}
	var acc messages.Access

	p, err := authenticate("sa")
	if err != nil || p.TenantID != "a" || !acc.Allows(p, messages.RoleMember) {
		t.Fatalf("write grant: %+v, %v", p, err)
	}
	p, err = authenticate("sb")
	if err != nil || p.TenantID != "b" || !acc.Allows(p, messages.RoleRead) || acc.Allows(p, messages.RoleMember) {
		t.Fatalf("read grant: %+v, %v", p, err)
	}
	for _, session := range []string{"sc", "sg"} {
		if _, err := authenticate(session); !errors.Is(err, messages.ErrForbidden) {
			t.Errorf("session bound to %q: err = %v, want forbidden", sessions[session], err)
		}
	}
	delete(sessions, "sx")
	if _, err := authenticate("sx"); !errors.Is(err, messages.ErrForbidden) {
		t.Errorf("unknown session: err = %v, want forbidden", err)
	}
}

func TestServiceClientIsMarkedServiceOnly(t *testing.T) {
	iss := authtest.New(t)
	ten := config.Tenancy{Tenants: []config.TenantConfig{{Name: "acme", Groups: []string{"eng"}}}}
	v, err := auth.New(context.Background(), config.Auth{
		OIDC:           config.OIDC{Issuer: iss.URL, Audience: authtest.Audience},
		Claims:         config.Claims{Groups: "groups"},
		AgentClients:   listed,
		ServiceClients: []string{"any-agents-rooms"},
	}, ten, same)
	if err != nil {
		t.Fatal(err)
	}
	p, err := withAgent(t, v, iss.Token(t, map[string]any{"azp": "any-agents-rooms", "groups": []string{"eng"}}), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Service || p.Admin || p.AgentClient || p.TenantID != "acme" {
		t.Fatalf("principal %+v", p)
	}
	p, err = withAgent(t, v, iss.Token(t, map[string]any{"azp": "other", "groups": []string{"eng"}}), nil, "")
	if err != nil || p.Service {
		t.Fatalf("unlisted azp: %+v (%v)", p, err)
	}
}

func TestVerifierSelectFollowsTheLiveTenancy(t *testing.T) {
	iss := authtest.New(t)
	live := config.NewLive(config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{{Name: "default", Groups: []string{"g"}}}})
	v := newVerifier(t, iss, config.Claims{Groups: "groups"}, live.Load(), same, auth.WithLive(live))
	p := messages.Principal{Groups: []string{"g"}}
	if _, err := v.Select(p, "b"); !errors.Is(err, messages.ErrForbidden) {
		t.Fatalf("before the swap: err = %v", err)
	}
	live.Store(config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{{Name: "default", Groups: []string{"g"}}, {Name: "b", Groups: []string{"g"}}}})
	got, err := v.Select(p, "b")
	if err != nil || got.TenantID != "b" {
		t.Fatalf("after the swap: %+v, %v", got, err)
	}
}
