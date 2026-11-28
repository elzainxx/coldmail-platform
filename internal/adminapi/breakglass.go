package adminapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coldmail-platform/platform/internal/breakglass"
)

// THE MODULE 3 CREDENTIAL BREAK-GLASS ROUTE (Phase 7, chunk C9; Docs/phase-7-spec.md, decision 16): POST /v1/admin/m3/break-glass.
//
// This file is the HTTP half and nothing else. Every rule (a fresh code, a reason, the typed confirmation, the account's existence, the audit row first, the second row before the secret is let go) is
// internal/breakglass's, in the order its package comment lists, so that nothing here can skip a gate or reorder them; the handler reads the body, hands over the administrator and the time of the
// token's latest TOTP verification, and writes what comes back.
//
// WHAT IS SPECIAL ABOUT THE ANSWER. The success body holds the SMTP password of somebody's mailbox. It is:
//   - written ONCE, by this handler, from a byte slice that is overwritten as soon as the write returns (what Go cannot guarantee about memory is on breakglass.Revealed);
//   - marked `Cache-Control: no-store, no-cache` and `Pragma: no-cache` (every answer of this route, refusals too, so nothing about a reveal is kept by a browser or a proxy);
//   - never logged: the handler logs nothing about the request but the words below, and the secret is never in a variable that is formatted, wrapped in an error or handed to a logger.
//
// A route with no `Deps.BreakGlass` (the service is not built here: module 3 is not configured, or the process is a test) answers 503 `module_unconfigured`, never a panic and never a reveal.

// BreakGlass is what the break-glass route asks of internal/breakglass. *breakglass.Service satisfies it.
type BreakGlass interface {
	Reveal(ctx context.Context, in breakglass.Request) (*breakglass.Revealed, error)
}

var _ BreakGlass = (*breakglass.Service)(nil)

func breakGlassMissing(b BreakGlass) bool {
	if b == nil {
		return true
	}
	s, ok := b.(*breakglass.Service)
	return ok && s == nil
}

func init() { registerMapper(breakGlassMapper) }

// breakGlassMapper maps the two errors of internal/breakglass that the generic table does not know: a stale second factor (403 `mfa_stale`) and a module failure (502 `module_failed`, with the module's name
// and ONE word of the closed set, never the module's text, its status or its request id: those are in the log). Everything else the service returns is an error of internal/admin (reason, validation,
// not found, audit unavailable, not an admin), which the generic table already maps.
func breakGlassMapper(err error) (Mapped, bool) {
	var me *breakglass.ModuleError
	switch {
	case errors.Is(err, breakglass.ErrMFAStale):
		return Mapped{Code: codeMFAStale}, true
	case errors.As(err, &me):
		return Mapped{Code: codeModuleFailed, Details: []any{"module", "m3", "reason", me.Reason}}, true
	}
	return Mapped{}, false
}

// breakGlassBody is the request: three members, an unknown one is refused (readJSON).
type breakGlassBody struct {
	AccountID string `json:"account_id"`
	Reason    string `json:"reason"`
	Confirm   string `json:"confirm"`
}

// noCache marks the answer as one that nothing may keep.
func noCache(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store, no-cache")
	w.Header().Set("Pragma", "no-cache")
}

func (a *API) breakGlass(w http.ResponseWriter, r *http.Request, p principal) {
	noCache(w)
	if breakGlassMissing(a.deps.BreakGlass) {
		a.reply(w, r, codeModuleUnconfig, "module", "m3")
		return
	}
	var body breakGlassBody
	if !a.readJSON(w, r, &body) {
		return
	}
	// The time of the latest TOTP verification in THIS token (the zero time when it has none: the service treats that as stale). Nothing is remembered between requests: the next reveal is judged by the
	// token it brings.
	var totpAt time.Time
	if t, ok := p.Claims.LastTOTP(); ok {
		totpAt = t
	}
	rev, err := a.deps.BreakGlass.Reveal(r.Context(), breakglass.Request{
		AdminID:   p.AdminID,
		AdminName: p.DisplayName,
		AccountID: body.AccountID,
		Confirm:   body.Confirm,
		Reason:    body.Reason,
		TOTPAt:    totpAt,
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	// rev holds the credentials from here to the end of this function. The body is built into a slice of exactly its size and both are overwritten when the write is done, whatever happens to it.
	defer rev.Wipe()
	out := rev.JSON()
	defer breakglass.Wipe(out)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(out); err != nil {
		// the connection broke while the answer was written: fixed words only (the error text of a network error names addresses, and nothing here may name the credentials)
		a.log.WarnContext(r.Context(), "break-glass answer was not delivered")
	}
}
