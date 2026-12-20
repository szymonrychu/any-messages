package cli_test

import (
	"context"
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
