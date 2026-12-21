package engine_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
)

func channel(t *testing.T, e *engine.Engine, name string) {
	t.Helper()
	if _, err := e.ChannelCreate(t.Context(), who(tenantA, "adm"), name, "", nil); err != nil {
		t.Fatal(err)
	}
}

func post(t *testing.T, e *engine.Engine, p messages.Principal, in messages.Post) messages.Message {
	t.Helper()
	m, err := e.MessagePost(t.Context(), p, in)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func ids(ms []messages.Message) (out []string) {
	for _, m := range ms {
		out = append(out, m.Body)
	}
	return out
}

func TestHistoryFiltersTogetherAndCaps(t *testing.T) {
	e := newEngine(t)
	channel(t, e, "build")
	a, b := agent(tenantA, "kagent/a", "sa"), agent(tenantA, "kagent/b", "sb")
	root := post(t, e, a, messages.Post{Channel: "build", Body: "root"})
	early := post(t, e, b, messages.Post{Channel: "build", Body: "early", ReplyTo: root.ID, Mentions: []string{"session:sa"}})
	post(t, e, b, messages.Post{Channel: "build", Body: "no mention", ReplyTo: root.ID})
	post(t, e, a, messages.Post{Channel: "build", Body: "wrong sender", ReplyTo: root.ID, Mentions: []string{"session:sa"}})
	post(t, e, b, messages.Post{Channel: "build", Body: "other thread", Mentions: []string{"session:sa"}})
	post(t, e, b, messages.Post{Channel: "build", Body: "hit", ReplyTo: root.ID, Mentions: []string{"session:sa"}})
	got, err := e.ChannelHistory(t.Context(), a, messages.Filter{Channels: []string{"build"}, Sender: "kagent/b", MentionsOnly: true, Thread: root.ID, After: early.Cursor})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ids(got.Items)) != "[hit]" || got.Truncated || got.NextCursor != got.Items[0].Cursor {
		t.Fatalf("filtered history %v %+v", ids(got.Items), got)
	}
	if r, _ := e.ChannelHistory(t.Context(), a, messages.Filter{Channels: []string{"build"}, Limit: 1}); r.Items[0].Body != "other thread" || !r.Truncated {
		t.Fatalf("newest page %v", ids(r.Items))
	}
	channel(t, e, "busy")
	for i := range 205 {
		post(t, e, agent(tenantA, "kagent/a", fmt.Sprintf("s%d", i)), messages.Post{Channel: "busy", Body: fmt.Sprint(i)})
	}
	all, err := e.ChannelHistory(t.Context(), a, messages.Filter{Channels: []string{"busy"}, Limit: 1000})
	if err != nil || len(all.Items) != 200 || !all.Truncated {
		t.Fatalf("capped history: %d items truncated=%v %v", len(all.Items), all.Truncated, err)
	}
}

func TestPostLimits(t *testing.T) {
	e := newEngine(t)
	channel(t, e, "build")
	a := agent(tenantA, "kagent/a", "sa")
	post(t, e, a, messages.Post{Channel: "build", Body: "same"})
	_, err := e.MessagePost(t.Context(), a, messages.Post{Channel: "build", Body: "same"})
	if wantErr(t, err, messages.ErrConflict); !strings.Contains(err.Error(), "identical") {
		t.Fatalf("repeat refusal %q", err)
	}
	for i := range 19 {
		post(t, e, a, messages.Post{Channel: "build", Body: fmt.Sprint(i)})
	}
	_, err = e.MessagePost(t.Context(), a, messages.Post{Channel: "build", Body: "21st"})
	if wantErr(t, err, messages.ErrConflict); !strings.Contains(err.Error(), "20 posts per minute") {
		t.Fatalf("rate refusal %q", err)
	}
	_, err = e.MessagePost(t.Context(), a, messages.Post{Channel: "build", Body: strings.Repeat("x", 16*1024+1)})
	wantErr(t, err, messages.ErrInvalid)
}

func TestMessageWait(t *testing.T) {
	e := newEngine(t)
	channel(t, e, "build")
	a, b := agent(tenantA, "kagent/a", "sa"), agent(tenantA, "kagent/b", "sb")
	first := post(t, e, b, messages.Post{Channel: "build", Body: "before"})
	start := time.Now()
	got, err := e.MessageWait(t.Context(), a, messages.Filter{Channels: []string{"build"}, After: first.Cursor}, time.Second)
	if err != nil || len(got.Items) != 0 || got.NextCursor < first.Cursor || time.Since(start) < time.Second {
		t.Fatalf("timeout wait: %+v %v after %v", got, err, time.Since(start))
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		_, _ = e.MessagePost(t.Context(), b, messages.Post{Channel: "build", Body: "landed"})
	}()
	start = time.Now()
	got, err = e.MessageWait(t.Context(), a, messages.Filter{Channels: []string{"build"}, After: got.NextCursor}, 10*time.Second)
	if err != nil || fmt.Sprint(ids(got.Items)) != "[landed]" || time.Since(start) > 3*time.Second {
		t.Fatalf("early wait: %v %v after %v", ids(got.Items), err, time.Since(start))
	}
}
