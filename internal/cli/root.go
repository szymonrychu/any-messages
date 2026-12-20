// Package cli holds the cobra command tree.
package cli

import (
	"context"
	"errors"
	"net"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// Process exit codes.
const (
	ExitRuntime = 1
	ExitUsage   = 2
	ExitConfig  = 78
)

// ConfigError marks an error caused by invalid configuration (exit 78).
type ConfigError struct{ Err error }

func (e *ConfigError) Error() string { return e.Err.Error() }
func (e *ConfigError) Unwrap() error { return e.Err }

// UsageError marks an error caused by bad command-line usage (exit 2).
type UsageError struct{ Err error }

func (e *UsageError) Error() string { return e.Err.Error() }
func (e *UsageError) Unwrap() error { return e.Err }

// ExitCode maps an error to a process exit code; nil maps to 0.
func ExitCode(err error) int {
	var ce *ConfigError
	var ue *UsageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ce):
		return ExitConfig
	case errors.As(err, &ue):
		return ExitUsage
	default:
		return ExitRuntime
	}
}

// RootOption customises NewRootCmd (tests inject collaborators).
type RootOption func(*rootDeps)

// rootDeps carries the collaborators of the command tree.
type rootDeps struct {
	remote func(cfg *config.Config) (messages.Service, messages.Principal, error)
	// openBrowser launches the browser of 'login'.
	openBrowser func(url string) error
	// onListen reports the bound address of 'serve'.
	onListen func(net.Addr)
}

// NewRootCmd builds the any-messages root command.
func NewRootCmd(opts ...RootOption) *cobra.Command {
	deps := &rootDeps{openBrowser: openBrowser}
	for _, o := range opts {
		o(deps)
	}
	root := &cobra.Command{
		Use:           "any-messages",
		Short:         "Messaging channels for AI agents: service, CLI and MCP server in a single binary",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentPreRun = func(cmd *cobra.Command, _ []string) {
		cmd.SetContext(context.WithValue(cmd.Context(), depsKey{}, deps))
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return &UsageError{Err: err} })
	addRootFlags(root)
	root.AddCommand(newVersionCmd(), newConfigCmd(), newMigrateCmd(), newWhoamiCmd(),
		newLoginCmd(deps), newLogoutCmd(), newServeCmd(deps), newMCPCmd(), newAdminCmd(),
		newChannelsCmd(), newHistoryCmd(), newPostCmd(), newWaitCmd(), newMarkCmd(), newWatchCmd(), newChannelCmd())
	return root
}
