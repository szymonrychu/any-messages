package cli_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/api"
	"github.com/szymonrychu/any-messages/internal/cli"
	"github.com/szymonrychu/any-messages/internal/client"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/login"
	"github.com/szymonrychu/any-messages/internal/login/logintest"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// loggedInRemote serves a real engine behind the fake issuer's access tokens
// and returns a session of a CLI that proxies to it with the cached login,
// on the issuer's fake clock.
type loggedInRemote struct {
	*session
	iss   *logintest.Issuer
	clock *logintest.Clock
	cache *login.Cache
	url   string
}

func newLoggedInRemote(t *testing.T) *loggedInRemote {
	t.Helper()
	server := newSession(t, "")
	path := filepath.Join(t.TempDir(), "server.yaml")
	if err := os.WriteFile(path, []byte(server.yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(config.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(context.Background(), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	clock := &logintest.Clock{}
	iss := logintest.New(t, clock)
	local := e.LocalPrincipal()
	auth := func(r *http.Request) (messages.Principal, error) {
		if !iss.Valid(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
			return messages.Principal{}, messages.ErrUnauthenticated
		}
		return local, nil
	}
	ts := httptest.NewServer(api.New(api.Options{Service: e, Auth: auth}).Handler())
	t.Cleanup(ts.Close)
	s := newSession(t, "remote: {url: '"+ts.URL+"'}\nauth: {oidc: {issuer: '"+iss.URL+"', client_id: test-client}}\n")
	cache, err := login.DefaultCache()
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.Save(ts.URL, iss.Login()); err != nil {
		t.Fatal(err)
	}
	s.opts = []cli.RootOption{cli.WithRemote(func(c *config.Config) (messages.Service, messages.Principal, error) {
		src := login.NewSource(cache, c.Remote.URL, iss.Params(), login.WithClock(clock.Now))
		svc, err := client.New(c.Remote.URL, "", client.WithLogin(src))
		return svc, messages.Principal{}, err
	})}
	return &loggedInRemote{session: s, iss: iss, clock: clock, cache: cache, url: ts.URL}
}

// mcpClient talks JSON-RPC to a running `any-messages mcp` over pipes.
type mcpClient struct {
	t    *testing.T
	in   io.WriteCloser
	out  *bufio.Scanner
	id   int
	done chan error
}

func (r *loggedInRemote) startMCP() *mcpClient {
	r.t.Helper()
	cfg := filepath.Join(r.t.TempDir(), "cfg.yaml")
	if err := os.WriteFile(cfg, []byte(r.yaml), 0o600); err != nil {
		r.t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	root := cli.NewRootCmd(r.opts...)
	root.SetIn(inR)
	root.SetOut(outW)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"--config", cfg, "mcp"})
	c := &mcpClient{t: r.t, in: inW, out: bufio.NewScanner(outR), done: make(chan error, 1)}
	c.out.Buffer(nil, 1<<20)
	go func() { c.done <- root.Execute(); _ = outW.Close() }()
	r.t.Cleanup(func() { _ = inW.Close() })
	c.call("initialize", `{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}}`)
	c.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return c
}

func (c *mcpClient) send(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

func (c *mcpClient) call(method, params string) json.RawMessage {
	c.t.Helper()
	c.id++
	c.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`, c.id, method, params))
	if !c.out.Scan() {
		c.t.Fatalf("mcp ended before answering %s: %v", method, <-c.done)
	}
	var m struct {
		Result json.RawMessage `json:"result"`
		Error  *struct{ Message string }
	}
	if err := json.Unmarshal(c.out.Bytes(), &m); err != nil || m.Error != nil {
		c.t.Fatalf("%s: %s", method, c.out.Text())
	}
	return m.Result
}

// tool calls a tool and returns whether it failed and its text.
func (c *mcpClient) tool(name string) (failed bool, text string) {
	c.t.Helper()
	var res struct {
		IsError bool `json:"isError"`
		Content []struct{ Text string }
	}
	if err := json.Unmarshal(c.call("tools/call", `{"name":"`+name+`","arguments":{}}`), &res); err != nil || len(res.Content) == 0 {
		c.t.Fatalf("tool %s: %v %+v", name, err, res)
	}
	return res.IsError, res.Content[0].Text
}

func TestMCPOverStdioKeepsWorkingPastTokenExpiry(t *testing.T) {
	r := newLoggedInRemote(t)
	c := r.startMCP()
	for i := range 5 {
		if failed, text := c.tool("channel_list"); failed {
			t.Fatalf("call %d: %s", i, text)
		}
		r.clock.Advance(45 * time.Second)
	}
	if r.iss.Refreshes() < 4 {
		t.Fatalf("%d refreshes", r.iss.Refreshes())
	}
}

func TestMCPOverStdioStartsWithADeadLoginAndRecoversAfterANewOne(t *testing.T) {
	r := newLoggedInRemote(t)
	r.iss.SetEnded(true)
	r.clock.Advance(2 * time.Minute)
	c := r.startMCP()
	var list struct{ Tools []struct{ Name string } }
	if err := json.Unmarshal(c.call("tools/list", `{}`), &list); err != nil || len(list.Tools) < 15 {
		t.Fatalf("a dead login hid tools: %v %+v", err, list)
	}
	if failed, text := c.tool("channel_list"); !failed || text != "login required: run 'any-messages login'" {
		t.Fatalf("failed=%v %q", failed, text)
	}
	r.iss.SetEnded(false)
	if err := r.cache.Save(r.url, r.iss.Login()); err != nil {
		t.Fatal(err)
	}
	if failed, text := c.tool("channel_list"); failed {
		t.Fatalf("after a new login: %s", text)
	}
}

func TestCommandWithDeadLoginExitsWithRuntimeError(t *testing.T) {
	r := newLoggedInRemote(t)
	r.iss.SetEnded(true)
	r.clock.Advance(2 * time.Minute)
	_, err := r.run("whoami")
	if err == nil || err.Error() != "login required: run 'any-messages login'" || cli.ExitCode(err) != cli.ExitRuntime {
		t.Fatalf("err %v exit %d", err, cli.ExitCode(err))
	}
}

// runErr is session.run with the stderr text too.
func runErr(s *session, args ...string) (out, errText string, err error) {
	s.t.Helper()
	cfg := filepath.Join(s.t.TempDir(), "cfg.yaml")
	if err := os.WriteFile(cfg, []byte(s.yaml), 0o600); err != nil {
		s.t.Fatal(err)
	}
	var o, e strings.Builder
	cmd := cli.NewRootCmd(s.opts...)
	cmd.SetOut(&o)
	cmd.SetErr(&e)
	cmd.SetArgs(append([]string{"--config", cfg}, args...))
	err = cmd.Execute()
	return o.String(), e.String(), err
}

func TestLogoutRevokesTheRefreshTokenAtItsIssuerAndClearsTheCache(t *testing.T) {
	r := newLoggedInRemote(t)
	e, _, _ := r.cache.Load(r.url)
	out, errText, err := runErr(r.session, "logout")
	if err != nil || !strings.Contains(out, "logged out of") || errText != "" {
		t.Fatalf("%q %q %v", out, errText, err)
	}
	if got := r.iss.Revoked(); len(got) != 1 || got[0] != e.RefreshToken {
		t.Fatalf("revoked %q, want %q", got, e.RefreshToken)
	}
	if f := r.iss.RevokeRequest(0); f["client_id"] != "test-client" || f["token_type_hint"] != "refresh_token" {
		t.Fatalf("revocation form %v", f)
	}
	if _, ok, _ := r.cache.Load(r.url); ok {
		t.Fatal("the entry is still cached")
	}
}

func TestLogoutStillClearsTheCacheWhenTheIssuerIsDown(t *testing.T) {
	r := newLoggedInRemote(t)
	r.iss.SetDown(true)
	out, errText, err := runErr(r.session, "logout")
	if err != nil || !strings.Contains(out, "logged out of") || !strings.Contains(errText, "warning: could not revoke") {
		t.Fatalf("%q %q %v", out, errText, err)
	}
	if _, ok, _ := r.cache.Load(r.url); ok {
		t.Fatal("the entry is still cached")
	}
}

func TestLogoutNeverSendsTheRefreshTokenToAnotherIssuer(t *testing.T) {
	r := newLoggedInRemote(t)
	e, _, _ := r.cache.Load(r.url)
	e.Issuer = "https://other-idp.example.com"
	if err := r.cache.Save(r.url, e); err != nil {
		t.Fatal(err)
	}
	_, errText, err := runErr(r.session, "logout")
	if err != nil || !strings.Contains(errText, "warning") || len(r.iss.Revoked()) != 0 {
		t.Fatalf("%q %v revoked %q", errText, err, r.iss.Revoked())
	}
	if _, ok, _ := r.cache.Load(r.url); ok {
		t.Fatal("the entry is still cached")
	}
}
