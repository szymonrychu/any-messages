package scope_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/scope"
)

func TestProjectIsAskedWithTheServiceAccountTokenAndCachedUntilItExpires(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer sa-token" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/sessions/s1/scope" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"agent":"kagent/chat","project_id":"b"}`))
	}))
	t.Cleanup(srv.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("sa-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	c := scope.New(srv.URL+"/", tokenFile)
	c.Now = func() time.Time { return now }

	until := now.Add(time.Minute)
	for range 2 {
		if got, err := c.Project(t.Context(), "s1", until); err != nil || got != "b" {
			t.Fatalf("project = %q, %v", got, err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1 (cached until the token expires)", hits.Load())
	}
	now = until.Add(time.Second)
	if _, err := c.Project(t.Context(), "s1", now.Add(time.Minute)); err != nil || hits.Load() != 2 {
		t.Fatalf("after expiry: hits = %d, err = %v", hits.Load(), err)
	}
	now = now.Add(time.Hour)
	for want := int32(3); want <= 4; want++ {
		if _, err := c.Project(t.Context(), "s1", time.Time{}); err != nil || hits.Load() != want {
			t.Fatalf("without an expiry nothing is cached: hits = %d, want %d, err = %v", hits.Load(), want, err)
		}
	}
	if _, err := c.Project(t.Context(), "gone", time.Time{}); !errors.Is(err, scope.ErrUnknownSession) {
		t.Fatalf("unknown session: %v", err)
	}
}
