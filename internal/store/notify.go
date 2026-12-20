package store

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// eventsChannel carries the LISTEN/NOTIFY hint that events committed; polling
// stays the truth.
const eventsChannel = "any_messages_events"

// notify queues the hint in the caller's transaction; Postgres sends it on
// commit. SQLite has no hint.
func (tx *Tx) notify(ctx context.Context) error {
	if !tx.pg {
		return nil
	}
	_, err := tx.exec(ctx, "SELECT pg_notify(?, '')", eventsChannel)
	return err
}

// hub is the one LISTEN connection of a Postgres store and its subscribers.
type hub struct {
	mu      sync.Mutex
	subs    map[chan struct{}]struct{}
	started bool
	ready   chan struct{}
	cancel  context.CancelFunc
	done    chan struct{}
}

// Hints returns a channel that receives a hint soon after events of any
// tenant commit, from this process or another, and a stop func. The first
// call starts the store's one LISTEN connection and waits, at most until ctx
// ends, for it to listen; it reconnects after errors and hints on reconnect.
// On SQLite the channel never receives.
func (s *Store) Hints(ctx context.Context) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	if !s.pg {
		return ch, func() {}
	}
	h := &s.hub
	h.mu.Lock()
	if h.subs == nil {
		h.subs = map[chan struct{}]struct{}{}
	}
	h.subs[ch] = struct{}{}
	if !h.started {
		h.started = true
		h.ready, h.done = make(chan struct{}), make(chan struct{})
		lctx, cancel := context.WithCancel(context.Background())
		h.cancel = cancel
		go s.listen(lctx)
	}
	ready := h.ready
	h.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
	}
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

func (h *hub) hint() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// stop ends the LISTEN connection, if any, and waits for it.
func (h *hub) stop() {
	h.mu.Lock()
	started := h.started
	h.mu.Unlock()
	if started {
		h.cancel()
		<-h.done
	}
}

// listen holds one connection in LISTEN until ctx ends, reconnecting a
// second after an error. Ready closes after the first attempt; a reconnect
// hints, since notifications may have been missed.
func (s *Store) listen(ctx context.Context) {
	defer close(s.hub.done)
	var once sync.Once
	ready := func() { once.Do(func() { close(s.hub.ready) }) }
	for again := false; ctx.Err() == nil; again = true {
		_ = s.listenOnce(ctx, again, ready)
		ready()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	ready()
}

// listenOnce returns only with an error, ctx ending included.
func (s *Store) listenOnce(ctx context.Context, reconnect bool, listening func()) error {
	conn, err := s.rw.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return conn.Raw(func(dc any) error {
		c, ok := dc.(*stdlib.Conn)
		if !ok {
			return errors.New("listen: not a pgx connection")
		}
		if _, err := c.Conn().Exec(ctx, "LISTEN "+eventsChannel); err != nil {
			return err
		}
		listening()
		if reconnect {
			s.hub.hint()
		}
		for {
			if _, err := c.Conn().WaitForNotification(ctx); err != nil {
				return err
			}
			s.hub.hint()
		}
	})
}
