package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/docs/reference"
	"github.com/szymonrychu/any-messages/internal/config"
)

// addRootFlags registers the global flags.
func addRootFlags(root *cobra.Command) {
	f := root.PersistentFlags()
	f.String("config", "", "path to a config file layered over the discovered ones (default: $ANY_MESSAGES_CONFIG)")
	f.String("log-level", "", "log level: debug, info, warn, error")
	f.String("log-format", "", "log format: text or json")
	f.String("database-url", "", "database URL")
	f.String("tenant", "", "local tenant (ANY_MESSAGES_TENANT wins over this flag)")
	f.StringP("output", "o", formatText, "output format: text or json")
}

// localTenant is the local tenant: ANY_MESSAGES_TENANT over --tenant; "" when
// neither is set. A name outside the tenant pattern is a UsageError, since it
// becomes a file name and a tenant_id.
func localTenant(cmd *cobra.Command) (string, error) {
	name := os.Getenv(config.TenantEnv)
	if name == "" {
		name, _ = cmd.Flags().GetString("tenant")
	}
	if name == "" {
		return "", nil
	}
	if err := config.CheckTenant(name); err != nil {
		return "", &UsageError{Err: fmt.Errorf("--tenant or %s: %w", config.TenantEnv, err)}
	}
	return name, nil
}

// loadConfig builds the effective config from flags, ENV and files; failures are ConfigErrors.
func loadConfig(cmd *cobra.Command) (*config.Config, error) {
	cfg, _, err := loadConfigFiles(cmd)
	return cfg, err
}

// loadConfigFiles is loadConfig that also returns the merged config files, lowest precedence first.
func loadConfigFiles(cmd *cobra.Command) (*config.Config, []string, error) {
	var files []string
	flags := map[string]string{}
	path, _ := cmd.Flags().GetString("config")
	for name := range config.FlagKeys {
		if f := cmd.Flags().Lookup(name); f != nil && f.Changed {
			flags[name] = f.Value.String()
		}
	}
	cfg, ignored, err := config.Load(config.Options{
		Path: path, Flags: flags,
		OnFile: func(p string) { files = append(files, p) },
		Warn:   func(m string) { _, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+m) },
	})
	if err != nil {
		return nil, nil, &ConfigError{Err: err}
	}
	logger := NewLogger(cmd.ErrOrStderr(), cfg.Log.Level, cfg.Log.Format)
	for _, name := range ignored {
		logger.Warn("ignoring ENV variable: config keys need a __ nesting separator, e.g. ANY_MESSAGES_LOG__LEVEL", "name", name)
	}
	return cfg, files, nil
}

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Inspect the effective configuration"}
	cmd.AddCommand(&cobra.Command{
		Use:   "validate",
		Short: "Load and validate the configuration (exit 78 when invalid)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := loadConfig(cmd); err != nil {
				return err
			}
			return printResult(cmd, map[string]bool{"ok": true}, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, "config ok")
				return err
			})
		},
	}, &cobra.Command{
		Use:   "show",
		Short: "Print the effective configuration with secrets redacted",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, files, err := loadConfigFiles(cmd)
			if err != nil {
				return err
			}
			for _, f := range files {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "config file: "+f)
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), cfg.Redacted().String())
			return err
		},
	}, &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema of the configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := cmd.OutOrStdout().Write(reference.ConfigSchema)
			return err
		},
	})
	return cmd
}
