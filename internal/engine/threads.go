package engine

import (
	"context"
	"fmt"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// ThreadGet returns the message id of channel and a page of its replies,
// oldest first, after f.After when set.
func (e *Engine) ThreadGet(ctx context.Context, p messages.Principal, channel string, id messages.MessageID, f messages.Filter) (out messages.Thread, err error) {
	err = e.read(ctx, p, messages.RoleRead, func(tx *store.Tx) error {
		c, err := e.channel(ctx, tx, p, channel)
		if err != nil {
			return err
		}
		if out.Root, err = tx.Message(ctx, p.TenantID, id); err != nil {
			return err
		}
		if out.Root.ChannelID != c.ID {
			return messages.Refused(messages.ErrInvalid, fmt.Sprintf("invalid input: %s is not a message of %s", id, channel))
		}
		f.Channels, f.Thread, f.Before = []string{channel}, id, 0
		f.After = max(f.After, out.Root.Cursor)
		out.Page, err = e.query(ctx, tx, p, f, false)
		return err
	})
	if err != nil {
		return out, err
	}
	return out, e.touch(ctx, p, []string{channel})
}
