package login_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/auth/authtest"
	"github.com/szymonrychu/any-messages/internal/login"
)

const remote = "https://messages.example.com"

func params(iss *authtest.Issuer) login.Params {
	return login.Params{Issuer: iss.URL, ClientID: "any-messages-cli"}
}

func newCache(t *testing.T) *login.Cache {
	t.Helper()
	return login.NewCache(filepath.Join(t.TempDir(), "any-messages", "tokens.json"))
}

// follow plays the browser: it requests the authorization URL and follows the
// redirect to the loopback callback.
func follow(url string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func TestBrowserLoginCachesToken(t *testing.T) {
	iss := authtest.New(t)
	var out bytes.Buffer
	e, err := login.Browser(context.Background(), params(iss), &out, func(u string) error { go func() { _ = follow(u) }(); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if e.AccessToken == "" || e.RefreshToken == "" || e.Issuer != iss.URL {
		t.Fatalf("entry %+v", e)
	}
	if !strings.Contains(out.String(), iss.URL) || strings.Contains(out.String(), e.AccessToken) {
		t.Fatalf("output %q", out.String())
	}
	c := newCache(t)
	if err := c.Save(remote+"/", e); err != nil {
		t.Fatal(err)
	}
	got, ok, err := c.Load(remote)
	if err != nil || !ok || got.AccessToken != e.AccessToken {
		t.Fatalf("load %+v %v %v", got, ok, err)
	}
}

func TestDeviceLoginCachesToken(t *testing.T) {
	iss := authtest.New(t)
	var out bytes.Buffer
	e, err := login.Device(context.Background(), params(iss), &out)
	if err != nil {
		t.Fatal(err)
	}
	if e.AccessToken == "" || !strings.Contains(out.String(), "ABCD-EFGH") {
		t.Fatalf("entry %+v output %q", e, out.String())
	}
	if iss.BadChallenge() {
		t.Fatal("device token request carried a verifier that does not match the challenge")
	}
}

func TestCacheFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes carry no meaning on Windows")
	}
	path := filepath.Join(t.TempDir(), "any-messages", "tokens.json")
	if err := login.NewCache(path).Save(remote, login.Entry{AccessToken: "a"}); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		if st, err := os.Stat(p); err != nil || st.Mode().Perm() != want {
			t.Fatalf("%s: %v %v", p, st, err)
		}
	}
}

func TestBrowserCallbackRejectsWrongState(t *testing.T) {
	iss := authtest.New(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	status := make(chan int, 1)
	// The browser stand-in swaps the state on the redirect to the callback.
	opener := func(authURL string) error {
		go func() {
			c := &http.Client{CheckRedirect: func(r *http.Request, _ []*http.Request) error {
				q := r.URL.Query()
				q.Set("state", "forged")
				r.URL.RawQuery = q.Encode()
				return nil
			}}
			resp, err := c.Get(authURL)
			if err != nil {
				status <- 0
				return
			}
			_ = resp.Body.Close()
			status <- resp.StatusCode
		}()
		return nil
	}
	_, err := login.Browser(ctx, params(iss), &bytes.Buffer{}, opener)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("forged state must not complete the login: %v", err)
	}
	if got := <-status; got != http.StatusBadRequest {
		t.Fatalf("callback status %d, want 400", got)
	}
}
