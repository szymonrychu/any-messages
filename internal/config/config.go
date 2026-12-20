// Package config defines the typed configuration, its loaders and validation.
package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Config is the single source of truth for every setting.
type Config struct {
	DataDir  string   `koanf:"data_dir" yaml:"data_dir"` // Directory for the default sqlite database and per-tenant database files.
	Database Database `koanf:"database" yaml:"database"` // Store selection.
	Log      Log      `koanf:"log" yaml:"log"`           // Logging.
	Auth     Auth     `koanf:"auth" yaml:"auth"`         // Authentication.
	Tenancy  Tenancy  `koanf:"tenancy" yaml:"tenancy"`   // Tenant derivation.
	Access   Access   `koanf:"access" yaml:"access"`     // Role groups; a tenant's own access block overrides it when non-empty.
	Local    Local    `koanf:"local" yaml:"local"`       // Local command identity.
	Remote   Remote   `koanf:"remote" yaml:"remote"`     // Remote instance.
	Server   Server   `koanf:"server" yaml:"server"`     // HTTP server.
	Kagent   Kagent   `koanf:"kagent" yaml:"kagent"`     // kagent controller, which resolves the tokens of kagent sessions.
	Deliver  Deliver  `koanf:"deliver" yaml:"deliver"`   // Delivery of new messages into kagent sessions through any-agents (worker role).
	RAG      RAG      `koanf:"rag" yaml:"rag"`           // any-rag mirror of archived channels (worker role).
}

// RAG configures pushing archived conversations into an any-rag instance.
type RAG struct {
	URL          string        `koanf:"url" yaml:"url"`                     // Base URL of the any-rag instance; empty disables the mirror.
	Token        string        `koanf:"token" yaml:"token"`                 // Bearer token sent to any-rag; normally set through ANY_MESSAGES_RAG__TOKEN. Refused with an http rag.url other than loopback.
	TokenURL     string        `koanf:"token_url" yaml:"token_url"`         // OAuth token endpoint for the client credentials grant; with client_id and client_secret, replaces token.
	ClientID     string        `koanf:"client_id" yaml:"client_id"`         // OAuth client id for the client credentials grant.
	ClientSecret string        `koanf:"client_secret" yaml:"client_secret"` // OAuth client secret; normally set through ANY_MESSAGES_RAG__CLIENT_SECRET. Exclusive with token; refused with an http rag.url or token_url other than loopback.
	Collection   string        `koanf:"collection" yaml:"collection"`       // any-rag collection the archived conversations are uploaded to.
	Interval     time.Duration `koanf:"interval" yaml:"interval"`           // Pause between worker pushes, at least 1s.
}

// Deliver is the any-agents deliver operation the worker sends messages
// through, as POST <url>/sessions/<id>/messages.
type Deliver struct {
	URL          string `koanf:"url" yaml:"url"`                     // Base URL of the any-agents deliver listener: https, or http only to an in-cluster host ending in .svc or .svc.cluster.local, since every call carries the ServiceAccount token; empty disables delivery.
	TokenFile    string `koanf:"token_file" yaml:"token_file"`       // Path of the projected ServiceAccount token (audience any-agents-deliver), read on every call; required with url.
	HourlyBudget int    `koanf:"hourly_budget" yaml:"hourly_budget"` // Deliveries per session per hour across channels; at least 1.
}

// Kagent is the controller whose AgentIdentityService resolves the actorJwt of
// a kagent session on the agents listener.
type Kagent struct {
	Address string `koanf:"address" yaml:"address"` // Controller address, http(s)://host:port (gRPC; http is h2c). Required with server.agents_listen.
	CA      string `koanf:"ca" yaml:"ca"`           // Path of a PEM bundle trusted instead of the system roots for an https address.
}

// ErrInvalid marks an error caused by invalid configuration; the CLI maps it to
// the config exit code (78) wherever it surfaces.
var ErrInvalid = errors.New("invalid config")

// Database selects the store: sqlite or postgres.
type Database struct {
	Driver string `koanf:"driver" yaml:"driver"` // Store backend: sqlite or postgres.
	URL    string `koanf:"url" yaml:"url"`       // Database URL; a sqlite file: URL or a postgres:// URL.
}

// Log configures the stderr logger.
type Log struct {
	Level  string `koanf:"level" yaml:"level"`   // Log level: debug, info, warn or error.
	Format string `koanf:"format" yaml:"format"` // Log format: text or json.
}

// Auth configures OIDC and claim mapping.
type Auth struct {
	OIDC           OIDC              `koanf:"oidc" yaml:"oidc"`                       // OIDC identity provider.
	Claims         Claims            `koanf:"claims" yaml:"claims"`                   // Claim mapping.
	AgentClients   map[string]string `koanf:"agent_clients" yaml:"agent_clients"`     // Token clients (the azp claim) that run agents, as client id to the name shown, for example agent-proxy: agents. Only for these, a valid X-Any-Messages-Agent header names the agent; it never changes tenant, groups or role. Neither key nor value may be empty, and the name must match ^[\p{L}\p{N}._@+-]{1,64}$ (no spaces or brackets); no person can then use it as a name.
	ServiceClients []string          `koanf:"service_clients" yaml:"service_clients"` // Token clients (the azp claim) that are service identities, such as a service that creates rooms for agent sessions. A listed client is neither admin nor agent: it may create channels and manage only those it created. Entries must not be empty and must not also be agent_clients.
}

// OIDC identifies the identity provider.
type OIDC struct {
	Issuer   string `koanf:"issuer" yaml:"issuer"`       // OIDC issuer URL (https, or http on a loopback host); empty disables token authentication.
	Audience string `koanf:"audience" yaml:"audience"`   // Expected token audience.
	ClientID string `koanf:"client_id" yaml:"client_id"` // Client ID used by login.
}

// Claims names the token claim that carries groups and how they are renamed.
type Claims struct {
	Groups       string            `koanf:"groups" yaml:"groups"`               // Token claim that carries the group names: a top-level claim name, else a dotted path such as realm_access.roles.
	GroupsPrefix string            `koanf:"groups_prefix" yaml:"groups_prefix"` // Prefix stripped from group names that carry it, before groups_map applies.
	GroupsMap    map[string]string `koanf:"groups_map" yaml:"groups_map"`       // Renames token groups to the group names used in access blocks; a target may not be empty or "*".
}

// Tenancy configures tenant derivation.
type Tenancy struct {
	DefaultTenant string                  `koanf:"default_tenant" yaml:"default_tenant"` // Tenant used when no tenants are declared.
	Tenants       []TenantConfig          `koanf:"tenants" yaml:"tenants"`               // Tenants declared in config, merged by name across layers; a caller selects one of those its groups admit; enabled: false removes one.
	Feed          TenancyFeed             `koanf:"feed" yaml:"feed"`                     // Console projects pulled from any-agents and served as tenants on top of the declared ones; off when feed.url is empty.
	Agents        map[string]AgentTenants `koanf:"agents" yaml:"agents"`                 // Tenant of each kagent agent, as <namespace>/<agent> to a declared tenant name, or to a list of {tenant, role} (role read or write): then the tenant is the project its session is bound to, which must be in the list, and role read gives the reader role, write the member role. An unmapped agent gets the one declared tenant, or default_tenant when none is declared, and is refused when several are.
}

// TenancyFeed is the any-agents projects feed a follower polls for console projects.
type TenancyFeed struct {
	URL       string        `koanf:"url" yaml:"url"`               // Full URL of the any-agents projects feed (GET, for example http://any-agents-projects.any-agents.svc:8088/projects): https, or http only to an in-cluster host ending in .svc or .svc.cluster.local, since every call carries the ServiceAccount token; empty turns the feed off. Needs tenancy.tenants.
	TokenFile string        `koanf:"token_file" yaml:"token_file"` // Path of the projected ServiceAccount token (audience any-agents-projects), read on every call; required with url.
	Every     time.Duration `koanf:"every" yaml:"every"`           // Pause between polls, at least 1s.
	Stale     time.Duration `koanf:"stale" yaml:"stale"`           // Failed polls for longer than this drop the feed tenants and keep the declared ones; more than every.
	Groups    []string      `koanf:"groups" yaml:"groups"`         // Token groups admitted to every feed tenant; at least one with url, never *.
	Reserved  []string      `koanf:"reserved" yaml:"reserved"`     // Ids never taken from the feed.
}

type AgentTenants struct {
	Tenant string
	Grants []AgentGrant
}

type AgentGrant struct {
	Tenant string
	Role   string
}

// TenantConfig declares one tenant and the groups admitted to it.
type TenantConfig struct {
	Name   string   `koanf:"name" yaml:"name"`     // Tenant id: lowercase letters, digits, - and _, at most 64 characters; unique.
	Groups []string `koanf:"groups" yaml:"groups"` // Token groups admitted to the tenant; at least one, never *.
	Access Access   `koanf:"access" yaml:"access"` // Role groups within the tenant; an empty block falls back to the top-level access block.
}

// Access names the groups holding each role. Admins hold every role.
type Access struct {
	Readers []string `koanf:"readers" yaml:"readers"` // Groups allowed to read messages.
	Members []string `koanf:"members" yaml:"members"` // Groups allowed to post messages and to set their own read cursors and triggers.
	Admins  []string `koanf:"admins" yaml:"admins"`   // Groups with every role.
}

// IsZero reports whether no group is set in any role.
func (a Access) IsZero() bool {
	return len(a.Readers)+len(a.Members)+len(a.Admins) == 0
}

// Local is the identity used by local, unauthenticated commands.
type Local struct {
	Principal Principal `koanf:"principal" yaml:"principal"` // Identity of local, unauthenticated commands.
}

// Principal is a subject with group memberships.
type Principal struct {
	Subject string   `koanf:"subject" yaml:"subject"` // Subject name.
	Groups  []string `koanf:"groups" yaml:"groups"`   // Group memberships; * (local only) matches every role group and is rejected everywhere else.
}

// Remote points the CLI at a remote instance when URL is set.
type Remote struct {
	URL   string `koanf:"url" yaml:"url"`     // Base URL of a remote any-messages instance; when set, commands run against it.
	Token string `koanf:"token" yaml:"token"` // Bearer token sent to the remote; normally set through ANY_MESSAGES_REMOTE__TOKEN.
}

// Server configures the HTTP listener and the roles it serves.
type Server struct {
	Listen       string   `koanf:"listen" yaml:"listen"`               // HTTP listen address.
	Roles        []string `koanf:"roles" yaml:"roles"`                 // Roles the server runs: api, mcp, worker.
	PublicURL    string   `koanf:"public_url" yaml:"public_url"`       // Externally visible base URL, used in OAuth metadata and links.
	AgentsListen string   `koanf:"agents_listen" yaml:"agents_listen"` // In-cluster listen address for kagent sessions: it serves /mcp only and accepts only their actorJwt (audience any-messages); never route it from the public host. Empty disables it; needs kagent.address.
}

// Has reports whether the server runs role r.
func (s Server) Has(r Role) bool { return slices.Contains(s.Roles, string(r)) }

// Default returns the configuration used when nothing else is set.
func Default() Config {
	return Config{
		DataDir:  defaultDataDir(),
		Database: Database{Driver: "sqlite"},
		Log:      Log{Level: "info", Format: "text"},
		Auth:     Auth{Claims: Claims{Groups: "groups"}},
		Tenancy:  Tenancy{DefaultTenant: "default", Feed: TenancyFeed{Every: 30 * time.Second, Stale: 5 * time.Minute}},
		Local:    Local{Principal: Principal{Subject: "local", Groups: []string{"*"}}},
		Server:   Server{Listen: "127.0.0.1:8080", Roles: []string{string(RoleAPI), string(RoleMCP)}},
		Deliver:  Deliver{HourlyBudget: 30},
		RAG:      RAG{Collection: "messages", Interval: 30 * time.Second},
	}
}

func defaultDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", "any-messages")
	}
	return filepath.Join(home, ".local", "share", "any-messages")
}

// Role is one thing a server instance does.
type Role string

// Server roles.
const (
	RoleAPI    Role = "api"
	RoleMCP    Role = "mcp"
	RoleWorker Role = "worker"
)
