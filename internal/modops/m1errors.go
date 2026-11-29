package modops

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/coldmail-platform/platform/internal/modclient"
)

// THE ERRORS OF MODULE 1'S OPERATOR API (Phase 8, chunk A5). Modules 2 and 3 fail with one of eight closed Reasons (errors.go) that the console words as `module_failed`; the console words module 1's operator
// failures more finely (a dial that needs a restart, a value the module refused, a move that was already made, a module that is busy or away), so module 1 has its own error type with its own closed set of
// stable codes. The module's message, its details (beyond plain field names and fixed issue words), its request id and its body are read here and dropped, exactly as for modules 2 and 3 (Docs/phase-7-spec.md,
// decision 14): the only thing of the module's own words that can survive is its stable `code`, and only when it is a plain identifier.

// The stable codes of an M1Error, as the console receives them (the codes of the admin API's error envelope, Docs/admin-api.md).
const (
	// M1CodeRestartRequired: the dial can only be changed by restarting module 1 (module 1's 422 `restart_required`).
	M1CodeRestartRequired = "restart_required"
	// M1CodeInvalidValue: the module refused a value or a field (400 `validation_failed`, or `config_ordering_violation`, which names the dial with the word `ordering`); Fields names which.
	M1CodeInvalidValue = "invalid_value"
	// M1CodeAlreadyInState: the move is a repeat, or not possible from the state the node or dial is in (module 1's 422 `unprocessable`: nothing was written); Fields names the flag with the word `conflict`.
	M1CodeAlreadyInState = "already_in_state"
	// M1CodeModuleUnavailable: module 1 did not answer, answered 5xx, timed out, or said it cannot do this now (503 `unavailable`: for example a re-audit when no health watcher runs).
	M1CodeModuleUnavailable = "module_unavailable"
	// M1CodeRateLimited: module 1's operator rate limit (429).
	M1CodeRateLimited = "rate_limited"
	// M1CodeNotFound: module 1 has no such node or dial.
	M1CodeNotFound = "not_found"
	// M1CodeModuleError: anything else: a refusal of the platform's own key, an idempotency key reused, an answer that breaks the contract, a write that could not be verified. ModuleCode carries the module's
	// stable code when it sent one.
	M1CodeModuleError = "module_error"
)

// M1Codes lists the closed set (a test pins that nothing else is ever produced).
func M1Codes() []string {
	return []string{M1CodeRestartRequired, M1CodeInvalidValue, M1CodeAlreadyInState, M1CodeModuleUnavailable, M1CodeRateLimited, M1CodeNotFound, M1CodeModuleError}
}

// M1Error is the one error type of the module 1 operator client. Its text is a fixed sentence built from the code; it never carries the module's words, the operator key, a value or an address.
type M1Error struct {
	// Code is one of M1Codes.
	Code string
	// Fields is set for invalid_value and already_in_state: at most five fields the module named, each a plain identifier with a word of the fixed set (whyWords).
	Fields []FieldIssue
	// ModuleCode is the module's own stable code (`unauthenticated`, `idempotency_key_reused`, ...) when it sent one in the identifier alphabet; "" otherwise. Only module_error carries it to the console.
	ModuleCode string
	// Unverified is true for a write the module ACKNOWLEDGED and whose answer (or read back) did not show the change that was asked: the module may now hold the new state, the old one or another, and the
	// caller must not say it took effect.
	Unverified bool
}

func (e *M1Error) Error() string {
	if e == nil {
		return "modops: m1: <nil>"
	}
	s := "modops: m1: " + e.Code
	if e.Unverified {
		s += " (not verified)"
	}
	return s
}

// ModuleReason is the closed word the audit store writes into the outcome row of a failed call (internal/admin.ClosedReason): the code.
func (e *M1Error) ModuleReason() string { return e.Code }

// NoChange says that the module changed nothing and nothing is wrong: the move was a repeat of one already made (internal/admin writes the outcome `unchanged`, not `failed`).
func (e *M1Error) NoChange() bool { return e != nil && e.Code == M1CodeAlreadyInState }

func newM1Error(code string) *M1Error { return &M1Error{Code: code} }

func m1Invalid(field, why string) *M1Error {
	e := newM1Error(M1CodeInvalidValue)
	e.Fields = []FieldIssue{{Field: field, Why: why}}
	return e
}

func m1Unverified() *M1Error {
	e := newM1Error(M1CodeModuleError)
	e.Unverified = true
	return e
}

// M1CodeOf is the code of err: the code of the first *M1Error in its chain, module_unavailable for a context deadline, module_error for anything else. nil gives "".
func M1CodeOf(err error) string {
	if err == nil {
		return ""
	}
	var e *M1Error
	if errors.As(err, &e) {
		return e.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return M1CodeModuleUnavailable
	}
	return M1CodeModuleError
}

// moduleCodeRe is what a module's own code must look like to be passed on: lower-case words and underscores.
var moduleCodeRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// translateM1 maps what modclient reported to the closed set of M1Error codes. resource says whether a 404 can mean "no such node or dial": for a list route a 404 means module 1's operator API is not
// mounted at all (it answers the ordinary not-found for every /v1/admin/ path while it holds no operator key), which is the module's configuration and not a missing thing.
func translateM1(err error, resource bool) *M1Error {
	if err == nil {
		return nil
	}
	var me *modclient.Error
	if !errors.As(err, &me) {
		if errors.Is(err, context.DeadlineExceeded) {
			return newM1Error(M1CodeModuleUnavailable)
		}
		return newM1Error(M1CodeModuleError)
	}
	e := newM1Error(M1CodeModuleError)
	if moduleCodeRe.MatchString(me.Code) {
		e.ModuleCode = me.Code
	}
	switch me.Kind {
	case modclient.Unavailable, modclient.Paused, modclient.Timeout, modclient.Internal, modclient.Canceled:
		e.Code, e.ModuleCode = M1CodeModuleUnavailable, ""
	case modclient.RateLimited:
		e.Code, e.ModuleCode = M1CodeRateLimited, ""
	case modclient.NotFound:
		// only the module's OWN not_found envelope can mean "no such thing": a bare 404 is a wrong address or a proxy
		if resource && me.Enveloped {
			e.Code, e.ModuleCode = M1CodeNotFound, ""
		}
	case modclient.Refused:
		switch me.Status {
		case http.StatusUnprocessableEntity:
			switch {
			case me.Code == "restart_required":
				e.Code, e.ModuleCode = M1CodeRestartRequired, ""
			case me.Code == "unprocessable" || hasConflict(me.Details):
				e.Code, e.ModuleCode = M1CodeAlreadyInState, ""
				e.Fields = fieldsOf(me)
			}
		case http.StatusBadRequest:
			if me.Code == "validation_failed" || me.Code == "config_ordering_violation" {
				e.Code, e.ModuleCode = M1CodeInvalidValue, ""
				e.Fields = fieldsOf(me)
			}
		}
	}
	return e
}

func hasConflict(details []modclient.Detail) bool {
	for _, d := range details {
		if d.Issue == "conflict" {
			return true
		}
	}
	return false
}
