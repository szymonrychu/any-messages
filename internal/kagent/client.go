// Package kagent is the client of the kagent controller's AgentIdentityService
// (gRPC): it resolves the actorJwt of a kagent session to its agent and session.
package kagent

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

const defaultCallTimeout = 30 * time.Second

// The typed errors of the client.
var (
	// ErrUnavailable says kagent could not answer in time or at all.
	ErrUnavailable = errors.New("kagent: unavailable")
	// ErrInvalid says the client cannot be built as configured.
	ErrInvalid = errors.New("kagent: invalid request")
)

// Config is how the client reaches kagent.
type Config struct {
	// URL is the controller, http(s)://host:port.
	URL string
	// CallTimeout bounds every call. Default 30 s.
	CallTimeout time.Duration
	// RootCAs are the roots an https address is checked against; nil uses the system roots.
	RootCAs *x509.CertPool
}

// Option changes a Client.
type Option func(*Client)

// WithClock replaces time.Now, which times the identity cache.
func WithClock(now func() time.Time) Option { return func(c *Client) { c.now = now } }

// Client talks to kagent.
type Client struct {
	cfg  Config
	conn *grpc.ClientConn
	now  func() time.Time
}

// New returns a client for cfg.URL. It does not connect yet.
func New(cfg Config, opts ...Option) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: the kagent URL must be an http or https address", ErrInvalid)
	}
	if cfg.CallTimeout <= 0 {
		cfg.CallTimeout = defaultCallTimeout
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	creds := insecure.NewCredentials() // h2c
	if u.Scheme == "https" {
		creds = credentials.NewTLS(&tls.Config{RootCAs: cfg.RootCAs, MinVersion: tls.VersionTLS12})
	}
	conn, err := grpc.NewClient(net.JoinHostPort(u.Hostname(), port), grpc.WithTransportCredentials(creds), grpc.WithNoProxy())
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	c := &Client{cfg: cfg, conn: conn, now: time.Now}
	for _, o := range opts {
		o(c)
	}
	return c, nil
}

// Close releases the connection.
func (c *Client) Close() error { return c.conn.Close() }
