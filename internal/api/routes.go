package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// call runs one service call for the authenticated principal and writes its
// result (status code) as JSON; a nil result writes 204.
type call func(p messages.Principal, r *http.Request) (any, error)

// handle registers pattern with the JSON body limit.
func (s *Server) handle(pattern string, code int, c call) { s.handleLimit(pattern, code, MaxBody, c) }

// handleLimit registers pattern: authenticate, bound the body to limit, run c, write the result.
func (s *Server) handleLimit(pattern string, code int, limit int64, c call) {
	s.handleAs(s.o.Auth, pattern, code, limit, c)
}

func (s *Server) handleAs(auth Authenticator, pattern string, code int, limit int64, c call) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		// A web page must not drive the API with the user's loopback or cookie
		// access: refuse cross-origin writes, whatever their body.
		if err := cop.Check(r); err != nil {
			s.fail(w, r, errCrossOrigin)
			return
		}
		p, err := auth(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		v, err := c(p, r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if v == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, code, v)
	})
}

func (s *Server) routes() {
	svc := s.o.Service
	const v1 = "/api/v1"
	get := func(pattern string, c call) { s.handle("GET "+v1+pattern, http.StatusOK, c) }

	if svc != nil {
		get("/whoami", func(p messages.Principal, r *http.Request) (any, error) {
			roles, err := svc.Roles(r.Context(), p)
			if err != nil {
				return nil, err
			}
			return messages.Whoami{Principal: p, Roles: nonNil(roles)}, nil
		})
		s.messageRoutes()
	}

	identify := s.o.Identify
	if identify == nil {
		identify = s.o.Auth
	}
	s.handleAs(identify, "GET "+v1+"/tenants", http.StatusOK, MaxBody, func(p messages.Principal, _ *http.Request) (any, error) {
		granted, def := []messages.TenantID{}, messages.TenantID("")
		switch {
		case s.o.Tenants != nil:
			granted, def = s.o.Tenants(p)
		case p.TenantID != "":
			granted = []messages.TenantID{p.TenantID}
		}
		return struct {
			Tenants []messages.TenantID `json:"tenants"`
			Default messages.TenantID   `json:"default"`
		}{granted, def}, nil
	})
}

// errorBody is the JSON of every failure (C13). Kind is refused, subject,
// exists or empty; Detail carries the typed error.
type errorBody struct {
	Error  string `json:"error"`
	Kind   string `json:"kind"`
	Detail any    `json:"detail,omitempty"`
}

// fail maps err to a status and a JSON error body. The text of an answer is
// shown only when it is authored for the caller: the typed errors
// SubjectError and Refusal (their own text, never that of a wrapper around them). Every other answer
// carries a fixed text, 400 included: errors from the store and drivers wrap ids and SQL text that must
// not reach clients, so the detail is only logged.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.failFor(w, r, err, s.o.Resource)
}

// failFor is fail with a 401 naming the metadata of res.
func (s *Server) failFor(w http.ResponseWriter, r *http.Request, err error, res *ProtectedResource) {
	var (
		tooBig  *http.MaxBytesError
		subject *messages.SubjectError
		refusal *messages.Refusal
		media   unsupportedMedia
	)
	body := errorBody{}
	var code int
	switch {
	case errors.As(err, &tooBig):
		code, body.Error = http.StatusRequestEntityTooLarge, "request body too large"
	case errors.Is(err, messages.ErrUnauthenticated):
		code, body.Error = http.StatusUnauthorized, "unauthenticated"
	case errors.As(err, &media):
		code, body.Error = http.StatusUnsupportedMediaType, media.Error()
	case errors.As(err, &refusal) && refusal.Kind != nil:
		code, body.Error, body.Kind, body.Detail = refusalStatus(refusal.Kind), refusal.Text, "refused", refusal
	case errors.As(err, &subject) && (errors.Is(subject, messages.ErrNotFound) || errors.Is(subject, messages.ErrExists)):
		code, body.Error, body.Kind, body.Detail = http.StatusNotFound, subject.Error(), "subject", subject
		if errors.Is(subject, messages.ErrExists) {
			code = http.StatusConflict
		}
	case errors.Is(err, messages.ErrForbidden):
		code, body.Error = http.StatusForbidden, "forbidden"
	case errors.Is(err, messages.ErrNotFound):
		code, body.Error = http.StatusNotFound, "not found"
	case errors.Is(err, messages.ErrExists):
		code, body.Error, body.Kind = http.StatusConflict, "already exists", "exists"
	case errors.Is(err, messages.ErrConflict):
		code, body.Error = http.StatusConflict, "conflict"
	case errors.Is(err, messages.ErrInvalid):
		code, body.Error = http.StatusBadRequest, "invalid input"
	case errors.Is(err, messages.ErrNotImplemented):
		code, body.Error = http.StatusNotImplemented, "not implemented"
	default:
		code, body.Error = http.StatusInternalServerError, "internal error"
	}
	switch code {
	case http.StatusUnauthorized:
		if res != nil {
			w.Header().Set("WWW-Authenticate", res.ChallengeFor(r))
		}
		// Routine (every expired token) and the error text may carry token
		// or claim values: Debug, and only the fixed reason category.
		reason := "unauthenticated"
		var ue *messages.Unauthenticated
		if errors.As(err, &ue) {
			reason = ue.Reason
		}
		s.o.Log.Debug("request unauthenticated", "reason", reason)
	case http.StatusInternalServerError:
		s.o.Log.Error("request failed", "error", err)
	default:
		s.o.Log.Info("request rejected", "status", code, "error", err)
	}
	writeJSON(w, code, body)
}

// refusalStatus is the HTTP status of a Refusal's kind.
func refusalStatus(kind error) int {
	switch {
	case errors.Is(kind, messages.ErrForbidden):
		return http.StatusForbidden
	case errors.Is(kind, messages.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(kind, messages.ErrExists), errors.Is(kind, messages.ErrConflict):
		return http.StatusConflict
	case errors.Is(kind, messages.ErrUnavailable):
		return http.StatusBadGateway
	}
	return http.StatusBadRequest
}

// nonNil turns a nil slice into an empty one so it encodes as [] not null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
