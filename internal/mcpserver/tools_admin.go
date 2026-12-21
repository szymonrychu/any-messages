package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/szymonrychu/any-messages/internal/messages"
)

type channelCreateIn struct {
	Name  string `json:"name" jsonschema:"lowercase letters, digits and single hyphens, 1 to 64 characters"`
	Topic string `json:"topic,omitempty" jsonschema:"what the channel is for"`
}

type channelNameIn struct {
	Name string `json:"name" jsonschema:"the channel name"`
}

type channelInviteIn struct {
	Channel string `json:"channel" jsonschema:"the channel name"`
	Session string `json:"session" jsonschema:"the kagent session id to invite"`
	Trigger string `json:"trigger,omitempty" jsonschema:"all or mention (default): which posts are delivered to the session"`
}

type channelRemoveIn struct {
	Channel string `json:"channel" jsonschema:"the channel name"`
	Member  string `json:"member" jsonschema:"the member id, as channel_members lists it"`
}

type removedOut struct {
	Channel string `json:"channel"`
	Member  string `json:"member"`
}

func registerAdmin(s *mcp.Server, t tools) {
	t.role = messages.RoleAdmin
	add(s, t, &mcp.Tool{Name: "channel_create", Description: "Open a new channel."},
		func(ctx context.Context, p messages.Principal, in channelCreateIn) (messages.Channel, error) {
			return t.svc.ChannelCreate(ctx, p, in.Name, in.Topic, nil)
		})
	add(s, t, &mcp.Tool{Name: "channel_archive", Description: "Archive a channel: it becomes read-only and its conversation is stored in any-rag."},
		func(ctx context.Context, p messages.Principal, in channelNameIn) (messages.Channel, error) {
			return t.svc.ChannelArchive(ctx, p, in.Name)
		})
	add(s, t, &mcp.Tool{Name: "channel_unarchive", Description: "Open an archived channel again."},
		func(ctx context.Context, p messages.Principal, in channelNameIn) (messages.Channel, error) {
			return t.svc.ChannelUnarchive(ctx, p, in.Name)
		})
	add(s, t, &mcp.Tool{Name: "channel_invite", Description: "Make a kagent session a member of a channel."},
		func(ctx context.Context, p messages.Principal, in channelInviteIn) (messages.Member, error) {
			return t.svc.ChannelInvite(ctx, p, in.Channel, in.Session, in.Trigger)
		})
	add(s, t, &mcp.Tool{Name: "channel_remove", Description: "End the membership of a member in a channel."},
		func(ctx context.Context, p messages.Principal, in channelRemoveIn) (removedOut, error) {
			return removedOut(in), t.svc.ChannelRemove(ctx, p, in.Channel, in.Member)
		})
}
