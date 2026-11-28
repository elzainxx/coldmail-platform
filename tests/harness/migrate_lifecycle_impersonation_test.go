//go:build harness

package harness

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// impersonationObjects is the CONTROL (present) and the ASSERTION (absent) of platform_0023's down: before it, the table of impersonations, its two trigger functions and the closing function (all three in the
// catalog, the two SECURITY DEFINER), the four triggers (the two guards and the refusals of a delete and a truncate), the unique partial index that keeps one open impersonation per admin, and the privileges
// (platform_app: SELECT, INSERT and UPDATE of three columns, platform_admin: SELECT, EXECUTE of the closing function for platform_app only) are there, and the rules bite (lifecycleImpersonations); after it none
// of them is.
func impersonationObjects(t *testing.T, c *pgx.Conn, present bool, when string) {
	t.Helper()
	expect := lifecycleCounter(t, c, present, when)
	expect("the table platform.impersonations", 1,
		"SELECT count(*) FROM pg_class WHERE relnamespace = 'platform'::regnamespace AND relkind = 'r' AND relname::text = 'impersonations'")
	expect("the three functions of 0023 (the two guards and the closing function)", 3,
		"SELECT count(*) FROM pg_proc WHERE pronamespace = 'platform'::regnamespace AND proname::text IN ('impersonations_guard_insert', 'impersonations_guard_update', 'impersonation_close_expired')")
	expect("the SECURITY DEFINER functions of 0023 (the insert guard and the closing function)", 2,
		"SELECT count(*) FROM pg_proc WHERE pronamespace = 'platform'::regnamespace AND proname::text IN ('impersonations_guard_insert', 'impersonation_close_expired') AND prosecdef")
	expect("the four triggers of 0023", 4,
		"SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgname::text IN ('impersonations_guard_insert', 'impersonations_guard_update', 'impersonations_no_delete', 'impersonations_no_truncate')")
	expect("the unique partial index that keeps one open impersonation per admin", 1,
		`SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		 WHERE c.relnamespace = 'platform'::regnamespace AND c.relname::text = 'impersonations_one_open_per_admin' AND i.indisunique AND i.indpred IS NOT NULL`)
	if present {
		// the privileges, as the catalog states them: the application inserts and may update exactly the three columns that close and count a row; nobody deletes; the break-glass role reads
		for what, sql := range map[string]string{
			"platform_app SELECT":                "SELECT has_table_privilege('platform_app', 'platform.impersonations', 'SELECT')",
			"platform_app INSERT":                "SELECT has_table_privilege('platform_app', 'platform.impersonations', 'INSERT')",
			"platform_app UPDATE of ended_at":    "SELECT has_column_privilege('platform_app', 'platform.impersonations', 'ended_at', 'UPDATE')",
			"platform_app UPDATE of ended_by":    "SELECT has_column_privilege('platform_app', 'platform.impersonations', 'ended_by', 'UPDATE')",
			"platform_app UPDATE of requests":    "SELECT has_column_privilege('platform_app', 'platform.impersonations', 'requests', 'UPDATE')",
			"platform_admin SELECT":              "SELECT has_table_privilege('platform_admin', 'platform.impersonations', 'SELECT')",
			"platform_app EXECUTE of the closer": "SELECT has_function_privilege('platform_app', 'platform.impersonation_close_expired(uuid)', 'EXECUTE')",
		} {
			if !ledgerBool(t, c, sql) {
				t.Fatalf("%s: %s is not held", when, what)
			}
		}
		for what, sql := range map[string]string{
			"platform_app UPDATE of reason":     "SELECT has_column_privilege('platform_app', 'platform.impersonations', 'reason', 'UPDATE')",
			"platform_app UPDATE of expires_at": "SELECT has_column_privilege('platform_app', 'platform.impersonations', 'expires_at', 'UPDATE')",
			"platform_app UPDATE of user_id":    "SELECT has_column_privilege('platform_app', 'platform.impersonations', 'user_id', 'UPDATE')",
			"platform_app DELETE":               "SELECT has_table_privilege('platform_app', 'platform.impersonations', 'DELETE')",
			"platform_app TRUNCATE":             "SELECT has_table_privilege('platform_app', 'platform.impersonations', 'TRUNCATE')",
			"platform_admin INSERT":             "SELECT has_table_privilege('platform_admin', 'platform.impersonations', 'INSERT')",
			"platform_admin UPDATE":             "SELECT has_table_privilege('platform_admin', 'platform.impersonations', 'UPDATE')",
			"platform_admin EXECUTE of closer":  "SELECT has_function_privilege('platform_admin', 'platform.impersonation_close_expired(uuid)', 'EXECUTE')",
		} {
			if ledgerBool(t, c, sql) {
				t.Fatalf("%s: %s is held, and must not be", when, what)
			}
		}
	}
	lifecycleImpersonations(t, c, present, when)
}

// lifecycleImpersonations is the behavioural half of impersonationObjects, in a transaction that is ALWAYS rolled back. With platform_0023 a disabled admin and an administrator as a target are refused for their
// own constraint names and a legal row is accepted; without it the table is not there.
func lifecycleImpersonations(t *testing.T, c *pgx.Conn, enforced bool, when string) {
	t.Helper()
	tx, err := c.Begin(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	u := ledgerString(t, tx, "SELECT gen_random_uuid()::text")
	a := ledgerString(t, tx, "SELECT gen_random_uuid()::text")
	for _, id := range []string{u, a} {
		mail := "imp-" + id + "@example.test"
		ledgerMust(t, tx, "INSERT INTO auth.users (id, email) VALUES ($1, $2)", id, mail)
		ledgerMust(t, tx, "INSERT INTO public.users (id, auth_user_id, email) VALUES ($1, $1, $2)", id, mail)
	}
	ledgerMust(t, tx, "INSERT INTO platform.admins (id, display_name) VALUES ($1, 'Lifecycle Admin')", a)
	const ins = "INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, 'lifecycle', now() + interval '30 minutes')"
	if !enforced {
		ledgerExpectRefused(t, tx, when+": naming the table that is gone", "42P01", ledgerWhy{Message: "impersonations"}, "SELECT count(*) FROM platform.impersonations")
		return
	}
	ledgerExpectRefused(t, tx, when+": an administrator as the target", "23514", ledgerWhy{Constraint: "impersonation_target_is_not_an_admin"}, ins, a, a)
	ledgerMust(t, tx, "UPDATE platform.admins SET disabled_at = now() WHERE id = $1", a)
	ledgerExpectRefused(t, tx, when+": a disabled administrator", "23514", ledgerWhy{Constraint: "admin_is_active"}, ins, a, u)
	ledgerMust(t, tx, "UPDATE platform.admins SET disabled_at = NULL WHERE id = $1", a)
	ledgerExpectOK(t, tx, when+": an active administrator viewing an active user", ins, a, u)
	ledgerExpectRefused(t, tx, when+": a second open impersonation of the same administrator", "23505", ledgerWhy{Constraint: "impersonations_one_open_per_admin"}, ins, a, u)
}

// TestRunnerLifecycle_Down0023RefusesWhileAnImpersonationIsOnRecord: platform_0023's down says no (SQLSTATE 55000, naming how many) while the table holds a row (dropping it would erase the record of an
// administrator viewing as a user, which the audit log's rows point at), and the database is left exactly as it was (still at 0023, the table and its row still there). The table is a record that no role may
// delete from, so the refusal has no moving-it-away control of its own: the control is the same down on a database where nobody impersonated anyone, which passes and drops what 0023 built.
// It fails if the guard of the down is missing, if it counts wrongly, if it drops what it refused to, or if it refuses an empty table.
func TestRunnerLifecycle_Down0023RefusesWhileAnImpersonationIsOnRecord(t *testing.T) {
	s, admin := migratedScratch(t)
	ctx := testCtx(t)
	dir := repoMigrationsDir(t)
	envDown := migEnv(s.DSN, dir, map[string]string{"PLATFORM_MIGRATE_ALLOW_DOWN": "true"})
	chain := chainOnDisk(t, dir)
	at := -1
	for i, v := range chain {
		if v == "0023" {
			at = i
		}
	}
	if at < 1 {
		t.Fatalf("the chain on disk is %v: it holds no 0023 after other migrations", chain)
	}
	seed, err := admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ledgerSeed(t, seed)
	if err := seed.Commit(ctx); err != nil { // the migrator runs on its own connection: the rows must be committed
		t.Fatal(err)
	}
	migRollBackAbove(t, admin, envDown, chain, at)

	// one impersonation on record (written by the superuser, through the table's own rules: an administrator viewing an active user)
	ledgerMust(t, admin, "INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, 'on record', now() + interval '30 minutes')", ledgerAdminA, ledgerUserA)
	if n := ledgerInt64(t, admin, "SELECT count(*) FROM platform.impersonations"); n != 1 {
		t.Fatalf("the premise of the test: %d row(s), want 1", n)
	}
	res := runMigrator(t, envDown, "down", "0023")
	mustExit(t, res, 1, "down 0023 with an impersonation on record")
	mustContain(t, res.Stderr, "platform_0023 down: 1 impersonation(s)", "down 0023 with an impersonation on record")
	mustContain(t, res.Stderr, "55000", "down 0023 with an impersonation on record")
	if got := appliedVersions(t, admin); !sameStrings(got, chain[:at+1]) {
		t.Fatalf("a refused down 0023 changed the database: applied = %v, want %v", got, chain[:at+1])
	}
	impersonationObjects(t, admin, true, "after a refused down 0023")
	if n := ledgerInt64(t, admin, "SELECT count(*) FROM platform.impersonations"); n != 1 {
		t.Fatalf("a refused down 0023 left %d row(s), want 1", n)
	}

	// the control: a database where nobody impersonated anyone lets the same down through, and what it built is gone
	s2, admin2 := migratedScratch(t)
	env2 := migEnv(s2.DSN, dir, map[string]string{"PLATFORM_MIGRATE_ALLOW_DOWN": "true"})
	migRollBackAbove(t, admin2, env2, chain, at)
	mustExit(t, runMigrator(t, env2, "down", "0023"), 0, "down 0023 with an empty table")
	if got := appliedVersions(t, admin2); !sameStrings(got, chain[:at]) {
		t.Fatalf("after the down 0023 that passed: applied = %v, want %v", got, chain[:at])
	}
	impersonationObjects(t, admin2, false, "after the down 0023 that passed")
}
