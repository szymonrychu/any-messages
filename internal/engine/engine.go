// Package engine is the local messages.Service: access checks over the store.
package engine

import (
	"context"
	"slices"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

// Engine implements messages.Service on one store.
type Engine struct {
	cfg    *config.Config
	st     *store.Store
	tenant messages.TenantID // the local tenant, "" when opened for every tenant
}

var _ messages.Service = (*Engine)(nil)

// New opens the store of tenant (cfg.DatabaseFor); tenant "" opens the shared database.
func New(ctx context.Context, cfg *config.Config, tenant string) (*Engine, error) {
	st, err := store.Open(ctx, cfg.DatabaseFor(tenant))
	if err != nil {
		return nil, err
	}
	return &Engine{cfg: cfg, st: st, tenant: messages.TenantID(tenant)}, nil
}

// Close closes the store.
func (e *Engine) Close() error { return e.st.Close() }

// Ping checks the store is reachable.
func (e *Engine) Ping(ctx context.Context) error { return e.st.Ping(ctx) }

// LocalPrincipal is the resolved identity of local commands: local.principal in
// the local tenant (else tenancy.default_tenant); group "*" grants every role.
func (e *Engine) LocalPrincipal() messages.Principal {
	lp := e.cfg.Local.Principal
	t := e.tenant
	if t == "" {
		t = messages.TenantID(e.cfg.Tenancy.DefaultTenant)
	}
	return e.Resolve(messages.Principal{
		Subject: lp.Subject, TenantID: t, Groups: lp.Groups,
		AllGroups: slices.Contains(lp.Groups, messages.WildcardGroup),
	})
}

// Resolve sets Admin when p holds the admin role of its tenant.
func (e *Engine) Resolve(p messages.Principal) messages.Principal {
	p.Admin = e.access(p.TenantID).Allows(p, messages.RoleAdmin)
	return p
}

// Tenants lists the tenants served: the local one, else the declared ones,
// else the default tenant.
func (e *Engine) Tenants() []messages.TenantID {
	if e.tenant != "" {
		return []messages.TenantID{e.tenant}
	}
	var out []messages.TenantID
	for _, tc := range e.cfg.Tenancy.Tenants {
		out = append(out, messages.TenantID(tc.Name))
	}
	if out == nil {
		out = []messages.TenantID{messages.TenantID(e.cfg.Tenancy.DefaultTenant)}
	}
	return out
}

// access is the tenant's own access block when non-empty, else the top-level one.
func (e *Engine) access(t messages.TenantID) messages.Access {
	a := e.cfg.Access
	for _, tc := range e.cfg.Tenancy.Tenants {
		if messages.TenantID(tc.Name) == t && !tc.Access.IsZero() {
			a = tc.Access
		}
	}
	return accessOf(a)
}

func accessOf(a config.Access) messages.Access {
	return messages.Access{Readers: a.Readers, Writers: a.Writers, Admins: a.Admins}
}

// Roles implements messages.Service; it needs no role so a caller can see why it
// is refused elsewhere.
func (e *Engine) Roles(_ context.Context, p messages.Principal) ([]messages.Role, error) {
	a := e.access(p.TenantID)
	var out []messages.Role
	for _, r := range messages.Roles {
		if a.Allows(p, r) {
			out = append(out, r)
		}
	}
	return out, nil
}
