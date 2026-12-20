package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/mcpserver"
	"github.com/szymonrychu/any-messages/internal/messages"
)

func newMCPCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Run the MCP server over stdio (proxies to the remote when remote.url is set)",
		Long: "Serve the MCP tools over stdin and stdout for a local MCP client.\n\n" +
			"Stdout carries only MCP messages: logs go to stderr. With remote.url set every tool call is an API call to the remote, " +
			"with the token from ANY_MESSAGES_REMOTE__TOKEN or, without it, the login of 'any-messages login' (refreshed on use; without a valid login each call answers 'login required' and a new login is picked up without a restart); otherwise the tools use the local database and the local principal.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The protocol writer keeps the real stdout; any stray write to
			// os.Stdout lands on stderr.
			out := cmd.OutOrStdout()
			if f, ok := out.(*os.File); ok && f == os.Stdout {
				os.Stdout = os.Stderr
				defer func() { os.Stdout = f }()
			}
			cfg, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			log := NewLogger(cmd.ErrOrStderr(), cfg.Log.Level, cfg.Log.Format)
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cmd.SetContext(ctx)
			return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
				t := mcpserver.StdioTransport(cmd.InOrStdin(), out)
				return mcpserver.New(ctx, svc, mcpserver.Fixed(p), log).Run(ctx, t)
			})
		},
	}
}
