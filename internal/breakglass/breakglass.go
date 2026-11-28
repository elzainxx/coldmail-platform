// Package breakglass is the module 3 credential break-glass (Phase 7, chunk C9; Docs/phase-7-spec.md, decisions 14 and 16): the one way an administrator can read a connected mailbox's SMTP credentials,
// and the most dangerous thing the admin console does. Everything here is arranged so that the credential can be read only deliberately, only after it has been written down that it is about to be, and
// only once.
//
// THE GATES. Service.Reveal runs seven checks, in this order, each with its own error, and asks module 3 for NOTHING until the sixth has been written to the database:
//
//  1. the caller is an active administrator with a second factor (the admin API's middleware, before this package is reached; the audit store checks the admin row again inside its own transaction);
//  2. FRESH MFA: the token's latest TOTP verification is at most Config.MFAFresh old by this process's clock (ErrMFAStale otherwise; a token with no TOTP entry at all counts as stale);
//  3. REASON: 3 to 500 characters (admin.ErrReasonRequired);
//  4. SECOND CONFIRMATION: the confirmation text equals the account id, exactly (a validation error naming `confirm`);
//  5. the account exists and is module 3's: module 3's own admin API is asked (GET /v1/admin/accounts/{id}), which also yields the owner whose id goes in the audit row (admin.ErrNotFound);
//  6. AUDIT FIRST: the row `m3.break_glass.reveal` with outcome "requested" is committed (admin.Store.AuditBreakGlass); if that fails, admin.ErrAuditUnavailable and the module is not called;
//  7. only then the module's break-glass route is called; when it answers, the second row (outcome "revealed") is written BEFORE the secret is returned to the caller, and if that write fails the secret is
//     wiped and never shown. A module failure writes outcome "failed" and returns a *ModuleError.
//
// NOTHING IS KEPT. The Service holds no state between calls: no cache of a verification, a confirmation or a credential, so a second reveal needs its own fresh code and its own confirmation. The secret
// lives in a Revealed (revealed.go) that the caller wipes after writing the response; this package never logs it, never returns it in an error, never passes it to the audit store (the store's method takes
// no field to put it in) and never puts it in a struct that outlives the request. What Go cannot guarantee about memory is said on Revealed.
//
// THE MODULE'S CONTRACT (module 3, additive, off by default there: ADMIN_BREAK_GLASS=enabled): POST /v1/admin/accounts/{id}/break-glass with module 3's operator key as the Bearer token and
// {"reason": 3 to 500 characters, "requested_by": the administrator's display name, 1 to 100 characters, "requested_by_id": the administrator's id}; 200 {"account_id","user_id","smtp_host","smtp_port",
// "smtp_username","smtp_secret"}. A module that does not have the route (the flag is off) answers 404, which this package reports as the reason `unsupported`. Module 3 itself writes an
// `account_events` row (`credential_revealed`) BEFORE it decrypts; this package's audit row is the platform's own record of WHICH administrator asked.
package breakglass

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/logging"
)

// The bounds of Config.MFAFresh. They are the bounds of the dial PLATFORM_ADMIN_MFA_FRESH_SECONDS (internal/config: MinAdminMFAFreshSeconds and MaxAdminMFAFreshSeconds), pinned equal by a test.
const (
	MinMFAFresh = 30 * time.Second
	MaxMFAFresh = 600 * time.Second
)

// DefaultMFAFresh is the dial's default, 120 seconds.
const DefaultMFAFresh = 120 * time.Second

// maxClockSkew is how far in the future a verification time may be and still count as "just now": GoTrue's clock and this process's may differ by a few seconds. A time further ahead than this is not a
// verification that happened, it is a token this process should not trust for a step-up, so it counts as stale (fail closed).
const maxClockSkew = 30 * time.Second

// The closed set of Reasons a module failure is reported with: `module_failed` carries one of these words and nothing of the module's own text.
const (
	// ReasonUnavailable: the module could not be reached or said it is not ready (a refused connection, a 502/503/504, paused, rate limited).
	ReasonUnavailable = "unavailable"
	// ReasonTimeout: no complete answer in time.
	ReasonTimeout = "timeout"
	// ReasonRefused: the module understood and said no (400, 401, 403, 409, 410, 413, 422): a wrong or revoked operator key, an account with no credential to give.
	ReasonRefused = "refused"
	// ReasonUnsupported: the module has no such route (404): the break-glass is switched off in module 3 (ADMIN_BREAK_GLASS), or this module 3 predates it.
	ReasonUnsupported = "unsupported"
	// ReasonContract: the module answered something that is not the documented answer (wrong shape, wrong type, another account's id).
	ReasonContract = "contract"
	// ReasonInternal: the module failed on its own (a 5xx other than the unavailable ones), or the platform could not make the request.
	ReasonInternal = "internal"
)

// Reasons lists the closed set, for the documentation test and the admin API's tests.
func Reasons() []string {
	return []string{ReasonUnavailable, ReasonTimeout, ReasonRefused, ReasonUnsupported, ReasonContract, ReasonInternal}
}

// failureCanceled is the failure word of an audit row for a reveal that was dropped because the caller went away after module 3 had answered: the secret was never shown.
const failureCanceled = "canceled"

// The refusals of the package beside the admin store's own (admin.ErrReasonRequired, admin.ErrNotFound, admin.ErrAuditUnavailable, admin.ErrNotAdmin, validation errors).
var (
	// ErrMFAStale: the latest TOTP verification of the token is older than the window, or there is none. The API answers 403 `mfa_stale`; the screen asks for a new code.
	ErrMFAStale = errors.New("breakglass: a code entered a moment ago is required")
)

// ModuleError is a failure of module 3 (or of reaching it) with one word from the closed set. Its text is fixed: it never carries a module's own text, a URL, an id or the key.
type ModuleError struct {
	// Reason is one of Reasons().
	Reason string
	// Status is the HTTP status module 3 answered with, 0 when there was no answer. For the log only; the API never sends it.
	Status int
	// Code is module 3's own error code when it sent an envelope, restricted by modclient to a short safe alphabet. For the log only.
	Code string
	// RequestID is module 3's request id when it sent one: what an operator greps for in the module's log. For the log only.
	RequestID string
}

// Error is a fixed sentence per reason.
func (e *ModuleError) Error() string {
	return "breakglass: module 3 could not do this (" + e.Reason + ")"
}

// Request is one reveal.
type Request struct {
	// AdminID is the administrator's id (platform.admins.id); AdminName their display name, sent to module 3 as `requested_by` (cut to 100 characters).
	AdminID   string
	AdminName string
	// AccountID is module 3's account id, in the canonical lower-case form; Confirm is what the administrator typed to confirm it and must equal AccountID exactly.
	AccountID string
	Confirm   string
	// Reason is the administrator's reason, as typed (CleanReason is applied).
	Reason string
	// TOTPAt is the time of the latest TOTP verification in the administrator's token (auth.Claims.LastTOTP); the zero time means the token has none.
	TOTPAt time.Time
}

// RevealIn is what module 3's route takes.
type RevealIn struct {
	Reason        string // 3 to 500 characters
	RequestedBy   string // the administrator's display name, 1 to 100 characters
	RequestedByID string // the administrator's id (a uuid)
}

// Account is what module 3's admin API says about an account: that it exists and whose it is.
type Account struct {
	ID     string
	UserID string
}

// Module is module 3 as the break-glass needs it. NewM3 is the real one; the tests use fakes.
type Module interface {
	// Account asks module 3 whether the account exists. admin.ErrNotFound when it does not; a *ModuleError when it could not say.
	Account(ctx context.Context, accountID string) (Account, error)
	// Reveal asks for the credentials. A *ModuleError on any failure; on success the Revealed holds the secret and the caller must Wipe it.
	Reveal(ctx context.Context, accountID string, in RevealIn) (*Revealed, error)
}

// Auditor writes the break-glass audit rows. *admin.Store satisfies it.
type Auditor interface {
	AuditBreakGlass(ctx context.Context, adminID string, e admin.BreakGlassAudit) error
}

var _ Auditor = (*admin.Store)(nil)

// Config is what the Service is built from.
type Config struct {
	Module Module
	Audit  Auditor
	// MFAFresh is how old the latest TOTP verification may be (PLATFORM_ADMIN_MFA_FRESH_SECONDS), from MinMFAFresh to MaxMFAFresh; 0 means DefaultMFAFresh.
	MFAFresh time.Duration
	// Now is the clock the verification's age is judged by; nil means time.Now. Tests inject one.
	Now func() time.Time
	// Log receives one line per refusal and per module failure, with fixed words and ids only; nil discards.
	Log *slog.Logger
}

// Service runs the gates. It holds no state that changes after New.
type Service struct {
	module Module
	audit  Auditor
	fresh  time.Duration
	now    func() time.Time
	log    *slog.Logger
}

// New builds the Service. A missing dependency or a window outside the dial's bounds is a wiring bug and an error at start-up.
func New(c Config) (*Service, error) {
	switch {
	case isNil(c.Module):
		return nil, errors.New("breakglass.New: no module 3 client")
	case isNil(c.Audit):
		return nil, errors.New("breakglass.New: no audit writer")
	}
	fresh := c.MFAFresh
	if fresh == 0 {
		fresh = DefaultMFAFresh
	}
	if fresh < MinMFAFresh || fresh > MaxMFAFresh {
		return nil, errors.New("breakglass.New: the MFA freshness window must be 30 to 600 seconds")
	}
	now := c.Now
	if now == nil {
		now = time.Now
	}
	log := c.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{module: c.Module, audit: c.Audit, fresh: fresh, now: now, log: logging.Contextual(log)}, nil
}

func isNil(v any) bool {
	switch p := v.(type) {
	case nil:
		return true
	case *M3:
		return p == nil
	case *admin.Store:
		return p == nil
	}
	return false
}

// MFAFresh is the window the Service judges a verification by.
func (s *Service) MFAFresh() time.Duration { return s.fresh }

// checkFresh is gate 2.
func (s *Service) checkFresh(at time.Time) error {
	if at.IsZero() {
		return ErrMFAStale
	}
	age := s.now().Sub(at)
	if age > s.fresh || age < -maxClockSkew {
		return ErrMFAStale
	}
	return nil
}

// Reveal runs the gates of the package comment in their order and returns the credentials. On ANY error the Revealed is nil and nothing secret was kept. The caller must Wipe the Revealed it gets.
func (s *Service) Reveal(ctx context.Context, in Request) (*Revealed, error) {
	if in.AdminID == "" {
		return nil, admin.ErrNotAdmin
	}
	// 2. fresh MFA
	if err := s.checkFresh(in.TOTPAt); err != nil {
		s.refused(ctx, "mfa_stale")
		return nil, err
	}
	// 3. the reason
	reason, err := admin.CleanReason(in.Reason)
	if err != nil {
		s.refused(ctx, "reason_required")
		return nil, err
	}
	// 4. the second confirmation: the account id typed again, exactly; and the id must be one module 3 could have (a canonical lower-case uuid, so that what is confirmed, what is asked and what is audited are
	// one string)
	if in.Confirm != in.AccountID {
		s.refused(ctx, "confirm_mismatch")
		return nil, admin.Invalid("confirm", "does_not_match")
	}
	if !canonicalUUID(in.AccountID) {
		s.refused(ctx, "account_id_malformed")
		return nil, admin.Invalid("account_id", "malformed")
	}
	// 5. the account exists and is module 3's: module 3 is asked, and it names the owner
	acct, err := s.module.Account(ctx, in.AccountID)
	if err != nil {
		if errors.Is(err, admin.ErrNotFound) {
			s.refused(ctx, "account_unknown")
			return nil, admin.ErrNotFound
		}
		me := asModuleError(err)
		s.moduleFailed(ctx, "lookup", me)
		return nil, me
	}
	if acct.ID != in.AccountID || !canonicalUUID(acct.UserID) {
		me := &ModuleError{Reason: ReasonContract}
		s.moduleFailed(ctx, "lookup", me)
		return nil, me
	}
	// 6. AUDIT FIRST: the row is committed before module 3 is asked for anything
	entry := admin.BreakGlassAudit{AccountID: in.AccountID, OwnerUserID: acct.UserID, Reason: reason}
	entry.Outcome = admin.BreakGlassRequested
	if err := s.audit.AuditBreakGlass(ctx, in.AdminID, entry); err != nil {
		s.auditFailed(ctx, "requested", err)
		return nil, auditError(err)
	}
	// 7. the module. The caller's context ends the call; the rows after it are written under a context that outlives the caller (a request that went away must not leave the trail unfinished).
	rev, err := s.module.Reveal(ctx, in.AccountID, RevealIn{Reason: reason, RequestedBy: displayName(in.AdminName, in.AdminID), RequestedByID: in.AdminID})
	if err != nil {
		me := asModuleError(err)
		s.moduleFailed(ctx, "reveal", me)
		s.outcome(ctx, in.AdminID, entry, admin.BreakGlassFailed, me.Reason)
		return nil, me
	}
	switch {
	case rev == nil || !rev.HasSecret() || rev.AccountID != in.AccountID || !strings.EqualFold(rev.UserID, acct.UserID):
		// another account's answer, or an answer without the credential: never shown
		rev.Wipe()
		me := &ModuleError{Reason: ReasonContract}
		s.moduleFailed(ctx, "reveal", me)
		s.outcome(ctx, in.AdminID, entry, admin.BreakGlassFailed, me.Reason)
		return nil, me
	case ctx.Err() != nil:
		// the caller went away while the module was answering: nobody is there to be shown it, so it is not shown and the row says so
		rev.Wipe()
		s.outcome(ctx, in.AdminID, entry, admin.BreakGlassFailed, failureCanceled)
		return nil, &ModuleError{Reason: ReasonUnavailable}
	}
	// the second row, BEFORE the secret leaves this function: if the trail cannot be completed the secret is dropped (fail closed)
	if err := s.writeOutcome(ctx, in.AdminID, entry, admin.BreakGlassRevealed, ""); err != nil {
		rev.Wipe()
		s.auditFailed(ctx, "revealed", err)
		return nil, auditError(err)
	}
	return rev, nil
}

// outcome writes the closing row of a reveal that did not end in a secret being shown. Its failure is logged and nothing more: there is no secret to protect and the real failure is what the caller must hear.
func (s *Service) outcome(ctx context.Context, adminID string, e admin.BreakGlassAudit, outcome, failure string) {
	if err := s.writeOutcome(ctx, adminID, e, outcome, failure); err != nil {
		s.auditFailed(ctx, outcome, err)
	}
}

func (s *Service) writeOutcome(ctx context.Context, adminID string, e admin.BreakGlassAudit, outcome, failure string) error {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	e.Outcome, e.Failure = outcome, failure
	return s.audit.AuditBreakGlass(wctx, adminID, e)
}

// auditError maps what the audit writer returned to the two answers the API has for it: the administrator is no longer active (ErrNotAdmin), or the record could not be written
// (ErrAuditUnavailable). Anything else the writer says (a validation error would be this package's own bug) is the second: nothing is recorded, so nothing is done.
func auditError(err error) error {
	if errors.Is(err, admin.ErrNotAdmin) {
		return admin.ErrNotAdmin
	}
	return admin.ErrAuditUnavailable
}

// asModuleError makes any error from the Module a *ModuleError with a reason of the closed set.
func asModuleError(err error) *ModuleError {
	var me *ModuleError
	if errors.As(err, &me) && validReason(me.Reason) {
		return me
	}
	return &ModuleError{Reason: ReasonInternal}
}

func validReason(r string) bool {
	for _, k := range Reasons() {
		if r == k {
			return true
		}
	}
	return false
}

// displayName is what module 3 is told as `requested_by`: the administrator's display name cut to 100 characters, the id when the name is blank.
func displayName(name, id string) string {
	// a control character (a newline in a stored name) becomes a space: module 3 takes one clean line
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, name))
	if name == "" {
		return id
	}
	if utf8.RuneCountInString(name) > 100 {
		r := []rune(name)
		name = strings.TrimSpace(string(r[:100]))
	}
	return name
}

// canonicalUUID is the form module 3 is asked in and the audit row is written in: lower-case hex, hyphenated 8-4-4-4-12.
func canonicalUUID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		switch i {
		case 8, 13, 18, 23:
			if b != '-' {
				return false
			}
		default:
			if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
				return false
			}
		}
	}
	return true
}

// ---- logging: fixed words and ids only ------------------------------------------------------------------------------------

func (s *Service) refused(ctx context.Context, gate string) {
	s.log.InfoContext(ctx, "break-glass refused", "gate", gate)
}

func (s *Service) moduleFailed(ctx context.Context, step string, e *ModuleError) {
	s.log.WarnContext(ctx, "break-glass module call failed", "step", step, "reason", e.Reason, "module_status", e.Status, "module_code", e.Code, "module_request_id", e.RequestID)
}

func (s *Service) auditFailed(ctx context.Context, outcome string, err error) {
	// the writer's error text is fixed words and a scrubbed database error: no value of the request is in it
	s.log.ErrorContext(ctx, "break-glass audit row could not be written", "outcome", outcome, "error", err.Error())
}
