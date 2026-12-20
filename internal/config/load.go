package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/structs"
	"github.com/knadh/koanf/v2"

	"github.com/szymonrychu/any-messages/internal/migrations"
)

const (
	envPrefix = "ANY_MESSAGES_"
	envPath   = "ANY_MESSAGES_CONFIG"
	// TenantEnv names the variable that sets the local tenant; it is read by the CLI and is not a config key.
	TenantEnv = "ANY_MESSAGES_TENANT"
	// envTestPostgres is read by tests only and is not a config key.
	envTestPostgres = "ANY_MESSAGES_TEST_POSTGRES_URL"
	fileName        = "any-messages.yaml"
)

// Options controls Load.
type Options struct {
	// Path is the explicit config file (--config, else ANY_MESSAGES_CONFIG): the top-precedence layer over the discovered ones.
	Path string
	// Dir is the directory discovery starts from; empty means the working directory.
	Dir string
	// Warn receives non-fatal discovery warnings; nil drops them.
	Warn func(string)
	// OnFile receives each merged config file, lowest precedence first; nil drops them.
	OnFile func(string)
	// Flags holds the command-line overrides keyed by flag name, see FlagKeys.
	Flags map[string]string
}

// FlagKeys maps override flag names to config key paths.
var FlagKeys = map[string]string{
	"log-level":    "log.level",
	"log-format":   "log.format",
	"database-url": "database.url",
}

// Load merges defaults, the merged YAML layers, ENV and flags (later wins), decodes strictly and
// validates. It also returns the sorted names of ANY_MESSAGES_* ENV variables that were
// ignored because they are not config keys (never their values); the caller reports them.
func Load(opts Options) (*Config, []string, error) {
	k := koanf.New(".")
	defaults, err := structs.Provider(Default(), "koanf").Read()
	if err != nil {
		return nil, nil, err
	}
	expandAll(defaults)
	if err := k.Load(confmap.Provider(defaults, "."), nil); err != nil {
		return nil, nil, err
	}
	warn := opts.Warn
	if warn == nil {
		warn = func(string) {}
	}
	layers, sources, err := readLayers(opts, warn)
	if err != nil {
		return nil, nil, err
	}
	files := make([]string, len(layers))
	for i, l := range layers {
		files[i] = l.path
		if opts.OnFile != nil {
			opts.OnFile(l.path)
		}
	}
	if err := k.Load(confmap.Provider(mergeLayers(layers), "."), nil); err != nil {
		return nil, nil, err
	}
	env, ignored := envOverrides(os.Environ(), sources)
	if err := k.Load(confmap.Provider(env, "."), nil); err != nil {
		return nil, nil, err
	}
	flags := map[string]any{}
	for name, v := range opts.Flags {
		if key, ok := FlagKeys[name]; ok {
			flags[key] = v
		}
	}
	if err := k.Load(confmap.Provider(flags, "."), nil); err != nil {
		return nil, nil, err
	}

	var cfg Config
	var md mapstructure.Metadata
	err = k.UnmarshalWithConf("", &cfg, koanf.UnmarshalConf{
		Tag: "koanf",
		DecoderConfig: &mapstructure.DecoderConfig{
			Result:     &cfg,
			TagName:    "koanf",
			Metadata:   &md,
			DecodeHook: mapstructure.ComposeDecodeHookFunc(agentTenantsHook, mapstructure.StringToSliceHookFunc(","), mapstructure.StringToTimeDurationHookFunc()),
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("decode config%s: %w: %w", filesNote(files), ErrInvalid, err)
	}
	if len(md.Unused) > 0 {
		unused := slices.Sorted(slices.Values(md.Unused))
		return nil, nil, fmt.Errorf("decode config%s: %w: unknown config key(s): %s", filesNote(files), ErrInvalid, strings.Join(unused, ", "))
	}
	if cfg.Database.Driver == "sqlite" && cfg.Database.URL == "" {
		cfg.Database.URL = migrations.FileURI(filepath.Join(cfg.DataDir, "any-messages.db"))
	}
	if err := cfg.Validate(); err != nil {
		return nil, nil, err
	}
	return &cfg, ignored, nil
}

// UserDir is the per-user config directory on every OS: an absolute
// XDG_CONFIG_HOME when set (os.UserConfigDir honours it on Linux only), else
// os.UserConfigDir. The config file and the login token cache both live under it.
func UserDir() (string, error) {
	if d := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(d) {
		return d, nil
	}
	return os.UserConfigDir()
}

// envOverrides turns ANY_MESSAGES_A__B=v into a.b=v. Only names with a "__" nesting
// separator are config keys. Other ANY_MESSAGES_* names are not keys when they are
// ANY_MESSAGES_CONFIG, ANY_MESSAGES_DIR, ANY_MESSAGES_TENANT,
// ANY_MESSAGES_TEST_POSTGRES_URL or a ${VAR} source in the config file;
// the rest are returned as ignored (sorted), so typos can be reported.
func envOverrides(environ []string, sources map[string]bool) (map[string]any, []string) {
	out := map[string]any{}
	var ignored []string
	for _, kv := range environ {
		name, val, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(name, envPrefix) {
			continue
		}
		if !strings.Contains(name, "__") {
			if name != envPath && name != DirEnv && name != TenantEnv && name != envTestPostgres && !sources[name] {
				ignored = append(ignored, name)
			}
			continue
		}
		key := strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(name, envPrefix)), "__", ".")
		out[key] = val
	}
	slices.Sort(ignored)
	return out, ignored
}

// varOpen opens a ${VAR} reference.
const varOpen = "${"

var varRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

// expand replaces ${VAR} and ${VAR:-default}; the default applies when VAR is unset or empty.
func expand(s string) string {
	return varRe.ReplaceAllStringFunc(s, func(m string) string {
		name, def, _ := strings.Cut(m[len(varOpen):len(m)-1], ":-")
		if v := os.Getenv(name); v != "" {
			return v
		}
		return def
	})
}

// expandAll expands strings in place inside maps and slices; it returns the
// expanded value, which differs from v only when v is a string.
func expandAll(v any) any {
	switch t := v.(type) {
	case string:
		return expand(t)
	case map[string]any:
		for k, e := range t {
			t[k] = expandAll(e)
		}
	case []any:
		for i, e := range t {
			t[i] = expandAll(e)
		}
	}
	return v
}

// filesNote names the merged files for an error message, or "" when none.
func filesNote(files []string) string {
	if len(files) == 0 {
		return ""
	}
	return " (merged files: " + strings.Join(files, ", ") + ")"
}
