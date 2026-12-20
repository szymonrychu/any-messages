package config

import (
	"net/url"
	"strings"

	"gopkg.in/yaml.v3"
)

const redacted = "***"

// Redacted returns a copy with secret values masked; the original is not modified.
func (c Config) Redacted() Redacted {
	out := c
	mask := func(s *string) {
		if *s != "" {
			*s = redacted
		}
	}
	mask(&out.Remote.Token)
	mask(&out.RAG.Token)
	mask(&out.RAG.ClientSecret)
	out.RAG.URL = redactURL(c.RAG.URL)
	out.RAG.TokenURL = redactURL(c.RAG.TokenURL)
	out.Database.URL = redactURL(c.Database.URL)
	out.Remote.URL = redactURL(c.Remote.URL)
	return Redacted{cfg: out}
}

// redactURL rebuilds its output from a whitelist: only the scheme and the host are
// copied; userinfo, path, query and fragment become fixed placeholders. Anything
// that does not parse as scheme://host (keyword DSNs, opaque URLs, scheme-less
// values) is fully masked, so no input shape can leak a secret.
func redactURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return redacted
	}
	var b strings.Builder
	b.WriteString(u.Scheme + "://")
	if u.User != nil {
		b.WriteString(redacted + "@")
	}
	b.WriteString(u.Host)
	switch u.Path {
	case "":
	case "/":
		b.WriteString("/")
	default:
		b.WriteString("/" + redacted)
	}
	if u.RawQuery != "" || u.ForceQuery {
		b.WriteString("?" + redacted)
	}
	// url.Parse leaves Fragment empty for a bare trailing "#", so look at the raw text.
	if strings.Contains(raw, "#") {
		b.WriteString("#" + redacted)
	}
	return b.String()
}

// Redacted is a secret-free view of a Config.
type Redacted struct{ cfg Config }

// String renders the redacted configuration as YAML.
func (r Redacted) String() string {
	b, err := yaml.Marshal(r.cfg)
	if err != nil {
		return err.Error()
	}
	return string(b)
}
