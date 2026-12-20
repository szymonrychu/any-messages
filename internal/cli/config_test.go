package cli_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/szymonrychu/any-messages/internal/cli"
)

// run executes the CLI in an isolated environment and returns stdout, stderr and the error.
func run(t *testing.T, yaml string, args ...string) (string, string, error) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
	t.Setenv("ANY_MESSAGES_DIR", "")
	t.Setenv("ANY_MESSAGES_CONFIG", "")
	t.Setenv("ANY_MESSAGES_TENANT", "")
	t.Chdir(dir)
	cfg := filepath.Join(dir, "cfg.yaml")
	if err := os.WriteFile(cfg, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	cmd := cli.NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"--config", cfg}, args...))
	err := cmd.Execute()
	return out.String(), errb.String(), err
}

func TestConfigValidatePassesOnValid(t *testing.T) {
	out, _, err := run(t, "log: {level: debug}\n", "config", "validate")
	if err != nil || !strings.Contains(out, "config ok") {
		t.Fatalf("out %q err %v", out, err)
	}
}

func TestConfigValidateExitsConfigOnInvalid(t *testing.T) {
	for name, yaml := range map[string]string{
		"validation": "log: {level: loud}\n",
		"unknown":    "nope: 1\n",
		"parse":      "log: [\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := run(t, yaml, "config", "validate")
			if got := cli.ExitCode(err); got != cli.ExitConfig {
				t.Fatalf("exit %d (err %v), want 78", got, err)
			}
		})
	}
}

func TestConfigShowRedactsTokens(t *testing.T) {
	out, errb, err := run(t, "remote: {url: 'https://u:pw@host/x', token: s3cret}\n", "config", "show")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "s3cret") || strings.Contains(out, "pw") {
		t.Errorf("secret leaked:\n%s", out)
	}
	if !strings.Contains(out, "token: '***'") || !strings.Contains(errb, "cfg.yaml") {
		t.Errorf("stdout %q stderr %q", out, errb)
	}
}

func TestOutputFlagRejectsUnknownFormat(t *testing.T) {
	_, _, err := run(t, "", "config", "validate", "-o", "xml")
	var ue *cli.UsageError
	if !errors.As(err, &ue) {
		t.Fatalf("err %v, want usage error", err)
	}
}

func TestTenantEnvWinsOverFlag(t *testing.T) {
	cmd := cli.NewRootCmd()
	if err := cmd.ParseFlags([]string{"--tenant", "fromflag"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANY_MESSAGES_TENANT", "fromenv")
	if got, _ := cli.LocalTenant(cmd); got != "fromenv" {
		t.Errorf("tenant = %q, want fromenv", got)
	}
	t.Setenv("ANY_MESSAGES_TENANT", "")
	if got, _ := cli.LocalTenant(cmd); got != "fromflag" {
		t.Errorf("tenant = %q, want fromflag", got)
	}
}

func TestConfigSchemaMatchesCommitted(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference", "config.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "", "config", "schema")
	if err != nil {
		t.Fatal(err)
	}
	if out != string(want) {
		t.Errorf("config schema output differs from docs/reference/config.schema.json; run mise run docs:gen")
	}
}

func TestInvalidLocalTenantIsUsageError(t *testing.T) {
	for name, set := range map[string]func(t *testing.T) []string{
		"env":  func(t *testing.T) []string { t.Setenv("ANY_MESSAGES_TENANT", "../escape"); return nil },
		"flag": func(*testing.T) []string { return []string{"--tenant", "a?mode=memory"} },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSession(t, "")
			_, err := s.run(append(set(t), "whoami")...)
			if got := cli.ExitCode(err); got != cli.ExitUsage {
				t.Fatalf("exit %d (err %v), want 2", got, err)
			}
		})
	}
}
