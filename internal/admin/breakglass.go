package admin

// THE MODULE 3 CREDENTIAL BREAK-GLASS (Phase 7, chunk C9; Docs/phase-7-spec.md, decision 16): the audit half of it. The route, the gates and the module call are in internal/breakglass and internal/adminapi; this
// file is the one place the break-glass writes platform.admin_audit, so that the rows have one shape and the same two walls as every other admin action: the call runs in Store.Tx (a disabled or unknown admin gets
// ErrNotAdmin and nothing is written) and WriteAuditIn refuses a row for an admin who was disabled after the call began (the database's own trigger, platform.admin_audit_require_active_admin).
//
// THREE ROWS MAY EXIST FOR ONE REVEAL, all with the action `m3.break_glass.reveal`, target_type `m3_account`, target_id the account id, target_user_id the account's owner and the administrator's own reason:
//
//	outcome "requested"  written FIRST, in its own committed transaction, before the module is asked for anything: if it cannot be written nothing is asked of the module (503 audit_unavailable);
//	outcome "revealed"   written after the module answered and BEFORE the secret is put into the response: if it cannot be written the secret is dropped and never shown (fail closed);
//	outcome "failed"     written when the module did not answer with the credentials; `failure` then holds one lowercase word from the break-glass's closed set (unavailable, timeout, refused, unsupported, ...).
//
// WHAT THE ROW NEVER HOLDS. The details are `{account_id, outcome}` (and `failure` on a failed row): ids and one closed word. Not the secret, not the SMTP username, not the SMTP host, not the reason the module
// answered with: the method takes none of them as an argument, so a caller cannot put one in. (The administrator's reason is the row's `reason` column, which is the administrator's own text by design.)

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
)

// The action and the target type of every break-glass row, and the three outcomes.
const (
	BreakGlassAction     = "m3.break_glass.reveal"
	BreakGlassTargetType = "m3_account"

	BreakGlassRequested = "requested"
	BreakGlassRevealed  = "revealed"
	BreakGlassFailed    = "failed"
)

var (
	bgUUID    = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	bgFailure = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)
)

// BreakGlassAudit is one break-glass audit row before it is written.
type BreakGlassAudit struct {
	AccountID   string // module 3's account id (a uuid)
	OwnerUserID string // the account's owner, public.users.id (a uuid): the row's target_user_id
	Reason      string // the administrator's reason, 3 to 500 characters (CleanReason is applied here too)
	Outcome     string // BreakGlassRequested, BreakGlassRevealed or BreakGlassFailed
	Failure     string // only with BreakGlassFailed: one lowercase word (letters and underscores, at most 32), never text of a module
}

// AuditBreakGlass writes one break-glass audit row in its own transaction, after checking inside it that adminID is an active administrator (Store.Tx). Its refusals: ErrReasonRequired (the reason is not
// 3 to 500 characters), a validation error naming `account_id`, `owner_user_id`, `outcome` or `failure` (nothing is written), ErrNotAdmin (the admin is not active), and ErrAuditUnavailable (any
// other failure of the insert or the commit: the caller must then act as if nothing could be recorded, which for the break-glass means the module is not asked and a secret is not shown).
func (s *Store) AuditBreakGlass(ctx context.Context, adminID string, e BreakGlassAudit) error {
	reason, err := CleanReason(e.Reason)
	if err != nil {
		return err
	}
	switch {
	case !bgUUID.MatchString(e.AccountID):
		return Invalid("account_id", "malformed")
	case !bgUUID.MatchString(e.OwnerUserID):
		return Invalid("owner_user_id", "malformed")
	case e.Outcome != BreakGlassRequested && e.Outcome != BreakGlassRevealed && e.Outcome != BreakGlassFailed:
		return Invalid("outcome", "unknown")
	case e.Outcome == BreakGlassFailed && !bgFailure.MatchString(e.Failure):
		return Invalid("failure", "malformed")
	case e.Outcome != BreakGlassFailed && e.Failure != "":
		return Invalid("failure", "only_with_a_failed_outcome")
	}
	details := map[string]any{"account_id": e.AccountID, "outcome": e.Outcome}
	if e.Failure != "" {
		details["failure"] = e.Failure
	}
	err = s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		return s.WriteAuditIn(ctx, tx, adminID, Audit{
			Type:         EntryAction,
			Action:       BreakGlassAction,
			TargetType:   BreakGlassTargetType,
			TargetID:     e.AccountID,
			TargetUserID: e.OwnerUserID,
			Reason:       reason,
			Details:      details,
		})
	})
	switch {
	case err == nil, errors.Is(err, ErrNotAdmin), errors.Is(err, ErrAuditUnavailable):
		return err
	}
	// The pool could not begin or commit (the database is down or the connection broke): the row was not written, and for this route that is the same fact as a refused insert. The text of the database
	// error stays reachable for the log (it was scrubbed of the connection string by Store.fail); the API maps the sentinel, so the client sees `audit_unavailable`, never a 500 and never that text.
	return fmt.Errorf("%w (%w)", ErrAuditUnavailable, err)
}
