package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/szymonrychu/any-messages/internal/auth/authtest"
	"github.com/szymonrychu/any-messages/internal/cli"
)

// startServe runs the real serve command with the extra config yaml and
// returns its base URL; the command stops when the test ends.
func startServe(t *testing.T, yaml string, args ...string) string {
	t.Helper()
	s := newSession(t, yaml)
	cfg := filepath.Join(t.TempDir(), "cfg.yaml")
	if err := os.WriteFile(cfg, []byte(s.yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	listening := make(chan net.Addr, 1)
	root := cli.NewRootCmd(cli.WithOnListen(func(a net.Addr) { listening <- a }))
	var logs bytes.Buffer
	root.SetErr(&logs)
	root.SetArgs(append([]string{"--config", cfg, "serve", "--listen", "127.0.0.1:0"}, args...))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	t.Cleanup(func() { cancel() })
	select {
	case a := <-listening:
		return "http://127.0.0.1:" + strconv.Itoa(a.(*net.TCPAddr).Port)
	case err := <-done:
		t.Fatalf("serve returned %v before listening: %s", err, logs.String())
	case <-time.After(30 * time.Second):
		t.Fatalf("serve never listened: %s", logs.String())
	}
	return ""
}

func get(t *testing.T, url, token string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func initializeMCP(t *testing.T, url, token string) int {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	req, _ := http.NewRequest("POST", url+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestServeAPIAndMCPRoles(t *testing.T) {
	base := startServe(t, "server: {roles: [api, mcp]}\n")
	if code, _ := get(t, base+"/readyz", ""); code != 200 {
		t.Fatalf("readyz %d", code)
	}
	if code, body := get(t, base+"/api/v1/whoami", ""); code != 200 || strings.TrimSpace(body) == "" {
		t.Fatalf("whoami %d %q", code, body)
	}
	if code := initializeMCP(t, base, ""); code != 200 {
		t.Fatalf("mcp initialize %d", code)
	}
}

func TestServeRefusesOpenBindWithoutAuth(t *testing.T) {
	s := newSession(t, "server: {roles: [api]}\n")
	if _, err := s.run("serve", "--listen", "0.0.0.0:0"); cli.ExitCode(err) != cli.ExitConfig {
		t.Fatalf("exit %d (%v), want 78", cli.ExitCode(err), err)
	}
}

func TestServeRefusesUnavailableRoles(t *testing.T) {
	s := newSession(t, "server: {roles: [api, worker]}\n")
	if _, err := s.run("serve"); cli.ExitCode(err) != cli.ExitConfig {
		t.Fatalf("exit %d (%v), want 78", cli.ExitCode(err), err)
	}
}

func TestServeWithOIDCRequiresToken(t *testing.T) {
	iss := authtest.New(t)
	base := startServe(t, "server: {roles: [api, mcp], public_url: 'https://messages.example.com'}\n"+
		"auth:\n  oidc: {issuer: '"+iss.URL+"', audience: "+authtest.Audience+"}\naccess: {readers: [readers]}\n")
	if code, _ := get(t, base+"/api/v1/whoami", ""); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d, want 401", code)
	}
	tok := iss.Token(t, map[string]any{"groups": []string{"readers"}})
	if code, body := get(t, base+"/api/v1/whoami", tok); code != 200 {
		t.Fatalf("token: %d %s, want 200", code, body)
	}
	if code := initializeMCP(t, base, ""); code != http.StatusUnauthorized {
		t.Fatalf("mcp no token: %d, want 401", code)
	}
}

// Stdout of the stdio server carries only JSON-RPC, whatever else is written
// to os.Stdout while it runs.
func TestStdioMCPWritesOnlyJSONRPC(t *testing.T) {
	s := newSession(t, "")
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	// Windows cannot remove an open file, so close it before TempDir cleanup.
	t.Cleanup(func() { _ = out.Close() })
	realStdout := os.Stdout
	os.Stdout = out
	t.Cleanup(func() { os.Stdout = realStdout })
	cfg := filepath.Join(t.TempDir(), "cfg.yaml")
	if err := os.WriteFile(cfg, []byte(s.yaml+"log: {level: debug}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := cli.NewRootCmd()
	root.SetOut(out)
	root.SetErr(&bytes.Buffer{})
	root.SetIn(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"))
	root.SetArgs([]string{"--config", cfg, "mcp"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if os.Stdout != out {
		t.Fatal("os.Stdout not restored")
	}
	b, _ := os.ReadFile(out.Name())
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) < 2 {
		t.Fatalf("stdout %q, want initialize and tools/list responses", b)
	}
	for _, l := range lines {
		var m struct {
			JSONRPC string `json:"jsonrpc"`
		}
		if json.Unmarshal([]byte(l), &m) != nil || m.JSONRPC != "2.0" {
			t.Fatalf("non JSON-RPC stdout line %q", l)
		}
	}
}
