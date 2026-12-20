package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/store"
)

func newMigrateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "migrate",
		Short: "Apply pending database migrations to the local database and exit",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			if cfg.Remote.URL != "" {
				return &ConfigError{Err: errors.New("migrate runs against the local database; unset remote.url")}
			}
			tenant, err := localTenant(cmd)
			if err != nil {
				return err
			}
			d := cfg.DatabaseFor(tenant)
			s, err := store.Open(cmd.Context(), d)
			if err != nil {
				return err
			}
			res := struct {
				Driver  string `json:"driver"`
				Version int64  `json:"version"`
			}{d.Driver, s.Version()}
			if err := s.Close(); err != nil {
				return err
			}
			return printResult(cmd, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "migrated %s to version %d\n", res.Driver, res.Version)
				return err
			})
		},
	}
}
