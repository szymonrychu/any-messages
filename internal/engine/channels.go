package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/scope"
	"github.com/szymonrychu/any-messages/internal/store"
)

// ChannelList lists the tenant's channels and p's dms by name, archived ones
// only when asked.
func (e *Engine) ChannelList(ctx context.Context, p messages.Principal, includeArchived bool) (out []messages.Channel, err error) {
	err = e.read(ctx, p, messages.RoleRead, func(tx *store.Tx) error {
		out, err = tx.Channels(ctx, p.TenantID, p.MemberID(), false, includeArchived)
		return err
	})
	return out, err
}

// ChannelCreate opens a new channel; admin only.
func (e *Engine) ChannelCreate(ctx context.Context, p messages.Principal, name, topic string) (c messages.Channel, err error) {
	err = e.write(ctx, p, messages.RoleAdmin, func(tx *store.Tx) error {
		if !messages.ValidName(name) || strings.HasPrefix(name, dmPrefix) {
			return messages.Refused(messages.ErrInvalid, fmt.Sprintf("invalid input: %q is not a channel name: %s, not starting with %s", name, messages.NameHelp, dmPrefix))
		}
		c, err = tx.InsertChannel(ctx, p.TenantID, messages.Channel{Name: name, Topic: topic, Kind: messages.KindChannel, CreatedBy: p.By()})
		return err
	})
	return c, err
}

// ChannelArchive makes a channel read-only and logs channel_archived; admin
// only.
func (e *Engine) ChannelArchive(ctx context.Context, p messages.Principal, name string) (messages.Channel, error) {
	return e.setState(ctx, p, name, messages.StateArchived, store.EventChannelArchived)
}

// ChannelUnarchive opens an archived channel again and logs
// channel_unarchived; admin only.
func (e *Engine) ChannelUnarchive(ctx context.Context, p messages.Principal, name string) (messages.Channel, error) {
	return e.setState(ctx, p, name, messages.StateOpen, store.EventChannelUnarchived)
}

func (e *Engine) setState(ctx context.Context, p messages.Principal, name, state, kind string) (c messages.Channel, err error) {
	err = e.write(ctx, p, messages.RoleAdmin, func(tx *store.Tx) error {
		seq, err := tx.NextSeq(ctx, p.TenantID)
		if err != nil {
			return err
		}
		if c, err = tx.ChannelByName(ctx, p.TenantID, name); err != nil {
			return err
		}
		if c.State == state {
			return messages.Refused(messages.ErrConflict, fmt.Sprintf("conflict: channel %s is already %s", name, state))
		}
		if c, err = tx.SetChannelState(ctx, p.TenantID, c.ID, state); err != nil {
			return err
		}
		return tx.InsertEvent(ctx, p.TenantID, store.Event{Seq: seq, Kind: kind, ChannelID: c.ID, ChannelName: c.Name, Actor: p.By()})
	})
	return c, err
}

// ChannelInvite makes kagent session a member of channel with trigger (all or
// mention, default mention); admin only.
func (e *Engine) ChannelInvite(ctx context.Context, p messages.Principal, channel, session, trigger string) (m messages.Member, err error) {
	err = e.write(ctx, p, messages.RoleAdmin, func(tx *store.Tx) error {
		if trigger == "" {
			trigger = messages.TriggerMention
		}
		if trigger != messages.TriggerAll && trigger != messages.TriggerMention {
			return messages.Refused(messages.ErrInvalid, fmt.Sprintf("invalid input: trigger %q is not all or mention", trigger))
		}
		if session == "" {
			return messages.Refused(messages.ErrInvalid, "invalid input: name the session to invite")
		}
		c, err := tx.ChannelByName(ctx, p.TenantID, channel)
		if err != nil {
			return err
		}
		if err := e.checkBinding(ctx, p.TenantID, session); err != nil {
			return err
		}
		id := messages.Principal{Session: session}.MemberID()
		m, err = tx.InviteMember(ctx, p.TenantID, c.ID, messages.Member{ID: id, Name: id, Kind: messages.SenderAgent, Trigger: trigger})
		return err
	})
	return m, err
}

func (e *Engine) checkBinding(ctx context.Context, tenant messages.TenantID, session string) error {
	if e.scope == nil {
		return nil
	}
	project, err := e.scope.Project(ctx, session, time.Time{})
	switch {
	case errors.Is(err, scope.ErrUnknownSession):
		return messages.NotFound("session %s", session)
	case err != nil:
		return messages.Refused(messages.ErrUnavailable, "the project of the session cannot be checked")
	case project != string(tenant):
		return messages.Refused(messages.ErrForbidden, fmt.Sprintf("forbidden: session %s is bound to project %s, not to tenant %s", session, project, tenant))
	}
	return nil
}

// ChannelRemove ends the membership of member (a member id); admin only.
func (e *Engine) ChannelRemove(ctx context.Context, p messages.Principal, channel, member string) error {
	return e.write(ctx, p, messages.RoleAdmin, func(tx *store.Tx) error {
		c, err := tx.ChannelByName(ctx, p.TenantID, channel)
		if err != nil {
			return err
		}
		return tx.RemoveMember(ctx, p.TenantID, c.ID, member)
	})
}
