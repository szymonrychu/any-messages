package tenancyfeed_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/auth"
	"github.com/szymonrychu/any-messages/internal/auth/authtest"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/kagent"
	"github.com/szymonrychu/any-messages/internal/tenancyfeed"
)

type fakeFeed struct {
	mu     sync.Mutex
	status int
	body   string
	auth   string
}

func (f *fakeFeed) set(status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.body = status, body
}

func (f *fakeFeed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = r.Header.Get("Authorization")
	if r.URL.Path != "/projects" {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(f.status)
	_, _ = w.Write([]byte(f.body))
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

type rig struct {
	feed *fakeFeed
	live *config.Live
	f    *tenancyfeed.Follower
	clk  *clock
	base config.Tenancy
}

func newRig(t *testing.T, base config.Tenancy) *rig {
	t.Helper()
	feed := &fakeFeed{}
	srv := httptest.NewServer(feed)
	t.Cleanup(srv.Close)
	tok := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tok, []byte("sa-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	clk := &clock{t: time.Unix(1000, 0)}
	live := config.NewLive(base)
	f := tenancyfeed.New(tenancyfeed.Options{
		Feed: config.TenancyFeed{URL: srv.URL + "/projects", TokenFile: tok, Every: 30 * time.Second, Stale: 5 * time.Minute,
			Groups: []string{"messages-users"}, Reserved: []string{"reserved"}},
		Base: base, Live: live, HTTP: srv.Client(), Now: clk.now,
	})
	return &rig{feed: feed, live: live, f: f, clk: clk, base: base}
}

func names(t config.Tenancy) []string {
	var out []string
	for _, tc := range t.Tenants {
		out = append(out, tc.Name)
	}
	return out
}

var declaredBase = config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{{Name: "default", Groups: []string{"d"}}, {Name: "ops", Groups: []string{"o"}}}}

func TestNewIdJoinsTheLiveTenancyWithTheFeedGroups(t *testing.T) {
	r := newRig(t, declaredBase)
	r.feed.set(200, `{"projects":{"b":{"title":"B"}},"global":{"agents":{}}}`)
	if err := r.f.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := r.live.Load()
	if !slices.Equal(names(got), []string{"default", "ops", "b"}) || !slices.Equal(got.Tenants[2].Groups, []string{"messages-users"}) {
		t.Fatalf("tenants = %+v", got.Tenants)
	}
	if r.feed.auth != "Bearer sa-token" {
		t.Fatalf("auth = %q", r.feed.auth)
	}
}

func TestDeclaredAndReservedIdsAreNotAdded(t *testing.T) {
	r := newRig(t, declaredBase)
	r.feed.set(200, `{"projects":{"ops":{},"default":{},"reserved":{},"Bad Id":{},"ok":{}},"global":{"agents":{}}}`)
	if err := r.f.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := r.live.Load()
	if !slices.Equal(names(got), []string{"default", "ops", "ok"}) || got.Tenants[1].Groups[0] != "o" {
		t.Fatalf("tenants = %+v", got.Tenants)
	}
}

func TestRemovedIdIsGoneAfterTheNextPoll(t *testing.T) {
	r := newRig(t, declaredBase)
	r.feed.set(200, `{"projects":{"b":{}},"global":{"agents":{}}}`)
	if err := r.f.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.feed.set(200, `{"projects":{},"global":{"agents":{}}}`)
	if err := r.f.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := names(r.live.Load()); !slices.Equal(got, []string{"default", "ops"}) {
		t.Fatalf("tenants = %v", got)
	}
}

func TestFailedPollsKeepFeedTenantsUntilStaleThenDropThem(t *testing.T) {
	r := newRig(t, declaredBase)
	r.feed.set(200, `{"projects":{"b":{}},"global":{"agents":{}}}`)
	if err := r.f.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.feed.set(503, `down`)
	r.clk.t = r.clk.t.Add(4 * time.Minute)
	if err := r.f.Poll(t.Context()); err == nil {
		t.Fatal("a 503 must be a failed poll")
	}
	if got := names(r.live.Load()); !slices.Contains(got, "b") {
		t.Fatalf("within stale: %v", got)
	}
	r.clk.t = r.clk.t.Add(2 * time.Minute)
	if err := r.f.Poll(t.Context()); err == nil {
		t.Fatal("a 503 must be a failed poll")
	}
	if got := names(r.live.Load()); !slices.Equal(got, []string{"default", "ops"}) {
		t.Fatalf("after stale: %v", got)
	}
}

func TestMalformedBodyIsAFailedPollAndChangesNothing(t *testing.T) {
	r := newRig(t, declaredBase)
	r.feed.set(200, `{"projects":{"b":{}},"global":{"agents":{}}}`)
	if err := r.f.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.feed.set(200, `not json`)
	if err := r.f.Poll(t.Context()); err == nil {
		t.Fatal("malformed body must fail")
	}
	if got := names(r.live.Load()); !slices.Contains(got, "b") {
		t.Fatalf("tenants = %v", got)
	}
}

type fakeResolver map[string]kagent.Identity

func (f fakeResolver) Resolve(_ context.Context, token string) (kagent.Identity, error) {
	if id, ok := f[token]; ok {
		return id, nil
	}
	return kagent.Identity{}, kagent.ErrUnknownAgent
}

type fakeScope map[string]string

func (f fakeScope) Project(_ context.Context, session string, _ time.Time) (string, error) {
	return f[session], nil
}

func TestGlobalAgentGrantsApplyOnFeedTenantsExactElseStar(t *testing.T) {
	r := newRig(t, declaredBase)
	r.feed.set(200, `{"projects":{"b":{},"c":{}},"global":{"agents":{"kagent/chat":{"grants":{"*":"write","c":"read"}},"kagent/other":{"grants":{"b":"read"}}}}}`)
	if err := r.f.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	iss := authtest.New(t)
	tok := iss.Token(t, map[string]any{"sub": "actor/kagent/chat", "aud": []any{"any-messages"}})
	actors := auth.Actors{
		Resolver: fakeResolver{tok: {Namespace: "kagent", Name: "chat", Session: "s1"}},
		Live:     r.live,
		Scope:    fakeScope{"s1": "b"},
	}
	req, _ := http.NewRequest("POST", "http://any-messages/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	p, err := actors.Authenticate(req)
	if err != nil {
		t.Fatal(err)
	}
	if p.TenantID != "b" || p.ReadOnly {
		t.Fatalf("principal = %+v, want tenant b with write", p)
	}
	actors.Scope = fakeScope{"s1": "c"}
	if p, err = actors.Authenticate(req); err != nil || p.TenantID != "c" || !p.ReadOnly {
		t.Fatalf("exact grant must win over *: %+v %v", p, err)
	}
	actors.Scope = fakeScope{"s1": "ops"}
	if _, err = actors.Authenticate(req); err == nil {
		t.Fatal("a global agent has no grant on a declared tenant it was not given")
	}
}

func TestAnswerWithoutProjectsIsAFailedPoll(t *testing.T) {
	r := newRig(t, declaredBase)
	r.feed.set(200, `{"projects":{"b":{}},"global":{"agents":{}}}`)
	if err := r.f.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.feed.set(200, `{}`)
	r.clk.t = r.clk.t.Add(6 * time.Minute)
	if err := r.f.Poll(t.Context()); err == nil {
		t.Fatal("a 200 without projects must fail")
	}
	if got := names(r.live.Load()); !slices.Equal(got, []string{"default", "ops"}) {
		t.Fatalf("after stale: %v", got)
	}
}

func TestPinnedAgentNeverReceivesFeedGrants(t *testing.T) {
	base := declaredBase
	base.Agents = map[string]config.AgentTenants{"kagent/pinned": {Tenant: "default"}}
	r := newRig(t, base)
	r.feed.set(200, `{"projects":{"b":{}},"global":{"agents":{"kagent/pinned":{"grants":{"*":"write"}}}}}`)
	if err := r.f.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e := r.live.Load().Agents["kagent/pinned"]; e.Tenant != "default" || len(e.Grants) != 0 {
		t.Fatalf("entry = %+v", e)
	}
}
