package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
)

const channelCols = `id, name, topic, state, kind, created_by, created_at, archived_at, creator_id, members_only`

func scanChannel(r scanner) (messages.Channel, error) {
	var c messages.Channel
	var at nullTS
	err := r.Scan(&c.ID, &c.Name, &c.Topic, &c.State, &c.Kind, &c.CreatedBy, ts{&c.CreatedAt}, &at, &c.CreatorID, &c.MembersOnly)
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
	out, err := scanChannel(tx.row(ctx, `INSERT INTO channels (tenant_id, name, topic, kind, created_by, creator_id, members_only)
		VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING `+channelCols, t, c.Name, c.Topic, c.Kind, c.CreatedBy, c.CreatorID, c.MembersOnly))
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

// Channels lists by name the tenant's open-to-all channels and the dms and
// members-only channels member is a current member of, or every channel when
// all is set, archived ones only when asked.
func (tx *Tx) Channels(ctx context.Context, t messages.TenantID, member string, all, includeArchived bool) ([]messages.Channel, error) {
	return collect(ctx, tx, scanChannel, `SELECT `+channelCols+` FROM channels c
		WHERE tenant_id = ? AND (? OR state = 'open') AND (? OR (kind = 'channel' AND NOT members_only) OR EXISTS (SELECT 1 FROM members b
			WHERE b.tenant_id = c.tenant_id AND b.channel_id = c.id AND b.member_id = ? AND b.removed_at IS NULL))
		ORDER BY name`, t, includeArchived, all, member)
}

// SetChannelState moves a channel to state, stamping archived_at on archive
// and clearing it on unarchive.
func (tx *Tx) SetChannelState(ctx context.Context, t messages.TenantID, id messages.ChannelID, state string) (messages.Channel, error) {
	return scanChannel(tx.row(ctx, `UPDATE channels SET state = ?,
		archived_at = CASE WHEN ? = 'archived' THEN {now} ELSE NULL END
		WHERE tenant_id = ? AND id = ? RETURNING `+channelCols, state, state, t, id))
}

// SetChannelTopic replaces the topic of a channel.
func (tx *Tx) SetChannelTopic(ctx context.Context, t messages.TenantID, id messages.ChannelID, topic string) (messages.Channel, error) {
	return scanChannel(tx.row(ctx, `UPDATE channels SET topic = ? WHERE tenant_id = ? AND id = ? RETURNING `+channelCols, topic, t, id))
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
// returns m as stored, its Cursor the seq. A non-empty m.IdemKey already stored
// in c is messages.ErrExists.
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
	if err := tx.row(ctx, `INSERT INTO messages (tenant_id, channel_id, seq, sender_kind, sender_id, sender_name, sender_admin, body, reply_to, mentions, hop, idem_key)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		t, c.ID, seq, m.SenderKind, m.SenderID, m.SenderName, m.SenderAdmin, m.Body, reply, string(mentions), m.Hop, m.IdemKey).Scan(&id); err != nil {
		if isUnique(err) {
			return m, messages.Exists("message %s", m.IdemKey)
		}
		return m, err
	}
	if err := tx.InsertEvent(ctx, t, Event{Seq: seq, Kind: EventMessagePosted, ChannelID: c.ID, ChannelName: c.Name, MessageID: id, Actor: m.SenderName}); err != nil {
		return m, err
	}
	return tx.Message(ctx, t, id)
}

// MessageByKey returns the message of channel ch stored under idemKey, else
// messages.ErrNotFound.
func (tx *Tx) MessageByKey(ctx context.Context, t messages.TenantID, ch messages.ChannelID, idemKey string) (messages.Message, error) {
	m, err := scanMessage(tx.row(ctx, `SELECT `+messageCols+` FROM messages m
		JOIN channels c ON c.tenant_id = m.tenant_id AND c.id = m.channel_id
		WHERE m.tenant_id = ? AND m.channel_id = ? AND m.idem_key = ?`, t, ch, idemKey))
	return m, notFound(err, messages.NotFound("message %s", idemKey))
}

// Message returns one message, else messages.ErrNotFound.
func (tx *Tx) Message(ctx context.Context, t messages.TenantID, id messages.MessageID) (messages.Message, error) {
	m, err := scanMessage(tx.row(ctx, `SELECT `+messageCols+` FROM messages m
		JOIN channels c ON c.tenant_id = m.tenant_id AND c.id = m.channel_id
		WHERE m.tenant_id = ? AND m.id = ?`, t, id))
	return m, notFound(err, messages.NotFound("message %s", id))
}

// MessageQuery narrows Messages; zero values mean any.
type MessageQuery struct {
	ChannelIDs []messages.ChannelID // required: the channels to read
	Sender     string               // sender id or name
	Mention    string               // a member id the message mentions
	Thread     messages.MessageID   // the root and its replies
	RootsOnly  bool                 // no replies
	After      int64                // seq strictly greater, oldest first
	Forward    bool                 // oldest first after After, also when it is 0
	Before     int64                // seq strictly smaller, newest first
	Limit      int
}

// Messages returns the messages matching q: oldest first after q.After, else
// newest first.
func (tx *Tx) Messages(ctx context.Context, t messages.TenantID, q MessageQuery) ([]messages.Message, error) {
	if len(q.ChannelIDs) == 0 {
		return nil, nil
	}
	stmt := `SELECT ` + messageCols + ` FROM messages m JOIN channels c ON c.tenant_id = m.tenant_id AND c.id = m.channel_id
		WHERE m.tenant_id = ? AND m.channel_id IN (?` + strings.Repeat(", ?", len(q.ChannelIDs)-1) + `)`
	args := []any{t}
	for _, id := range q.ChannelIDs {
		args = append(args, id)
	}
	if q.Sender != "" {
		stmt, args = stmt+` AND (m.sender_id = ? OR m.sender_name = ?)`, append(args, q.Sender, q.Sender)
	}
	if q.Mention != "" {
		stmt, args = stmt+` AND m.mentions LIKE ? ESCAPE '\'`, append(args, mentionPattern(q.Mention))
	}
	if q.Thread != 0 {
		stmt, args = stmt+` AND (m.id = ? OR m.reply_to = ?)`, append(args, q.Thread, q.Thread)
	}
	if q.RootsOnly {
		stmt += ` AND m.reply_to IS NULL`
	}
	if q.Before > 0 {
		stmt, args = stmt+` AND m.seq < ?`, append(args, q.Before)
	}
	if q.After > 0 || q.Forward {
		stmt, args = stmt+` AND m.seq > ? ORDER BY m.seq`, append(args, q.After)
	} else {
		stmt += ` ORDER BY m.seq DESC`
	}
	if q.Limit > 0 {
		stmt, args = stmt+` LIMIT ?`, append(args, q.Limit)
	}
	return collect(ctx, tx, scanMessage, stmt, args...)
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// mentionPattern is the LIKE pattern of a mentions column naming member.
func mentionPattern(member string) string {
	quoted, _ := json.Marshal(member)
	return "%" + likeEscaper.Replace(string(quoted)) + "%"
}

// Head is the tenant's last committed event seq, 0 when there is none.
func (tx *Tx) Head(ctx context.Context, t messages.TenantID) (int64, error) {
	var seq int64
	err := tx.row(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events WHERE tenant_id = ?`, t).Scan(&seq)
	return seq, err
}

// PostCounts are a sender's recent posts in a channel: how many in the last
// minute, and whether one in the last ten minutes had body.
func (tx *Tx) PostCounts(ctx context.Context, t messages.TenantID, ch messages.ChannelID, sender, body string) (lastMinute int, repeat bool, err error) {
	err = tx.row(ctx, `SELECT COALESCE(SUM(CASE WHEN created_at > `+tx.ago(60)+` THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN body = ? THEN 1 ELSE 0 END), 0) > 0
		FROM messages WHERE tenant_id = ? AND channel_id = ? AND sender_id = ? AND created_at > `+tx.ago(600),
		body, t, ch, sender).Scan(&lastMinute, &repeat)
	return lastMinute, repeat, err
}

// ago is the database time seconds ago, comparable with a created_at column.
func (tx *Tx) ago(seconds int) string {
	if tx.pg {
		return fmt.Sprintf("now() - interval '%d seconds'", seconds)
	}
	return fmt.Sprintf("strftime('%%Y-%%m-%%dT%%H:%%M:%%fZ', 'now', '-%d seconds')", seconds)
}
