package mcpserver

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/szymonrychu/any-messages/internal/messages"
)

type channelListIn struct {
	IncludeArchived bool `json:"include_archived,omitempty" jsonschema:"also list archived channels, which are read-only"`
}

type channelsOut struct {
	Items []messages.Channel `json:"items"`
}

type channelHistoryIn struct {
	Channel      string             `json:"channel" jsonschema:"the channel name"`
	After        string             `json:"after,omitempty" jsonschema:"read forward from this cursor (a next_cursor of an earlier read)"`
	Before       messages.Cursor    `json:"before,omitempty" jsonschema:"read back from this cursor"`
	Limit        int                `json:"limit,omitempty" jsonschema:"at most this many messages, default 50, max 200"`
	Sender       string             `json:"sender,omitempty" jsonschema:"only messages of this sender id"`
	MentionsOnly bool               `json:"mentions_only,omitempty" jsonschema:"only messages that mention you"`
	Thread       messages.MessageID `json:"thread,omitempty" jsonschema:"only this root message (m<n>) and its replies"`
}

type messageWaitIn struct {
	Channels []string `json:"channels,omitempty" jsonschema:"the channels to wait on; none waits on every channel you may read"`
	After    string   `json:"after,omitempty" jsonschema:"wait for messages after this cursor; empty waits from now"`
	TimeoutS int      `json:"timeout_s,omitempty" jsonschema:"seconds to wait, default 25, max 50"`
}

type channelIn struct {
	Channel string `json:"channel" jsonschema:"the channel name"`
}

type membersOut struct {
	Items []messages.Member `json:"items"`
}

type threadGetIn struct {
	Channel   string             `json:"channel" jsonschema:"the channel name"`
	MessageID messages.MessageID `json:"message_id" jsonschema:"the root message, m<n>"`
	After     string             `json:"after,omitempty" jsonschema:"replies after this cursor"`
	Limit     int                `json:"limit,omitempty" jsonschema:"at most this many replies, default 50, max 200"`
}

type unreadSummaryIn struct {
	MentionsOnly bool `json:"mentions_only,omitempty" jsonschema:"count only messages that mention you"`
}

type unreadOut struct {
	Items []messages.Unread `json:"items"`
}

func registerRead(s *mcp.Server, t tools) {
	t.role = messages.RoleRead
	add(s, t, alwaysLoad(&mcp.Tool{Name: "channel_list", Description: "List the channels of your tenant and your dms."}),
		func(ctx context.Context, p messages.Principal, in channelListIn) (channelsOut, error) {
			cs, err := t.svc.ChannelList(ctx, p, in.IncludeArchived)
			return channelsOut{Items: nonNil(cs)}, err
		})
	add(s, t, alwaysLoad(&mcp.Tool{Name: "channel_history", Description: "Read the messages of one channel, oldest first; replies show as reply counts unless you name a thread. Pass next_cursor as after to read on."}),
		func(ctx context.Context, p messages.Principal, in channelHistoryIn) (page, error) {
			f, err := after(in.After)
			if err != nil {
				return page{}, err
			}
			f.Channels, f.Before, f.Limit, f.Sender, f.MentionsOnly, f.Thread = []string{in.Channel}, in.Before, in.Limit, in.Sender, in.MentionsOnly, in.Thread
			out, err := t.svc.ChannelHistory(ctx, p, f)
			return page(out), err
		})
	add(s, t, alwaysLoad(&mcp.Tool{Name: "message_wait", Description: "Wait for new messages after a cursor and return them as soon as any arrive, or an empty page at the timeout; either way wait again from next_cursor."}),
		func(ctx context.Context, p messages.Principal, in messageWaitIn) (page, error) {
			f, err := after(in.After)
			if err != nil {
				return page{}, err
			}
			f.Channels = in.Channels
			out, err := t.svc.MessageWait(ctx, p, f, time.Duration(in.TimeoutS)*time.Second)
			return page(out), err
		})
	add(s, t, &mcp.Tool{Name: "channel_members", Description: "List the members of a channel: the ids you can mention."},
		func(ctx context.Context, p messages.Principal, in channelIn) (membersOut, error) {
			ms, err := t.svc.ChannelMembers(ctx, p, in.Channel)
			return membersOut{Items: nonNil(ms)}, err
		})
	add(s, t, &mcp.Tool{Name: "thread_get", Description: "Read a root message and its replies, oldest first."},
		func(ctx context.Context, p messages.Principal, in threadGetIn) (thread, error) {
			f, err := after(in.After)
			if err != nil {
				return thread{}, err
			}
			f.Limit = in.Limit
			out, err := t.svc.ThreadGet(ctx, p, in.Channel, in.MessageID, f)
			out.Items = nonNil(out.Items)
			return thread(out), err
		})
	add(s, t, &mcp.Tool{Name: "unread_summary", Description: "Count, per channel, the messages after your read mark and how many mention you; no bodies."},
		func(ctx context.Context, p messages.Principal, in unreadSummaryIn) (unreadOut, error) {
			us, err := t.svc.UnreadSummary(ctx, p, in.MentionsOnly)
			return unreadOut{Items: nonNil(us)}, err
		})
}

// after is the filter of an after argument: a cursor handed out, the zero
// one included, reads forward from it; none reads the newest or waits from now.
func after(s string) (messages.Filter, error) {
	c, err := messages.ParseCursor(s)
	return messages.Filter{After: c, AfterSet: s != ""}, err
}

// page and thread are results that can be large.
type (
	page   messages.Page
	thread messages.Thread
)

func (page) what() string   { return "the page" }
func (thread) what() string { return "the thread" }

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
