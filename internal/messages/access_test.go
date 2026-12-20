package messages

import "testing"

func TestAccessAllows(t *testing.T) {
	a := Access{Readers: []string{"r"}, Members: []string{"w"}, Admins: []string{"a"}}
	g := func(gs ...string) Principal { return Principal{Groups: gs} }
	tests := []struct {
		name string
		p    Principal
		want [3]bool // read write admin
	}{
		{"nobody", g("x"), [3]bool{}},
		{"reader", g("r"), [3]bool{true, false, false}},
		{"member", g("w"), [3]bool{true, true, false}},
		{"admin group", g("a"), [3]bool{true, true, true}},
		{"admin flag", Principal{Admin: true}, [3]bool{true, true, true}},
		{"all groups", Principal{AllGroups: true}, [3]bool{true, true, true}},
	}
	for _, tc := range tests {
		for i, r := range Roles {
			if got := a.Allows(tc.p, r); got != tc.want[i] {
				t.Errorf("%s %s: got %v", tc.name, r, got)
			}
		}
	}
	if a.Allows(Principal{Admin: true}, "bogus") {
		t.Error("unknown role must be denied")
	}
}

func TestReadOnlySessionReadsButDoesNotPost(t *testing.T) {
	var a Access
	p := Principal{Session: "s1", ReadOnly: true}
	if !a.Allows(p, RoleRead) || a.Allows(p, RoleMember) || a.Allows(p, RoleAdmin) {
		t.Fatalf("read-only session: read=%v member=%v", a.Allows(p, RoleRead), a.Allows(p, RoleMember))
	}
}
