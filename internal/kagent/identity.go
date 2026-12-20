package kagent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	apiv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/api/v1"
)

const (
	// identityCacheTTL is the longest an answer is kept.
	identityCacheTTL = 30 * time.Second
	// maxIdentities bounds the cache; a full one is emptied.
	maxIdentities = 1024
	refusalTTL    = 30 * time.Second
	maxAsks       = 8
	askRate       = 20
)

// ErrUnknownAgent is the answer for a token that kagent does not know as a
// session's, or that is not meant for the resolver's audience. Any other error
// means kagent could not be asked.
var ErrUnknownAgent = errors.New("kagent: not the token of a known session")

var errAsksFull = fmt.Errorf("%w: too many identity checks at once, try again shortly", ErrUnavailable)

// Identity is the agent and the session behind an actorJwt.
type Identity struct {
	Namespace string
	Name      string
	Session   string
	// ExpiresAt is when the token ends.
	ExpiresAt time.Time
}

// IdentityResolver resolves the actorJwt of a kagent session to its agent and
// session with kagent's AgentIdentityService.
//
// kagent checks signature, expiry and its own audience (kagent-agent-info). The
// same token may be sent to other MCP servers, which could replay it here, so the
// resolver also requires its own audience in the token's aud. The call carries
// the actor token as its only credential. An answer is cached for at most 30 s
// and never past the token's exp, by a hash of the token.
type IdentityResolver struct {
	c        *Client
	audience string
	client   apiv1.AgentIdentityServiceClient

	mu      sync.Mutex
	cache   map[[sha256.Size]byte]cachedIdentity
	refused map[[sha256.Size]byte]time.Time

	asks  singleflight.Group
	slots chan struct{}
	rate  *rate.Limiter
}

type cachedIdentity struct {
	id    Identity
	until time.Time
}

// AgentResolver returns the resolver of actor tokens meant for audience.
func (c *Client) AgentResolver(audience string) *IdentityResolver {
	return newResolver(c, audience, apiv1.NewAgentIdentityServiceClient(c.conn))
}

func newResolver(c *Client, audience string, client apiv1.AgentIdentityServiceClient) *IdentityResolver {
	return &IdentityResolver{c: c, audience: audience, client: client, cache: map[[sha256.Size]byte]cachedIdentity{}, refused: map[[sha256.Size]byte]time.Time{},
		slots: make(chan struct{}, maxAsks), rate: rate.NewLimiter(askRate, askRate)}
}

// Resolve returns ErrUnknownAgent for a token kagent does not accept
// (unauthenticated, no session, agent gone) and for one that is not meant for
// this resolver's audience; any other error wraps ErrUnavailable and means
// nobody may be let in.
func (r *IdentityResolver) Resolve(ctx context.Context, token string) (Identity, error) {
	var claims jwt.MapClaims
	if _, _, err := jwt.NewParser().ParseUnverified(token, &claims); err != nil {
		return Identity{}, ErrUnknownAgent
	}
	aud, _ := claims.GetAudience()
	exp, _ := claims.GetExpirationTime()
	if !slices.Contains(aud, r.audience) || exp == nil {
		return Identity{}, ErrUnknownAgent
	}
	now := r.c.now()
	key := sha256.Sum256([]byte(token))
	r.mu.Lock()
	hit, ok := r.cache[key]
	until, wasRefused := r.refused[key]
	r.mu.Unlock()
	if ok && now.Before(hit.until) {
		return hit.id, nil
	}
	if wasRefused && now.Before(until) {
		return Identity{}, ErrUnknownAgent
	}

	// the question outlives its first caller: the others of the token wait for it
	answer := r.asks.DoChan(string(key[:]), func() (any, error) { return r.ask(context.WithoutCancel(ctx), token, key, exp.Time) })
	select {
	case res := <-answer:
		id, _ := res.Val.(Identity)
		return id, res.Err
	case <-ctx.Done():
		return Identity{}, ctx.Err()
	}
}

func (r *IdentityResolver) ask(ctx context.Context, token string, key [sha256.Size]byte, exp time.Time) (any, error) {
	now := r.c.now()
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	default:
		return nil, errAsksFull
	}
	if !r.rate.AllowN(now, 1) {
		return nil, errAsksFull
	}
	cctx, cancel := context.WithTimeout(metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+token)), r.c.cfg.CallTimeout)
	defer cancel()
	res, err := r.client.ResolveAgentIdentity(cctx, &apiv1.ResolveAgentIdentityRequest{})
	if err != nil {
		switch status.Code(err) {
		case codes.Unauthenticated, codes.PermissionDenied, codes.NotFound:
			r.mu.Lock()
			if len(r.refused) >= maxIdentities {
				clear(r.refused)
			}
			r.refused[key] = now.Add(refusalTTL)
			r.mu.Unlock()
			return Identity{}, ErrUnknownAgent
		}
		// Not the error text: it can quote the call.
		return Identity{}, fmt.Errorf("%w: the agent identity lookup failed (%s)", ErrUnavailable, status.Code(err))
	}
	a := res.GetAgent()
	if a.GetName() == "" || a.GetNamespace() == "" || res.GetSessionId() == "" {
		return Identity{}, errors.Join(ErrUnavailable, errors.New("kagent answered an identity without agent or session"))
	}
	id := Identity{Namespace: a.GetNamespace(), Name: a.GetName(), Session: res.GetSessionId(), ExpiresAt: exp}
	r.mu.Lock()
	if len(r.cache) >= maxIdentities {
		clear(r.cache)
	}
	until := now.Add(identityCacheTTL)
	if exp.Before(until) {
		until = exp
	}
	r.cache[key] = cachedIdentity{id: id, until: until}
	r.mu.Unlock()
	return id, nil
}
