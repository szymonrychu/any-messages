package messages

import "context"

// Service is the one seam: the CLI, HTTP API and MCP server all call it.
type Service interface {
	// Roles returns the roles p holds in its tenant, lowest first. It needs no
	// role, so a caller can see why it is refused elsewhere.
	Roles(ctx context.Context, p Principal) ([]Role, error)
}
