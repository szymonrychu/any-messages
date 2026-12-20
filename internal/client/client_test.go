package client_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/api"
	"github.com/szymonrychu/any-messages/internal/client"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/login"
	"github.com/szymonrychu/any-messages/internal/login/logintest"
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

// serve runs the real api over f and returns a client for it.
func serve(t *testing.T, f *fake, auth api.Authenticator) *client.Service {
	t.Helper()
	if auth == nil {
		auth = api.Local(messages.Principal{Subject: "remote-me"})
	}
	ts := httptest.NewServer(api.New(api.Options{Service: f, Auth: auth}).Handler())
	t.Cleanup(ts.Close)
	c, err := client.New(ts.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWhoamiAndRolesAnswerWithTheRemotesView(t *testing.T) {
	f := &fake{roles: []messages.Role{messages.RoleRead, messages.RoleMember}}
	c := serve(t, f, nil)
	w, err := c.Whoami(t.Context())
	if err != nil || w.Subject != "remote-me" || !slices.Equal(w.Roles, f.roles) {
		t.Fatalf("whoami %+v (%v)", w, err)
	}
	roles, err := c.Roles(t.Context(), messages.Principal{Subject: "ignored"})
	if err != nil || !slices.Equal(roles, f.roles) || !slices.Equal(f.calls, []string{"Roles remote-me", "Roles remote-me"}) {
		t.Fatalf("roles %v (%v) calls %q", roles, err, f.calls)
	}
}

func TestSentinelsSurviveTheHop(t *testing.T) {
	tests := []struct {
		status int
		body   string
		kind   string
		want   error
	}{
		{http.StatusUnauthorized, "unauthenticated", "", messages.ErrUnauthenticated},
		{http.StatusForbidden, "forbidden", "", messages.ErrForbidden},
		{http.StatusNotFound, "not found", "", messages.ErrNotFound},
		{http.StatusConflict, "already exists", "exists", messages.ErrExists},
		{http.StatusConflict, "conflict", "", messages.ErrConflict},
		{http.StatusBadRequest, "bad input", "", messages.ErrInvalid},
		{http.StatusNotImplemented, "not implemented", "", messages.ErrNotImplemented},
	}
	for _, tc := range tests {
		t.Run(tc.want.Error(), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"error":%q,"kind":%q}`, tc.body, tc.kind)
			}))
			t.Cleanup(ts.Close)
			c, err := client.New(ts.URL, "")
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Roles(context.Background(), messages.Principal{})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err %v is not %v", err, tc.want)
			}
			if tc.want == messages.ErrExists && errors.Is(err, messages.ErrConflict) {
				t.Fatalf("409 already exists must not be ErrConflict: %v", err)
			}
			if tc.want == messages.ErrConflict && errors.Is(err, messages.ErrExists) {
				t.Fatalf("409 conflict must not be ErrExists: %v", err)
			}
		})
	}
	f := &fake{err: errors.New("boom")}
	_, err := serve(t, f, nil).Roles(context.Background(), messages.Principal{})
	if err == nil || !strings.Contains(err.Error(), "500") || strings.Contains(err.Error(), "boom") {
		t.Fatalf("unexpected err %v", err)
	}
}

func TestTenantHeaderSent(t *testing.T) {
	var got []string
	c := serve(t, &fake{}, func(r *http.Request) (messages.Principal, error) {
		got = append(got, r.Header.Get(messages.TenantHeader))
		return messages.Principal{}, nil
	})
	ctx := context.Background()
	if _, err := c.Roles(ctx, messages.Principal{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.WithTenant("acme").Roles(ctx, messages.Principal{}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "" || got[1] != "acme" {
		t.Fatalf("headers %q", got)
	}
}

func TestBearerTokenSent(t *testing.T) {
	var got string
	ts := httptest.NewServer(api.New(api.Options{Service: &fake{}, Auth: func(r *http.Request) (messages.Principal, error) {
		got = r.Header.Get("Authorization")
		return messages.Principal{}, nil
	}}).Handler())
	defer ts.Close()
	c, err := client.New(ts.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Roles(context.Background(), messages.Principal{}); err != nil || got != "Bearer tok" {
		t.Fatalf("err %v header %q", err, got)
	}
}

func TestRefusesPlainHTTPNonLoopback(t *testing.T) {
	for _, tc := range []struct {
		url, token string
		ok         bool
	}{
		{"http://messages.example", "tok", false},
		{"http://messages.example", "", true},
		{"https://messages.example", "tok", true},
		{"http://127.0.0.1:8080", "tok", true},
		{"http://localhost:8080", "tok", true},
		{"ftp://messages.example", "", false},
		{"https://u:p@messages.example", "", false},
	} {
		_, err := client.New(tc.url, tc.token)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, config.ErrInvalid)) {
			t.Errorf("%s token=%q: err %v, want ok=%v", tc.url, tc.token, err, tc.ok)
		}
	}
}

func TestRedirectsAreRefused(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer ts.Close()
	c, err := client.New(ts.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Roles(context.Background(), messages.Principal{}); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("err %v", err)
	}
}

func TestOpenPrefersEnvTokenOverCache(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cache, err := login.DefaultCache()
	if err != nil {
		t.Fatal(err)
	}
	var got string
	ts := httptest.NewServer(api.New(api.Options{Service: &fake{}, Auth: func(r *http.Request) (messages.Principal, error) {
		got = r.Header.Get("Authorization")
		return messages.Principal{}, nil
	}}).Handler())
	defer ts.Close()
	if err := cache.Save(ts.URL, login.Entry{AccessToken: "cached"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ env, want string }{{"env", "Bearer env"}, {"", "Bearer cached"}} {
		cfg := &config.Config{Remote: config.Remote{URL: ts.URL, Token: c.env}}
		svc, _, err := client.Open(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Roles(context.Background(), messages.Principal{}); err != nil || got != c.want {
			t.Fatalf("err %v header %q want %q", err, got, c.want)
		}
	}
}

// loggedIn serves the api behind an issuer's access tokens, with one login of
// the server cached, and returns a client that uses the cached login.
func loggedIn(t *testing.T) (*client.Service, *logintest.Issuer, *logintest.Clock, *login.Cache, string) {
	t.Helper()
	clock := &logintest.Clock{}
	iss := logintest.New(t, clock)
	auth := func(r *http.Request) (messages.Principal, error) {
		if !iss.Valid(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
			return messages.Principal{}, messages.ErrUnauthenticated
		}
		return messages.Principal{Subject: "alice"}, nil
	}
	ts := httptest.NewServer(api.New(api.Options{Service: &fake{}, Auth: auth}).Handler())
	t.Cleanup(ts.Close)
	cache := login.NewCache(filepath.Join(t.TempDir(), "tokens.json"))
	if err := cache.Save(ts.URL, iss.Login()); err != nil {
		t.Fatal(err)
	}
	src := login.NewSource(cache, ts.URL, iss.Params(), login.WithClock(clock.Now))
	c, err := client.New(ts.URL, "", client.WithLogin(src))
	if err != nil {
		t.Fatal(err)
	}
	return c, iss, clock, cache, ts.URL
}

func TestOneClientOutlivesSeveralTokenLifetimes(t *testing.T) {
	c, iss, clock, _, _ := loggedIn(t)
	for i := range 6 {
		clock.Advance(45 * time.Second)
		if w, err := c.Whoami(t.Context()); err != nil || w.Subject != "alice" {
			t.Fatalf("call %d: %+v %v", i, w, err)
		}
	}
	if iss.Refreshes() != 6 {
		t.Fatalf("%d refreshes", iss.Refreshes())
	}
}

func TestEndedLoginSaysLoginRequiredUntilANewLogin(t *testing.T) {
	c, iss, clock, cache, url := loggedIn(t)
	iss.SetEnded(true)
	clock.Advance(2 * time.Minute)
	_, err := c.Whoami(t.Context())
	var ref *messages.Refusal
	if !errors.Is(err, login.ErrLoginRequired) || !errors.As(err, &ref) || ref.Text != login.ErrLoginRequired.Error() || err.Error() != login.ErrLoginRequired.Error() {
		t.Fatalf("err %v", err)
	}
	if err := cache.Save(url, iss.Login()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Whoami(t.Context()); err != nil {
		t.Fatalf("after a new login: %v", err)
	}
}

func TestCachedLoginIsNotSentOverCleartextHTTP(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cache, err := login.DefaultCache()
	if err != nil {
		t.Fatal(err)
	}
	const url = "http://messages.example.com"
	if err := cache.Save(url, login.Entry{AccessToken: "cached"}); err != nil {
		t.Fatal(err)
	}
	svc, _, err := client.Open(&config.Config{Remote: config.Remote{URL: url}})
	if err == nil {
		_, err = svc.Roles(t.Context(), messages.Principal{})
	}
	if !errors.Is(err, config.ErrInvalid) || !strings.Contains(err.Error(), "cleartext") {
		t.Fatalf("err %v", err)
	}
}
