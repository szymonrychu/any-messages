package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/szymonrychu/any-messages/internal/backup"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/migrations"
	"github.com/szymonrychu/any-messages/internal/store"
)

// BackupReport describes a backup archive: its source database and the rows
// of each table.
type BackupReport struct {
	Dialect       string           `json:"dialect"`
	SchemaVersion int64            `json:"schema_version"`
	Rows          map[string]int64 `json:"rows"`
}

// RequireAdmin returns the local principal of tenant when it holds the admin
// role in the top-level access block and in every declared tenant, since a
// backup spans every tenant. It reads config only, so a refused run never
// opens (or creates) the database.
func RequireAdmin(cfg *config.Config, tenant string) (messages.Principal, error) {
	e := &Engine{cfg: cfg, tenant: messages.TenantID(tenant)}
	p := e.LocalPrincipal()
	blocks := []messages.Access{accessOf(cfg.Access)}
	for _, tc := range cfg.Tenancy.Tenants {
		if !tc.Access.IsZero() {
			blocks = append(blocks, accessOf(tc.Access))
		}
	}
	byGroup := p
	byGroup.Admin = false // Resolve set it from one block only
	for _, a := range blocks {
		if !a.Allows(byGroup, messages.RoleAdmin) {
			return p, fmt.Errorf("%w: a backup spans every tenant, so %s needs the admin role in access and in every tenant's own access block", messages.ErrForbidden, p.Subject)
		}
	}
	p.Admin = true
	return p, nil
}

// AdminExport writes every row of every tenant as a backup archive, spooling
// table data in spoolDir ("" is os.TempDir).
func (e *Engine) AdminExport(ctx context.Context, p messages.Principal, w io.Writer, spoolDir string) (BackupReport, error) {
	if !p.Admin {
		return BackupReport{}, fmt.Errorf("%w: a backup needs an admin principal", messages.ErrForbidden)
	}
	bw := backup.NewWriter(w, store.BackupTableNames(), backup.WithSpoolDir(spoolDir), backup.WithContext(ctx))
	if err := e.st.ExportBackup(ctx, bw.Row); err != nil {
		return BackupReport{}, errors.Join(err, bw.Abort())
	}
	m := backup.Manifest{Dialect: e.st.Dialect(), SchemaVersion: e.st.Version(), CreatedAt: time.Now().UTC()}
	if err := bw.Close(m); err != nil {
		return BackupReport{}, err
	}
	return report(m, bw.Tables()), nil
}

// AdminImport restores an archive of either dialect written at this binary's
// schema version, wiping every tenant first when replace is set.
func (e *Engine) AdminImport(ctx context.Context, p messages.Principal, r io.Reader, replace bool) (BackupReport, error) {
	if !p.Admin {
		return BackupReport{}, fmt.Errorf("%w: a backup needs an admin principal", messages.ErrForbidden)
	}
	rd, err := backup.NewReader(ctx, r, backup.DefaultLimits)
	if err != nil {
		return BackupReport{}, invalidFormat(err)
	}
	defer func() { _ = rd.Close() }()
	m := rd.Manifest
	if err := checkSchema(m); err != nil {
		return BackupReport{}, err
	}
	if err := checkTables(m); err != nil {
		return BackupReport{}, err
	}
	next := func() (string, map[string]any, error) {
		t, row, err := rd.Next()
		return t, row, invalidFormat(err)
	}
	if err := e.st.ImportBackup(ctx, replace, next); err != nil {
		return BackupReport{}, err
	}
	return report(m, m.Tables), nil
}

// invalidFormat maps an archive format error to messages.ErrInvalid and leaves any
// other error (read, cancellation) alone.
func invalidFormat(err error) error {
	if errors.Is(err, backup.ErrFormat) {
		return fmt.Errorf("%w: %w", messages.ErrInvalid, err)
	}
	return err
}

// checkTables requires exactly the store's tables before anything is wiped.
func checkTables(m backup.Manifest) error {
	want := store.BackupTableNames()
	got := make([]string, len(m.Tables))
	for i, t := range m.Tables {
		got[i] = t.Name
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: backup tables %v differ from this binary's %v", messages.ErrInvalid, got, want)
	}
	return nil
}

// checkSchema accepts only the version this binary migrates the archive's
// dialect to: newer needs a newer binary, older could miss a data backfill.
func checkSchema(m backup.Manifest) error {
	latest, err := migrations.Latest(migrations.Driver(m.Dialect))
	if err != nil {
		return fmt.Errorf("%w: backup dialect %q", messages.ErrInvalid, m.Dialect)
	}
	switch {
	case m.SchemaVersion > latest:
		return fmt.Errorf("%w: backup schema %s %d is newer than this binary's %d; restore with a newer any-messages", messages.ErrInvalid, m.Dialect, m.SchemaVersion, latest)
	case m.SchemaVersion < latest:
		return fmt.Errorf("%w: backup schema %s %d is older than this binary's %d; restore with the any-messages that wrote it, then export again", messages.ErrInvalid, m.Dialect, m.SchemaVersion, latest)
	}
	return nil
}

func report(m backup.Manifest, tables []backup.Table) BackupReport {
	rep := BackupReport{Dialect: m.Dialect, SchemaVersion: m.SchemaVersion, Rows: map[string]int64{}}
	for _, t := range tables {
		rep.Rows[t.Name] = t.Rows
	}
	return rep
}
