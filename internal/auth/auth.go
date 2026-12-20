// Package auth is the OIDC resource server: it verifies bearer tokens against
// the configured issuer and maps their claims to a messages.Principal.
package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// ClockSkew is how far exp may lie in the past and nbf in the future for a
// token to still be accepted.
const ClockSkew = 30 * time.Second

// HTTPTimeout bounds every request to the issuer (discovery and key fetches).
const HTTPTimeout = 10 * time.Second

// KeyRefetchFloor is the least time between two key set fetches: go-oidc
// refetches on every unknown kid or bad signature, so without a floor each
// forged token would cost a request to the issuer.
const KeyRefetchFloor = 30 * time.Second

// SigningAlgs is the algorithm allowlist: asymmetric only, so "none" and
// HS* (an HMAC keyed with the public key) never verify.
var SigningAlgs = []string{
	oidc.RS256, oidc.RS384, oidc.RS512,
	oidc.ES256, oidc.ES384, oidc.ES512,
	oidc.PS256, oidc.PS384, oidc.PS512, oidc.EdDSA,
}

// joseAlgs is SigningAlgs for go-jose, built once.
var joseAlgs = func() []jose.SignatureAlgorithm {
	out := make([]jose.SignatureAlgorithm, len(SigningAlgs))
	for i, a := range SigningAlgs {
		out[i] = jose.SignatureAlgorithm(a)
	}
	return out
}()

// Verifier authenticates requests by their bearer token.
type Verifier struct {
	v        *oidc.IDTokenVerifier
	issuer   string
	audience string
	claims   config.Claims
	agents   map[string]string
	services []string
	live     *config.Live
	resolve  func(messages.Principal) messages.Principal
	now      func() time.Time
}

type options struct {
	live      *config.Live
	now       func() time.Time
	transport http.RoundTripper
}

// Option tunes New.
type Option func(*options)

// WithClock replaces time.Now for token times and the key refetch floor.
func WithClock(now func() time.Time) Option { return func(o *options) { o.now = now } }

// WithLive makes the verifier read its tenancy from l, so a swap of l applies to the next request.
func WithLive(l *config.Live) Option { return func(o *options) { o.live = l } }

// WithTransport replaces http.DefaultTransport for requests to the issuer.
func WithTransport(rt http.RoundTripper) Option { return func(o *options) { o.transport = rt } }

// New discovers the issuer of a (its discovery document must name the same
// issuer) and builds a verifier that requires a.OIDC.Audience in aud.
// resolve sets the Admin flag from access.admins. Every request to the issuer
// is bounded by HTTPTimeout; ctx bounds discovery.
func New(ctx context.Context, a config.Auth, t config.Tenancy, resolve func(messages.Principal) messages.Principal, opts ...Option) (*Verifier, error) {
	o := options{now: time.Now, transport: http.DefaultTransport}
	for _, opt := range opts {
		opt(&o)
	}
	if o.live == nil {
		o.live = config.NewLive(t)
	}
	floor := &keysFloor{next: o.transport, now: o.now}
	ctx = oidc.ClientContext(ctx, &http.Client{Timeout: HTTPTimeout, Transport: floor})
	p, err := oidc.NewProvider(ctx, a.OIDC.Issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	var d struct {
		JWKS string `json:"jwks_uri"`
	}
	if err := p.Claims(&d); err != nil {
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	floor.url = d.JWKS
	// The key set keeps ctx for its background fetches, client included.
	v := p.VerifierContext(ctx, &oidc.Config{
		ClientID:             a.OIDC.Audience,
		SupportedSigningAlgs: SigningAlgs,
		SkipExpiryCheck:      true, // exp and nbf are checked with a symmetric ClockSkew
	})
	return &Verifier{v: v, issuer: a.OIDC.Issuer, audience: a.OIDC.Audience, claims: a.Claims, agents: maps.Clone(a.AgentClients), services: slices.Clone(a.ServiceClients), live: o.live, resolve: resolve, now: o.now}, nil
}

func unauthenticated(reason string) error { return &messages.Unauthenticated{Reason: reason} }

// Authenticate is an api.Authenticator: a missing or invalid token is an
// *messages.Unauthenticated naming the reason category, a tenant that cannot be
// selected messages.ErrForbidden. No error carries token or claim values.
func (v *Verifier) Authenticate(r *http.Request) (messages.Principal, error) {
	p, err := v.Identify(r)
	if err != nil {
		return messages.Principal{}, err
	}
	p, err = v.Select(p, r.Header.Get(messages.TenantHeader))
	if err != nil {
		return messages.Principal{}, err
	}
	return v.resolve(p), nil
}

func (v *Verifier) Identify(r *http.Request) (messages.Principal, error) {
	raw := bearer(r)
	if raw == "" {
		return messages.Principal{}, unauthenticated("missing token")
	}
	if isActorToken(raw) {
		return messages.Principal{}, unauthenticated("agent identities are not accepted here")
	}
	jws, err := jose.ParseSigned(raw, joseAlgs)
	if err != nil {
		var alg *jose.ErrUnexpectedSignatureAlgorithm
		if errors.As(err, &alg) {
			return messages.Principal{}, unauthenticated("unsupported algorithm")
		}
		return messages.Principal{}, unauthenticated("malformed token")
	}
	// The claims are read once from this parse; they are trusted only after
	// Verify succeeds, which checks the signature over these same bytes.
	var claims map[string]any
	if err := json.Unmarshal(jws.UnsafePayloadWithoutVerification(), &claims); err != nil || claims == nil {
		return messages.Principal{}, unauthenticated("malformed token")
	}
	tok, err := v.v.Verify(r.Context(), raw)
	if err != nil {
		return messages.Principal{}, unauthenticated(v.reason(claims, err))
	}
	now := v.now()
	if tok.Expiry.IsZero() || now.After(tok.Expiry.Add(ClockSkew)) {
		return messages.Principal{}, unauthenticated("expired")
	}
	if nbf, ok := claims["nbf"].(float64); ok && time.Unix(int64(nbf), 0).After(now.Add(ClockSkew)) {
		return messages.Principal{}, unauthenticated("not yet valid")
	}
	if tok.Subject == "" {
		return messages.Principal{}, unauthenticated("missing subject")
	}
	// Keycloak types an access token "Bearer"; ID, Refresh, Logout and Offline tokens are other things.
	if claims["typ"] != "Bearer" {
		return messages.Principal{}, unauthenticated("not an access token")
	}
	p := v.MapClaims(claims, tok.Subject)
	v.applyAgent(r, claims, &p)
	v.applyService(claims, &p)
	return p, nil
}

func (v *Verifier) Listing(p messages.Principal) ([]messages.TenantID, messages.TenantID) {
	t := v.live.Load()
	granted := []messages.TenantID{}
	if len(t.Tenants) == 0 {
		if p.TenantID != "" {
			granted = append(granted, p.TenantID)
		}
	} else {
		granted = append(granted, tenantsOf(t, p.Groups)...)
	}
	if d := messages.TenantID(t.DefaultTenant); slices.Contains(granted, d) {
		return granted, d
	}
	return granted, ""
}

// agentNameRe is the shape of a valid agent header value (C9).
var agentNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// applyAgent sets Name, AgentClient and Agent on p (C9), from the verified
// azp claim and, only for a listed azp, the agent header. It runs on bearer
// requests alone; web sessions and local commands never reach it. A missing,
// repeated or malformed header is ignored. It touches no tenant, group or
// role.
func (v *Verifier) applyAgent(r *http.Request, claims map[string]any, p *messages.Principal) {
	azp, _ := claims["azp"].(string)
	name, listed := v.agents[azp]
	if azp == "" || !listed {
		return
	}
	p.Name = name
	p.AgentClient = true
	hs := r.Header.Values(messages.AgentHeader)
	switch {
	case len(hs) == 0:
	case len(hs) == 1 && agentNameRe.MatchString(hs[0]):
		p.Agent = hs[0]
	default:
		slog.Debug("agent header ignored", "reason", "malformed", "values", len(hs))
	}
}

// applyService sets Service on p when the verified azp is listed in
// auth.service_clients. It touches nothing else.
func (v *Verifier) applyService(claims map[string]any, p *messages.Principal) {
	azp, _ := claims["azp"].(string)
	p.Service = azp != "" && slices.Contains(v.services, azp)
}

// agentName reports whether n is, ignoring case, a name configured in
// auth.agent_clients: a person may not take it.
func (v *Verifier) agentName(n string) bool {
	for _, a := range v.agents {
		if strings.EqualFold(a, n) {
			return true
		}
	}
	return false
}

// MapClaims maps verified token claims to a principal (subject and groups)
// per auth.claims, before access.admins resolve; it is the one mapping the
// bearer authenticator and the web login share. Tenants come only from
// groups: without tenancy.tenants the tenant is tenancy.default_tenant, with
// them it is left empty and Select sets it per request. Name is
// preferred_username when it is a plain name (config.PersonNameRe) and not an
// agent client name, else the subject; Agent and AgentClient stay unset, as
// a web session never carries them.
func (v *Verifier) MapClaims(claims map[string]any, subject string) messages.Principal {
	p := messages.Principal{Subject: subject, Name: subject, Groups: v.groups(claims)}
	if n, ok := claims["preferred_username"].(string); ok && config.PersonNameRe.MatchString(n) && !v.agentName(n) {
		p.Name = n
	}
	if t := v.live.Load(); len(t.Tenants) == 0 {
		p.TenantID = messages.TenantID(t.DefaultTenant)
	}
	// AllGroups stays false: only the local loader grants the wildcard.
	return p
}

// Tenants lists, in config order, the tenants of tenancy.tenants that groups
// (mapped, as in a principal) grant; nil without tenancy.tenants.
func (v *Verifier) Tenants(groups []string) []messages.TenantID {
	return tenantsOf(v.live.Load(), groups)
}

func tenantsOf(ten config.Tenancy, groups []string) []messages.TenantID {
	var out []messages.TenantID
	for _, t := range ten.Tenants {
		if slices.ContainsFunc(t.Groups, func(g string) bool { return slices.Contains(groups, g) }) {
			out = append(out, messages.TenantID(t.Name))
		}
	}
	return out
}

// Select sets the tenant of a principal from MapClaims for one request: the
// one tenant its groups grant, else the granted tenant selected names (the
// messages.TenantHeader value), else default_tenant when several are granted
// and it is one of them. No grant, several without a selection, or a
// selection that is not granted is messages.ErrForbidden. Without tenancy.tenants
// p is returned as is and selected ignored.
func (v *Verifier) Select(p messages.Principal, selected string) (messages.Principal, error) {
	t := v.live.Load()
	if len(t.Tenants) == 0 {
		if p.TenantID == "" {
			return messages.Principal{}, fmt.Errorf("%w: no tenant", messages.ErrForbidden)
		}
		return p, nil
	}
	granted := tenantsOf(t, p.Groups)
	switch {
	case selected != "" && slices.Contains(granted, messages.TenantID(selected)):
		p.TenantID = messages.TenantID(selected)
	case selected != "":
		return messages.Principal{}, fmt.Errorf("%w: selected tenant is not granted", messages.ErrForbidden)
	case len(granted) == 1:
		p.TenantID = granted[0]
	case len(granted) == 0:
		return messages.Principal{}, fmt.Errorf("%w: no tenant granted", messages.ErrForbidden)
	case slices.Contains(granted, messages.TenantID(t.DefaultTenant)):
		p.TenantID = messages.TenantID(t.DefaultTenant)
	default:
		return messages.Principal{}, fmt.Errorf("%w: several tenants granted, select one with %s", messages.ErrForbidden, messages.TenantHeader)
	}
	return p, nil
}

// reason names why Verify rejected a token with these (unverified) claims.
// go-oidc has no typed errors for issuer, audience or signature failures (it
// wraps them with %v; its one typed error, TokenExpiredError, cannot occur
// with SkipExpiryCheck), so issuer and audience are compared here, and only
// the signature falls back to go-oidc's message prefix. Tests pin every
// category on a real token, so a go-oidc wording change fails them.
func (v *Verifier) reason(claims map[string]any, err error) string {
	switch {
	case claims["iss"] != v.issuer:
		return "bad issuer"
	case !hasAudience(claims["aud"], v.audience):
		return "bad audience"
	case strings.HasPrefix(err.Error(), "failed to verify signature"):
		return "bad signature"
	default:
		return "invalid token"
	}
}

// hasAudience reports whether the aud claim (a string or a list) names want.
func hasAudience(aud any, want string) bool {
	if s, ok := aud.(string); ok {
		return s == want
	}
	list, _ := aud.([]any)
	return slices.Contains(list, any(want))
}

// groups reads the groups claim (a list of strings or one string), strips
// the prefix, applies the map and drops the reserved wildcard and empty names.
func (v *Verifier) groups(claims map[string]any) []string {
	var names []string
	switch g := lookup(claims, v.claims.Groups).(type) {
	case string:
		names = []string{g}
	case []any:
		for _, x := range g {
			if s, ok := x.(string); ok {
				names = append(names, s)
			}
		}
	}
	out := []string{}
	for _, n := range names {
		n = strings.TrimPrefix(n, v.claims.GroupsPrefix)
		if m, ok := v.claims.GroupsMap[n]; ok {
			n = m
		}
		if n != "" && n != messages.WildcardGroup {
			out = append(out, n)
		}
	}
	return out
}

// lookup returns the claim named path, else follows path as dot-separated
// object keys (realm_access.roles); nil when absent.
func lookup(claims map[string]any, path string) any {
	if path == "" {
		return nil
	}
	if v, ok := claims[path]; ok {
		return v
	}
	var cur any = claims
	for seg := range strings.SplitSeq(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[seg]
	}
	return cur
}

// errKeysFloored is the answer to a key set request within KeyRefetchFloor of
// a failed fetch, when no earlier fetch succeeded.
var errKeysFloored = errors.New("key set fetch failed less than KeyRefetchFloor ago")

// keysFloor answers requests for the key set url from memory while the last
// fetch, successful or not, is younger than KeyRefetchFloor: the last good key
// set if there is one, else errKeysFloored. Other requests pass.
type keysFloor struct {
	next http.RoundTripper
	now  func() time.Time
	url  string

	mu   sync.Mutex
	at   time.Time // last fetch attempt; zero before the first
	resp []byte    // last good key set
	hdr  http.Header
}

func (f *keysFloor) RoundTrip(r *http.Request) (*http.Response, error) {
	if f.url == "" || r.URL.String() != f.url {
		return f.next.RoundTrip(r)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.at.IsZero() || f.now().Sub(f.at) >= KeyRefetchFloor {
		f.at = f.now()
		resp, err := f.next.RoundTrip(r)
		if err != nil || resp.StatusCode != http.StatusOK {
			return resp, err
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, err
		}
		f.resp, f.hdr = body, resp.Header
	}
	if f.resp == nil {
		return nil, errKeysFloored
	}
	return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: f.hdr.Clone(),
		Body: io.NopCloser(bytes.NewReader(f.resp)), ContentLength: int64(len(f.resp)), Request: r}, nil
}

// AgentTenant is the tenant of the kagent agent ("<namespace>/<agent>"):
// its tenancy.agents entry, which must name a declared tenant (or
// default_tenant when none is declared); unmapped, the one declared tenant,
// or default_tenant when none is declared. Anything else is
// messages.ErrForbidden, so an unmapped agent never lands in a tenant by
// accident. An agent whose entry is a list takes its tenant from the project
// of its session (Actors), never from here.
func AgentTenant(t config.Tenancy, agent string) (messages.TenantID, error) {
	entry, mapped := t.Agents[agent]
	name := entry.Tenant
	switch {
	case len(entry.Grants) > 0:
		return "", messages.Refused(messages.ErrForbidden, fmt.Sprintf("agent %s takes its tenant from the project of its session", agent))
	case !mapped && len(t.Tenants) == 0:
		return messages.TenantID(t.DefaultTenant), nil
	case !mapped && len(t.Tenants) == 1:
		return messages.TenantID(t.Tenants[0].Name), nil
	case !mapped:
		return "", messages.Refused(messages.ErrForbidden, fmt.Sprintf("agent %s is not mapped to a tenant in tenancy.agents", agent))
	case declared(t, name):
		return messages.TenantID(name), nil
	}
	return "", messages.Refused(messages.ErrForbidden, fmt.Sprintf("agent %s is mapped to tenant %s, which is not declared", agent, name))
}

func declared(t config.Tenancy, name string) bool {
	if len(t.Tenants) == 0 {
		return name == t.DefaultTenant
	}
	return slices.ContainsFunc(t.Tenants, func(tc config.TenantConfig) bool { return tc.Name == name })
}
