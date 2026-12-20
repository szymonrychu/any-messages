package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// channelLine is one channel as text.
func channelLine(w io.Writer, c messages.Channel) error {
	_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", c.Name, c.ID, c.State, c.Kind, c.Topic)
	return err
}

func newChannelsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "channels",
		Short: "List the channels of your tenant and your dms",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			archived, _ := cmd.Flags().GetBool("archived")
			return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
				cs, err := svc.ChannelList(ctx, p, archived)
				if err != nil {
					return err
				}
				if cs == nil {
					cs = []messages.Channel{}
				}
				return printResult(cmd, cs, func(w io.Writer) error {
					for _, c := range cs {
						if err := channelLine(w, c); err != nil {
							return err
						}
					}
					return nil
				})
			})
		},
	}
	cmd.Flags().Bool("archived", false, "also list archived channels")
	return cmd
}
