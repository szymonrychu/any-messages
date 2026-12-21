package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/api"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
)

type event struct {
	id   string
	data messages.Message
}

// readEvents connects to url and returns its first n message events.
func readEvents(t *testing.T, url, lastEventID string, n int) []event {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream answered %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var out []event
	var ev event
	var name string
	sc := bufio.NewScanner(resp.Body)
	for len(out) < n && sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), ": ")
		switch k {
		case "id":
			ev.id = v
		case "event":
			name = v
		case "data":
			if err := json.Unmarshal([]byte(v), &ev.data); err != nil {
				t.Fatal(err)
			}
		case "":
			if name == "message" {
				out = append(out, ev)
			}
			ev, name = event{}, ""
		}
	}
	return out
}

func newEngine(t *testing.T) *engine.Engine {
	t.Helper()
	cfg := config.Default()
	cfg.Database = config.Database{Driver: "sqlite", URL: "file:" + filepath.Join(t.TempDir(), "messages.db")}
	cfg.Access = config.Access{Members: []string{"m"}}
	e, err := engine.New(t.Context(), &cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e
}

func TestStreamWithoutSinceSendsTheHeadCursorAtOnce(t *testing.T) {
	e := newEngine(t)
	me := e.LocalPrincipal()
	if _, err := e.ChannelCreate(t.Context(), me, "x", "", nil); err != nil {
		t.Fatal(err)
	}
	last, err := e.MessagePost(t.Context(), me, messages.Post{Channel: "x", Body: "before"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(api.New(api.Options{Service: e, Auth: api.Local(me)}).Handler())
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/stream?channel=x", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() && sc.Text() != "" {
		if sc.Text() == "id: "+last.Cursor.String() {
			return
		}
	}
	t.Fatalf("no head cursor %s before the first blank line: %v", last.Cursor, sc.Err())
}

func TestStreamSendsOnlyMatchingMessagesAndResumesAfterLastEventID(t *testing.T) {
	e := newEngine(t)
	ctx, me := t.Context(), e.LocalPrincipal()
	a := messages.Principal{Subject: "a", Name: "a", TenantID: me.TenantID, Groups: []string{"m"}}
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
	post(a, "x", "no mention")
	first := post(a, "x", "first", me.MemberID())
	ts := httptest.NewServer(api.New(api.Options{Service: e, Auth: api.Local(me)}).Handler())
	t.Cleanup(ts.Close)
	url := ts.URL + "/api/v1/stream?channel=x&mentions_only=true&since=" + start.Cursor.String()

	got := readEvents(t, url, "", 1)
	if len(got) != 1 || got[0].data.Body != "first" || got[0].id != first.Cursor.String() {
		t.Fatalf("first connection: %+v", got)
	}
	post(a, "x", "still no mention")
	second := post(a, "x", "second", me.MemberID())
	got = readEvents(t, url, got[0].id, 1)
	if len(got) != 1 || got[0].data.Body != "second" || got[0].id != second.Cursor.String() {
		t.Fatalf("after Last-Event-ID: %+v", got)
	}
}

func TestStreamOnAnEmptyTenantResumesFromTheStart(t *testing.T) {
	e := newEngine(t)
	me := e.LocalPrincipal()
	ts := httptest.NewServer(api.New(api.Options{Service: e, Auth: api.Local(me)}).Handler())
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	head := ""
	for sc := bufio.NewScanner(resp.Body); sc.Scan() && sc.Text() != ""; {
		if id, ok := strings.CutPrefix(sc.Text(), "id: "); ok {
			head = id
		}
	}
	_ = resp.Body.Close()
	cancel()
	if head == "" {
		t.Fatal("no head cursor on an empty tenant")
	}
	if _, err := e.ChannelCreate(t.Context(), me, "x", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.MessagePost(t.Context(), me, messages.Post{Channel: "x", Body: "while away"}); err != nil {
		t.Fatal(err)
	}
	if got := readEvents(t, ts.URL+"/api/v1/stream", head, 1); len(got) != 1 || got[0].data.Body != "while away" {
		t.Fatalf("after resuming from %q: %+v", head, got)
	}
}
