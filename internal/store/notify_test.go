package store_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// A post through another pool (another replica) wakes a listener well before
// the 1 s poll of message_wait would.
func TestPostWakesAListenerBeforeThePoll(t *testing.T) {
	waiting := openPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	hints, stop := waiting.Hints(ctx)
	defer stop()
	poster := open(t, config.Database{Driver: "postgres", URL: os.Getenv("ANY_MESSAGES_TEST_POSTGRES_URL")})
	var posted time.Time
	err := poster.Tx(ctx, func(tx *store.Tx) error {
		c, err := tx.InsertChannel(ctx, "default", messages.Channel{Name: "build", Kind: messages.KindChannel, CreatedBy: "owner"})
		if err != nil {
			return err
		}
		posted = time.Now()
		_, err = tx.PostMessage(ctx, "default", c, messages.Message{SenderKind: messages.SenderPerson, SenderID: "user:owner", SenderName: "owner", Body: "hi"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-hints:
		if d := time.Since(posted); d >= 500*time.Millisecond {
			t.Fatalf("hint after %s", d)
		}
	case <-time.After(time.Second):
		t.Fatal("no hint within the poll interval")
	}
}
