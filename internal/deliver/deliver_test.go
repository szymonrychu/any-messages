package deliver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/deliver"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
)

const tenant messages.TenantID = "default"

var admin = messages.Principal{Subject: "owner", TenantID: tenant, Groups: []string{"adm"}}

func session(id string) messages.Principal {
	return messages.Principal{Subject: "session:" + id, Name: "kagent/" + id, Session: id, TenantID: tenant}
}

type call struct {
	Session, Auth, Text, Key, Tenant string
}

// agents is a fake any-agents deliver listener.
type agents struct {
	mu    sync.Mutex
	calls []call
}

func (a *agents) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text           string `json:"text"`
		IdempotencyKey string `json:"idempotency_key"`
		Tenant         string `json:"tenant"`
	}
	id, ok := strings.CutPrefix(r.URL.Path, "/sessions/")
	id, ok2 := strings.CutSuffix(id, "/messages")
	if r.Method != http.MethodPost || !ok || !ok2 || json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	a.calls = append(a.calls, call{Session: id, Auth: r.Header.Get("Authorization"), Text: in.Text, Key: in.IdempotencyKey, Tenant: in.Tenant})
	a.mu.Unlock()
	_, _ = w.Write([]byte(`{}`))
}

func (a *agents) to(session string) (out []call) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range a.calls {
		if c.Session == session {
			out = append(out, c)
		}
	}
	return out
}

type rig struct {
	e      *engine.Engine
	w      *deliver.Worker
	agents *agents
	now    time.Time
}

func newRig(t *testing.T, budget int) *rig {
	t.Helper()
	cfg := config.Default()
	cfg.Database = config.Database{Driver: "sqlite", URL: "file:" + filepath.Join(t.TempDir(), "messages.db")}
	cfg.Access = config.Access{Admins: []string{"adm"}}
	cfg.Deliver.HourlyBudget = budget
	e, err := engine.New(t.Context(), &cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	a := &agents{}
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("sa-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &rig{e: e, agents: a, now: time.Now()}
	r.w = deliver.New(deliver.Options{Engine: e, URL: srv.URL, TokenFile: token, Now: func() time.Time { return r.now }})
	if _, err := e.ChannelCreate(t.Context(), admin, "build", "", nil); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) invite(t *testing.T, id, trigger string) {
	t.Helper()
	if _, err := r.e.ChannelInvite(t.Context(), admin, "build", id, trigger); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) post(t *testing.T, p messages.Principal, body string, mentions ...string) messages.Message {
	t.Helper()
	m, err := r.e.MessagePost(t.Context(), p, messages.Post{Channel: "build", Body: body, Mentions: mentions})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (r *rig) pass(t *testing.T, after time.Duration) {
	t.Helper()
	r.now = r.now.Add(after)
	if err := r.w.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestMentionReachesTheMentionedSessionOnceAndNeverTheSender(t *testing.T) {
	r := newRig(t, 30)
	r.invite(t, "sa", messages.TriggerAll)
	r.invite(t, "sb", messages.TriggerMention)
	m := r.post(t, session("sa"), "please review", "session:sb")
	r.pass(t, 0)
	r.pass(t, 2*time.Minute)
	got := r.agents.to("sb")
	if len(got) != 1 {
		t.Fatalf("%d deliveries to sb, want 1", len(got))
	}
	if want := "wake:default:" + m.ID.String() + ":sb"; got[0].Key != want || got[0].Auth != "Bearer sa-token" {
		t.Fatalf("key %q auth %q, want %q and the token", got[0].Key, got[0].Auth, want)
	}
	if got[0].Tenant != string(tenant) {
		t.Fatalf("tenant %q, want %q", got[0].Tenant, tenant)
	}
	if !strings.Contains(got[0].Text, `mentions_you="yes" hop="0">please review</message>`) {
		t.Fatalf("text:\n%s", got[0].Text)
	}
	if n := len(r.agents.to("sa")); n != 0 {
		t.Fatalf("the sender got %d deliveries of its own post", n)
	}
}

func TestPostsInsideTheWindowGoAsOneTrailingBatch(t *testing.T) {
	r := newRig(t, 30)
	r.invite(t, "sb", messages.TriggerAll)
	r.post(t, admin, "one")
	r.pass(t, 0)
	r.post(t, admin, "two")
	last := r.post(t, admin, "three")
	r.pass(t, 10*time.Second)
	if n := len(r.agents.to("sb")); n != 1 {
		t.Fatalf("%d deliveries inside the window, want 1", n)
	}
	r.pass(t, 51*time.Second)
	got := r.agents.to("sb")
	if len(got) != 2 || !strings.Contains(got[1].Text, ">two</message>") || !strings.Contains(got[1].Text, ">three</message>") ||
		strings.Contains(got[1].Text, ">one</message>") || !strings.HasSuffix(got[1].Key, ":"+last.ID.String()+":sb") {
		t.Fatalf("want one trailing batch of two and three, got %+v", got)
	}
}

func TestNothingIsDeliveredPastThreeHops(t *testing.T) {
	r := newRig(t, 30)
	r.invite(t, "sa", messages.TriggerMention)
	r.invite(t, "sb", messages.TriggerMention)
	r.post(t, admin, "start", "session:sa")
	r.pass(t, 0)
	if m := r.post(t, session("sa"), "to b", "session:sb"); m.Hop != 1 {
		t.Fatalf("hop %d, want 1", m.Hop)
	}
	r.pass(t, 0)
	if m := r.post(t, session("sb"), "to a", "session:sa"); m.Hop != 2 {
		t.Fatalf("hop %d, want 2", m.Hop)
	}
	r.pass(t, 61*time.Second)
	if m := r.post(t, session("sa"), "to b again", "session:sb"); m.Hop != 3 {
		t.Fatalf("hop %d, want 3", m.Hop)
	}
	r.pass(t, 61*time.Second)
	if got := r.agents.to("sb"); len(got) != 1 {
		t.Fatalf("%d deliveries to sb, want only the hop 1 one", len(got))
	}
}

func TestHourlyBudgetStopsDeliveries(t *testing.T) {
	r := newRig(t, 2)
	r.invite(t, "sb", messages.TriggerAll)
	for _, body := range []string{"one", "two", "three"} {
		r.post(t, admin, body)
		r.pass(t, 61*time.Second)
	}
	if n := len(r.agents.to("sb")); n != 2 {
		t.Fatalf("%d deliveries, want the budget of 2", n)
	}
}

func TestHourlyBudgetHoldsAcrossChannelsInOnePass(t *testing.T) {
	r := newRig(t, 1)
	if _, err := r.e.ChannelCreate(t.Context(), admin, "ops", "", nil); err != nil {
		t.Fatal(err)
	}
	r.invite(t, "sb", messages.TriggerAll)
	if _, err := r.e.ChannelInvite(t.Context(), admin, "ops", "sb", messages.TriggerAll); err != nil {
		t.Fatal(err)
	}
	r.post(t, admin, "in build")
	if _, err := r.e.MessagePost(t.Context(), admin, messages.Post{Channel: "ops", Body: "in ops"}); err != nil {
		t.Fatal(err)
	}
	r.pass(t, 0)
	if n := len(r.agents.to("sb")); n != 1 {
		t.Fatalf("%d deliveries in one pass, want the budget of 1", n)
	}
}
