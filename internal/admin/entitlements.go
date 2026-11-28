package admin

// MODULE 3 ENTITLEMENTS (Phase 7): enabling a user for module 3 (with an optional end date), disabling them, and the screen that sets what the platform WANTS module 3 to be in against what it last SAW.
//
// THE ENTITLEMENT IS WRITTEN BY THE LEDGER. internal/entitlements records an m3_enable or m3_disable ledger row and a trigger derives platform.m3_entitlements (and raises the wanted state in platform.m3_sync);
// this package calls the store's In twins (EnableIn, DisableIn) inside the admin transaction, so the entitlement and its audit row (`m3.enable`, `m3.disable`) are ONE transaction: if the audit row cannot be
// written the entitlement is not changed.
//
// THE DATE. An end date must be in the future and at most 365 days away, judged by the DATABASE's clock (the same clock the entitlement trigger and the expiry loop use). This is the admin console's bound; the
// owner's 30-day default expiry is a separate setting of the platform and is not touched here.
//
// WHAT "CONVERGED" MEANS is entitlements.SyncState.Converged and nothing else: module 3 was SEEN in the wanted state at the wanted version. A user the platform has never delivered anything for has no bookkeeping, and
// is reported as wanted "none", converged false.

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/coldmail-platform/platform/internal/entitlements"
)

// The audit actions of this file.
const (
	ActionM3Enable  = "m3.enable"
	ActionM3Disable = "m3.disable"
)

// MaxM3Days is the furthest an end date may lie ahead.
const MaxM3Days = 365

// M3SyncRow is one user in the "wanted against observed" list.
type M3SyncRow struct {
	ID        string     `json:"id"`
	Email     string     `json:"email"`
	Enabled   bool       `json:"enabled"`
	Until     *time.Time `json:"until"`
	Wanted    string     `json:"wanted"`
	Observed  string     `json:"observed"`
	Converged bool       `json:"converged"`
}

// lockWait bounds how long an admin write waits for a lock another transaction holds (the user's module 3 lock, a price row a reserve holds): the same ten seconds as the money store's default.
const lockWait = "10000ms"

func (s *Store) boundWait(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, lockWait); err != nil {
		return s.fail(err)
	}
	return nil
}

// ents is the entitlement store the admin store writes through (its In twins need no pool).
func (s *Store) ents() *entitlements.Store { return entitlements.NewStore(s.pool) }

// entitlementFailure translates what the entitlement store says into this package's words.
func entitlementFailure(err error) error {
	switch {
	case errors.Is(err, entitlements.ErrAdminDisabled), errors.Is(err, entitlements.ErrUnknownAdmin):
		return ErrNotAdmin
	case errors.Is(err, entitlements.ErrUnknownUser), errors.Is(err, entitlements.ErrSystemUser):
		return ErrNotFound
	case errors.Is(err, entitlements.ErrUntilNotFuture):
		return Invalid("until", "not_in_the_future")
	case errors.Is(err, entitlements.ErrReasonTooLong):
		return Invalid("reason", "too_long")
	case errors.Is(err, entitlements.ErrInvalid):
		return Invalid("request", "invalid")
	}
	return err
}

// EnableM3 enables a user for module 3, until the given instant (nil: no end date). Enabling a user who is enabled already re-dates the entitlement.
func (s *Store) EnableM3(ctx context.Context, adminID, userID string, until *time.Time, reason string) (M3Detail, error) {
	var out M3Detail
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		why, err := CleanReason(reason)
		if err != nil {
			return err
		}
		if len(why) > entitlements.MaxReasonBytes {
			return Invalid("reason", "too_long")
		}
		id, ok := userKey(userID)
		if !ok {
			return ErrNotFound
		}
		if until != nil {
			var okFuture, okFar bool
			if err := tx.QueryRow(ctx, `SELECT $1::timestamptz >= now() + interval '1 second', $1::timestamptz <= now() + make_interval(days => $2::int)`, until.UTC(), MaxM3Days).Scan(&okFuture, &okFar); err != nil {
				return s.fail(err)
			}
			switch {
			case !okFuture:
				return Invalid("until", "not_in_the_future")
			case !okFar:
				return Invalid("until", "too_far")
			}
		}
		if err := s.requireListedUser(ctx, tx, id); err != nil {
			return err
		}
		if err := s.boundWait(ctx, tx); err != nil {
			return err
		}
		e, err := s.ents().EnableIn(ctx, tx, entitlements.EnableReq{UserID: id, Until: until, AdminID: a.ID, Reason: why, Key: randomKey("admin-m3-enable:")})
		if err != nil {
			return entitlementFailure(lockFailure(err))
		}
		details := map[string]any{"ledger_id": e.LedgerID, "until": nil}
		if until != nil {
			details["until"] = until.UTC().Format(time.RFC3339)
		}
		if err := s.WriteAuditIn(ctx, tx, a.ID, Audit{Action: ActionM3Enable, TargetType: "user", TargetID: id, TargetUserID: id, Reason: why, Details: details}); err != nil {
			return err
		}
		out, err = s.m3DetailIn(ctx, tx, id)
		return err
	})
	if err != nil {
		return M3Detail{}, err
	}
	return out, nil
}

// DisableM3 disables a user's module 3 entitlement. A user who has none, or whose is already disabled or expired, is ErrConflict: there is nothing to disable, and the ledger gets no row (a disable of nothing would
// only make module 3 be told to suspend a user it may not know).
func (s *Store) DisableM3(ctx context.Context, adminID, userID, reason string) (M3Detail, error) {
	var out M3Detail
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		why, err := CleanReason(reason)
		if err != nil {
			return err
		}
		if len(why) > entitlements.MaxReasonBytes {
			return Invalid("reason", "too_long")
		}
		id, ok := userKey(userID)
		if !ok {
			return ErrNotFound
		}
		if err := s.requireListedUser(ctx, tx, id); err != nil {
			return err
		}
		if err := s.boundWait(ctx, tx); err != nil {
			return err
		}
		// The user's module 3 lock first (the entitlement store takes the same lock again, which a session may do), so that "is there anything to disable" is read AFTER any writer ahead of us has finished:
		// two disables at once end in one ledger row and one ErrConflict, not two rows.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, entitlements.LockKey(id)); err != nil {
			return entitlementFailure(lockFailure(s.fail(err)))
		}
		var enabled bool
		switch err := tx.QueryRow(ctx, `SELECT enabled FROM platform.m3_entitlements WHERE user_id = $1::uuid`, id).Scan(&enabled); {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrConflict
		case err != nil:
			return s.fail(err)
		case !enabled:
			return ErrConflict
		}
		e, err := s.ents().DisableIn(ctx, tx, entitlements.DisableReq{UserID: id, AdminID: a.ID, Reason: why, Key: randomKey("admin-m3-disable:")})
		if err != nil {
			return entitlementFailure(lockFailure(err))
		}
		if err := s.WriteAuditIn(ctx, tx, a.ID, Audit{Action: ActionM3Disable, TargetType: "user", TargetID: id, TargetUserID: id, Reason: why, Details: map[string]any{"ledger_id": e.LedgerID}}); err != nil {
			return err
		}
		out, err = s.m3DetailIn(ctx, tx, id)
		return err
	})
	if err != nil {
		return M3Detail{}, err
	}
	return out, nil
}

// lockFailure turns the database's lock timeout (the wait of boundWait ran out) into ErrConflict: the same operation is being done by somebody else, and retrying is safe.
func lockFailure(err error) error {
	if pe, ok := pgErr(err); ok && pe.Code == "55P03" {
		return ErrConflict
	}
	return err
}

// convergedSQL is the SQL form of entitlements.SyncState.Converged over the columns of platform.m3_sync (alias s): converged_version = want_version, observed at that version, and observed equal to the wanted
// state. COALESCE makes it a definite boolean (observed_version is NULL until the first observation, and a NULL would make NOT(converged) NULL and drop a diverged row from the list). A harness test holds
// this text to the Go definition over every shape of row.
const convergedSQL = `(s.converged_version = s.want_version AND COALESCE(s.observed_version = s.want_version, false) AND s.observed = CASE WHEN s.want_suspended THEN 'suspended' ELSE 'active' END)`

// M3Sync lists the users module 3 has been told about, by user id: with onlyDiverged, only those whose wanted state is not the state module 3 was last seen in (Converged() false). cursor is the next_cursor of
// the page before; limit 1 to 200.
func (s *Store) M3Sync(ctx context.Context, adminID string, onlyDiverged bool, cursor string, limit int) ([]M3SyncRow, string, error) {
	var (
		out  []M3SyncRow
		next string
	)
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		if err := checkLimit(limit); err != nil {
			return err
		}
		var after any
		if parts, ok := parseKeysetToken(cursor, 1); !ok {
			return Invalid("cursor", "malformed")
		} else if parts != nil {
			id, ok := uuidKey(parts[0])
			if !ok {
				return Invalid("cursor", "malformed")
			}
			after = id
		}
		rows, err := tx.Query(ctx, `SELECT u.id::text, u.email,
				COALESCE(e.enabled AND (e.enabled_until IS NULL OR e.enabled_until > clock_timestamp()), false), e.enabled_until,
				s.want_suspended, s.want_version, s.converged_version, s.observed, s.observed_version
			FROM platform.m3_sync s
			JOIN platform.listable_users u ON u.id = s.user_id
			LEFT JOIN platform.m3_entitlements e ON e.user_id = s.user_id
			WHERE ($1::boolean IS NOT TRUE OR NOT `+convergedSQL+`)
			  AND ($2::uuid IS NULL OR s.user_id > $2::uuid)
			ORDER BY s.user_id
			LIMIT $3`, onlyDiverged, after, limit+1)
		if err != nil {
			return s.fail(err)
		}
		defer rows.Close()
		out = []M3SyncRow{}
		for rows.Next() {
			var (
				r     M3SyncRow
				until *time.Time
				st    = entitlements.SyncState{Exists: true}
			)
			if err := rows.Scan(&r.ID, &r.Email, &r.Enabled, &until, &st.WantSuspended, &st.WantVersion, &st.ConvergedVersion, &st.Observed, &st.ObservedVersion); err != nil {
				return s.fail(err)
			}
			r.Until = utcPtr(until)
			r.Wanted, r.Observed, r.Converged = m3Words(st)
			out = append(out, r)
		}
		if err := rows.Err(); err != nil {
			return s.fail(err)
		}
		if len(out) > limit {
			out = out[:limit]
			next = keysetToken(out[limit-1].ID)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, next, nil
}
