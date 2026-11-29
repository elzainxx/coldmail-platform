package adminapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth"
	"github.com/coldmail-platform/platform/internal/httpapi"
)

// The codes of the admin API's error envelope, additive-only, documented in Docs/admin-api.md (a test holds the document to this table).
const (
	codeUnauthenticated   = "unauthenticated"
	codeForbidden         = "forbidden"
	codeMFARequired       = "mfa_required"
	codeMFAStale          = "mfa_stale"
	codeReasonRequired    = "reason_required"
	codeValidationFailed  = "validation_failed"
	codeBadRequest        = "bad_request"
	codePayloadTooLarge   = "payload_too_large"
	codeUnsupportedMedia  = "unsupported_media_type"
	codeNotFound          = "not_found"
	codeConflict          = "conflict"
	codeAlreadyExists     = "already_exists"
	codeAuditUnavailable  = "audit_unavailable"
	codeInviteUnavailable = "invite_unavailable"
	codeModuleFailed      = "module_failed"
	codeModuleUnconfig    = "module_unconfigured"
	codeImpersonating     = "impersonation_active"
	codeAuthUnavailable   = "auth_unavailable"
	codeInternal          = "internal_error"

	// The codes of module 1's operator routes (Phase 8, chunk A5; internal/modops M1Error, modules_m1_ops.go): the console words each differently.
	codeRestartRequired   = "restart_required"
	codeInvalidValue      = "invalid_value"
	codeAlreadyInState    = "already_in_state"
	codeModuleUnavailable = "module_unavailable"
	codeRateLimited       = "rate_limited"
	codeModuleError       = "module_error"
)

// messages are the only texts a client ever sees for a code. Nothing a caller sent is reflected and nothing internal is serialised.
var messages = map[string]string{
	codeUnauthenticated:   "Authentication is required.",
	codeForbidden:         "This is not available to your account.",
	codeMFARequired:       "Sign in with your second factor to use the admin area.",
	codeMFAStale:          "Enter a fresh code from your authenticator app to do this.",
	codeReasonRequired:    "A reason of 3 to 500 characters is required.",
	codeValidationFailed:  "The request is not valid.",
	codeBadRequest:        "The request could not be read.",
	codePayloadTooLarge:   "The request body is too large.",
	codeUnsupportedMedia:  "The request body has a content type this route does not accept.",
	codeNotFound:          "The requested resource was not found.",
	codeConflict:          "This cannot be done in the current state.",
	codeAlreadyExists:     "That already exists.",
	codeAuditUnavailable:  "The record of this action could not be written, so nothing was done and nothing was shown.",
	codeInviteUnavailable: "Invitations are not available right now.",
	codeModuleFailed:      "The module could not do this.",
	codeModuleUnconfig:    "This module is not configured here.",
	codeImpersonating:     "You are already viewing as a user. End that first.",
	codeAuthUnavailable:   "Authentication is unavailable.",
	codeInternal:          "Something went wrong.",
	codeRestartRequired:   "This setting can only be changed by restarting module 1.",
	codeInvalidValue:      "Module 1 did not accept this value.",
	codeAlreadyInState:    "Module 1 is already in the state you asked for, or cannot move to it from where it is.",
	codeModuleUnavailable: "Module 1 could not be reached, or could not do this right now.",
	codeRateLimited:       "Module 1 is receiving too many operator requests: wait a moment and try again.",
	codeModuleError:       "Module 1 answered in a way the console could not use.",
}

// codeStatus is the HTTP status of each code.
var codeStatus = map[string]int{
	codeUnauthenticated:   http.StatusUnauthorized,
	codeForbidden:         http.StatusForbidden,
	codeMFARequired:       http.StatusForbidden,
	codeMFAStale:          http.StatusForbidden,
	codeReasonRequired:    http.StatusBadRequest,
	codeValidationFailed:  http.StatusBadRequest,
	codeBadRequest:        http.StatusBadRequest,
	codePayloadTooLarge:   http.StatusRequestEntityTooLarge,
	codeUnsupportedMedia:  http.StatusUnsupportedMediaType,
	codeNotFound:          http.StatusNotFound,
	codeConflict:          http.StatusConflict,
	codeAlreadyExists:     http.StatusConflict,
	codeAuditUnavailable:  http.StatusServiceUnavailable,
	codeInviteUnavailable: http.StatusServiceUnavailable,
	codeModuleFailed:      http.StatusBadGateway,
	codeModuleUnconfig:    http.StatusServiceUnavailable,
	codeImpersonating:     http.StatusConflict,
	codeAuthUnavailable:   http.StatusServiceUnavailable,
	codeInternal:          http.StatusInternalServerError,
	codeRestartRequired:   http.StatusUnprocessableEntity,
	codeInvalidValue:      http.StatusBadRequest,
	codeAlreadyInState:    http.StatusConflict,
	codeModuleUnavailable: http.StatusServiceUnavailable,
	codeRateLimited:       http.StatusTooManyRequests,
	codeModuleError:       http.StatusBadGateway,
}

// Mapped is what a slice's error mapper answers: the code, and details (key/value pairs) when the code has numbers or a word to give.
type Mapped struct {
	Code    string
	Details []any
}

// mappers are the slices' own error mappers, tried in order before the generic ones. A slice registers its mapper from an init() in its own file (registerMapper), so that two slices never edit the
// same function. A mapper answers ok=false for an error it does not know.
var mappers []func(error) (Mapped, bool)

func registerMapper(f func(error) (Mapped, bool)) { mappers = append(mappers, f) }

// classify is the ONE function from an error to a code (and details).
func classify(err error) Mapped {
	for _, m := range mappers {
		if got, ok := m(err); ok {
			return got
		}
	}
	var ve *admin.ValidationError
	switch {
	case errors.Is(err, auth.ErrKeysUnavailable):
		return Mapped{Code: codeAuthUnavailable}
	case errors.Is(err, admin.ErrNotAdmin):
		return Mapped{Code: codeForbidden}
	case errors.Is(err, admin.ErrReasonRequired):
		return Mapped{Code: codeReasonRequired}
	case errors.Is(err, admin.ErrAuditUnavailable):
		return Mapped{Code: codeAuditUnavailable}
	case errors.As(err, &ve):
		return Mapped{Code: codeValidationFailed, Details: []any{"field", ve.Field, "why", ve.Why}}
	case errors.Is(err, admin.ErrNotFound):
		return Mapped{Code: codeNotFound}
	case errors.Is(err, admin.ErrAlreadyExists):
		return Mapped{Code: codeAlreadyExists}
	case errors.Is(err, admin.ErrInviteUnavailable):
		return Mapped{Code: codeInviteUnavailable}
	case errors.Is(err, admin.ErrConflict):
		return Mapped{Code: codeConflict}
	}
	return Mapped{Code: codeInternal}
}

// fail answers an error through classify. An unknown error is logged under the request id with its text (scrubbed by the stores) and never sent.
func (a *API) fail(w http.ResponseWriter, r *http.Request, err error) {
	m := classify(err)
	if m.Code == codeInternal || m.Code == codeAuthUnavailable {
		a.log.ErrorContext(r.Context(), "admin request failed", "error", err.Error(), "method", r.Method, "path", r.URL.Path)
	}
	if m.Code == codeAuthUnavailable {
		w.Header().Set("Retry-After", strconv.Itoa(int(auth.DefaultMinRefreshInterval.Seconds())))
	}
	httpapi.WriteError(w, r, codeStatus[m.Code], m.Code, messages[m.Code], m.Details...)
}

// reply writes a refusal with a given code (for the handlers' own checks).
func (a *API) reply(w http.ResponseWriter, r *http.Request, code string, details ...any) {
	httpapi.WriteError(w, r, codeStatus[code], code, messages[code], details...)
}
