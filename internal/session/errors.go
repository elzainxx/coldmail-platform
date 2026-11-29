package session

import (
	"context"
	"errors"
	"net/http"

	"github.com/coldmail-platform/platform/internal/gotrue"
	"github.com/coldmail-platform/platform/internal/httpapi"
)

// The codes of the session routes' error envelope, additive-only, documented in Docs/session-api.md (a test holds the document to this table). They are the same envelope the rest of the platform
// answers with (`{"error":{"code","message","request_id"}}`, httpapi.WriteError), so a client needs no second error reader.
const (
	codeInvalidCredentials = "invalid_credentials"
	codeNoSession          = "no_session"
	codeCSRFRefused        = "csrf_refused"
	codeWeakPassword       = "weak_password"
	codeLinkInvalid        = "link_invalid"
	codeMFAInvalidCode     = "mfa_invalid_code"
	codeEnrolForbidden     = "enrol_forbidden"
	codeEnrolCodeInvalid   = "enrol_code_invalid"
	codeRateLimited        = "rate_limited"
	codeAuthUnavailable    = "auth_unavailable"
	codeValidationFailed   = "validation_failed"
	codeBadRequest         = "bad_request"
	codeUnsupportedMedia   = "unsupported_media_type"
	codeInternal           = "internal_error"
)

// messages are the only texts a client ever sees for a code. Nothing a caller sent is reflected and nothing GoTrue said is serialised: the words are the platform's.
var messages = map[string]string{
	codeInvalidCredentials: "The email address or the password is not right.",
	codeNoSession:          "There is no signed-in session.",
	codeCSRFRefused:        "This request was refused because it did not come from this site.",
	codeWeakPassword:       "That password is not accepted. Choose a longer or less common one.",
	codeLinkInvalid:        "This link is no longer valid. Ask for a new one.",
	codeMFAInvalidCode:     "That code is not right. Enter the current code from your authenticator app.",
	codeEnrolForbidden:     "Setting up a second factor is not available for this account.",
	codeEnrolCodeInvalid:   "That enrolment code is not valid. Ask another administrator for a new one.",
	codeRateLimited:        "Too many attempts. Wait a moment and try again.",
	codeAuthUnavailable:    "Signing in is unavailable right now. Try again in a moment.",
	codeValidationFailed:   "The request is not valid.",
	codeBadRequest:         "The request could not be read.",
	codeUnsupportedMedia:   "The request body has a content type this route does not accept.",
	codeInternal:           "Something went wrong.",
}

// codeStatus is the HTTP status of each code.
var codeStatus = map[string]int{
	codeInvalidCredentials: http.StatusUnauthorized,
	codeNoSession:          http.StatusUnauthorized,
	codeCSRFRefused:        http.StatusForbidden,
	codeWeakPassword:       http.StatusBadRequest,
	codeLinkInvalid:        http.StatusBadRequest,
	codeMFAInvalidCode:     http.StatusBadRequest,
	codeEnrolForbidden:     http.StatusForbidden,
	codeEnrolCodeInvalid:   http.StatusForbidden,
	codeRateLimited:        http.StatusTooManyRequests,
	codeAuthUnavailable:    http.StatusServiceUnavailable,
	codeValidationFailed:   http.StatusBadRequest,
	codeBadRequest:         http.StatusBadRequest,
	codeUnsupportedMedia:   http.StatusUnsupportedMediaType,
	codeInternal:           http.StatusInternalServerError,
}

// reply writes a refusal with a given code (for the handlers' own checks).
func (s *Service) reply(w http.ResponseWriter, r *http.Request, code string, details ...any) {
	httpapi.WriteError(w, r, codeStatus[code], code, messages[code], details...)
}

// codeOf is the ONE function from what GoTrue's client came to, to the code the browser is told. over replaces the code of a class for one route (the link's tokens of /session/set-password: a
// session that has ended is a link that is no longer valid there). The second result is the class in a fixed word for the log (never GoTrue's text, a token or a password).
func codeOf(err error, over map[error]string) (code, why string) {
	for target, c := range over {
		if errors.Is(err, target) {
			return c, reasonOf(err)
		}
	}
	switch {
	case errors.Is(err, gotrue.ErrInvalidCredentials):
		return codeInvalidCredentials, reasonOf(err)
	case errors.Is(err, gotrue.ErrSessionExpired):
		return codeNoSession, reasonOf(err)
	case errors.Is(err, gotrue.ErrWeakPassword):
		return codeWeakPassword, reasonOf(err)
	case errors.Is(err, gotrue.ErrRateLimited):
		return codeRateLimited, reasonOf(err)
	case errors.Is(err, gotrue.ErrLinkInvalid):
		return codeLinkInvalid, reasonOf(err)
	case errors.Is(err, gotrue.ErrMFACodeInvalid):
		return codeMFAInvalidCode, reasonOf(err)
	case errors.Is(err, gotrue.ErrUnavailable), errors.Is(err, gotrue.ErrNotConfigured), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return codeAuthUnavailable, reasonOf(err)
	}
	return codeInternal, "unexpected"
}

// reasonOf names the class of an error in a fixed word, for the log. It never returns the error's text: the classes of internal/gotrue carry none, but a log line keeps to words chosen here.
func reasonOf(err error) string {
	switch {
	case errors.Is(err, gotrue.ErrInvalidCredentials):
		return "invalid_credentials"
	case errors.Is(err, gotrue.ErrSessionExpired):
		return "session_expired"
	case errors.Is(err, gotrue.ErrWeakPassword):
		return "weak_password"
	case errors.Is(err, gotrue.ErrRateLimited):
		return "rate_limited"
	case errors.Is(err, gotrue.ErrLinkInvalid):
		return "link_invalid"
	case errors.Is(err, gotrue.ErrMFACodeInvalid):
		return "mfa_code_invalid"
	case errors.Is(err, gotrue.ErrAlreadyRegistered):
		return "already_registered"
	case errors.Is(err, gotrue.ErrNotConfigured):
		return "not_configured"
	case errors.Is(err, gotrue.ErrUnavailable):
		return "unavailable"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return "unexpected"
}

// fail answers an error of the sign-in client through codeOf. The failures an operator must see (the sign-in service down or answering what the platform does not know) are logged under the
// request id with the route and the class and nothing else; a wrong password or a stale link is the user's doing and is not logged at all.
func (s *Service) fail(w http.ResponseWriter, r *http.Request, route string, err error, over map[error]string) string {
	code, why := codeOf(err, over)
	switch code {
	case codeAuthUnavailable:
		s.log.WarnContext(r.Context(), "session route: the sign-in service could not be used", "route", route, "reason", why)
	case codeInternal:
		s.log.ErrorContext(r.Context(), "session route failed", "route", route, "reason", why)
	}
	s.reply(w, r, code)
	return code
}
