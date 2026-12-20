package config

import (
	"fmt"
	"reflect"
	"slices"
)

const (
	grantRead  = "read"
	grantWrite = "write"
)

func agentTenantsHook(_, to reflect.Type, data any) (any, error) {
	if to != reflect.TypeFor[AgentTenants]() {
		return data, nil
	}
	switch d := data.(type) {
	case string:
		return AgentTenants{Tenant: d}, nil
	case []any:
		out := AgentTenants{Grants: make([]AgentGrant, 0, len(d))}
		for _, item := range d {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("a list entry must be {tenant, role}")
			}
			tenant, _ := m["tenant"].(string)
			role, _ := m["role"].(string)
			out.Grants = append(out.Grants, AgentGrant{Tenant: tenant, Role: role})
		}
		return out, nil
	}
	return nil, fmt.Errorf("must be a tenant name or a list of {tenant, role}")
}

func (a AgentTenants) validate(p *problems, path string) {
	if len(a.Grants) == 0 {
		if !tenantRe.MatchString(a.Tenant) {
			p.add("%s: %q is not a tenant name and the list of grants is empty", path, a.Tenant)
		}
		return
	}
	var seen []string
	for i, g := range a.Grants {
		gp := fmt.Sprintf("%s[%d]", path, i)
		switch {
		case !tenantRe.MatchString(g.Tenant):
			p.add("%s.tenant: %q must match %s", gp, g.Tenant, tenantRe)
		case slices.Contains(seen, g.Tenant):
			p.add("%s.tenant: %q is duplicated", gp, g.Tenant)
		}
		seen = append(seen, g.Tenant)
		p.oneOf(gp+".role", g.Role, grantRead, grantWrite)
	}
}

func (t Tenancy) bound() bool {
	for _, a := range t.Agents {
		if len(a.Grants) > 0 {
			return true
		}
	}
	return false
}
