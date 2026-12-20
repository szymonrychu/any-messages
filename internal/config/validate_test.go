package config_test

import (
	"strings"
	"testing"

	"github.com/szymonrychu/any-messages/internal/config"
)

func TestValidateRejects(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{"unknown driver", "database: {driver: mysql}", "database.driver"},
		{"postgres without url", "database: {driver: postgres, url: ''}", "database.url"},
		{"bad tenant name", "tenancy: {tenants: [{name: Acme, groups: [g]}]}", "tenancy.tenants[0].name"},
		{"duplicate tenant", "tenancy: {tenants: [{name: a, groups: [g]}, {name: a, groups: [h]}]}", "duplicated"},
		{"tenant without groups", "tenancy: {tenants: [{name: a}]}", "tenancy.tenants[0].groups"},
		{"tenant wildcard group", "tenancy: {tenants: [{name: a, groups: ['*']}]}", "tenancy.tenants[0].groups"},
		{"bad default tenant", "tenancy: {default_tenant: 'A b'}", "tenancy.default_tenant"},
		{"wildcard in access", "access: {members: ['*']}", "access.members"},
		{"wildcard in tenant access", "tenancy: {tenants: [{name: a, groups: [g], access: {admins: ['*']}}]}", "tenancy.tenants[0].access.admins"},
		{"http issuer", "auth: {oidc: {issuer: 'http://idp.example.com'}}", "auth.oidc.issuer"},
		{"bad remote url", "remote: {url: 'ftp://x'}", "remote.url"},
		{"bad log level", "log: {level: loud}", "log.level"},
		{"removed web ui", "ui: {session_key: x}", "ui"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := config.Load(config.Options{Path: writeYAML(t, tt.yaml+"\n")})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want error containing %q, got %v", tt.want, err)
			}
			if !errorsIs(err, config.ErrInvalid) {
				t.Errorf("want ErrInvalid: %v", err)
			}
		})
	}
}

func TestValidateAccepts(t *testing.T) {
	path := writeYAML(t, `
auth: {oidc: {issuer: "http://localhost:9000"}}
local: {principal: {subject: me, groups: ["*"]}}
tenancy:
  tenants:
    - {name: a, groups: [g], access: {members: [lead]}}
`)
	if _, _, err := config.Load(config.Options{Path: path}); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestValidateReportsEveryProblem(t *testing.T) {
	_, _, err := config.Load(config.Options{Path: writeYAML(t, "log: {level: loud}\ndatabase: {driver: mysql}\n")})
	if err == nil || !strings.Contains(err.Error(), "log.level") || !strings.Contains(err.Error(), "database.driver") {
		t.Errorf("want both problems, got %v", err)
	}
}

func TestValidateServe(t *testing.T) {
	okAuth := func() config.Config {
		c := config.Default()
		c.Auth.OIDC = config.OIDC{Issuer: "https://idp.example.com", Audience: "any-messages", ClientID: "cid"}
		c.Server.PublicURL = "https://messages.example.com"
		return c
	}
	tests := []struct {
		name   string
		mutate func(*config.Config)
		want   string
	}{
		{"unknown role", func(c *config.Config) { c.Server.Roles = []string{"web"} }, "server.roles"},
		{"auth without public url", func(c *config.Config) { c.Server.PublicURL = "" }, "server.public_url"},
		{"removed ui role", func(c *config.Config) { c.Server.Roles = []string{"api", "ui"} }, "server.roles"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := okAuth()
			tt.mutate(&c)
			err := c.ValidateServe()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want %q, got %v", tt.want, err)
			}
		})
	}
	if err := okAuth().ValidateServe(); err != nil {
		t.Errorf("complete serve config rejected: %v", err)
	}
	if err := config.Default().ValidateServe(); err != nil {
		t.Errorf("no auth: nothing more is required: %v", err)
	}
}

func TestDeliverURLIsHTTPSOutsideTheCluster(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://agents.example.com":                         true,
		"http://any-agents-deliver.agents.svc:8090":          true,
		"http://any-agents-deliver.agents.svc.cluster.local": true,
		"http://agents.example.com":                          false,
		"http://any-agents-deliver:8090":                     false,
		"http://svc.example.com":                             false,
	} {
		c := config.Default()
		c.Deliver = config.Deliver{URL: url, TokenFile: "/token", HourlyBudget: 1}
		if err := c.ValidateServe(); (err == nil) != ok {
			t.Errorf("deliver.url %s: %v", url, err)
		}
	}
}

func TestAgentClientsConfig(t *testing.T) {
	load := func(body string) error {
		_, _, err := config.Load(config.Options{Path: writeYAML(t, body)})
		return err
	}
	if err := load("auth: {agent_clients: {agent-proxy: agents}}\n"); err != nil {
		t.Errorf("valid map refused: %v", err)
	}
	for _, bad := range []string{"{'': x}", "{a: ''}", "{a: 'x (y)'}", "{a: 'x y'}", "{a: \"x\\ny\"}"} {
		if err := load("auth: {agent_clients: " + bad + "}\n"); err == nil || !strings.Contains(err.Error(), "auth.agent_clients") {
			t.Errorf("%s: got %v", bad, err)
		}
	}
}

func TestServeNeedsDeliverForSessionBoundAgents(t *testing.T) {
	c := config.Default()
	c.Tenancy.Agents = map[string]config.AgentTenants{"kagent/x": {Grants: []config.AgentGrant{{Tenant: "a", Role: "read"}}}}
	if err := c.ValidateServe(); err == nil || !strings.Contains(err.Error(), "deliver.url") {
		t.Fatalf("got %v", err)
	}
}

func TestServiceClientsConfig(t *testing.T) {
	load := func(body string) error {
		_, _, err := config.Load(config.Options{Path: writeYAML(t, body)})
		return err
	}
	if err := load("auth: {service_clients: [any-agents-rooms]}\n"); err != nil {
		t.Errorf("valid list refused: %v", err)
	}
	for _, bad := range []string{"['']", "[agent-proxy]"} {
		body := "auth: {agent_clients: {agent-proxy: agents}, service_clients: " + bad + "}\n"
		if err := load(body); err == nil || !strings.Contains(err.Error(), "auth.service_clients") {
			t.Errorf("%s: got %v", bad, err)
		}
	}
}
