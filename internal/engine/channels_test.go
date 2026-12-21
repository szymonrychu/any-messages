package engine_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/auth"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/scope"
)

func agent(tenant messages.TenantID, name, session string) messages.Principal {
	return messages.Principal{Subject: name, Name: name, Session: session, TenantID: tenant}
}

func TestMembersCannotManageChannelsAdminsCan(t *testing.T) {
	e := newEngine(t)
	ctx := t.Context()
	admin, member := who(tenantA, "adm"), who(tenantA, "m")
	if _, err := e.ChannelCreate(ctx, member, "build", "the build", nil); err == nil {
		t.Fatal("a member created a channel")
	}
	c, err := e.ChannelCreate(ctx, admin, "build", "the build", nil)
	if err != nil || c.Name != "build" || c.State != messages.StateOpen {
		t.Fatalf("create: %+v %v", c, err)
	}
	for _, call := range []func(messages.Principal) error{
		func(p messages.Principal) error { _, err := e.ChannelArchive(ctx, p, "build"); return err },
		func(p messages.Principal) error { _, err := e.ChannelUnarchive(ctx, p, "build"); return err },
		func(p messages.Principal) error { _, err := e.ChannelInvite(ctx, p, "build", "s1", ""); return err },
		func(p messages.Principal) error { return e.ChannelRemove(ctx, p, "build", "session:s1") },
	} {
		wantErr(t, call(member), messages.ErrForbidden)
	}
	steps := []func() error{
		func() error { _, err := e.ChannelInvite(ctx, admin, "build", "s1", messages.TriggerAll); return err },
		func() error { return e.ChannelRemove(ctx, admin, "build", "session:s1") },
		func() error { _, err := e.ChannelArchive(ctx, admin, "build"); return err },
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("admin step %d: %v", i, err)
		}
	}
	_, err = e.MessagePost(ctx, member, messages.Post{Channel: "build", Body: "hi"})
	wantErr(t, err, messages.ErrConflict)
	if _, err := e.ChannelUnarchive(ctx, admin, "build"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.MessagePost(ctx, member, messages.Post{Channel: "build", Body: "hi"}); err != nil {
		t.Fatalf("post after unarchive: %v", err)
	}
}

func TestAgentTenantFailsClosedWithSeveralTenants(t *testing.T) {
	two := config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{{Name: "a", Groups: []string{"g"}}, {Name: "b", Groups: []string{"g"}}},
		Agents: map[string]config.AgentTenants{"kagent/mapped": {Tenant: "b"}}}
	if _, err := auth.AgentTenant(two, "kagent/stray"); err == nil {
		t.Fatal("an unmapped agent got a tenant with two declared")
	}
	if got, err := auth.AgentTenant(two, "kagent/mapped"); err != nil || got != "b" {
		t.Fatalf("mapped agent: %q %v", got, err)
	}
	one := config.Tenancy{DefaultTenant: "default", Tenants: []config.TenantConfig{{Name: "a", Groups: []string{"g"}}}}
	got, err := auth.AgentTenant(one, "kagent/stray")
	if err != nil || got != "a" {
		t.Fatalf("one tenant: %q %v", got, err)
	}
	e := newEngine(t)
	if _, err := e.ChannelCreate(t.Context(), who(got, "adm"), "build", "", nil); err != nil {
		t.Fatal(err)
	}
	m, err := e.MessagePost(t.Context(), agent(got, "kagent/stray", "s9"), messages.Post{Channel: "build", Body: "hi"})
	if err != nil || m.SenderID != "session:s9" || m.SenderKind != messages.SenderAgent {
		t.Fatalf("agent post: %+v %v", m, err)
	}
}

type fakeScope map[string]string

func (f fakeScope) Project(_ context.Context, session string, _ time.Time) (string, error) {
	if p, ok := f[session]; ok {
		return p, nil
	}
	return "", scope.ErrUnknownSession
}

func TestChannelInviteRefusesASessionBoundElsewhere(t *testing.T) {
	cfg := config.Default()
	cfg.Database = config.Database{Driver: "sqlite", URL: "file:" + filepath.Join(t.TempDir(), "messages.db")}
	cfg.Access = config.Access{Admins: []string{"adm"}}
	e, err := engine.New(t.Context(), &cfg, "", engine.WithScope(fakeScope{"sa": "a", "sb": "b", "sg": "global"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	ctx := t.Context()
	admin := who(tenantA, "adm")
	if _, err := e.ChannelCreate(ctx, admin, "build", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ChannelInvite(ctx, admin, "build", "sa", ""); err != nil {
		t.Fatalf("session of the channel's tenant: %v", err)
	}
	for _, session := range []string{"sb", "sg"} {
		_, err := e.ChannelInvite(ctx, admin, "build", session, "")
		wantErr(t, err, messages.ErrForbidden)
	}
	_, err = e.ChannelInvite(ctx, admin, "build", "unknown", "")
	wantErr(t, err, messages.ErrNotFound)
}

func TestServicePrincipalManagesOnlyItsOwnRooms(t *testing.T) {
	e := newEngine(t)
	ctx := t.Context()
	admin := who(tenantA, "adm")
	svc := messages.Principal{Subject: "svc-sub", TenantID: tenantA, Service: true}
	if _, err := e.ChannelCreate(ctx, admin, "ops", "", nil); err != nil {
		t.Fatal(err)
	}
	room, err := e.ChannelCreate(ctx, svc, "spawn-x-1", "", nil)
	if err != nil || !room.MembersOnly || room.CreatorID != "svc-sub" {
		t.Fatalf("create: %+v %v", room, err)
	}
	again, err := e.ChannelCreate(ctx, svc, "spawn-x-1", "", nil)
	if err != nil || again.ID != room.ID {
		t.Fatalf("second create: %+v %v", again, err)
	}
	_, err = e.ChannelCreate(ctx, svc, "ops", "", nil)
	wantErr(t, err, messages.ErrExists)
	if _, err := e.ChannelInvite(ctx, svc, "spawn-x-1", "s1", messages.TriggerAll); err != nil {
		t.Fatalf("invite: %v", err)
	}
	if err := e.ChannelRemove(ctx, svc, "spawn-x-1", "session:s1"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := e.ChannelInvite(ctx, svc, "spawn-x-1", "s1", messages.TriggerAll); err != nil {
		t.Fatalf("re-invite: %v", err)
	}
	if _, err := e.ChannelArchive(ctx, svc, "spawn-x-1"); err != nil {
		t.Fatalf("archive: %v", err)
	}
	_, err = e.ChannelInvite(ctx, svc, "ops", "s1", "")
	wantErr(t, err, messages.ErrForbidden)
	wantErr(t, e.ChannelRemove(ctx, svc, "ops", "session:s1"), messages.ErrForbidden)
	_, err = e.ChannelArchive(ctx, svc, "ops")
	wantErr(t, err, messages.ErrForbidden)
	_, err = e.ChannelList(ctx, svc, false)
	wantErr(t, err, messages.ErrForbidden)
	_, err = e.ChannelHistory(ctx, svc, messages.Filter{Channels: []string{"spawn-x-1"}})
	wantErr(t, err, messages.ErrForbidden)
}

func TestMembersOnlyRoomIsHiddenFromOutsiders(t *testing.T) {
	e := newEngine(t, func(c *config.Config) {
		c.Tenancy.Tenants = []config.TenantConfig{{Name: string(tenantA), Groups: []string{"g"}}}
	})
	ctx := t.Context()
	svc := messages.Principal{Subject: "svc-sub", TenantID: tenantA, Service: true}
	in, other, out, admin := agent(tenantA, "kagent/a", "s-in"), agent(tenantA, "kagent/b", "s-other"), agent(tenantA, "kagent/c", "s-out"), who(tenantA, "adm")
	if _, err := e.ChannelCreate(ctx, svc, "spawn-x-1", "", nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"s-in", "s-other"} {
		if _, err := e.ChannelInvite(ctx, svc, "spawn-x-1", s, messages.TriggerAll); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.ChannelHistory(ctx, out, messages.Filter{Channels: []string{"spawn-x-1"}})
	wantErr(t, err, messages.ErrNotFound)
	_, err = e.MessagePost(ctx, out, messages.Post{Channel: "spawn-x-1", Body: "hi"})
	wantErr(t, err, messages.ErrNotFound)
	for name, p := range map[string]messages.Principal{"outsider": out, "member": in, "admin": admin} {
		cs, err := e.ChannelList(ctx, p, false)
		if err != nil {
			t.Fatal(err)
		}
		if seen := len(cs) == 1; seen != (name != "outsider") {
			t.Errorf("%s sees %d channels", name, len(cs))
		}
	}
	if _, err := e.ChannelHistory(ctx, in, messages.Filter{Channels: []string{"spawn-x-1"}}); err != nil {
		t.Fatalf("member history: %v", err)
	}
	if _, err := e.ChannelHistory(ctx, admin, messages.Filter{Channels: []string{"spawn-x-1"}}); err != nil {
		t.Fatalf("admin history: %v", err)
	}
	if _, err := e.MessagePost(ctx, in, messages.Post{Channel: "spawn-x-1", Body: "hello"}); err != nil {
		t.Fatal(err)
	}
	due, err := e.PendingDeliveries(ctx, time.Now())
	if err != nil || len(due) != 1 || due[0].Member != other.MemberID() {
		t.Fatalf("deliveries %+v (%v)", due, err)
	}
}

func TestServiceStaticChannel(t *testing.T) {
	e := newEngine(t)
	ctx := t.Context()
	svc := messages.Principal{Subject: "svc-sub", TenantID: tenantA, Service: true}
	open := false
	c, err := e.ChannelCreate(ctx, svc, "agent-reports", "reports", &open)
	if err != nil || c.MembersOnly {
		t.Fatalf("open create: %+v %v", c, err)
	}
	c, err = e.ChannelCreate(ctx, svc, "private-room", "", nil)
	if err != nil || !c.MembersOnly {
		t.Fatalf("default create: %+v %v", c, err)
	}
	c, err = e.ChannelSetTopic(ctx, svc, "agent-reports", "new topic")
	if err != nil || c.Topic != "new topic" {
		t.Fatalf("set topic: %+v %v", c, err)
	}
	if _, err := e.ChannelCreate(ctx, who(tenantA, "adm"), "ops", "", nil); err != nil {
		t.Fatal(err)
	}
	_, err = e.ChannelSetTopic(ctx, svc, "ops", "mine")
	wantErr(t, err, messages.ErrForbidden)
}
