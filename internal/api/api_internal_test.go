package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/szymonrychu/any-messages/internal/messages"
)

func serverWith(t *testing.T, pattern string, code int, c call) *httptest.Server {
	t.Helper()
	s := New(Options{Auth: Local(messages.Principal{Subject: "me"})})
	s.handle(pattern, code, c)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func send(t *testing.T, method, url, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestBodyOverTheLimitIs413(t *testing.T) {
	ts := serverWith(t, "POST /echo", http.StatusOK, func(_ messages.Principal, r *http.Request) (any, error) {
		_, err := io.ReadAll(r.Body)
		return nil, err
	})
	if code, _ := send(t, "POST", ts.URL+"/echo", strings.Repeat("x", MaxBody+1)); code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body = %d, want 413", code)
	}
	if code, _ := send(t, "POST", ts.URL+"/echo", "small"); code != http.StatusNoContent {
		t.Errorf("small body with a nil result = %d, want 204", code)
	}
}

func TestResultIsWrittenAsJSONWithTheRouteStatus(t *testing.T) {
	ts := serverWith(t, "POST /make", http.StatusCreated, func(messages.Principal, *http.Request) (any, error) {
		return map[string]string{"a": "b"}, nil
	})
	if code, body := send(t, "POST", ts.URL+"/make", ""); code != http.StatusCreated || strings.TrimSpace(body) != `{"a":"b"}` {
		t.Errorf("= %d %s", code, body)
	}
}
