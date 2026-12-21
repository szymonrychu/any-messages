// Package messagestest holds test doubles of messages.Service.
package messagestest

import (
	"context"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// Fake is a messages.Service whose methods call the function field of the
// same name plus Func. A method with no function set answers
// ErrNotImplemented, so a test sets only what it uses.
type Fake struct {
	RolesFunc            func(context.Context, messages.Principal) ([]messages.Role, error)
	ChannelListFunc      func(context.Context, messages.Principal, bool) ([]messages.Channel, error)
	ChannelHistoryFunc   func(context.Context, messages.Principal, messages.Filter) (messages.Page, error)
	MessageWaitFunc      func(context.Context, messages.Principal, messages.Filter, time.Duration) (messages.Page, error)
	ChannelMembersFunc   func(context.Context, messages.Principal, string) ([]messages.Member, error)
	ThreadGetFunc        func(context.Context, messages.Principal, string, messages.MessageID, messages.Filter) (messages.Thread, error)
	UnreadSummaryFunc    func(context.Context, messages.Principal, bool) ([]messages.Unread, error)
	MessagePostFunc      func(context.Context, messages.Principal, messages.Post) (messages.Message, error)
	DMPostFunc           func(context.Context, messages.Principal, string, string) (messages.Message, error)
	ChannelMarkFunc      func(context.Context, messages.Principal, string, messages.Cursor) error
	ChannelSubscribeFunc func(context.Context, messages.Principal, string, string) (messages.Member, error)
	ChannelCreateFunc    func(context.Context, messages.Principal, string, string, *bool) (messages.Channel, error)
	ChannelSetTopicFunc  func(context.Context, messages.Principal, string, string) (messages.Channel, error)
	ChannelArchiveFunc   func(context.Context, messages.Principal, string) (messages.Channel, error)
	ChannelUnarchiveFunc func(context.Context, messages.Principal, string) (messages.Channel, error)
	ChannelInviteFunc    func(context.Context, messages.Principal, string, string, string) (messages.Member, error)
	ChannelRemoveFunc    func(context.Context, messages.Principal, string, string) error
}

var _ messages.Service = (*Fake)(nil)

// Roles calls RolesFunc.
func (s *Fake) Roles(ctx context.Context, p messages.Principal) ([]messages.Role, error) {
	if s.RolesFunc == nil {
		return nil, messages.ErrNotImplemented
	}
	return s.RolesFunc(ctx, p)
}

// ChannelList calls ChannelListFunc.
func (s *Fake) ChannelList(ctx context.Context, p messages.Principal, includeArchived bool) ([]messages.Channel, error) {
	if s.ChannelListFunc == nil {
		return nil, messages.ErrNotImplemented
	}
	return s.ChannelListFunc(ctx, p, includeArchived)
}

// ChannelHistory calls ChannelHistoryFunc.
func (s *Fake) ChannelHistory(ctx context.Context, p messages.Principal, f messages.Filter) (messages.Page, error) {
	if s.ChannelHistoryFunc == nil {
		return messages.Page{}, messages.ErrNotImplemented
	}
	return s.ChannelHistoryFunc(ctx, p, f)
}

// MessageWait calls MessageWaitFunc.
func (s *Fake) MessageWait(ctx context.Context, p messages.Principal, f messages.Filter, timeout time.Duration) (messages.Page, error) {
	if s.MessageWaitFunc == nil {
		return messages.Page{}, messages.ErrNotImplemented
	}
	return s.MessageWaitFunc(ctx, p, f, timeout)
}

// ChannelMembers calls ChannelMembersFunc.
func (s *Fake) ChannelMembers(ctx context.Context, p messages.Principal, channel string) ([]messages.Member, error) {
	if s.ChannelMembersFunc == nil {
		return nil, messages.ErrNotImplemented
	}
	return s.ChannelMembersFunc(ctx, p, channel)
}

// ThreadGet calls ThreadGetFunc.
func (s *Fake) ThreadGet(ctx context.Context, p messages.Principal, channel string, id messages.MessageID, f messages.Filter) (messages.Thread, error) {
	if s.ThreadGetFunc == nil {
		return messages.Thread{}, messages.ErrNotImplemented
	}
	return s.ThreadGetFunc(ctx, p, channel, id, f)
}

// UnreadSummary calls UnreadSummaryFunc.
func (s *Fake) UnreadSummary(ctx context.Context, p messages.Principal, mentionsOnly bool) ([]messages.Unread, error) {
	if s.UnreadSummaryFunc == nil {
		return nil, messages.ErrNotImplemented
	}
	return s.UnreadSummaryFunc(ctx, p, mentionsOnly)
}

// MessagePost calls MessagePostFunc.
func (s *Fake) MessagePost(ctx context.Context, p messages.Principal, in messages.Post) (messages.Message, error) {
	if s.MessagePostFunc == nil {
		return messages.Message{}, messages.ErrNotImplemented
	}
	return s.MessagePostFunc(ctx, p, in)
}

// DMPost calls DMPostFunc.
func (s *Fake) DMPost(ctx context.Context, p messages.Principal, member, body string) (messages.Message, error) {
	if s.DMPostFunc == nil {
		return messages.Message{}, messages.ErrNotImplemented
	}
	return s.DMPostFunc(ctx, p, member, body)
}

// ChannelMark calls ChannelMarkFunc.
func (s *Fake) ChannelMark(ctx context.Context, p messages.Principal, channel string, cursor messages.Cursor) error {
	if s.ChannelMarkFunc == nil {
		return messages.ErrNotImplemented
	}
	return s.ChannelMarkFunc(ctx, p, channel, cursor)
}

// ChannelSubscribe calls ChannelSubscribeFunc.
func (s *Fake) ChannelSubscribe(ctx context.Context, p messages.Principal, channel, trigger string) (messages.Member, error) {
	if s.ChannelSubscribeFunc == nil {
		return messages.Member{}, messages.ErrNotImplemented
	}
	return s.ChannelSubscribeFunc(ctx, p, channel, trigger)
}

// ChannelCreate calls ChannelCreateFunc.
func (s *Fake) ChannelCreate(ctx context.Context, p messages.Principal, name, topic string, membersOnly *bool) (messages.Channel, error) {
	if s.ChannelCreateFunc == nil {
		return messages.Channel{}, messages.ErrNotImplemented
	}
	return s.ChannelCreateFunc(ctx, p, name, topic, membersOnly)
}

// ChannelSetTopic calls ChannelSetTopicFunc.
func (s *Fake) ChannelSetTopic(ctx context.Context, p messages.Principal, name, topic string) (messages.Channel, error) {
	if s.ChannelSetTopicFunc == nil {
		return messages.Channel{}, messages.ErrNotImplemented
	}
	return s.ChannelSetTopicFunc(ctx, p, name, topic)
}

// ChannelArchive calls ChannelArchiveFunc.
func (s *Fake) ChannelArchive(ctx context.Context, p messages.Principal, name string) (messages.Channel, error) {
	if s.ChannelArchiveFunc == nil {
		return messages.Channel{}, messages.ErrNotImplemented
	}
	return s.ChannelArchiveFunc(ctx, p, name)
}

// ChannelUnarchive calls ChannelUnarchiveFunc.
func (s *Fake) ChannelUnarchive(ctx context.Context, p messages.Principal, name string) (messages.Channel, error) {
	if s.ChannelUnarchiveFunc == nil {
		return messages.Channel{}, messages.ErrNotImplemented
	}
	return s.ChannelUnarchiveFunc(ctx, p, name)
}

// ChannelInvite calls ChannelInviteFunc.
func (s *Fake) ChannelInvite(ctx context.Context, p messages.Principal, channel, session, trigger string) (messages.Member, error) {
	if s.ChannelInviteFunc == nil {
		return messages.Member{}, messages.ErrNotImplemented
	}
	return s.ChannelInviteFunc(ctx, p, channel, session, trigger)
}

// ChannelRemove calls ChannelRemoveFunc.
func (s *Fake) ChannelRemove(ctx context.Context, p messages.Principal, channel, member string) error {
	if s.ChannelRemoveFunc == nil {
		return messages.ErrNotImplemented
	}
	return s.ChannelRemoveFunc(ctx, p, channel, member)
}
