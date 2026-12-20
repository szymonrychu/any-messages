package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/szymonrychu/any-messages/internal/api"
	"github.com/szymonrychu/any-messages/internal/auth"
	"github.com/szymonrychu/any-messages/internal/auth/authtest"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/messages/messagestest"
)

func fakeServer(t *testing.T, f *messagestest.Fake) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(api.New(api.Options{Service: f, Auth: api.Local(local)}).Handler())
	t.Cleanup(ts.Close)
	return ts
}

func request(t *testing.T, method, url, ctype, body string, hdr map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var b strings.Builder
	_, _ = fmt.Fprint(&b, readAll(resp))
	return resp.StatusCode, b.String()
}

func readAll(resp *http.Response) string {
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			return sb.String()
		}
	}
}

func TestErrorTextsDoNotLeakWrappedDetail(t *testing.T) {
	const leak = "pq: relation channels_t7 does not exist"
	for _, tc := range []struct {
		name string
		err  error
		code int
		want string // shown in the body, "" for none
	}{
		{"400 wrapped store error", fmt.Errorf("load: %w: %s", messages.ErrInvalid, leak), 400, "invalid input"},
		{"400 joined with a driver error", fmt.Errorf("%w: %w", messages.ErrInvalid, errors.New(leak)), 400, ""},
		{"400 untyped, even in the validation shape", fmt.Errorf("%w: %s", messages.ErrInvalid, leak), 400, "invalid input"},
		{"400 refusal", messages.Refused(messages.ErrInvalid, "title is required"), 400, "title is required"},
		{"403", fmt.Errorf("%w: %s", messages.ErrForbidden, leak), 403, ""},
		{"404", fmt.Errorf("%w: %s", messages.ErrNotFound, leak), 404, ""},
		{"409 exists", fmt.Errorf("%w: %s", messages.ErrExists, leak), 409, ""},
		{"409 conflict", fmt.Errorf("%w: %s", messages.ErrConflict, leak), 409, ""},
		{"404 subject", fmt.Errorf("get: %s: %w", leak, messages.NotFound("channel %s", "build")), 404, "channel build"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &messagestest.Fake{RolesFunc: func(context.Context, messages.Principal) ([]messages.Role, error) { return nil, tc.err }}
			code, body := request(t, "GET", fakeServer(t, f).URL+"/api/v1/whoami", "", "", nil)
			if code != tc.code || strings.Contains(body, leak) || strings.Contains(body, "relation") || !strings.Contains(body, tc.want) {
				t.Errorf("= %d %s, want %d showing %q and no store text", code, body, tc.code, tc.want)
			}
		})
	}
}

func TestRefusalsKeepTheirTextKindAndStatus(t *testing.T) {
	for _, tc := range []struct {
		kind error
		code int
		text string
	}{
		{messages.ErrForbidden, 403, "this login may read channels, not change them"},
		{messages.ErrExists, 409, `a channel named "build" exists; give another name`},
		{messages.ErrConflict, 409, "build is archived & read-only"},
		{messages.ErrNotFound, 404, "no such thing here"},
		{messages.ErrInvalid, 400, "body is required"},
	} {
		want := messages.Refused(tc.kind, tc.text)
		f := &messagestest.Fake{RolesFunc: func(context.Context, messages.Principal) ([]messages.Role, error) {
			return nil, fmt.Errorf("engine: %w", want)
		}}
		ts := fakeServer(t, f)
		code, body := request(t, "GET", ts.URL+"/api/v1/whoami", "", "", nil)
		if code != tc.code || !strings.Contains(body, `"kind":"refused"`) || !strings.Contains(body, strings.ReplaceAll(strings.ReplaceAll(tc.text, `"`, `\"`), "&", `\u0026`)) {
			t.Errorf("%v = %d %s, want %d with the exact text", tc.kind, code, body, tc.code)
		}
	}
}

func TestLocalModeAnswersOnlyToLoopbackHosts(t *testing.T) {
	ts := httptest.NewServer(api.New(api.Options{
		Service: &messagestest.Fake{RolesFunc: func(context.Context, messages.Principal) ([]messages.Role, error) { return nil, nil }},
		Auth:    api.Local(local),
		MCP:     http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "mcp") }),
	}).Handler())
	defer ts.Close()
	get := func(path, host string) int {
		req, _ := http.NewRequest("GET", ts.URL+path, nil)
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	for _, path := range []string{"/api/v1/whoami", "/mcp"} {
		for _, host := range []string{"evil.example", "evil.example:8080", "127.0.0.1.evil.example", "10.0.0.1:80", "localhost.evil.example"} {
			if code := get(path, host); code != 403 {
				t.Errorf("%s with Host %q = %d, want 403", path, host, code)
			}
		}
		for _, host := range []string{"localhost", "localhost:7878", "127.0.0.1:7878", "127.9.9.9", "[::1]:7878", "[::1]"} {
			if code := get(path, host); code != 200 {
				t.Errorf("%s with Host %q = %d, want 200", path, host, code)
			}
		}
	}
}

func TestAgentHeaderReachesTheService(t *testing.T) {
	iss := authtest.New(t)
	v, err := auth.New(t.Context(), config.Auth{
		OIDC:         config.OIDC{Issuer: iss.URL, Audience: authtest.Audience},
		AgentClients: map[string]string{"agent-proxy": "agents"},
	}, config.Tenancy{DefaultTenant: "t1"}, func(p messages.Principal) messages.Principal { return p })
	if err != nil {
		t.Fatal(err)
	}
	var seen messages.Principal
	f := &messagestest.Fake{RolesFunc: func(_ context.Context, p messages.Principal) ([]messages.Role, error) {
		seen = p
		return nil, nil
	}}
	ts := httptest.NewServer(api.New(api.Options{Service: f, Auth: v.Authenticate}).Handler())
	defer ts.Close()
	whoami := func(token string) messages.Principal {
		t.Helper()
		seen = messages.Principal{}
		code, body := request(t, "GET", ts.URL+"/api/v1/whoami", "", "", map[string]string{
			"Authorization": "Bearer " + token, messages.AgentHeader: "implementor"})
		if code != 200 {
			t.Fatalf("whoami = %d %s", code, body)
		}
		return seen
	}
	if p := whoami(iss.Token(t, map[string]any{"azp": "agent-proxy", "preferred_username": "someone"})); p.Agent != "implementor" || !p.AgentClient || p.Name != "agents" {
		t.Errorf("listed client: Agent %q AgentClient %v Name %q, want implementor, true, agents", p.Agent, p.AgentClient, p.Name)
	}
	if p := whoami(iss.Token(t, map[string]any{"azp": "reviewer", "preferred_username": "reviewer"})); p.Agent != "" || p.AgentClient || p.Name != "reviewer" {
		t.Errorf("ordinary login: Agent %q AgentClient %v Name %q, want none and reviewer", p.Agent, p.AgentClient, p.Name)
	}
}
