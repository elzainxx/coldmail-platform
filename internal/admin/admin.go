// Package admin is the platform's admin store (Phase 7): the one place an administrator's actions are written, always against a NAMED admin and always with an audit row.
//
// WHO MAY CALL. Every method takes the admin's id (public.users.id = platform.admins.id) and begins by reading platform.admins INSIDE ITS OWN TRANSACTION (Store.Tx): a disabled or unknown admin gets
// ErrNotAdmin and nothing else happens. The database is the second wall: the trigger platform.admin_audit_require_active_admin refuses an audit row for a disabled admin (FOR SHARE, so a concurrent disabling
// waits), and an admin action always writes its audit row in the same transaction.
//
// THE AUDIT ROW. WriteAuditIn is the ONLY writer of platform.admin_audit in Go (the trigger platform.ledger_audit_adjustment writes the audit row of an adjustment itself; callers write no second one). The
// row's reason is NOT NULL and non-blank in the database, so every audited call has one (CleanReason checks 3 to 500 characters; the read-only kinds pass a fixed text). Details hold ids and counts only:
// never an address, a secret, a template or a message.
//
// CONTENT VIEWS ARE AUDITED FIRST. A method that returns content (an address of a user's list, a template, merge data, a rendered message) writes its entry_type='content_view' row as the FIRST statement of
// the transaction that reads the content; if that insert fails the transaction rolls back and the caller gets ErrAuditUnavailable and no content.
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coldmail-platform/platform/internal/dsnscrub"
)

// The refusals of the package. None carries a secret, an address or the text of a database error.
var (
	// ErrNotAdmin: the user is not an administrator, or is one that has been disabled.
	ErrNotAdmin = errors.New("admin: not an active administrator")
	// ErrReasonRequired: the call needs a reason of 3 to 500 characters.
	ErrReasonRequired = errors.New("admin: a reason of 3 to 500 characters is required")
	// ErrAuditUnavailable: the audit row could not be written, so the action was not done and no content was returned.
	ErrAuditUnavailable = errors.New("admin: the audit row could not be written")
	// ErrNotFound: the user, job, unit or row does not exist.
	ErrNotFound = errors.New("admin: not found")
	// ErrConflict: the request cannot be done in the state things are in.
	ErrConflict = errors.New("admin: conflict")
	// ErrInvalid is wrapped by ValidationError.
	ErrInvalid = errors.New("admin: invalid request")
	// ErrAlreadyExists: the thing to create already exists (an invited address that already has a login).
	ErrAlreadyExists = errors.New("admin: already exists")
	// ErrInviteUnavailable: invitations are not configured here (no GoTrue service key) or GoTrue could not be asked.
	ErrInviteUnavailable = errors.New("admin: invitations are not available")
)

// Inviter sends the Supabase invitation (GoTrue admin route, server side, with the service key). *gotrue.Client satisfies it. It returns the new login id; its errors are ErrAlreadyExists (the address has
// a login), ErrInviteUnavailable (not configured, or GoTrue could not be asked) or ErrInvalid-wrapping validation errors.
type Inviter interface {
	Invite(ctx context.Context, email, redirectTo string) (authUserID string, err error)
}

// ValidationError names the field of the request that is wrong and says why in a fixed word (never the value).
type ValidationError struct{ Field, Why string }

func (e *ValidationError) Error() string        { return fmt.Sprintf("admin: %s: %s", e.Field, e.Why) }
func (e *ValidationError) Is(target error) bool { return target == ErrInvalid }

// Invalid builds a ValidationError.
func Invalid(field, why string) error { return &ValidationError{Field: field, Why: why} }

// Admin is a named, active administrator.
type Admin struct {
	ID          string
	DisplayName string
}

// Store is the admin store. It holds the platform's pool (platform_app) and nothing that changes after New.
type Store struct {
	pool *pgxpool.Pool
	dsn  string
}

// New builds the store over the platform's pool.
func New(pool *pgxpool.Pool) *Store {
	s := &Store{pool: pool}
	if pool != nil {
		s.dsn = pool.Config().ConnString()
	}
	return s
}

// Pool is the pool the store runs on, for the files of this package that run their own statements.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

const sqlActiveAdmin = `SELECT display_name FROM platform.admins WHERE id = $1::uuid AND disabled_at IS NULL`

// Authenticate answers whether the platform user is an active administrator (the middleware's question). ErrNotAdmin for a user that is not one, an unknown id and a disabled admin.
func (s *Store) Authenticate(ctx context.Context, userID string) (Admin, error) {
	var a Admin
	err := s.pool.QueryRow(ctx, sqlActiveAdmin, userID).Scan(&a.DisplayName)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Admin{}, ErrNotAdmin
	case err != nil:
		return Admin{}, s.fail(err)
	}
	a.ID = userID
	return a, nil
}

// Tx runs fn in ONE transaction (read committed) after checking, inside it, that adminID is an active administrator. It is the entry of every store method of this package: no method reaches the
// database without passing it. The rollback uses a context that outlives the caller's cancellation.
func (s *Store) Tx(ctx context.Context, adminID string, fn func(tx pgx.Tx, a Admin) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return s.fail(err)
	}
	defer func() {
		rb, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = tx.Rollback(rb)
	}()
	a := Admin{ID: adminID}
	if err := tx.QueryRow(ctx, sqlActiveAdmin, adminID).Scan(&a.DisplayName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotAdmin
		}
		return s.fail(err)
	}
	if err := fn(tx, a); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return s.fail(err)
	}
	return nil
}

// fail scrubs the connection string out of a database error. Callers map the sentinels above; anything else is an internal error the API logs and never sends.
func (s *Store) fail(err error) error {
	if err == nil {
		return nil
	}
	return dsnscrub.Scrub(err, s.dsn)
}

// Fail is fail for the files of this package that run their own statements.
func (s *Store) Fail(err error) error { return s.fail(err) }

// The two kinds of audit row.
const (
	EntryAction      = "action"
	EntryContentView = "content_view"
)

// Audit is one row of platform.admin_audit, before it is written.
type Audit struct {
	Type         string // EntryAction (the default) or EntryContentView
	Action       string // from the closed list in Docs/phase-7-spec.md
	TargetType   string // user, job, unit_cost, impersonation, module, ...
	TargetID     string
	TargetUserID string // "" when the action is about no user; REQUIRED for a content view
	Reason       string // already cleaned (CleanReason) or a fixed text
	Details      map[string]any
	// OnceWithin, when positive, makes the write a no-op if an IDENTICAL row (same administrator, type, action, target and details) is already on record within this long by the database's clock, in the one
	// statement that writes it (see sqlWriteAudit). It needs TargetUserID. It is how a look at content under an impersonation is written once per five minutes and not once per poll.
	OnceWithin time.Duration
}

// auditExecer is what the one statement needs of a connection: a transaction and the pool both satisfy it.
type auditExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// sqlWriteAudit is THE statement that inserts into platform.admin_audit (a test holds the package to one). It is an INSERT ... SELECT so that the one statement can also say "unless the same row was written
// within $9 seconds" (the database's clock, in the same statement as the insert: no check-then-insert gap beyond two requests in the same few milliseconds, which at worst write the row twice); with $9 = 0
// the NOT EXISTS is not asked and the row is written unconditionally, as it always was.
const sqlWriteAudit = `INSERT INTO platform.admin_audit (admin_id, entry_type, action, target_type, target_id, target_user_id, reason, details)
	SELECT $1::uuid, $2::text, $3::text, $4::text, $5::text, $6::uuid, $7::text, $8::jsonb
	WHERE $9::double precision <= 0 OR NOT EXISTS (
		SELECT 1 FROM platform.admin_audit a
		WHERE a.target_user_id = $6::uuid AND a.admin_id = $1::uuid AND a.entry_type = $2::text AND a.action = $3::text AND a.target_type = $4::text AND a.target_id = $5::text
		  AND a.details = $8::jsonb AND a.created_at > now() - make_interval(secs => $9::double precision))`

// WriteAuditIn writes the audit row in the caller's transaction. A database refusal because the admin has been disabled is ErrNotAdmin; any other failure is ErrAuditUnavailable (the caller aborts
// the transaction: the action is not done, and for a content view no content is read).
func (s *Store) WriteAuditIn(ctx context.Context, tx pgx.Tx, adminID string, e Audit) error {
	return s.writeAudit(ctx, tx, adminID, e)
}

// writeAudit is WriteAuditIn over any connection that can run the one statement (the pool, for a row that is written alone: AuditImpersonatedView).
func (s *Store) writeAudit(ctx context.Context, q auditExecer, adminID string, e Audit) error {
	if e.OnceWithin > 0 && e.TargetUserID == "" {
		return ErrAuditUnavailable // a row that is written once needs the user it is about to be told from the rest
	}
	if e.Type == "" {
		e.Type = EntryAction
	}
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	details, err := json.Marshal(e.Details)
	if err != nil {
		return ErrAuditUnavailable
	}
	var target any
	if e.TargetUserID != "" {
		target = e.TargetUserID
	}
	_, err = q.Exec(ctx, sqlWriteAudit, adminID, e.Type, e.Action, e.TargetType, e.TargetID, target, e.Reason, string(details), e.OnceWithin.Seconds())
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23514" && pg.ConstraintName == "admin_is_active" { // platform.require_active_admin: the admin was disabled after this call began
			return ErrNotAdmin
		}
		return ErrAuditUnavailable
	}
	return nil
}

// Reason limits, in characters.
const (
	MinReason = 3
	MaxReason = 500
)

// CleanReason trims a reason and checks its length (3 to 500 characters) and that it is valid text. ErrReasonRequired otherwise.
func CleanReason(s string) (string, error) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) || n < MinReason || n > MaxReason {
		return "", ErrReasonRequired
	}
	return s, nil
}
