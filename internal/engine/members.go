package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// channel is the channel called name as p may see it: a dm or members-only
// channel is not found for anyone but its members and an admin.
func (e *Engine) channel(ctx context.Context, tx *store.Tx, p messages.Principal, name string) (messages.Channel, error) {
	c, err := tx.ChannelByName(ctx, p.TenantID, name)
	if err != nil || (c.Kind != messages.KindDM && !c.MembersOnly) || e.isAdmin(p) {
		return c, err
	}
	ok, err := tx.IsMember(ctx, p.TenantID, c.ID, p.MemberID())
	if err == nil && !ok {
		err = messages.NotFound("channel %s", name)
	}
	return c, err
}

// memberOf is p as a channel member.
func memberOf(p messages.Principal) (messages.Member, error) {
	name, err := senderName(p)
	return messages.Member{ID: p.MemberID(), Name: name, Kind: p.SenderKind(), Trigger: messages.TriggerMention}, err
}

// touch records p as a member of the channels it read, unless it was removed.
func (e *Engine) touch(ctx context.Context, p messages.Principal, names []string) error {
	m, err := memberOf(p)
	if err != nil || len(names) == 0 {
		return err
	}
	return e.st.Tx(ctx, func(tx *store.Tx) error {
		for _, n := range names {
			c, err := tx.ChannelByName(ctx, p.TenantID, n)
			if err != nil {
				return err
			}
			if err := tx.TouchMember(ctx, p.TenantID, c.ID, m); err != nil {
				return err
			}
		}
		return nil
	})
}

// checkMentions refuses a mention of anyone who is not a current member of c.
func checkMentions(ctx context.Context, tx *store.Tx, t messages.TenantID, c messages.Channel, mentions []string) ([]string, error) {
	slices.Sort(mentions)
	mentions = slices.Compact(mentions)
	for _, id := range mentions {
		ok, err := tx.IsMember(ctx, t, c.ID, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, messages.Refused(messages.ErrInvalid, fmt.Sprintf("invalid input: %s is not a member of %s; channel_members lists who can be mentioned", id, c.Name))
		}
	}
	return mentions, nil
}

// ChannelMembers lists the current members of a channel.
func (e *Engine) ChannelMembers(ctx context.Context, p messages.Principal, channel string) (out []messages.Member, err error) {
	err = e.read(ctx, p, messages.RoleRead, func(tx *store.Tx) error {
		c, err := e.channel(ctx, tx, p, channel)
		if err != nil {
			return err
		}
		out, err = tx.Members(ctx, p.TenantID, c.ID)
		return err
	})
	return out, err
}

// ChannelSubscribe sets which posts of channel are delivered to p: all, or
// mentions only (the default).
func (e *Engine) ChannelSubscribe(ctx context.Context, p messages.Principal, channel, trigger string) (m messages.Member, err error) {
	err = e.write(ctx, p, messages.RoleMember, func(tx *store.Tx) error {
		if trigger != messages.TriggerAll && trigger != messages.TriggerMention {
			return messages.Refused(messages.ErrInvalid, fmt.Sprintf("invalid input: trigger %q is not all or mention", trigger))
		}
		c, err := e.channel(ctx, tx, p, channel)
		if err != nil {
			return err
		}
		if m, err = memberOf(p); err != nil {
			return err
		}
		m.Trigger = trigger
		m, err = tx.SetTrigger(ctx, p.TenantID, c.ID, m)
		return err
	})
	return m, err
}
