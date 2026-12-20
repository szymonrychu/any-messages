package messages

import "slices"

// Role is a permission level.
type Role string

// Roles.
const (
	RoleRead   Role = "reader"
	RoleMember Role = "member"
	RoleAdmin  Role = "admin"
)

// Roles lists every role, lowest first.
var Roles = []Role{RoleRead, RoleMember, RoleAdmin}

// Access lists the groups holding each role.
type Access struct{ Readers, Members, Admins []string }

// Allows reports whether p holds role r. Admin implies member; member implies
// read. A kagent session is a member whatever its groups, unless it is
// read-only: then it only reads.
func (a Access) Allows(p Principal, r Role) bool {
	in := func(groups []string) bool {
		return slices.ContainsFunc(p.Groups, func(g string) bool { return slices.Contains(groups, g) })
	}
	admin := p.Admin || p.AllGroups || in(a.Admins)
	session := p.Session != ""
	member := admin || session && !p.ReadOnly || in(a.Members)
	switch r {
	case RoleAdmin:
		return admin
	case RoleMember:
		return member
	case RoleRead:
		return member || session || in(a.Readers)
	}
	return false
}
