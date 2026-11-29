package admin

// ADMINISTRATOR MANAGEMENT (Phase 8, A2; Docs/phase-8-spec.md, decision 3; Docs/admin-api.md). An administrator makes an existing user an administrator and gives them a one-time enrolment code, issues a new
// code to an administrator who lost their authenticator (which removes the registered factor and revokes the sessions: the recovery path), and switches an administrator off. Every action is ONE transaction
// that begins with Tx (an active administrator with a live session), does its work, and ends with its audit row through the one writer (WriteAuditIn): when the row cannot be written the action is not done.
//
// THE CODE IS RETURNED ONCE. It is made here (internal/enrolcode: 128 bits from crypto/rand), only its SHA-256 is written, and the caller gets the text in IssuedCode once, to put in the answer. It is NEVER in
// the audit row (whose details hold ids, counts and an expiry), in an error, or in a log line (IssuedCode prints as a fixed word whatever the verb).
//
// platform.admins is written only by platform.admin_grant and platform.admin_deactivate (SECURITY DEFINER functions of platform_0024: the application holds SELECT on the table and nothing else). They take
// the table lock create-first-admin takes, judge the actor under it and refuse an administrator who switches themselves off, so two of them at once take turns and one active administrator always remains.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/enrolcode"
)

// The audit actions of this file (a closed list, with the rest of the admin actions in Docs/phase-7-spec.md and Docs/admin-api.md).
const (
	ActionAdminCreate     = "admin.create"
	ActionAdminCodeIssue  = "admin.enrolment_code.issue"
	ActionAdminDeactivate = "admin.deactivate"
)

// MaxDisplayNameBytes bounds an administrator's display name (the same bound as platform-migrate create-first-admin).
const MaxDisplayNameBytes = 200

// IssuedCode is an enrolment code as the one answer that shows it. It prints as a fixed word through every formatting verb and as a log value, so that a stray %v or slog attribute cannot leak it; only its
// fields, read by the handler that writes the JSON answer, hold the text.
type IssuedCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// String, GoString and LogValue say nothing of the code.
func (IssuedCode) String() string             { return "[enrolment code]" }
func (IssuedCode) GoString() string           { return "admin.IssuedCode{[enrolment code]}" }
func (IssuedCode) LogValue() slog.Value       { return slog.StringValue("[enrolment code]") }
func (IssuedCode) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte("[enrolment code]")) }

// ConflictError is ErrConflict with the closed word that says why; the API sends the word.
type ConflictError struct{ Reason string }

func (e *ConflictError) Error() string        { return "admin: conflict: " + e.Reason }
func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

func conflict(reason string) error { return &ConflictError{Reason: reason} }

// AdminEntry is one administrator as the list and the answers show them. It carries no code and no hash.
type AdminEntry struct {
	ID          string     `json:"id"`
	DisplayName string     `json:"display_name"`
	Email       string     `json:"email"`
	Active      bool       `json:"active"`
	HasFactor   bool       `json:"has_factor"`
	Pending     bool       `json:"enrolment_pending"` // a live code is waiting to be used
	Sessions    int        `json:"sessions"`          // live sessions (not revoked, not past their end)
	CreatedAt   time.Time  `json:"created_at"`
	DisabledAt  *time.Time `json:"disabled_at"`
}

const sqlAdminEntry = `SELECT a.id::text, a.display_name, u.email, a.disabled_at IS NULL, a.created_at, a.disabled_at,
	EXISTS (SELECT 1 FROM platform.admin_factors f WHERE f.admin_id = a.id AND f.verified_at IS NOT NULL AND f.removed_at IS NULL),
	EXISTS (SELECT 1 FROM platform.admin_enrolment_codes c WHERE c.admin_id = a.id AND c.used_at IS NULL AND c.superseded_at IS NULL AND c.expires_at > now()),
	(SELECT count(*) FROM platform.admin_sessions s WHERE s.admin_id = a.id AND s.revoked_at IS NULL AND s.expires_at > now())
	FROM platform.admins a JOIN platform.listable_users u ON u.id = a.id`

// maxAdminsListed bounds the list: an installation has a handful of administrators.
const maxAdminsListed = 500

func scanAdminEntry(row pgx.Row) (AdminEntry, error) {
	var e AdminEntry
	var n int64
	if err := row.Scan(&e.ID, &e.DisplayName, &e.Email, &e.Active, &e.CreatedAt, &e.DisabledAt, &e.HasFactor, &e.Pending, &n); err != nil {
		return AdminEntry{}, err
	}
	e.Sessions = int(n)
	return e, nil
}

// ListAdmins lists the administrators, active and not, oldest first: who they are, whether each has a registered authenticator, whether a code is waiting and how many sessions are live. Never a code.
func (s *Store) ListAdmins(ctx context.Context, adminID string) ([]AdminEntry, error) {
	var out []AdminEntry
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		rows, err := tx.Query(ctx, sqlAdminEntry+` ORDER BY a.created_at, a.id LIMIT $1`, maxAdminsListed)
		if err != nil {
			return s.fail(err)
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanAdminEntry(rows)
			if err != nil {
				return s.fail(err)
			}
			out = append(out, e)
		}
		return s.fail(rows.Err())
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func adminEntryIn(ctx context.Context, tx pgx.Tx, s *Store, id string) (AdminEntry, error) {
	e, err := scanAdminEntry(tx.QueryRow(ctx, sqlAdminEntry+` WHERE a.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return AdminEntry{}, ErrNotFound
	}
	if err != nil {
		return AdminEntry{}, s.fail(err)
	}
	return e, nil
}

// CleanDisplayName trims a display name and checks it: 1 to 200 bytes of valid text with no control character. "" is allowed by the caller that has a default.
func CleanDisplayName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > MaxDisplayNameBytes || !utf8.ValidString(s) {
		return "", Invalid("display_name", "invalid")
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", Invalid("display_name", "invalid")
		}
	}
	return s, nil
}

// issueCodeIn replaces whatever live code the administrator has with a new one and returns the new row's id and end: the old code is superseded at now(), the new one inserted, in the caller's transaction. The
// code's text is made by the caller and handed over only as its hash.
func (s *Store) issueCodeIn(ctx context.Context, tx pgx.Tx, issuerID, adminID, hash string, ttl time.Duration) (string, time.Time, error) {
	if _, err := tx.Exec(ctx, `UPDATE platform.admin_enrolment_codes SET superseded_at = now() WHERE admin_id = $1::uuid AND used_at IS NULL AND superseded_at IS NULL`, adminID); err != nil {
		return "", time.Time{}, s.fail(err)
	}
	var (
		id      string
		expires time.Time
	)
	err := tx.QueryRow(ctx, `INSERT INTO platform.admin_enrolment_codes (admin_id, code_hash, expires_at, issued_by)
		VALUES ($1::uuid, $2::text, now() + make_interval(secs => $3::double precision), $4::uuid) RETURNING id::text, expires_at`, adminID, hash, ttl.Seconds(), issuerID).Scan(&id, &expires)
	if err != nil {
		if pe, ok := pgErr(err); ok && pe.Code == "23505" { // two codes for one administrator at once: the other one won
			return "", time.Time{}, conflict("busy")
		}
		return "", time.Time{}, s.fail(err)
	}
	return id, expires, nil
}

// The bounds of an enrolment code's life (PLATFORM_ADMIN_ENROL_CODE_MINUTES): the table refuses more than 24 hours.
const (
	MinEnrolCodeTTL = time.Minute
	MaxEnrolCodeTTL = 24 * time.Hour
)

func checkCodeTTL(ttl time.Duration) error {
	if ttl < MinEnrolCodeTTL || ttl > MaxEnrolCodeTTL {
		return errors.New("admin: the enrolment code's life must be 1 minute to 24 hours")
	}
	return nil
}

// mapAdminPG turns the database's refusals of the administrator functions into the package's words.
func (s *Store) mapAdminPG(err error) error {
	pe, ok := pgErr(err)
	if !ok {
		return s.fail(err)
	}
	switch {
	case pe.Code == "23514" && pe.ConstraintName == "admin_is_active":
		return ErrNotAdmin
	case pe.Code == "23514" && pe.ConstraintName == "admin_grant_user_is_active", pe.Code == "P0002":
		return ErrNotFound
	case pe.Code == "23505" && pe.ConstraintName == "admins_pkey":
		return ErrAlreadyExists
	case pe.Code == "23514" && pe.ConstraintName == "admin_deactivate_not_oneself":
		return conflict("own_account")
	case pe.Code == "23514" && pe.ConstraintName == "admin_already_inactive":
		return conflict("already_inactive")
	}
	return s.fail(err)
}

// CreateAdminReq is the request of CreateAdmin.
type CreateAdminReq struct {
	UserID      string // the platform user to make an administrator: an existing, active user
	DisplayName string // the name their actions are recorded under; "" means their address
	Reason      string
}

// CreateAdminResult is what CreateAdmin gives back. Code is shown once: the handler writes it into the one answer and nothing else.
type CreateAdminResult struct {
	Admin       AdminEntry
	Reactivated bool // the user was an administrator who had been switched off: they are one again, with no registered factor
	Code        IssuedCode
}

// CreateAdmin makes an existing user an administrator and issues their first enrolment code (valid ttl), or switches a deactivated administrator on again (their registered factor and sessions are removed, and
// they get a new code). The user must exist and be active (ErrNotFound otherwise, and for the system user); one who already is an active administrator is ErrAlreadyExists. The audit row `admin.create` is written
// in the same transaction (details: the administrator's id, whether it was a reactivation and when the code ends; never the code).
func (s *Store) CreateAdmin(ctx context.Context, adminID string, req CreateAdminReq, ttl time.Duration) (CreateAdminResult, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return CreateAdminResult{}, err
	}
	var out CreateAdminResult
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		reason, err := CleanReason(req.Reason)
		if err != nil {
			return err
		}
		if err := checkCodeTTL(ttl); err != nil {
			return err
		}
		id, ok := userKey(req.UserID)
		if !ok {
			return ErrNotFound
		}
		var email string
		switch err := tx.QueryRow(ctx, `SELECT email FROM platform.listable_users WHERE id = $1::uuid AND is_active`, id).Scan(&email); {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return s.fail(err)
		}
		name := email
		if strings.TrimSpace(req.DisplayName) != "" {
			if name, err = CleanDisplayName(req.DisplayName); err != nil {
				return err
			}
		} else if name, err = CleanDisplayName(email); err != nil {
			return err
		}
		var reactivated bool
		if err := tx.QueryRow(ctx, `SELECT platform.admin_grant($1::uuid, $2::uuid, $3::text)`, a.ID, id, name).Scan(&reactivated); err != nil {
			return s.mapAdminPG(err)
		}
		if reactivated {
			// a switched-off administrator comes back with nothing: no authenticator, no session, no code of the old time
			if _, err := tx.Exec(ctx, `UPDATE platform.admin_factors SET removed_at = now() WHERE admin_id = $1::uuid AND removed_at IS NULL`, id); err != nil {
				return s.fail(err)
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.admin_sessions SET revoked_at = now() WHERE admin_id = $1::uuid AND revoked_at IS NULL`, id); err != nil {
				return s.fail(err)
			}
		}
		display, hash, err := enrolcode.New()
		if err != nil {
			return errors.New("admin: no random bytes for the enrolment code")
		}
		_, expires, err := s.issueCodeIn(ctx, tx, a.ID, id, hash, ttl)
		if err != nil {
			return err
		}
		if err := s.WriteAuditIn(ctx, tx, a.ID, Audit{Action: ActionAdminCreate, TargetType: "admin", TargetID: id, TargetUserID: id, Reason: reason,
			Details: map[string]any{"admin_id": id, "reactivated": reactivated, "code_expires_at": expires.UTC().Format(time.RFC3339)}}); err != nil {
			return err
		}
		entry, err := adminEntryIn(ctx, tx, s, id)
		if err != nil {
			return err
		}
		out = CreateAdminResult{Admin: entry, Reactivated: reactivated, Code: IssuedCode{Code: display, ExpiresAt: expires}}
		return nil
	})
	if err != nil {
		return CreateAdminResult{}, err
	}
	return out, nil
}

// IssueResult is what IssueEnrolmentCode gives back. Code is shown once.
type IssueResult struct {
	Admin           AdminEntry
	Code            IssuedCode
	FactorsRemoved  int
	SessionsRevoked int
}

// IssueEnrolmentCode issues a new code to an active administrator, which REMOVES their registered factors and revokes their sessions: the recovery path of a lost authenticator, and the only way an administrator
// who already has one can enrol another. An administrator never issues their own (ErrConflict, reason own_code, and the table refuses it too); an administrator who is switched off is ErrConflict (not_active).
// The audit row `admin.enrolment_code.issue` (details: the counts and the code's end, never the code) is written in the same transaction.
func (s *Store) IssueEnrolmentCode(ctx context.Context, adminID, targetID, reason string, ttl time.Duration) (IssueResult, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return IssueResult{}, err
	}
	var out IssueResult
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		why, err := CleanReason(reason)
		if err != nil {
			return err
		}
		if err := checkCodeTTL(ttl); err != nil {
			return err
		}
		id, ok := userKey(targetID)
		if !ok {
			return ErrNotFound
		}
		if id == a.ID {
			return conflict("own_code")
		}
		var disabled *time.Time
		switch err := tx.QueryRow(ctx, `SELECT disabled_at FROM platform.admins WHERE id = $1::uuid`, id).Scan(&disabled); {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return s.fail(err)
		}
		if disabled != nil {
			return conflict("not_active")
		}
		display, hash, err := enrolcode.New()
		if err != nil {
			return errors.New("admin: no random bytes for the enrolment code")
		}
		_, expires, err := s.issueCodeIn(ctx, tx, a.ID, id, hash, ttl)
		if err != nil {
			return err
		}
		fr, err := tx.Exec(ctx, `UPDATE platform.admin_factors SET removed_at = now() WHERE admin_id = $1::uuid AND removed_at IS NULL`, id)
		if err != nil {
			return s.fail(err)
		}
		sr, err := tx.Exec(ctx, `UPDATE platform.admin_sessions SET revoked_at = now() WHERE admin_id = $1::uuid AND revoked_at IS NULL`, id)
		if err != nil {
			return s.fail(err)
		}
		if err := s.WriteAuditIn(ctx, tx, a.ID, Audit{Action: ActionAdminCodeIssue, TargetType: "admin", TargetID: id, TargetUserID: id, Reason: why,
			Details: map[string]any{"admin_id": id, "code_expires_at": expires.UTC().Format(time.RFC3339), "factors_removed": fr.RowsAffected(), "sessions_revoked": sr.RowsAffected()}}); err != nil {
			return err
		}
		entry, err := adminEntryIn(ctx, tx, s, id)
		if err != nil {
			return err
		}
		out = IssueResult{Admin: entry, Code: IssuedCode{Code: display, ExpiresAt: expires}, FactorsRemoved: int(fr.RowsAffected()), SessionsRevoked: int(sr.RowsAffected())}
		return nil
	})
	if err != nil {
		return IssueResult{}, err
	}
	return out, nil
}

// DeactivateResult is what DeactivateAdmin gives back.
type DeactivateResult struct {
	Admin           AdminEntry
	SessionsRevoked int
}

// DeactivateAdmin switches an administrator off (platform.admins.disabled_at) and revokes their sessions and any code waiting for them. An administrator does not switch themselves off (ErrConflict, own_account),
// one already off is ErrConflict (already_inactive), an unknown one ErrNotFound. The audit row `admin.deactivate` is written in the same transaction.
func (s *Store) DeactivateAdmin(ctx context.Context, adminID, targetID, reason string) (DeactivateResult, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return DeactivateResult{}, err
	}
	var out DeactivateResult
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		why, err := CleanReason(reason)
		if err != nil {
			return err
		}
		id, ok := userKey(targetID)
		if !ok {
			return ErrNotFound
		}
		if id == a.ID {
			return conflict("own_account")
		}
		if _, err := tx.Exec(ctx, `SELECT platform.admin_deactivate($1::uuid, $2::uuid)`, a.ID, id); err != nil {
			return s.mapAdminPG(err)
		}
		sr, err := tx.Exec(ctx, `UPDATE platform.admin_sessions SET revoked_at = now() WHERE admin_id = $1::uuid AND revoked_at IS NULL`, id)
		if err != nil {
			return s.fail(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.admin_enrolment_codes SET superseded_at = now() WHERE admin_id = $1::uuid AND used_at IS NULL AND superseded_at IS NULL`, id); err != nil {
			return s.fail(err)
		}
		if err := s.WriteAuditIn(ctx, tx, a.ID, Audit{Action: ActionAdminDeactivate, TargetType: "admin", TargetID: id, TargetUserID: id, Reason: why,
			Details: map[string]any{"admin_id": id, "sessions_revoked": sr.RowsAffected()}}); err != nil {
			return err
		}
		entry, err := adminEntryIn(ctx, tx, s, id)
		if err != nil {
			return err
		}
		out = DeactivateResult{Admin: entry, SessionsRevoked: int(sr.RowsAffected())}
		return nil
	})
	if err != nil {
		return DeactivateResult{}, err
	}
	return out, nil
}
