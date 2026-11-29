package admin

// ENROLMENT AND SESSIONS (Phase 8, A2 and A3; Docs/phase-8-spec.md, decisions 2 and 3). This file is the platform's half of an administrator's second factor, for the one caller that has no session yet: the
// session routes (internal/session). It is a type of its own, Enrolment, and not a part of Store, because Store's rule is "every method goes through Tx, which asks for a live session" and an administrator who
// is enrolling or proving their second factor has none; these methods go through txNoSession (the administrator check without the session check) and are the only ones that do. A test reads the source and
// holds both sides: every exported method of Store reaches Tx, and txNoSession is called from this file alone.
//
// THE FLOW, as the session routes drive it:
//
//  1. Standing: who is this login? An active administrator or not; the registered factor, if any; whether the token's session has a live row (what `GET /session/me` says).
//  2. CheckCode: a code is presented. ONE refusal (ErrEnrolCodeInvalid) for every reason it does not let the administrator enrol: not shaped like a code, wrong, another administrator's, used, superseded, expired,
//     or the administrator already holds a registered factor. The hash is compared in constant time against the live code's, or against a value no code has when there is none, so that the work does not tell
//     the reasons apart. The code is NOT used here.
//  3. RegisterFactor: the login service made a factor; the platform records it (unverified) against the code that authorised it. The code stays unused.
//  4. FactorState, then CompleteVerification: after the login service accepted a TOTP code of a registered factor, in ONE transaction: the first time, the code is used and the factor becomes verified (the database
//     refuses a factor that is verified while its code is not used in the same transaction), and, every time, the session gets its live row (or its row is brought back to life and its end moved: a new proof).
//  5. RevokeSession: signing out revokes the row first.
//
// WHAT IS NEVER HERE: a code in a log line, an error or an audit row. The code arrives as an argument of CheckCode, is hashed at once and is not kept.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/enrolcode"
)

var (
	// ErrEnrolCodeInvalid is THE refusal of everything about an enrolment code and its factor: the code is missing, malformed, wrong, another administrator's, used, replaced, expired, the administrator already has a
	// registered factor, or the factor's own code stopped being live. One error, so that nothing about the reason can reach a caller.
	ErrEnrolCodeInvalid = errors.New("admin: the enrolment code is not valid")
	// ErrFactorUnknown: the factor is not one the platform enrolled for this administrator, or it was removed.
	ErrFactorUnknown = errors.New("admin: not a registered factor of this administrator")
)

// Enrolment is the pre-session half of the admin store. Build it with Store.Enrolment.
type Enrolment struct{ s *Store }

// Enrolment returns the enrolment half of the store (the same pool).
func (s *Store) Enrolment() *Enrolment { return &Enrolment{s: s} }

// Standing is what the platform knows of a login as an administrator.
type Standing struct {
	// AdminID is the administrator's id (public.users.id); "" when the login is no ACTIVE administrator.
	AdminID     string
	DisplayName string
	// FactorID is the registered factor (enrolled by the platform, verified, not removed); "" when there is none, which is the state in which the administrator can only enrol with a code.
	FactorID string
	// SessionLive says whether the session asked about has a live row for this administrator.
	SessionLive bool
}

const sqlStanding = `SELECT a.id::text, a.display_name,
	COALESCE((SELECT f.factor_id::text FROM platform.admin_factors f WHERE f.admin_id = a.id AND f.verified_at IS NOT NULL AND f.removed_at IS NULL), ''),
	EXISTS (SELECT 1 FROM platform.admin_sessions s WHERE s.session_id = $2::uuid AND s.admin_id = a.id AND s.revoked_at IS NULL AND s.expires_at > now())
	FROM platform.listable_users u JOIN platform.admins a ON a.id = u.id
	WHERE u.auth_user_id = $1::uuid AND u.is_active AND a.disabled_at IS NULL`

// Standing reads the standing of the login (its auth user id, the verified token's subject) and of the session (the token's session id; "" for none). A login that is no active administrator has the zero
// Standing and no error: that is an answer, not a failure.
func (e *Enrolment) Standing(ctx context.Context, authUserID, sessionID string) (Standing, error) {
	if !sessionIDRe.MatchString(authUserID) { // the same shape: a canonical lower-case uuid
		return Standing{}, nil
	}
	var sid any
	if sessionIDRe.MatchString(sessionID) {
		sid = sessionID
	}
	var st Standing
	err := e.s.pool.QueryRow(ctx, sqlStanding, authUserID, sid).Scan(&st.AdminID, &st.DisplayName, &st.FactorID, &st.SessionLive)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Standing{}, nil
	case err != nil:
		return Standing{}, e.s.fail(err)
	}
	return st, nil
}

const sqlLiveCode = `SELECT c.id::text, c.code_hash,
	EXISTS (SELECT 1 FROM platform.admin_factors f WHERE f.admin_id = a.id AND f.verified_at IS NOT NULL AND f.removed_at IS NULL)
	FROM platform.admins a
	LEFT JOIN platform.admin_enrolment_codes c ON c.admin_id = a.id AND c.used_at IS NULL AND c.superseded_at IS NULL AND c.expires_at > now()
	WHERE a.id = $1::uuid AND a.disabled_at IS NULL`

// CheckCode says whether the code lets the administrator enrol now, without using it: it returns the id of the live code (the factor is recorded against it) or ErrEnrolCodeInvalid, for every reason alike
// (see the flow above). ErrNotAdmin only when the administrator is gone altogether between the caller's own check and this one.
func (e *Enrolment) CheckCode(ctx context.Context, adminID, code string) (codeID string, err error) {
	if !sessionIDRe.MatchString(adminID) {
		return "", ErrNotAdmin
	}
	canonical, shaped := enrolcode.Normalize(code)
	presented := enrolcode.Hash(canonical) // a malformed code is hashed too (the hash of nothing), so the steps below are the same for every input
	var (
		id        *string
		stored    *string
		hasFactor bool
	)
	switch err := e.s.pool.QueryRow(ctx, sqlLiveCode, adminID).Scan(&id, &stored, &hasFactor); {
	case errors.Is(err, pgx.ErrNoRows):
		return "", ErrNotAdmin
	case err != nil:
		return "", e.s.fail(err)
	}
	against := enrolcode.Absent
	if stored != nil {
		against = *stored
	}
	match := enrolcode.Equal(presented, against) // always made, whatever came before
	if !(match && shaped && id != nil && !hasFactor) {
		return "", ErrEnrolCodeInvalid
	}
	return *id, nil
}

// RegisterFactor records a factor the login service just created for the administrator, unverified, against the code that authorised it. The database refuses it unless the code is the administrator's own and
// live and the administrator has no registered factor (ErrEnrolCodeInvalid); the code stays unused.
func (e *Enrolment) RegisterFactor(ctx context.Context, adminID, codeID, factorID string) error {
	if err := actor.RequireWritable(ctx); err != nil {
		return err
	}
	if !sessionIDRe.MatchString(codeID) || !impUUID.MatchString(factorID) {
		return ErrEnrolCodeInvalid
	}
	return e.s.txNoSession(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.admin_factors (factor_id, admin_id, code_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`, lowerUUID(factorID), a.ID, codeID); err != nil {
			return e.mapPG(err)
		}
		return nil
	})
}

// FactorState is what the platform knows of one factor of one administrator.
type FactorState struct {
	// Registered: the platform enrolled this factor for this administrator and it has not been removed.
	Registered bool
	// Verified: it was verified at least once (the administrator's registered factor); false for one that is still waiting for its first code.
	Verified bool
	// CodeLive: the code that authorised it is still live (unused, not replaced, not expired): what an unverified factor needs to be verified.
	CodeLive bool
}

const sqlFactorState = `SELECT f.verified_at IS NOT NULL, (c.used_at IS NULL AND c.superseded_at IS NULL AND c.expires_at > now())
	FROM platform.admin_factors f JOIN platform.admin_enrolment_codes c ON c.id = f.code_id
	WHERE f.factor_id = $2::uuid AND f.admin_id = $1::uuid AND f.removed_at IS NULL`

// FactorState reads the state of one factor of the administrator. A factor that is not the administrator's, or was removed, is the zero FactorState.
func (e *Enrolment) FactorState(ctx context.Context, adminID, factorID string) (FactorState, error) {
	if !sessionIDRe.MatchString(adminID) || !impUUID.MatchString(factorID) {
		return FactorState{}, nil
	}
	var st FactorState
	err := e.s.pool.QueryRow(ctx, sqlFactorState, adminID, lowerUUID(factorID)).Scan(&st.Verified, &st.CodeLive)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return FactorState{}, nil
	case err != nil:
		return FactorState{}, e.s.fail(err)
	}
	st.Registered = true
	return st, nil
}

// The session row of a verification: new, or (the same session verifying again, a fresh code for the break-glass, or a session that was revoked or ran out) brought back with a new end. The WHERE keeps another
// administrator's row for the same session id out of reach.
const sqlUpsertSession = `INSERT INTO platform.admin_sessions (session_id, admin_id, expires_at)
	VALUES ($1::uuid, $2::uuid, now() + make_interval(secs => $3::double precision))
	ON CONFLICT (session_id, admin_id) DO UPDATE SET verified_at = now(), expires_at = EXCLUDED.expires_at, revoked_at = NULL`

// CompleteVerification is what the platform does once the login service has accepted a TOTP code of the administrator's factor, in ONE transaction. The first time (the factor is still unverified) the factor's
// code is used and the factor becomes verified; always, the session (the new token's session id) gets its live row for ttl (PLATFORM_ADMIN_SESSION_HOURS). ErrFactorUnknown for a factor the platform did not
// enrol for this administrator (or removed); ErrEnrolCodeInvalid when the code of an unverified factor stopped being live; nothing is written in either case. first says whether this verification registered the factor.
func (e *Enrolment) CompleteVerification(ctx context.Context, adminID, factorID, sessionID string, ttl time.Duration) (first bool, err error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return false, err
	}
	if !impUUID.MatchString(factorID) || !sessionIDRe.MatchString(sessionID) || ttl < time.Second {
		return false, ErrFactorUnknown
	}
	err = e.s.txNoSession(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		var (
			verified bool
			codeID   string
		)
		switch err := tx.QueryRow(ctx, `SELECT verified_at IS NOT NULL, code_id::text FROM platform.admin_factors WHERE factor_id = $1::uuid AND admin_id = $2::uuid AND removed_at IS NULL FOR UPDATE`,
			lowerUUID(factorID), a.ID).Scan(&verified, &codeID); {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrFactorUnknown
		case err != nil:
			return e.s.fail(err)
		}
		if !verified {
			// the code first, in this transaction: the factor's own trigger refuses a verification whose code was not used at this very now()
			tag, err := tx.Exec(ctx, `UPDATE platform.admin_enrolment_codes SET used_at = now()
				WHERE id = $1::uuid AND admin_id = $2::uuid AND used_at IS NULL AND superseded_at IS NULL AND expires_at > now()`, codeID, a.ID)
			if err != nil {
				return e.mapPG(err)
			}
			if tag.RowsAffected() != 1 {
				return ErrEnrolCodeInvalid
			}
			tag, err = tx.Exec(ctx, `UPDATE platform.admin_factors SET verified_at = now() WHERE factor_id = $1::uuid AND verified_at IS NULL AND removed_at IS NULL`, lowerUUID(factorID))
			if err != nil {
				return e.mapPG(err)
			}
			if tag.RowsAffected() != 1 {
				return ErrEnrolCodeInvalid
			}
			first = true
		}
		if _, err := tx.Exec(ctx, sqlUpsertSession, sessionID, a.ID, ttl.Seconds()); err != nil {
			return e.mapPG(err)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return first, nil
}

// RevokeSession revokes the live row of a session, if there is one, at the database's now(): the first thing a sign-out does, before the login service is asked to end the session. It is the session's own
// holder who asks (the id comes from the cookie's own session), and revoking can only take access away, so there is no administrator check; n says how many rows it revoked.
func (e *Enrolment) RevokeSession(ctx context.Context, sessionID string) (n int, err error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return 0, err
	}
	if !sessionIDRe.MatchString(sessionID) {
		return 0, nil
	}
	tag, err := e.s.pool.Exec(ctx, `UPDATE platform.admin_sessions SET revoked_at = now() WHERE session_id = $1::uuid AND revoked_at IS NULL`, sessionID)
	if err != nil {
		return 0, e.s.fail(err)
	}
	return int(tag.RowsAffected()), nil
}

// mapPG turns the database's refusals of these statements into the package's words; anything else is scrubbed and passed on.
func (e *Enrolment) mapPG(err error) error {
	pe, ok := pgErr(err)
	if !ok {
		return e.s.fail(err)
	}
	switch {
	case pe.Code == "23514" && pe.ConstraintName == "admin_is_active":
		return ErrNotAdmin
	case pe.Code == "23514" && (pe.ConstraintName == "admin_has_a_factor" || pe.ConstraintName == "admin_factor_needs_a_live_code" || pe.ConstraintName == "admin_factor_verified_with_its_code"):
		return ErrEnrolCodeInvalid
	case pe.Code == "23505" && (pe.ConstraintName == "admin_factors_pkey" || pe.ConstraintName == "admin_factors_one_registered"):
		return ErrEnrolCodeInvalid
	case pe.Code == "23514" && pe.ConstraintName == "admin_session_needs_a_registered_factor":
		return ErrFactorUnknown
	}
	return fmt.Errorf("admin: the enrolment statement failed: %w", e.s.fail(err))
}

// lowerUUID is the spelling the database stores an id in.
func lowerUUID(s string) string { return strings.ToLower(s) }
