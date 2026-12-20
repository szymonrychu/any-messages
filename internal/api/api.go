// Package api is the HTTP front end of messages.Service: the /api/v1 routes, health
// and readiness, and the server lifecycle. It depends on messages only.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// Authenticator derives the principal of a request: messages.ErrUnauthenticated
// gives 401, messages.ErrForbidden 403.
type Authenticator func(r *http.Request) (messages.Principal, error)

// Local authenticates every request as p (local, unauthenticated mode), but
// only when it is addressed to a loopback host name (localhost, 127.0.0.0/8,
// ::1, any port): a name that a web page's DNS answers with 127.0.0.1 would
// otherwise reach the server (DNS rebinding). The API and MCP all
// authenticate through it, so the check is in this one place.
func Local(p messages.Principal) Authenticator {
	return func(r *http.Request) (messages.Principal, error) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if !config.Loopback(strings.Trim(host, "[]")) {
			return messages.Principal{}, errForeignHost
		}
		return p, nil
	}
}

var errForeignHost = messages.Refused(messages.ErrForbidden, "this local server answers only to localhost, 127.0.0.0/8 and ::1")

// MaxBody bounds one request body.
const MaxBody = 2 << 20

// grace is how long Serve waits for in-flight requests on shutdown.
const grace = 10 * time.Second

// MCPPath is where the MCP streamable HTTP endpoint is mounted.
const MCPPath = "/mcp"

// metadataPath is where the protected resource metadata is served.
const metadataPath = "/.well-known/oauth-protected-resource"

// Options configure New.
type Options struct {
	Service messages.Service
	// Auth derives the principal; required.
	Auth     Authenticator
	Identify Authenticator
	Tenants  func(messages.Principal) ([]messages.TenantID, messages.TenantID)
	// Resource, when set (token authentication), is served as RFC 9728
	// protected resource metadata and named in the WWW-Authenticate header
	// of every 401.
	Resource *ProtectedResource
	// MCP, when set, is mounted at MCPPath behind Auth; it reads the caller
	// with PrincipalFrom.
	MCP http.Handler
	// Ready, when set, is the readiness probe of the store.
	Ready func(ctx context.Context) error
	Log   *slog.Logger
}

// ProtectedResource is the RFC 9728 metadata of this resource server. any-messages
// is never an authorization server: it only points at the issuer.
type ProtectedResource struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
	ScopesSupported        []string `json:"scopes_supported"`
	path                   string
}

// Scopes is the space-separated scope set clients are told to request: the
// scopes of the OIDC client the MCP connectors log in with.
const Scopes = "openid profile"

// NewProtectedResource describes the resource at publicURL (a trailing slash
// is dropped) whose tokens issuer signs, presented in the Authorization header.
func NewProtectedResource(publicURL, issuer string) *ProtectedResource {
	return &ProtectedResource{Resource: strings.TrimSuffix(publicURL, "/"),
		AuthorizationServers: []string{issuer}, BearerMethodsSupported: []string{"header"}, ScopesSupported: strings.Fields(Scopes)}
}

// ChallengeFor is the WWW-Authenticate value of a 401 to r: the metadata
// document and the scopes to request. When r carried a bearer token that was
// refused it adds error="invalid_token" (RFC 6750), which tells the client to
// refresh its token and not to start a new login.
func (p *ProtectedResource) ChallengeFor(r *http.Request) string {
	c := `Bearer resource_metadata="` + p.MetadataURL() + `", scope="` + Scopes + `"`
	if scheme, _, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
		c = strings.Replace(c, "Bearer ", `Bearer error="invalid_token", `, 1)
	}
	return c
}

// MetadataURL is the absolute URL of the metadata document, as named in the
// WWW-Authenticate header of a 401. For a path resource (ForPath) it is the
// RFC 9728 path-suffixed URL.
func (p *ProtectedResource) MetadataURL() string {
	return strings.TrimSuffix(p.Resource, p.path) + metadataPath + p.path
}

// ForPath describes the resource at path under p, as MCP clients require the
// metadata resource to equal the endpoint URL they were given.
func (p *ProtectedResource) ForPath(path string) *ProtectedResource {
	return &ProtectedResource{Resource: p.Resource + path, AuthorizationServers: p.AuthorizationServers,
		BearerMethodsSupported: p.BearerMethodsSupported, ScopesSupported: p.ScopesSupported, path: path}
}

// Server is the HTTP server of one any-messages instance.
type Server struct {
	o        Options
	mux      *http.ServeMux
	draining atomic.Bool
}

// New builds the server and registers its routes.
func New(o Options) *Server {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Server{o: o, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /healthz", s.healthz)
	s.mux.HandleFunc("GET /readyz", s.readyz)
	if o.Resource != nil {
		s.mux.HandleFunc("GET "+metadataPath, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, o.Resource)
		})
	}
	s.routes()
	if o.MCP != nil {
		var res *ProtectedResource
		if o.Resource != nil {
			res = o.Resource.ForPath(MCPPath)
			s.mux.HandleFunc("GET "+metadataPath+MCPPath, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, res) })
		}
		s.mux.Handle(MCPPath, s.authenticated(o.MCP, res))
	}
	return s
}

type principalKey struct{}

// PrincipalFrom returns the principal authenticated handlers (Options.MCP)
// run as; ok is false outside one.
func PrincipalFrom(ctx context.Context) (p messages.Principal, ok bool) {
	p, ok = ctx.Value(principalKey{}).(messages.Principal)
	return p, ok
}

// authenticated runs h with the request's principal in its context, or fails
// the request as the API does, a 401 naming the metadata of res.
func (s *Server) authenticated(h http.Handler, res *ProtectedResource) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.o.Auth(r)
		if err != nil {
			s.failFor(w, r, err, res)
			return
		}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
	})
}

func (s *Server) Fail(w http.ResponseWriter, r *http.Request, err error) { s.fail(w, r, err) }

// Handler is the root handler.
func (s *Server) Handler() http.Handler { return s.mux }

type status struct {
	Status string `json:"status"`
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, status{"ok"})
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		writeJSON(w, http.StatusServiceUnavailable, status{"shutting down"})
		return
	}
	if s.o.Ready != nil {
		if err := s.o.Ready(r.Context()); err != nil {
			s.o.Log.Error("readiness check failed", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, status{"store unavailable"})
			return
		}
	}
	writeJSON(w, http.StatusOK, status{"ready"})
}

// Serve serves on ln until ctx is done, then fails readiness and shuts down
// gracefully: in-flight requests get grace to finish. It returns nil after a
// clean shutdown.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{Handler: s.mux, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	s.draining.Store(true)
	sctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	err := srv.Shutdown(sctx)
	if serr := <-done; !errors.Is(serr, http.ErrServerClosed) && err == nil {
		err = serr
	}
	return err
}
