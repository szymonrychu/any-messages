package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// heartbeat is how long the stream stays silent before it writes a comment
// line, so proxies and clients see a live connection.
const heartbeat = 15 * time.Second

// stream serves /api/v1/stream: Server-Sent Events, one event "message" per
// new message matching the filters of filterOf, its id the message cursor.
// It resumes after Last-Event-ID, else after since, else from now. The
// response starts with the first event or heartbeat, so a refused filter is
// answered with its error status.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	p, err := s.o.Auth(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	if id := r.Header.Get("Last-Event-ID"); id != "" {
		q.Set("since", id)
	}
	f, err := filterOf(q)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f.Before, f.Limit = 0, 0
	rc := http.NewResponseController(w)
	started := false
	for {
		page, err := s.o.Service.MessageWait(r.Context(), p, f, heartbeat)
		if r.Context().Err() != nil {
			return
		}
		if err != nil {
			if !started {
				s.fail(w, r, err)
			} else {
				s.o.Log.Info("stream ended", "error", err)
			}
			return
		}
		if !started {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			started = true
		}
		if len(page.Items) == 0 {
			_, err = fmt.Fprint(w, ": heartbeat\n\n")
		}
		for _, m := range page.Items {
			b, merr := json.Marshal(m)
			if merr != nil {
				err = merr
				break
			}
			if _, err = fmt.Fprintf(w, "id: %s\nevent: message\ndata: %s\n\n", m.Cursor, b); err != nil {
				break
			}
		}
		if err == nil {
			err = rc.Flush()
		}
		if err != nil {
			return
		}
		f.After = page.NextCursor
	}
}
