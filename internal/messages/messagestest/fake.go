// Package messagestest holds test doubles of messages.Service.
package messagestest

import (
	"context"

	"github.com/szymonrychu/any-messages/internal/messages"
)

// Fake is a messages.Service whose methods call the function field of the
// same name plus Func. A method with no function set answers
// ErrNotImplemented, so a test sets only what it uses.
type Fake struct {
	RolesFunc func(context.Context, messages.Principal) ([]messages.Role, error)
}

var _ messages.Service = (*Fake)(nil)

// Roles calls RolesFunc.
func (s *Fake) Roles(ctx context.Context, p messages.Principal) ([]messages.Role, error) {
	if s.RolesFunc == nil {
		return nil, messages.ErrNotImplemented
	}
	return s.RolesFunc(ctx, p)
}
