package admin

// USERS (Phase 7, Docs/phase-7-spec.md "Admin" API table): the list, one user's detail, the invitation, and switching a user off and on.
//
// THE ONLY WAY TO LIST USERS is platform.listable_users (scripts/check-user-lists.sh): the all-zero system user is never listed, counted, changed or invited over. A user the view does not show does not exist
// for this package (ErrNotFound), and the only statements that touch the users table itself are the two writes of this file: the insert of an invited login's row and the switch of is_active.
//
// EVERY METHOD STARTS IN Store.Tx: the admin is judged active inside the transaction of the call, before anything else is looked at (a disabled or unknown admin is ErrNotAdmin and nothing was read or written),
// and every write leaves its audit row in the SAME transaction (WriteAuditIn): if the audit row cannot be written the action is not done.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/entitlements"
	"github.com/coldmail-platform/platform/internal/norm"
)

// The audit actions of this file (the closed list of Docs/phase-7-spec.md).
const (
	ActionUserInvite  = "user.invite"
	ActionUserDisable = "user.disable"
	ActionUserEnable  = "user.enable"
)

// NamedAdmin is an administrator as a screen names them: the id and the name their actions are recorded under.
type NamedAdmin struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

// TargetUser is the user an audit row is about, as a screen names them.
type TargetUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

// CreditBalance is a user's credits on one metered module.
type CreditBalance struct {
	Available int64 `json:"available"`
	Reserved  int64 `json:"reserved"`
}

// UserBalances are the credits of the two metered modules (module 3 is not metered).
type UserBalances struct {
	M1 CreditBalance `json:"m1"`
	M2 CreditBalance `json:"m2"`
}

// M3Summary is module 3's entitlement in a user list: Enabled is true only while the entitlement is IN FORCE by the database's clock (the judgement a job's confirm makes; the stored flag stays true from the end date
// to the next pass of the expiry loop), Until its end date, State the state module 3 was last SEEN in ("active", "suspended" or "unknown": the platform never reports one it did not see, CLAUDE.md rule 21).
type M3Summary struct {
	Enabled bool       `json:"enabled"`
	Until   *time.Time `json:"until"`
	State   string     `json:"state"`
}

// User is one row of the user list and the `user` of a detail.
type User struct {
	ID         string       `json:"id"`
	Email      string       `json:"email"`
	IsActive   bool         `json:"is_active"`
	IsAdmin    bool         `json:"is_admin"`
	CreatedAt  time.Time    `json:"created_at"`
	Balances   UserBalances `json:"balances"`
	M3         M3Summary    `json:"m3"`
	ActiveJobs int          `json:"active_jobs"`
}

// JobBrief is a job as a user's detail lists it: metadata only (no address, no content).
type JobBrief struct {
	ID        string    `json:"id"`
	Module    string    `json:"module"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// UserDetail is the answer of GetUser.
type UserDetail struct {
	User       User       `json:"user"`
	M3         M3Detail   `json:"m3"`
	RecentJobs []JobBrief `json:"recent_jobs"`
}

// M3Detail is module 3's entitlement with what the platform WANTS module 3 to be in and what it last SAW (platform.m3_sync). Wanted is "active", "suspended", or "none" for a user who never had an
// entitlement (there is nothing to deliver). Observed is "active", "suspended" or "unknown". Converged is entitlements.SyncState.Converged(): false for a user with no bookkeeping, and never true unless module 3
// was seen in the wanted state at the wanted version.
type M3Detail struct {
	Enabled   bool       `json:"enabled"`
	Until     *time.Time `json:"until"`
	Wanted    string     `json:"wanted"`
	Observed  string     `json:"observed"`
	Converged bool       `json:"converged"`
}

// Limits of the user list.
const (
	maxSearchBytes   = 254 // the longest address the platform stores
	recentJobsInUser = 10
	maxPageLimit     = 200
)

// slotStatuses are the statuses in which a job holds its user's slot on a module (the predicate of the unique index jobs_one_active_per_user_module): confirmed, scheduled, running, paused, cancelling and completing.
const slotStatuses = `'confirmed', 'scheduled', 'running', 'paused', 'cancelling', 'completing'`

// sqlUserRows is the select of one User, over the sanctioned view of the users. The module 3 columns follow rule 21: only the exact words "active" and "suspended" are reported as seen.
const sqlUserRows = `SELECT u.id::text, u.email, u.is_active, u.created_at,
		EXISTS (SELECT 1 FROM platform.admins ad WHERE ad.id = u.id AND ad.disabled_at IS NULL),
		COALESCE(b1.available, 0), COALESCE(b1.reserved, 0), COALESCE(b2.available, 0), COALESCE(b2.reserved, 0),
		COALESCE(e.enabled AND (e.enabled_until IS NULL OR e.enabled_until > clock_timestamp()), false), e.enabled_until,
		CASE WHEN s.observed IN ('active', 'suspended') THEN s.observed ELSE 'unknown' END,
		(SELECT count(*) FROM platform.jobs j WHERE j.user_id = u.id AND j.status IN (` + slotStatuses + `))
	FROM platform.listable_users u
	LEFT JOIN platform.balances b1 ON b1.user_id = u.id AND b1.module_id = 'm1'
	LEFT JOIN platform.balances b2 ON b2.user_id = u.id AND b2.module_id = 'm2'
	LEFT JOIN platform.m3_entitlements e ON e.user_id = u.id
	LEFT JOIN platform.m3_sync s ON s.user_id = u.id`

func scanUser(row pgx.Row) (User, error) {
	var (
		u     User
		until *time.Time
	)
	err := row.Scan(&u.ID, &u.Email, &u.IsActive, &u.CreatedAt, &u.IsAdmin,
		&u.Balances.M1.Available, &u.Balances.M1.Reserved, &u.Balances.M2.Available, &u.Balances.M2.Reserved,
		&u.M3.Enabled, &until, &u.M3.State, &u.ActiveJobs)
	if err != nil {
		return User{}, err
	}
	u.CreatedAt = u.CreatedAt.UTC()
	u.M3.Until = utcPtr(until)
	return u, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

var uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// userKey canonicalises a user id (lower case) and says whether it is a uuid. The system user is a uuid but is never a user of this package: it is refused here, so no statement ever names it.
func userKey(s string) (string, bool) {
	s = strings.ToLower(s)
	if !uuidShape.MatchString(s) || s == "00000000-0000-0000-0000-000000000000" {
		return "", false
	}
	return s, true
}

// uuidKey canonicalises any uuid (an admin id filter, a login id).
func uuidKey(s string) (string, bool) {
	s = strings.ToLower(s)
	return s, uuidShape.MatchString(s)
}

// randomKey is a fresh idempotency key: prefix and 128 random bits in hex.
func randomKey(prefix string) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// likeEscape makes s a literal for LIKE/ILIKE with ESCAPE E'\\': the escape character itself, % and _ are each preceded by one backslash.
func likeEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\\' || r == '%' || r == '_' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ---- cursors: opaque, keyset, and a forged one is a validation error, never a 500 ----

// keysetToken makes a cursor of the parts of a sort key.
func keysetToken(parts ...string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Join(parts, "|")))
}

// parseKeysetToken reads a cursor of n parts. "" is no cursor (nil, true).
func parseKeysetToken(c string, n int) ([]string, bool) {
	if c == "" {
		return nil, true
	}
	if len(c) > 512 {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil || !utf8.Valid(raw) {
		return nil, false
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != n {
		return nil, false
	}
	return parts, true
}

func checkLimit(limit int) error {
	if limit < 1 || limit > maxPageLimit {
		return Invalid("limit", "out_of_range")
	}
	return nil
}

// userCursor is the sort key of the user list: newest first, by (created_at, id).
func userCursor(u User) string {
	return keysetToken(strconv.FormatInt(u.CreatedAt.UnixMicro(), 10), u.ID)
}

// ---- list ----

// ListUsers is one page of users, newest first (keyset on (created_at, id)): q is a case-insensitive substring of the address (%, _ and \ in it are literal), cursor the next_cursor of the page before ("" for
// the first), limit 1 to 200. It returns the page and the cursor of the next one ("" at the end).
func (s *Store) ListUsers(ctx context.Context, adminID, q, cursor string, limit int) ([]User, string, error) {
	var (
		out  []User
		next string
	)
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		if err := checkLimit(limit); err != nil {
			return err
		}
		q = strings.TrimSpace(q)
		if len(q) > maxSearchBytes || !utf8.ValidString(q) || strings.ContainsRune(q, 0) {
			return Invalid("q", "invalid")
		}
		var like any
		if q != "" {
			like = likeEscape(q)
		}
		var (
			atMicro any
			atID    any
		)
		if parts, ok := parseKeysetToken(cursor, 2); !ok {
			return Invalid("cursor", "malformed")
		} else if parts != nil {
			micro, err := strconv.ParseInt(parts[0], 10, 64)
			id, idOK := uuidKey(parts[1])
			// the keyset time is a row's created_at: a forged cursor outside the years 1 to 9999 would reach the database as a timestamp it refuses (a 500); it is a malformed cursor here
			if err != nil || !idOK || micro < minCursorMicro || micro > maxCursorMicro {
				return Invalid("cursor", "malformed")
			}
			atMicro, atID = time.UnixMicro(micro).UTC(), id
		}
		rows, err := tx.Query(ctx, sqlUserRows+`
			WHERE ($1::text IS NULL OR u.email ILIKE '%' || $1::text || '%' ESCAPE E'\\')
			  AND ($2::timestamptz IS NULL OR (u.created_at, u.id) < ($2::timestamptz, $3::uuid))
			ORDER BY u.created_at DESC, u.id DESC
			LIMIT $4`, like, atMicro, atID, limit+1)
		if err != nil {
			return s.fail(err)
		}
		defer rows.Close()
		for rows.Next() {
			u, err := scanUser(rows)
			if err != nil {
				return s.fail(err)
			}
			out = append(out, u)
		}
		if err := rows.Err(); err != nil {
			return s.fail(err)
		}
		if len(out) > limit {
			out = out[:limit]
			next = userCursor(out[limit-1])
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, next, nil
}

// userIn reads one user in the caller's transaction (ErrNotFound for an id the view does not list).
func (s *Store) userIn(ctx context.Context, tx pgx.Tx, id string) (User, error) {
	u, err := scanUser(tx.QueryRow(ctx, sqlUserRows+` WHERE u.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, s.fail(err)
	}
	return u, nil
}

// m3DetailIn reads module 3's entitlement and delivery state of a listed user. Converged is the entitlements package's own definition (SyncState.Converged), never a second copy of it.
func (s *Store) m3DetailIn(ctx context.Context, tx pgx.Tx, id string) (M3Detail, error) {
	var (
		d     M3Detail
		until *time.Time
		st    entitlements.SyncState
		hasS  bool
		obsV  *int64
	)
	err := tx.QueryRow(ctx, `SELECT COALESCE(e.enabled AND (e.enabled_until IS NULL OR e.enabled_until > clock_timestamp()), false), e.enabled_until,
			s.user_id IS NOT NULL, COALESCE(s.want_suspended, false), COALESCE(s.want_version, 0), COALESCE(s.converged_version, 0), COALESCE(s.observed, 'unknown'), s.observed_version
		FROM platform.listable_users u
		LEFT JOIN platform.m3_entitlements e ON e.user_id = u.id
		LEFT JOIN platform.m3_sync s ON s.user_id = u.id
		WHERE u.id = $1::uuid`, id).Scan(&d.Enabled, &until, &hasS, &st.WantSuspended, &st.WantVersion, &st.ConvergedVersion, &st.Observed, &obsV)
	if errors.Is(err, pgx.ErrNoRows) {
		return M3Detail{}, ErrNotFound
	}
	if err != nil {
		return M3Detail{}, s.fail(err)
	}
	st.Exists, st.ObservedVersion = hasS, obsV
	d.Until = utcPtr(until)
	d.Wanted, d.Observed, d.Converged = m3Words(st)
	return d, nil
}

// m3Words are the three words of a delivery state: what is wanted, what was seen, and whether they agree at the wanted version.
func m3Words(st entitlements.SyncState) (wanted, observed string, converged bool) {
	wanted = "none"
	if st.Exists {
		wanted = "active"
		if st.WantSuspended {
			wanted = "suspended"
		}
	}
	observed = "unknown"
	if st.Exists && (st.Observed == "active" || st.Observed == "suspended") {
		observed = st.Observed
	}
	return wanted, observed, st.Converged()
}

// GetUser is one user with module 3's wanted and observed state and the ten most recent jobs (id, module, status, created_at: metadata only).
func (s *Store) GetUser(ctx context.Context, adminID, userID string) (UserDetail, error) {
	var d UserDetail
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		id, ok := userKey(userID)
		if !ok {
			return ErrNotFound
		}
		u, err := s.userIn(ctx, tx, id)
		if err != nil {
			return err
		}
		m3, err := s.m3DetailIn(ctx, tx, id)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id::text, module_id, status, created_at FROM platform.jobs WHERE user_id = $1::uuid ORDER BY created_at DESC, id DESC LIMIT $2`, id, recentJobsInUser)
		if err != nil {
			return s.fail(err)
		}
		defer rows.Close()
		jobs := []JobBrief{}
		for rows.Next() {
			var j JobBrief
			if err := rows.Scan(&j.ID, &j.Module, &j.Status, &j.CreatedAt); err != nil {
				return s.fail(err)
			}
			j.CreatedAt = j.CreatedAt.UTC()
			jobs = append(jobs, j)
		}
		if err := rows.Err(); err != nil {
			return s.fail(err)
		}
		d = UserDetail{User: u, M3: m3, RecentJobs: jobs}
		return nil
	})
	if err != nil {
		return UserDetail{}, err
	}
	return d, nil
}

// ---- invite ----

// InviteReq is an invitation: the address to invite, why, and the public address the invitation link should land on (the web app; "" leaves it to the login service's own default).
type InviteReq struct {
	Email       string
	Reason      string
	RedirectURL string
}

// InviteIncompleteError says the invitation WAS sent (the login exists at the login service and the person has the mail) but the platform's own user row, or the audit row that goes with it, could not be
// written. The login is orphaned: it can sign in at the login service but has no platform user, so every platform route refuses it. A retry of the same invitation is answered "already exists" by the
// login service. The operator repairs it with the create-first-admin style tool, with the login id this error carries. It is logged by the API under the request id and never sent to a client.
type InviteIncompleteError struct {
	AuthUserID string
	Cause      error
}

func (e *InviteIncompleteError) Error() string {
	return "admin: the invitation was sent but the platform user row was not saved (login " + e.AuthUserID + "): " + e.Cause.Error()
}
func (e *InviteIncompleteError) Unwrap() error { return e.Cause }

// InviteUser invites an address: it validates and normalises it with the platform's one address rule (internal/norm), refuses one that already is a user, asks the login service to invite it (WITHOUT a
// database transaction open: a call to another service never holds one), then, in ONE transaction, creates the platform user row with the login's id as both id and auth_user_id (exactly as create-first-admin does) and
// writes the audit row. There is no ON CONFLICT: a conflict is an error, never a silent success on a row that belongs to somebody else.
//
// The login service's own refusals pass through: ErrAlreadyExists (the address has a login), ErrInviteUnavailable (not configured, or it could not be asked). If the invitation succeeded and the row could not be
// written, the answer is *InviteIncompleteError. A retry after that finds the login already registered and answers ErrAlreadyExists; the operator repairs the orphan.
func (s *Store) InviteUser(ctx context.Context, adminID string, req InviteReq, inv Inviter) (User, error) {
	var (
		email  string
		reason string
	)
	// 1. who may, what is wanted, and whether the address is already a user: a short transaction of its own that is over before the login service is called
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		var err error
		if reason, err = CleanReason(req.Reason); err != nil {
			return err
		}
		if email, err = norm.Validate(req.Email); err != nil {
			return Invalid("email", "invalid")
		}
		var one int
		err = tx.QueryRow(ctx, `SELECT 1 FROM platform.listable_users WHERE email = $1`, email).Scan(&one)
		switch {
		case err == nil:
			return ErrAlreadyExists
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		}
		return s.fail(err)
	})
	if err != nil {
		return User{}, err
	}
	if inviterIsNil(inv) {
		return User{}, ErrInviteUnavailable
	}
	// 2. the invitation, with no transaction open
	authID, err := inv.Invite(ctx, email, req.RedirectURL)
	switch {
	case err == nil:
	case errors.Is(err, ErrAlreadyExists):
		return User{}, ErrAlreadyExists
	case errors.Is(err, ErrInvalid):
		return User{}, Invalid("email", "invalid")
	default:
		return User{}, ErrInviteUnavailable
	}
	id, ok := uuidKey(authID)
	if !ok || id == "00000000-0000-0000-0000-000000000000" {
		return User{}, &InviteIncompleteError{AuthUserID: "unknown", Cause: errors.New("the login service answered an id that is not a uuid")}
	}
	// 3. the row and its audit row, in one transaction that a client going away cannot cancel (the person has the mail already)
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	var u User
	err = s.Tx(wctx, adminID, func(tx pgx.Tx, a Admin) error {
		if _, err := tx.Exec(wctx, `INSERT INTO public.users (id, auth_user_id, email) VALUES ($1::uuid, $1::uuid, $2)`, id, email); err != nil {
			return s.fail(err)
		}
		if err := s.WriteAuditIn(wctx, tx, a.ID, Audit{Action: ActionUserInvite, TargetType: "user", TargetID: id, TargetUserID: id, Reason: reason, Details: map[string]any{}}); err != nil {
			return err
		}
		var err error
		u, err = s.userIn(wctx, tx, id)
		return err
	})
	if err != nil {
		return User{}, &InviteIncompleteError{AuthUserID: id, Cause: err}
	}
	return u, nil
}

// inviterIsNil is true for no inviter and for a typed nil pointer in the interface (an unconfigured client).
func inviterIsNil(inv Inviter) bool {
	if inv == nil {
		return true
	}
	v := reflect.ValueOf(inv)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// ---- switch off and on ----

// SetUserActive switches a user off (active=false: public.users.is_active, which every request re-reads, so the effect is at once; nothing is revoked at the login service) or back on. An administrator cannot switch
// themselves off (ErrConflict), the system user is not a user here (ErrNotFound), and a user already in the wanted state is ErrConflict (nothing is done and no audit row is written for a thing that did not happen).
func (s *Store) SetUserActive(ctx context.Context, adminID, userID string, active bool, reason string) (User, error) {
	var out User
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		why, err := CleanReason(reason)
		if err != nil {
			return err
		}
		id, ok := userKey(userID)
		if !ok {
			return ErrNotFound
		}
		if !active && id == a.ID {
			return ErrConflict // an administrator cannot lock themselves out
		}
		var cur bool
		if err := tx.QueryRow(ctx, `SELECT is_active FROM platform.listable_users WHERE id = $1::uuid`, id).Scan(&cur); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return s.fail(err)
		}
		if cur == active {
			return ErrConflict
		}
		tag, err := tx.Exec(ctx, `UPDATE public.users SET is_active = $2 WHERE id = $1::uuid AND is_active = $3`, id, active, cur)
		if err != nil {
			return s.fail(err)
		}
		if tag.RowsAffected() != 1 {
			return ErrConflict // somebody switched it between the read and the write
		}
		action := ActionUserEnable
		if !active {
			action = ActionUserDisable
		}
		if err := s.WriteAuditIn(ctx, tx, a.ID, Audit{Action: action, TargetType: "user", TargetID: id, TargetUserID: id, Reason: why, Details: map[string]any{"is_active": active}}); err != nil {
			return err
		}
		out, err = s.userIn(ctx, tx, id)
		return err
	})
	if err != nil {
		return User{}, err
	}
	return out, nil
}

// pgErr returns the database error in err's chain.
func pgErr(err error) (*pgconn.PgError, bool) {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe, true
	}
	return nil, false
}

// The bounds of a keyset cursor's time (microseconds since the Unix epoch): 0001-01-01 and 9999-12-31 UTC.
const (
	minCursorMicro int64 = -62135596800 * 1_000_000
	maxCursorMicro int64 = 253402300799 * 1_000_000
)
