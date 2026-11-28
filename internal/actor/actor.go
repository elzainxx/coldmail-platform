// Package actor says WHO a request acts as and whether it may write. It exists for one rule (Phase 7, decision 12): during an admin's read-only impersonation of a user, every write is refused
// in the STORE layer, not only hidden in the screens and not only refused by an HTTP check in front of the handlers. A request that acts as a user on an admin's behalf carries an Info with
// ReadOnly set in its context; every exported method of a store that writes (jobs, suppressions, settings, module account calls) begins with RequireWritable(ctx) and returns its error.
//
// The context value is set in ONE place (the user API's authentication middleware, from a verified impersonation row) and read by the stores; nothing else sets it, and a context without it is
// a normal user's request (writable). A test per store lists every exported method, requires it to be classed read or write, and requires each write to call RequireWritable.
package actor

import (
	"context"
	"errors"
)

// ErrReadOnly is returned by RequireWritable inside a read-only session. The API maps it to 403 `impersonation_read_only`.
var ErrReadOnly = errors.New("actor: this session is read-only (an administrator is viewing as the user)")

// Info is the acting identity of one request beyond the user the store call names.
type Info struct {
	// ReadOnly is true while an admin views as the user: no store may write.
	ReadOnly bool
	// ImpersonationID is the platform.impersonations row the request runs under ("" outside impersonation).
	ImpersonationID string
	// AdminID is the admin behind an impersonated request ("" outside impersonation).
	AdminID string
}

type key struct{}

// With returns a context that carries info.
func With(ctx context.Context, info Info) context.Context { return context.WithValue(ctx, key{}, info) }

// From returns the Info of the context; the zero value (a normal, writable request) when there is none.
func From(ctx context.Context) Info {
	info, _ := ctx.Value(key{}).(Info)
	return info
}

// RequireWritable is the first statement of every store method that writes: nil for a normal request, ErrReadOnly inside an impersonation.
func RequireWritable(ctx context.Context) error {
	if From(ctx).ReadOnly {
		return ErrReadOnly
	}
	return nil
}
