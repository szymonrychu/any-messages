// Package messages is the domain model and the one seam (Service) of any-messages.
// It is pure: no I/O and no dependency on configuration.
package messages

// TenantID names one tenant.
type TenantID string

// Headers carrying the tenant and the agent on HTTP requests.
const (
	TenantHeader = "X-Any-Messages-Tenant"
	AgentHeader  = "X-Any-Messages-Agent"
)

// WildcardGroup in a principal file grants every group.
const WildcardGroup = "*"

// Principal is the authenticated caller.
type Principal struct {
	Subject string `json:"subject"`
	// Name is shown to people: the auth.agent_clients value, else
	// preferred_username, else Subject.
	Name string `json:"name,omitempty"`
	// Agent is the agent, only from a trusted login (C9).
	Agent string `json:"agent,omitempty"`
	// AgentClient is true when the token's azp is a key of auth.agent_clients,
	// also when the agent header is missing or bad (C9).
	AgentClient bool     `json:"agent_client,omitempty"`
	TenantID    TenantID `json:"tenant_id"`
	Groups      []string `json:"groups"`
	Admin       bool     `json:"admin"`
	AllGroups   bool     `json:"-"` // set only by the local principal loader from "*"
}

// Whoami is a caller's view of itself: the principal as the server resolved it
// and the roles it holds.
type Whoami struct {
	Principal `json:",omitempty"`
	Roles     []Role `json:"roles"`
}

// By is how the caller is named in logs and events: "agents (implementor)"
// for an agent, "alice" for a person.
func (p Principal) By() string {
	by := p.Name
	if by == "" {
		by = p.Subject
	}
	if p.Agent != "" {
		by += " (" + p.Agent + ")"
	}
	return by
}
