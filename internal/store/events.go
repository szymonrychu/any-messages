package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// Event kinds.
const (
	EventMessagePosted     = "message_posted"
	EventChannelArchived   = "channel_archived"
	EventChannelUnarchived = "channel_unarchived"
)

// Event is one entry of the tenant's log. It names its channel by id and
// name, with no foreign key; MessageID is 0 for channel events.
type Event struct {
	Seq         int64
	Kind        string
	ChannelID   messages.ChannelID
	ChannelName string
	MessageID   messages.MessageID
	Actor       string
	At          time.Time
}

// NextSeq allocates the tenant's next seq. The counter row stays locked until
// the transaction ends, so the seqs of a tenant commit in seq order.
func (tx *Tx) NextSeq(ctx context.Context, t messages.TenantID) (int64, error) {
	var seq int64
	err := tx.row(ctx, `INSERT INTO tenant_counters (tenant_id, next_seq) VALUES (?, 2)
		ON CONFLICT (tenant_id) DO UPDATE SET next_seq = tenant_counters.next_seq + 1
		RETURNING next_seq - 1`, t).Scan(&seq)
	return seq, err
}

// AppendEvent allocates a seq and appends e under it.
func (tx *Tx) AppendEvent(ctx context.Context, t messages.TenantID, e Event) (int64, error) {
	seq, err := tx.NextSeq(ctx, t)
	if err != nil {
		return 0, err
	}
	e.Seq = seq
	return seq, tx.InsertEvent(ctx, t, e)
}

// InsertEvent appends e under e.Seq, a seq the caller took with NextSeq, and
// queues the hint that events committed.
func (tx *Tx) InsertEvent(ctx context.Context, t messages.TenantID, e Event) error {
	msg := sql.NullInt64{Int64: int64(e.MessageID), Valid: e.MessageID != 0}
	_, err := tx.exec(ctx, `INSERT INTO events (tenant_id, seq, kind, channel_id, channel_name, message_id, actor)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, t, e.Seq, e.Kind, e.ChannelID, e.ChannelName, msg, e.Actor)
	if err != nil {
		return err
	}
	return tx.notify(ctx)
}

// EventQuery narrows Events; zero values mean any (Limit: all).
type EventQuery struct {
	After int64 // seq strictly greater
	Limit int   // at most this many
}

// Events returns the tenant's events after q.After in ascending seq.
func (tx *Tx) Events(ctx context.Context, t messages.TenantID, q EventQuery) ([]Event, error) {
	stmt := `SELECT seq, kind, channel_id, channel_name, message_id, actor, at FROM events
		WHERE tenant_id = ? AND seq > ? ORDER BY seq`
	args := []any{t, q.After}
	if q.Limit > 0 {
		stmt, args = stmt+` LIMIT ?`, append(args, q.Limit)
	}
	return collect(ctx, tx, func(r scanner) (Event, error) {
		var e Event
		var msg sql.NullInt64
		err := r.Scan(&e.Seq, &e.Kind, &e.ChannelID, &e.ChannelName, &msg, &e.Actor, ts{&e.At})
		e.MessageID = messages.MessageID(msg.Int64)
		return e, err
	}, stmt, args...)
}
