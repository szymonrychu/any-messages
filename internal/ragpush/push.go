// Package ragpush mirrors archived channels into any-rag: on a
// channel_archived event it renders the whole conversation of that channel and
// uploads it, never pruning.
package ragpush

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"

	"github.com/szymonrychu/any-messages/internal/config"
	"github.com/szymonrychu/any-messages/internal/messages"
	"github.com/szymonrychu/any-messages/internal/store"
)

const httpTimeout = 30 * time.Second

// HTTPClient is the client for any-rag requests: with a client secret it
// fetches a client credentials token, sends it as the bearer token, fetches a
// new one before expires_in runs out and once more when any-rag answers 401
// (contract rule 18); otherwise it is a plain client (the static token is set
// by Pusher).
func HTTPClient(ctx context.Context, c config.RAG) *http.Client {
	plain := &http.Client{Timeout: httpTimeout}
	if c.ClientSecret == "" {
		return plain
	}
	cc := &clientcredentials.Config{ClientID: c.ClientID, ClientSecret: c.ClientSecret, TokenURL: c.TokenURL}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, plain)
	t := &tokenTransport{cfg: cc, ctx: ctx, base: plain.Transport}
	t.src = t.fresh()
	return &http.Client{Transport: t, Timeout: httpTimeout}
}

// tokenTransport sends a client credentials token. oauth2 reuses a token until
// shortly before its expires_in; on a 401 (a token the issuer no longer
// accepts, say a revoked one) it fetches a new token and repeats the request
// once, when the body can be replayed.
type tokenTransport struct {
	cfg  *clientcredentials.Config
	ctx  context.Context //nolint:containedctx // the token requests outlive any one request
	base http.RoundTripper
	mu   sync.Mutex
	src  oauth2.TokenSource
}

func (t *tokenTransport) fresh() oauth2.TokenSource {
	return oauth2.ReuseTokenSource(nil, t.cfg.TokenSource(t.ctx))
}

func (t *tokenTransport) current() oauth2.TokenSource {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.src
}

// renew drops src unless another request has already replaced it.
func (t *tokenTransport) renew(src oauth2.TokenSource) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.src == src {
		t.src = t.fresh()
	}
}

func (t *tokenTransport) send(req *http.Request, src oauth2.TokenSource) (*http.Response, error) {
	tok, err := src.Token()
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close() // the RoundTripper contract: always close the body
		}
		return nil, err
	}
	return (&oauth2.Transport{Source: oauth2.StaticTokenSource(tok), Base: t.base}).RoundTrip(req)
}

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	src := t.current()
	resp, err := t.send(req, src)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || (req.Body != nil && req.GetBody == nil) {
		return resp, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	_ = resp.Body.Close()
	t.renew(src)
	again := req.Clone(req.Context())
	if req.Body != nil {
		if again.Body, err = req.GetBody(); err != nil {
			return nil, err
		}
	}
	return t.send(again, t.current())
}

const pageSize = 500

// Source is the trusted event feed, cursor store and conversation reader;
// *engine.Engine implements it.
type Source interface {
	RAGCursor(ctx context.Context, t messages.TenantID) (int64, error)
	SetRAGCursor(ctx context.Context, t messages.TenantID, seq int64) error
	PendingEvents(ctx context.Context, t messages.TenantID, after int64, limit int) ([]store.Event, error)
	Conversation(ctx context.Context, t messages.TenantID, id messages.ChannelID, name string) (messages.Channel, []messages.Message, error)
}

// Pusher uploads the channels archived since the tenant cursor to any-rag.
type Pusher struct {
	Src                    Source
	HTTP                   *http.Client
	URL, Token, Collection string
	Log                    *slog.Logger
}

// Report summarises one pass.
type Report struct {
	Channels, Files int
	Cursor          int64
}

// Push runs one pass for tenant t. Only channel_archived events act; the
// cursor moves past every event of a page once the page is handled.
func (p *Pusher) Push(ctx context.Context, t messages.TenantID) (Report, error) {
	cursor, err := p.Src.RAGCursor(ctx, t)
	rep := Report{Cursor: cursor}
	for err == nil {
		var evs []store.Event
		if evs, err = p.Src.PendingEvents(ctx, t, rep.Cursor, pageSize); err != nil || len(evs) == 0 {
			break
		}
		for _, e := range evs {
			if e.Kind != store.EventChannelArchived {
				continue
			}
			var n int
			if n, err = p.pushChannel(ctx, t, e); err != nil {
				return rep, fmt.Errorf("push channel %s: %w", e.ChannelID, err)
			}
			if n > 0 {
				rep.Channels++
				rep.Files += n
			}
		}
		rep.Cursor = evs[len(evs)-1].Seq
		err = p.Src.SetRAGCursor(ctx, t, rep.Cursor)
	}
	return rep, err
}

func (p *Pusher) pushChannel(ctx context.Context, t messages.TenantID, e store.Event) (int, error) {
	c, msgs, err := p.Src.Conversation(ctx, t, e.ChannelID, e.ChannelName)
	if err != nil {
		return 0, err
	}
	files := Render(Input{Tenant: t, Channel: c, Messages: msgs})
	if len(files) == 0 {
		return 0, nil
	}
	return len(files), p.upload(ctx, t, files)
}

// upload sends the files in one multipart request; each file part is followed
// by its meta fields, as any-rag expects.
func (p *Pusher) upload(ctx context.Context, t messages.TenantID, files []File) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files {
		w, err := mw.CreateFormFile("file", f.Path)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, f.Body); err != nil {
			return err
		}
		for _, k := range slices.Sorted(maps.Keys(f.Meta)) {
			if err := mw.WriteField("meta", k+"="+f.Meta[k]); err != nil {
				return err
			}
		}
	}
	if err := mw.Close(); err != nil {
		return err
	}
	u := strings.TrimRight(p.URL, "/") + "/api/v1/collections/" + url.PathEscape(p.Collection) + "/documents"
	_, err := p.request(ctx, t, http.MethodPost, u, &buf, mw.FormDataContentType(), "upload", 0)
	return err
}

// request sends one authenticated any-rag request and returns the body of a
// 2xx answer; a status equal to tolerate (when not 0) counts as done.
func (p *Pusher) request(ctx context.Context, t messages.TenantID, method, u string, body *bytes.Buffer, contentType, what string, tolerate int) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		rd = body
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if p.Token != "" {
		req.Header.Set("Authorization", "Bearer "+p.Token)
	}
	req.Header.Set("X-Any-Rag-Tenant", string(t))
	client := p.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("any-rag %s: %w", what, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == tolerate {
		return nil, nil
	}
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("any-rag %s: status %d: %s", what, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return io.ReadAll(resp.Body)
}

// Run pushes for every tenant, then again after every, until ctx ends. A
// failed pass is logged and retried at the next tick.
func (p *Pusher) Run(ctx context.Context, tenants func() []messages.TenantID, every time.Duration) error {
	log := p.Log
	if log == nil {
		log = slog.Default()
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		for _, t := range tenants() {
			if rep, err := p.Push(ctx, t); err != nil && ctx.Err() == nil {
				log.Warn("rag push failed", "tenant", t, "err", err)
			} else if rep.Files > 0 {
				log.Info("rag push", "tenant", t, "channels", rep.Channels, "files", rep.Files, "cursor", rep.Cursor)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}
