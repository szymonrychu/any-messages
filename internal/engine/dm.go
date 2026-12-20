package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// dmPrefix starts the name of every dm channel; no other channel may use it.
const dmPrefix = "dm-"

// dmName is the one name of the dm between two member ids.
func dmName(a, b string) string {
	ids := []string{a, b}
	slices.Sort(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	return dmPrefix + hex.EncodeToString(sum[:8])
}

// DMPost posts body to the private two-member channel of p and member (a
// member id recorded in the tenant), creating it on first use.
func (e *Engine) DMPost(ctx context.Context, p messages.Principal, member, body string) (m messages.Message, err error) {
	err = e.write(ctx, p, messages.RoleMember, func(tx *store.Tx) error {
		self, err := memberOf(p)
		if err != nil {
			return err
		}
		if member == self.ID {
			return messages.Refused(messages.ErrInvalid, "invalid input: a dm needs another member")
		}
		other, err := tx.KnownMember(ctx, p.TenantID, member)
		if err != nil {
			return err
		}
		name := dmName(self.ID, other.ID)
		c, err := tx.ChannelByName(ctx, p.TenantID, name)
		if errors.Is(err, messages.ErrNotFound) {
			if c, err = tx.InsertChannel(ctx, p.TenantID, messages.Channel{Name: name, Kind: messages.KindDM, CreatedBy: p.By(), CreatorID: p.Subject}); err != nil {
				return err
			}
			for _, mb := range []messages.Member{self, {ID: other.ID, Name: other.Name, Kind: other.Kind, Trigger: messages.TriggerMention}} {
				if _, err := tx.InviteMember(ctx, p.TenantID, c.ID, mb); err != nil {
					return err
				}
			}
		}
		if err != nil {
			return err
		}
		if c.Kind != messages.KindDM {
			return messages.Refused(messages.ErrConflict, fmt.Sprintf("conflict: %s is not a dm channel", name))
		}
		m, err = e.post(ctx, tx, p, c, messages.Post{Channel: name, Body: body})
		return err
	})
	return m, err
}
