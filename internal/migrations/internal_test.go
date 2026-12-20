package migrations

import "testing"

func TestUriPath(t *testing.T) {
	tests := []struct{ name, path, volume, want string }{
		{"unix", "/tmp/a.db", "", "/tmp/a.db"},
		{"drive letter", "C:/dir/f.db", "C:", "/C:/dir/f.db"},
		{"unc", "//host/share/f.db", `\\host\share`, "////host/share/f.db"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := uriPath(tc.path, tc.volume); got != tc.want {
				t.Errorf("uriPath(%q, %q) = %q, want %q", tc.path, tc.volume, got, tc.want)
			}
		})
	}
}

func TestFromURIPath(t *testing.T) {
	tests := []struct {
		name, uri string
		windows   bool
		want      string
	}{
		{"unix", "/tmp/a.db", false, "/tmp/a.db"},
		{"unix keeps drive-like dir", "/C:/a.db", false, "/C:/a.db"},
		{"unix relative", "data/a.db", false, "data/a.db"},
		{"drive", "/C:/dir/f.db", true, "C:/dir/f.db"},
		{"drive lower case", "/d:/f.db", true, "d:/f.db"},
		{"drive empty authority", "///C:/dir/f.db", true, "C:/dir/f.db"},
		{"drive bare", "C:/dir/f.db", true, "C:/dir/f.db"},
		{"unc", "////host/share/f.db", true, "//host/share/f.db"},
		{"unc authority", "//host/share/f.db", true, "//host/share/f.db"},
		{"windows relative", "data/f.db", true, "data/f.db"},
		{"windows rooted", "/data/f.db", true, "/data/f.db"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := fromURIPath(tc.uri, tc.windows); got != tc.want {
				t.Errorf("fromURIPath(%q, %v) = %q, want %q", tc.uri, tc.windows, got, tc.want)
			}
		})
	}
}

func TestURIPathRoundTrip(t *testing.T) {
	for _, tc := range []struct{ path, volume string }{
		{"C:/dir/f.db", "C:"},
		{"//host/share/f.db", `\\host\share`},
	} {
		if got := fromURIPath(uriPath(tc.path, tc.volume), true); got != tc.path {
			t.Errorf("round trip %q = %q", tc.path, got)
		}
	}
}
