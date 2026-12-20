package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
)

func newAdminCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "admin",
		Short: "Administer the local database (full backup export and import)",
		Long: `Commands for the operator of a local database. They open the database directly,
never a remote, and need a local principal with the admin role in every tenant.`,
	}
	cmd.AddCommand(newAdminExportCmd(), newAdminImportCmd(), newTenantPurgeCmd())
	return cmd
}

// adminRun checks the admin gate from config alone (so a refused run never
// opens or creates the database), opens the local engine and runs f.
func adminRun(cmd *cobra.Command, f func(ctx context.Context, e *engine.Engine, p messages.Principal) (engine.BackupReport, error)) (err error) {
	var rep engine.BackupReport
	err = adminOpen(cmd, func(ctx context.Context, _ *config.Config, _ string, e *engine.Engine, p messages.Principal) (err error) {
		rep, err = f(ctx, e, p)
		return err
	})
	if errors.Is(err, messages.ErrExists) {
		return fmt.Errorf("the database already holds data: import into an empty database, or pass --replace to wipe it and restore: %w", err)
	}
	if err != nil {
		return err
	}
	return printResult(cmd, rep, func(w io.Writer) error {
		var total int64
		for _, t := range slices.Sorted(maps.Keys(rep.Rows)) {
			total += rep.Rows[t]
			if _, err := fmt.Fprintf(w, "%-16s %d\n", t, rep.Rows[t]); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintf(w, "%d tables, %d rows (%s, schema %d)\n", len(rep.Rows), total, rep.Dialect, rep.SchemaVersion)
		return err
	})
}

// adminOpen is the gate and the engine of the admin commands: it runs f with
// the config, the local tenant, the engine and the admin principal.
func adminOpen(cmd *cobra.Command, f func(ctx context.Context, cfg *config.Config, tenant string, e *engine.Engine, p messages.Principal) error) (err error) {
	cfg, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	if cfg.Remote.URL != "" {
		return &ConfigError{Err: errors.New("admin commands are local only: unset remote.url (they read and write the local database directly)")}
	}
	tenant, err := localTenant(cmd)
	if err != nil {
		return err
	}
	p, err := engine.RequireAdmin(cfg, tenant)
	if err != nil {
		return err
	}
	// The first SIGINT or SIGTERM cancels the context so deferred cleanup
	// removes temp and spool files; a second one kills the process.
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		stop()
	}()
	e, err := engine.New(ctx, cfg, tenant)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, e.Close()) }()
	return f(ctx, cfg, tenant, e, p)
}

func newAdminExportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "export --out <backup.tar.gz>",
		Short: "Write a full backup of the local database (every tenant, every table) to a .tar.gz",
		Long: `Write a full copy of the local database: every table of every tenant, ids kept. The archive
is portable: import it into SQLite or Postgres. Admin only. Stop the server
first; the archive is spooled in the directory of --out, so that needs room for
the uncompressed data. The file appears only when the export succeeded.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, _ := cmd.Flags().GetString("out")
			if out == "" {
				return usagef("--out is required")
			}
			dir := filepath.Dir(out)
			return adminRun(cmd, func(ctx context.Context, e *engine.Engine, p messages.Principal) (rep engine.BackupReport, err error) {
				// Write beside --out and rename on success, so a failed export
				// never touches an existing --out file.
				f, err := os.CreateTemp(dir, ".any-messages-export-*")
				if err != nil {
					return rep, err
				}
				rep, err = e.AdminExport(ctx, p, f, dir)
				if err == nil {
					err = f.Sync() // a crash after the rename must not leave an empty --out
				}
				if err = errors.Join(err, f.Close()); err == nil {
					err = os.Rename(f.Name(), out)
				}
				if err != nil {
					_ = os.Remove(f.Name())
				}
				return rep, err
			})
		},
	}
	cmd.Flags().String("out", "", "archive file to write (required)")
	return cmd
}

func newAdminImportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "import <backup.tar.gz> [--replace]",
		Short: "Restore a full backup into the local database",
		Long: `Restore an archive written by admin export, from SQLite or Postgres into either.
The database must hold no data unless --replace is given, which wipes every
tenant's data first. The archive must carry the schema version of this binary:
restore an older archive with the binary that wrote it, then export again.
Admin only. Stop the server first.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			replace, _ := cmd.Flags().GetBool("replace")
			return adminRun(cmd, func(ctx context.Context, e *engine.Engine, p messages.Principal) (engine.BackupReport, error) {
				f, err := os.Open(args[0])
				if err != nil {
					return engine.BackupReport{}, err
				}
				defer func() { _ = f.Close() }()
				return e.AdminImport(ctx, p, f, replace)
			})
		},
	}
	cmd.Flags().Bool("replace", false, "wipe the database (every tenant) before restoring")
	return cmd
}
