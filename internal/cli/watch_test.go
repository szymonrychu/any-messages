package cli_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/api"
	"github.com/szymonrychu/any-messages/internal/cli"
	"github.com/szymonrychu/any-messages/internal/client"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// lockedBuffer is a buffer written by the command and read by the test.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// dropOnce aborts a stream connection right after a flush: its first one,
// or with afterMessage the first one that carried a message event (the
// first read may flush only the head cursor).
type dropOnce struct {
	http.ResponseWriter
	drop, afterMessage, sawMessage bool
}

func (d *dropOnce) Write(p []byte) (int, error) {
	d.sawMessage = d.sawMessage || bytes.Contains(p, []byte("event: message"))
	return d.ResponseWriter.Write(p)
}

func (d *dropOnce) Flush() {
	d.ResponseWriter.(http.Flusher).Flush()
	if d.drop && (!d.afterMessage || d.sawMessage) {
		panic(http.ErrAbortHandler)
	}
}

func TestWatchWithoutSinceLosesNothingAcrossAnEarlyReconnect(t *testing.T) {
	server := newSession(t, "")
	path := filepath.Join(t.TempDir(), "server.yaml")
	if err := os.WriteFile(path, []byte(server.yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(config.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(t.Context(), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	ctx, me := t.Context(), e.LocalPrincipal()
	if _, err := e.ChannelCreate(ctx, me, "x", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.MessagePost(ctx, me, messages.Post{Channel: "x", Body: "old"}); err != nil {
		t.Fatal(err)
	}
	h := api.New(api.Options{Service: e, Auth: api.Local(me)}).Handler()
	dropped := make(chan struct{})
	var once sync.Once
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first := false
		once.Do(func() { first = true })
		if first {
			defer close(dropped)
			w = &dropOnce{ResponseWriter: w, drop: true}
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	s := newSession(t, "remote: {url: '"+ts.URL+"'}\n")
	cfgPath := filepath.Join(t.TempDir(), "cfg.yaml")
	if err := os.WriteFile(cfgPath, []byte(s.yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	var out lockedBuffer
	cmd := cli.NewRootCmd(cli.WithRemote(client.Open))
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--config", cfgPath, "watch", "--channel", "x"})
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(wctx) }()
	<-dropped
	if _, err := e.MessagePost(ctx, me, messages.Post{Channel: "x", Body: "during the reconnect"}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), "during the reconnect"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("lost the post made while reconnecting: %q", out.String())
		}
	}
	cancel()
	if err := <-done; err != nil || strings.Contains(out.String(), "old") {
		t.Fatalf("watch: %v, printed %q", err, out.String())
	}
}

func TestWatchPrintsOnlyMatchingMessagesAndReconnectsFromItsLastCursor(t *testing.T) {
	server := newSession(t, "access: {members: [m]}\n")
	path := filepath.Join(t.TempDir(), "server.yaml")
	if err := os.WriteFile(path, []byte(server.yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(config.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(t.Context(), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	ctx, me := t.Context(), e.LocalPrincipal()
	a := messages.Principal{Subject: "a", Name: "a", TenantID: me.TenantID, Groups: []string{"m"}}
	b := messages.Principal{Subject: "b", Name: "b", TenantID: me.TenantID, Groups: []string{"m"}}
	post := func(p messages.Principal, channel, body string, mentions ...string) messages.Message {
		t.Helper()
		m, err := e.MessagePost(ctx, p, messages.Post{Channel: channel, Body: body, Mentions: mentions})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for _, c := range []string{"x", "y"} {
		if _, err := e.ChannelCreate(ctx, me, c, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	start := post(me, "x", "start")
	post(a, "y", "elsewhere")
	post(b, "x", "wrong sender", me.MemberID())
	post(a, "x", "no mention")
	first := post(a, "x", "first", me.MemberID())

	h := api.New(api.Options{Service: e, Auth: api.Local(me)}).Handler()
	var mu sync.Mutex
	var since []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/stream" {
			mu.Lock()
			since = append(since, r.URL.Query().Get("since"))
			w = &dropOnce{ResponseWriter: w, drop: len(since) == 1, afterMessage: true}
			mu.Unlock()
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	s := newSession(t, "remote: {url: '"+ts.URL+"'}\n")
	cfgPath := filepath.Join(t.TempDir(), "cfg.yaml")
	if err := os.WriteFile(cfgPath, []byte(s.yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	var out lockedBuffer
	cmd := cli.NewRootCmd(cli.WithRemote(client.Open))
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--config", cfgPath, "watch", "--channel", "x", "--sender", "user:a", "--mentions-only", "--since", start.Cursor.String()})
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(wctx) }()
	waitFor := func(text string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), text); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("no %q in %q", text, out.String())
			}
		}
	}
	waitFor("first")
	post(a, "x", "second", me.MemberID())
	waitFor("second")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "a: first") || !strings.HasSuffix(lines[1], "a: second") {
		t.Fatalf("watch printed %q", out.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(since) < 2 || since[1] != first.Cursor.String() {
		t.Fatalf("stream requests since %q, want the second from %q", since, first.Cursor)
	}
}
