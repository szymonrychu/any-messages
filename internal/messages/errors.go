package messages

import (
	"encoding/json"
	"errors"
	"fmt"
)

// SubjectError is a sentinel (ErrNotFound or ErrExists) naming the entity the
// caller asked for, such as "channel build". The subject comes from the
// caller's own input, so frontends may show it where they hide other wrapped
// detail. Through JSON it keeps its kind, so errors.Is still holds on a decoded
// one; any other Err is not carried and decodes to nil.
type SubjectError struct {
	Err     error  `json:"-"`
	Subject string `json:"subject"`
}

func (e *SubjectError) Error() string {
	if e.Err == nil {
		return e.Subject
	}
	return e.Err.Error() + ": " + e.Subject
}

// Unwrap returns the sentinel.
func (e *SubjectError) Unwrap() error { return e.Err }

type subjectJSON struct {
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
}

// MarshalJSON writes the kind (not_found, exists, or empty) and the subject.
func (e *SubjectError) MarshalJSON() ([]byte, error) {
	kind := ""
	switch {
	case errors.Is(e.Err, ErrNotFound):
		kind = "not_found"
	case errors.Is(e.Err, ErrExists):
		kind = "exists"
	}
	return json.Marshal(subjectJSON{kind, e.Subject})
}

// UnmarshalJSON restores the sentinel from the kind.
func (e *SubjectError) UnmarshalJSON(data []byte) error {
	var j subjectJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	e.Subject, e.Err = j.Subject, nil
	switch j.Kind {
	case "not_found":
		e.Err = ErrNotFound
	case "exists":
		e.Err = ErrExists
	}
	return nil
}

// NotFound is ErrNotFound naming the missing entity. The arguments are the
// caller's own input (a name it sent), never an error: the subject is shown to
// the caller as it is.
func NotFound(format string, args ...any) error {
	return &SubjectError{Err: ErrNotFound, Subject: fmt.Sprintf(format, args...)}
}

// Exists is ErrExists naming the taken entity. The arguments are the caller's
// own input, never an error.
func Exists(format string, args ...any) error {
	return &SubjectError{Err: ErrExists, Subject: fmt.Sprintf(format, args...)}
}

// Refusal is a refusal whose text is written for the caller and shown to it as
// it is by every frontend, whatever the transport: Error returns Text exactly
// and Unwrap returns Kind. Kind is one of ErrForbidden, ErrConflict, ErrExists,
// ErrNotFound, ErrInvalid and ErrUnavailable. Through JSON it keeps its kind. An error that is
// not a Refusal is never shown, only its status: it may wrap store or driver
// text.
type Refusal struct {
	Kind error
	Text string
}

// Refused is a Refusal of kind with text.
func Refused(kind error, text string) error { return &Refusal{Kind: kind, Text: text} }

func (e *Refusal) Error() string { return e.Text }

// Unwrap returns the kind.
func (e *Refusal) Unwrap() error { return e.Kind }

var refusalKinds = map[string]error{}

func init() {
	for name, kind := range map[string]error{"forbidden": ErrForbidden, "conflict": ErrConflict, "exists": ErrExists, "not_found": ErrNotFound, "invalid": ErrInvalid, "unavailable": ErrUnavailable} {
		refusalKinds[name] = kind
	}
}

type refusalJSON struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// MarshalJSON writes the kind (forbidden, conflict, exists, not_found, invalid, unavailable)
// and the text.
func (e *Refusal) MarshalJSON() ([]byte, error) {
	kind := ""
	for name, k := range refusalKinds {
		if errors.Is(e.Kind, k) {
			kind = name
		}
	}
	return json.Marshal(refusalJSON{kind, e.Text})
}

// UnmarshalJSON restores the kind.
func (e *Refusal) UnmarshalJSON(data []byte) error {
	var j refusalJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	e.Text, e.Kind = j.Text, refusalKinds[j.Kind]
	return nil
}

// Sentinel errors; wrap with fmt.Errorf("%w: detail", ErrX) and test with errors.Is.
var (
	ErrNotFound        = errors.New("not found")
	ErrExists          = errors.New("already exists")
	ErrInvalid         = errors.New("invalid input")
	ErrForbidden       = errors.New("forbidden")
	ErrConflict        = errors.New("conflict")
	ErrUnauthenticated = errors.New("unauthenticated")
	ErrNotImplemented  = errors.New("not implemented yet")
	// ErrUnavailable is something a service outside this one cannot answer now
	// (a timeout, a 5xx). It is a kind of Refusal, HTTP 502.
	ErrUnavailable = errors.New("unavailable")
)

// Unauthenticated is an ErrUnauthenticated carrying a reason.
type Unauthenticated struct {
	Reason string `json:"reason"`
}

func (u *Unauthenticated) Error() string { return "unauthenticated: " + u.Reason }

// Is reports whether target is ErrUnauthenticated.
func (u *Unauthenticated) Is(target error) bool { return target == ErrUnauthenticated }
