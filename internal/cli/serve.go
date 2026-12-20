package cli

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/szymonrychu/any-messages/internal/api"
	"github.com/szymonrychu/any-messages/internal/auth"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/deliver"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/kagent"
	"github.com/szymonrychu/any-messages/internal/mcpserver"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/ragpush"
	"github.com/szymonrychu/any-messages/internal/scope"
	"github.com/szymonrychu/any-messages/internal/tenancyfeed"
)

// WithOnListen registers a callback that serve calls with the bound address
// once it listens (tests use it to find the port of ":0").
func WithOnListen(f func(net.Addr)) RootOption {
	return func(d *rootDeps) { d.onListen = f }
}

func newServeCmd(deps *rootDeps) *cobra.Command {
	var listen string
	var insecure bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the HTTP service (API and MCP, per server.roles)",
		Long: "Serve the HTTP API and the MCP endpoint, as selected by server.roles.\n\n" +
			"With auth.oidc.issuer set every request needs a bearer token from that issuer. Without it every client acts as the local principal, " +
			"so a listen address that is not loopback is refused unless --insecure is given.\n\n" +
			"A local tenant (--tenant or ANY_MESSAGES_TENANT) applies only without an issuer.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			if err := cfg.ValidateServe(); err != nil {
				return &ConfigError{Err: err}
			}
			if cmd.Flags().Changed("listen") {
				cfg.Server.Listen = listen
			}
			if err := api.CheckBind(cfg.Server.Listen, cfg.Auth.OIDC.Issuer != "", insecure); err != nil {
				return &ConfigError{Err: err}
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runServe(ctx, cmd, cfg, deps)
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "", "listen address (overrides server.listen)")
	cmd.Flags().BoolVar(&insecure, "insecure", false, "allow a non-loopback listen address without authentication")
	return cmd
}

func runServe(ctx context.Context, cmd *cobra.Command, cfg *config.Config, deps *rootDeps) (err error) {
	log := NewLogger(cmd.ErrOrStderr(), cfg.Log.Level, cfg.Log.Format)
	if cfg.Remote.URL != "" {
		log.Warn("remote.url is ignored by serve: serve always uses its own database")
	}
	tenant := ""
	if cfg.Auth.OIDC.Issuer == "" {
		if tenant, err = localTenant(cmd); err != nil {
			return err
		}
	}
	var ps scope.Source
	var eopts []engine.Option
	if cfg.Deliver.URL != "" {
		ps = scope.New(cfg.Deliver.URL, cfg.Deliver.TokenFile)
		eopts = append(eopts, engine.WithScope(ps))
	}
	var live *config.Live
	if cfg.Tenancy.Feed.URL != "" {
		live = config.NewLive(cfg.Tenancy)
		eopts = append(eopts, engine.WithTenancy(live))
	}
	e, err := engine.New(ctx, cfg, tenant, eopts...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, e.Close()) }()
	o := api.Options{Log: log, Ready: e.Ping, Auth: api.Local(e.LocalPrincipal())}
	if iss := cfg.Auth.OIDC.Issuer; iss != "" {
		var aopts []auth.Option
		if live != nil {
			aopts = append(aopts, auth.WithLive(live))
		}
		v, err := auth.New(ctx, cfg.Auth, cfg.Tenancy, e.Resolve, aopts...)
		if err != nil {
			return err
		}
		o.Auth, o.Identify, o.Tenants = v.Authenticate, v.Identify, v.Listing
		o.Resource = api.NewProtectedResource(cfg.Server.PublicURL, iss)
	}
	if cfg.Server.Has(config.RoleAPI) {
		o.Service = e
	}
	if cfg.Server.Has(config.RoleMCP) {
		o.MCP = mcpserver.Handler(e, principalOf, log, mcpserver.Options{})
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g, gctx := errgroup.WithContext(ctx)
	if live != nil {
		f := tenancyfeed.New(tenancyfeed.Options{Feed: cfg.Tenancy.Feed, Base: cfg.Tenancy, Live: live, Log: log})
		g.Go(func() error { return f.Run(gctx) })
	}
	if cfg.Server.Has(config.RoleWorker) && cfg.Deliver.URL != "" {
		w := deliver.New(deliver.Options{Engine: e, URL: cfg.Deliver.URL, TokenFile: cfg.Deliver.TokenFile, Log: log})
		g.Go(func() error { return w.Run(gctx, deliver.Every) })
	}
	if cfg.Server.Has(config.RoleWorker) && cfg.RAG.URL != "" {
		p := &ragpush.Pusher{Src: e, HTTP: ragpush.HTTPClient(gctx, cfg.RAG), URL: cfg.RAG.URL, Token: cfg.RAG.Token, Collection: cfg.RAG.Collection, Log: log}
		g.Go(func() error { return p.Run(gctx, e.Tenants, cfg.RAG.Interval) })
	}
	if cfg.Server.AgentsListen != "" {
		kc, kerr := kagentClient(cfg.Kagent)
		if kerr != nil {
			return kerr
		}
		defer func() { err = errors.Join(err, kc.Close()) }()
		agents := api.New(api.Options{Log: log, Ready: e.Ping, MCP: mcpserver.Handler(e, principalOf, log, mcpserver.Options{}),
			Auth: auth.Actors{Resolver: kc.AgentResolver(auth.AgentAudience), Tenancy: cfg.Tenancy, Live: live, Scope: ps}.Authenticate})
		only := http.NewServeMux()
		only.Handle(api.MCPPath, agents.Handler())
		aln, lerr := net.Listen("tcp", cfg.Server.AgentsListen)
		if lerr != nil {
			return lerr
		}
		log.Info("serving kagent sessions", "addr", aln.Addr().String())
		g.Go(func() error { return serveHandler(gctx, aln, only) })
	}
	ln, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		cancel()
		return errors.Join(err, g.Wait())
	}
	if deps.onListen != nil {
		deps.onListen(ln.Addr())
	}
	srv := api.New(o)
	log.Info("serving", "addr", ln.Addr().String(), "roles", cfg.Server.Roles)
	g.Go(func() error { return srv.Serve(gctx, ln) })
	return g.Wait()
}

// principalOf is the caller of an MCP request the api server authenticated.
func principalOf(ctx context.Context) (messages.Principal, error) {
	if p, ok := api.PrincipalFrom(ctx); ok {
		return p, nil
	}
	return messages.Principal{}, &messages.Unauthenticated{Reason: "no principal"}
}

// kagentClient builds the client of kagent.address, trusting kagent.ca when set.
func kagentClient(c config.Kagent) (*kagent.Client, error) {
	kc := kagent.Config{URL: c.Address}
	if c.CA != "" {
		pem, err := os.ReadFile(c.CA)
		if err != nil {
			return nil, &ConfigError{Err: fmt.Errorf("kagent.ca: %w", err)}
		}
		kc.RootCAs = x509.NewCertPool()
		if !kc.RootCAs.AppendCertsFromPEM(pem) {
			return nil, &ConfigError{Err: fmt.Errorf("kagent.ca: %s holds no certificate: %w", c.CA, config.ErrInvalid)}
		}
	}
	return kagent.New(kc)
}

// serveHandler serves h on ln until ctx is done, then shuts down with the
// same grace as the api server.
func serveHandler(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := srv.Shutdown(sctx)
	if serr := <-done; !errors.Is(serr, http.ErrServerClosed) && err == nil {
		err = serr
	}
	return err
}
