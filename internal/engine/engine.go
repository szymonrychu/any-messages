// Package engine is the local messages.Service: access checks over the store.
package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/scope"
	"github.com/szymonrychu/any-messages/internal/store"
)

// Engine implements messages.Service on one store.
type Engine struct {
	cfg    *config.Config
	st     *store.Store
	tenant messages.TenantID // the local tenant, "" when opened for every tenant
	scope  scope.Source
	live   *config.Live
}

type Option func(*Engine)

func WithScope(s scope.Source) Option { return func(e *Engine) { e.scope = s } }

func WithTenancy(l *config.Live) Option { return func(e *Engine) { e.live = l } }

func (e *Engine) tenancy() config.Tenancy {
	if e.live != nil {
		return e.live.Load()
	}
	return e.cfg.Tenancy
}

var _ messages.Service = (*Engine)(nil)

// New opens the store of tenant (cfg.DatabaseFor); tenant "" opens the shared database.
func New(ctx context.Context, cfg *config.Config, tenant string, opts ...Option) (*Engine, error) {
	st, err := store.Open(ctx, cfg.DatabaseFor(tenant))
	if err != nil {
		return nil, err
	}
	e := &Engine{cfg: cfg, st: st, tenant: messages.TenantID(tenant)}
	for _, o := range opts {
		o(e)
	}
	return e, nil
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
		t = messages.TenantID(e.tenancy().DefaultTenant)
	}
	return e.Resolve(messages.Principal{
		Subject: lp.Subject, TenantID: t, Groups: lp.Groups,
		AllGroups: slices.Contains(lp.Groups, messages.WildcardGroup),
	})
}

// Resolve sets Admin when p holds the admin role of its tenant.
func (e *Engine) Resolve(p messages.Principal) messages.Principal {
	p.Admin = e.isAdmin(p)
	return p
}

// Tenants lists the tenants served: the local one, else the declared ones,
// else the default tenant.
func (e *Engine) Tenants() []messages.TenantID {
	if e.tenant != "" {
		return []messages.TenantID{e.tenant}
	}
	ten := e.tenancy()
	var out []messages.TenantID
	for _, tc := range ten.Tenants {
		out = append(out, messages.TenantID(tc.Name))
	}
	if out == nil {
		out = []messages.TenantID{messages.TenantID(ten.DefaultTenant)}
	}
	return out
}

// access is the tenant's own access block when non-empty, else the top-level one.
func (e *Engine) access(t messages.TenantID) messages.Access {
	a := e.cfg.Access
	for _, tc := range e.tenancy().Tenants {
		if messages.TenantID(tc.Name) == t && !tc.Access.IsZero() {
			a = tc.Access
		}
	}
	return accessOf(a)
}

func (e *Engine) isAdmin(p messages.Principal) bool {
	return e.access(p.TenantID).Allows(p, messages.RoleAdmin)
}

func accessOf(a config.Access) messages.Access {
	return messages.Access{Readers: a.Readers, Members: a.Members, Admins: a.Admins}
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

// allow refuses p unless it holds role r in its tenant.
func (e *Engine) allow(p messages.Principal, r messages.Role) error {
	if p.TenantID == "" {
		return fmt.Errorf("%w: no tenant", messages.ErrForbidden)
	}
	if e.access(p.TenantID).Allows(p, r) {
		return nil
	}
	return messages.Refused(messages.ErrForbidden, fmt.Sprintf("forbidden: %s needs the %s role in tenant %s", p.By(), r, p.TenantID))
}

// read checks role r, then runs fn in a read transaction.
func (e *Engine) read(ctx context.Context, p messages.Principal, r messages.Role, fn func(*store.Tx) error) error {
	if err := e.allow(p, r); err != nil {
		return err
	}
	return e.st.Read(ctx, fn)
}

// write checks role r before anything else, so a caller below it never learns
// whether its input is valid, then runs fn in a write transaction.
func (e *Engine) write(ctx context.Context, p messages.Principal, r messages.Role, fn func(*store.Tx) error) error {
	if err := e.allow(p, r); err != nil {
		return err
	}
	return e.st.Tx(ctx, fn)
}
