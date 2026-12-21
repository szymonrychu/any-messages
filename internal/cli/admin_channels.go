package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// newChannelCmd is the admin channel commands, the MCP admin tools.
func newChannelCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "channel",
		Short: "Administer channels: create, archive, unarchive, invite and remove (admin)",
	}
	create := &cobra.Command{
		Use:   "create <name>",
		Short: "Open a new channel",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			topic, _ := cmd.Flags().GetString("topic")
			return channelRun(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) (messages.Channel, error) {
				return svc.ChannelCreate(ctx, p, args[0], topic, nil)
			})
		},
	}
	create.Flags().String("topic", "", "what the channel is for")
	archive := &cobra.Command{
		Use:   "archive <name>",
		Short: "Archive a channel: it becomes read-only and its conversation is stored in any-rag",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return channelRun(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) (messages.Channel, error) {
				return svc.ChannelArchive(ctx, p, args[0])
			})
		},
	}
	unarchive := &cobra.Command{
		Use:   "unarchive <name>",
		Short: "Open an archived channel again",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return channelRun(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) (messages.Channel, error) {
				return svc.ChannelUnarchive(ctx, p, args[0])
			})
		},
	}
	invite := &cobra.Command{
		Use:   "invite <channel> <session>",
		Short: "Make a kagent session a member of a channel",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			trigger, _ := cmd.Flags().GetString("trigger")
			return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
				m, err := svc.ChannelInvite(ctx, p, args[0], args[1], trigger)
				if err != nil {
					return err
				}
				return printResult(cmd, m, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", m.ID, m.Name, m.Kind, m.Trigger)
					return err
				})
			})
		},
	}
	invite.Flags().String("trigger", "", "all or mention (default): which posts are delivered to the session")
	remove := &cobra.Command{
		Use:   "remove <channel> <member>",
		Short: "End the membership of a member in a channel",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
				if err := svc.ChannelRemove(ctx, p, args[0], args[1]); err != nil {
					return err
				}
				out := struct {
					Channel string `json:"channel"`
					Member  string `json:"member"`
				}{args[0], args[1]}
				return printResult(cmd, out, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "removed %s from %s\n", args[1], args[0])
					return err
				})
			})
		},
	}
	cmd.AddCommand(create, archive, unarchive, invite, remove)
	return cmd
}

// channelRun runs a call answering a channel and prints it.
func channelRun(cmd *cobra.Command, f func(ctx context.Context, svc messages.Service, p messages.Principal) (messages.Channel, error)) error {
	return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
		c, err := f(ctx, svc, p)
		if err != nil {
			return err
		}
		return printResult(cmd, c, func(w io.Writer) error { return channelLine(w, c) })
	})
}
