package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// Limits of D6.
const (
	DefaultHistory  = 50
	MaxHistory      = 200
	MaxBody         = 16 * 1024
	MaxResult       = 960 * 1024
	PostsPerMinute  = 20
	repeatWindowMin = 10
)

// agentNameRe is the name of a kagent agent principal: <namespace>/<agent>.
var agentNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?/[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// senderName is the name p posts under: its Name, else its Subject. It must be
// a plain name (config.PersonNameRe), or <namespace>/<agent> for a kagent
// session; a service principal that has none posts under its client id.
func senderName(p messages.Principal) (string, error) {
	name := p.Name
	if name == "" {
		name = p.Subject
	}
	if config.PersonNameRe.MatchString(name) || p.Session != "" && agentNameRe.MatchString(name) {
		return name, nil
	}
	if p.Service && config.PersonNameRe.MatchString(p.ClientID) {
		return p.ClientID, nil
	}
	return "", messages.Refused(messages.ErrForbidden, "forbidden: the caller's name cannot be shown as a sender")
}

// MessagePost posts in.Body to an open channel as p and records p as its
// member. The sender comes from p only. A body over 16 KiB, a mention of
// anyone but a member, a 21st post by the sender in the channel within a
// minute and a repeat of the same body within ten minutes are refused. A
// service principal posts only on a channel it created, as a helper that is
// not a member, and with an idempotency key returns the message already
// posted under it.
func (e *Engine) MessagePost(ctx context.Context, p messages.Principal, in messages.Post) (m messages.Message, err error) {
	if p.Service {
		return e.servicePost(ctx, p, in)
	}
	err = e.write(ctx, p, messages.RoleMember, func(tx *store.Tx) error {
		c, err := e.channel(ctx, tx, p, in.Channel)
		if err != nil {
			return err
		}
		m, err = e.post(ctx, tx, p, c, in)
		return err
	})
	return m, err
}

func (e *Engine) servicePost(ctx context.Context, p messages.Principal, in messages.Post) (m messages.Message, err error) {
	stored := func(tx *store.Tx, c messages.Channel) error {
		var err error
		m, err = tx.MessageByKey(ctx, p.TenantID, c.ID, in.IdempotencyKey)
		return err
	}
	err = e.manage(ctx, p, func(tx *store.Tx) error {
		c, err := tx.ChannelByName(ctx, p.TenantID, in.Channel)
		if err != nil {
			return err
		}
		if err := ownedBy(p, c); err != nil {
			return err
		}
		if in.IdempotencyKey != "" {
			if err := stored(tx, c); !errors.Is(err, messages.ErrNotFound) {
				return err
			}
		}
		m, err = e.post(ctx, tx, p, c, in)
		return err
	})
	if in.IdempotencyKey != "" && errors.Is(err, messages.ErrExists) {
		err = e.manage(ctx, p, func(tx *store.Tx) error {
			c, err := tx.ChannelByName(ctx, p.TenantID, in.Channel)
			if err != nil {
				return err
			}
			return stored(tx, c)
		})
	}
	return m, err
}

// post is MessagePost into channel c, which p may see.
func (e *Engine) post(ctx context.Context, tx *store.Tx, p messages.Principal, c messages.Channel, in messages.Post) (messages.Message, error) {
	if in.IdempotencyKey != "" && !p.Service {
		return messages.Message{}, messages.Refused(messages.ErrInvalid, "invalid input: only a service principal sets an idempotency key")
	}
	self, err := memberOf(p)
	if err != nil {
		return messages.Message{}, err
	}
	if in.Body == "" || len(in.Body) > MaxBody {
		return messages.Message{}, messages.Refused(messages.ErrInvalid, fmt.Sprintf("invalid input: the body must be 1 to %d bytes, it is %d", MaxBody, len(in.Body)))
	}
	if c.State == messages.StateArchived {
		return messages.Message{}, messages.Refused(messages.ErrConflict, fmt.Sprintf("conflict: channel %s is archived and read-only", c.Name))
	}
	recent, repeat, err := tx.PostCounts(ctx, p.TenantID, c.ID, self.ID, in.Body)
	switch {
	case err != nil:
		return messages.Message{}, err
	case repeat:
		return messages.Message{}, messages.Refused(messages.ErrConflict, fmt.Sprintf("conflict: an identical message was posted to %s in the last %d minutes", c.Name, repeatWindowMin))
	case recent >= PostsPerMinute:
		return messages.Message{}, messages.Refused(messages.ErrConflict, fmt.Sprintf("conflict: at most %d posts per minute per channel; wait before posting to %s again", PostsPerMinute, c.Name))
	}
	if in.ReplyTo != 0 {
		root, err := tx.Message(ctx, p.TenantID, in.ReplyTo)
		if err != nil {
			return messages.Message{}, err
		}
		if root.ChannelID != c.ID {
			return messages.Message{}, messages.Refused(messages.ErrInvalid, fmt.Sprintf("invalid input: %s is not a message of %s", in.ReplyTo, c.Name))
		}
	}
	if !p.Service {
		if err := tx.TouchMember(ctx, p.TenantID, c.ID, self); err != nil {
			return messages.Message{}, err
		}
	}
	mentions, err := checkMentions(ctx, tx, p.TenantID, c, in.Mentions)
	if err != nil {
		return messages.Message{}, err
	}
	hop, err := postHop(ctx, tx, p)
	if err != nil {
		return messages.Message{}, err
	}
	m, err := tx.PostMessage(ctx, p.TenantID, c, messages.Message{
		SenderKind: self.Kind, SenderID: self.ID, SenderName: self.Name, SenderAdmin: !p.Service && e.isAdmin(p),
		Body: in.Body, ReplyTo: in.ReplyTo, Mentions: mentions, Hop: hop, IdemKey: in.IdempotencyKey,
	})
	if err != nil {
		return m, err
	}
	return m, markPending(ctx, tx, p.TenantID, c, m)
}

// ChannelHistory reads one channel through f and records p as its member.
// Without f.Thread it shows roots only, each with its reply count.
func (e *Engine) ChannelHistory(ctx context.Context, p messages.Principal, f messages.Filter) (out messages.Page, err error) {
	if len(f.Channels) != 1 {
		return out, messages.Refused(messages.ErrInvalid, "invalid input: name one channel")
	}
	err = e.read(ctx, p, messages.RoleRead, func(tx *store.Tx) error {
		out, err = e.query(ctx, tx, p, f, f.Thread == 0)
		return err
	})
	if err != nil {
		return out, err
	}
	return out, e.touch(ctx, p, f.Channels)
}

// query is the one filtered read behind every reader. It reads the head
// first, so a cursor it hands out never passes a message it did not return.
// It returns at most MaxHistory messages (DefaultHistory unless f.Limit) and
// at most MaxResult bytes of bodies, oldest first; Truncated says more
// matched. NextCursor is the newest message returned, else the head (or
// f.Before when reading back).
func (e *Engine) query(ctx context.Context, tx *store.Tx, p messages.Principal, f messages.Filter, rootsOnly bool) (messages.Page, error) {
	head, err := tx.Head(ctx, p.TenantID)
	if err != nil {
		return messages.Page{}, err
	}
	ids, err := e.channelIDs(ctx, tx, p, f.Channels)
	if err != nil {
		return messages.Page{}, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = DefaultHistory
	}
	limit = min(limit, MaxHistory)
	back := f.After == 0 && !f.AfterSet
	q := store.MessageQuery{ChannelIDs: ids, Sender: f.Sender, Thread: f.Thread, RootsOnly: rootsOnly, After: int64(f.After), Forward: !back, Before: int64(f.Before), Limit: limit + 1}
	if f.MentionsOnly {
		q.Mention = p.MemberID()
	}
	if q.Before == 0 {
		q.Before = head + 1
	}
	items, err := tx.Messages(ctx, p.TenantID, q)
	if err != nil {
		return messages.Page{}, err
	}
	page := messages.Page{Truncated: len(items) > limit}
	items = items[:min(len(items), limit)]
	if back {
		slices.Reverse(items)
	}
	from, to := 0, len(items)
	for size, i := 0, 0; i < len(items); i++ {
		k := i // forward reads keep the oldest, the others the newest
		if back {
			k = len(items) - 1 - i
		}
		if size += len(items[k].Body); size > MaxResult {
			if page.Truncated = true; back {
				from = k + 1
			} else {
				to = k
			}
			break
		}
	}
	page.Items = append([]messages.Message{}, items[from:to]...)
	switch {
	case len(page.Items) > 0:
		page.NextCursor = page.Items[len(page.Items)-1].Cursor
	case f.Before != 0:
		page.NextCursor = f.Before
	default:
		page.NextCursor = messages.Cursor(head)
	}
	return page, nil
}

// channelIDs resolves names to the ids of channels p may read; no names is
// every channel of the tenant and every dm of p (everything for an admin).
func (e *Engine) channelIDs(ctx context.Context, tx *store.Tx, p messages.Principal, names []string) ([]messages.ChannelID, error) {
	var out []messages.ChannelID
	if len(names) == 0 {
		cs, err := tx.Channels(ctx, p.TenantID, p.MemberID(), e.isAdmin(p), true)
		for _, c := range cs {
			out = append(out, c.ID)
		}
		return out, err
	}
	for _, n := range names {
		c, err := e.channel(ctx, tx, p, n)
		if err != nil {
			return nil, err
		}
		out = append(out, c.ID)
	}
	return out, nil
}
