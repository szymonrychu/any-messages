package api

import (
	"fmt"
	"net"
	"net/http"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// CheckBind refuses a listen address reachable beyond the host unless
// authentication is configured or insecure is set: without auth every client
// would act as the local principal.
func CheckBind(listen string, authConfigured, insecure bool) error {
	if authConfigured || insecure {
		return nil
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("listen address %q: %w", listen, err)
	}
	if config.Loopback(host) {
		return nil
	}
	return fmt.Errorf("listen address %q is not a loopback address and authentication is not configured: pass --insecure to serve everyone as the local principal", listen)
}

// cop refuses cross-origin writes (Sec-Fetch-Site, else Origin against Host);
// requests with neither header, such as the client's or curl's, pass.
var cop = http.NewCrossOriginProtection()

var errCrossOrigin = messages.Refused(messages.ErrForbidden, "cross-origin request refused")
