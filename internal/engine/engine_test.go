package engine_test

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
)

const tenantA messages.TenantID = "a"

// newEngine opens an engine on a temp SQLite file; edit changes the config first.
func newEngine(t testing.TB, edit ...func(*config.Config)) *engine.Engine {
	t.Helper()
	cfg := config.Default()
	cfg.Database = config.Database{Driver: "sqlite", URL: "file:" + filepath.Join(t.TempDir(), "messages.db")}
	cfg.Access = config.Access{Readers: []string{"r"}, Members: []string{"m"}, Admins: []string{"adm"}}
	for _, f := range edit {
		f(&cfg)
	}
	e, err := engine.New(t.Context(), &cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e
}

func who(tenant messages.TenantID, groups ...string) messages.Principal {
	return messages.Principal{Subject: "u-" + string(tenant), TenantID: tenant, Groups: groups}
}

func TestRolesPerPrincipal(t *testing.T) {
	e := newEngine(t)
	tests := []struct {
		name string
		p    messages.Principal
		want []messages.Role
	}{
		{"stranger", who(tenantA, "x"), nil},
		{"reader", who(tenantA, "r"), []messages.Role{messages.RoleRead}},
		{"member", who(tenantA, "m"), []messages.Role{messages.RoleRead, messages.RoleMember}},
		{"admin", who(tenantA, "adm"), []messages.Role{messages.RoleRead, messages.RoleMember, messages.RoleAdmin}},
		{"all groups", messages.Principal{Subject: "local", TenantID: tenantA, AllGroups: true}, []messages.Role{messages.RoleRead, messages.RoleMember, messages.RoleAdmin}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.Roles(t.Context(), tc.p)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("roles = %v (%v), want %v", got, err, tc.want)
			}
		})
	}
}

func TestTenantAccessBlockReplacesTheTopLevelOne(t *testing.T) {
	e := newEngine(t, func(c *config.Config) {
		c.Tenancy.Tenants = []config.TenantConfig{
			{Name: "a", Groups: []string{"ga"}, Access: config.Access{Members: []string{"a-members"}}},
			{Name: "b", Groups: []string{"gb"}},
		}
	})
	roles := func(p messages.Principal) []messages.Role {
		r, err := e.Roles(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if got := roles(who("a", "a-members")); !slices.Equal(got, []messages.Role{messages.RoleRead, messages.RoleMember}) {
		t.Errorf("tenant a's own block: %v", got)
	}
	if got := roles(who("a", "m")); len(got) != 0 {
		t.Errorf("the top-level members must not apply in tenant a: %v", got)
	}
	if got := roles(who("b", "m")); !slices.Equal(got, []messages.Role{messages.RoleRead, messages.RoleMember}) {
		t.Errorf("tenant b falls back to the top-level block: %v", got)
	}
}

func TestTenantsListsLocalThenDeclaredThenDefault(t *testing.T) {
	declared := func(c *config.Config) {
		c.Tenancy.Tenants = []config.TenantConfig{{Name: "a", Groups: []string{"g"}}, {Name: "b", Groups: []string{"g"}}}
	}
	if got := newEngine(t, declared).Tenants(); !slices.Equal(got, []messages.TenantID{"a", "b"}) {
		t.Errorf("declared: %v", got)
	}
	if got := newEngine(t).Tenants(); !slices.Equal(got, []messages.TenantID{"default"}) {
		t.Errorf("default: %v", got)
	}
}

func TestLocalPrincipalHoldsEveryRoleAndIsResolved(t *testing.T) {
	e := newEngine(t)
	p := e.LocalPrincipal()
	if p.Subject != "local" || p.TenantID != "default" || !p.Admin {
		t.Fatalf("local principal %+v", p)
	}
	if got, _ := e.Roles(t.Context(), p); !slices.Equal(got, messages.Roles) {
		t.Fatalf("local roles %v", got)
	}
}

func TestResolveSetsAdminFromTheAdminGroup(t *testing.T) {
	e := newEngine(t)
	if !e.Resolve(who(tenantA, "adm")).Admin {
		t.Error("admin group not resolved to Admin")
	}
	if e.Resolve(who(tenantA, "m")).Admin {
		t.Error("writer resolved to Admin")
	}
}

func TestPingReachesTheStore(t *testing.T) {
	if err := newEngine(t).Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestLiveTenancyDrivesTenantsAndAccess(t *testing.T) {
	base := config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{{Name: "a", Groups: []string{"g"}}}}
	live := config.NewLive(base)
	cfg := config.Default()
	cfg.Database = config.Database{Driver: "sqlite", URL: "file:" + filepath.Join(t.TempDir(), "messages.db")}
	cfg.Access = config.Access{Members: []string{"m"}}
	cfg.Tenancy = base
	e, err := engine.New(t.Context(), &cfg, "", engine.WithTenancy(live))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	live.Store(config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{
		{Name: "a", Groups: []string{"g"}},
		{Name: "feed", Groups: []string{"g"}, Access: config.Access{Admins: []string{"boss"}}},
	}})
	if got := e.Tenants(); !slices.Equal(got, []messages.TenantID{"a", "feed"}) {
		t.Fatalf("Tenants = %v, the pusher reads this list", got)
	}
	if !e.Resolve(who("feed", "boss")).Admin {
		t.Fatal("the access block of a live tenant must apply")
	}
}
