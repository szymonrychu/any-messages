// Package mcpserver exposes messages.Service as MCP tools on the official go-sdk,
// over stdio and stateless streamable HTTP. Every call runs through the
// Service with the caller's principal; this package never decides authorization.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/version"
)

// DefaultMaxBody bounds one HTTP request body when Options.MaxBody is zero.
const DefaultMaxBody = 8 << 20

// Options tune the server.
type Options struct {
	// MaxBody bounds one HTTP request body (DefaultMaxBody when zero).
	MaxBody int64
}

// PrincipalFunc returns the principal of a tool call: fixed for stdio, the
// authenticated request's for HTTP.
type PrincipalFunc func(ctx context.Context) (messages.Principal, error)

// Fixed always returns p.
func Fixed(p messages.Principal) PrincipalFunc {
	return func(context.Context) (messages.Principal, error) { return p, nil }
}

type tools struct {
	svc       messages.Service
	principal PrincipalFunc
	log       *slog.Logger
}

// toolSets register the tools of the server; each calls add.
var toolSets []func(s *mcp.Server, t tools)

// gettingTools are the tools a caller below writer sees in tools/list.
var gettingTools []string

// schemas is shared by every server object, so each type's schema is built once.
var schemas = mcp.NewSchemaCache()

// New builds the server object of one caller: the tools over svc. A caller
// below writer is not shown the editing tools (the engine refuses them too).
// principal resolves the caller of each call; log gets one line per call,
// never tool arguments.
func New(ctx context.Context, svc messages.Service, principal PrincipalFunc, log *slog.Logger) *mcp.Server {
	if log == nil {
		log = slog.Default()
	}
	writer := false
	if p, err := principal(ctx); err == nil {
		writer = mayEdit(ctx, svc, p, log)
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "any-messages", Version: version.Version},
		&mcp.ServerOptions{Logger: log, SchemaCache: schemas})
	t := tools{svc: svc, principal: principal, log: log}
	for _, register := range toolSets {
		register(s, t)
	}
	if !writer {
		s.AddReceivingMiddleware(onlyGetting)
	}
	return s
}

// logErr logs err at Error, or at Debug when the request was cancelled.
func logErr(ctx context.Context, log *slog.Logger, msg string, err error, args ...any) {
	level := slog.LevelError
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		level = slog.LevelDebug
	}
	log.Log(ctx, level, msg, append(args, "error", err)...)
}

// mayEdit reports whether the caller may edit. A role that cannot be read (a
// remote with a dead login) hides nothing: the server object of `mcp` outlives
// the login, and the service refuses a call that is not allowed.
func mayEdit(ctx context.Context, svc messages.Service, p messages.Principal, log *slog.Logger) bool {
	roles, err := svc.Roles(ctx, p)
	if err != nil {
		logErr(ctx, log, "roles unreadable", err)
		return true
	}
	return slices.Contains(roles, messages.RoleMember) || slices.Contains(roles, messages.RoleAdmin)
}

// onlyGetting leaves the editing tools out of tools/list. A call by name still
// reaches the service, which refuses it with its own text.
func onlyGetting(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		if lt, ok := res.(*mcp.ListToolsResult); ok && err == nil {
			lt.Tools = slices.DeleteFunc(lt.Tools, func(t *mcp.Tool) bool { return !slices.Contains(gettingTools, t.Name) })
		}
		return res, err
	}
}

// checked is implemented by tool inputs with numbers that must not be negative.
type checked interface{ check() error }

// MaxResult is the most one result may take on the wire: the SDK sends it
// twice (as text and as structured content), and the login proxy in front of
// the service cuts a response at 1 MiB.
const MaxResult = 960 << 10

// sized is implemented by results that can be large; what names the thing in
// the refusal text.
type sized interface{ what() string }

// tooLarge refuses a result whose two encoded copies pass MaxResult. Text is
// never cut.
func tooLarge(out any) error {
	s, ok := out.(sized)
	if !ok {
		return nil
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	if n := 2 * len(b); n > MaxResult {
		return messages.Refused(messages.ErrInvalid, fmt.Sprintf("%s is too large to send over MCP (%d bytes)", s.what(), n))
	}
	return nil
}

// add registers f as a tool; it resolves the principal, writes the call's one
// log line and turns an error into a tool error whose text is fixed unless the
// error is one of the typed errors written for the caller.
func add[In, Out any](s *mcp.Server, t tools, tool *mcp.Tool, f func(context.Context, messages.Principal, In) (Out, error)) {
	if tool.InputSchema == nil {
		tool.InputSchema = schemaFor[In]()
	}
	if tool.OutputSchema == nil && reflect.TypeFor[Out]() != reflect.TypeFor[any]() {
		tool.OutputSchema = schemaFor[Out]()
	}
	mcp.AddTool(s, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var out Out
		p, err := t.principal(ctx)
		if err == nil {
			if c, ok := any(in).(checked); ok {
				err = c.check()
			}
		}
		if err == nil {
			out, err = f(ctx, p, in)
		}
		if err == nil {
			err = tooLarge(out)
		}
		msg, result := t.public(err)
		t.log.Info("tool call", "tool", tool.Name, "tenant", string(p.TenantID), "by", p.By(), "agent", p.Agent, "result", result)
		if err != nil {
			if result == "internal" {
				logErr(ctx, t.log, "tool call failed", err, "tool", tool.Name)
			}
			return nil, out, errors.New(msg)
		}
		return nil, out, nil
	})
}

// public is the text the caller sees for err and the category logged for it.
// Only the typed errors written for the caller show their own text, never the
// text of a wrapper around them: anything else may wrap store or driver text.
func (t tools) public(err error) (msg, result string) {
	if err == nil {
		return "", "ok"
	}
	var (
		refusal *messages.Refusal
		subject *messages.SubjectError
	)
	switch {
	case errors.Is(err, messages.ErrUnauthenticated):
		return "unauthenticated", "unauthenticated"
	case errors.As(err, &refusal) && refusal.Kind != nil:
		return refusal.Text, kindName(refusal.Kind)
	case errors.As(err, &subject) && (errors.Is(subject, messages.ErrNotFound) || errors.Is(subject, messages.ErrExists)):
		return subject.Error(), kindName(subject.Err)
	}
	for _, m := range []struct {
		target error
		msg    string
		name   string
	}{
		{messages.ErrForbidden, "forbidden", "forbidden"},
		{messages.ErrNotFound, "not found", "not_found"},
		{messages.ErrExists, "already exists", "exists"},
		{messages.ErrInvalid, "invalid input", "invalid"},
		{messages.ErrConflict, "conflict", "conflict"},
		{messages.ErrNotImplemented, "not implemented", "not_implemented"},
	} {
		if errors.Is(err, m.target) {
			return m.msg, m.name
		}
	}
	return "internal error", "internal"
}

func kindName(kind error) string {
	switch {
	case errors.Is(kind, messages.ErrForbidden):
		return "forbidden"
	case errors.Is(kind, messages.ErrNotFound):
		return "not_found"
	case errors.Is(kind, messages.ErrExists):
		return "exists"
	case errors.Is(kind, messages.ErrConflict):
		return "conflict"
	case errors.Is(kind, messages.ErrUnavailable):
		return "unavailable"
	}
	return "invalid"
}

// schemaFor infers the schema of T; the types are fixed at build time, so a
// failure is a programming error.
func schemaFor[T any]() *jsonschema.Schema {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		panic(fmt.Sprintf("schema for %s: %v", reflect.TypeFor[T](), err))
	}
	return s
}

// Handler serves the tools over stateless streamable HTTP: no session state,
// so any replica answers any request. The server object is built per request
// for the caller's tenant and role. The caller authenticates the request
// before it reaches the handler.
func Handler(svc messages.Service, principal PrincipalFunc, log *slog.Logger, opts Options) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	maxBody := opts.MaxBody
	if maxBody <= 0 {
		maxBody = DefaultMaxBody
	}
	return mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return New(r.Context(), svc, principal, log)
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, Logger: log, MaxRequestBodyBytes: maxBody})
}
