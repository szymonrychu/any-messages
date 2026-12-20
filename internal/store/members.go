package store

import (
	"context"
	"strings"

	"github.com/szymonrychu/any-messages/internal/messages"
)

const memberCols = `member_id, name, kind, trigger`

func scanMember(r scanner) (messages.Member, error) {
	var m messages.Member
	return m, r.Scan(&m.ID, &m.Name, &m.Kind, &m.Trigger)
}

// InviteMember records m as a member of channel ch with its trigger, bringing
// back a removed one.
func (tx *Tx) InviteMember(ctx context.Context, t messages.TenantID, ch messages.ChannelID, m messages.Member) (messages.Member, error) {
	return scanMember(tx.row(ctx, `INSERT INTO members (tenant_id, channel_id, member_id, name, kind, trigger) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (tenant_id, channel_id, member_id) DO UPDATE SET trigger = excluded.trigger, removed_at = NULL
		RETURNING `+memberCols, t, ch, m.ID, m.Name, m.Kind, m.Trigger))
}

// RemoveMember marks a current member removed; anyone else is
// messages.ErrNotFound.
func (tx *Tx) RemoveMember(ctx context.Context, t messages.TenantID, ch messages.ChannelID, member string) error {
	n, err := tx.exec(ctx, `UPDATE members SET removed_at = {now}
		WHERE tenant_id = ? AND channel_id = ? AND member_id = ? AND removed_at IS NULL`, t, ch, member)
	if err == nil && n == 0 {
		return messages.NotFound("member %s", member)
	}
	return err
}

// TouchMember records m as a member of channel ch unless it already is or
// was removed, and refreshes its name.
func (tx *Tx) TouchMember(ctx context.Context, t messages.TenantID, ch messages.ChannelID, m messages.Member) error {
	_, err := tx.exec(ctx, `INSERT INTO members (tenant_id, channel_id, member_id, name, kind) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (tenant_id, channel_id, member_id) DO UPDATE SET name = excluded.name`, t, ch, m.ID, m.Name, m.Kind)
	return err
}

// SetTrigger sets the trigger of a current member, recording it first when
// it is not one yet; a removed member is messages.ErrNotFound.
func (tx *Tx) SetTrigger(ctx context.Context, t messages.TenantID, ch messages.ChannelID, m messages.Member) (messages.Member, error) {
	out, err := scanMember(tx.row(ctx, `INSERT INTO members (tenant_id, channel_id, member_id, name, kind, trigger) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (tenant_id, channel_id, member_id) DO UPDATE SET trigger = excluded.trigger, name = excluded.name
		WHERE members.removed_at IS NULL RETURNING `+memberCols, t, ch, m.ID, m.Name, m.Kind, m.Trigger))
	return out, notFound(err, messages.NotFound("member %s", m.ID))
}

// Members lists the current members of channel ch by id.
func (tx *Tx) Members(ctx context.Context, t messages.TenantID, ch messages.ChannelID) ([]messages.Member, error) {
	return collect(ctx, tx, scanMember, `SELECT `+memberCols+` FROM members
		WHERE tenant_id = ? AND channel_id = ? AND removed_at IS NULL ORDER BY member_id`, t, ch)
}

// KnownMember returns member as recorded in any channel of the tenant, else
// messages.ErrNotFound.
func (tx *Tx) KnownMember(ctx context.Context, t messages.TenantID, member string) (messages.Member, error) {
	m, err := scanMember(tx.row(ctx, `SELECT `+memberCols+` FROM members WHERE tenant_id = ? AND member_id = ?
		ORDER BY first_seen DESC LIMIT 1`, t, member))
	return m, notFound(err, messages.NotFound("member %s", member))
}

// SetReadCursor stores seq as member's read mark in channel ch.
func (tx *Tx) SetReadCursor(ctx context.Context, t messages.TenantID, ch messages.ChannelID, member string, seq int64) error {
	_, err := tx.exec(ctx, `INSERT INTO read_cursors (tenant_id, channel_id, member_id, seq) VALUES (?, ?, ?, ?)
		ON CONFLICT (tenant_id, channel_id, member_id) DO UPDATE SET seq = excluded.seq`, t, ch, member, seq)
	return err
}

// Unread counts, per channel of chs by name, the messages after member's read
// mark that others posted, and those of them mentioning member; mentionsOnly
// counts only those. Channels with nothing unread are left out.
func (tx *Tx) Unread(ctx context.Context, t messages.TenantID, chs []messages.ChannelID, member string, mentionsOnly bool) ([]messages.Unread, error) {
	if len(chs) == 0 {
		return nil, nil
	}
	mentioned := `m.mentions LIKE ? ESCAPE '\'`
	stmt := `SELECT c.name, COUNT(*), SUM(CASE WHEN ` + mentioned + ` THEN 1 ELSE 0 END)
		FROM messages m JOIN channels c ON c.tenant_id = m.tenant_id AND c.id = m.channel_id
		LEFT JOIN read_cursors r ON r.tenant_id = m.tenant_id AND r.channel_id = m.channel_id AND r.member_id = ?
		WHERE m.tenant_id = ? AND m.sender_id <> ? AND m.seq > COALESCE(r.seq, 0)
		AND m.channel_id IN (?` + strings.Repeat(", ?", len(chs)-1) + `)`
	pattern := mentionPattern(member)
	args := []any{pattern, member, t, member}
	for _, id := range chs {
		args = append(args, id)
	}
	if mentionsOnly {
		stmt, args = stmt+` AND `+mentioned, append(args, pattern)
	}
	return collect(ctx, tx, func(r scanner) (messages.Unread, error) {
		var u messages.Unread
		return u, r.Scan(&u.Channel, &u.Unread, &u.Mentions)
	}, stmt+` GROUP BY c.name ORDER BY c.name`, args...)
}

// IsMember reports whether member is a current member of channel ch.
func (tx *Tx) IsMember(ctx context.Context, t messages.TenantID, ch messages.ChannelID, member string) (bool, error) {
	var n int
	err := tx.row(ctx, `SELECT COUNT(*) FROM members WHERE tenant_id = ? AND channel_id = ? AND member_id = ? AND removed_at IS NULL`,
		t, ch, member).Scan(&n)
	return n > 0, err
}
