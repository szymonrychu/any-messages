package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/szymonrychu/any-messages/internal/config"
)

func errorsIs(err, target error) bool { return errors.Is(err, target) }

func put(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// isolate points the user config at an empty dir and clears the config env.
func isolate(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	t.Setenv("ANY_MESSAGES_CONFIG", "")
	t.Setenv("ANY_MESSAGES_DIR", "")
	setHome(t, root)
	return root
}

func loadOK(t *testing.T, opts config.Options) *config.Config {
	t.Helper()
	cfg, _, err := config.Load(opts)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return cfg
}

func TestLayersMergeInOrder(t *testing.T) {
	root := isolate(t)
	home := filepath.Join(root, "home")
	project := filepath.Join(home, "parent", "project")
	extra := filepath.Join(root, "extra")
	explicit := filepath.Join(root, "explicit.yaml")
	tests := []struct {
		name  string
		files map[string]string
		dir   bool
		path  bool
		want  string
	}{
		{"user file loses to home dir", map[string]string{
			filepath.Join(root, "xdg", "any-messages", "any-messages.yaml"): "log: {level: error}\n",
			filepath.Join(home, ".any-messages", "config.yaml"):             "log: {level: warn}\n",
		}, false, false, "warn"},
		{"project dir beats parent and home", map[string]string{
			filepath.Join(home, ".any-messages", "config.yaml"):           "log: {level: warn}\n",
			filepath.Join(home, "parent", ".any-messages", "config.yaml"): "log: {level: error}\n",
			filepath.Join(project, ".any-messages", "config.yaml"):        "log: {level: info}\n",
		}, false, false, "info"},
		{"ANY_MESSAGES_DIR beats project dir", map[string]string{
			filepath.Join(project, ".any-messages", "config.yaml"): "log: {level: info}\n",
			filepath.Join(extra, "config.yaml"):                    "log: {level: warn}\n",
		}, true, false, "warn"},
		{"explicit file beats ANY_MESSAGES_DIR", map[string]string{
			filepath.Join(extra, "config.yaml"): "log: {level: warn}\n",
			explicit:                            "log: {level: debug}\n",
		}, true, true, "debug"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for p, body := range tt.files {
				put(t, p, body)
				t.Cleanup(func() { _ = os.Remove(p) })
			}
			setHome(t, home)
			if tt.dir {
				t.Setenv("ANY_MESSAGES_DIR", extra)
			}
			opts := config.Options{Dir: project}
			if tt.path {
				opts.Path = explicit
			}
			if got := loadOK(t, opts).Log.Level; got != tt.want {
				t.Errorf("log.level = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLayersDirReadsDotConfigFilesAlphabetically(t *testing.T) {
	root := isolate(t)
	dir := filepath.Join(root, ".any-messages")
	put(t, filepath.Join(dir, "config.yaml"), "log: {level: error}\n")
	put(t, filepath.Join(dir, "z.config.yaml"), "log: {level: debug}\n")
	put(t, filepath.Join(dir, "a.config.yaml"), "log: {level: warn}\n")
	if got := loadOK(t, config.Options{Dir: root}).Log.Level; got != "debug" {
		t.Errorf("level = %q, want debug (config.yaml, then a, then z)", got)
	}
}

func TestLayersTenantsMergeByNameAndDropDisabled(t *testing.T) {
	root := isolate(t)
	put(t, filepath.Join(root, ".any-messages", "config.yaml"), `
tenancy:
  tenants:
    - {name: a, groups: [ga]}
    - {name: b, groups: [gb], access: {readers: [r1]}}
`)
	put(t, filepath.Join(root, "work", ".any-messages", "config.yaml"), `
tenancy:
  tenants:
    - {name: a, enabled: false}
    - {name: b, access: {writers: [w1]}}
    - {name: c, groups: [gc]}
`)
	cfg := loadOK(t, config.Options{Dir: filepath.Join(root, "work")})
	var got []string
	for _, tn := range cfg.Tenancy.Tenants {
		got = append(got, tn.Name+":"+strings.Join(tn.Groups, "+")+":"+strings.Join(tn.Access.Readers, "+")+":"+strings.Join(tn.Access.Writers, "+"))
	}
	if want := "b:gb:r1:w1 c:gc::"; strings.Join(got, " ") != want {
		t.Errorf("tenants = %q, want %q", strings.Join(got, " "), want)
	}
}

func TestLayersDiscoveryOutsideHomeReadsOnlyStartDir(t *testing.T) {
	root := isolate(t)
	put(t, filepath.Join(root, "work", ".any-messages", "config.yaml"), "log: {level: warn}\n")
	put(t, filepath.Join(root, ".any-messages", "config.yaml"), "log: {level: error}\n")
	setHome(t, filepath.Join(root, "elsewhere"))
	cfg := loadOK(t, config.Options{Dir: filepath.Join(root, "work")})
	if cfg.Log.Level != "warn" {
		t.Errorf("only the start dir is read outside home: level = %q", cfg.Log.Level)
	}
}

func TestLayersEmptyDirEnvWarnsAndContinues(t *testing.T) {
	root := isolate(t)
	t.Setenv("ANY_MESSAGES_DIR", filepath.Join(root, "nothing"))
	var warned []string
	_, _, err := config.Load(config.Options{Dir: root, Warn: func(m string) { warned = append(warned, m) }})
	if err != nil {
		t.Fatalf("an empty ANY_MESSAGES_DIR must not fail: %v", err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "ANY_MESSAGES_DIR") {
		t.Errorf("want one ANY_MESSAGES_DIR warning, got %v", warned)
	}
}

func TestLayersDecodeErrorNamesMergedFiles(t *testing.T) {
	root := isolate(t)
	put(t, filepath.Join(root, ".any-messages", "config.yaml"), "log: {level: warn}\n")
	put(t, filepath.Join(root, "bad.yaml"), "bogus: 1\n")
	_, _, err := config.Load(config.Options{Dir: root, Path: filepath.Join(root, "bad.yaml")})
	if err == nil || !strings.Contains(err.Error(), "bad.yaml") || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("error should name the merged files and the key: %v", err)
	}
}

// setHome sets the home directory for every platform: os.UserHomeDir reads
// HOME on Unix and USERPROFILE on Windows.
func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}
