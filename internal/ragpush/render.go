package ragpush

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// MaxPart caps one uploaded document (D6); a longer conversation is split.
const MaxPart = 1 << 20

// File is one document to upload: its path in the collection, its markdown
// and its meta fields.
type File struct {
	Path string
	Body string
	Meta map[string]string
}

// Input is one channel and its whole conversation, oldest first.
type Input struct {
	Tenant   messages.TenantID
	Channel  messages.Channel
	Messages []messages.Message
}

// Render turns an archived channel into the documents of D16: one at
// channels/<channel-id>.md and, over MaxPart, parts 2 to n at
// channels/<channel-id>/part-<n>.md. Part 1 keeps the single path, so a
// conversation that grows past MaxPart and is archived again overwrites every
// document it had. A dm or an open channel renders nothing.
func Render(in Input) []File {
	c := in.Channel
	if c.Kind == messages.KindDM || c.State != messages.StateArchived {
		return nil
	}
	blocks := make([]string, len(in.Messages))
	for i, m := range in.Messages {
		blocks[i] = block(m)
	}
	var parts [][]string
	size := 0
	for _, b := range blocks {
		if len(parts) == 0 || size+len(b) > MaxPart-headerRoom {
			parts, size = append(parts, nil), 0
		}
		parts[len(parts)-1] = append(parts[len(parts)-1], b)
		size += len(b)
	}
	if len(parts) == 0 {
		parts = [][]string{nil}
	}
	meta := map[string]string{"msg_tenant": string(in.Tenant), "msg_channel": c.ID.String(), "msg_channel_name": c.Name}
	out := make([]File, len(parts))
	for i, p := range parts {
		path := "channels/" + c.ID.String() + ".md"
		part := ""
		if i > 0 {
			path = fmt.Sprintf("channels/%s/part-%d.md", c.ID, i+1)
		}
		if len(parts) > 1 {
			part = fmt.Sprintf("- Part: %d of %d\n", i+1, len(parts))
		}
		out[i] = File{Path: path, Body: header(in, part) + strings.Join(p, ""), Meta: meta}
	}
	return out
}

// headerRoom is kept free in every part for its header.
const headerRoom = 4 << 10

func header(in Input, part string) string {
	c := in.Channel
	var b strings.Builder
	fmt.Fprintf(&b, "# Channel %s\n\n", c.Name)
	fmt.Fprintf(&b, "- Channel: %s\n- Id: %s\n- Tenant: %s\n", c.Name, c.ID, in.Tenant)
	if c.Topic != "" {
		fmt.Fprintf(&b, "- Topic: %s\n", oneLine(c.Topic))
	}
	fmt.Fprintf(&b, "- Created: %s\n", stamp(c.CreatedAt))
	if c.ArchivedAt != nil {
		fmt.Fprintf(&b, "- Archived: %s\n", stamp(*c.ArchivedAt))
	}
	fmt.Fprintf(&b, "- Messages: %d\n%s", len(in.Messages), part)
	return b.String()
}

type line struct {
	ID       messages.MessageID `json:"id"`
	From     string             `json:"from"`
	Kind     string             `json:"kind"`
	At       string             `json:"at"`
	ReplyTo  string             `json:"reply_to"`
	Mentions []string           `json:"mentions"`
	Hop      int                `json:"hop"`
}

func block(m messages.Message) string {
	l := line{ID: m.ID, From: m.SenderName, Kind: m.SenderKind, At: stamp(m.CreatedAt), Mentions: m.Mentions, Hop: m.Hop}
	if m.ReplyTo != 0 {
		l.ReplyTo = m.ReplyTo.String()
	}
	if l.Mentions == nil {
		l.Mentions = []string{}
	}
	j, _ := json.Marshal(l)
	return fmt.Sprintf("\n### %s %s %s\n\n```jsonl\n%s\n```\n\n%s\n", m.ID, m.SenderName, stamp(m.CreatedAt), j, m.Body)
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
