package scope

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	httpTimeout = 10 * time.Second
	maxEntries  = 1024
)

var (
	ErrUnknownSession = errors.New("scope: any-agents does not know the session")
	ErrUnavailable    = errors.New("scope: any-agents cannot be asked")
)

type Source interface {
	Project(ctx context.Context, session string, until time.Time) (string, error)
}

type Client struct {
	URL       string
	TokenFile string
	HTTP      *http.Client
	Now       func() time.Time

	mu    sync.Mutex
	cache map[string]entry
}

type entry struct {
	project string
	until   time.Time
}

func New(baseURL, tokenFile string) *Client {
	return &Client{URL: baseURL, TokenFile: tokenFile, HTTP: &http.Client{Timeout: httpTimeout}, Now: time.Now, cache: map[string]entry{}}
}

func (c *Client) Project(ctx context.Context, session string, until time.Time) (string, error) {
	now := c.Now()
	c.mu.Lock()
	hit, ok := c.cache[session]
	c.mu.Unlock()
	if ok && now.Before(hit.until) {
		return hit.project, nil
	}
	project, err := c.fetch(ctx, session)
	if err != nil {
		return "", err
	}
	if now.Before(until) {
		c.store(session, entry{project, until}, now)
	}
	return project, nil
}

func (c *Client) store(session string, e entry, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) >= maxEntries {
		for k, v := range c.cache {
			if !now.Before(v.until) {
				delete(c.cache, k)
			}
		}
		if len(c.cache) >= maxEntries {
			clear(c.cache)
		}
	}
	c.cache[session] = e
}

func (c *Client) fetch(ctx context.Context, session string) (string, error) {
	token, err := os.ReadFile(c.TokenFile)
	if err != nil {
		return "", fmt.Errorf("%w: read deliver.token_file: %w", ErrUnavailable, err)
	}
	u := strings.TrimRight(c.URL, "/") + "/sessions/" + url.PathEscape(session) + "/scope"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return "", ErrUnknownSession
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}
	var body struct {
		ProjectID string `json:"project_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.ProjectID == "" {
		return "", fmt.Errorf("%w: unreadable scope", ErrUnavailable)
	}
	return body.ProjectID, nil
}
