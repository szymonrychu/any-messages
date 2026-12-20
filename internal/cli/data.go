package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// depsKey carries the root collaborators in the command context.
type depsKey struct{}

// WithRemote injects the client used when remote.url is set; it returns the
// service and the principal to call it as.
func WithRemote(f func(cfg *config.Config) (messages.Service, messages.Principal, error)) RootOption {
	return func(d *rootDeps) { d.remote = f }
}

// openService picks the target of a data command: the remote client when
// remote.url is set, else the local engine.
func openService(cmd *cobra.Command) (messages.Service, messages.Principal, func() error, error) {
	cfg, err := loadConfig(cmd)
	if err != nil {
		return nil, messages.Principal{}, nil, err
	}
	deps, _ := cmd.Context().Value(depsKey{}).(*rootDeps)
	tenant, err := localTenant(cmd)
	if err != nil {
		return nil, messages.Principal{}, nil, err
	}
	if cfg.Remote.URL == "" {
		e, err := engine.New(cmd.Context(), cfg, tenant)
		if err != nil {
			return nil, messages.Principal{}, nil, err
		}
		return e, e.LocalPrincipal(), e.Close, nil
	}
	if deps == nil || deps.remote == nil {
		return nil, messages.Principal{}, nil, &ConfigError{Err: errors.New("remote.url is set but no remote client is available")}
	}
	svc, p, err := deps.remote(cfg)
	if err != nil {
		if errors.Is(err, config.ErrInvalid) {
			err = &ConfigError{Err: err}
		}
		return nil, messages.Principal{}, nil, err
	}
	if t, ok := svc.(interface{ WithTenant(string) messages.Service }); ok && tenant != "" {
		svc = t.WithTenant(tenant)
	}
	return svc, p, func() error { return nil }, nil
}

// withService opens the service for one command run and closes it after.
func withService(cmd *cobra.Command, f func(ctx context.Context, svc messages.Service, p messages.Principal) error) (err error) {
	svc, p, closeFn, err := openService(cmd)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeFn()) }()
	return f(cmd.Context(), svc, p)
}

// remoteWhoami is what the remote client offers: the remote's own view of
// the caller, which the local principal of such a command does not know.
type remoteWhoami interface {
	Whoami(ctx context.Context) (messages.Whoami, error)
}

func newWhoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Print the principal commands run as (subject, tenant, groups, admin) and its roles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withService(cmd, func(ctx context.Context, svc messages.Service, p messages.Principal) error {
				who := messages.Whoami{Principal: p}
				var err error
				if r, ok := svc.(remoteWhoami); ok {
					who, err = r.Whoami(ctx)
				} else {
					who.Roles, err = svc.Roles(ctx, p)
				}
				if err != nil {
					return err
				}
				if who.Roles == nil {
					who.Roles = []messages.Role{}
				}
				return printResult(cmd, who, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "%s\ttenant=%s\tgroups=%v\tadmin=%t\troles=%v\n", who.Subject, who.TenantID, who.Groups, who.Admin, who.Roles)
					return err
				})
			})
		},
	}
}
