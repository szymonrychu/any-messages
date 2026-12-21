package messages

import (
	"context"
	"time"
)

// Service is the one seam: the CLI, HTTP API and MCP server all call it. Every
// method checks the role it needs in p's tenant.
type Service interface {
	// Roles returns the roles p holds in its tenant, lowest first. It needs no
	// role, so a caller can see why it is refused elsewhere.
	Roles(ctx context.Context, p Principal) ([]Role, error)

	// ChannelList lists the tenant's channels and p's dms; reader.
	ChannelList(ctx context.Context, p Principal, includeArchived bool) ([]Channel, error)
	// ChannelHistory reads one channel through f; reader.
	ChannelHistory(ctx context.Context, p Principal, f Filter) (Page, error)
	// MessageWait returns the messages matching f after f.After as soon as
	// there are any, or an empty page at the timeout; reader.
	MessageWait(ctx context.Context, p Principal, f Filter, timeout time.Duration) (Page, error)
	// ChannelMembers lists the current members of a channel; reader.
	ChannelMembers(ctx context.Context, p Principal, channel string) ([]Member, error)
	// ThreadGet returns a message and a page of its replies; reader.
	ThreadGet(ctx context.Context, p Principal, channel string, id MessageID, f Filter) (Thread, error)
	// UnreadSummary counts p's unread messages and mentions per channel; reader.
	UnreadSummary(ctx context.Context, p Principal, mentionsOnly bool) ([]Unread, error)

	// MessagePost posts as p; member.
	MessagePost(ctx context.Context, p Principal, in Post) (Message, error)
	// DMPost posts to the dm of p and member; member.
	DMPost(ctx context.Context, p Principal, member, body string) (Message, error)
	// ChannelMark sets p's read mark in a channel; member.
	ChannelMark(ctx context.Context, p Principal, channel string, cursor Cursor) error
	// ChannelSubscribe sets which posts of a channel are delivered to p; member.
	ChannelSubscribe(ctx context.Context, p Principal, channel, trigger string) (Member, error)

	// ChannelCreate opens a channel; admin. membersOnly nil is the caller's default.
	ChannelCreate(ctx context.Context, p Principal, name, topic string, membersOnly *bool) (Channel, error)
	// ChannelSetTopic replaces a channel's topic; admin.
	ChannelSetTopic(ctx context.Context, p Principal, name, topic string) (Channel, error)
	// ChannelArchive makes a channel read-only; admin.
	ChannelArchive(ctx context.Context, p Principal, name string) (Channel, error)
	// ChannelUnarchive opens an archived channel again; admin.
	ChannelUnarchive(ctx context.Context, p Principal, name string) (Channel, error)
	// ChannelInvite makes a kagent session a member of a channel; admin.
	ChannelInvite(ctx context.Context, p Principal, channel, session, trigger string) (Member, error)
	// ChannelRemove ends a membership; admin.
	ChannelRemove(ctx context.Context, p Principal, channel, member string) error
}
