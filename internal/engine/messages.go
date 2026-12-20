package engine

import (
	"context"
	"fmt"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// MessagePost posts in.Body to an open channel as p.
func (e *Engine) MessagePost(ctx context.Context, p messages.Principal, in messages.Post) (m messages.Message, err error) {
	err = e.write(ctx, p, messages.RoleMember, func(tx *store.Tx) error {
		c, err := tx.ChannelByName(ctx, p.TenantID, in.Channel)
		if err != nil {
			return err
		}
		if c.State == messages.StateArchived {
			return messages.Refused(messages.ErrConflict, fmt.Sprintf("conflict: channel %s is archived and read-only", c.Name))
		}
		name := p.Name
		if name == "" {
			name = p.Subject
		}
		m, err = tx.PostMessage(ctx, p.TenantID, c, messages.Message{
			SenderKind: p.SenderKind(), SenderID: p.MemberID(), SenderName: name, SenderAdmin: e.access(p.TenantID).Allows(p, messages.RoleAdmin),
			Body: in.Body, ReplyTo: in.ReplyTo, Mentions: in.Mentions,
		})
		return err
	})
	return m, err
}
