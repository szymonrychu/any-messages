package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/messages/messagestest"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type probeIn struct {
	Echo string `json:"echo"`
}

type probeOut struct {
	Echo    string `json:"echo"`
	Subject string `json:"subject"`
}

// withProbe registers one tool, "probe", for the test. Its function runs with
// the caller's principal; the tool set is restored afterwards.
func withProbe(t *testing.T, f func(p messages.Principal, in probeIn) (probeOut, error)) {
	t.Helper()
	old := toolSets
	toolSets = append(slices.Clone(old), func(s *mcp.Server, tt tools) {
		add(s, tt, &mcp.Tool{Name: "probe", Description: "test tool"}, func(_ context.Context, p messages.Principal, in probeIn) (probeOut, error) {
			return f(p, in)
		})
	})
	t.Cleanup(func() { toolSets = old })
}

// writerSvc is a Fake whose caller is a writer.
func writerSvc() *messagestest.Fake {
	return &messagestest.Fake{
		RolesFunc: func(context.Context, messages.Principal) ([]messages.Role, error) {
			return []messages.Role{messages.RoleRead, messages.RoleMember}, nil
		},
	}
}

func connect(t *testing.T, principal PrincipalFunc) *mcp.ClientSession {
	t.Helper()
	return connectTo(t, writerSvc(), principal)
}

func connectTo(t *testing.T, svc messages.Service, principal PrincipalFunc) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	srv := New(ctx, svc, principal, quiet)
	ct, st := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callProbe(t *testing.T, cs *mcp.ClientSession) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "probe", Arguments: map[string]any{"echo": "hi"}})
	if err != nil {
		t.Fatalf("protocol error, want a tool result: %v", err)
	}
	return res
}

func TestToolRunsAsThePrincipalOfTheCall(t *testing.T) {
	withProbe(t, func(p messages.Principal, in probeIn) (probeOut, error) {
		return probeOut{Echo: in.Echo, Subject: p.Subject}, nil
	})
	cs := connect(t, Fixed(messages.Principal{Subject: "alice"}))
	res := callProbe(t, cs)
	if res.IsError {
		t.Fatalf("tool error: %v", res.Content)
	}
	out, _ := res.StructuredContent.(map[string]any)
	if out["subject"] != "alice" || out["echo"] != "hi" {
		t.Errorf("output = %v", res.StructuredContent)
	}
}

func TestMissingPrincipalIsUnauthenticated(t *testing.T) {
	withProbe(t, func(messages.Principal, probeIn) (probeOut, error) { return probeOut{}, errors.New("must not run") })
	deny := func(context.Context) (messages.Principal, error) {
		return messages.Principal{}, messages.ErrUnauthenticated
	}
	res := callProbe(t, connect(t, deny))
	if !res.IsError || res.Content[0].(*mcp.TextContent).Text != "unauthenticated" {
		t.Errorf("result = %+v", res)
	}
}

func TestToolErrorsArePublicMessages(t *testing.T) {
	const secret = "pq: relation channels at 10.0.0.7"
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"not found", fmt.Errorf("%w: channel x in tenant t1 (%s)", messages.ErrNotFound, secret), "not found"},
		{"not found names the subject", messages.NotFound("channel x"), "not found: channel x"},
		{"exists names the subject", messages.Exists("channel x"), "already exists: channel x"},
		{"forbidden", fmt.Errorf("%w: group %s", messages.ErrForbidden, secret), "forbidden"},
		{"unauthenticated", &messages.Unauthenticated{Reason: secret}, "unauthenticated"},
		{"conflict is fixed", fmt.Errorf("%w: %s", messages.ErrConflict, secret), "conflict"},
		{"invalid is fixed", fmt.Errorf("%w: %s", messages.ErrInvalid, secret), "invalid input"},
		{"not implemented", messages.ErrNotImplemented, "not implemented"},
		{"internal", errors.New(secret), "internal error"},
		{"wrapped driver error", fmt.Errorf("save card: %w", errors.New(secret)), "internal error"},
		{"refusal shows its text", messages.Refused(messages.ErrConflict, `a channel named "release" already exists`), `a channel named "release" already exists`},
		{"wrapped refusal shows only its text", fmt.Errorf("%s: %w", secret, messages.Refused(messages.ErrForbidden, "this login may read channels, not change them")), "this login may read channels, not change them"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withProbe(t, func(messages.Principal, probeIn) (probeOut, error) { return probeOut{}, c.err })
			res := callProbe(t, connect(t, Fixed(messages.Principal{})))
			if !res.IsError || len(res.Content) == 0 {
				t.Fatalf("result = %+v, want a tool error", res)
			}
			text := res.Content[0].(*mcp.TextContent).Text
			if text != c.want {
				t.Errorf("message = %q, want %q", text, c.want)
			}
			if strings.Contains(text, "10.0.0.7") || strings.Contains(text, "tenant") {
				t.Errorf("message leaks internals: %q", text)
			}
		})
	}
}

// TestInternalErrorsStayInternal: a driver error wrapped by the engine never
// reaches the agent, and is logged.
func TestInternalErrorsStayInternal(t *testing.T) {
	const secret = "pq: duplicate key value violates constraint cards_pkey at 10.0.0.7"
	withProbe(t, func(messages.Principal, probeIn) (probeOut, error) {
		return probeOut{}, fmt.Errorf("update row 41: %w", errors.New(secret))
	})
	var buf bytes.Buffer
	srv := New(context.Background(), writerSvc(), Fixed(messages.Principal{}), slog.New(slog.NewTextHandler(&buf, nil)))
	res := callTool(t, srv, "probe", map[string]any{"echo": "x"})
	if !res.IsError || res.Content[0].(*mcp.TextContent).Text != "internal error" {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(buf.String(), "10.0.0.7") {
		t.Errorf("the driver error was not logged: %s", buf.String())
	}
}

func callTool(t *testing.T, srv *mcp.Server, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	ct, st := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("protocol error: %v", err)
	}
	return res
}

func TestHandlerAnswersStatelessJSON(t *testing.T) {
	withProbe(t, func(p messages.Principal, in probeIn) (probeOut, error) { return probeOut{Echo: in.Echo}, nil })
	ts := httptest.NewServer(Handler(writerSvc(), Fixed(messages.Principal{}), quiet, Options{}))
	t.Cleanup(ts.Close)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	req, err := http.NewRequest("POST", ts.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || !strings.Contains(string(b), `"probe"`) {
		t.Errorf("= %d %s %s", resp.StatusCode, resp.Header.Get("Content-Type"), b)
	}
}

// newEngine opens an engine on a temp SQLite file with groups r, m and adm
// holding reader, member and admin.
func newEngine(t *testing.T) *engine.Engine {
	t.Helper()
	cfg := config.Default()
	cfg.Database = config.Database{Driver: "sqlite", URL: "file:" + filepath.Join(t.TempDir(), "messages.db")}
	cfg.Access = config.Access{Readers: []string{"r"}, Members: []string{"m"}, Admins: []string{"adm"}}
	e, err := engine.New(t.Context(), &cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e
}

func as(groups ...string) messages.Principal {
	return messages.Principal{Subject: "u-" + groups[0], TenantID: "a", Groups: groups}
}

func structured[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool error: %v", res.Content[0].(*mcp.TextContent).Text)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAReaderSeesNoPostOrAdminToolAndIsRefusedByName(t *testing.T) {
	e := newEngine(t)
	if _, err := e.ChannelCreate(t.Context(), as("adm"), "build", "", nil); err != nil {
		t.Fatal(err)
	}
	cs := connectTo(t, e, Fixed(as("r")))
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	want := []string{"channel_history", "channel_list", "channel_members", "message_wait", "thread_get", "unread_summary"}
	if !slices.Equal(names, want) {
		t.Fatalf("reader tools = %v, want %v", names, want)
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "channel_archive", Arguments: map[string]any{"name": "build"}})
	if err != nil || !res.IsError || !strings.HasPrefix(res.Content[0].(*mcp.TextContent).Text, "forbidden") {
		t.Fatalf("channel_archive by a reader = %+v %v", res, err)
	}
}

func TestAMemberPostsAndReadsHistoryWithACursor(t *testing.T) {
	e := newEngine(t)
	if _, err := e.ChannelCreate(t.Context(), as("adm"), "build", "", nil); err != nil {
		t.Fatal(err)
	}
	cs := connectTo(t, e, Fixed(as("m")))
	call := func(name string, args map[string]any) *mcp.CallToolResult {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	posted := structured[map[string]any](t, call("message_post", map[string]any{"channel": "build", "body": "green"}))
	page := structured[messages.Page](t, call("channel_history", map[string]any{"channel": "build"}))
	if len(page.Items) != 1 || page.Items[0].Body != "green" || page.Items[0].ID.String() != posted["id"] || page.NextCursor == 0 {
		t.Fatalf("history = %+v after posting %v", page, posted)
	}
	call("message_post", map[string]any{"channel": "build", "body": "deployed"})
	next := structured[messages.Page](t, call("channel_history", map[string]any{"channel": "build", "after": page.NextCursor.String()}))
	if len(next.Items) != 1 || next.Items[0].Body != "deployed" {
		t.Fatalf("history after the cursor = %+v", next)
	}
}

func TestInstructionsStayShortWithFiftyChannels(t *testing.T) {
	var channels []messages.Channel
	for i := range 50 {
		channels = append(channels, messages.Channel{Name: fmt.Sprintf("%02d-%s", i, strings.Repeat("x", 61)), State: messages.StateOpen, Kind: messages.KindChannel})
	}
	svc := &messagestest.Fake{
		RolesFunc: func(context.Context, messages.Principal) ([]messages.Role, error) { return messages.Roles, nil },
		ChannelListFunc: func(context.Context, messages.Principal, bool) ([]messages.Channel, error) {
			return channels, nil
		},
	}
	got := connectTo(t, svc, Fixed(as("adm"))).InitializeResult().Instructions
	if len(got) >= 2048 || !strings.Contains(got, channels[0].Name) || !strings.Contains(got, "role=\"admin\"") || !strings.Contains(got, "channel_create") {
		t.Fatalf("%d characters:\n%s", len(got), got)
	}
}

func TestWaitOnAnEmptyTenantHandsOutTheZeroCursorAndResumesFromTheStart(t *testing.T) {
	e := newEngine(t)
	cs := connectTo(t, e, Fixed(as("m")))
	call := func(args map[string]any) map[string]any {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "message_wait", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return structured[map[string]any](t, res)
	}
	cursor, _ := call(map[string]any{"timeout_s": 1})["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("an empty tenant handed out no cursor")
	}
	if _, err := e.ChannelCreate(t.Context(), as("adm"), "build", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.MessagePost(t.Context(), as("adm"), messages.Post{Channel: "build", Body: "first"}); err != nil {
		t.Fatal(err)
	}
	items, _ := call(map[string]any{"after": cursor, "timeout_s": 1})["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["body"] != "first" {
		t.Fatalf("waiting from %q: %v", cursor, items)
	}
}
