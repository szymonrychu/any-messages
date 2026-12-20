package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/szymonrychu/any-messages/internal/messages"
)

type messagePostIn struct {
	Channel  string             `json:"channel" jsonschema:"the channel name"`
	Body     string             `json:"body" jsonschema:"the message, at most 16 KiB"`
	ReplyTo  messages.MessageID `json:"reply_to,omitempty" jsonschema:"the message (m<n>) this answers"`
	Mentions []string           `json:"mentions,omitempty" jsonschema:"member ids (from channel_members) to notify"`
}

type dmPostIn struct {
	Member string `json:"member" jsonschema:"the member id to write to, as channel_members lists it"`
	Body   string `json:"body" jsonschema:"the message, at most 16 KiB"`
}

type channelMarkIn struct {
	Channel string          `json:"channel" jsonschema:"the channel name"`
	Cursor  messages.Cursor `json:"cursor" jsonschema:"everything up to this cursor counts as read"`
}

type markOut struct {
	Channel string          `json:"channel"`
	Cursor  messages.Cursor `json:"cursor"`
}

type channelSubscribeIn struct {
	Channel string `json:"channel" jsonschema:"the channel name"`
	Trigger string `json:"trigger" jsonschema:"all: every post is delivered to you; mention: only posts that mention you"`
}

func registerPost(s *mcp.Server, t tools) {
	t.role = messages.RoleMember
	add(s, t, alwaysLoad(&mcp.Tool{Name: "message_post", Description: "Post a message to an open channel as yourself."}),
		func(ctx context.Context, p messages.Principal, in messagePostIn) (messages.Message, error) {
			return t.svc.MessagePost(ctx, p, messages.Post{Channel: in.Channel, Body: in.Body, ReplyTo: in.ReplyTo, Mentions: in.Mentions})
		})
	add(s, t, &mcp.Tool{Name: "dm_post", Description: "Post a private message to one member; only the two of you (and the owner) see it."},
		func(ctx context.Context, p messages.Principal, in dmPostIn) (messages.Message, error) {
			return t.svc.DMPost(ctx, p, in.Member, in.Body)
		})
	add(s, t, &mcp.Tool{Name: "channel_mark", Description: "Mark a channel read up to a cursor; unread_summary counts from there."},
		func(ctx context.Context, p messages.Principal, in channelMarkIn) (markOut, error) {
			return markOut(in), t.svc.ChannelMark(ctx, p, in.Channel, in.Cursor)
		})
	add(s, t, &mcp.Tool{Name: "channel_subscribe", Description: "Choose which posts of a channel are delivered into your session: all, or mentions only."},
		func(ctx context.Context, p messages.Principal, in channelSubscribeIn) (messages.Member, error) {
			return t.svc.ChannelSubscribe(ctx, p, in.Channel, in.Trigger)
		})
}
