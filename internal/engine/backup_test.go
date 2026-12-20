package engine_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/backup"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

func TestRequireAdminNeedsAdminInEveryAccessBlock(t *testing.T) {
	cfg := config.Default()
	cfg.Local.Principal = config.Principal{Subject: "ops", Groups: []string{"ops"}}
	cfg.Access = config.Access{Admins: []string{"ops"}}
	if _, err := engine.RequireAdmin(&cfg, ""); err != nil {
		t.Fatalf("admin everywhere: %v", err)
	}
	cfg.Tenancy.Tenants = []config.TenantConfig{{Name: "a", Groups: []string{"g"}, Access: config.Access{Admins: []string{"other"}}}}
	_, err := engine.RequireAdmin(&cfg, "")
	wantErr(t, err, messages.ErrForbidden)
	cfg.Tenancy.Tenants[0].Access = config.Access{}
	if _, err := engine.RequireAdmin(&cfg, ""); err != nil {
		t.Fatalf("an empty tenant block falls back to the top level: %v", err)
	}
}

func TestAdminBackupNeedsAnAdminPrincipal(t *testing.T) {
	e := newEngine(t)
	_, err := e.AdminExport(t.Context(), who(tenantA, "w"), &bytes.Buffer{}, t.TempDir())
	wantErr(t, err, messages.ErrForbidden)
	_, err = e.AdminImport(t.Context(), who(tenantA, "w"), &bytes.Buffer{}, true)
	wantErr(t, err, messages.ErrForbidden)
}

func TestAdminBackupRoundTripOfTheEmptySchema(t *testing.T) {
	src, dst := newEngine(t), newEngine(t)
	admin := src.LocalPrincipal()
	var archive bytes.Buffer
	rep, err := src.AdminExport(t.Context(), admin, &archive, t.TempDir())
	if err != nil || rep.Dialect != "sqlite" || rep.SchemaVersion != 1 || len(rep.Rows) != len(store.BackupTables) {
		t.Fatalf("export %+v (%v)", rep, err)
	}
	for table, n := range rep.Rows {
		if n != 0 {
			t.Errorf("table %s: %d rows in an empty schema", table, n)
		}
	}
	if rep, err = dst.AdminImport(t.Context(), dst.LocalPrincipal(), &archive, false); err != nil || rep.SchemaVersion != 1 {
		t.Fatalf("import %+v (%v)", rep, err)
	}
}

func TestAdminImportRefusesAnotherSchemaVersion(t *testing.T) {
	e := newEngine(t)
	for _, version := range []int64{0, 2} {
		var archive bytes.Buffer
		w := backup.NewWriter(&archive, nil)
		if err := w.Close(backup.Manifest{Dialect: "sqlite", SchemaVersion: version, CreatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		_, err := e.AdminImport(t.Context(), e.LocalPrincipal(), &archive, true)
		wantErr(t, err, messages.ErrInvalid)
	}
}

func TestAdminImportRefusesGarbage(t *testing.T) {
	e := newEngine(t)
	_, err := e.AdminImport(t.Context(), e.LocalPrincipal(), bytes.NewReader([]byte("not an archive")), true)
	wantErr(t, err, messages.ErrInvalid)
}

func TestRequireAdminAllowsAnAllGroupsPrincipalInEveryBlock(t *testing.T) {
	cfg := config.Default()
	cfg.Local.Principal = config.Principal{Subject: "ops", Groups: []string{messages.WildcardGroup}}
	cfg.Access = config.Access{Admins: []string{"nobody"}}
	cfg.Tenancy.Tenants = []config.TenantConfig{{Name: "a", Groups: []string{"g"}, Access: config.Access{Admins: []string{"other"}}}}
	p, err := engine.RequireAdmin(&cfg, "")
	if err != nil || !p.Admin {
		t.Fatalf("all-groups principal: admin %v, err %v", p.Admin, err)
	}
}

func TestRequireAdminRefusesALocalTenantBlockWithoutAdmins(t *testing.T) {
	cfg := config.Default()
	cfg.Local.Principal = config.Principal{Subject: "ops", Groups: []string{"ops"}}
	cfg.Access = config.Access{Admins: []string{"ops"}}
	cfg.Tenancy.Tenants = []config.TenantConfig{{Name: "a", Groups: []string{"g"}, Access: config.Access{Readers: []string{"ops"}, Writers: []string{"ops"}}}}
	_, err := engine.RequireAdmin(&cfg, "a")
	wantErr(t, err, messages.ErrForbidden)
}

func TestAdminTenantPurgeRefusesAConfiguredTenant(t *testing.T) {
	e := newEngine(t, func(c *config.Config) {
		c.Tenancy.Tenants = []config.TenantConfig{{Name: "live-test", Groups: []string{"g"}}}
	})
	_, err := e.AdminTenantPurge(t.Context(), messages.Principal{Subject: "local", Admin: true}, "live-test")
	wantErr(t, err, messages.ErrConflict)
}
