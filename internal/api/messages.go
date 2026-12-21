package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// items is the JSON of every list: {"items": [...]}.
type items[T any] struct {
	Items []T `json:"items"`
}

func list[T any](s []T, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return items[T]{nonNil(s)}, nil
}

// filterOf reads the 6.4 filters shared by history, wait and the stream:
// channel (repeated), sender, mentions_only, thread, since, before and limit.
func filterOf(q url.Values) (f messages.Filter, err error) {
	f.Channels, f.Sender = q["channel"], q.Get("sender")
	if f.MentionsOnly, err = boolOf(q, "mentions_only"); err != nil {
		return f, err
	}
	if v := q.Get("thread"); v != "" {
		if f.Thread, err = messages.ParseMessageID(v); err != nil {
			return f, err
		}
	}
	if f.After, err = messages.ParseCursor(q.Get("since")); err != nil {
		return f, err
	}
	f.AfterSet = q.Get("since") != ""
	if f.Before, err = messages.ParseCursor(q.Get("before")); err != nil {
		return f, err
	}
	f.Limit, err = intOf(q, "limit")
	return f, err
}

func boolOf(q url.Values, key string) (bool, error) {
	v := q.Get(key)
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, messages.Refused(messages.ErrInvalid, fmt.Sprintf("invalid input: %s=%q is not true or false", key, v))
	}
	return b, nil
}

func intOf(q url.Values, key string) (int, error) {
	v := q.Get(key)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, messages.Refused(messages.ErrInvalid, fmt.Sprintf("invalid input: %s=%q is not a non-negative number", key, v))
	}
	return n, nil
}

// messageRoutes serves messages.Service: the same calls as the MCP tools, with
// the same roles, checked by the service.
func (s *Server) messageRoutes() {
	svc := s.o.Service
	const v1 = "/api/v1"
	get := func(pattern string, c call) { s.handle("GET "+v1+pattern, http.StatusOK, c) }
	post := func(pattern string, code int, c call) { s.handle("POST "+v1+pattern, code, c) }
	ok, created := http.StatusOK, http.StatusCreated

	get("/channels", func(p messages.Principal, r *http.Request) (any, error) {
		archived, err := boolOf(r.URL.Query(), "include_archived")
		if err != nil {
			return nil, err
		}
		return list(svc.ChannelList(r.Context(), p, archived))
	})
	post("/channels", created, func(p messages.Principal, r *http.Request) (any, error) {
		var in struct {
			Name        string `json:"name"`
			Topic       string `json:"topic"`
			MembersOnly *bool  `json:"members_only"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return svc.ChannelCreate(r.Context(), p, in.Name, in.Topic, in.MembersOnly)
	})
	s.handle("PATCH "+v1+"/channels/{name}", ok, func(p messages.Principal, r *http.Request) (any, error) {
		var in struct{ Topic string }
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return svc.ChannelSetTopic(r.Context(), p, r.PathValue("name"), in.Topic)
	})
	post("/channels/{name}/archive", ok, func(p messages.Principal, r *http.Request) (any, error) {
		return svc.ChannelArchive(r.Context(), p, r.PathValue("name"))
	})
	post("/channels/{name}/unarchive", ok, func(p messages.Principal, r *http.Request) (any, error) {
		return svc.ChannelUnarchive(r.Context(), p, r.PathValue("name"))
	})
	get("/channels/{name}/messages", func(p messages.Principal, r *http.Request) (any, error) {
		f, err := filterOf(r.URL.Query())
		if err != nil {
			return nil, err
		}
		f.Channels = []string{r.PathValue("name")}
		page, err := svc.ChannelHistory(r.Context(), p, f)
		page.Items = nonNil(page.Items)
		return page, err
	})
	post("/channels/{name}/messages", created, func(p messages.Principal, r *http.Request) (any, error) {
		var in struct {
			Body     string             `json:"body"`
			ReplyTo  messages.MessageID `json:"reply_to"`
			Mentions []string           `json:"mentions"`
			Key      string             `json:"idempotency_key"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return svc.MessagePost(r.Context(), p, messages.Post{Channel: r.PathValue("name"), Body: in.Body, ReplyTo: in.ReplyTo, Mentions: in.Mentions, IdempotencyKey: in.Key})
	})
	get("/channels/{name}/threads/{id}", func(p messages.Principal, r *http.Request) (any, error) {
		id, err := messages.ParseMessageID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		f, err := filterOf(r.URL.Query())
		if err != nil {
			return nil, err
		}
		t, err := svc.ThreadGet(r.Context(), p, r.PathValue("name"), id, f)
		t.Items = nonNil(t.Items)
		return t, err
	})
	get("/channels/{name}/members", func(p messages.Principal, r *http.Request) (any, error) {
		return list(svc.ChannelMembers(r.Context(), p, r.PathValue("name")))
	})
	post("/channels/{name}/members", ok, func(p messages.Principal, r *http.Request) (any, error) {
		var in struct{ Session, Trigger string }
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return svc.ChannelInvite(r.Context(), p, r.PathValue("name"), in.Session, in.Trigger)
	})
	s.handle("DELETE "+v1+"/channels/{name}/members/{member}", ok, func(p messages.Principal, r *http.Request) (any, error) {
		return nil, svc.ChannelRemove(r.Context(), p, r.PathValue("name"), r.PathValue("member"))
	})
	post("/channels/{name}/subscription", ok, func(p messages.Principal, r *http.Request) (any, error) {
		var in struct{ Trigger string }
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return svc.ChannelSubscribe(r.Context(), p, r.PathValue("name"), in.Trigger)
	})
	post("/channels/{name}/mark", ok, func(p messages.Principal, r *http.Request) (any, error) {
		var in struct{ Cursor messages.Cursor }
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return nil, svc.ChannelMark(r.Context(), p, r.PathValue("name"), in.Cursor)
	})
	post("/dms", created, func(p messages.Principal, r *http.Request) (any, error) {
		var in struct{ Member, Body string }
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return svc.DMPost(r.Context(), p, in.Member, in.Body)
	})
	get("/unread", func(p messages.Principal, r *http.Request) (any, error) {
		mentions, err := boolOf(r.URL.Query(), "mentions_only")
		if err != nil {
			return nil, err
		}
		return list(svc.UnreadSummary(r.Context(), p, mentions))
	})
	get("/wait", func(p messages.Principal, r *http.Request) (any, error) {
		f, err := filterOf(r.URL.Query())
		if err != nil {
			return nil, err
		}
		secs, err := intOf(r.URL.Query(), "timeout_s")
		if err != nil {
			return nil, err
		}
		page, err := svc.MessageWait(r.Context(), p, f, time.Duration(secs)*time.Second)
		page.Items = nonNil(page.Items)
		return page, err
	})
	s.mux.HandleFunc("GET "+v1+"/stream", s.stream)
}
