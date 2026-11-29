package admin

// READ-ONLY IMPERSONATION (Phase 7, chunk C7; Docs/phase-7-spec.md, decision 12; migration platform_0023).
//
// An administrator may view the platform as one user for a bounded time. This file is the store of that: the row (platform.impersonations), its start and end (each with its audit row, in the same
// transaction as the change), and the one question the user API's middleware asks on every request that carries the header X-Impersonation (ResolveImpersonation).
//
// THE CLOCK IS THE DATABASE'S. `expires_at` is written as now() + the dial IN SQL, and every comparison with time is made by the database (`expires_at > now()`): nothing here reads a Go clock, so a
// process with a wrong time can neither extend nor cut a window. The table's own triggers refuse a close that the clock does not allow (a row is closed 'expired' only after its end, ended by the admin only inside
// the window), so a bug here cannot write a lie either.
//
// EVERY EXPIRED ROW ENDS WITH EXACTLY ONE `impersonation.end` AUDIT ROW. The closing is the SQL function platform.impersonation_close_expired (SECURITY DEFINER), which closes each expired open row and writes its
// end row per row in one sub-transaction; a row another closer holds is skipped and met at the next call, and a closed row is immutable, so two closers cannot both write one. WHO CALLS IT (the choice the brief left
// open, decided here): (1) every call of this file about an admin's impersonation (start, end, current) closes that admin's expired rows FIRST, in the call's own transaction (undone with it when the call fails, and met again at the next); (2) ResolveImpersonation calls it when a request
// carries the header of a row that did not resolve (so a client that keeps using an expired header closes it); (3) the periodic sweep (CloseExpired, wired by internal/app on a timer) closes the rest, which is
// what makes the guarantee hold for an admin who never calls again. A row of an admin who has been DISABLED cannot be closed with an audit row (the database refuses to name a disabled admin in the audit log,
// admin_is_active), so it is skipped and counted, left open and unusable: ResolveImpersonation joins the admin row, so a disabled admin's header is refused whatever the row says.
//
// ONE UPDATE PER REQUEST. ResolveImpersonation counts the request in the same statement that checks the row (`requests = requests + 1`). At the platform's scale (a handful of admins, each viewing one user at a
// time, a page of requests per click) one row update per request is cheap, and counting by the statement that admits the request means the count cannot disagree with what was admitted (a write that the user API then refuses as read-only was admitted, and is counted: it is what the window was asked). Requests of one
// impersonation serialise on that row's lock; a request never waits on another admin's.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrImpersonationActive: the admin already has an open impersonation (one at a time; end it first). The admin API maps it to 409 `impersonation_active`.
var ErrImpersonationActive = errors.New("admin: an impersonation is already open")

// Impersonation is one row of platform.impersonations as the admin API shows it (the reason is the audit log's, not the API's).
type Impersonation struct {
	ID        string
	AdminID   string
	UserID    string
	UserEmail string
	StartedAt time.Time
	ExpiresAt time.Time
	Requests  int
	Reason    string
}

// MaxImpersonationTTL is the longest window the store accepts; the table's own CHECK allows 24 hours.
const MaxImpersonationTTL = 24 * time.Hour

var impUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// impEndReason is the reason of the end row the store writes when the admin ends the view (a reason is never empty in the audit log); the expiry's own text is in the SQL function.
const impEndReason = "impersonation ended by the administrator"

// The names of the table's own constraints and triggers' refusals, pinned by tests/harness against a migrated database.
const (
	impConOneOpen        = "impersonations_one_open_per_admin"
	impConTargetIsAdmin  = "impersonation_target_is_not_an_admin"
	impConTargetInactive = "impersonation_target_is_active"
	impConAdminDisabled  = "admin_is_active"
	impConUserFK         = "impersonations_user_fk"
)

// impQuerier is what the closing function needs of a connection: the pool and a transaction both satisfy it.
type impQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// impersonationErr maps a database refusal of the table to the package's own errors, BY SQLSTATE AND CONSTRAINT NAME (never by text). nil for anything it does not know.
func impersonationErr(err error) error {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		return nil
	}
	switch {
	case pe.Code == "23505" && pe.ConstraintName == impConOneOpen:
		return ErrImpersonationActive
	case pe.Code == "23514" && pe.ConstraintName == impConTargetIsAdmin:
		return Invalid("user_id", "is_an_administrator")
	case pe.Code == "23514" && pe.ConstraintName == impConTargetInactive:
		return ErrNotFound
	case pe.Code == "23514" && pe.ConstraintName == impConAdminDisabled:
		return ErrNotAdmin
	case pe.Code == "23503" && pe.ConstraintName == impConUserFK:
		return ErrNotFound
	}
	return nil
}

// closeExpiredIn runs platform.impersonation_close_expired for one admin (or all, when adminID is "") on q and returns how many rows it closed and skipped.
func closeExpiredIn(ctx context.Context, q impQuerier, adminID string) (closed, skipped int, err error) {
	var arg any
	if adminID != "" {
		arg = adminID
	}
	err = q.QueryRow(ctx, `SELECT closed, skipped FROM platform.impersonation_close_expired($1::uuid)`, arg).Scan(&closed, &skipped)
	return closed, skipped, err
}

// StartImpersonation opens the admin's read-only view as userID for ttl and writes `impersonation.start`, in ONE transaction. The refusals, in the order they are decided: a reason that is not 3 to 500
// characters (ErrReasonRequired), a user id that is not a uuid (a validation error naming user_id), a target that does not exist or is not active (ErrNotFound), a target that is an administrator (a validation
// error, why `is_an_administrator`), and an admin who already holds an open impersonation that has not expired (ErrImpersonationActive). An open one that HAS expired is closed first (with its end row), so an admin is
// never locked out by a window nobody closed. expires_at is now() + ttl computed by the database.
func (s *Store) StartImpersonation(ctx context.Context, adminID, userID, reason string, ttl time.Duration) (Impersonation, error) {
	reason, err := CleanReason(reason)
	if err != nil {
		return Impersonation{}, err
	}
	if !impUUID.MatchString(userID) {
		return Impersonation{}, Invalid("user_id", "malformed")
	}
	secs := int64(ttl / time.Second)
	if secs < 1 || ttl > MaxImpersonationTTL {
		return Impersonation{}, fmt.Errorf("admin: the impersonation window must be 1 second to %s, got %s", MaxImpersonationTTL, ttl)
	}
	var out Impersonation
	err = s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		if _, _, err := closeExpiredIn(ctx, tx, adminID); err != nil {
			return s.fail(err)
		}
		// the target: the same view every list of users reads (the system user is not in it); an admin is told apart in the same statement
		var email string
		var active, isAdmin bool
		err := tx.QueryRow(ctx, `SELECT u.email, u.is_active, EXISTS (SELECT 1 FROM platform.admins t WHERE t.id = u.id)
			FROM platform.listable_users u WHERE u.id = $1::uuid`, userID).Scan(&email, &active, &isAdmin)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return s.fail(err)
		case !active:
			return ErrNotFound
		case isAdmin:
			return Invalid("user_id", "is_an_administrator")
		}
		var open bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.impersonations WHERE admin_id = $1::uuid AND ended_at IS NULL)`, adminID).Scan(&open); err != nil {
			return s.fail(err)
		}
		if open {
			return ErrImpersonationActive
		}
		out = Impersonation{AdminID: adminID, UserID: userID, UserEmail: email, Reason: reason}
		if err := tx.QueryRow(ctx, `INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at)
			VALUES ($1::uuid, $2::uuid, $3, now() + ($4::bigint * interval '1 second'))
			RETURNING id::text, started_at, expires_at`, adminID, userID, reason, secs).Scan(&out.ID, &out.StartedAt, &out.ExpiresAt); err != nil {
			if mapped := impersonationErr(err); mapped != nil {
				return mapped
			}
			return s.fail(err)
		}
		return s.WriteAuditIn(ctx, tx, adminID, Audit{
			Action: "impersonation.start", TargetType: "impersonation", TargetID: out.ID, TargetUserID: userID, Reason: reason,
			Details: map[string]any{"impersonation_id": out.ID, "expires_at": out.ExpiresAt.UTC().Format(time.RFC3339Nano)},
		})
	})
	if err != nil {
		return Impersonation{}, err
	}
	return out, nil
}

// EndImpersonation ends the admin's own impersonation id and writes `impersonation.end` (details: impersonation_id, requests, ended_by) EXACTLY ONCE, in one transaction. Idempotent: a row that is already ended
// (by the admin, by expiry, by anything) answers nil and writes nothing. A row that has expired and was never closed is closed as expired here (the database's judgement), with its end row, and also answers nil.
// An id that is not a uuid, does not exist or is another admin's is ErrNotFound (the same answer for the three).
func (s *Store) EndImpersonation(ctx context.Context, adminID, id string) error {
	if !impUUID.MatchString(id) {
		return ErrNotFound
	}
	return s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		if _, _, err := closeExpiredIn(ctx, tx, adminID); err != nil {
			return s.fail(err)
		}
		var userID string
		var requests int
		// the one statement that can win: it names the admin, the open state and the window, so of two ends at once only one returns a row (the other waits on the row lock and finds it closed)
		err := tx.QueryRow(ctx, `UPDATE platform.impersonations SET ended_at = now(), ended_by = 'admin'
			WHERE id = $1::uuid AND admin_id = $2::uuid AND ended_at IS NULL AND expires_at > now()
			RETURNING user_id::text, requests`, id, adminID).Scan(&userID, &requests)
		switch {
		case err == nil:
			return s.WriteAuditIn(ctx, tx, adminID, Audit{
				Action: "impersonation.end", TargetType: "impersonation", TargetID: id, TargetUserID: userID, Reason: impEndReason,
				Details: map[string]any{"impersonation_id": id, "requests": requests, "ended_by": "admin"},
			})
		case !errors.Is(err, pgx.ErrNoRows):
			if mapped := impersonationErr(err); mapped != nil {
				return mapped
			}
			return s.fail(err)
		}
		// nothing to close: either it is not this admin's (or does not exist), or it is closed already (a repeat, or the expiry closed it just now)
		var mine bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.impersonations WHERE id = $1::uuid AND admin_id = $2::uuid)`, id, adminID).Scan(&mine); err != nil {
			return s.fail(err)
		}
		if !mine {
			return ErrNotFound
		}
		return nil
	})
}

// CurrentImpersonation is the admin's open, unexpired impersonation, or nil. It closes the admin's expired rows first (so an expired one is never reported as current).
func (s *Store) CurrentImpersonation(ctx context.Context, adminID string) (*Impersonation, error) {
	var out *Impersonation
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		if _, _, err := closeExpiredIn(ctx, tx, adminID); err != nil {
			return s.fail(err)
		}
		var im Impersonation
		err := tx.QueryRow(ctx, `SELECT i.id::text, i.user_id::text, u.email, i.started_at, i.expires_at, i.requests
			FROM platform.impersonations i JOIN platform.listable_users u ON u.id = i.user_id
			WHERE i.admin_id = $1::uuid AND i.ended_at IS NULL AND i.expires_at > now()`, adminID).Scan(&im.ID, &im.UserID, &im.UserEmail, &im.StartedAt, &im.ExpiresAt, &im.Requests)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return s.fail(err)
		}
		im.AdminID = adminID
		out = &im
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// sqlResolve admits one request of an impersonation and counts it, in ONE statement: the row is the admin's own, is open, is inside its window by the database's clock, the admin is still active, and the target is
// still an active user (the same view every list of users reads) who is not an administrator, and (Phase 8) the administrator's session $3 has a live row (the request is an administrator's act like any other:
// a signed-out administrator's token opens no window). The answer is the target's id.
const sqlResolve = `UPDATE platform.impersonations i SET requests = i.requests + 1
	FROM platform.admins a, platform.listable_users u
	WHERE i.id = $1::uuid AND i.admin_id = $2::uuid AND i.ended_at IS NULL AND i.expires_at > now()
	  AND a.id = i.admin_id AND a.disabled_at IS NULL
	  AND EXISTS (SELECT 1 FROM platform.admin_sessions s WHERE s.session_id = $3::uuid AND s.admin_id = i.admin_id AND s.revoked_at IS NULL AND s.expires_at > now())
	  AND u.id = i.user_id AND u.is_active
	  AND NOT EXISTS (SELECT 1 FROM platform.admins t WHERE t.id = i.user_id)
	RETURNING i.user_id::text`

// ResolveImpersonation is the middleware's question: may a request of adminID that carries the header X-Impersonation: id act as a user, and as whom? ok is true only when the row is the admin's own, open and inside its
// window (the database's clock), the admin is active and the target is an active non-admin user; the request is counted (one UPDATE). A header that is not a uuid is refused without asking the database. A miss also
// closes the admin's expired rows (best effort: its error is not the request's), so a client that keeps sending an expired header ends the row. err is a failure of the database, which is not a refusal of the header.
func (s *Store) ResolveImpersonation(ctx context.Context, adminID, id string) (userID string, ok bool, err error) {
	if !impUUID.MatchString(id) || !impUUID.MatchString(adminID) {
		return "", false, nil
	}
	err = s.pool.QueryRow(ctx, sqlResolve, id, adminID, sessionArg(ctx)).Scan(&userID)
	switch {
	case err == nil:
		return userID, true, nil
	case errors.Is(err, pgx.ErrNoRows):
		_, _, _ = closeExpiredIn(ctx, s.pool, adminID)
		return "", false, nil
	}
	return "", false, s.fail(err)
}

// CloseExpired is the periodic sweep: it closes every admin's expired open impersonations with their end rows (platform.impersonation_close_expired(NULL)) and says how many it closed and how many it had to skip
// (a disabled admin's). It is idempotent and safe to run in every instance at once.
func (s *Store) CloseExpired(ctx context.Context) (closed, skipped int, err error) {
	closed, skipped, err = closeExpiredIn(ctx, s.pool, "")
	if err != nil {
		return 0, 0, s.fail(err)
	}
	return closed, skipped, nil
}

// CONTENT VIEWED UNDER A WINDOW IS AUDITED FIRST (Phase 7, decision 11 applied to decision 12; the review of chunk C7).
//
// A request that acts as a user under a read-only impersonation and RETURNS that user's content (a job's template, the addresses of its results, the suppression list, module 3's accounts) is a content view like
// the admin API's own (`content.items`, `content.template`): its audit row is written BEFORE the handler runs, and when it cannot be written the user API answers 503 `audit_unavailable` and runs no handler code.
// Which routes are content is the one table of internal/api (impersonation_views.go); this file is the writer.

// ActionImpersonatedView is the audit action of a look at a user's content under an impersonation (entry_type `content_view`).
const ActionImpersonatedView = "content.impersonated_view"

// ImpersonatedViewWindow is how long a row keeps the same look from being written again: polling a page must not flood the log. It is the interval in the statement below; the database's clock judges it.
const ImpersonatedViewWindow = 5 * time.Minute

// impViewReason is the reason of the row: the read-only kinds of audit row carry a fixed text (decision 10), and the window's own reason is on its `impersonation.start` row.
const impViewReason = "impersonated view"

// ImpersonatedView is one look at a user's content.
type ImpersonatedView struct {
	ImpersonationID string // the window the request ran under
	Route           string // the route's path pattern, e.g. /v1/jobs/{id}/results (never the request's own path or query)
	TargetType      string // job, suppressions or m3_accounts
	TargetID        string // the job's id, or the viewed user's id for a list
	TargetUserID    string // the user whose content it is (the viewed user)
}

// AuditImpersonatedView writes the audit row of a look at a user's content under a window, EXACTLY ONCE per window, route and target in five minutes, whatever the interleave of the requests (Audit.OnceWithin: the one
// statement of WriteAuditIn, judged by the database's clock). WHAT IS DONE: one short transaction takes the advisory lock of the look's identity FIRST (admin.go, sqlAuditOnceLock: the platform's band, a bounded wait),
// then the INSERT ... WHERE NOT EXISTS, then commits and releases the lock. A page that issues the same GET twice at once (two components, React's StrictMode) has its second request wait for the first's COMMIT
// and then find the row, so there is one row and not two. The cost is a transaction on every content GET (begin, administrator check, timeout, lock, insert, commit); the lookup goes by target_user_id (the index
// admin_audit_target_user_idx), so it reads the rows about this one user and not the administrator's whole history.
//
// It is called by the user API's middleware before the handler: a nil error means the look is on record (now or in the last five minutes) and the handler may run. ErrNotAdmin: the administrator was disabled a moment ago
// (the database refuses to name them); any other failure, a lock that could not be had in time included, is ErrAuditUnavailable and the handler must not run. The row holds the ids and the route, never an address or
// anything of the content.
func (s *Store) AuditImpersonatedView(ctx context.Context, adminID string, v ImpersonatedView) error {
	if !impUUID.MatchString(adminID) || !impUUID.MatchString(v.ImpersonationID) || !impUUID.MatchString(v.TargetUserID) || v.Route == "" || v.TargetType == "" || v.TargetID == "" {
		return ErrAuditUnavailable // never a row with a hole in it
	}
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error { return s.writeAudit(ctx, tx, adminID, impViewAudit(v)) })
	if err == nil || errors.Is(err, ErrNotAdmin) || errors.Is(err, ErrNoSession) { // a caller with no live session is refused as such, never as an audit fault
		return err
	}
	return ErrAuditUnavailable // anything else (a pool that cannot give a connection, a commit that failed): the row is not known to be on record
}

// ImpersonatedViewIdentity is the text the advisory lock of a look is hashed from, and ImpersonatedViewStatement the one statement that writes it with its parameters: both are exported so that a test can hold
// exactly the lock the store takes (OnceLockKeySQL turns the identity into the key) and can run the statement WITHOUT the lock, to show what the lock is for. Nothing in production calls them.
func ImpersonatedViewIdentity(adminID string, v ImpersonatedView) string {
	_, identity, _ := auditArgs(adminID, impViewAudit(v))
	return identity
}

// ImpersonatedViewStatement: see ImpersonatedViewIdentity.
func ImpersonatedViewStatement(adminID string, v ImpersonatedView) (sql string, args []any) {
	args, _, _ = auditArgs(adminID, impViewAudit(v))
	return sqlWriteAudit, args
}

// impViewAudit is the row of a look: a content view of the one action, a fixed reason, the window and the route in its details and nothing else, written once per window of five minutes.
func impViewAudit(v ImpersonatedView) Audit {
	return Audit{
		Type: EntryContentView, Action: ActionImpersonatedView, TargetType: v.TargetType, TargetID: v.TargetID, TargetUserID: v.TargetUserID, Reason: impViewReason,
		Details:    map[string]any{"impersonation_id": v.ImpersonationID, "route": v.Route},
		OnceWithin: ImpersonatedViewWindow,
	}
}
