package messages

import "testing"

func TestPrincipalBy(t *testing.T) {
	tests := []struct {
		p    Principal
		want string
	}{
		{Principal{Subject: "u-1", Name: "agents", Agent: "implementor"}, "agents (implementor)"},
		{Principal{Subject: "u-1", Name: "alice"}, "alice"},
		{Principal{Subject: "u-1"}, "u-1"},
		{Principal{Subject: "u-1", Agent: "x"}, "u-1 (x)"},
	}
	for _, tc := range tests {
		if got := tc.p.By(); got != tc.want {
			t.Errorf("By() = %q, want %q", got, tc.want)
		}
	}
}
