package store

import (
	"context"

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
