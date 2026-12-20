package engine_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
)

func TestDMIsInvisibleToAThirdMember(t *testing.T) {
	e := newEngine(t)
	ctx := t.Context()
	channel(t, e, "build")
	a, b, c := agent(tenantA, "kagent/a", "sa"), agent(tenantA, "kagent/b", "sb"), agent(tenantA, "kagent/c", "sc")
	post(t, e, b, messages.Post{Channel: "build", Body: "b is here"})
	dm, err := e.DMPost(ctx, a, "session:sb", "psst")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.ChannelHistory(ctx, b, messages.Filter{Channels: []string{dm.Channel}}); err != nil || fmt.Sprint(ids(got.Items)) != "[psst]" {
		t.Fatalf("b reads the dm: %v %v", ids(got.Items), err)
	}
	list, _ := e.ChannelList(ctx, c, false)
	if slices.ContainsFunc(list, func(ch messages.Channel) bool { return ch.Name == dm.Channel }) {
		t.Fatal("c lists the dm")
	}
	_, err = e.ChannelHistory(ctx, c, messages.Filter{Channels: []string{dm.Channel}})
	wantErr(t, err, messages.ErrNotFound)
	got, err := e.MessageWait(ctx, c, messages.Filter{After: 1}, time.Second)
	if err != nil || slices.Contains(ids(got.Items), "psst") {
		t.Fatalf("c waits into the dm: %v %v", ids(got.Items), err)
	}
}

func TestUnreadMentionsAfterTheMark(t *testing.T) {
	e := newEngine(t)
	ctx := t.Context()
	channel(t, e, "build")
	a, b := agent(tenantA, "kagent/a", "sa"), agent(tenantA, "kagent/b", "sb")
	post(t, e, a, messages.Post{Channel: "build", Body: "a joins"})
	seen := post(t, e, b, messages.Post{Channel: "build", Body: "old mention", Mentions: []string{"session:sa"}})
	if err := e.ChannelMark(ctx, a, "build", seen.Cursor); err != nil {
		t.Fatal(err)
	}
	post(t, e, b, messages.Post{Channel: "build", Body: "plain"})
	post(t, e, b, messages.Post{Channel: "build", Body: "new mention", Mentions: []string{"session:sa"}})
	all, err := e.UnreadSummary(ctx, a, false)
	if err != nil || fmt.Sprint(all) != "[{build 2 1}]" {
		t.Fatalf("unread %v %v", all, err)
	}
	only, err := e.UnreadSummary(ctx, a, true)
	if err != nil || fmt.Sprint(only) != "[{build 1 1}]" {
		t.Fatalf("mentions only %v %v", only, err)
	}
}

func TestThreadGetAndMentionsOfMembersOnly(t *testing.T) {
	e := newEngine(t)
	ctx := t.Context()
	channel(t, e, "build")
	a, b := agent(tenantA, "kagent/a", "sa"), agent(tenantA, "kagent/b", "sb")
	root := post(t, e, a, messages.Post{Channel: "build", Body: "root"})
	post(t, e, b, messages.Post{Channel: "build", Body: "one", ReplyTo: root.ID})
	post(t, e, a, messages.Post{Channel: "build", Body: "elsewhere"})
	post(t, e, a, messages.Post{Channel: "build", Body: "two", ReplyTo: root.ID})
	th, err := e.ThreadGet(ctx, b, "build", root.ID, messages.Filter{})
	if err != nil || th.Root.Body != "root" || fmt.Sprint(ids(th.Items)) != "[one two]" {
		t.Fatalf("thread %+v %v", th, err)
	}
	h, _ := e.ChannelHistory(ctx, b, messages.Filter{Channels: []string{"build"}})
	if fmt.Sprint(ids(h.Items)) != "[root elsewhere]" || h.Items[0].ReplyCount != 2 {
		t.Fatalf("history shows replies inline: %v", ids(h.Items))
	}
	_, err = e.MessagePost(ctx, a, messages.Post{Channel: "build", Body: "hey", Mentions: []string{"session:stranger"}})
	wantErr(t, err, messages.ErrInvalid)
}
