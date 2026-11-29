//go:build harness

package harness

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// adminEnrolObjects is the CONTROL (present) and the ASSERTION (absent) of platform_0024's down. Before it: the three tables (enrolment codes, factors, sessions), the six trigger functions (four of them
// SECURITY DEFINER) and the two writers of platform.admins (both SECURITY DEFINER), the triggers (an insert guard and an update guard on each table, and the refusals of a delete and a truncate), the two
// partial unique indexes that keep one live code and one registered factor per administrator, and the privileges are all there (platform_app: SELECT, INSERT and UPDATE of exactly the columns a rule needs,
// never code_hash; platform_admin: SELECT of the three; EXECUTE of the two writers for platform_app only), and the rules bite (lifecycleAdminEnrol). After it none of
// them is, and platform.admins and everything of 0023 and below are untouched.
func adminEnrolObjects(t *testing.T, c *pgx.Conn, present bool, when string) {
	t.Helper()
	expect := lifecycleCounter(t, c, present, when)
	expect("the three tables of 0024", 3,
		"SELECT count(*) FROM pg_class WHERE relnamespace = 'platform'::regnamespace AND relkind = 'r' AND relname::text IN ('admin_enrolment_codes', 'admin_factors', 'admin_sessions')")
	expect("the eight functions of 0024 (six trigger functions and the two writers of platform.admins)", 8,
		`SELECT count(*) FROM pg_proc WHERE pronamespace = 'platform'::regnamespace AND proname::text IN (
			'admin_enrolment_codes_guard_insert', 'admin_enrolment_codes_guard_update', 'admin_factors_guard_insert', 'admin_factors_guard_update',
			'admin_sessions_guard_insert', 'admin_sessions_guard_update', 'admin_grant', 'admin_deactivate')`)
	expect("the SECURITY DEFINER functions of 0024 (the three insert guards and the two writers)", 5,
		`SELECT count(*) FROM pg_proc WHERE pronamespace = 'platform'::regnamespace AND prosecdef AND proname::text IN (
			'admin_enrolment_codes_guard_insert', 'admin_factors_guard_insert', 'admin_sessions_guard_insert', 'admin_grant', 'admin_deactivate')`)
	expect("the twelve triggers of 0024 (on each table an insert guard, an update guard and the refusals of a delete and a truncate)", 12,
		`SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgname::text IN (
			'admin_enrolment_codes_guard_insert', 'admin_enrolment_codes_guard_update', 'admin_enrolment_codes_no_delete', 'admin_enrolment_codes_no_truncate',
			'admin_factors_guard_insert', 'admin_factors_guard_update', 'admin_factors_no_delete', 'admin_factors_no_truncate',
			'admin_sessions_guard_insert', 'admin_sessions_guard_update', 'admin_sessions_no_delete', 'admin_sessions_no_truncate')`)
	expect("the two partial unique indexes (one live code, one registered factor per administrator)", 2,
		`SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		 WHERE c.relnamespace = 'platform'::regnamespace AND c.relname::text IN ('admin_enrolment_codes_one_live', 'admin_factors_one_registered') AND i.indisunique AND i.indpred IS NOT NULL`)
	if present {
		for what, sql := range map[string]string{
			"platform_app SELECT of the codes":         "SELECT has_table_privilege('platform_app', 'platform.admin_enrolment_codes', 'SELECT')",
			"platform_app INSERT of the codes":         "SELECT has_table_privilege('platform_app', 'platform.admin_enrolment_codes', 'INSERT')",
			"platform_app UPDATE of used_at":           "SELECT has_column_privilege('platform_app', 'platform.admin_enrolment_codes', 'used_at', 'UPDATE')",
			"platform_app UPDATE of superseded_at":     "SELECT has_column_privilege('platform_app', 'platform.admin_enrolment_codes', 'superseded_at', 'UPDATE')",
			"platform_app SELECT of the factors":       "SELECT has_table_privilege('platform_app', 'platform.admin_factors', 'SELECT')",
			"platform_app INSERT of the factors":       "SELECT has_table_privilege('platform_app', 'platform.admin_factors', 'INSERT')",
			"platform_app UPDATE of verified_at":       "SELECT has_column_privilege('platform_app', 'platform.admin_factors', 'verified_at', 'UPDATE')",
			"platform_app UPDATE of removed_at":        "SELECT has_column_privilege('platform_app', 'platform.admin_factors', 'removed_at', 'UPDATE')",
			"platform_app SELECT of the sessions":      "SELECT has_table_privilege('platform_app', 'platform.admin_sessions', 'SELECT')",
			"platform_app INSERT of the sessions":      "SELECT has_table_privilege('platform_app', 'platform.admin_sessions', 'INSERT')",
			"platform_app UPDATE of revoked_at":        "SELECT has_column_privilege('platform_app', 'platform.admin_sessions', 'revoked_at', 'UPDATE')",
			"platform_app UPDATE of expires_at":        "SELECT has_column_privilege('platform_app', 'platform.admin_sessions', 'expires_at', 'UPDATE')",
			"platform_app UPDATE of verified_at (s)":   "SELECT has_column_privilege('platform_app', 'platform.admin_sessions', 'verified_at', 'UPDATE')",
			"platform_admin SELECT of the codes":       "SELECT has_table_privilege('platform_admin', 'platform.admin_enrolment_codes', 'SELECT')",
			"platform_admin SELECT of the factors":     "SELECT has_table_privilege('platform_admin', 'platform.admin_factors', 'SELECT')",
			"platform_admin SELECT of the sessions":    "SELECT has_table_privilege('platform_admin', 'platform.admin_sessions', 'SELECT')",
			"platform_app EXECUTE of admin_grant":      "SELECT has_function_privilege('platform_app', 'platform.admin_grant(uuid, uuid, text)', 'EXECUTE')",
			"platform_app EXECUTE of admin_deactivate": "SELECT has_function_privilege('platform_app', 'platform.admin_deactivate(uuid, uuid)', 'EXECUTE')",
		} {
			if !ledgerBool(t, c, sql) {
				t.Fatalf("%s: %s is not held", when, what)
			}
		}
		for what, sql := range map[string]string{
			"platform_app UPDATE of code_hash":      "SELECT has_column_privilege('platform_app', 'platform.admin_enrolment_codes', 'code_hash', 'UPDATE')",
			"platform_app UPDATE of expires_at (c)": "SELECT has_column_privilege('platform_app', 'platform.admin_enrolment_codes', 'expires_at', 'UPDATE')",
			"platform_app UPDATE of admin_id (c)":   "SELECT has_column_privilege('platform_app', 'platform.admin_enrolment_codes', 'admin_id', 'UPDATE')",
			"platform_app UPDATE of code_id":        "SELECT has_column_privilege('platform_app', 'platform.admin_factors', 'code_id', 'UPDATE')",
			"platform_app UPDATE of session_id":     "SELECT has_column_privilege('platform_app', 'platform.admin_sessions', 'session_id', 'UPDATE')",
			"platform_app UPDATE of admin_id (s)":   "SELECT has_column_privilege('platform_app', 'platform.admin_sessions', 'admin_id', 'UPDATE')",
			"platform_app DELETE of the codes":      "SELECT has_table_privilege('platform_app', 'platform.admin_enrolment_codes', 'DELETE')",
			"platform_app DELETE of the factors":    "SELECT has_table_privilege('platform_app', 'platform.admin_factors', 'DELETE')",
			"platform_app DELETE of the sessions":   "SELECT has_table_privilege('platform_app', 'platform.admin_sessions', 'DELETE')",
			"platform_app TRUNCATE of the sessions": "SELECT has_table_privilege('platform_app', 'platform.admin_sessions', 'TRUNCATE')",
			"platform_admin INSERT of the sessions": "SELECT has_table_privilege('platform_admin', 'platform.admin_sessions', 'INSERT')",
			"platform_app INSERT of admins":         "SELECT has_table_privilege('platform_app', 'platform.admins', 'INSERT')",
			"platform_app UPDATE of admins":         "SELECT has_table_privilege('platform_app', 'platform.admins', 'UPDATE')",
			"platform_admin EXECUTE of admin_grant": "SELECT has_function_privilege('platform_admin', 'platform.admin_grant(uuid, uuid, text)', 'EXECUTE')",
		} {
			if ledgerBool(t, c, sql) {
				t.Fatalf("%s: %s is held, and must not be", when, what)
			}
		}
	}
	lifecycleAdminEnrol(t, c, present, when)
}

// lifecycleAdminEnrol is the behavioural half of adminEnrolObjects, in a transaction that is ALWAYS rolled back: with platform_0024 each rule of the three tables refuses what it is meant to refuse, for its own
// constraint name, and the legal rows are accepted; without it the tables are not there.
func lifecycleAdminEnrol(t *testing.T, c *pgx.Conn, enforced bool, when string) {
	t.Helper()
	tx, err := c.Begin(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if !enforced {
		for _, tbl := range []string{"admin_enrolment_codes", "admin_factors", "admin_sessions"} {
			ledgerExpectRefused(t, tx, when+": naming "+tbl+", which is gone", "42P01", ledgerWhy{Message: tbl}, "SELECT count(*) FROM platform."+tbl)
		}
		return
	}
	id := func() string { return ledgerString(t, tx, "SELECT gen_random_uuid()::text") }
	adm, issuer, other := id(), id(), id()
	for _, u := range []string{adm, issuer, other} {
		mail := "aen-" + u + "@example.test"
		ledgerMust(t, tx, "INSERT INTO auth.users (id, email) VALUES ($1, $2)", u, mail)
		ledgerMust(t, tx, "INSERT INTO public.users (id, auth_user_id, email) VALUES ($1, $1, $2)", u, mail)
		ledgerMust(t, tx, "INSERT INTO platform.admins (id, display_name) VALUES ($1, 'Lifecycle Admin')", u)
	}
	hash := "ab" + ledgerString(t, tx, "SELECT repeat('0', 62)")
	const insCode = "INSERT INTO platform.admin_enrolment_codes (admin_id, code_hash, expires_at, issued_by) VALUES ($1, $2, now() + interval '30 minutes', $3)"

	// the codes
	ledgerExpectRefused(t, tx, when+": a code an administrator issued to themselves", "23514", ledgerWhy{Constraint: "admin_enrolment_codes_not_self_issued"}, insCode, adm, hash, adm)
	ledgerExpectRefused(t, tx, when+": a hash that is not a SHA-256 in hexadecimal", "23514", ledgerWhy{Constraint: "admin_enrolment_codes_hash_shape"}, insCode, adm, "not-a-hash", issuer)
	ledgerExpectRefused(t, tx, when+": a code that lives over 24 hours", "23514", ledgerWhy{Constraint: "admin_enrolment_codes_window"},
		"INSERT INTO platform.admin_enrolment_codes (admin_id, code_hash, expires_at, issued_by) VALUES ($1, $2, now() + interval '25 hours', $3)", adm, hash, issuer)
	ledgerExpectRefused(t, tx, when+": a code born used", "23514", ledgerWhy{Constraint: "admin_enrolment_code_starts_live"},
		"INSERT INTO platform.admin_enrolment_codes (admin_id, code_hash, expires_at, issued_by, used_at) VALUES ($1, $2, now() + interval '30 minutes', $3, now())", adm, hash, issuer)
	code := ledgerString(t, tx, "INSERT INTO platform.admin_enrolment_codes (admin_id, code_hash, expires_at, issued_by) VALUES ($1, $2, now() + interval '30 minutes', $3) RETURNING id::text", adm, hash, issuer)
	ledgerExpectRefused(t, tx, when+": a second live code of the same administrator", "23505", ledgerWhy{Constraint: "admin_enrolment_codes_one_live"}, insCode, adm, hash, issuer)
	ledgerExpectRefused(t, tx, when+": a change of the hash", "23001", ledgerWhy{Constraint: "admin_enrolment_code_identity_is_immutable"}, "UPDATE platform.admin_enrolment_codes SET code_hash = $2 WHERE id = $1", code, "cd"+hash[2:])
	ledgerExpectRefused(t, tx, when+": a delete", "23001", ledgerWhy{Message: "append-only"}, "DELETE FROM platform.admin_enrolment_codes WHERE id = $1", code)

	// the factors
	const insFactor = "INSERT INTO platform.admin_factors (factor_id, admin_id, code_id) VALUES ($1, $2, $3)"
	factor, factor2 := id(), id()
	otherCode := ledgerString(t, tx, "INSERT INTO platform.admin_enrolment_codes (admin_id, code_hash, expires_at, issued_by) VALUES ($1, $2, now() + interval '30 minutes', $3) RETURNING id::text", other, hash, issuer)
	ledgerExpectRefused(t, tx, when+": a factor enrolled with another administrator's code", "23514", ledgerWhy{Constraint: "admin_factor_needs_a_live_code"}, insFactor, factor, adm, otherCode)
	ledgerExpectOK(t, tx, when+": a factor enrolled with the administrator's own live code", insFactor, factor, adm, code)
	ledgerExpectOK(t, tx, when+": a second unverified factor with the same code", insFactor, factor2, adm, code)
	ledgerExpectRefused(t, tx, when+": a factor verified while its code is still unused", "23514", ledgerWhy{Constraint: "admin_factor_verified_with_its_code"}, "UPDATE platform.admin_factors SET verified_at = now() WHERE factor_id = $1", factor)
	ledgerExpectRefused(t, tx, when+": a session for an administrator with no registered factor", "23514", ledgerWhy{Constraint: "admin_session_needs_a_registered_factor"},
		"INSERT INTO platform.admin_sessions (session_id, admin_id, expires_at) VALUES ($1, $2, now() + interval '1 hour')", id(), adm)
	ledgerMust(t, tx, "UPDATE platform.admin_enrolment_codes SET used_at = now() WHERE id = $1", code)
	ledgerExpectOK(t, tx, when+": a factor verified in the transaction that used its code", "UPDATE platform.admin_factors SET verified_at = now() WHERE factor_id = $1", factor)
	ledgerExpectRefused(t, tx, when+": a second registered factor", "23505", ledgerWhy{Constraint: "admin_factors_one_registered"}, "UPDATE platform.admin_factors SET verified_at = now() WHERE factor_id = $1", factor2)

	// the sessions
	session := id()
	// an hour old, so that a later "now" is not the moment it was verified
	const insSession = "INSERT INTO platform.admin_sessions (session_id, admin_id, created_at, verified_at, expires_at) VALUES ($1, $2, now() - interval '1 hour', now() - interval '1 hour', now() + interval '12 hours')"
	ledgerExpectOK(t, tx, when+": a session for an administrator with a registered factor", insSession, session, adm)
	ledgerExpectRefused(t, tx, when+": a session that lives over seven days", "23514", ledgerWhy{Constraint: "admin_sessions_window"},
		"INSERT INTO platform.admin_sessions (session_id, admin_id, expires_at) VALUES ($1, $2, now() + interval '8 days')", id(), adm)
	ledgerExpectRefused(t, tx, when+": the end of a session moved with no new verification", "23514", ledgerWhy{Constraint: "admin_session_end_needs_a_verification"},
		"UPDATE platform.admin_sessions SET expires_at = expires_at + interval '1 hour' WHERE session_id = $1", session)
	ledgerExpectOK(t, tx, when+": a session revoked", "UPDATE platform.admin_sessions SET revoked_at = now() WHERE session_id = $1", session)
	ledgerExpectRefused(t, tx, when+": a revoked session brought back without a verification", "23514", ledgerWhy{Constraint: "admin_session_revoked_needs_a_verification"},
		"UPDATE platform.admin_sessions SET revoked_at = NULL WHERE session_id = $1", session)
	ledgerExpectOK(t, tx, when+": a revoked session brought back by a new verification", "UPDATE platform.admin_sessions SET revoked_at = NULL, verified_at = now(), expires_at = now() + interval '12 hours' WHERE session_id = $1", session)
	ledgerExpectRefused(t, tx, when+": a delete of a session", "23001", ledgerWhy{Message: "append-only"}, "DELETE FROM platform.admin_sessions WHERE session_id = $1", session)

	// the two writers of platform.admins
	ledgerExpectRefused(t, tx, when+": an administrator who switches themselves off", "23514", ledgerWhy{Constraint: "admin_deactivate_not_oneself"}, "SELECT platform.admin_deactivate($1::uuid, $1::uuid)", adm)
	ledgerExpectRefused(t, tx, when+": an actor who is no administrator granting", "23514", ledgerWhy{Constraint: "admin_is_active"}, "SELECT platform.admin_grant($1::uuid, $2::uuid, 'x')", id(), other)
}
