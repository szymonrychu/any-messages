// Package deliver is the worker that sends new messages into kagent sessions:
// it renders each pending delivery into an envelope and posts it to the
// any-agents deliver operation, POST <url>/sessions/<id>/messages with
// {text, idempotency_key, tenant}, authenticated by the projected ServiceAccount token.
package deliver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/szymonrychu/any-messages/internal/engine"
	"github.com/szymonrychu/any-messages/internal/envelope"
)

// Every is the pause between passes of the serving worker.
const Every = time.Second

const httpTimeout = 30 * time.Second

// Options configure a Worker. HTTP, Log and Now default to a client with a
// timeout, slog.Default and time.Now.
type Options struct {
	Engine    *engine.Engine
	URL       string
	TokenFile string
	HTTP      *http.Client
	Log       *slog.Logger
	Now       func() time.Time
}

// Worker delivers pending messages, one pass at a time.
type Worker struct{ o Options }

// New returns a worker for o.
func New(o Options) *Worker {
	if o.HTTP == nil {
		o.HTTP = &http.Client{Timeout: httpTimeout}
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Worker{o: o}
}

// Pass sends every delivery due now. A failed call is logged and counts as an
// attempt, so it is retried on a later pass until the hourly budget ends.
func (w *Worker) Pass(ctx context.Context) error {
	now := w.o.Now()
	due, err := w.o.Engine.PendingDeliveries(ctx, now)
	if err != nil {
		return err
	}
	for _, d := range due {
		serr := w.send(ctx, d)
		if serr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			w.o.Log.Warn("delivery failed", "tenant", d.Tenant, "channel", d.Channel.Name, "session", d.Session(), "err", serr)
		}
		if err := w.o.Engine.DeliveryAttempted(ctx, d, now, serr == nil); err != nil {
			return err
		}
	}
	return nil
}

func (w *Worker) send(ctx context.Context, d engine.Delivery) error {
	token, err := os.ReadFile(w.o.TokenFile)
	if err != nil {
		return fmt.Errorf("read deliver.token_file: %w", err)
	}
	text := envelope.Render(envelope.Input{Tenant: d.Tenant, Channel: d.Channel, For: d.Member, Messages: d.Messages, Earlier: d.Earlier})
	body, err := json.Marshal(map[string]string{"text": text, "idempotency_key": d.Key(), "tenant": string(d.Tenant)})
	if err != nil {
		return err
	}
	u := strings.TrimRight(w.o.URL, "/") + "/sessions/" + url.PathEscape(d.Session()) + "/messages"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	resp, err := w.o.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("any-agents deliver: status %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// Run passes every interval and on every hint that events committed, until
// ctx ends; a failed pass is logged.
func (w *Worker) Run(ctx context.Context, every time.Duration) error {
	hints, stop := w.o.Engine.Hints(ctx)
	defer stop()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if err := w.Pass(ctx); err != nil && ctx.Err() == nil {
			w.o.Log.Warn("delivery pass failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case <-hints:
		}
	}
}
