package engine

import (
	"context"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// ChannelMark sets p's read mark in channel to cursor.
func (e *Engine) ChannelMark(ctx context.Context, p messages.Principal, channel string, cursor messages.Cursor) error {
	return e.write(ctx, p, messages.RoleMember, func(tx *store.Tx) error {
		c, err := e.channel(ctx, tx, p, channel)
		if err != nil {
			return err
		}
		return tx.SetReadCursor(ctx, p.TenantID, c.ID, p.MemberID(), int64(cursor))
	})
}

// UnreadSummary counts, per channel p may read, the messages others posted
// after p's mark and how many mention p; mentionsOnly counts mentions only.
// It returns no bodies.
func (e *Engine) UnreadSummary(ctx context.Context, p messages.Principal, mentionsOnly bool) (out []messages.Unread, err error) {
	err = e.read(ctx, p, messages.RoleRead, func(tx *store.Tx) error {
		ids, err := e.channelIDs(ctx, tx, p, nil)
		if err != nil {
			return err
		}
		out, err = tx.Unread(ctx, p.TenantID, ids, p.MemberID(), mentionsOnly)
		return err
	})
	return out, err
}
