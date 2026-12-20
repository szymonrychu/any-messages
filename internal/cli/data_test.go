package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/szymonrychu/any-messages/internal/cli"
	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
)

// session runs commands against one temp data dir, so state persists between calls.
type session struct {
	t     *testing.T
	yaml  string
	stdin string
	opts  []cli.RootOption
}

func newSession(t *testing.T, extraYAML string) *session {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
	for _, k := range []string{"ANY_MESSAGES_DIR", "ANY_MESSAGES_CONFIG", "ANY_MESSAGES_TENANT"} {
		t.Setenv(k, "")
	}
	t.Chdir(dir)
	return &session{t: t, yaml: "data_dir: " + filepath.Join(dir, "data") + "\n" + extraYAML}
}

func (s *session) run(args ...string) (string, error) {
	s.t.Helper()
	cfg := filepath.Join(s.t.TempDir(), "cfg.yaml")
	if err := os.WriteFile(cfg, []byte(s.yaml), 0o600); err != nil {
		s.t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := cli.NewRootCmd(s.opts...)
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetIn(strings.NewReader(s.stdin))
	cmd.SetArgs(append([]string{"--config", cfg}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func (s *session) mustRun(args ...string) string {
	s.t.Helper()
	out, err := s.run(args...)
	if err != nil {
		s.t.Fatalf("%v: %v", args, err)
	}
	return out
}

func TestWhoamiPrintsPrincipalAndRoles(t *testing.T) {
	s := newSession(t, "")
	out := s.mustRun("whoami")
	if out != "local\ttenant=default\tgroups=[*]\tadmin=true\troles=[reader writer admin]\n" {
		t.Fatalf("whoami %q", out)
	}
	var who messages.Whoami
	if err := json.Unmarshal([]byte(s.mustRun("-o", "json", "whoami")), &who); err != nil {
		t.Fatal(err)
	}
	if who.Subject != "local" || !who.Admin || len(who.Roles) != 3 {
		t.Fatalf("json %+v", who)
	}
}

func TestWhoamiShowsOnlyTheRolesTheGroupsGrant(t *testing.T) {
	s := newSession(t, "local: {principal: {subject: dev, groups: [w]}}\naccess: {readers: [r], writers: [w]}\n")
	if out := s.mustRun("whoami"); out != "dev\ttenant=default\tgroups=[w]\tadmin=false\troles=[reader writer]\n" {
		t.Fatalf("whoami %q", out)
	}
	s = newSession(t, "local: {principal: {subject: nobody, groups: [x]}}\naccess: {readers: [r]}\n")
	var who messages.Whoami
	if err := json.Unmarshal([]byte(s.mustRun("-o", "json", "whoami")), &who); err != nil || who.Roles == nil || len(who.Roles) != 0 {
		t.Fatalf("no roles must be an empty list: %+v (%v)", who, err)
	}
}

func TestWhoamiTenantFlagPicksTheLocalTenant(t *testing.T) {
	s := newSession(t, "")
	if out := s.mustRun("--tenant", "acme", "whoami"); !strings.Contains(out, "tenant=acme") {
		t.Fatalf("whoami %q", out)
	}
}

// remoteRoles answers Roles and nothing else.
type remoteRoles struct{ messages.Service }

func (remoteRoles) Roles(context.Context, messages.Principal) ([]messages.Role, error) {
	return []messages.Role{messages.RoleRead}, nil
}

func TestRemoteUsedWhenURLSet(t *testing.T) {
	s := newSession(t, "remote: {url: 'https://messages.example'}\n")
	var gotURL string
	s.opts = []cli.RootOption{cli.WithRemote(func(cfg *config.Config) (messages.Service, messages.Principal, error) {
		gotURL = cfg.Remote.URL
		return remoteRoles{}, messages.Principal{Subject: "remote-user", TenantID: "t"}, nil
	})}
	out := s.mustRun("-o", "json", "whoami")
	if gotURL != "https://messages.example" || !strings.Contains(out, "remote-user") || !strings.Contains(out, `"reader"`) {
		t.Fatalf("url %q out %q", gotURL, out)
	}
	s2 := newSession(t, "remote: {url: 'https://messages.example'}\n")
	if _, err := s2.run("whoami"); cli.ExitCode(err) != cli.ExitConfig {
		t.Fatalf("no client err %v", err)
	}
}
