//go:build harness

package harness

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

// The rules of platform.impersonations that the DATABASE holds whoever writes (platform_0023): what an INSERT may be, what an UPDATE may change and when, who may do what, and the unique partial index. Each
// refusal is held to its SQLSTATE AND its constraint name (a refusal for another reason fails), and each has a legal twin that is accepted. The statements run in one transaction on the superuser connection
// that is rolled back when the test ends, as the application's own roles (SET LOCAL ROLE platform_app) wherever a privilege is part of the rule, and inside savepoints so that one refusal does not end the
// transaction (the technique of ledger_helpers_test.go). Inside one transaction now() does not move, so a window is "past" only where the test makes it past (impTravel).

const impIns = `INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, $3, now() + interval '30 minutes')`

// impTable begins the transaction with the fixtures (three customers, two administrators who are users too) and switches to platform_app.
func impTable(t *testing.T) pgx.Tx {
	t.Helper()
	_, admin := migratedScratch(t)
	tx := ledgerBegin(t, admin)
	ledgerSeed(t, tx)
	ledgerSwitchRole(t, tx, "platform_app")
	return tx
}

// impTravel runs fn as the superuser inside a savepoint that is NOT rolled back: it moves the window of the open row into the past (the guard trigger switched off for the statement, as only the owner can) and puts
// the role back.
func impTravel(t *testing.T, tx pgx.Tx, id string) {
	t.Helper()
	ledgerResetRole(t, tx)
	ledgerMust(t, tx, "ALTER TABLE platform.impersonations DISABLE TRIGGER impersonations_guard_update")
	ledgerMust(t, tx, "UPDATE platform.impersonations SET started_at = now() - interval '2 hours', expires_at = now() - interval '1 hour' WHERE id = $1 AND ended_at IS NULL", id)
	ledgerMust(t, tx, "ALTER TABLE platform.impersonations ENABLE TRIGGER impersonations_guard_update")
	ledgerSwitchRole(t, tx, "platform_app")
}

func TestAdmin_ImpersonationInsertsAreRefusedByTheDatabaseForTheirOwnReasons(t *testing.T) {
	tx := impTable(t)
	A, B := ledgerAdminA, ledgerAdminB
	const reason = "support ticket 4711"

	// the legal twin: an active administrator viewing an active user who is no administrator
	ledgerExpectOK(t, tx, "an active administrator viewing an active user", impIns, A, ledgerUserA, reason)
	ledgerExpectRefused(t, tx, "a second open impersonation of the same administrator", "23505", ledgerWhy{Constraint: "impersonations_one_open_per_admin"}, impIns, A, ledgerUserB, reason)
	// the index is per administrator: another administrator may have one at the same time, even of the same user
	ledgerExpectOK(t, tx, "another administrator viewing the same user at the same time", impIns, B, ledgerUserA, reason)

	// who may be viewed
	ledgerExpectRefused(t, tx, "an administrator as the target", "23514", ledgerWhy{Constraint: "impersonation_target_is_not_an_admin"}, impIns, A, B, reason)
	ledgerExpectRefused(t, tx, "oneself as the target", "23514", ledgerWhy{Constraint: "impersonation_target_is_not_an_admin"}, impIns, A, A, reason)
	ledgerExpectRefused(t, tx, "the system user as the target (it is inactive)", "23514", ledgerWhy{Constraint: "impersonation_target_is_active"}, impIns, A, ledgerSystemUser, reason)
	ledgerExpectRefused(t, tx, "an administrator that does not exist", "23503", ledgerWhy{Constraint: "impersonations_admin_fk"}, impIns, ledgerNoSuchID, ledgerUserC, reason)

	// the target is switched off after the window opened elsewhere: a NEW window on an inactive user is refused (and the control: active again, accepted)
	ledgerResetRole(t, tx)
	ledgerMust(t, tx, "UPDATE public.users SET is_active = false WHERE id = $1", ledgerUserC)
	ledgerSwitchRole(t, tx, "platform_app")
	ledgerExpectRefused(t, tx, "an inactive user as the target", "23514", ledgerWhy{Constraint: "impersonation_target_is_active"}, impIns, A, ledgerUserC, reason)
	ledgerResetRole(t, tx)
	ledgerMust(t, tx, "UPDATE public.users SET is_active = true WHERE id = $1", ledgerUserC)
	ledgerSwitchRole(t, tx, "platform_app")

	// close A's window so that the next cases are judged by their own rule and not by the unique index
	ledgerExpectOK(t, tx, "the administrator ends their window", "UPDATE platform.impersonations SET ended_at = now(), ended_by = 'admin' WHERE admin_id = $1 AND ended_at IS NULL", A)
	ledgerExpectOK(t, tx, "an active user as the target once the window is closed", impIns, A, ledgerUserC, reason)
	ledgerExpectOK(t, tx, "the administrator ends it again", "UPDATE platform.impersonations SET ended_at = now(), ended_by = 'admin' WHERE admin_id = $1 AND ended_at IS NULL", A)
	// (the foreign key is checked at the end of the statement, after the unique index: so this case needs an administrator who holds no open window, or the index would be the one to answer)
	ledgerExpectRefused(t, tx, "a user that does not exist", "23503", ledgerWhy{Constraint: "impersonations_user_fk"}, impIns, A, ledgerNoSuchID, reason)

	// the reason and the window
	ledgerExpectRefused(t, tx, "a blank reason", "23514", ledgerWhy{Constraint: "impersonations_reason_not_blank"}, impIns, A, ledgerUserA, "   ")
	ledgerExpectRefused(t, tx, "an empty reason", "23514", ledgerWhy{Constraint: "impersonations_reason_not_blank"}, impIns, A, ledgerUserA, "")
	ledgerExpectRefused(t, tx, "a window that ends where it starts", "23514", ledgerWhy{Constraint: "impersonations_expires_after_start"},
		`INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, $3, now())`, A, ledgerUserA, reason)
	ledgerExpectRefused(t, tx, "a window of 25 hours", "23514", ledgerWhy{Constraint: "impersonations_window_is_bounded"},
		`INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, $3, now() + interval '25 hours')`, A, ledgerUserA, reason)
	ledgerExpectOK(t, tx, "a window of exactly 24 hours", `INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, $3, now() + interval '24 hours')`, A, ledgerUserA, reason)
	ledgerExpectOK(t, tx, "the administrator ends it", "UPDATE platform.impersonations SET ended_at = now(), ended_by = 'admin' WHERE admin_id = $1 AND ended_at IS NULL", A)

	// a row is born open and uncounted
	ledgerExpectRefused(t, tx, "a row born closed", "23514", ledgerWhy{Constraint: "impersonation_starts_open"},
		`INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at, ended_at, ended_by) VALUES ($1, $2, $3, now() + interval '30 minutes', now(), 'admin')`, A, ledgerUserA, reason)
	ledgerExpectRefused(t, tx, "a row born with requests counted", "23514", ledgerWhy{Constraint: "impersonation_starts_open"},
		`INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at, requests) VALUES ($1, $2, $3, now() + interval '30 minutes', 5)`, A, ledgerUserA, reason)

	// a disabled administrator can no longer open one (the same refusal as the audit log's, admin_is_active); the control: enabled again, accepted
	ledgerResetRole(t, tx)
	ledgerMust(t, tx, "UPDATE platform.admins SET disabled_at = now() WHERE id = $1", B)
	ledgerMust(t, tx, "UPDATE platform.impersonations SET ended_at = now(), ended_by = 'replaced' WHERE admin_id = $1 AND ended_at IS NULL", B) // B's open one from above, closed so the unique index is not the reason
	ledgerSwitchRole(t, tx, "platform_app")
	ledgerExpectRefused(t, tx, "a disabled administrator", "23514", ledgerWhy{Constraint: "admin_is_active"}, impIns, B, ledgerUserB, reason)
	ledgerResetRole(t, tx)
	ledgerMust(t, tx, "UPDATE platform.admins SET disabled_at = NULL WHERE id = $1", B)
	ledgerSwitchRole(t, tx, "platform_app")
	ledgerExpectOK(t, tx, "the administrator, enabled again", impIns, B, ledgerUserB, reason)
}

// TestAdmin_ImpersonationChecksBiteWithTheTriggersOff proves the CHECK constraints alone: with every trigger of the table switched off (the owner can, inside a rolled-back transaction) a row that breaks one
// is still refused, each for its own name. The triggers are the first wall and these are the second; a test that only ran with both on would not know which had refused.
func TestAdmin_ImpersonationChecksBiteWithTheTriggersOff(t *testing.T) {
	_, admin := migratedScratch(t)
	tx := ledgerBegin(t, admin)
	ledgerSeed(t, tx)
	ledgerMust(t, tx, "ALTER TABLE platform.impersonations DISABLE TRIGGER USER")
	A := ledgerAdminA
	base := `INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at%s) VALUES ($1, $2, 'r', now() + interval '30 minutes'%s)`
	with := func(cols, vals string) string { return sprintfTwo(base, cols, vals) }

	// the control: a legal row goes in with the triggers off too
	ledgerExpectOK(t, tx, "a legal row, triggers off", with("", ""), A, ledgerUserA)
	for _, c := range []struct {
		what, constraint, sql string
		args                  []any
	}{
		{"the system user as the target", "impersonations_not_the_system_user", with("", ""), []any{A, ledgerSystemUser}},
		{"oneself as the target", "impersonations_not_oneself", with("", ""), []any{A, A}},
		{"an end that is not in the vocabulary", "impersonations_ended_by_vocabulary", with(", ended_at, ended_by", ", now(), 'bogus'"), []any{ledgerAdminB, ledgerUserA}},
		{"an end time with no end reason", "impersonations_end_is_a_pair", with(", ended_at", ", now()"), []any{ledgerAdminB, ledgerUserA}},
		{"an end reason with no end time", "impersonations_end_is_a_pair", with(", ended_by", ", 'replaced'"), []any{ledgerAdminB, ledgerUserA}},
		{"an end before the start", "impersonations_ended_after_start", with(", ended_at, ended_by", ", now() - interval '1 hour', 'replaced'"), []any{ledgerAdminB, ledgerUserA}},
		{"an expiry whose end is not the expiry", "impersonations_expired_ends_at_expiry", with(", ended_at, ended_by", ", now(), 'expired'"), []any{ledgerAdminB, ledgerUserA}},
		{"an end by the admin after the window", "impersonations_admin_ends_inside_the_window", with(", ended_at, ended_by", ", now() + interval '30 minutes', 'admin'"), []any{ledgerAdminB, ledgerUserA}},
		{"a negative count", "impersonations_requests_not_negative", with(", requests", ", -1"), []any{ledgerAdminB, ledgerUserA}},
	} {
		ledgerExpectRefused(t, tx, c.what, "23514", ledgerWhy{Constraint: c.constraint}, c.sql, c.args...)
	}
	// and the legal twins of the end shapes the checks allow
	ledgerExpectOK(t, tx, "an end by the admin inside the window", with(", ended_at, ended_by", ", now(), 'admin'"), ledgerAdminB, ledgerUserA)
	ledgerExpectOK(t, tx, "an expiry at the expiry instant", `INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at, ended_at, ended_by) VALUES ($1, $2, 'r', now() + interval '30 minutes', now() + interval '30 minutes', 'expired')`, ledgerAdminB, ledgerUserB)
}

// sprintfTwo fills the two %s of a template.
func sprintfTwo(tmpl, a, b string) string {
	out := make([]byte, 0, len(tmpl)+len(a)+len(b))
	n := 0
	for i := 0; i < len(tmpl); i++ {
		if tmpl[i] == '%' && i+1 < len(tmpl) && tmpl[i+1] == 's' {
			if n == 0 {
				out = append(out, a...)
			} else {
				out = append(out, b...)
			}
			n++
			i++
			continue
		}
		out = append(out, tmpl[i])
	}
	return string(out)
}

func TestAdmin_ImpersonationUpdatesAreOnlyTheClosingAndTheCountAndOnlyByTheDatabasesClock(t *testing.T) {
	tx := impTable(t)
	A := ledgerAdminA
	id := ledgerString(t, tx, `INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, 'ticket', now() + interval '30 minutes') RETURNING id::text`, A, ledgerUserA)
	u := func(set string) string {
		return sprintfTwo("UPDATE platform.impersonations SET %s WHERE id = $1%s", set, "")
	}

	// the count: it goes up while the window is open, never down
	ledgerExpectOK(t, tx, "counting a request inside the window", u("requests = requests + 1"), id)
	ledgerMust(t, tx, "UPDATE platform.impersonations SET requests = requests + 4 WHERE id = $1", id)
	ledgerExpectRefused(t, tx, "a count that goes down", "23514", ledgerWhy{Constraint: "impersonation_requests_only_grow"}, u("requests = requests - 1"), id)

	// the application role may touch exactly three columns
	for _, col := range []string{"reason = 'another reason'", "expires_at = now() + interval '5 hours'", "user_id = '" + ledgerUserB + "'", "admin_id = '" + ledgerAdminB + "'", "started_at = now()"} {
		ledgerExpectRefused(t, tx, "platform_app updating "+col, "42501", ledgerWhy{Message: "permission denied for table impersonations"}, u(col), id)
	}
	// and even the owner cannot change who, whom, why or when: the trigger refuses for every role
	ledgerResetRole(t, tx)
	for _, col := range []string{"reason = 'another reason'", "expires_at = now() + interval '5 hours'", "user_id = '" + ledgerUserB + "'", "admin_id = '" + ledgerAdminB + "'", "started_at = now() - interval '1 minute'"} {
		ledgerExpectRefused(t, tx, "the superuser updating "+col, "23001", ledgerWhy{Constraint: "impersonation_identity_is_immutable"}, u(col), id)
	}
	ledgerSwitchRole(t, tx, "platform_app")

	// the end: by the database's clock only
	ledgerExpectRefused(t, tx, "closing as expired while the window is open", "23514", ledgerWhy{Constraint: "impersonation_expired_only_after_expiry"}, u("ended_at = expires_at, ended_by = 'expired'"), id)
	ledgerExpectRefused(t, tx, "closing at a time the caller names", "23514", ledgerWhy{Constraint: "impersonation_ended_by_the_database_clock"}, u("ended_at = now() - interval '1 second', ended_by = 'admin'"), id)
	ledgerExpectRefused(t, tx, "closing with an end reason that is not one", "23514", ledgerWhy{Constraint: "impersonations_ended_by_vocabulary"}, u("ended_at = now(), ended_by = 'bogus'"), id)
	ledgerExpectRefused(t, tx, "an end time with no end reason", "23514", ledgerWhy{Constraint: "impersonations_end_is_a_pair"}, u("ended_at = now()"), id)
	ledgerExpectOK(t, tx, "closing by the admin at now()", u("ended_at = now(), ended_by = 'admin'"), id)

	// a closed row is a record
	ledgerExpectRefused(t, tx, "counting a request on a closed row", "23001", ledgerWhy{Constraint: "impersonation_closed_is_immutable"}, u("requests = requests + 1"), id)
	ledgerExpectRefused(t, tx, "closing a closed row again", "23001", ledgerWhy{Constraint: "impersonation_closed_is_immutable"}, u("ended_at = now(), ended_by = 'admin'"), id)
	ledgerExpectRefused(t, tx, "platform_app deleting a row", "42501", ledgerWhy{Message: "permission denied for table impersonations"}, "DELETE FROM platform.impersonations WHERE id = $1", id)
	ledgerExpectRefused(t, tx, "platform_app truncating the table", "42501", ledgerWhy{Message: "permission denied for table impersonations"}, "TRUNCATE platform.impersonations")
	ledgerResetRole(t, tx)
	ledgerExpectRefused(t, tx, "the superuser changing a closed row", "23001", ledgerWhy{Constraint: "impersonation_closed_is_immutable"}, u("requests = 100"), id)
	ledgerExpectRefused(t, tx, "the superuser deleting a row", "23001", ledgerWhy{Message: "append-only"}, "DELETE FROM platform.impersonations WHERE id = $1", id)
	ledgerExpectRefused(t, tx, "the superuser truncating the table", "23001", ledgerWhy{Message: "append-only"}, "TRUNCATE platform.impersonations")
	ledgerSwitchRole(t, tx, "platform_app")

	// the slot is free again, and the count is exactly what was counted
	if n := ledgerInt64(t, tx, "SELECT requests FROM platform.impersonations WHERE id = $1", id); n != 5 {
		t.Fatalf("the row counted %d request(s), want the 5 the test made", n)
	}
	id2 := ledgerString(t, tx, `INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, 'ticket 2', now() + interval '30 minutes') RETURNING id::text`, A, ledgerUserB)

	// a window that has passed: it serves no more requests, it cannot be ended by the admin, and it is closed as expired at its own end instant
	impTravel(t, tx, id2)
	ledgerExpectRefused(t, tx, "counting a request after the window", "23514", ledgerWhy{Constraint: "impersonation_expired_serves_nothing"}, u("requests = requests + 1"), id2)
	ledgerExpectRefused(t, tx, "the admin ending a window that has passed", "23514", ledgerWhy{Constraint: "impersonation_ends_inside_the_window"}, u("ended_at = now(), ended_by = 'admin'"), id2)
	ledgerExpectRefused(t, tx, "'replaced' on a window that has passed", "23514", ledgerWhy{Constraint: "impersonation_ends_inside_the_window"}, u("ended_at = now(), ended_by = 'replaced'"), id2)
	ledgerExpectRefused(t, tx, "closing as expired at a time that is not its end", "23514", ledgerWhy{Constraint: "impersonations_expired_ends_at_expiry"}, u("ended_at = now(), ended_by = 'expired'"), id2)
	ledgerExpectOK(t, tx, "closing as expired at its end instant", u("ended_at = expires_at, ended_by = 'expired'"), id2)

	// 'replaced' is reserved but allowed inside a window: the vocabulary is in the table so that a later rule needs no migration
	id3 := ledgerString(t, tx, `INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, 'ticket 3', now() + interval '30 minutes') RETURNING id::text`, A, ledgerUserC)
	ledgerExpectOK(t, tx, "closing as replaced inside the window", u("ended_at = now(), ended_by = 'replaced'"), id3)

	// the break-glass role reads and writes nothing
	ledgerResetRole(t, tx)
	ledgerSwitchRole(t, tx, "platform_admin")
	if n := ledgerInt64(t, tx, "SELECT count(*) FROM platform.impersonations"); n != 3 {
		t.Fatalf("platform_admin reads %d row(s), want 3", n)
	}
	ledgerExpectRefused(t, tx, "platform_admin inserting", "42501", ledgerWhy{Message: "permission denied for table impersonations"}, impIns, A, ledgerUserA, "x")
	ledgerExpectRefused(t, tx, "platform_admin updating", "42501", ledgerWhy{Message: "permission denied for table impersonations"}, "UPDATE platform.impersonations SET requests = requests + 1")
}

// TestAdmin_TheClosingFunctionIsTheApplicationsAndNobodyElses: platform_app may execute platform.impersonation_close_expired, PUBLIC may not, and the function does what it says under the application role (the
// privileges of its owner, not of the caller): it closes the rows whose end has passed, with their end row, and touches nothing else.
func TestAdmin_TheClosingFunctionIsTheApplicationsAndNobodyElses(t *testing.T) {
	tx := impTable(t)
	A, B := ledgerAdminA, ledgerAdminB
	idA := ledgerString(t, tx, `INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, 'ticket a', now() + interval '30 minutes') RETURNING id::text`, A, ledgerUserA)
	idB := ledgerString(t, tx, `INSERT INTO platform.impersonations (admin_id, user_id, reason, expires_at) VALUES ($1, $2, 'ticket b', now() + interval '30 minutes') RETURNING id::text`, B, ledgerUserB)
	impTravel(t, tx, idA) // only A's window has passed
	closeAll := func() int64 {
		return ledgerInt64(t, tx, "SELECT closed FROM platform.impersonation_close_expired(NULL)")
	}
	if c := closeAll(); c != 1 {
		t.Fatalf("the closing function closed %d window(s), want 1 (A's, whose end has passed; B's has not)", c)
	}
	if got := ledgerString(t, tx, "SELECT coalesce(ended_by, 'open') FROM platform.impersonations WHERE id = $1", idA); got != "expired" {
		t.Fatalf("A's window is %q, want expired", got)
	}
	if got := ledgerString(t, tx, "SELECT coalesce(ended_by, 'open') FROM platform.impersonations WHERE id = $1", idB); got != "open" {
		t.Fatalf("B's window is %q, want open: the function must not touch a window that has not passed", got)
	}
	if n := ledgerInt64(t, tx, "SELECT count(*) FROM platform.admin_audit WHERE action = 'impersonation.end' AND target_id = $1 AND admin_id = $2 AND reason = 'impersonation expired' AND details->>'ended_by' = 'expired'", idA, A); n != 1 {
		t.Fatalf("A's window has %d end row(s) in the audit log, want exactly 1", n)
	}
	if c := closeAll(); c != 0 {
		t.Fatalf("a second call closed %d window(s), want none (idempotent)", c)
	}
	if n := ledgerInt64(t, tx, "SELECT count(*) FROM platform.admin_audit WHERE action = 'impersonation.end'"); n != 1 {
		t.Fatalf("%d end rows after two calls, want 1", n)
	}
	// the closing of one administrator's rows only
	impTravel(t, tx, idB)
	if c := ledgerInt64(t, tx, "SELECT closed FROM platform.impersonation_close_expired($1)", ledgerAdminA); c != 0 {
		t.Fatalf("closing A's rows closed %d, want 0 (B's window is not A's)", c)
	}
	if c := ledgerInt64(t, tx, "SELECT closed FROM platform.impersonation_close_expired($1)", B); c != 1 {
		t.Fatalf("closing B's rows closed %d, want 1", c)
	}
	// nobody but the application may call it: PUBLIC and the break-glass role are refused
	ledgerResetRole(t, tx)
	ledgerSwitchRole(t, tx, "platform_admin")
	ledgerExpectRefused(t, tx, "platform_admin calling the closing function", "42501", ledgerWhy{Message: "permission denied for function impersonation_close_expired"}, "SELECT * FROM platform.impersonation_close_expired(NULL)")
}
