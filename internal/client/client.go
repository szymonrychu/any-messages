// Package client implements messages.Service by calling a remote any-messages instance
// over its /api/v1 HTTP API. The principal passed to every method is ignored:
// the remote derives the real one from the bearer token, so the client never
// decides authorization.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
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
	// maxEvent bounds one line of the stream: a message of the largest body.
	maxEvent = 1 << 20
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

// query is the URL form of the 6.4 filters, as the API reads them.
func query(f messages.Filter) url.Values {
	q := url.Values{}
	for _, c := range f.Channels {
		q.Add("channel", c)
	}
	set := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	set("sender", f.Sender)
	if f.MentionsOnly {
		q.Set("mentions_only", "true")
	}
	if f.Thread != 0 {
		q.Set("thread", f.Thread.String())
	}
	if f.AfterSet {
		q.Set("since", f.After.Explicit())
	} else {
		set("since", f.After.String())
	}
	set("before", f.Before.String())
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	return q
}

// channelPath is /channels/<name> plus the escaped parts.
func channelPath(name string, parts ...string) string {
	p := "/channels/" + url.PathEscape(name)
	for _, s := range parts {
		p += "/" + url.PathEscape(s)
	}
	return p
}

// items is the JSON of every list.
type items[T any] struct {
	Items []T `json:"items"`
}

func (s *Service) list(ctx context.Context, path string, q url.Values, out any) error {
	return s.call(ctx, http.MethodGet, path, q, nil, out)
}

// ChannelList implements messages.Service.
func (s *Service) ChannelList(ctx context.Context, _ messages.Principal, includeArchived bool) ([]messages.Channel, error) {
	var out items[messages.Channel]
	q := url.Values{}
	if includeArchived {
		q.Set("include_archived", "true")
	}
	return out.Items, s.list(ctx, "/channels", q, &out)
}

// ChannelHistory implements messages.Service for exactly one channel.
func (s *Service) ChannelHistory(ctx context.Context, _ messages.Principal, f messages.Filter) (page messages.Page, err error) {
	if len(f.Channels) != 1 {
		return page, messages.Refused(messages.ErrInvalid, "invalid input: name one channel")
	}
	name := f.Channels[0]
	f.Channels = nil
	return page, s.list(ctx, channelPath(name, "messages"), query(f), &page)
}

// MessageWait implements messages.Service.
func (s *Service) MessageWait(ctx context.Context, _ messages.Principal, f messages.Filter, timeout time.Duration) (page messages.Page, err error) {
	q := query(f)
	if timeout > 0 {
		q.Set("timeout_s", strconv.Itoa(int(timeout.Seconds())))
	}
	return page, s.list(ctx, "/wait", q, &page)
}

// ChannelMembers implements messages.Service.
func (s *Service) ChannelMembers(ctx context.Context, _ messages.Principal, channel string) ([]messages.Member, error) {
	var out items[messages.Member]
	return out.Items, s.list(ctx, channelPath(channel, "members"), nil, &out)
}

// ThreadGet implements messages.Service.
func (s *Service) ThreadGet(ctx context.Context, _ messages.Principal, channel string, id messages.MessageID, f messages.Filter) (t messages.Thread, err error) {
	return t, s.list(ctx, channelPath(channel, "threads", id.String()), query(f), &t)
}

// UnreadSummary implements messages.Service.
func (s *Service) UnreadSummary(ctx context.Context, _ messages.Principal, mentionsOnly bool) ([]messages.Unread, error) {
	var out items[messages.Unread]
	q := url.Values{}
	if mentionsOnly {
		q.Set("mentions_only", "true")
	}
	return out.Items, s.list(ctx, "/unread", q, &out)
}

// MessagePost implements messages.Service.
func (s *Service) MessagePost(ctx context.Context, _ messages.Principal, in messages.Post) (m messages.Message, err error) {
	body := struct {
		Body     string             `json:"body"`
		ReplyTo  messages.MessageID `json:"reply_to,omitempty"`
		Mentions []string           `json:"mentions,omitempty"`
	}{in.Body, in.ReplyTo, in.Mentions}
	return m, s.call(ctx, http.MethodPost, channelPath(in.Channel, "messages"), nil, body, &m)
}

// DMPost implements messages.Service.
func (s *Service) DMPost(ctx context.Context, _ messages.Principal, member, body string) (m messages.Message, err error) {
	in := map[string]string{"member": member, "body": body}
	return m, s.call(ctx, http.MethodPost, "/dms", nil, in, &m)
}

// ChannelMark implements messages.Service.
func (s *Service) ChannelMark(ctx context.Context, _ messages.Principal, channel string, cursor messages.Cursor) error {
	return s.call(ctx, http.MethodPost, channelPath(channel, "mark"), nil, map[string]messages.Cursor{"cursor": cursor}, nil)
}

// ChannelSubscribe implements messages.Service.
func (s *Service) ChannelSubscribe(ctx context.Context, _ messages.Principal, channel, trigger string) (m messages.Member, err error) {
	return m, s.call(ctx, http.MethodPost, channelPath(channel, "subscription"), nil, map[string]string{"trigger": trigger}, &m)
}

// ChannelCreate implements messages.Service.
func (s *Service) ChannelCreate(ctx context.Context, _ messages.Principal, name, topic string, membersOnly *bool) (c messages.Channel, err error) {
	in := map[string]any{"name": name, "topic": topic}
	if membersOnly != nil {
		in["members_only"] = *membersOnly
	}
	return c, s.call(ctx, http.MethodPost, "/channels", nil, in, &c)
}

// ChannelSetTopic implements messages.Service.
func (s *Service) ChannelSetTopic(ctx context.Context, _ messages.Principal, name, topic string) (c messages.Channel, err error) {
	return c, s.call(ctx, http.MethodPatch, channelPath(name), nil, map[string]string{"topic": topic}, &c)
}

// ChannelArchive implements messages.Service.
func (s *Service) ChannelArchive(ctx context.Context, _ messages.Principal, name string) (c messages.Channel, err error) {
	return c, s.call(ctx, http.MethodPost, channelPath(name, "archive"), nil, nil, &c)
}

// ChannelUnarchive implements messages.Service.
func (s *Service) ChannelUnarchive(ctx context.Context, _ messages.Principal, name string) (c messages.Channel, err error) {
	return c, s.call(ctx, http.MethodPost, channelPath(name, "unarchive"), nil, nil, &c)
}

// ChannelInvite implements messages.Service.
func (s *Service) ChannelInvite(ctx context.Context, _ messages.Principal, channel, session, trigger string) (m messages.Member, err error) {
	in := map[string]string{"session": session, "trigger": trigger}
	return m, s.call(ctx, http.MethodPost, channelPath(channel, "members"), nil, in, &m)
}

// ChannelRemove implements messages.Service.
func (s *Service) ChannelRemove(ctx context.Context, _ messages.Principal, channel, member string) error {
	return s.call(ctx, http.MethodDelete, channelPath(channel, "members", member), nil, nil, nil)
}

// Stream reads /api/v1/stream with the filters of f from f.After and calls fn
// with every cursor the server hands out, in order: with its message, or with
// nil for a block that only moves the cursor (the head at subscribe time,
// heartbeats). It returns when the server ends the stream (nil), the
// connection breaks, ctx ends or fn fails.
func (s *Service) Stream(ctx context.Context, f messages.Filter, fn func(messages.Cursor, *messages.Message) error) error {
	f.Before, f.Limit = 0, 0
	resp, err := s.send(ctx, http.MethodGet, "/stream", query(f), nil, "")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(nil, maxEvent)
	id, event, data := "", "", ""
	for sc.Scan() {
		field, value, _ := strings.Cut(sc.Text(), ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			id = value
		case "event":
			event = value
		case "data":
			data += value
		case "":
			if err := dispatch(id, event, data, fn); err != nil {
				return err
			}
			id, event, data = "", "", ""
		}
	}
	return sc.Err()
}

// dispatch hands one stream block to fn; a block without an id is a comment.
func dispatch(id, event, data string, fn func(messages.Cursor, *messages.Message) error) error {
	if id == "" {
		return nil
	}
	c, err := messages.ParseCursor(id)
	if err != nil {
		return fmt.Errorf("stream id: %w", err)
	}
	if event != "message" {
		return fn(c, nil)
	}
	var m messages.Message
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		return fmt.Errorf("stream event: %w", err)
	}
	return fn(c, &m)
}
