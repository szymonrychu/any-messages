package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"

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

// unsupportedMedia is a 415.
type unsupportedMedia struct{}

func (unsupportedMedia) Error() string { return "send the body as application/json" }

// decode reads the one JSON value of the body into v. The body is required,
// must be application/json (an optional charset of utf-8), and unknown fields
// and anything after the value are refused.
func decode(r *http.Request, v any) error {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return messages.Refused(messages.ErrInvalid, "the request needs a JSON body")
	}
	mt, params, merr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if merr != nil || mt != "application/json" || (params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) {
		return unsupportedMedia{}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var refusal *messages.Refusal
		if errors.As(err, &refusal) {
			return err
		}
		return messages.Refused(messages.ErrInvalid, "invalid JSON body: "+err.Error())
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return messages.Refused(messages.ErrInvalid, "invalid JSON body: unexpected data after the JSON value")
	}
	return nil
}
