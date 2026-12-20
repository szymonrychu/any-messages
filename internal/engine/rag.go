package engine

import (
	"context"
	"slices"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// RAGCursor returns the last event seq the mirror handled for tenant t. It is
// a trusted worker API: no principal or role check.
func (e *Engine) RAGCursor(ctx context.Context, t messages.TenantID) (seq int64, err error) {
	err = e.st.Read(ctx, func(tx *store.Tx) error {
		seq, err = tx.RAGCursor(ctx, t)
		return err
	})
	return seq, err
}

// SetRAGCursor stores the last event seq the mirror handled for tenant t. It
// is a trusted worker API.
func (e *Engine) SetRAGCursor(ctx context.Context, t messages.TenantID, seq int64) error {
	return e.st.Tx(ctx, func(tx *store.Tx) error { return tx.SetRAGCursor(ctx, t, seq) })
}

// PendingEvents returns at most limit events after seq, in seq order. Seqs
// come from the row-locked tenant counter, so they commit in order and no
// settle window is needed (D5). It is a trusted worker API.
func (e *Engine) PendingEvents(ctx context.Context, t messages.TenantID, after int64, limit int) (out []store.Event, err error) {
	err = e.st.Read(ctx, func(tx *store.Tx) error {
		out, err = tx.Events(ctx, t, store.EventQuery{After: after, Limit: limit})
		return err
	})
	return out, err
}

// Conversation returns channel id, as it is now, and every one of its
// messages oldest first; name is the one its event recorded. It is a trusted
// worker API.
func (e *Engine) Conversation(ctx context.Context, t messages.TenantID, id messages.ChannelID, name string) (c messages.Channel, out []messages.Message, err error) {
	err = e.st.Read(ctx, func(tx *store.Tx) error {
		if c, err = tx.ChannelByName(ctx, t, name); err != nil {
			return err
		}
		if c.ID != id {
			return messages.NotFound("channel %s", id)
		}
		out, err = tx.Messages(ctx, t, store.MessageQuery{ChannelIDs: []messages.ChannelID{id}})
		return err
	})
	slices.Reverse(out)
	return c, out, err
}
