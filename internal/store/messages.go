package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
)

const channelCols = `id, name, topic, state, kind, created_by, created_at, archived_at`

func scanChannel(r scanner) (messages.Channel, error) {
	var c messages.Channel
	var at nullTS
	err := r.Scan(&c.ID, &c.Name, &c.Topic, &c.State, &c.Kind, &c.CreatedBy, ts{&c.CreatedAt}, &at)
	if at.Valid {
		c.ArchivedAt = &at.T
	}
	return c, err
}

// nullTS scans a nullable timestamp of either dialect.
type nullTS struct {
	T     time.Time
	Valid bool
}

func (n *nullTS) Scan(v any) error {
	n.Valid = v != nil
	if v == nil {
		return nil
	}
	return ts{&n.T}.Scan(v)
}

// InsertChannel stores a new open channel; a taken name is messages.ErrExists.
func (tx *Tx) InsertChannel(ctx context.Context, t messages.TenantID, c messages.Channel) (messages.Channel, error) {
	out, err := scanChannel(tx.row(ctx, `INSERT INTO channels (tenant_id, name, topic, kind, created_by)
		VALUES (?, ?, ?, ?, ?) RETURNING `+channelCols, t, c.Name, c.Topic, c.Kind, c.CreatedBy))
	if isUnique(err) {
		return out, messages.Exists("channel %s", c.Name)
	}
	return out, err
}

// ChannelByName returns the channel called name, else messages.ErrNotFound.
func (tx *Tx) ChannelByName(ctx context.Context, t messages.TenantID, name string) (messages.Channel, error) {
	c, err := scanChannel(tx.row(ctx, `SELECT `+channelCols+` FROM channels WHERE tenant_id = ? AND name = ?`, t, name))
	return c, notFound(err, messages.NotFound("channel %s", name))
}

// Channels lists the tenant's channels of kind channel by name, archived ones
// only when asked.
func (tx *Tx) Channels(ctx context.Context, t messages.TenantID, includeArchived bool) ([]messages.Channel, error) {
	return collect(ctx, tx, scanChannel, `SELECT `+channelCols+` FROM channels
		WHERE tenant_id = ? AND kind = 'channel' AND (? OR state = 'open') ORDER BY name`, t, includeArchived)
}

// SetChannelState moves a channel to state, stamping archived_at on archive
// and clearing it on unarchive.
func (tx *Tx) SetChannelState(ctx context.Context, t messages.TenantID, id messages.ChannelID, state string) (messages.Channel, error) {
	return scanChannel(tx.row(ctx, `UPDATE channels SET state = ?,
		archived_at = CASE WHEN ? = 'archived' THEN {now} ELSE NULL END
		WHERE tenant_id = ? AND id = ? RETURNING `+channelCols, state, state, t, id))
}

const messageCols = `m.id, m.seq, m.channel_id, c.name, m.sender_kind, m.sender_id, m.sender_name, m.sender_admin,
	m.body, m.reply_to, m.mentions, m.hop, m.created_at,
	(SELECT count(*) FROM messages r WHERE r.tenant_id = m.tenant_id AND r.reply_to = m.id)`

func scanMessage(r scanner) (messages.Message, error) {
	var m messages.Message
	var reply sql.NullInt64
	var mentions string
	if err := r.Scan(&m.ID, &m.Cursor, &m.ChannelID, &m.Channel, &m.SenderKind, &m.SenderID, &m.SenderName, &m.SenderAdmin,
		&m.Body, &reply, &mentions, &m.Hop, ts{&m.CreatedAt}, &m.ReplyCount); err != nil {
		return m, err
	}
	m.ReplyTo = messages.MessageID(reply.Int64)
	return m, json.Unmarshal([]byte(mentions), &m.Mentions)
}

// PostMessage stores m in channel c under a new seq and appends its
// message_posted event under the same seq, in the caller's transaction. It
// returns m as stored, its Cursor the seq.
func (tx *Tx) PostMessage(ctx context.Context, t messages.TenantID, c messages.Channel, m messages.Message) (messages.Message, error) {
	seq, err := tx.NextSeq(ctx, t)
	if err != nil {
		return m, err
	}
	mentions, err := json.Marshal(append([]string{}, m.Mentions...))
	if err != nil {
		return m, err
	}
	reply := sql.NullInt64{Int64: int64(m.ReplyTo), Valid: m.ReplyTo != 0}
	var id messages.MessageID
	if err := tx.row(ctx, `INSERT INTO messages (tenant_id, channel_id, seq, sender_kind, sender_id, sender_name, sender_admin, body, reply_to, mentions, hop)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		t, c.ID, seq, m.SenderKind, m.SenderID, m.SenderName, m.SenderAdmin, m.Body, reply, string(mentions), m.Hop).Scan(&id); err != nil {
		return m, err
	}
	if err := tx.InsertEvent(ctx, t, Event{Seq: seq, Kind: EventMessagePosted, ChannelID: c.ID, ChannelName: c.Name, MessageID: id, Actor: m.SenderName}); err != nil {
		return m, err
	}
	return tx.Message(ctx, t, id)
}

// Message returns one message, else messages.ErrNotFound.
func (tx *Tx) Message(ctx context.Context, t messages.TenantID, id messages.MessageID) (messages.Message, error) {
	m, err := scanMessage(tx.row(ctx, `SELECT `+messageCols+` FROM messages m
		JOIN channels c ON c.tenant_id = m.tenant_id AND c.id = m.channel_id
		WHERE m.tenant_id = ? AND m.id = ?`, t, id))
	return m, notFound(err, messages.NotFound("message %s", id))
}
