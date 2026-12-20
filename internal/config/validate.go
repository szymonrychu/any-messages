package config

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// roles are the valid server roles.
var roles = []string{string(RoleAPI), string(RoleMCP), string(RoleWorker)}

// wildcardGroup matches every role group; it is valid only in local.principal.groups.
const wildcardGroup = "*"

// PersonNameRe is what a shown name may look like: a person's preferred_username
// and every auth.agent_clients value. No spaces or brackets, so a name never
// reads like "agents (implementor)".
var PersonNameRe = regexp.MustCompile(`^[\p{L}\p{N}._@+-]{1,64}$`)

var tenantRe = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// CheckTenant reports whether name is a valid tenant name; it wraps ErrInvalid.
func CheckTenant(name string) error {
	if !tenantRe.MatchString(name) {
		return fmt.Errorf("tenant %q must match %s: %w", name, tenantRe, ErrInvalid)
	}
	return nil
}

// problems collects validation messages.
type problems []error

func (p *problems) add(format string, a ...any) { *p = append(*p, fmt.Errorf(format, a...)) }

func (p problems) err() error {
	if len(p) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrInvalid, errors.Join(p...))
}

func (p *problems) oneOf(path, val string, allowed ...string) {
	if !slices.Contains(allowed, val) {
		p.add("%s: %q is not one of %v", path, val, allowed)
	}
}

// httpURL reports whether raw is an http or https URL with a host.
func httpURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https")
}

// deliverURL reports whether raw is an https URL, or an http URL to an
// in-cluster Service host.
func deliverURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	h := u.Hostname()
	return u.Scheme == "https" || u.Scheme == "http" && (strings.HasSuffix(h, ".svc") || strings.HasSuffix(h, ".svc.cluster.local"))
}

// Validate checks the configuration and reports every problem at once.
func (c Config) Validate() error {
	var p problems
	p.oneOf("database.driver", c.Database.Driver, "sqlite", "postgres")
	if c.Database.Driver == "postgres" && c.Database.URL == "" {
		p.add("database.url: required for the postgres driver")
	}
	if c.Database.URL == "" && c.Database.Driver == "sqlite" {
		p.add("database.url: required")
	}
	p.oneOf("log.level", c.Log.Level, "debug", "info", "warn", "error")
	p.oneOf("log.format", c.Log.Format, "text", "json")
	if iss := c.Auth.OIDC.Issuer; iss != "" {
		if u, err := url.Parse(iss); err != nil || u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || !Loopback(u.Hostname())) {
			p.add("auth.oidc.issuer: %q must be an https URL (http only on a loopback host)", iss)
		}
	}
	for _, from := range slices.Sorted(maps.Keys(c.Auth.Claims.GroupsMap)) {
		if to := c.Auth.Claims.GroupsMap[from]; to == "" || to == wildcardGroup {
			p.add("auth.claims.groups_map.%s: %q is not a group a token may grant (empty, or the wildcard reserved for local.principal.groups)", from, to)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(c.Auth.AgentClients)) {
		if id == "" || !PersonNameRe.MatchString(c.Auth.AgentClients[id]) {
			p.add("auth.agent_clients: client %q needs a name matching %s", id, PersonNameRe)
		}
	}
	for _, id := range c.Auth.ServiceClients {
		if _, agent := c.Auth.AgentClients[id]; id == "" || agent {
			p.add("auth.service_clients: %q must be non-empty and not also an agent client", id)
		}
	}
	if !tenantRe.MatchString(c.Tenancy.DefaultTenant) {
		p.add("tenancy.default_tenant: %q must match %s", c.Tenancy.DefaultTenant, tenantRe)
	}
	seen := map[string]bool{}
	for i, t := range c.Tenancy.Tenants {
		path := fmt.Sprintf("tenancy.tenants[%d]", i)
		switch {
		case !tenantRe.MatchString(t.Name):
			p.add("%s.name: %q must match %s", path, t.Name, tenantRe)
		case seen[t.Name]:
			p.add("%s.name: %q is duplicated", path, t.Name)
		}
		seen[t.Name] = true
		if len(t.Groups) == 0 {
			p.add("%s.groups: at least one group required", path)
		}
		if slices.Contains(t.Groups, wildcardGroup) {
			p.add("%s.groups: group %q is reserved for local.principal.groups", path, wildcardGroup)
		}
		t.Access.validate(&p, path+".access")
	}
	c.Tenancy.Feed.validate(&c.Tenancy, &p)
	for _, agent := range slices.Sorted(maps.Keys(c.Tenancy.Agents)) {
		c.Tenancy.Agents[agent].validate(&p, "tenancy.agents."+agent)
	}
	c.Access.validate(&p, "access")
	if c.Remote.URL != "" && !httpURL(c.Remote.URL) {
		p.add("remote.url: must be an http or https URL")
	}
	return p.err()
}

func (a Access) validate(p *problems, path string) {
	for _, r := range []struct {
		name   string
		groups []string
	}{{"readers", a.Readers}, {"members", a.Members}, {"admins", a.Admins}} {
		if slices.Contains(r.groups, wildcardGroup) {
			p.add("%s.%s: group %q is reserved for local.principal.groups", path, r.name, wildcardGroup)
		}
	}
}

func (c Config) validateRoles(p *problems) {
	for i, r := range c.Server.Roles {
		p.oneOf(fmt.Sprintf("server.roles[%d]", i), r, roles...)
	}
}

// Loopback reports whether host is localhost or a loopback IP.
func Loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ValidateServe checks what only a serving process needs, on top of Validate:
// known roles, and with an issuer the audience and the
// public URL (it names the protected resource). Client commands never call it.
func (c Config) ValidateServe() error {
	var p problems
	c.validateRoles(&p)
	if c.Auth.OIDC.Issuer != "" {
		if c.Auth.OIDC.Audience == "" {
			p.add("auth.oidc.audience: required to serve when auth.oidc.issuer is set")
		}
		if c.Server.PublicURL == "" {
			p.add("server.public_url: required to serve when auth.oidc.issuer is set (it names the protected resource)")
		}
	}
	if c.Server.AgentsListen != "" && !httpURL(c.Kagent.Address) {
		p.add("kagent.address: an http or https URL is required to serve server.agents_listen")
	}
	if c.Tenancy.bound() && c.Deliver.URL == "" {
		p.add("deliver.url: required when a tenancy.agents entry is a list, the session's project is read from any-agents")
	}
	if c.Server.Has(RoleWorker) && c.Deliver.URL == "" && c.RAG.URL == "" {
		p.add("server.roles: the worker role needs deliver.url or rag.url")
	}
	c.validateRAG(&p)
	if c.Deliver.URL != "" {
		if !deliverURL(c.Deliver.URL) {
			p.add("deliver.url: %q must be an https URL (http only to an in-cluster host ending in .svc or .svc.cluster.local), it carries the ServiceAccount token", c.Deliver.URL)
		}
		if c.Deliver.TokenFile == "" {
			p.add("deliver.token_file: required with deliver.url")
		}
		if c.Deliver.HourlyBudget < 1 {
			p.add("deliver.hourly_budget: must be at least 1")
		}
	}
	return p.err()
}

func (c Config) validateRAG(p *problems) {
	if c.RAG.URL == "" {
		return
	}
	if !httpURL(c.RAG.URL) {
		p.add("rag.url: must be an http or https URL")
	} else if u, err := url.Parse(c.RAG.URL); c.RAG.Token != "" && err == nil && u.Scheme == "http" && !Loopback(u.Hostname()) {
		p.add("rag.token: refusing to send a token over cleartext http to %s, use https", u.Hostname())
	}
	if c.RAG.ClientSecret == "" && (c.RAG.TokenURL != "" || c.RAG.ClientID != "") {
		p.add("rag.client_secret: required when rag.token_url or rag.client_id is set")
	}
	if c.RAG.ClientSecret != "" {
		if c.RAG.Token != "" {
			p.add("rag.client_secret: set either rag.token or rag.client_secret, not both")
		}
		if c.RAG.TokenURL == "" {
			p.add("rag.token_url: required with rag.client_secret")
		} else if u, err := url.Parse(c.RAG.TokenURL); err != nil || !httpURL(c.RAG.TokenURL) {
			p.add("rag.token_url: must be an http or https URL")
		} else if u.Scheme == "http" && !Loopback(u.Hostname()) {
			p.add("rag.token_url: refusing to send the client secret over cleartext http to %s, use https", u.Hostname())
		}
		if c.RAG.ClientID == "" {
			p.add("rag.client_id: required with rag.client_secret")
		}
		if u, err := url.Parse(c.RAG.URL); err == nil && u.Scheme == "http" && !Loopback(u.Hostname()) {
			p.add("rag.client_secret: refusing to send a token over cleartext http to %s, use https", u.Hostname())
		}
	}
	if c.RAG.Collection == "" {
		p.add("rag.collection: required")
	}
	if c.RAG.Interval < time.Second {
		p.add("rag.interval: must be at least 1s")
	}
}

func (f TenancyFeed) validate(t *Tenancy, p *problems) {
	if f.URL == "" {
		return
	}
	if !deliverURL(f.URL) {
		p.add("tenancy.feed.url: %q must be an https URL (http only to an in-cluster host ending in .svc or .svc.cluster.local), it carries the ServiceAccount token", f.URL)
	}
	if f.TokenFile == "" {
		p.add("tenancy.feed.token_file: required with tenancy.feed.url")
	}
	if f.Every < time.Second {
		p.add("tenancy.feed.every: must be at least 1s")
	}
	if f.Stale <= f.Every {
		p.add("tenancy.feed.stale: must be more than tenancy.feed.every")
	}
	if len(t.Tenants) == 0 {
		p.add("tenancy.feed.url: needs tenancy.tenants, the feed adds tenants to the declared ones")
	}
	if len(f.Groups) == 0 || slices.Contains(f.Groups, wildcardGroup) || slices.Contains(f.Groups, "") {
		p.add("tenancy.feed.groups: at least one group required, none empty or %q", wildcardGroup)
	}
	for i, r := range f.Reserved {
		if !tenantRe.MatchString(r) {
			p.add("tenancy.feed.reserved[%d]: %q must match %s", i, r, tenantRe)
		}
	}
}
