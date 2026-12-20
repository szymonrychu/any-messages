package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// Delivery guards of 4.2 and D6.
const (
	// Coalesce is the least time between two deliveries to one member in one
	// channel; what arrives inside it goes as a trailing batch.
	Coalesce = 60 * time.Second
	// MaxHops: a post carrying this hop or more is never delivered.
	MaxHops = 3
	// TurnWindow is how long after a delivery the posts of its session count
	// as made in the turn it started.
	TurnWindow   = 10 * time.Minute
	budgetWindow = time.Hour
)

// Delivery is what one call sends into a session: the newest pending messages
// of one channel for one member, oldest first, and how many older ones match.
type Delivery struct {
	Tenant   messages.TenantID
	Channel  messages.Channel
	Member   string
	Messages []messages.Message
	Earlier  int
	query    store.DeliveryQuery
}

// Session is the kagent session the delivery goes to.
func (d Delivery) Session() string { return strings.TrimPrefix(d.Member, "session:") }

// Key is the idempotency key of the delivery: wake:<tenant>:<last-message-id>:<session>.
func (d Delivery) Key() string {
	return fmt.Sprintf("wake:%s:%s:%s", d.Tenant, d.Messages[len(d.Messages)-1].ID, d.Session())
}

// Hop is the highest hop among the delivered messages.
func (d Delivery) Hop() int {
	hop := 0
	for _, m := range d.Messages {
		hop = max(hop, m.Hop)
	}
	return hop
}

// PendingDeliveries returns, for every tenant served, the deliveries due at
// now: pending, outside the coalescing window, within the member's hourly
// budget across channels, with at least one message below the hop cap. It is
// a trusted worker API: no principal or role check.
func (e *Engine) PendingDeliveries(ctx context.Context, now time.Time) (out []Delivery, err error) {
	budget := e.cfg.Deliver.HourlyBudget
	for _, t := range e.Tenants() {
		err = e.st.Read(ctx, func(tx *store.Tx) error {
			due, err := tx.DueDeliveries(ctx, t)
			if err != nil {
				return err
			}
			added := map[string]int{} // deliveries of this pass per member, not yet counted by the store
			for _, d := range due {
				if d.LastSentAt != nil && now.Sub(*d.LastSentAt) < Coalesce {
					continue
				}
				n, err := tx.HourCount(ctx, t, d.Member, now.Add(-budgetWindow))
				if err != nil {
					return err
				}
				if n+added[d.Member] >= budget {
					continue
				}
				q := store.DeliveryQuery{Channel: d.Channel.ID, Member: d.Member, From: d.PendingFrom, MaxHop: MaxHops,
					MentionsOnly: d.Trigger == messages.TriggerMention && d.Channel.Kind != messages.KindDM}
				msgs, total, err := tx.DeliveryMessages(ctx, t, q, MaxHistory)
				if err != nil {
					return err
				}
				if len(msgs) > 0 {
					out = append(out, Delivery{Tenant: t, Channel: d.Channel, Member: d.Member, Messages: msgs, Earlier: total - len(msgs), query: q})
					added[d.Member]++
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DeliveryAttempted records a call for d made at now: it counts in the
// member's hourly budget and starts a coalescing window either way; a sent
// one also records its hop and moves the pending start past its last message,
// to 0 when nothing newer is pending. It is a trusted worker API.
func (e *Engine) DeliveryAttempted(ctx context.Context, d Delivery, now time.Time, sent bool) error {
	return e.st.Tx(ctx, func(tx *store.Tx) error {
		if err := tx.LockTenant(ctx, d.Tenant); err != nil {
			return err
		}
		a := store.Attempt{At: now, Sent: sent, Hop: d.Hop()}
		if sent {
			next, err := tx.NextPending(ctx, d.Tenant, d.query, int64(d.Messages[len(d.Messages)-1].Cursor))
			if err != nil {
				return err
			}
			a.PendingFrom = next
		}
		return tx.RecordAttempt(ctx, d.Tenant, d.Channel.ID, d.Member, a, now.Add(-budgetWindow))
	})
}

// postHop is the hop of a post by p now: one more than the last delivery to
// its session within TurnWindow, else 0.
func postHop(ctx context.Context, tx *store.Tx, p messages.Principal) (int, error) {
	if p.Session == "" {
		return 0, nil
	}
	hop, ok, err := tx.TurnHop(ctx, p.TenantID, p.MemberID(), time.Now().Add(-TurnWindow))
	if err != nil || !ok {
		return 0, err
	}
	return hop + 1, nil
}

// markPending records post m of channel c for delivery unless it reached the
// hop cap.
func markPending(ctx context.Context, tx *store.Tx, t messages.TenantID, c messages.Channel, m messages.Message) error {
	if m.Hop >= MaxHops {
		return nil
	}
	return tx.MarkPending(ctx, t, c, m)
}
