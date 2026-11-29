// Package admin is the platform's admin store (Phase 7): the one place an administrator's actions are written, always against a NAMED admin and always with an audit row.
//
// WHO MAY CALL. Every method takes the admin's id (public.users.id = platform.admins.id) and begins by reading platform.admins INSIDE ITS OWN TRANSACTION (Store.Tx): a disabled or unknown admin gets
// ErrNotAdmin and nothing else happens. The database is the second wall: the trigger platform.admin_audit_require_active_admin refuses an audit row for a disabled admin (FOR SHARE, so a concurrent disabling
// waits), and an admin action always writes its audit row in the same transaction.
//
// WHICH SESSION (Phase 8, A3). The same statement that reads the admin row asks whether the context's session (WithSession: the `session_id` claim of the verified aal2 token) has a LIVE row in
// platform.admin_sessions for that admin, a row the platform wrote when it verified the administrator's second factor itself (Enrolment.CompleteVerification). A caller with no session, a revoked or expired one,
// another administrator's or one the platform never saw gets ErrNoSession and nothing else happens. It is checked HERE, in Tx, once, so that no method can forget it (a test reads the source and fails for a
// method that does not go through Tx, and the harness fails for one whose transaction does not ask).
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
	// ErrNoSession: the caller is an active administrator, but the session of the call has no live row in platform.admin_sessions (none was given, it was signed out, it ran out, it is another administrator's, or the
	// platform never verified the second factor in it). Nothing was done.
	ErrNoSession = errors.New("admin: no live administrator session")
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

// sqlActiveAdmin is the administrator check of every call, with the session check in the same statement: the admin row (active) and whether the session $2 has a live row for this administrator (not
// revoked, not past its end by the DATABASE'S clock). $2 is NULL for a call with no session, which makes the second column false.
const sqlActiveAdmin = `SELECT a.display_name,
	EXISTS (SELECT 1 FROM platform.admin_sessions s
	        WHERE s.session_id = $2::uuid AND s.admin_id = a.id AND s.revoked_at IS NULL AND s.expires_at > now())
	FROM platform.admins a WHERE a.id = $1::uuid AND a.disabled_at IS NULL`

// Authenticate answers whether the platform user is an active administrator with a live session (the middleware's question; the session is the context's, see WithSession). ErrNotAdmin for a user that is not an
// administrator, an unknown id and a disabled admin (judged first, whatever the session); ErrNoSession for an active administrator whose session has no live row.
func (s *Store) Authenticate(ctx context.Context, userID string) (Admin, error) {
	var (
		a    Admin
		live bool
	)
	err := s.pool.QueryRow(ctx, sqlActiveAdmin, userID, sessionArg(ctx)).Scan(&a.DisplayName, &live)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Admin{}, ErrNotAdmin
	case err != nil:
		return Admin{}, s.fail(err)
	case !live:
		return Admin{}, ErrNoSession
	}
	a.ID = userID
	return a, nil
}

// Tx runs fn in ONE transaction (read committed) after checking, inside it, that adminID is an active administrator (ErrNotAdmin) AND that the context's session has a live row for them (ErrNoSession). It is
// the entry of every store method of this package: no method reaches the database without passing it. The rollback uses a context that outlives the caller's cancellation.
func (s *Store) Tx(ctx context.Context, adminID string, fn func(tx pgx.Tx, a Admin) error) error {
	return s.run(ctx, adminID, true, fn)
}

// txNoSession is Tx without the session check, for the ONE file that exists for a caller who has no session yet: enrolment.go, where an administrator enrols an authenticator and proves it, which is how a
// session comes to have a row at all. Nothing else may call it (a test reads the source and fails for a call from any other file).
func (s *Store) txNoSession(ctx context.Context, adminID string, fn func(tx pgx.Tx, a Admin) error) error {
	return s.run(ctx, adminID, false, fn)
}

// run is the body of both: the transaction, the administrator check and, when needSession, the session check, in the one statement sqlActiveAdmin.
func (s *Store) run(ctx context.Context, adminID string, needSession bool, fn func(tx pgx.Tx, a Admin) error) error {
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
	var live bool
	if err := tx.QueryRow(ctx, sqlActiveAdmin, adminID, sessionArg(ctx)).Scan(&a.DisplayName, &live); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotAdmin
		}
		return s.fail(err)
	}
	if needSession && !live {
		return ErrNoSession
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
	// statement that writes it (see sqlWriteAudit). It needs TargetUserID, and a transaction: concurrent writers of the same row are SERIALISED by an advisory lock taken first in that transaction (see
	// sqlAuditOnceLock), so that exactly one row is written whatever the interleave. It is how a look at content under an impersonation is written once per five minutes and not once per poll.
	OnceWithin time.Duration
}

// auditExecer is what the one statement needs of a connection: a transaction and the pool both satisfy it.
type auditExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// sqlWriteAudit is THE statement that inserts into platform.admin_audit (a test holds the package to one). It is an INSERT ... SELECT so that the one statement can also say "unless the same row was written
// within $9 seconds" (the database's clock); with $9 = 0 the NOT EXISTS is not asked and the row is written unconditionally, as it always was. ON ITS OWN the statement has a check-then-insert gap under
// READ COMMITTED (two transactions that both start before either commits both see no row and both insert), which is why a row with OnceWithin is written only after sqlAuditOnceLock, in the same transaction.
const sqlWriteAudit = `INSERT INTO platform.admin_audit (admin_id, entry_type, action, target_type, target_id, target_user_id, reason, details)
	SELECT $1::uuid, $2::text, $3::text, $4::text, $5::text, $6::uuid, $7::text, $8::jsonb
	WHERE $9::double precision <= 0 OR NOT EXISTS (
		SELECT 1 FROM platform.admin_audit a
		WHERE a.target_user_id = $6::uuid AND a.admin_id = $1::uuid AND a.entry_type = $2::text AND a.action = $3::text AND a.target_type = $4::text AND a.target_id = $5::text
		  AND a.details = $8::jsonb AND a.created_at > now() - make_interval(secs => $9::double precision))`

// THE LOCK OF A ROW THAT IS WRITTEN ONCE. The key is IN THE PLATFORM'S ADVISORY BAND (CLAUDE.md rule 9, 7_000_000_000..7_999_999_999; module 3 holds 8_, module 2 holds 9_): 7_400_000_000 plus 26 bits of the
// database's own 64-bit hash of the row's identity (administrator, type, action, target, details: exactly what the NOT EXISTS compares), so it lies in 7_400_000_000..7_467_108_863, which holds neither of the
// platform's constant keys (7_100_000_001 the migrator, 7_200_000_002 the loop leader). The money store and the entitlement writers hash into the whole band, so a key of this family can share a number with one of
// theirs once in some fifteen: two unrelated writers then wait for each other for the length of one short transaction, which is all sharing costs, because every one of these transactions takes ONE advisory
// lock and never two (no cycle can form). The lock is transaction-scoped: it is released by the COMMIT (or ROLLBACK) of the transaction that wrote the row, so the writer that waited then reads the committed row.
// It is taken with a bounded wait (auditOnceLockWait): a holder that never lets go costs a waiter that long and an ErrAuditUnavailable, never a request that hangs.
const (
	onceKeyExpr       = "7400000000::bigint + (hashtextextended($1::text, 0) & 67108863)"
	auditOnceLockWait = "5s"
	sqlAuditOnceWait  = "SET LOCAL lock_timeout = '" + auditOnceLockWait + "'"
	sqlAuditOnceLock  = "SELECT pg_advisory_xact_lock(" + onceKeyExpr + ")"
	// OnceLockKeySQL computes the same key as a number, from the identity text ImpersonatedViewIdentity builds: for a test that must hold exactly the lock the store takes (as money.LockKey is exported for the money tests).
	OnceLockKeySQL = "SELECT " + onceKeyExpr
)

// onceIdentity is the text the lock key is hashed from: the fields the NOT EXISTS compares, in a fixed order (details are JSON with sorted keys).
func onceIdentity(adminID string, e Audit, details string) string {
	return strings.Join([]string{adminID, e.Type, e.Action, e.TargetType, e.TargetID, e.TargetUserID, details}, "\n")
}

// WriteAuditIn writes the audit row in the caller's transaction. A database refusal because the admin has been disabled is ErrNotAdmin; any other failure is ErrAuditUnavailable (the caller aborts
// the transaction: the action is not done, and for a content view no content is read).
func (s *Store) WriteAuditIn(ctx context.Context, tx pgx.Tx, adminID string, e Audit) error {
	return s.writeAudit(ctx, tx, adminID, e)
}

// writeAudit is WriteAuditIn over anything that can run the one statement. A row with OnceWithin must be given a TRANSACTION (the lock below is the transaction's: on the pool it would be released the moment
// its statement ended and would protect nothing), and then it takes the advisory lock of the row's identity FIRST, so that concurrent first looks queue behind the one that writes: the writer that waited runs
// the statement after the holder's COMMIT and its NOT EXISTS sees the committed row. (The lock is held until the caller's transaction ends.)
func (s *Store) writeAudit(ctx context.Context, q auditExecer, adminID string, e Audit) error {
	args, identity, err := auditArgs(adminID, e)
	if err != nil {
		return err
	}
	if e.OnceWithin > 0 {
		if _, isTx := q.(pgx.Tx); !isTx {
			return ErrAuditUnavailable // a lock that outlives no transaction serialises nothing
		}
		if _, err := q.Exec(ctx, sqlAuditOnceWait); err != nil {
			return ErrAuditUnavailable
		}
		if _, err := q.Exec(ctx, sqlAuditOnceLock, identity); err != nil {
			return ErrAuditUnavailable // the lock could not be had in time (or the database is down): the row is not on record, so the look is not allowed
		}
	}
	if _, err := q.Exec(ctx, sqlWriteAudit, args...); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23514" && pg.ConstraintName == "admin_is_active" { // platform.require_active_admin: the admin was disabled after this call began
			return ErrNotAdmin
		}
		return ErrAuditUnavailable
	}
	return nil
}

// auditArgs are the nine parameters of sqlWriteAudit and the identity text of the row (what the lock key is hashed from).
func auditArgs(adminID string, e Audit) (args []any, identity string, err error) {
	if e.OnceWithin > 0 && e.TargetUserID == "" {
		return nil, "", ErrAuditUnavailable // a row that is written once needs the user it is about to be told from the rest
	}
	if e.Type == "" {
		e.Type = EntryAction
	}
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	details, err := json.Marshal(e.Details)
	if err != nil {
		return nil, "", ErrAuditUnavailable
	}
	var target any
	if e.TargetUserID != "" {
		target = e.TargetUserID
	}
	return []any{adminID, e.Type, e.Action, e.TargetType, e.TargetID, target, e.Reason, string(details), e.OnceWithin.Seconds()}, onceIdentity(adminID, e, string(details)), nil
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
