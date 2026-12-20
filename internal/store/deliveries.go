package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// stamp is t as the deliveries columns hold it: a time on Postgres, fixed
// width UTC text on SQLite, so text comparisons order like times.
func (tx *Tx) stamp(t time.Time) any {
	if tx.pg {
		return t.UTC()
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// LockTenant holds the tenant's counter row until the transaction ends, so no
// post of the tenant is in flight while it runs.
func (tx *Tx) LockTenant(ctx context.Context, t messages.TenantID) error {
	_, err := tx.exec(ctx, `UPDATE tenant_counters SET next_seq = next_seq WHERE tenant_id = ?`, t)
	return err
}

// MarkPending records post m of channel c as pending for every current
// session member it is for: anyone but its sender, in a dm or for a member
// with trigger all or one it mentions. A row already pending keeps its start.
func (tx *Tx) MarkPending(ctx context.Context, t messages.TenantID, c messages.Channel, m messages.Message) error {
	cond := `? OR trigger = 'all'`
	args := []any{int64(m.Cursor), t, c.ID, m.SenderID, c.Kind == messages.KindDM}
	if len(m.Mentions) > 0 {
		cond += ` OR member_id IN (?` + strings.Repeat(", ?", len(m.Mentions)-1) + `)`
		for _, id := range m.Mentions {
			args = append(args, id)
		}
	}
	_, err := tx.exec(ctx, `INSERT INTO deliveries (tenant_id, channel_id, member_id, pending_from_seq)
		SELECT tenant_id, channel_id, member_id, ? FROM members
		WHERE tenant_id = ? AND channel_id = ? AND removed_at IS NULL AND member_id LIKE 'session:%' AND member_id <> ? AND (`+cond+`)
		ON CONFLICT (tenant_id, channel_id, member_id) DO UPDATE SET pending_from_seq =
			CASE WHEN deliveries.pending_from_seq = 0 THEN excluded.pending_from_seq ELSE deliveries.pending_from_seq END`, args...)
	return err
}

// Due is a pending delivery to a current session member.
type Due struct {
	Channel     messages.Channel
	Member      string
	Trigger     string
	PendingFrom int64
	LastSentAt  *time.Time
}

// DueDeliveries lists the tenant's pending deliveries to current members.
func (tx *Tx) DueDeliveries(ctx context.Context, t messages.TenantID) ([]Due, error) {
	return collect(ctx, tx, func(r scanner) (Due, error) {
		var d Due
		var at nullTS
		var archived nullTS
		err := r.Scan(&d.Member, &d.Trigger, &d.PendingFrom, &at, &d.Channel.ID, &d.Channel.Name, &d.Channel.Topic, &d.Channel.State,
			&d.Channel.Kind, &d.Channel.CreatedBy, ts{&d.Channel.CreatedAt}, &archived, &d.Channel.CreatorID, &d.Channel.MembersOnly)
		if at.Valid {
			d.LastSentAt = &at.T
		}
		if archived.Valid {
			d.Channel.ArchivedAt = &archived.T
		}
		return d, err
	}, `SELECT d.member_id, b.trigger, d.pending_from_seq, d.last_sent_at, c.id, c.name, c.topic, c.state, c.kind, c.created_by, c.created_at, c.archived_at, c.creator_id, c.members_only
		FROM deliveries d
		JOIN members b ON b.tenant_id = d.tenant_id AND b.channel_id = d.channel_id AND b.member_id = d.member_id AND b.removed_at IS NULL
		JOIN channels c ON c.tenant_id = d.tenant_id AND c.id = d.channel_id
		WHERE d.tenant_id = ? AND d.pending_from_seq > 0 ORDER BY d.channel_id, d.member_id`, t)
}

// HourCount is how many deliveries member got in hour windows started after since.
func (tx *Tx) HourCount(ctx context.Context, t messages.TenantID, member string, since time.Time) (int, error) {
	var n int
	err := tx.row(ctx, `SELECT COALESCE(SUM(hour_count), 0) FROM deliveries WHERE tenant_id = ? AND member_id = ? AND hour_window_start > ?`,
		t, member, tx.stamp(since)).Scan(&n)
	return n, err
}

// DeliveryQuery selects the messages of one channel for one member: from seq
// From, not its own, below MaxHop, and only those mentioning it when
// MentionsOnly.
type DeliveryQuery struct {
	Channel      messages.ChannelID
	Member       string
	From         int64
	MaxHop       int
	MentionsOnly bool
}

func (q DeliveryQuery) where(after int64) (string, []any) {
	stmt := ` WHERE m.tenant_id = ? AND m.channel_id = ? AND m.seq >= ? AND m.seq > ? AND m.sender_id <> ? AND m.hop < ?`
	args := []any{q.Channel, q.From, after, q.Member, q.MaxHop}
	if q.MentionsOnly {
		stmt, args = stmt+` AND m.mentions LIKE ? ESCAPE '\'`, append(args, mentionPattern(q.Member))
	}
	return stmt, args
}

// DeliveryMessages returns the newest limit messages of q, oldest first, and
// how many matched in all.
func (tx *Tx) DeliveryMessages(ctx context.Context, t messages.TenantID, q DeliveryQuery, limit int) ([]messages.Message, int, error) {
	where, args := q.where(0)
	args = append([]any{t}, args...)
	var total int
	if err := tx.row(ctx, `SELECT count(*) FROM messages m`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	out, err := collect(ctx, tx, scanMessage, `SELECT `+messageCols+` FROM messages m
		JOIN channels c ON c.tenant_id = m.tenant_id AND c.id = m.channel_id`+where+` ORDER BY m.seq DESC LIMIT ?`, append(args, limit)...)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, total, err
}

// NextPending is the seq of the first message of q after seq after, 0 when
// there is none.
func (tx *Tx) NextPending(ctx context.Context, t messages.TenantID, q DeliveryQuery, after int64) (int64, error) {
	where, args := q.where(after)
	var seq sql.NullInt64
	err := tx.row(ctx, `SELECT MIN(m.seq) FROM messages m`+where, append([]any{t}, args...)...).Scan(&seq)
	return seq.Int64, err
}

// Attempt is one delivery call: when it was made, and when it succeeded the
// hop it carried and where its member's pending messages start now.
type Attempt struct {
	At          time.Time
	Sent        bool
	Hop         int
	PendingFrom int64
}

// RecordAttempt stamps an attempt on the delivery of channel ch to member and
// counts it in its hour window (a new one when the last started before
// windowStart); a sent one also sets its hop and pending start.
func (tx *Tx) RecordAttempt(ctx context.Context, t messages.TenantID, ch messages.ChannelID, member string, a Attempt, windowStart time.Time) error {
	fresh := `(hour_window_start IS NULL OR hour_window_start <= ?)`
	stmt := `UPDATE deliveries SET last_sent_at = ?,
		hour_count = CASE WHEN ` + fresh + ` THEN 1 ELSE hour_count + 1 END,
		hour_window_start = CASE WHEN ` + fresh + ` THEN ? ELSE hour_window_start END`
	at, ws := tx.stamp(a.At), tx.stamp(windowStart)
	args := []any{at, ws, ws, at}
	if a.Sent {
		stmt, args = stmt+`, last_hop = ?, pending_from_seq = ?`, append(args, a.Hop, a.PendingFrom)
	}
	_, err := tx.exec(ctx, stmt+` WHERE tenant_id = ? AND channel_id = ? AND member_id = ?`, append(args, t, ch, member)...)
	return err
}

// TurnHop is the hop of the last delivery to member sent after since, and
// whether there is one.
func (tx *Tx) TurnHop(ctx context.Context, t messages.TenantID, member string, since time.Time) (int, bool, error) {
	var hop int
	err := tx.row(ctx, `SELECT last_hop FROM deliveries WHERE tenant_id = ? AND member_id = ? AND last_sent_at > ?
		ORDER BY last_sent_at DESC LIMIT 1`, t, member, tx.stamp(since)).Scan(&hop)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return hop, err == nil, err
}
