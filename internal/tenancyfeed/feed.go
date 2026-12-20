package tenancyfeed

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
)

const (
	httpTimeout = 10 * time.Second
	maxBody     = 4 << 20
	anyProject  = "*"
)

type Options struct {
	Feed config.TenancyFeed
	Base config.Tenancy
	Live *config.Live
	HTTP *http.Client
	Now  func() time.Time
	Log  *slog.Logger
}

type Follower struct {
	o      Options
	mu     sync.Mutex
	lastOK time.Time
}

func New(o Options) *Follower {
	if o.HTTP == nil {
		o.HTTP = &http.Client{Timeout: httpTimeout}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	return &Follower{o: o, lastOK: o.Now()}
}

type body struct {
	Projects map[string]json.RawMessage `json:"projects"`
	Global   struct {
		Agents map[string]struct {
			Grants map[string]string `json:"grants"`
		} `json:"agents"`
	} `json:"global"`
}

func (f *Follower) Run(ctx context.Context) error {
	tick := time.NewTicker(f.o.Feed.Every)
	defer tick.Stop()
	for {
		if err := f.Poll(ctx); err != nil && ctx.Err() == nil {
			f.o.Log.Warn("tenancy feed poll failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func (f *Follower) Poll(ctx context.Context) error {
	b, err := f.fetch(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.o.Now()
	if err != nil {
		if now.Sub(f.lastOK) > f.o.Feed.Stale {
			f.o.Live.Store(f.o.Base)
		}
		return err
	}
	f.lastOK = now
	f.o.Live.Store(f.derive(b))
	return nil
}

func (f *Follower) fetch(ctx context.Context) (body, error) {
	var b body
	tok, err := os.ReadFile(f.o.Feed.TokenFile)
	if err != nil {
		return b, fmt.Errorf("feed token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.o.Feed.URL, nil)
	if err != nil {
		return b, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	resp, err := f.o.HTTP.Do(req)
	if err != nil {
		return b, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return b, fmt.Errorf("feed answered %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&b); err != nil {
		return b, fmt.Errorf("feed body: %w", err)
	}
	if b.Projects == nil {
		return b, fmt.Errorf("feed body has no projects")
	}
	return b, nil
}

func (f *Follower) derive(b body) config.Tenancy {
	t := f.o.Base
	t.Tenants = slices.Clone(t.Tenants)
	t.Agents = maps.Clone(t.Agents)
	taken := map[string]bool{t.DefaultTenant: true}
	for _, tc := range t.Tenants {
		taken[tc.Name] = true
	}
	for _, r := range f.o.Feed.Reserved {
		taken[r] = true
	}
	var added []string
	for _, id := range slices.Sorted(maps.Keys(b.Projects)) {
		if taken[id] || !messages.ValidName(id) {
			continue
		}
		added = append(added, id)
		t.Tenants = append(t.Tenants, config.TenantConfig{Name: id, Groups: slices.Clone(f.o.Feed.Groups)})
	}
	if t.Agents == nil && len(b.Global.Agents) > 0 {
		t.Agents = map[string]config.AgentTenants{}
	}
	for _, agent := range slices.Sorted(maps.Keys(b.Global.Agents)) {
		entry := t.Agents[agent]
		if entry.Tenant != "" {
			continue
		}
		grants := slices.Clone(entry.Grants)
		for _, id := range added {
			role, ok := b.Global.Agents[agent].Grants[id]
			if !ok {
				role, ok = b.Global.Agents[agent].Grants[anyProject]
			}
			if ok && (role == "read" || role == "write") {
				grants = append(grants, config.AgentGrant{Tenant: id, Role: role})
			}
		}
		if len(grants) > 0 {
			t.Agents[agent] = config.AgentTenants{Grants: grants}
		}
	}
	return t
}
