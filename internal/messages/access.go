package messages

import "slices"

// Role is a permission level.
type Role string

// Roles.
const (
	RoleRead  Role = "reader"
	RoleWrite Role = "writer"
	RoleAdmin Role = "admin"
)

// Roles lists every role, lowest first.
var Roles = []Role{RoleRead, RoleWrite, RoleAdmin}

// Access lists the groups holding each role.
type Access struct{ Readers, Writers, Admins []string }

// Allows reports whether p holds role r. Admin implies write; write implies read.
func (a Access) Allows(p Principal, r Role) bool {
	in := func(groups []string) bool {
		return slices.ContainsFunc(p.Groups, func(g string) bool { return slices.Contains(groups, g) })
	}
	admin := p.Admin || p.AllGroups || in(a.Admins)
	switch r {
	case RoleAdmin:
		return admin
	case RoleWrite:
		return admin || in(a.Writers)
	case RoleRead:
		return admin || in(a.Readers) || in(a.Writers)
	}
	return false
}
