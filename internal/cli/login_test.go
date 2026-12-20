package cli_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/szymonrychu/any-messages/internal/auth/authtest"
	"github.com/szymonrychu/any-messages/internal/cli"
)

func TestLogoutDeletesEntry(t *testing.T) {
	iss := authtest.New(t)
	s := newSession(t, "remote: {url: 'https://messages.example.com'}\nauth: {oidc: {issuer: '"+iss.URL+"', client_id: any-messages-cli}}\n")
	s.opts = []cli.RootOption{cli.WithBrowserOpener(func(u string) error {
		go func() {
			if resp, err := http.Get(u); err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	})}
	if out := s.mustRun("login"); !strings.Contains(out, "logged in to https://messages.example.com") {
		t.Fatalf("login %q", out)
	}
	if out := s.mustRun("logout"); !strings.Contains(out, "logged out of") {
		t.Fatalf("logout %q", out)
	}
	if out := s.mustRun("logout"); !strings.Contains(out, "no cached login") {
		t.Fatalf("second logout %q", out)
	}
}
