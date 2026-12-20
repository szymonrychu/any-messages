package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const repoRoot = "../.."

func generated(t *testing.T) string {
	t.Helper()
	out := t.TempDir()
	if err := generate(repoRoot, out); err != nil {
		t.Fatalf("generate: %v", err)
	}
	return out
}

func TestGeneratedDocsUpToDate(t *testing.T) {
	out := generated(t)
	err := filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(out, p)
		want, _ := os.ReadFile(p)
		got, rerr := os.ReadFile(filepath.Join(repoRoot, "docs", "reference", rel))
		if rerr != nil || lf(string(got)) != lf(string(want)) {
			t.Errorf("docs/reference/%s is stale; run mise run docs:gen", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func lf(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

func TestConfigReferenceShowsEnvTypeAndDefault(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(generated(t), "config.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| `log.level` | `ANY_MESSAGES_LOG__LEVEL` | string | `info` |",
		"| `server.roles` | `ANY_MESSAGES_SERVER__ROLES` | list of string | `api,mcp` |",
		"| `tenancy.tenants[].name` | YAML only | string |  |",
		"| `auth.claims.groups_map.<name>` | `ANY_MESSAGES_AUTH__CLAIMS__GROUPS_MAP__<NAME>` | string |  |",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("config.md lacks %q", want)
		}
	}
}
