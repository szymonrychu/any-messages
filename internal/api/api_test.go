package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/api"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// fake records its calls and returns err.
type fake struct {
	messages.Service
	calls []string
	roles []messages.Role
	err   error
}

func (f *fake) Roles(_ context.Context, p messages.Principal) ([]messages.Role, error) {
	f.calls = append(f.calls, "Roles "+p.Subject)
	return f.roles, f.err
}

var local = messages.Principal{Subject: "me", Admin: true}

func newServer(t *testing.T, f *fake, mod func(*api.Options)) *httptest.Server {
	t.Helper()
	o := api.Options{Service: f, Auth: api.Local(local)}
	if mod != nil {
		mod(&o)
	}
	ts := httptest.NewServer(api.New(o).Handler())
	t.Cleanup(ts.Close)
	return ts
}

func do(t *testing.T, method, url, body string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestWhoamiReturnsThePrincipalAndItsRoles(t *testing.T) {
	f := &fake{roles: []messages.Role{messages.RoleRead, messages.RoleMember}}
	code, body, _ := do(t, "GET", newServer(t, f, nil).URL+"/api/v1/whoami", "")
	var got messages.Whoami
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if code != 200 || got.Subject != "me" || !got.Admin || !slices.Equal(got.Roles, f.roles) || !slices.Equal(f.calls, []string{"Roles me"}) {
		t.Errorf("whoami = %d %s calls %q", code, body, f.calls)
	}
}

func TestWhoamiWithoutRolesListsAnEmptyArray(t *testing.T) {
	_, body, _ := do(t, "GET", newServer(t, &fake{}, nil).URL+"/api/v1/whoami", "")
	if !strings.Contains(body, `"roles":[]`) {
		t.Errorf("body = %s, want an empty roles array", body)
	}
}

func TestErrorStatusMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{
		{messages.ErrNotFound, 404},
		{messages.ErrExists, 409},
		{fmt.Errorf("%w: cycle", messages.ErrConflict), 409},
		{fmt.Errorf("%w: bad", messages.ErrInvalid), 400},
		{messages.ErrForbidden, 403},
		{&messages.Unauthenticated{Reason: "expired"}, 401},
		{messages.ErrNotImplemented, 501},
		{messages.Refused(messages.ErrUnavailable, "any-rag did not answer in time; try again"), 502},
		{errors.New("pq: secret SQL text"), 500},
	} {
		f := &fake{err: tc.err}
		code, body, _ := do(t, "GET", newServer(t, f, nil).URL+"/api/v1/whoami", "")
		if code != tc.code || strings.Contains(body, "secret") || !strings.Contains(body, `"error"`) {
			t.Errorf("%v = %d %s, want %d with fixed message", tc.err, code, body, tc.code)
		}
	}
}

func TestInvalidInputBodyCarriesMessage(t *testing.T) {
	f := &fake{err: messages.Refused(messages.ErrInvalid, "title is required")}
	code, body, _ := do(t, "GET", newServer(t, f, nil).URL+"/api/v1/whoami", "")
	if code != 400 || !strings.Contains(body, "title is required") {
		t.Errorf("= %d %s, want 400 naming the message", code, body)
	}
}

func TestRefusedBearerTokenGetsInvalidTokenChallenge(t *testing.T) {
	deny := func(*http.Request) (messages.Principal, error) {
		return messages.Principal{}, messages.ErrUnauthenticated
	}
	ts := newServer(t, &fake{}, func(o *api.Options) {
		o.Auth = deny
		o.Resource = api.NewProtectedResource("https://messages.example/", "https://idp.example")
		o.MCP = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("MCP reached without auth") })
	})
	for _, c := range []struct{ path, auth string }{
		{"/api/v1/whoami", "Bearer expired"},
		{"/mcp", "Bearer expired"},
		{"/api/v1/whoami", "bearer expired"},
		{"/api/v1/whoami", "Basic eDp5"},
		{"/api/v1/whoami", ""},
	} {
		req, err := http.NewRequest("GET", ts.URL+c.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.auth != "" {
			req.Header.Set("Authorization", c.auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		got := resp.Header.Get("WWW-Authenticate")
		want := strings.HasPrefix(strings.ToLower(c.auth), "bearer ")
		if resp.StatusCode != 401 || strings.Contains(got, `error="invalid_token"`) != want ||
			!strings.Contains(got, "resource_metadata=") || !strings.Contains(got, "scope=") {
			t.Errorf("%s %q = %d %q, invalid_token want %v", c.path, c.auth, resp.StatusCode, got, want)
		}
	}
}

func TestUnauthenticatedGets401WithResourceMetadataAndScope(t *testing.T) {
	deny := func(*http.Request) (messages.Principal, error) {
		return messages.Principal{}, messages.ErrUnauthenticated
	}
	ts := newServer(t, &fake{}, func(o *api.Options) {
		o.Auth = deny
		o.Resource = api.NewProtectedResource("https://messages.example/", "https://idp.example")
		o.MCP = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("MCP reached without auth") })
	})
	const scope = `scope="openid profile"`
	for path, want := range map[string]string{
		"/api/v1/whoami": `Bearer resource_metadata="https://messages.example/.well-known/oauth-protected-resource", ` + scope,
		"/mcp":           `Bearer resource_metadata="https://messages.example/.well-known/oauth-protected-resource/mcp", ` + scope,
	} {
		code, _, h := do(t, "GET", ts.URL+path, "")
		if code != 401 || h.Get("WWW-Authenticate") != want {
			t.Errorf("%s = %d %q, want 401 %q", path, code, h.Get("WWW-Authenticate"), want)
		}
	}
	code, body, _ := do(t, "GET", ts.URL+"/.well-known/oauth-protected-resource", "")
	if code != 200 || !strings.Contains(body, `"authorization_servers":["https://idp.example"]`) ||
		!strings.Contains(body, `"scopes_supported":["openid","profile"]`) {
		t.Errorf("metadata = %d %s", code, body)
	}
}

func TestMCPHasItsOwnPathSuffixedResourceMetadata(t *testing.T) {
	deny := func(*http.Request) (messages.Principal, error) {
		return messages.Principal{}, messages.ErrUnauthenticated
	}
	ts := newServer(t, &fake{}, func(o *api.Options) {
		o.Auth = deny
		o.Resource = api.NewProtectedResource("https://messages.example/", "https://idp.example")
		o.MCP = http.NotFoundHandler()
	})
	code, body, _ := do(t, "GET", ts.URL+"/.well-known/oauth-protected-resource/mcp", "")
	want := `{"resource":"https://messages.example/mcp","authorization_servers":["https://idp.example"],"bearer_methods_supported":["header"],"scopes_supported":["openid","profile"]}`
	if code != 200 || strings.TrimSpace(body) != want {
		t.Errorf("mcp metadata = %d %s, want %s", code, body, want)
	}
}

func TestMCPMount(t *testing.T) {
	ts := newServer(t, &fake{}, func(o *api.Options) {
		o.MCP = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := api.PrincipalFrom(r.Context())
			_, _ = fmt.Fprint(w, "mcp ", ok, " ", p.Subject)
		})
	})
	if _, body, _ := do(t, "GET", ts.URL+"/mcp", ""); body != "mcp true me" {
		t.Errorf("/mcp = %q", body)
	}
}

func TestReadyzReportsReadyFunc(t *testing.T) {
	var err error
	ts := newServer(t, &fake{}, func(o *api.Options) { o.Ready = func(context.Context) error { return err } })
	if code, _, _ := do(t, "GET", ts.URL+"/readyz", ""); code != 200 {
		t.Errorf("ready = %d, want 200", code)
	}
	err = errors.New("db down")
	if code, body, _ := do(t, "GET", ts.URL+"/readyz", ""); code != 503 || strings.Contains(body, "db down") {
		t.Errorf("not ready = %d %s, want 503 without detail", code, body)
	}
	if code, _, _ := do(t, "GET", ts.URL+"/healthz", ""); code != 200 {
		t.Errorf("healthz = %d, want 200", code)
	}
}

func TestServeShutsDownOnCancelAndFailsReadiness(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- api.New(api.Options{Auth: api.Local(local)}).Serve(ctx, ln) }()
	if code, _, _ := do(t, "GET", "http://"+ln.Addr().String()+"/healthz", ""); code != 200 {
		t.Fatalf("healthz = %d", code)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
}

func TestCheckBindRefusesOpenListenWithoutAuth(t *testing.T) {
	for _, tc := range []struct {
		listen   string
		auth     bool
		insecure bool
		ok       bool
	}{
		{"127.0.0.1:7878", false, false, true},
		{"[::1]:7878", false, false, true},
		{"[::]:7878", false, false, false},
		{"localhost:7878", false, false, true},
		{"0.0.0.0:7878", false, false, false},
		{":7878", false, false, false},
		{"192.0.2.10:7878", false, false, false},
		{"example.com:7878", false, false, false},
		{"0.0.0.0:7878", true, false, true},
		{"0.0.0.0:7878", false, true, true},
	} {
		if err := api.CheckBind(tc.listen, tc.auth, tc.insecure); (err == nil) != tc.ok {
			t.Errorf("CheckBind(%q, auth=%v, insecure=%v) = %v, want ok=%v", tc.listen, tc.auth, tc.insecure, err, tc.ok)
		}
	}
}
