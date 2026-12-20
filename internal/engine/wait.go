package engine

import (
	"context"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// Wait timeouts and the poll interval of MessageWait.
const (
	DefaultWait = 25 * time.Second
	MaxWait     = 50 * time.Second
	pollEvery   = time.Second
)

// Hints returns a channel hinted soon after events commit (Postgres
// LISTEN/NOTIFY; never on SQLite) and its stop func. Polling stays the truth:
// a hint only makes the next poll come early.
func (e *Engine) Hints(ctx context.Context) (<-chan struct{}, func()) { return e.st.Hints(ctx) }

// MessageWait returns the messages matching f after f.After as soon as there
// are any, polling every second and on every hint, or an empty page at the timeout (default 25
// s, at most 50 s); either way NextCursor is where to wait from next. An
// empty f.After waits from now. Named channels record p as their member.
func (e *Engine) MessageWait(ctx context.Context, p messages.Principal, f messages.Filter, timeout time.Duration) (messages.Page, error) {
	if timeout <= 0 {
		timeout = DefaultWait
	}
	wait, cancel := context.WithTimeout(ctx, min(timeout, MaxWait))
	defer cancel()
	f.Before = 0
	if err := e.touch(ctx, p, f.Channels); err != nil {
		return messages.Page{}, err
	}
	if f.After == 0 && !f.AfterSet {
		f.AfterSet = true
		err := e.read(ctx, p, messages.RoleRead, func(tx *store.Tx) error {
			head, err := tx.Head(ctx, p.TenantID)
			f.After = messages.Cursor(head)
			return err
		})
		if err != nil {
			return messages.Page{}, err
		}
	}
	hints, stop := e.Hints(wait)
	defer stop()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		var page messages.Page
		err := e.read(wait, p, messages.RoleRead, func(tx *store.Tx) (err error) {
			page, err = e.query(wait, tx, p, f, false)
			return err
		})
		switch {
		case ctx.Err() != nil:
			return messages.Page{}, ctx.Err()
		case wait.Err() != nil:
			return messages.Page{Items: []messages.Message{}, NextCursor: f.After, NextPollMS: int(pollEvery.Milliseconds())}, nil
		case err != nil:
			return page, err
		case len(page.Items) > 0:
			if !page.Truncated {
				page.NextPollMS = int(pollEvery.Milliseconds())
			}
			return page, nil
		}
		f.After = page.NextCursor
		select {
		case <-wait.Done():
		case <-tick.C:
		case <-hints:
		}
	}
}
