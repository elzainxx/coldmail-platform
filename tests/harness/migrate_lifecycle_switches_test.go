//go:build harness

package harness

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// switchObjects is the CONTROL (present) and the ASSERTION (absent) of platform_0025's down. Before it: the two tables (the four switches and their history), the four functions (the two writers, and the update
// guard and the history writer, which are trigger functions; all four SECURITY DEFINER with a pinned search_path), the six triggers (on the switches the update guard, the history writer and the refusals of a
// delete and a truncate; on the history the append-only pair), the eight CHECKs, the four seeded rows (every switch there, disengaged, untouched, holding no prior) and the privileges (platform_app and platform_admin:
// SELECT of both tables and nothing else; EXECUTE of the two writers for platform_app only) are all there, and the rules bite (lifecycleSwitches). After it none of them is, and platform.admins and everything of
// 0024 and below are untouched.
func switchObjects(t *testing.T, c *pgx.Conn, present bool, when string) {
	t.Helper()
	switchStructure(t, c, present, when)
	if present {
		// the four seeded rows: every switch there, none engaged, none touched (a database nobody has used: the lifecycle test's, never one that holds a switch someone threw)
		if got := ledgerString(t, c, "SELECT string_agg(name || ':' || engaged::text || ':' || (changed_by IS NULL)::text || ':' || (prior IS NULL)::text, ',' ORDER BY name) FROM platform.switches"); got != "kill_m1:false:true:true,kill_m2:false:true:true,kill_m3:false:true:true,panic:false:true:true" {
			t.Fatalf("%s: the seeded switches are %q, want the four, disengaged, untouched and holding no prior", when, got)
		}
	}
	lifecycleSwitches(t, c, present, when)
}

// switchStructure is what switchObjects says about the catalog (the objects, the privileges) and nothing about the rows: it holds on a database where switches have been thrown, which the test of the refused down needs.
func switchStructure(t *testing.T, c *pgx.Conn, present bool, when string) {
	t.Helper()
	expect := lifecycleCounter(t, c, present, when)
	expect("the two tables of 0025", 2,
		"SELECT count(*) FROM pg_class WHERE relnamespace = 'platform'::regnamespace AND relkind = 'r' AND relname::text IN ('switches', 'switch_events')")
	expect("the four functions of 0025 (the two writers and the two trigger functions)", 4,
		"SELECT count(*) FROM pg_proc WHERE pronamespace = 'platform'::regnamespace AND proname::text IN ('switch_set', 'switch_prior_set', 'switches_guard_update', 'switches_record_event')")
	expect("the SECURITY DEFINER functions of 0025 (all four, each with a pinned search_path)", 4,
		`SELECT count(*) FROM pg_proc WHERE pronamespace = 'platform'::regnamespace AND prosecdef AND proname::text IN ('switch_set', 'switch_prior_set', 'switches_guard_update', 'switches_record_event')
		 AND EXISTS (SELECT 1 FROM unnest(COALESCE(proconfig, ARRAY[]::text[])) c WHERE c = 'search_path=pg_catalog, pg_temp')`)
	expect("the six triggers of 0025 (on the switches: the guard, the history writer, the refusals of a delete and of a truncate; on the history: the append-only pair)", 6,
		`SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgname::text IN ('switches_guard_update', 'switches_record_event', 'switches_no_delete', 'switches_no_truncate', 'switch_events_append_only', 'switch_events_no_truncate')`)
	expect("the eight CHECKs of the two tables", 8,
		`SELECT count(*) FROM pg_constraint WHERE contype = 'c' AND conrelid IN (to_regclass('platform.switches'), to_regclass('platform.switch_events')) AND conname::text IN (
			'switches_name_vocabulary', 'switches_reason_shape', 'switches_engaged_names_who_and_why', 'switches_untouched_is_disengaged', 'switches_prior_shape',
			'switch_events_event_vocabulary', 'switch_events_shape', 'switch_events_detail_is_an_object')`)
	if present {
		for what, sql := range map[string]string{
			"platform_app SELECT of the switches":         "SELECT has_table_privilege('platform_app', 'platform.switches', 'SELECT')",
			"platform_app SELECT of the history":          "SELECT has_table_privilege('platform_app', 'platform.switch_events', 'SELECT')",
			"platform_admin SELECT of the switches":       "SELECT has_table_privilege('platform_admin', 'platform.switches', 'SELECT')",
			"platform_admin SELECT of the history":        "SELECT has_table_privilege('platform_admin', 'platform.switch_events', 'SELECT')",
			"platform_app EXECUTE of switch_set":          "SELECT has_function_privilege('platform_app', 'platform.switch_set(uuid, text, boolean, text)', 'EXECUTE')",
			"platform_app EXECUTE of switch_prior_set":    "SELECT has_function_privilege('platform_app', 'platform.switch_prior_set(text, jsonb)', 'EXECUTE')",
			"platform_owner EXECUTE of switch_set (ctrl)": "SELECT has_function_privilege('platform_owner', 'platform.switch_set(uuid, text, boolean, text)', 'EXECUTE')",
		} {
			if !ledgerBool(t, c, sql) {
				t.Fatalf("%s: %s is not held", when, what)
			}
		}
		for _, role := range []string{"platform_app", "platform_admin"} {
			for _, rel := range []string{"platform.switches", "platform.switch_events"} {
				for _, priv := range []string{"INSERT", "UPDATE", "DELETE", "TRUNCATE"} {
					if ledgerBool(t, c, "SELECT has_table_privilege($1, $2, $3)", role, rel, priv) {
						t.Fatalf("%s: %s holds %s on %s, and must not (the two writers and the trigger are the only way in)", when, role, priv, rel)
					}
				}
			}
		}
		for what, sql := range map[string]string{
			"platform_admin EXECUTE of switch_set":       "SELECT has_function_privilege('platform_admin', 'platform.switch_set(uuid, text, boolean, text)', 'EXECUTE')",
			"platform_admin EXECUTE of switch_prior_set": "SELECT has_function_privilege('platform_admin', 'platform.switch_prior_set(text, jsonb)', 'EXECUTE')",
			"platform_app EXECUTE of the guard":          "SELECT has_function_privilege('platform_app', 'platform.switches_guard_update()', 'EXECUTE')",
			"platform_app EXECUTE of the history writer": "SELECT has_function_privilege('platform_app', 'platform.switches_record_event()', 'EXECUTE')",
		} {
			if ledgerBool(t, c, sql) {
				t.Fatalf("%s: %s is held, and must not be", when, what)
			}
		}
	}
}

// lifecycleSwitches is the behavioural half of switchObjects, in a transaction that is ALWAYS rolled back: with platform_0025 each rule of the two tables and the two writers refuses what it is meant to refuse,
// for its own constraint name, and the legal moves are accepted and leave their history row (written by the trigger); without it the tables and the writers are not there.
func lifecycleSwitches(t *testing.T, c *pgx.Conn, enforced bool, when string) {
	t.Helper()
	tx, err := c.Begin(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if !enforced {
		for _, tbl := range []string{"switches", "switch_events"} {
			ledgerExpectRefused(t, tx, when+": naming "+tbl+", which is gone", "42P01", ledgerWhy{Message: tbl}, "SELECT count(*) FROM platform."+tbl)
		}
		ledgerExpectRefused(t, tx, when+": calling switch_set, which is gone", "42883", ledgerWhy{Message: "switch_set"}, "SELECT platform.switch_set(gen_random_uuid(), 'panic', true, 'x')")
		ledgerExpectRefused(t, tx, when+": calling switch_prior_set, which is gone", "42883", ledgerWhy{Message: "switch_prior_set"}, "SELECT platform.switch_prior_set('kill_m1', NULL)")
		return
	}
	id := func() string { return ledgerString(t, tx, "SELECT gen_random_uuid()::text") }
	adm, gone := id(), id()
	for _, u := range []string{adm, gone} {
		mail := "swl-" + u + "@example.test"
		ledgerMust(t, tx, "INSERT INTO auth.users (id, email) VALUES ($1, $2)", u, mail)
		ledgerMust(t, tx, "INSERT INTO public.users (id, auth_user_id, email) VALUES ($1, $1, $2)", u, mail)
		ledgerMust(t, tx, "INSERT INTO platform.admins (id, display_name) VALUES ($1, 'Lifecycle Admin')", u)
	}
	ledgerMust(t, tx, "UPDATE platform.admins SET disabled_at = now() WHERE id = $1", gone)
	const set = "SELECT platform.switch_set($1::uuid, $2::text, $3::boolean, $4::text)"
	const prior = "SELECT platform.switch_prior_set($1::text, $2::jsonb)"
	history := func() string {
		return ledgerString(t, tx, "SELECT COALESCE(string_agg(switch_name || ':' || event || ':' || COALESCE(admin_id::text, '-') || ':' || COALESCE(reason, '-'), ',' ORDER BY id), '') FROM platform.switch_events")
	}

	// the writer: who, which switch, and what state; every refusal for its own name, and nothing left behind
	ledgerExpectRefused(t, tx, when+": a switch thrown by somebody who is no administrator", "23514", ledgerWhy{Constraint: "admin_is_active"}, set, id(), "panic", true, "lifecycle proof")
	ledgerExpectRefused(t, tx, when+": a switch thrown by no one", "23514", ledgerWhy{Constraint: "admin_is_active"}, set, nil, "panic", true, "lifecycle proof")
	ledgerExpectRefused(t, tx, when+": a switch thrown by a disabled administrator", "23514", ledgerWhy{Constraint: "admin_is_active"}, set, gone, "panic", true, "lifecycle proof")
	ledgerExpectRefused(t, tx, when+": a switch that is not one of the four", "P0002", ledgerWhy{Message: "no such switch"}, set, adm, "kill_m9", true, "lifecycle proof")
	ledgerExpectRefused(t, tx, when+": releasing a switch that is not engaged", "23514", ledgerWhy{Constraint: "switch_not_engaged"}, set, adm, "kill_m2", false, "lifecycle proof")
	ledgerExpectRefused(t, tx, when+": a reason that is too short", "23514", ledgerWhy{Constraint: "switches_reason_shape"}, set, adm, "kill_m2", true, "ab")
	ledgerExpectRefused(t, tx, when+": a reason with white space at its ends", "23514", ledgerWhy{Constraint: "switches_reason_shape"}, set, adm, "kill_m2", true, " padded ")
	if h := history(); h != "" {
		t.Fatalf("%s: the refused calls left history: %q", when, h)
	}

	// the legal move, its history row (the trigger's) and the repeat
	ledgerExpectOK(t, tx, when+": an active administrator engaging a switch", set, adm, "kill_m2", true, "lifecycle proof")
	if got, want := history(), "kill_m2:engage:"+adm+":lifecycle proof"; got != want {
		t.Fatalf("%s: after the engage the history is %q, want %q", when, got, want)
	}
	ledgerExpectRefused(t, tx, when+": engaging a switch that is engaged", "23514", ledgerWhy{Constraint: "switch_already_engaged"}, set, adm, "kill_m2", true, "lifecycle proof")
	ledgerExpectOK(t, tx, when+": releasing it", set, adm, "kill_m2", false, "lifecycle proof: released")
	if got, want := history(), "kill_m2:engage:"+adm+":lifecycle proof,kill_m2:release:"+adm+":lifecycle proof: released"; got != want {
		t.Fatalf("%s: after the release the history is %q, want %q", when, got, want)
	}

	// the module's prior: only a module's row, only a closed object in the vocabulary of its dial, recorded once and forgotten once, each with its own history row (no administrator, no reason)
	ledgerExpectRefused(t, tx, when+": a prior on the panic row", "23514", ledgerWhy{Constraint: "switch_prior_is_a_modules"}, prior, "panic", `{"value":"serving","source":"none"}`)
	ledgerExpectRefused(t, tx, when+": a prior in another module's vocabulary", "23514", ledgerWhy{Constraint: "switches_prior_shape"}, prior, "kill_m1", `{"value":"stopped","source":"none"}`)
	ledgerExpectRefused(t, tx, when+": a prior with a word the dial does not have", "23514", ledgerWhy{Constraint: "switches_prior_shape"}, prior, "kill_m2", `{"value":"nonsense","source":"none"}`)
	ledgerExpectRefused(t, tx, when+": a prior with a member too many", "23514", ledgerWhy{Constraint: "switches_prior_shape"}, prior, "kill_m2", `{"value":"serving","source":"none","note":"x"}`)
	if !ledgerBool(t, tx, prior, "kill_m1", `{"value":"serving","source":"env"}`) {
		t.Fatalf("%s: a legal prior was not recorded", when)
	}
	if ledgerBool(t, tx, prior, "kill_m1", `{"value":"reject","source":"override"}`) {
		t.Fatalf("%s: a prior was recorded over one already held (it must only be recorded when there is none)", when)
	}
	if got := ledgerString(t, tx, "SELECT prior::text FROM platform.switches WHERE name = 'kill_m1'"); got != `{"value": "serving", "source": "env"}` {
		t.Fatalf("%s: the prior held is %q, want the first one", when, got)
	}
	if !ledgerBool(t, tx, prior, "kill_m1", nil) || ledgerBool(t, tx, prior, "kill_m1", nil) {
		t.Fatalf("%s: a prior must be forgotten once and the second forgetting must change nothing", when)
	}
	if got := ledgerString(t, tx, "SELECT string_agg(event || ':' || (admin_id IS NULL)::text || ':' || (reason IS NULL)::text, ',' ORDER BY id) FROM platform.switch_events WHERE switch_name = 'kill_m1'"); got != "prior_set:true:true,prior_clear:true:true" {
		t.Fatalf("%s: the history of the prior is %q, want a prior_set and a prior_clear, each with no administrator and no reason", when, got)
	}

	// the history has no writer but the trigger, and the rows are for ever
	ledgerExpectRefused(t, tx, when+": a history row of an engage that names no administrator", "23514", ledgerWhy{Constraint: "switch_events_shape"}, "INSERT INTO platform.switch_events (switch_name, event, reason) VALUES ('panic', 'engage', 'x')")
	ledgerExpectRefused(t, tx, when+": a history row of a word the history does not have", "23514", ledgerWhy{Constraint: "switch_events_event_vocabulary"}, "INSERT INTO platform.switch_events (switch_name, event) VALUES ('panic', 'bogus')")
	ledgerExpectRefused(t, tx, when+": an edit of the history", "23001", ledgerWhy{Message: "append-only"}, "UPDATE platform.switch_events SET reason = 'edited'")
	ledgerExpectRefused(t, tx, when+": a delete from the history", "23001", ledgerWhy{Message: "append-only"}, "DELETE FROM platform.switch_events")
	ledgerExpectRefused(t, tx, when+": a delete of a switch", "23001", ledgerWhy{Message: "append-only"}, "DELETE FROM platform.switches")
	ledgerExpectRefused(t, tx, when+": a truncate of the switches", "23001", ledgerWhy{Message: "append-only"}, "TRUNCATE platform.switches CASCADE")

	// the update guard: a switch changes only through an administrator's act
	ledgerExpectRefused(t, tx, when+": a switch renamed", "23001", ledgerWhy{Constraint: "switches_name_never_changes"}, "UPDATE platform.switches SET name = 'kill_m9' WHERE name = 'kill_m3'")
	ledgerExpectRefused(t, tx, when+": a switch engaged with no administrator and no reason", "23514", ledgerWhy{Constraint: "switches_change_is_attributed"}, "UPDATE platform.switches SET engaged = true WHERE name = 'kill_m3'")
	ledgerExpectRefused(t, tx, when+": a switch engaged by a disabled administrator", "23514", ledgerWhy{Constraint: "admin_is_active"},
		"UPDATE platform.switches SET engaged = true, reason = 'by the disabled', changed_by = $1::uuid, changed_at = now() WHERE name = 'kill_m3'", gone)
	ledgerExpectRefused(t, tx, when+": an engage that carries a prior with it", "23001", ledgerWhy{Constraint: "switches_change_and_prior_are_two_events"},
		"UPDATE platform.switches SET engaged = true, reason = 'with a prior', changed_by = $1::uuid, changed_at = now(), prior = '{\"value\":\"serving\",\"source\":\"none\"}'::jsonb WHERE name = 'kill_m3'", adm)
	ledgerExpectRefused(t, tx, when+": a reason rewritten while the switch stays as it is", "23001", ledgerWhy{Constraint: "switches_attribution_changes_with_the_switch"}, "UPDATE platform.switches SET reason = 'rewritten' WHERE name = 'kill_m2'")
	ledgerExpectRefused(t, tx, when+": the time of a change rewritten while the switch stays as it is", "23001", ledgerWhy{Constraint: "switches_attribution_changes_with_the_switch"}, "UPDATE platform.switches SET changed_at = now() + interval '1 hour' WHERE name = 'kill_m2'")
}

// TestRunnerLifecycle_Down0025RefusesWhileASwitchIsEngagedOrTheHistoryHoldsARow: platform_0025's down says no (SQLSTATE 55000, naming how many) while a switch is ENGAGED (dropping the table would lift a panic the
// modules still hold, with nothing in the platform that says so) and, once it is released, while the history holds a row (it is the record of who engaged and released which switch, and the audit log's `switch.engage`
// and `switch.release` rows point at the same moments). The database is left exactly as it was each time (still at 0025, the objects and the rows still there). The CONTROL: the same down on a database where nobody
// threw a switch passes and drops what 0025 built.
// It fails if the guard of the down is missing, if it counts wrongly, if it drops what it refused to, or if it refuses a database nobody used.
func TestRunnerLifecycle_Down0025RefusesWhileASwitchIsEngagedOrTheHistoryHoldsARow(t *testing.T) {
	s, admin := migratedScratch(t)
	ctx := testCtx(t)
	dir := repoMigrationsDir(t)
	envDown := migEnv(s.DSN, dir, map[string]string{"PLATFORM_MIGRATE_ALLOW_DOWN": "true"})
	chain := chainOnDisk(t, dir)
	at := -1
	for i, v := range chain {
		if v == "0025" {
			at = i
		}
	}
	if at < 1 {
		t.Fatalf("the chain on disk is %v: it holds no 0025 after other migrations", chain)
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

	// a switch engaged
	ledgerMust(t, admin, "SELECT platform.switch_set($1::uuid, 'panic', true, 'on record')", ledgerAdminA)
	res := runMigrator(t, envDown, "down", "0025")
	mustExit(t, res, 1, "down 0025 with a switch engaged")
	mustContain(t, res.Stderr, "platform_0025 down: 1 switch(es) are engaged", "down 0025 with a switch engaged")
	mustContain(t, res.Stderr, "55000", "down 0025 with a switch engaged")
	if got := appliedVersions(t, admin); !sameStrings(got, chain[:at+1]) {
		t.Fatalf("a refused down 0025 changed the database: applied = %v, want %v", got, chain[:at+1])
	}
	switchStructure(t, admin, true, "after a refused down 0025 (a switch engaged)")
	if n := ledgerInt64(t, admin, "SELECT count(*) FROM platform.switches WHERE engaged"); n != 1 {
		t.Fatalf("a refused down 0025 left %d engaged switch(es), want 1", n)
	}

	// released: the history is what is left
	ledgerMust(t, admin, "SELECT platform.switch_set($1::uuid, 'panic', false, 'on record: released')", ledgerAdminA)
	res = runMigrator(t, envDown, "down", "0025")
	mustExit(t, res, 1, "down 0025 with the history on record")
	mustContain(t, res.Stderr, "platform_0025 down: 2 row(s) of the switch history", "down 0025 with the history on record")
	mustContain(t, res.Stderr, "55000", "down 0025 with the history on record")
	if got := appliedVersions(t, admin); !sameStrings(got, chain[:at+1]) {
		t.Fatalf("a refused down 0025 changed the database: applied = %v, want %v", got, chain[:at+1])
	}
	switchStructure(t, admin, true, "after a refused down 0025 (the history on record)")
	if n := ledgerInt64(t, admin, "SELECT count(*) FROM platform.switch_events"); n != 2 {
		t.Fatalf("a refused down 0025 left %d history row(s), want 2", n)
	}

	// the control: a database where nobody threw a switch lets the same down through, and what it built is gone
	s2, admin2 := migratedScratch(t)
	env2 := migEnv(s2.DSN, dir, map[string]string{"PLATFORM_MIGRATE_ALLOW_DOWN": "true"})
	migRollBackAbove(t, admin2, env2, chain, at)
	mustExit(t, runMigrator(t, env2, "down", "0025"), 0, "down 0025 with nothing on record")
	if got := appliedVersions(t, admin2); !sameStrings(got, chain[:at]) {
		t.Fatalf("after the down 0025 that passed: applied = %v, want %v", got, chain[:at])
	}
	switchObjects(t, admin2, false, "after the down 0025 that passed")
}
