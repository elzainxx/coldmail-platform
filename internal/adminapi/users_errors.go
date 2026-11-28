package adminapi

// The error mapper of the users, credits, module 3, unit cost and audit slice, registered beside classify's own table (errors.go): the stores this slice calls (internal/money, internal/entitlements) have their own
// typed errors, and none of their text, and none of the numbers that were sent, reaches a client. The store (internal/admin) already turns the refusals it has a word for (a disabled admin, an unknown user, a bad
// field) into its own sentinels, which classify maps; this file maps what it passes through.
//
// The admin API has no code for "insufficient credits" or "busy": both are `conflict` with a closed word in details (`reason`), and the numbers of the first (available, needed, shortfall) are the user's own
// balance, which an admin may read. No new code is added, so no Retry-After either.

import (
	"errors"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/entitlements"
	"github.com/coldmail-platform/platform/internal/money"
)

func init() { registerMapper(usersSliceErrors) }

func usersSliceErrors(err error) (Mapped, bool) {
	var (
		incomplete *admin.InviteIncompleteError
		short      money.ErrInsufficientCredits
	)
	switch {
	case errors.As(err, &incomplete):
		// judged before anything it wraps (the audit refusal, a disabled admin): the login was created, which is what the operator must be told
		return Mapped{Code: codeInviteUnavailable, Details: []any{"reason", "login_created_account_not_saved"}}, true
	case errors.As(err, &short):
		return Mapped{Code: codeConflict, Details: []any{"reason", "insufficient_credits", "available", short.Available, "needed", short.Needed, "shortfall", short.Shortfall}}, true
	case errors.Is(err, money.ErrLockTimeout):
		return Mapped{Code: codeConflict, Details: []any{"reason", "busy"}}, true
	case errors.Is(err, money.ErrIdempotencyMismatch), errors.Is(err, entitlements.ErrIdempotencyMismatch):
		return Mapped{Code: codeConflict, Details: []any{"reason", "idempotency_key_reused"}}, true
	case errors.Is(err, money.ErrConflict):
		return Mapped{Code: codeConflict}, true
	case errors.Is(err, money.ErrAdminDisabled), errors.Is(err, money.ErrAdminUnknown), errors.Is(err, entitlements.ErrAdminDisabled), errors.Is(err, entitlements.ErrUnknownAdmin):
		return Mapped{Code: codeForbidden}, true
	case errors.Is(err, money.ErrUserNotFound), errors.Is(err, money.ErrUnknownUnit), errors.Is(err, entitlements.ErrUnknownUser), errors.Is(err, entitlements.ErrSystemUser):
		return Mapped{Code: codeNotFound}, true
	case errors.Is(err, money.ErrNotMetered):
		return Mapped{Code: codeValidationFailed, Details: []any{"field", "module", "why", "not_metered"}}, true
	case errors.Is(err, entitlements.ErrUntilNotFuture):
		return Mapped{Code: codeValidationFailed, Details: []any{"field", "until", "why", "not_in_the_future"}}, true
	case errors.Is(err, money.ErrInvalid), errors.Is(err, entitlements.ErrInvalid):
		return Mapped{Code: codeValidationFailed, Details: []any{"field", "request", "why", "invalid"}}, true
	}
	return Mapped{}, false
}
