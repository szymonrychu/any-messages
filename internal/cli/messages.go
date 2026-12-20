package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// messageLine is one message as text: time, channel, id, sender and body.
func messageLine(w io.Writer, m messages.Message) error {
	reply := ""
	if m.ReplyTo != 0 {
		reply = " (re " + m.ReplyTo.String() + ")"
	}
	_, err := fmt.Fprintf(w, "%s #%s %s%s %s: %s\n", m.CreatedAt.UTC().Format(time.RFC3339), m.Channel, m.ID, reply, m.SenderName, m.Body)
	return err
}

// printPage prints a page: its messages, then where to read on.
func printPage(cmd *cobra.Command, page messages.Page) error {
	if page.Items == nil {
		page.Items = []messages.Message{}
	}
	return printResult(cmd, page, func(w io.Writer) error {
		for _, m := range page.Items {
			if err := messageLine(w, m); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintf(w, "next_cursor=%s truncated=%t\n", page.NextCursor.Explicit(), page.Truncated)
		return err
	})
}

// filterFlags adds the 6.4 filters to cmd; channels says whether --channel
// is repeatable (history takes its channel as an argument).
func filterFlags(cmd *cobra.Command, channels bool) {
	f := cmd.Flags()
	if channels {
		f.StringArray("channel", nil, "only this channel (repeat for several; none is every channel you may read)")
	}
	f.String("sender", "", "only messages of this sender id (user:<subject> or session:<id>)")
	f.Bool("mentions-only", false, "only messages that mention you")
	f.String("thread", "", "only this root message (m<n>) and its replies")
	f.String("since", "", "only messages after this cursor")
}

// filterOf reads the flags of filterFlags.
func filterOf(cmd *cobra.Command) (f messages.Filter, err error) {
	fl := cmd.Flags()
	if fl.Lookup("channel") != nil {
		f.Channels, _ = fl.GetStringArray("channel")
	}
	f.Sender, _ = fl.GetString("sender")
	f.MentionsOnly, _ = fl.GetBool("mentions-only")
	if v, _ := fl.GetString("thread"); v != "" {
		if f.Thread, err = messages.ParseMessageID(v); err != nil {
			return f, usagef("--thread: %v", err)
		}
	}
	v, _ := fl.GetString("since")
	if f.After, err = messages.ParseCursor(v); err != nil {
		return f, usagef("--since: %v", err)
	}
	f.AfterSet = v != ""
	return f, nil
}

func newHistoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "history <channel>",
		Short: "Print the messages of a channel, oldest first, filtered",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := filterOf(cmd)
			if err != nil {
				return err
			}
			before, _ := cmd.Flags().GetString("before")
			if f.Before, err = messages.ParseCursor(before); err != nil {
				return usagef("--before: %v", err)
			}
			f.Limit, _ = cmd.Flags().GetInt("limit")
			f.Channels = []string{args[0]}
			return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
				page, err := svc.ChannelHistory(ctx, p, f)
				if err != nil {
					return err
				}
				return printPage(cmd, page)
			})
		},
	}
	filterFlags(cmd, false)
	cmd.Flags().String("before", "", "read back from this cursor")
	cmd.Flags().Int("limit", 0, "at most this many messages (default 50, max 200)")
	return cmd
}

func newPostCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "post <channel> <body>",
		Short: "Post a message to an open channel",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := messages.Post{Channel: args[0], Body: args[1]}
			in.Mentions, _ = cmd.Flags().GetStringArray("mention")
			if v, _ := cmd.Flags().GetString("reply-to"); v != "" {
				var err error
				if in.ReplyTo, err = messages.ParseMessageID(v); err != nil {
					return usagef("--reply-to: %v", err)
				}
			}
			return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
				m, err := svc.MessagePost(ctx, p, in)
				if err != nil {
					return err
				}
				return printResult(cmd, m, func(w io.Writer) error { return messageLine(w, m) })
			})
		},
	}
	cmd.Flags().String("reply-to", "", "the message (m<n>) this answers")
	cmd.Flags().StringArray("mention", nil, "a member id to notify (repeat for several)")
	return cmd
}

func newWaitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "wait",
		Short: "Wait for new messages after a cursor and print them, or an empty page at the timeout",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f, err := filterOf(cmd)
			if err != nil {
				return err
			}
			timeout, _ := cmd.Flags().GetDuration("timeout")
			return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
				page, err := svc.MessageWait(ctx, p, messages.Filter{Channels: f.Channels, After: f.After, AfterSet: f.AfterSet}, timeout)
				if err != nil {
					return err
				}
				return printPage(cmd, page)
			})
		},
	}
	cmd.Flags().StringArray("channel", nil, "wait on this channel (repeat for several; none waits on every channel you may read)")
	cmd.Flags().String("since", "", "wait for messages after this cursor (default: from now)")
	cmd.Flags().Duration("timeout", 25*time.Second, "how long to wait, at most 50s")
	return cmd
}

func newMarkCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mark <channel> <cursor>",
		Short: "Mark a channel read up to a cursor",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := messages.ParseCursor(args[1])
			if err != nil {
				return usagef("cursor: %v", err)
			}
			return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
				if err := svc.ChannelMark(ctx, p, args[0], c); err != nil {
					return err
				}
				out := struct {
					Channel string          `json:"channel"`
					Cursor  messages.Cursor `json:"cursor"`
				}{args[0], c}
				return printResult(cmd, out, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "marked %s read up to %s\n", args[0], c)
					return err
				})
			})
		},
	}
}

// printJSONLine writes v as one line of JSON.
func printJSONLine(w io.Writer, v any) error { return json.NewEncoder(w).Encode(v) }
