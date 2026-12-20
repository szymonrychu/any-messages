// Package client implements messages.Service by calling a remote any-messages instance
// over its /api/v1 HTTP API. The principal passed to every method is ignored:
// the remote derives the real one from the bearer token, so the client never
// decides authorization.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/login"
	"github.com/szymonrychu/any-messages/internal/messages"
)

const (
	apiPrefix = "/api/v1"
	// maxJSON bounds one JSON response body.
	maxJSON = 64 << 20
	// connectTimeout bounds dialing and the TLS handshake; no overall
	// Client.Timeout is set.
	connectTimeout = 30 * time.Second
	headerTimeout  = 5 * time.Minute
)

// Service is an messages.Service backed by a remote instance.
type Service struct {
	base   string // base URL without a trailing slash
	token  string
	hc     *http.Client
	tenant string // sent as messages.TenantHeader; "" sends none
	login  *login.Source
}

var _ messages.Service = (*Service)(nil)

// Option customises New.
type Option func(*Service)

// WithHTTPClient replaces the HTTP client (tests, custom transports).
func WithHTTPClient(hc *http.Client) Option { return func(s *Service) { s.hc = hc } }

// WithLogin sends the token of the cached login, asked for per request, when
// the client has no static token.
func WithLogin(src *login.Source) Option { return func(s *Service) { s.login = src } }

// WithTenant returns a copy that sends tenant as messages.TenantHeader on every
// request. It is a selection only: the remote validates it against the
// tenants the token grants.
func (s *Service) WithTenant(tenant string) messages.Service {
	c := *s
	c.tenant = tenant
	return &c
}

// New builds a client for the instance at rawURL. A non-empty token is sent
// as a bearer token; it is refused over cleartext http to a non-loopback host.
// Errors wrap config.ErrInvalid.
func New(rawURL, token string, opts ...Option) (*Service, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("remote.url: want an http(s) URL with a host: %w", config.ErrInvalid)
	}
	if u.User != nil {
		return nil, fmt.Errorf("remote.url: userinfo is not allowed, use remote.token: %w", config.ErrInvalid)
	}
	if token != "" && u.Scheme == "http" && !config.Loopback(u.Hostname()) {
		return nil, fmt.Errorf("remote.token: refusing to send a token over cleartext http to %s, use https: %w", u.Hostname(), config.ErrInvalid)
	}
	s := &Service{base: strings.TrimSuffix(u.String(), "/"), token: token, hc: defaultHTTPClient()}
	for _, o := range opts {
		o(s)
	}
	// Never follow redirects: Go keeps Authorization on same-host redirects, so
	// an https remote redirecting to http would leak the token.
	hc := *s.hc
	if s.login != nil && token == "" {
		hc.Transport = &login.Transport{Source: s.login, Base: hc.Transport}
	}
	hc.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		return fmt.Errorf("remote redirected to %s: redirects are refused", req.URL.Redacted())
	}
	s.hc = &hc
	return s, nil
}

func defaultHTTPClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = connectTimeout
	t.ResponseHeaderTimeout = headerTimeout
	return &http.Client{Transport: t}
}

// Open is how the CLI turns a configured remote.url into a service. The
// returned principal is zero: the remote knows who the caller is. A token in
// remote.token is sent as it is; otherwise each request carries the token of
// 'any-messages login', refreshed when needed.
func Open(cfg *config.Config) (messages.Service, messages.Principal, error) {
	var opts []Option
	if c, err := login.DefaultCache(); err == nil { // no user config dir means no cache to read
		opts = append(opts, WithLogin(login.NewSource(c, cfg.Remote.URL, login.Params{Issuer: cfg.Auth.OIDC.Issuer, ClientID: cfg.Auth.OIDC.ClientID})))
	}
	s, err := New(cfg.Remote.URL, cfg.Remote.Token, opts...)
	if err != nil {
		return nil, messages.Principal{}, err
	}
	return s, messages.Principal{}, nil
}

// loginRequired is ErrLoginRequired as a refusal, so that every frontend shows
// its text as it is.
type loginRequired struct{}

func (loginRequired) Error() string { return login.ErrLoginRequired.Error() }
func (loginRequired) Unwrap() []error {
	return []error{login.ErrLoginRequired, messages.Refused(messages.ErrUnavailable, login.ErrLoginRequired.Error())}
}

// remoteError is an error whose text is the remote's, and which is one of the
// messages sentinels.
type remoteError struct {
	msg  string
	kind error
}

func (e *remoteError) Error() string        { return e.msg }
func (e *remoteError) Is(target error) bool { return target == e.kind }

// errorBody is the JSON of a failed answer (C13).
type errorBody struct {
	Error  string          `json:"error"`
	Kind   string          `json:"kind"`
	Detail json.RawMessage `json:"detail"`
}

// statusErr restores the typed error or the messages sentinel an answer stood for.
func statusErr(code int, b errorBody) error {
	msg := b.Error
	if msg == "" {
		msg = http.StatusText(code)
	}
	if len(b.Detail) > 0 {
		var typed error
		switch b.Kind {
		case "refused":
			if e := decodeDetail[messages.Refusal](b.Detail); e != nil && errors.Unwrap(e) != nil {
				typed = e
			}
		case "subject":
			if e := decodeDetail[messages.SubjectError](b.Detail); e != nil && errors.Unwrap(e) != nil {
				typed = e
			}
		}
		if typed != nil {
			return typed
		}
	}
	switch code {
	case http.StatusUnauthorized:
		return &messages.Unauthenticated{Reason: "the remote rejected the credentials (run 'any-messages login', or set remote.token or ANY_MESSAGES_REMOTE__TOKEN)"}
	case http.StatusForbidden:
		return &remoteError{msg, messages.ErrForbidden}
	case http.StatusNotFound:
		return &remoteError{msg, messages.ErrNotFound}
	case http.StatusConflict:
		if b.Kind == "exists" {
			return &remoteError{msg, messages.ErrExists}
		}
		return &remoteError{msg, messages.ErrConflict}
	case http.StatusBadRequest:
		return &remoteError{msg, messages.ErrInvalid}
	case http.StatusNotImplemented:
		return &remoteError{msg, messages.ErrNotImplemented}
	}
	return fmt.Errorf("remote returned %d: %s", code, msg)
}

// decodeDetail returns &T read from raw, or nil when raw is not a T.
func decodeDetail[T any, PT interface {
	*T
	error
}](raw json.RawMessage) error {
	var v T
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return PT(&v)
}

// send sends one request and returns the answer when it is a 2xx; the caller
// closes the body. Any other answer is turned into its error.
func (s *Service) send(ctx context.Context, method, path string, q url.Values, body io.Reader, contentType string) (*http.Response, error) {
	u := s.base + apiPrefix + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	if s.tenant != "" {
		req.Header.Set(messages.TenantHeader, s.tenant)
	}
	resp, err := s.hc.Do(req)
	if errors.Is(err, login.ErrLoginRequired) {
		return nil, loginRequired{}
	}
	if err != nil {
		return nil, err // url.Error carries the URL only, never headers
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		defer func() { _ = resp.Body.Close() }()
		var e errorBody
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e)
		return nil, statusErr(resp.StatusCode, e)
	}
	return resp, nil
}

// call sends a JSON (or empty) request and decodes a JSON answer into out
// (nil for none).
func (s *Service) call(ctx context.Context, method, path string, q url.Values, in, out any) error {
	var body io.Reader
	ctype := ""
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, ctype = bytes.NewReader(b), "application/json"
	}
	resp, err := s.send(ctx, method, path, q, body, ctype)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxJSON)).Decode(out)
}

// Whoami asks the remote who it takes the caller to be and which roles that
// caller holds.
func (s *Service) Whoami(ctx context.Context) (w messages.Whoami, err error) {
	return w, s.call(ctx, http.MethodGet, "/whoami", nil, nil, &w)
}

// Roles implements messages.Service; the principal passed in is ignored, the
// answer is the remote's view of the caller.
func (s *Service) Roles(ctx context.Context, _ messages.Principal) ([]messages.Role, error) {
	w, err := s.Whoami(ctx)
	return w.Roles, err
}

// ChannelList is not served by a remote instance: its HTTP route does not exist.
func (*Service) ChannelList(_ context.Context, _ messages.Principal, _ bool) ([]messages.Channel, error) {
	return nil, messages.ErrNotImplemented
}

// ChannelHistory is not served by a remote instance: its HTTP route does not exist.
func (*Service) ChannelHistory(_ context.Context, _ messages.Principal, _ messages.Filter) (messages.Page, error) {
	return messages.Page{}, messages.ErrNotImplemented
}

// MessageWait is not served by a remote instance: its HTTP route does not exist.
func (*Service) MessageWait(_ context.Context, _ messages.Principal, _ messages.Filter, _ time.Duration) (messages.Page, error) {
	return messages.Page{}, messages.ErrNotImplemented
}

// ChannelMembers is not served by a remote instance: its HTTP route does not exist.
func (*Service) ChannelMembers(_ context.Context, _ messages.Principal, _ string) ([]messages.Member, error) {
	return nil, messages.ErrNotImplemented
}

// ThreadGet is not served by a remote instance: its HTTP route does not exist.
func (*Service) ThreadGet(_ context.Context, _ messages.Principal, _ string, _ messages.MessageID, _ messages.Filter) (messages.Thread, error) {
	return messages.Thread{}, messages.ErrNotImplemented
}

// UnreadSummary is not served by a remote instance: its HTTP route does not exist.
func (*Service) UnreadSummary(_ context.Context, _ messages.Principal, _ bool) ([]messages.Unread, error) {
	return nil, messages.ErrNotImplemented
}

// MessagePost is not served by a remote instance: its HTTP route does not exist.
func (*Service) MessagePost(_ context.Context, _ messages.Principal, _ messages.Post) (messages.Message, error) {
	return messages.Message{}, messages.ErrNotImplemented
}

// DMPost is not served by a remote instance: its HTTP route does not exist.
func (*Service) DMPost(_ context.Context, _ messages.Principal, _, _ string) (messages.Message, error) {
	return messages.Message{}, messages.ErrNotImplemented
}

// ChannelMark is not served by a remote instance: its HTTP route does not exist.
func (*Service) ChannelMark(_ context.Context, _ messages.Principal, _ string, _ messages.Cursor) error {
	return messages.ErrNotImplemented
}

// ChannelSubscribe is not served by a remote instance: its HTTP route does not exist.
func (*Service) ChannelSubscribe(_ context.Context, _ messages.Principal, _, _ string) (messages.Member, error) {
	return messages.Member{}, messages.ErrNotImplemented
}

// ChannelCreate is not served by a remote instance: its HTTP route does not exist.
func (*Service) ChannelCreate(_ context.Context, _ messages.Principal, _, _ string) (messages.Channel, error) {
	return messages.Channel{}, messages.ErrNotImplemented
}

// ChannelArchive is not served by a remote instance: its HTTP route does not exist.
func (*Service) ChannelArchive(_ context.Context, _ messages.Principal, _ string) (messages.Channel, error) {
	return messages.Channel{}, messages.ErrNotImplemented
}

// ChannelUnarchive is not served by a remote instance: its HTTP route does not exist.
func (*Service) ChannelUnarchive(_ context.Context, _ messages.Principal, _ string) (messages.Channel, error) {
	return messages.Channel{}, messages.ErrNotImplemented
}

// ChannelInvite is not served by a remote instance: its HTTP route does not exist.
func (*Service) ChannelInvite(_ context.Context, _ messages.Principal, _, _, _ string) (messages.Member, error) {
	return messages.Member{}, messages.ErrNotImplemented
}

// ChannelRemove is not served by a remote instance: its HTTP route does not exist.
func (*Service) ChannelRemove(_ context.Context, _ messages.Principal, _, _ string) error {
	return messages.ErrNotImplemented
}
