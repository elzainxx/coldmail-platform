package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/auth"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/money"
)

// The codes of the API's error envelope: user vocabulary, additive-only (never renamed or repurposed), documented in Docs/jobs-api.md (a test holds the document to this list).
const (
	codeUnauthenticated   = "unauthenticated"
	codeNotFound          = "not_found"
	codeValidationFailed  = "validation_failed"
	codeBadRequest        = "bad_request"
	codePayloadTooLarge   = "payload_too_large"
	codeUnsupportedMedia  = "unsupported_media_type"
	codeTooManyRows       = "too_many_rows"
	codeNothingToDo       = "nothing_to_do"
	codePreviewStale      = "preview_stale"
	codeUnknownChoice     = "unknown_choice_required"
	codeJobSlotTaken      = "job_slot_taken"
	codeIdemReused        = "idempotency_key_reused"
	codeNotPreviewed      = "not_previewed"
	codeInsufficient      = "insufficient_credits"
	codeNoEntitlement     = "no_entitlement"
	codeSuspended         = "suspended"
	codeInfeasible        = "infeasible"
	codeModuleUnavailable = "module_unavailable"
	codePlatformHalted    = "platform_halted"
	codeNotAllowed        = "not_allowed"
	codeBusy              = "busy"
	codeAuthUnavailable   = "auth_unavailable"
	codeInternal          = "internal_error"
)

// messages are the only texts a client ever sees for a code. Nothing a caller sent is reflected and nothing internal (a driver error, a constraint, SQL) is serialised.
var messages = map[string]string{
	codeUnauthenticated:   "Authentication is required.",
	codeNotFound:          "The requested resource was not found.",
	codeValidationFailed:  "The request is not valid.",
	codeBadRequest:        "The request could not be read.",
	codePayloadTooLarge:   "The request body is too large.",
	codeUnsupportedMedia:  "The request body has a content type this route does not accept.",
	codeTooManyRows:       "The list has more rows than a job may hold.",
	codeNothingToDo:       "No row of the list would reach the module.",
	codePreviewStale:      "The preview is out of date: preview the job again and confirm what the new preview says.",
	codeUnknownChoice:     "The list was verified with some unknown results: say whether to include or exclude them.",
	codeJobSlotTaken:      "You already have an active job on this module.",
	codeIdemReused:        "This Idempotency-Key already confirmed another job.",
	codeNotPreviewed:      "The job must be previewed before it can be confirmed.",
	codeInsufficient:      "There are not enough credits for this list.",
	codeNoEntitlement:     "This module is not enabled for your account.",
	codeSuspended:         "Your account is suspended on this module.",
	codeInfeasible:        "The module says this campaign cannot run.",
	codeModuleUnavailable: "The module cannot be reached right now; try again later.",
	codePlatformHalted:    "New work is paused right now. Nothing you have is lost: you can keep preparing your job, and start it when the pause is over.",
	codeNotAllowed:        "The job's state does not allow this.",
	codeBusy:              "The service is busy with another operation on the same credits; try again.",
	codeAuthUnavailable:   "Authentication is temporarily unavailable; try again shortly.",
	codeInternal:          "An unexpected error occurred.",
}

// problem is what an error becomes on the wire.
type problem struct {
	status  int
	code    string
	details []any // key/value pairs for httpapi.WriteError; nil when the code has nothing to say
	// expected is false for a problem that is the server's fault (it is logged as an error with the cause); true for a refusal the client caused.
	expected bool
	// retryAfter is the Retry-After header of the answer, in whole seconds; "" for none (rate_limited, errors_extra.go)
	retryAfter string
}

// classify is THE mapping from what the store (and its dependencies) return to what the client is told: the one function, covered by a table test of every sentinel. An error it does not
// know is a 500 `internal_error` with no detail: the cause is the log's.
func classify(err error) problem {
	var (
		bad   *jobs.BadRequestError
		many  *jobs.TooManyRowsError
		na    *jobs.NotAllowedError
		cred  jobs.ErrInsufficientCredits
		inf   jobs.ErrInfeasible
		big   *http.MaxBytesError
		ucr   *jobs.UnknownChoiceRequiredError
		stale *jobs.StalePreviewError
		tmpl  *jobs.TemplateError
	)
	if p, ok := classifyImpersonation(err); ok { // a write refused under an administrator's read-only view, and a header that is not accepted (Phase 7 C7): impersonation.go; judged FIRST, so that no wrapper of another mapping can hide it
		return p
	}
	if p, ok := classifyExtra(err); ok { // the suppression list and module 3's accounts (Phase 6 A4): errors_extra.go
		return p
	}
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		return problem{status: http.StatusNotFound, code: codeNotFound, expected: true}
	case errors.As(err, &tmpl):
		// a template with a syntax error (Phase 5 S2): the part it is in and the position and the message the template package gives, which repeats at most one character of what the user wrote. It is judged
		// BEFORE the generic bad request below, which it also is (errors.Is(err, jobs.ErrBadRequest)), so that the position is not lost
		return problem{status: http.StatusBadRequest, code: codeValidationFailed, expected: true,
			details: []any{"reason", "the " + safePart(tmpl.Part) + " template has a syntax error", "part", safePart(tmpl.Part), "line", tmpl.Line, "column", tmpl.Column, "message", safeMessage(tmpl.Message)}}
	case errors.As(err, &bad):
		return problem{status: http.StatusBadRequest, code: codeValidationFailed, details: []any{"reason", safeReason(bad.Reason)}, expected: true}
	case errors.Is(err, jobs.ErrBadRequest):
		return problem{status: http.StatusBadRequest, code: codeValidationFailed, details: []any{"reason", "the request is not valid"}, expected: true}
	case errors.As(err, &big):
		return problem{status: http.StatusRequestEntityTooLarge, code: codePayloadTooLarge, details: []any{"limit_bytes", big.Limit}, expected: true}
	case errors.As(err, &many):
		return problem{status: http.StatusRequestEntityTooLarge, code: codeTooManyRows, details: []any{"limit", many.Limit}, expected: true}
	case errors.Is(err, jobs.ErrTooManyRows):
		return problem{status: http.StatusRequestEntityTooLarge, code: codeTooManyRows, expected: true}
	case errors.Is(err, jobs.ErrNothingToDo):
		return problem{status: http.StatusUnprocessableEntity, code: codeNothingToDo, expected: true}
	case errors.As(err, &ucr):
		return problem{status: http.StatusUnprocessableEntity, code: codeUnknownChoice, details: []any{"unknown_rows", ucr.Unknown, "allowed", []string{jobs.UnknownInclude, jobs.UnknownExclude}}, expected: true}
	case errors.Is(err, jobs.ErrUnknownChoiceRequired):
		return problem{status: http.StatusUnprocessableEntity, code: codeUnknownChoice, details: []any{"allowed", []string{jobs.UnknownInclude, jobs.UnknownExclude}}, expected: true}
	case errors.As(err, &stale) && stale.Reason != "":
		return problem{status: http.StatusConflict, code: codePreviewStale, details: []any{"reason", stale.Reason}, expected: true}
	case errors.Is(err, jobs.ErrStalePreview):
		return problem{status: http.StatusConflict, code: codePreviewStale, expected: true}
	case errors.Is(err, jobs.ErrSlotTaken):
		return problem{status: http.StatusConflict, code: codeJobSlotTaken, expected: true}
	case errors.Is(err, jobs.ErrConfirmKeyReused):
		return problem{status: http.StatusConflict, code: codeIdemReused, expected: true}
	case errors.Is(err, jobs.ErrNotPreviewed):
		return problem{status: http.StatusConflict, code: codeNotPreviewed, expected: true}
	case errors.As(err, &cred):
		return problem{status: http.StatusPaymentRequired, code: codeInsufficient, details: []any{"available", cred.Available, "needed", cred.Needed, "shortfall", cred.Shortfall}, expected: true}
	case errors.Is(err, jobs.ErrNoEntitlement):
		return problem{status: http.StatusForbidden, code: codeNoEntitlement, expected: true}
	case errors.Is(err, jobs.ErrSuspended):
		return problem{status: http.StatusForbidden, code: codeSuspended, expected: true}
	case errors.As(err, &inf):
		return problem{status: http.StatusConflict, code: codeInfeasible, details: []any{"causes", safeCauses(inf.Causes)}, expected: true}
	case errors.Is(err, jobs.ErrHalted):
		return problem{status: http.StatusServiceUnavailable, code: codePlatformHalted, retryAfter: "30", expected: true}
	case errors.Is(err, jobs.ErrModuleUnavailable):
		return problem{status: http.StatusServiceUnavailable, code: codeModuleUnavailable, expected: true}
	case errors.As(err, &na):
		return problem{status: http.StatusConflict, code: codeNotAllowed, details: []any{"reason", notAllowedWord(na.Reason)}, expected: true}
	case errors.Is(err, jobs.ErrNotAllowed):
		return problem{status: http.StatusConflict, code: codeNotAllowed, details: []any{"reason", "not_allowed"}, expected: true}
	case errors.Is(err, money.ErrLockTimeout):
		return problem{status: http.StatusServiceUnavailable, code: codeBusy, expected: true}
	case errors.Is(err, auth.ErrKeysUnavailable):
		// the platform could not obtain the keys to judge a token: not the user's fault, so not a 401 (the authentication middleware sends it here)
		return problem{status: http.StatusServiceUnavailable, code: codeAuthUnavailable, expected: true}
	}
	return problem{status: http.StatusInternalServerError, code: codeInternal}
}

// notAllowedWords are the reasons of the store's own that are already words a user can be told; every other reason (a constraint's name) is translated or becomes "not_allowed".
var notAllowedWords = map[string]string{
	// the store's own words (internal/jobs moves.go and preview.go)
	"not_a_draft":                           "not_a_draft",
	"already_a_draft":                       "already_a_draft",
	"not_confirmed":                         "not_confirmed",
	"not_paused":                            "not_paused",
	"start_deadline_passed":                 "start_deadline_passed",
	"submitted_job_ends_through_the_engine": "submitted_job_ends_through_the_engine",
	"job_status_has_no_preview":             "job_status_has_no_preview",
	// the database's constraint names, in a user's words. cancel_not_supported is RESERVED: no module the platform seeds is refused a cancel any more (platform_0016: every module can cancel one job), so the
	// word is returned only for a module whose capability row says it cannot (a test flips it); pause_not_supported is module 1's (no per-job pause).
	"job_module_cannot_pause":  "pause_not_supported",
	"job_module_cannot_cancel": "cancel_not_supported",
	// platform_0016's walls: a job the module holds ends through the engine, and a job paused before its start never went through it. A user reaches them only through a store function that was
	// written to skip the engine (the admin surface is such a writer), so the word says what the user should do: the job ends through the engine (cancel it, the platform tells the module).
	jobs.ReasonSubmittedJobCancelsThroughTheEngine: "submitted_job_ends_through_the_engine",
	// Phase 5 S3: a send job cannot be confirmed by a service that cannot make an unsubscribe link (PLATFORM_UNSUBSCRIBE_SECRET or PLATFORM_PUBLIC_BASE_URL is unset): the operator's to fix, the word says why
	jobs.ReasonUnsubscribeNotConfigured: "unsubscribe_not_configured",
	// Phase 5 S6: an opted-out module 1 job cannot be confirmed until module 1's opt-out policy is known (module 1 cannot be asked, or it is an older module 1): the job stays previewed and nothing is held
	jobs.ReasonOptOutPolicyUnavailable: "opt_out_policy_unavailable",
}

// notAllowedWord is the reason a client is told for a refusal of the job's lifecycle. A constraint's name is never sent: it is translated when it has a word (a module that cannot pause or
// cancel a running job) and is "not_allowed" otherwise.
func notAllowedWord(reason string) string {
	if w, ok := notAllowedWords[reason]; ok {
		return w
	}
	return "not_allowed"
}

// addressLike finds something that could be an address in a reason or a cause.
var addressLike = regexp.MustCompile(`\S+@\S+`)

// safeReason is the store's reason for refusing a request, as a client may be told it. The store never quotes an address; this is the second wall: a reason that holds an '@' is replaced
// whole, and a long one is cut.
func safeReason(reason string) string {
	if strings.Contains(reason, "@") {
		return "the request is not valid"
	}
	if len(reason) > 300 {
		reason = reason[:300]
	}
	return reason
}

// safePart is the part of a campaign a template error names: one of the three words, whatever the error says (a part is never the user's text).
func safePart(part string) string {
	switch part {
	case jobs.TemplateSubject, jobs.TemplateHTML, jobs.TemplateText:
		return part
	}
	return "campaign"
}

// safeMessage is the message of a template error as a client may be told it: the template package's own sentence, which quotes at most one character of the source; cut at 200 bytes (on a character
// boundary) as the second wall.
func safeMessage(m string) string {
	if len(m) <= 200 {
		return m
	}
	return strings.ToValidUTF8(m[:200], "") // a character cut in two at the end is dropped
}

// safeCauses are the words module 3 names for a campaign that cannot run: at most twenty, each at most 120 bytes, and none that holds an '@' (they are words, never an address).
func safeCauses(causes []string) []string {
	out := make([]string, 0, len(causes))
	for _, c := range causes {
		if len(out) == 20 {
			break
		}
		if strings.Contains(c, "@") {
			continue
		}
		if len(c) > 120 {
			c = c[:120]
		}
		out = append(out, c)
	}
	return out
}

// fail answers the request with the problem err is, and logs the cause of a server fault under the request id.
func (a *API) fail(w http.ResponseWriter, r *http.Request, err error) {
	p := classify(err)
	if !p.expected {
		a.logFault(r.Context(), r, err)
	}
	if p.code == codeBusy {
		w.Header().Set("Retry-After", "1")
	}
	if p.retryAfter != "" {
		w.Header().Set("Retry-After", p.retryAfter)
	}
	if p.code == codeAuthUnavailable {
		w.Header().Set("Retry-After", authRetryAfter)
	}
	httpapi.WriteError(w, r, p.status, p.code, messages[p.code], p.details...)
}

// refuseRequest answers a request that is wrong in a way the API itself found (a body, a header or a parameter), with a code and the reason as a word or a short sentence of the API's own.
func (a *API) refuseRequest(w http.ResponseWriter, r *http.Request, status int, code, reason string) {
	httpapi.WriteError(w, r, status, code, messages[code], "reason", reason)
}

// logFault logs why a request became a 500: the error's text with anything address-shaped taken out, and the SQLSTATE and constraint name of a database error. Never the request, a header, a
// body, or the token.
func (a *API) logFault(ctx context.Context, r *http.Request, err error) {
	attrs := []any{"error", addressLike.ReplaceAllString(err.Error(), "[address]"), "method", r.Method, "path", r.URL.Path}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		attrs = append(attrs, "sqlstate", pe.Code, "constraint", pe.ConstraintName)
	}
	if ctx.Err() != nil {
		a.log.InfoContext(ctx, "request ended before the work did", attrs...)
		return
	}
	a.log.ErrorContext(ctx, "request failed", attrs...)
}
