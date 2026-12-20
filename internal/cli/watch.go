package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/login"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// reconnectDelay is the pause of watch before it reconnects.
const reconnectDelay = time.Second

// streamer is what the remote client offers: the SSE stream of
// /api/v1/stream from f.After, until the connection ends.
type streamer interface {
	Stream(ctx context.Context, f messages.Filter, fn func(messages.Cursor, *messages.Message) error) error
}

// follow calls fn with every new message matching f and with every cursor
// to resume from (m nil): over the stream of a remote, else by waiting on
// the service in a loop.
func follow(ctx context.Context, svc messages.Service, p messages.Principal, f messages.Filter, fn func(messages.Cursor, *messages.Message) error) error {
	if s, ok := svc.(streamer); ok {
		return s.Stream(ctx, f, fn)
	}
	for {
		page, err := svc.MessageWait(ctx, p, f, 0)
		if err != nil {
			return err
		}
		for _, m := range page.Items {
			if err := fn(m.Cursor, &m); err != nil {
				return err
			}
		}
		if err := fn(page.NextCursor, nil); err != nil {
			return err
		}
		f.After, f.AfterSet = page.NextCursor, true
	}
}

// final is an error a reconnect cannot cure.
func final(err error) bool {
	for _, e := range []error{messages.ErrForbidden, messages.ErrNotFound, messages.ErrInvalid, messages.ErrConflict,
		messages.ErrUnauthenticated, messages.ErrNotImplemented, login.ErrLoginRequired} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

func newWatchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Print new messages as they are posted, filtered, until interrupted",
		Long: "Stream new messages over /api/v1/stream (or, without remote.url, from the local database), one line each or one JSON object per line with -o json. " +
			"It starts from the newest message at subscribe time (or --since) and, after a dropped connection, reconnects from the last cursor the server handed out, so nothing is lost or printed twice.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f, err := filterOf(cmd)
			if err != nil {
				return err
			}
			format, _ := cmd.Flags().GetString("output")
			if format != formatText && format != formatJSON {
				return usagef("--output: %q is not text or json", format)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cmd.SetContext(ctx)
			print := func(c messages.Cursor, m *messages.Message) error {
				f.After, f.AfterSet = c, true
				switch {
				case m == nil:
					return nil
				case format == formatJSON:
					return printJSONLine(cmd.OutOrStdout(), m)
				}
				return messageLine(cmd.OutOrStdout(), *m)
			}
			return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
				for {
					err := follow(ctx, svc, p, f, print)
					switch {
					case ctx.Err() != nil:
						return nil
					case final(err):
						return err
					}
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "watch: connection ended (%v), reconnecting from %q\n", err, f.After.Explicit())
					select {
					case <-ctx.Done():
						return nil
					case <-time.After(reconnectDelay):
					}
				}
			})
		},
	}
	filterFlags(cmd, true)
	return cmd
}
