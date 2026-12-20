package api_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/szymonrychu/any-messages/internal/api"
	"github.com/szymonrychu/any-messages/internal/auth"
	"github.com/szymonrychu/any-messages/internal/auth/authtest"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/messages/messagestest"
)

func TestTenantsListsGrantedWithoutSelection(t *testing.T) {
	iss := authtest.New(t)
	tenants := []config.TenantConfig{
		{Name: "default", Groups: []string{"a"}}, {Name: "live-test", Groups: []string{"b"}}, {Name: "other", Groups: []string{"c"}}}
	for _, tc := range []struct {
		dflt, want string
		whoami     int
	}{
		{"", `{"tenants":["default","live-test"],"default":""}`, 403},
		{"default", `{"tenants":["default","live-test"],"default":"default"}`, 501},
		{"other", `{"tenants":["default","live-test"],"default":""}`, 403},
	} {
		v, err := auth.New(t.Context(), config.Auth{
			OIDC:   config.OIDC{Issuer: iss.URL, Audience: authtest.Audience},
			Claims: config.Claims{Groups: "groups"},
		}, config.Tenancy{DefaultTenant: tc.dflt, Tenants: tenants}, func(p messages.Principal) messages.Principal { return p })
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(api.New(api.Options{Service: &messagestest.Fake{}, Auth: v.Authenticate, Identify: v.Identify, Tenants: v.Listing}).Handler())
		hdr := map[string]string{"Authorization": "Bearer " + iss.Token(t, map[string]any{"groups": []string{"a", "b"}})}
		code, body := request(t, "GET", ts.URL+"/api/v1/tenants", "", "", hdr)
		if got := strings.TrimSpace(body); code != 200 || got != tc.want {
			t.Errorf("default_tenant %q: tenants = %d %s, want 200 %s", tc.dflt, code, got, tc.want)
		}
		if code, _ := request(t, "GET", ts.URL+"/api/v1/whoami", "", "", hdr); code != tc.whoami {
			t.Errorf("default_tenant %q: whoami without selection = %d, want %d", tc.dflt, code, tc.whoami)
		}
		ts.Close()
	}
}
