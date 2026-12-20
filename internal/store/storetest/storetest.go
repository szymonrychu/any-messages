// Package storetest is the store conformance suite, run on every dialect.
package storetest

import (
	"fmt"
	"sync"
	"testing"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

const tenantA messages.TenantID = "a"

// Run runs every case against a fresh store from open.
func Run(t *testing.T, open func(t *testing.T) *store.Store) {
	cases := map[string]func(*testing.T, *store.Store){
		"ConcurrentPostsAreNeverSkipped": concurrentPostsAreNeverSkipped,
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) { fn(t, open(t)) })
	}
}

// concurrentPostsAreNeverSkipped: writers post into one channel while a reader
// follows the event log by its last seq; every message is seen once, in seq
// order.
func concurrentPostsAreNeverSkipped(t *testing.T, s *store.Store) {
	ctx := t.Context()
	var ch messages.Channel
	if err := s.Tx(ctx, func(tx *store.Tx) (err error) {
		ch, err = tx.InsertChannel(ctx, tenantA, messages.Channel{Name: "build", Kind: messages.KindChannel, CreatedBy: "alice"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Go(func() {
			errs <- s.Tx(ctx, func(tx *store.Tx) error {
				_, err := tx.PostMessage(ctx, tenantA, ch, messages.Message{
					SenderKind: messages.SenderAgent, SenderID: fmt.Sprintf("session:%d", i), SenderName: "kagent/a", Body: fmt.Sprint(i),
				})
				return err
			})
		})
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	seen := map[messages.MessageID]int{}
	var last int64
	for {
		finished := false
		select {
		case <-done:
			finished = true
		default:
		}
		var evs []store.Event
		if err := s.Read(ctx, func(tx *store.Tx) (err error) {
			evs, err = tx.Events(ctx, tenantA, store.EventQuery{After: last})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			if ev.Seq <= last {
				t.Fatalf("seq %d after %d", ev.Seq, last)
			}
			last = ev.Seq
			seen[ev.MessageID]++
		}
		if finished && len(evs) == 0 {
			break
		}
	}
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != n {
		t.Fatalf("saw %d messages, want %d", len(seen), n)
	}
	for id, c := range seen {
		if c != 1 {
			t.Errorf("message %s seen %d times", id, c)
		}
	}
}
