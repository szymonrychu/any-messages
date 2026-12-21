// Package messages is the domain model and the one seam (Service) of any-messages.
// It is pure: no I/O and no dependency on configuration.
package messages

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TenantID names one tenant.
type TenantID string

// Headers carrying the tenant and the agent on HTTP requests.
const (
	TenantHeader = "X-Any-Messages-Tenant"
	AgentHeader  = "X-Any-Messages-Agent"
)

// WildcardGroup in a principal file grants every group.
const WildcardGroup = "*"

// Principal is the authenticated caller.
type Principal struct {
	Subject string `json:"subject"`
	// Name is shown to people: the auth.agent_clients value, else
	// preferred_username, else Subject.
	Name string `json:"name,omitempty"`
	// Agent is the agent, only from a trusted login (C9).
	Agent string `json:"agent,omitempty"`
	// AgentClient is true when the token's azp is a key of auth.agent_clients,
	// also when the agent header is missing or bad (C9).
	AgentClient bool `json:"agent_client,omitempty"`
	// Service is true when the token's azp is listed in auth.service_clients;
	// it is never admin and never an agent.
	Service bool `json:"service,omitempty"`
	// ClientID is the azp of a service principal's token.
	ClientID  string   `json:"client_id,omitempty"`
	TenantID  TenantID `json:"tenant_id"`
	Groups    []string `json:"groups"`
	Admin     bool     `json:"admin"`
	AllGroups bool     `json:"-"` // set only by the local principal loader from "*"
	// Session is the kagent session of an agent principal, set only from an
	// actor token; Name is then "<namespace>/<agent>".
	Session  string `json:"session,omitempty"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// MemberID is how p is named as a channel member: "session:<id>" for a
// kagent session, else "user:<subject>".
func (p Principal) MemberID() string {
	if p.Session != "" {
		return "session:" + p.Session
	}
	return "user:" + p.Subject
}

// SenderKind is agent for a kagent session, helper for an agent client or a
// service principal, else person.
func (p Principal) SenderKind() string {
	switch {
	case p.Session != "":
		return SenderAgent
	case p.AgentClient || p.Service:
		return SenderHelper
	}
	return SenderPerson
}

// Whoami is a caller's view of itself: the principal as the server resolved it
// and the roles it holds.
type Whoami struct {
	Principal `json:",omitempty"`
	Roles     []Role `json:"roles"`
}

// By is how the caller is named in logs and events: "agents (implementor)"
// for an agent, "alice" for a person.
func (p Principal) By() string {
	by := p.Name
	if by == "" {
		by = p.Subject
	}
	if p.Agent != "" {
		by += " (" + p.Agent + ")"
	}
	return by
}

// ChannelID is a channel's id, "c<n>" on the wire.
type ChannelID int64

// MessageID is a message's id, "m<n>" on the wire.
type MessageID int64

// Cursor is a position in the tenant's event log, opaque on the wire. Zero is
// the start.
type Cursor int64

func (id ChannelID) String() string { return "c" + strconv.FormatInt(int64(id), 10) }
func (id MessageID) String() string { return "m" + strconv.FormatInt(int64(id), 10) }

// MarshalText writes "c<n>".
func (id ChannelID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

// UnmarshalText reads "c<n>".
func (id *ChannelID) UnmarshalText(b []byte) error {
	n, err := parseRef(string(b), "c")
	*id = ChannelID(n)
	return err
}

// MarshalText writes "m<n>".
func (id MessageID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

// UnmarshalText reads "m<n>".
func (id *MessageID) UnmarshalText(b []byte) error {
	n, err := parseRef(string(b), "m")
	*id = MessageID(n)
	return err
}

// ParseMessageID reads "m<n>".
func ParseMessageID(s string) (MessageID, error) {
	var id MessageID
	return id, id.UnmarshalText([]byte(s))
}

func parseRef(s, prefix string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(s, prefix), 10, 64)
	if !strings.HasPrefix(s, prefix) || err != nil || n <= 0 {
		return 0, Refused(ErrInvalid, fmt.Sprintf("invalid input: %q is not an id of the form %s<n>", s, prefix))
	}
	return n, nil
}

// String is the opaque form of c; "" for the start.
func (c Cursor) String() string {
	if c == 0 {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte("s" + strconv.FormatInt(int64(c), 10)))
}

// Explicit is the opaque form of c that names a position even for zero (the
// start of the log), which String writes as "" (none).
func (c Cursor) Explicit() string {
	return base64.RawURLEncoding.EncodeToString([]byte("s" + strconv.FormatInt(int64(c), 10)))
}

// MarshalText writes the explicit opaque form, so a cursor handed out at the
// start of the log still names a position.
func (c Cursor) MarshalText() ([]byte, error) { return []byte(c.Explicit()), nil }

// UnmarshalText reads the opaque form; "" is the start.
func (c *Cursor) UnmarshalText(b []byte) error {
	*c = 0
	if len(b) == 0 {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(string(b))
	n, perr := strconv.ParseInt(strings.TrimPrefix(string(raw), "s"), 10, 64)
	if err != nil || perr != nil || !strings.HasPrefix(string(raw), "s") || n < 0 {
		return Refused(ErrInvalid, fmt.Sprintf("invalid input: %q is not a cursor this service handed out", b))
	}
	*c = Cursor(n)
	return nil
}

// ParseCursor reads the opaque form; "" is the start.
func ParseCursor(s string) (Cursor, error) {
	var c Cursor
	return c, c.UnmarshalText([]byte(s))
}

// Channel kinds and states.
const (
	KindChannel = "channel"
	KindDM      = "dm"

	StateOpen     = "open"
	StateArchived = "archived"
)

// Member triggers: which posts are delivered to a member.
const (
	TriggerAll     = "all"
	TriggerMention = "mention"
)

// Sender kinds.
const (
	SenderPerson = "person"
	SenderHelper = "helper"
	SenderAgent  = "agent"
)

// Channel is one conversation of a tenant.
type Channel struct {
	ID         ChannelID  `json:"id"`
	Name       string     `json:"name"`
	Topic      string     `json:"topic"`
	State      string     `json:"state"`
	Kind       string     `json:"kind"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	ArchivedAt *time.Time `json:"archived_at"`
	// CreatorID is the subject of the principal that created the channel.
	CreatorID string `json:"creator_id"`
	// MembersOnly hides the channel from everyone but its members and an admin.
	MembersOnly bool `json:"members_only"`
}

// Message is one post. Cursor is the position of its post in the event log.
// IdemKey is the idempotency key it was posted under, never shown.
type Message struct {
	ID          MessageID `json:"id"`
	Cursor      Cursor    `json:"cursor"`
	ChannelID   ChannelID `json:"-"`
	Channel     string    `json:"channel"`
	SenderKind  string    `json:"sender_kind"`
	SenderID    string    `json:"sender_id"`
	SenderName  string    `json:"sender_name"`
	SenderAdmin bool      `json:"sender_admin"`
	Body        string    `json:"body"`
	ReplyTo     MessageID `json:"reply_to,omitempty"`
	Mentions    []string  `json:"mentions"`
	Hop         int       `json:"hop"`
	ReplyCount  int       `json:"reply_count"`
	CreatedAt   time.Time `json:"created_at"`
	IdemKey     string    `json:"-"`
}

// Member is one member of a channel.
type Member struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Trigger string `json:"trigger"`
}

// Post is the input of a post. The sender comes from the principal, never
// from here.
type Post struct {
	Channel  string    `json:"channel"`
	Body     string    `json:"body"`
	ReplyTo  MessageID `json:"reply_to,omitempty"`
	Mentions []string  `json:"mentions,omitempty"`
	// IdempotencyKey makes a post happen once per channel; only a service
	// principal may set it.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// Filter selects messages for every reader: history, wait, the stream and the
// CLI. Zero values mean any. Channels empty is every channel the caller may
// read; MentionsOnly keeps messages mentioning the caller; Thread keeps a root
// and its replies. After (the since cursor) reads forward from a cursor,
// Before reads back from one, neither reads the newest page.
type Filter struct {
	Channels     []string  `json:"channels,omitempty"`
	Sender       string    `json:"sender,omitempty"`
	MentionsOnly bool      `json:"mentions_only,omitempty"`
	Thread       MessageID `json:"thread,omitempty"`
	After        Cursor    `json:"after,omitempty"`
	// AfterSet says After was given, even as the zero cursor: reads go
	// forward from it instead of from the newest message or from now.
	AfterSet bool   `json:"-"`
	Before   Cursor `json:"before,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// Page is one read: the messages oldest first, the cursor to read on from and
// whether more matched than were returned. NextPollMS is set by a wait.
type Page struct {
	Items      []Message `json:"items"`
	NextCursor Cursor    `json:"next_cursor"`
	Truncated  bool      `json:"truncated"`
	NextPollMS int       `json:"next_poll_ms,omitempty"`
}

// Thread is a root message and a page of its replies.
type Thread struct {
	Root Message `json:"root"`
	Page
}

// Unread is what a member has not read in one channel: the messages after
// its mark and how many of them mention it.
type Unread struct {
	Channel  string `json:"channel"`
	Unread   int    `json:"unread"`
	Mentions int    `json:"mentions"`
}
