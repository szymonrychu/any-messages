package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

func newTenantPurgeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tenant-purge <name> [--yes]",
		Short: "Delete every row of a tenant that is no longer configured",
		Long: `Delete every row of a tenant in one transaction. It is how the data of a
removed tenant is really gone.

Without --yes nothing is deleted: the rows per table that would go are printed
and the exit code is 2. A tenant that is still in the config is refused. Local
only, like the other admin commands. Stop the server first.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			yes, _ := cmd.Flags().GetBool("yes")
			name := args[0]
			if !messages.ValidName(name) {
				return usagef("%q is not a tenant name: use lowercase letters, digits and single hyphens, 1 to 64 characters", name)
			}
			cfg, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			local, err := localTenant(cmd)
			if err != nil {
				return err
			}
			if local == name || configuredTenant(cfg, name) {
				return &ConfigError{Err: fmt.Errorf("tenant %s is still configured: remove it from the config first", name)}
			}
			var counts map[string]int64
			err = adminOpen(cmd, func(ctx context.Context, cfg *config.Config, tenant string, e *engine.Engine, p messages.Principal) error {
				if !yes {
					var err error
					counts, err = tenantRows(ctx, cfg, tenant, name)
					return err
				}
				rep, err := e.AdminTenantPurge(ctx, p, name)
				counts = rep.Rows
				return err
			})
			if err != nil {
				return err
			}
			if err := printResult(cmd, map[string]any{"tenant": name, "deleted": yes, "rows": counts}, func(w io.Writer) error {
				return writeRows(w, counts)
			}); err != nil {
				return err
			}
			if !yes {
				return usagef("nothing deleted; pass --yes to delete these rows")
			}
			return nil
		},
	}
	cmd.Flags().Bool("yes", false, "delete the rows")
	return cmd
}

// configuredTenant reports whether the config serves tenant, as the engine's purge does.
func configuredTenant(cfg *config.Config, tenant string) bool {
	if tenant == cfg.Tenancy.DefaultTenant {
		return true
	}
	for _, tc := range cfg.Tenancy.Tenants {
		if tc.Name == tenant {
			return true
		}
	}
	return false
}

// tenantRows counts the rows of tenant per table without changing anything.
func tenantRows(ctx context.Context, cfg *config.Config, local, tenant string) (map[string]int64, error) {
	st, err := store.Open(ctx, cfg.DatabaseFor(local))
	if err != nil {
		return nil, err
	}
	counts := map[string]int64{}
	for _, n := range store.BackupTables {
		counts[n.Name] = 0
	}
	err = st.ExportBackup(ctx, func(table string, row map[string]any) error {
		if fmt.Sprint(row["tenant_id"]) == tenant {
			counts[table]++
		}
		return nil
	})
	return counts, errors.Join(err, st.Close())
}

// writeRows prints the rows per table that hold any, and the total.
func writeRows(w io.Writer, counts map[string]int64) error {
	var total int64
	for _, t := range slices.Sorted(maps.Keys(counts)) {
		total += counts[t]
		if counts[t] == 0 {
			continue
		}
		if _, err := fmt.Fprintf(w, "%-16s %d\n", t, counts[t]); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "%d rows\n", total)
	return err
}
