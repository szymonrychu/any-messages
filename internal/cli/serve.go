package cli

import (
	"context"
	"errors"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/api"
	"github.com/szymonrychu/any-messages/internal/auth"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/mcpserver"
	"github.com/szymonrychu/any-messages/internal/messages"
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
	e, err := engine.New(ctx, cfg, tenant)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, e.Close()) }()
	o := api.Options{Log: log, Ready: e.Ping, Auth: api.Local(e.LocalPrincipal())}
	if iss := cfg.Auth.OIDC.Issuer; iss != "" {
		v, err := auth.New(ctx, cfg.Auth, cfg.Tenancy, e.Resolve)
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
		o.MCP = mcpserver.Handler(e, func(ctx context.Context) (messages.Principal, error) {
			if p, ok := api.PrincipalFrom(ctx); ok {
				return p, nil
			}
			return messages.Principal{}, &messages.Unauthenticated{Reason: "no principal"}
		}, log, mcpserver.Options{})
	}
	ln, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		return err
	}
	if deps.onListen != nil {
		deps.onListen(ln.Addr())
	}
	srv := api.New(o)
	log.Info("serving", "addr", ln.Addr().String(), "roles", cfg.Server.Roles)
	return srv.Serve(ctx, ln)
}
