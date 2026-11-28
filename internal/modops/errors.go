package modops

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/coldmail-platform/platform/internal/modclient"
)

// Reason is the CLOSED set of things an administrator is ever told about a failed module call (Docs/phase-7-spec.md, decision 14). Whatever the module said (its message, its details, its
// request id, a response body) is read here, mapped to one of these words and DROPPED: nothing of a module's text leaves this package, so nothing of it can reach a response, a log line or an
// audit row.
type Reason string

const (
	// ReasonUnconfigured: this process has no URL or no operator token for the module.
	ReasonUnconfigured Reason = "unconfigured"
	// ReasonUnauthorized: the module refused OUR operator token (401 or 403): a wrong or revoked key, a configuration fault of the platform, never the administrator's.
	ReasonUnauthorized Reason = "unauthorized"
	// ReasonNotFound: the module answered 404 for a thing the caller named (an account, a pool, a dial).
	ReasonNotFound Reason = "not_found"
	// ReasonConflict: the module refused because of the state things are in (409, or a 422 whose detail is a conflict that is not the plain repeat of a lifecycle move).
	ReasonConflict Reason = "conflict"
	// ReasonInvalid: the module (or this package, before sending anything) refused a value; Error.Fields names which, in plain identifiers.
	ReasonInvalid Reason = "invalid"
	// ReasonUnavailable: the module could not be reached or said it is not ready (connection, DNS, 429, 502, 503, 504, paused).
	ReasonUnavailable Reason = "unavailable"
	// ReasonTimeout: no complete answer within the time allowed.
	ReasonTimeout Reason = "timeout"
	// ReasonFailed: anything else: a module fault (500), an answer that breaks the contract, a 404 where none can be meant, a write that could not be verified.
	ReasonFailed Reason = "failed"
)

// Reasons lists the closed set (a test pins that nothing else is ever produced).
func Reasons() []Reason {
	return []Reason{ReasonUnconfigured, ReasonUnauthorized, ReasonNotFound, ReasonConflict, ReasonInvalid, ReasonUnavailable, ReasonTimeout, ReasonFailed}
}

// FieldIssue names a field the module refused and, in one of a few fixed words, why. Both are identifiers, never the module's text.
type FieldIssue struct {
	Field string
	Why   string
}

// Error is the one error type of this package. It carries the module, the closed reason and (for ReasonInvalid) the plain field names; its text is a fixed sentence built from those.
type Error struct {
	Module modclient.Module
	Reason Reason
	// Fields is set for ReasonInvalid: at most five fields the module named, each a plain identifier with a word from a fixed set (whyWords); empty when the module named none usable.
	Fields []FieldIssue
	// Unverified is true for a write the module ACKNOWLEDGED (it answered success) and whose read back did not show the new value, or could not be made: the module may now hold the new value,
	// the old one or another, and the caller must not say it took effect.
	Unverified bool

	ordering bool // the module said config_ordering_violation
}

func (e *Error) Error() string {
	if e == nil {
		return "modops: <nil>"
	}
	s := "modops: "
	if e.Module != "" {
		s += string(e.Module) + ": "
	}
	s += string(e.Reason)
	if e.Unverified {
		s += " (not verified)"
	}
	return s
}

// ModuleReason is the closed word the audit store writes into the outcome row of a failed call (internal/admin.ClosedReason).
func (e *Error) ModuleReason() string { return string(e.Reason) }

// reasonSentinel makes errors.Is(err, ErrUnavailable) and its siblings true for an *Error of that reason.
type reasonSentinel Reason

func (r reasonSentinel) Error() string { return "modops: " + string(r) }

// Is is true for the sentinel of this error's reason.
func (e *Error) Is(target error) bool {
	r, ok := target.(reasonSentinel)
	return ok && e != nil && e.Reason == Reason(r)
}

// The sentinels, one per reason.
var (
	ErrUnconfigured error = reasonSentinel(ReasonUnconfigured)
	ErrUnauthorized error = reasonSentinel(ReasonUnauthorized)
	ErrNotFound     error = reasonSentinel(ReasonNotFound)
	ErrConflict     error = reasonSentinel(ReasonConflict)
	ErrInvalid      error = reasonSentinel(ReasonInvalid)
	ErrUnavailable  error = reasonSentinel(ReasonUnavailable)
	ErrTimeout      error = reasonSentinel(ReasonTimeout)
	ErrFailed       error = reasonSentinel(ReasonFailed)
)

// ReasonOf is the closed reason of err: the reason of the first *Error in its chain, ReasonTimeout for a context deadline, ReasonFailed for anything else. nil gives "".
func ReasonOf(err error) Reason {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ReasonTimeout
	}
	return ReasonFailed
}

func newError(m modclient.Module, r Reason) *Error { return &Error{Module: m, Reason: r} }

func invalid(m modclient.Module, field, why string) *Error {
	e := newError(m, ReasonInvalid)
	e.Fields = []FieldIssue{{Field: field, Why: why}}
	return e
}

// identifier is what a field name or a word must look like to be passed on: lower-case letters, digits and underscores, starting with a letter, at most 64 characters. Anything else (a space,
// a quote, a sentence) is dropped whole, so a module cannot get its own text into an answer through the details.
var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// valueType is what a dial's type may look like: a word (`integer`, `string`, `json`) or a word of a word (`array<string>`: module 2 and 3 name their list dials so). The first run against the real
// modules found every dial list refused for it (an identifier has no angle brackets).
var valueType = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}(<[a-z][a-z0-9_]{0,31}>)?$`)

// whyWords are the issue words the modules use in details[].issue (their own fixed vocabulary, additive-only); any other word becomes "invalid".
var whyWords = map[string]bool{
	"required": true, "out_of_range": true, "malformed": true, "not_found": true, "conflict": true, "duplicate": true, "forbidden_value": true, "ordering": true, "invalid": true,
}

// translate maps what modclient reported to the closed set. resource says whether a 404 can mean "no such thing": for a route that always exists on a module that serves it (a list, the
// health summary) a 404 means something else is answering (the admin surface is not mounted, or a proxy), which is a failure, not a missing resource. selfFlag, when not "", is the status flag a
// lifecycle verb moves ("paused", "quarantined", "disabled"): only a 422 conflict on THAT flag is the plain repeat of the verb, which the caller handles before this; any other 422 conflict is a
// state refusal (ReasonConflict).
func translate(m modclient.Module, err error, resource bool) *Error {
	if err == nil {
		return nil
	}
	var me *modclient.Error
	if !errors.As(err, &me) {
		if errors.Is(err, context.DeadlineExceeded) {
			return newError(m, ReasonTimeout)
		}
		return newError(m, ReasonFailed)
	}
	e := newError(m, ReasonFailed)
	switch me.Kind {
	case modclient.Unavailable, modclient.Paused, modclient.RateLimited:
		e.Reason = ReasonUnavailable
	case modclient.Timeout:
		e.Reason = ReasonTimeout
	case modclient.NotFound:
		// only the module's OWN not_found envelope can mean "no such thing": a bare 404 is a wrong address or a proxy
		if resource && me.Enveloped {
			e.Reason = ReasonNotFound
		}
	case modclient.Refused:
		switch me.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			e.Reason = ReasonUnauthorized
		case http.StatusConflict:
			e.Reason = ReasonConflict
		case http.StatusUnprocessableEntity:
			e.Reason = ReasonInvalid
			for _, d := range me.Details {
				if d.Issue == "conflict" {
					e.Reason = ReasonConflict
				}
			}
			if e.Reason == ReasonInvalid {
				e.Fields = fieldsOf(me)
			}
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
			e.Reason = ReasonInvalid
			e.ordering = me.Code == "config_ordering_violation"
			e.Fields = fieldsOf(me)
		}
	case modclient.Invalid:
		e.Reason = ReasonInvalid
	case modclient.Canceled:
		e.Reason = ReasonFailed
	}
	return e
}

// fieldsOf keeps the module's details[] whose field is a plain identifier, each with a word from the fixed set, at most five.
func fieldsOf(me *modclient.Error) []FieldIssue {
	var out []FieldIssue
	for _, d := range me.Details {
		if len(out) == 5 {
			break
		}
		if !identifier.MatchString(d.Field) {
			continue
		}
		why := d.Issue
		if !whyWords[why] {
			why = "invalid"
		}
		out = append(out, FieldIssue{Field: d.Field, Why: why})
	}
	return out
}

// detail is the module's details[] of a refusal, for the lifecycle repeat test.
func detailsOf(err error) (details []modclient.Detail, status int, ok bool) {
	var me *modclient.Error
	if errors.As(err, &me) {
		return me.Details, me.Status, true
	}
	return nil, 0, false
}

// cleanText returns s with control characters removed and at most max runes: module data that is shown to an administrator (an address, a pool's name, a dial's description) passes through
// it, so a value cannot carry a terminal escape or a megabyte.
func cleanText(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			continue
		}
		if n == max {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
