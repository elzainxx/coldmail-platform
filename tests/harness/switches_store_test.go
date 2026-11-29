//go:build harness

package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/switches"
)

// THE PANIC SWITCH AND THE KILL SWITCHES, THE DATABASE HALF (Phase 8, B1; platform_0025; internal/admin/switches.go). The admin store engages or releases one of four switches in ONE transaction with its audit row, through
// the one SECURITY DEFINER writer platform.switch_set; the history is written by a trigger; a module's prior by platform.switch_prior_set. These tests run the real store over a pool of REAL logins as platform_app on a
// migrated scratch database of its own, with a SUPERUSER connection that only seeds and observes. Every name here starts with `sw`.

type swEnv struct{ *aduEnv }

func newSwEnv(t *testing.T) *swEnv { return &swEnv{newAduEnv(t)} }

// at returns the same environment reporting to t (a subtest must fail ITS OWN T).
func (e *swEnv) at(t *testing.T) *swEnv { return &swEnv{e.aduEnv.at(t)} }

// row is a switch as one line: engaged|reason|changed_by|prior (a dash for a NULL).
func (e *swEnv) row(name string) string {
	e.t.Helper()
	return e.str(`SELECT engaged::text || '|' || COALESCE(reason, '-') || '|' || COALESCE(changed_by::text, '-') || '|' || COALESCE(prior::text, '-') FROM platform.switches WHERE name = $1`, name)
}

// history lists the history of one switch, oldest first, as event|admin|reason|detail (a dash for a NULL).
func (e *swEnv) history(name string) []string {
	e.t.Helper()
	return e.rows(`SELECT event, COALESCE(admin_id::text, '-'), COALESCE(reason, '-'), detail::text FROM platform.switch_events WHERE switch_name = $1 ORDER BY id`, name)
}

// newUUID is a fresh uuid made by the database.
func (e *swEnv) newUUID() string {
	e.t.Helper()
	return e.str("SELECT gen_random_uuid()::text")
}

func (e *swEnv) historyCount() int64 {
	e.t.Helper()
	return e.int("SELECT count(*) FROM platform.switch_events")
}

// fingerprint is the four switches, the history and the audit log as one string: two equal values mean nothing of the switches was written between them.
func (e *swEnv) fingerprint() string {
	e.t.Helper()
	return e.str(`SELECT COALESCE((SELECT string_agg(name || ':' || engaged::text || ':' || COALESCE(reason, '-') || ':' || COALESCE(changed_by::text, '-') || ':' || changed_at::text || ':' || COALESCE(prior::text, '-'), ',' ORDER BY name) FROM platform.switches), '')
		|| '/' || (SELECT count(*) FROM platform.switch_events)::text || '/' || (SELECT count(*) FROM platform.admin_audit)::text`)
}

// swPG is the database's own refusal inside err (nil when err is not one).
func swPG(err error) *pgconn.PgError {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe
	}
	return nil
}

// requireDetails fails unless the audit row's details are the JSON document (compared by the database as jsonb).
func (e *swEnv) requireDetails(row aduAuditRow, want string) {
	e.t.Helper()
	if e.int("SELECT count(*) FROM platform.admin_audit WHERE id = $1 AND details = $2::jsonb", row.ID, want) != 1 {
		e.t.Fatalf("the audit row %d has details %s, want %s", row.ID, row.Details, want)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the store: engage, release, the audit row, the history
// ---------------------------------------------------------------------------------------------------------------------

// TestSwitches_EngageAndReleaseWriteTheRowTheHistoryAndExactlyOneAuditRowEach: a freshly migrated database holds the four switches, disengaged, untouched, with no history. An administrator engages kill_m2
// (the reason is trimmed): the row says engaged, who and why; the history holds ONE `engage` row (written by the trigger, with the administrator, the reason and the very instant of the row); the audit log holds ONE
// `switch.engage` row (target type switch, target the name, the reason, details switch/engaged/module) and nothing else was written. Another administrator releases it: the same for `switch.release`. The panic is
// engaged and released too (its `module` detail is empty), and Switches reads the four back in order. The CONTROLS: the three switches nobody touched are exactly as they were after every step.
// It fails if a change writes no audit row or two, if the audit row and the switch can disagree, if the history misses a change or names the wrong administrator, or if one switch's change touches another.
func TestSwitches_EngageAndReleaseWriteTheRowTheHistoryAndExactlyOneAuditRowEach(t *testing.T) {
	e := newSwEnv(t)
	ctx := testCtx(t)
	for _, n := range switches.Names() {
		if got := e.row(n); got != "false|-|-|-" {
			t.Fatalf("the seeded switch %s is %q, want disengaged, untouched, no prior", n, got)
		}
	}
	if e.historyCount() != 0 {
		t.Fatal("a fresh database holds history")
	}
	untouched := func(except ...string) {
		t.Helper()
		for _, n := range switches.Names() {
			skip := false
			for _, x := range except {
				skip = skip || x == n
			}
			if !skip {
				if got := e.row(n); got != "false|-|-|-" {
					t.Fatalf("switch %s was touched by a change of another: %q", n, got)
				}
				if len(e.history(n)) != 0 {
					t.Fatalf("switch %s has history of a change of another", n)
				}
			}
		}
	}

	mark := e.auditMark()
	ch, err := e.st.SetSwitch(ctx, mnyAdminA, "kill_m2", true, "  module two is sending to a dead end  ")
	if err != nil {
		t.Fatalf("SetSwitch(engage kill_m2): %v", err)
	}
	if ch.Name != "kill_m2" || !ch.Engaged || ch.Reason != "module two is sending to a dead end" || ch.ChangedBy != mnyAdminA || ch.ChangedByName != "Money Admin A" || ch.ChangedAt.IsZero() {
		t.Fatalf("the answer of the engage is %+v", ch)
	}
	if got, want := e.row("kill_m2"), "true|module two is sending to a dead end|"+mnyAdminA+"|-"; got != want {
		t.Fatalf("the row after the engage is %q, want %q", got, want)
	}
	var rowAt, evAt time.Time
	if err := e.admin.QueryRow(ctx, "SELECT changed_at FROM platform.switches WHERE name = 'kill_m2'").Scan(&rowAt); err != nil {
		t.Fatal(err)
	}
	if err := e.admin.QueryRow(ctx, "SELECT created_at FROM platform.switch_events WHERE switch_name = 'kill_m2'").Scan(&evAt); err != nil {
		t.Fatal(err)
	}
	if !ch.ChangedAt.Equal(rowAt) || !evAt.Equal(rowAt) {
		t.Fatalf("the instants differ: the answer says %s, the row %s, the history %s: they are the database's one now()", ch.ChangedAt, rowAt, evAt)
	}
	if h := e.history("kill_m2"); len(h) != 1 || h[0] != "engage|"+mnyAdminA+"|module two is sending to a dead end|{}" {
		t.Fatalf("the history after the engage is %v, want one engage row naming the administrator and the reason", h)
	}
	row := e.onlyAudit("the engage", mark)
	e.wantAudit(row, mnyAdminA, "switch.engage", "switch", "kill_m2", "", "module two is sending to a dead end")
	e.requireDetails(row, `{"switch":"kill_m2","engaged":true,"module":"m2"}`)
	untouched("kill_m2")

	mark = e.auditMark()
	rel, err := e.st.SetSwitch(ctx, mnyAdminB, "kill_m2", false, "module two is fixed")
	if err != nil || rel.Engaged || rel.ChangedBy != mnyAdminB || rel.ChangedByName != "Money Admin B" {
		t.Fatalf("SetSwitch(release kill_m2) = %+v, %v", rel, err)
	}
	if got, want := e.row("kill_m2"), "false|module two is fixed|"+mnyAdminB+"|-"; got != want {
		t.Fatalf("the row after the release is %q, want %q (the reason and the administrator are those of the LAST change)", got, want)
	}
	if h := e.history("kill_m2"); len(h) != 2 || h[1] != "release|"+mnyAdminB+"|module two is fixed|{}" {
		t.Fatalf("the history after the release is %v, want the engage and then the release by the other administrator", h)
	}
	row = e.onlyAudit("the release", mark)
	e.wantAudit(row, mnyAdminB, "switch.release", "switch", "kill_m2", "", "module two is fixed")
	e.requireDetails(row, `{"switch":"kill_m2","engaged":false,"module":"m2"}`)
	untouched("kill_m2")

	// the panic belongs to no module
	mark = e.auditMark()
	if _, err := e.st.SetSwitch(ctx, mnyAdminA, "panic", true, "an incident in every module"); err != nil {
		t.Fatalf("SetSwitch(engage panic): %v", err)
	}
	row = e.onlyAudit("the panic", mark)
	e.wantAudit(row, mnyAdminA, "switch.engage", "switch", "panic", "", "an incident in every module")
	e.requireDetails(row, `{"switch":"panic","engaged":true,"module":""}`)
	st, err := e.st.Switches(ctx, mnyAdminB)
	if err != nil || len(st.Switches) != 4 || st.Unreadable {
		t.Fatalf("Switches = %+v, %v", st, err)
	}
	for i, n := range switches.Names() {
		if st.Switches[i].Name != n {
			t.Fatalf("Switches lists %s at %d, want %s (the order of switches.Names)", st.Switches[i].Name, i, n)
		}
	}
	if p := st.Get("panic"); !p.Engaged || p.ChangedByName != "Money Admin A" || p.Reason != "an incident in every module" || st.Get("kill_m2").Engaged {
		t.Fatalf("the state read back: panic %+v, kill_m2 %+v", p, st.Get("kill_m2"))
	}
	if h, by := st.Halted("m1"); !h || by != "panic" {
		t.Fatalf("with the panic engaged module 1 is halted = %v by %q, want halted by the panic", h, by)
	}
	if _, err := e.st.SetSwitch(ctx, mnyAdminA, "panic", false, "the incident is over"); err != nil {
		t.Fatalf("SetSwitch(release panic): %v", err)
	}
	untouched("panic", "kill_m2")
	if got := e.int("SELECT count(*) FROM platform.admin_audit WHERE action LIKE 'switch.%'"); got != 4 {
		t.Fatalf("four changes wrote %d switch audit rows, want 4", got)
	}
	// the control of the reading itself: it is the database's state, not a memory (a second administrator sees the same four)
	if st2, err := e.st.Switches(ctx, mnyAdminA); err != nil || st2.Get("kill_m2").ChangedByName != "Money Admin B" || st2.Get("panic").Engaged {
		t.Fatalf("the second reading is %+v, %v", st2, err)
	}
}

// TestSwitches_ARepeatIsAConflictAndWritesNothingMore: engaging an engaged switch is a ConflictError `already_engaged` and releasing a disengaged one `not_engaged`, from either administrator, and neither writes a second
// audit row, a second history row or a change of the row (the fingerprint of the switches, the history and the audit log is the same before and after). The CONTROL: the first engage and the first release of each
// did write theirs, so the zero is a refusal and not a call that never reached the writer.
// It fails if a repeat writes a row, changes who last acted or is anything but the conflict the API answers as 409.
func TestSwitches_ARepeatIsAConflictAndWritesNothingMore(t *testing.T) {
	e := newSwEnv(t)
	ctx := testCtx(t)
	conflict := func(what string, err error, reason string) {
		t.Helper()
		var ce *admin.ConflictError
		if !errors.As(err, &ce) || ce.Reason != reason || !errors.Is(err, admin.ErrConflict) {
			t.Fatalf("%s: err = %v, want a conflict with the reason %q", what, err, reason)
		}
	}
	for _, name := range switches.Names() {
		before := e.fingerprint()
		_, err := e.st.SetSwitch(ctx, mnyAdminA, name, false, "releasing what was never engaged")
		conflict("release of the disengaged "+name, err, "not_engaged")
		if e.fingerprint() != before {
			t.Fatalf("a refused release of %s wrote something", name)
		}
		if _, err := e.st.SetSwitch(ctx, mnyAdminA, name, true, "the first engage of "+name); err != nil {
			t.Fatalf("the control: the first engage of %s was refused: %v", name, err)
		}
		before = e.fingerprint()
		for _, who := range []string{mnyAdminA, mnyAdminB} {
			_, err := e.st.SetSwitch(ctx, who, name, true, "a second engage of "+name)
			conflict("a second engage of "+name+" by "+who, err, "already_engaged")
		}
		if e.fingerprint() != before {
			t.Fatalf("a refused engage of %s wrote something (or changed who last acted)", name)
		}
		if _, err := e.st.SetSwitch(ctx, mnyAdminB, name, false, "the first release of "+name); err != nil {
			t.Fatalf("the control: the first release of %s was refused: %v", name, err)
		}
		before = e.fingerprint()
		_, err = e.st.SetSwitch(ctx, mnyAdminA, name, false, "a second release of "+name)
		conflict("a second release of "+name, err, "not_engaged")
		if e.fingerprint() != before {
			t.Fatalf("a refused second release of %s wrote something", name)
		}
		if h := e.history(name); len(h) != 2 {
			t.Fatalf("the history of %s is %v, want exactly the engage and the release", name, h)
		}
	}
	if got := e.int("SELECT count(*) FROM platform.admin_audit WHERE action LIKE 'switch.%'"); got != 8 {
		t.Fatalf("%d switch audit rows for four engages and four releases (and a dozen refusals), want 8", got)
	}
}

// TestSwitches_RefusalsLeaveNothingBehindAndEachHasItsLegalTwin: a name that is not one of the four (another case, a padded one, an empty one, another switch) is ErrNotFound; a reason that is empty, blank, two
// characters or 501 is ErrReasonRequired; a disabled administrator is ErrNotAdmin; a call with no session, with a session no row names and with a revoked one is ErrNoSession; a call in a read-only
// (impersonation) context is actor.ErrReadOnly. Each leaves the fingerprint of the switches, the history and the audit log exactly as it was. Each has its LEGAL TWIN, run last: the same call with a good name, a
// three-character reason, a 500-character reason, an active administrator, the live session of the harness, succeeds.
// It fails if any refusal writes a row or changes a switch, or if a legal call is refused for a reason the test did not name.
func TestSwitches_RefusalsLeaveNothingBehindAndEachHasItsLegalTwin(t *testing.T) {
	e := newSwEnv(t)
	ctx := testCtx(t)
	before := e.fingerprint()
	refused := func(what string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("%s: err = %v, want %v", what, err, want)
		}
		if after := e.fingerprint(); after != before {
			t.Fatalf("%s was refused with %v but wrote something: %s -> %s", what, err, before, after)
		}
	}
	for _, name := range []string{"", "PANIC", "Panic", "panic ", " panic", "kill_m4", "kill_m", "kill-m1", "m1", "panic/engage", "x"} {
		_, err := e.st.SetSwitch(ctx, mnyAdminA, name, true, "a name that is not a switch")
		refused(fmt.Sprintf("the name %q", name), err, admin.ErrNotFound)
	}
	for _, reason := range []string{"", "   ", "ab", " a ", strings.Repeat("x", 501), "ab "} {
		_, err := e.st.SetSwitch(ctx, mnyAdminA, "kill_m1", true, reason)
		refused(fmt.Sprintf("the reason %q", reason), err, admin.ErrReasonRequired)
	}
	e.disableAdmin(mnyAdminB)
	_, err := e.st.SetSwitch(ctx, mnyAdminB, "kill_m1", true, "a disabled administrator")
	refused("a disabled administrator", err, admin.ErrNotAdmin)
	_, err = e.st.SetSwitch(context.Background(), mnyAdminA, "kill_m1", true, "no session at all")
	refused("a call with no session", err, admin.ErrNoSession)
	_, err = e.st.SetSwitch(aenCtx(t, aenSessA), mnyAdminA, "kill_m1", true, "a session no row names")
	refused("a session the platform never saw", err, admin.ErrNoSession)
	e.exec(adminSessionSQLFor(aenSessB, "6 days", mnyAdminA))
	e.exec("UPDATE platform.admin_sessions SET revoked_at = now() WHERE session_id = $1", aenSessB)
	_, err = e.st.SetSwitch(aenCtx(t, aenSessB), mnyAdminA, "kill_m1", true, "a revoked session")
	refused("a revoked session", err, admin.ErrNoSession)
	_, err = e.st.SetSwitch(actor.With(ctx, actor.Info{ReadOnly: true}), mnyAdminA, "kill_m1", true, "a read-only view as a user")
	refused("a read-only context", err, actor.ErrReadOnly)

	// the legal twins: the same calls with what they lacked
	for _, c := range []struct{ what, name, reason string }{
		{"a three-character reason", "kill_m1", "abc"},
		{"a 500-character reason", "kill_m2", strings.Repeat("y", 500)},
		{"a name of the four", "kill_m3", "the legal twin of a name that is not one"},
	} {
		if _, err := e.st.SetSwitch(ctx, mnyAdminA, c.name, true, c.reason); err != nil {
			t.Fatalf("the legal twin %s was refused: %v", c.what, err)
		}
	}
	// the twin of the three session refusals: a session the platform HAS seen (a live row of the administrator's own), which only the third of the ids above lacked
	e.exec(adminSessionSQLFor(aenSessC, "6 days", mnyAdminA))
	if _, err := e.st.SetSwitch(aenCtx(t, aenSessC), mnyAdminA, "panic", true, "a session with a live row"); err != nil {
		t.Fatalf("the legal twin of a session the platform never saw (a live row of the administrator's own) was refused: %v", err)
	}
	if _, err := e.st.SetSwitch(aenCtx(t, aenSessB), mnyAdminA, "panic", false, "the revoked session still refuses"); !errors.Is(err, admin.ErrNoSession) {
		t.Fatalf("the revoked session was accepted by a later call: %v", err)
	}
}

// TestSwitches_ABrokenAuditWriteLeavesTheSwitchAsItWas: the switch and its audit row are ONE transaction. With every INSERT into platform.admin_audit refused (a trigger the superuser creates; its control proves it bites)
// an engage is ErrAuditUnavailable and the switch is as it was: disengaged, untouched, no history row, no audit row. The same for a release of an engaged switch (it stays engaged, and its engage's history is still the only
// row). The CONTROL: with the fault removed the same two calls succeed and write their one history row and their one audit row each.
// It fails if the switch changes without its audit row, or if the audit row survives a switch that did not change.
func TestSwitches_ABrokenAuditWriteLeavesTheSwitchAsItWas(t *testing.T) {
	e := newSwEnv(t)
	ctx := testCtx(t)
	restore := e.failAuditInserts()
	before := e.fingerprint()
	_, err := e.st.SetSwitch(ctx, mnyAdminA, "kill_m3", true, "the audit row will be refused")
	if !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("an engage with a broken audit writer: err = %v, want ErrAuditUnavailable", err)
	}
	if after := e.fingerprint(); after != before || e.row("kill_m3") != "false|-|-|-" || e.historyCount() != 0 {
		t.Fatalf("the engage was refused but left something behind: %s -> %s, row %q, history %d", before, after, e.row("kill_m3"), e.historyCount())
	}
	restore()
	if _, err := e.st.SetSwitch(ctx, mnyAdminA, "kill_m3", true, "the audit writer is back"); err != nil {
		t.Fatalf("the control: the same engage with the fault removed: %v", err)
	}
	if got := e.row("kill_m3"); !strings.HasPrefix(got, "true|the audit writer is back|") || e.historyCount() != 1 || e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'switch.engage'") != 1 {
		t.Fatalf("the control engage wrote row %q, %d history row(s)", got, e.historyCount())
	}

	// the release path
	restore = e.failAuditInserts()
	before = e.fingerprint()
	_, err = e.st.SetSwitch(ctx, mnyAdminB, "kill_m3", false, "the audit row will be refused again")
	if !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("a release with a broken audit writer: err = %v, want ErrAuditUnavailable", err)
	}
	if after := e.fingerprint(); after != before || !strings.HasPrefix(e.row("kill_m3"), "true|") || len(e.history("kill_m3")) != 1 {
		t.Fatalf("the release was refused but left something behind: %s -> %s, row %q, history %v", before, after, e.row("kill_m3"), e.history("kill_m3"))
	}
	restore()
	if _, err := e.st.SetSwitch(ctx, mnyAdminB, "kill_m3", false, "the audit writer is back, again"); err != nil {
		t.Fatalf("the control: the same release with the fault removed: %v", err)
	}
	if len(e.history("kill_m3")) != 2 || e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'switch.release'") != 1 {
		t.Fatalf("the control release wrote %v and %d audit row(s)", e.history("kill_m3"), e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'switch.release'"))
	}
}

// TestSwitches_TwoAdministratorsAtOnceGetOneChangeAndOneConflict: two administrators engage the SAME switch at the same moment. The test holds the switch's row (FOR UPDATE, as the superuser, in a transaction of its
// own) and PROVES from pg_stat_activity that both calls of platform.switch_set are blocked on it (two backends of platform_app, in the database of the test, each running a statement that names switch_set, waiting on a
// lock), then lets go: exactly ONE wins and the other gets the conflict `already_engaged` (it re-reads the row after the winner's commit, which is what the row lock is for). One history row, one audit row, and both name
// the winner, who is the administrator the row names. The CONTROL: with no contention a second engage of the same switch, by the loser, is the same conflict (the outcome does not depend on the interleave), and a
// different switch engaged by the loser at the same time as another is two changes (the lock is the switch's, not the table's).
// It fails if both succeed, if neither does, if the history or the audit log holds two rows, or if the test did not contend.
func TestSwitches_TwoAdministratorsAtOnceGetOneChangeAndOneConflict(t *testing.T) {
	e := newSwEnv(t)
	ctx := testCtx(t)
	holder := dial(t, e.s.DSN, nil)
	if _, err := holder.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, "SELECT 1 FROM platform.switches WHERE name = 'kill_m1' FOR UPDATE"); err != nil {
		t.Fatalf("the test cannot lock the switch's row: %v", err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		if _, err := holder.Exec(ctx, "ROLLBACK"); err != nil {
			t.Fatalf("the test cannot end its transaction: %v", err)
		}
	}
	t.Cleanup(release)

	type outcome struct {
		who string
		err error
	}
	done := make(chan outcome, 2)
	var wg sync.WaitGroup
	for _, who := range []string{mnyAdminA, mnyAdminB} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.st.SetSwitch(ctx, who, "kill_m1", true, "engaged by "+who+" at the same moment")
			done <- outcome{who, err}
		}()
	}
	ws, blocked := e.waitUntil(20*time.Second, func(ws []mnyWait) bool {
		pids := map[int32]bool{}
		for _, w := range ws {
			if (w.Event == "transactionid" || w.Event == "tuple") && strings.Contains(w.Query, "switch_set") {
				pids[w.PID] = true
			}
		}
		return len(pids) >= 2
	})
	early := len(done)
	release()
	var got []outcome
	for i := 0; i < 2; i++ {
		select {
		case o := <-done:
			got = append(got, o)
		case <-time.After(60 * time.Second):
			t.Fatal("a call did not return within 60s after the row was released")
		}
	}
	wg.Wait()
	if !blocked || early != 0 {
		t.Fatalf("NOT CONTENDED: the two engages were not both held on the switch's row (blocked: %v, returned meanwhile: %d; %s)", blocked, early, mnyDescribe(ws))
	}
	wins, conflicts, winner := 0, 0, ""
	for _, o := range got {
		var ce *admin.ConflictError
		switch {
		case o.err == nil:
			wins, winner = wins+1, o.who
		case errors.As(o.err, &ce) && ce.Reason == "already_engaged":
			conflicts++
		default:
			t.Errorf("an outcome of the race is (%s, %v), want a win or the conflict already_engaged", o.who, o.err)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("%d wins and %d conflicts, want exactly one of each", wins, conflicts)
	}
	if h := e.history("kill_m1"); len(h) != 1 || !strings.HasPrefix(h[0], "engage|"+winner+"|") {
		t.Fatalf("the history is %v, want ONE engage row naming the winner %s", h, winner)
	}
	if got := e.row("kill_m1"); !strings.Contains(got, "|"+winner+"|") {
		t.Fatalf("the row is %q, want the winner %s", got, winner)
	}
	if rows := e.auditAfter(0); len(rows) != 1 || rows[0].Action != "switch.engage" || rows[0].AdminID != winner {
		t.Fatalf("the audit log is %+v, want ONE switch.engage row of the winner %s", rows, winner)
	}

	// the controls: the same outcome without contention, and two DIFFERENT switches at once are two changes
	loser := mnyAdminA
	if winner == mnyAdminA {
		loser = mnyAdminB
	}
	if _, err := e.st.SetSwitch(ctx, loser, "kill_m1", true, "the loser tries again, alone"); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("the control: the loser alone gets %v, want the conflict", err)
	}
	var two sync.WaitGroup
	errs := make([]error, 2)
	for i, c := range []struct{ who, name string }{{mnyAdminA, "kill_m2"}, {mnyAdminB, "kill_m3"}} {
		two.Add(1)
		go func() {
			defer two.Done()
			_, errs[i] = e.st.SetSwitch(ctx, c.who, c.name, true, "two different switches at once")
		}()
	}
	two.Wait()
	if errs[0] != nil || errs[1] != nil || e.historyCount() != 3 {
		t.Fatalf("two different switches at once: %v, %v, %d history rows; want two changes (three in all)", errs[0], errs[1], e.historyCount())
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the two writers, called as the platform's own login
// ---------------------------------------------------------------------------------------------------------------------

// TestSwitchFunctions_TheWritersRefuseWhatTheyAreMeantToRefuseAndOnlyThePlatformsLoginMayCallThem: platform.switch_set called DIRECTLY as platform_app (the admin store's own login): by a customer, by an unknown id,
// by NULL and by a disabled administrator it is 23514 admin_is_active; an unknown switch is P0002; a repeat is 23514 switch_already_engaged or switch_not_engaged; each leaves the fingerprint as it was. The legal
// engage and release by an active administrator are accepted (the LEGAL TWINS). platform_admin (the break-glass role) is refused EXECUTE of both writers, and platform_app still cannot write either table itself.
// It fails if the function trusts its caller to have checked the administrator, if a refusal writes, or if a role other than the platform's login can call a writer.
func TestSwitchFunctions_TheWritersRefuseWhatTheyAreMeantToRefuseAndOnlyThePlatformsLoginMayCallThem(t *testing.T) {
	e := newSwEnv(t)
	ctx := testCtx(t)
	call := func(admID any, name string, engaged bool, reason string) error {
		_, err := e.pool.Exec(ctx, "SELECT platform.switch_set($1::uuid, $2::text, $3::boolean, $4::text)", admID, name, engaged, reason)
		return err
	}
	refused := func(what string, err error, state, constraint string) {
		t.Helper()
		pe := swPG(err)
		if pe == nil || pe.Code != state || (constraint != "" && pe.ConstraintName != constraint) {
			t.Fatalf("%s: err = %v, want SQLSTATE %s constraint %q", what, err, state, constraint)
		}
	}
	e.disableAdmin(mnyAdminB)
	before := e.fingerprint()
	refused("a customer", call(mnyUserA, "panic", true, "a customer is no administrator"), "23514", "admin_is_active")
	refused("an unknown id", call(e.newUUID(), "panic", true, "nobody"), "23514", "admin_is_active")
	refused("NULL", call(nil, "panic", true, "nobody at all"), "23514", "admin_is_active")
	refused("a disabled administrator", call(mnyAdminB, "panic", true, "a disabled administrator"), "23514", "admin_is_active")
	refused("an unknown switch", call(mnyAdminA, "kill_m9", true, "a switch that is not one of the four"), "P0002", "")
	refused("a release of a switch that is not engaged", call(mnyAdminA, "panic", false, "never engaged"), "23514", "switch_not_engaged")
	if e.fingerprint() != before {
		t.Fatal("a refused call of switch_set wrote something")
	}
	if err := call(mnyAdminA, "panic", true, "the legal twin: an active administrator"); err != nil {
		t.Fatalf("the legal twin: an active administrator engaging was refused: %v", err)
	}
	refused("an engage of an engaged switch", call(mnyAdminA, "panic", true, "engaged already"), "23514", "switch_already_engaged")
	if err := call(mnyAdminA, "panic", false, "the legal twin: the release"); err != nil {
		t.Fatalf("the legal twin: the release was refused: %v", err)
	}
	if h := e.history("panic"); len(h) != 2 {
		t.Fatalf("the history of the panic is %v, want the two legal changes", h)
	}

	// who may call a writer, and what the application still cannot do
	tx := rolesBegin(t, ctx, e.admin)
	rolesSwitch(t, ctx, tx, "platform_admin")
	for _, sql := range []string{
		"SELECT platform.switch_set('" + mnyAdminA + "'::uuid, 'panic', true, 'the break-glass role')",
		"SELECT platform.switch_prior_set('kill_m1', NULL)",
	} {
		if err := rolesTry(t, ctx, tx, sql); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("%s as platform_admin = %v, want permission denied", sql, err)
		}
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rolling back the role switch: %v", err)
	}
	for _, sql := range []string{
		"UPDATE platform.switches SET engaged = true WHERE name = 'kill_m1'",
		"INSERT INTO platform.switches (name, engaged) VALUES ('panic', false)",
		"DELETE FROM platform.switches",
		"INSERT INTO platform.switch_events (switch_name, event, admin_id, reason) VALUES ('panic', 'engage', '" + mnyAdminA + "', 'by hand')",
		"DELETE FROM platform.switch_events",
	} {
		if _, err := e.pool.Exec(ctx, sql); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("%s as platform_app = %v, want permission denied", sql, err)
		}
	}
}

// TestSwitchFunctions_ThePriorIsRecordedOnceForgottenOnceAndOnlyInTheModulesVocabulary: platform.switch_prior_set (the leader's loop, acting for no administrator) as platform_app: only a module's row (the panic is 23514
// switch_prior_is_a_modules, an unknown name too); a prior is recorded only when there is none (the second call answers false and the first prior stands) and forgotten only when there is one (the second forgetting
// answers false); each real change writes a history row `prior_set` or `prior_clear` with no administrator and no reason and the prior in the detail; the shape is closed (a word the module's dial does not have, another
// module's word, a member too many, a missing member, a source that is not env, override or none, a non-object, are 23514 switches_prior_shape). The LEGAL TWINS: serving with env or override on module 1, serving and
// accept_and_defer with none on modules 2 and 3, reject on module 1 and stopped on module 3. And a prior never changes who last engaged or released.
// It fails if the prior can be overwritten, if the shape lets a word through, if a change of a prior writes no history, or if it touches the administrator, the reason or the time of the last change.
func TestSwitchFunctions_ThePriorIsRecordedOnceForgottenOnceAndOnlyInTheModulesVocabulary(t *testing.T) {
	e := newSwEnv(t)
	ctx := testCtx(t)
	set := func(name, prior string) (bool, error) {
		var changed bool
		var arg any
		if prior != "" {
			arg = prior
		}
		err := e.pool.QueryRow(ctx, "SELECT platform.switch_prior_set($1::text, $2::jsonb)", name, arg).Scan(&changed)
		return changed, err
	}
	// a switch engaged and released, so that "who last acted" is something to protect
	if _, err := e.st.SetSwitch(ctx, mnyAdminA, "kill_m1", true, "module one engaged"); err != nil {
		t.Fatal(err)
	}
	last := e.str("SELECT engaged::text || reason || changed_by::text || changed_at::text FROM platform.switches WHERE name = 'kill_m1'")

	for _, name := range []string{"panic", "kill_m9", "", "m1"} {
		if _, err := set(name, `{"value":"serving","source":"none"}`); swPG(err) == nil || swPG(err).Code != "23514" || swPG(err).ConstraintName != "switch_prior_is_a_modules" {
			t.Fatalf("a prior on %q: err = %v, want 23514 switch_prior_is_a_modules", name, err)
		}
	}
	for _, c := range []struct{ what, name, prior string }{
		{"a word the dial does not have", "kill_m2", `{"value":"nonsense","source":"none"}`},
		{"another module's word (module 1 has no stopped)", "kill_m1", `{"value":"stopped","source":"none"}`},
		{"another module's word (modules 2 and 3 have no reject)", "kill_m3", `{"value":"reject","source":"none"}`},
		{"a member too many", "kill_m2", `{"value":"serving","source":"none","note":"x"}`},
		{"a member missing", "kill_m2", `{"value":"serving"}`},
		{"a source that is not one of the three", "kill_m2", `{"value":"serving","source":"somewhere"}`},
		{"a value that is not a string", "kill_m2", `{"value":1,"source":"none"}`},
		{"a non-object", "kill_m2", `"serving"`},
		{"an array", "kill_m2", `["serving","none"]`},
	} {
		if _, err := set(c.name, c.prior); swPG(err) == nil || swPG(err).Code != "23514" || swPG(err).ConstraintName != "switches_prior_shape" {
			t.Fatalf("%s: err = %v, want 23514 switches_prior_shape", c.what, err)
		}
	}
	if e.int("SELECT count(*) FROM platform.switches WHERE prior IS NOT NULL") != 0 || e.int("SELECT count(*) FROM platform.switch_events WHERE event LIKE 'prior_%'") != 0 {
		t.Fatal("a refused prior left something behind")
	}

	for _, c := range []struct{ name, prior string }{
		{"kill_m1", `{"value":"serving","source":"env"}`},
		{"kill_m2", `{"value":"accept_and_defer","source":"none"}`},
		{"kill_m3", `{"value":"stopped","source":"none"}`},
	} {
		if changed, err := set(c.name, c.prior); err != nil || !changed {
			t.Fatalf("the legal prior %s on %s: (%v, %v), want recorded", c.prior, c.name, changed, err)
		}
	}
	if changed, err := set("kill_m1", `{"value":"reject","source":"override"}`); err != nil || changed {
		t.Fatalf("a prior over one already held: (%v, %v), want false and no error", changed, err)
	}
	if got := e.str("SELECT prior::text FROM platform.switches WHERE name = 'kill_m1'"); got != `{"value": "serving", "source": "env"}` {
		t.Fatalf("the prior of module 1 is %s, want the first one (it is never overwritten)", got)
	}
	if got := e.str("SELECT engaged::text || reason || changed_by::text || changed_at::text FROM platform.switches WHERE name = 'kill_m1'"); got != last {
		t.Fatalf("recording a prior changed who last acted or when: %q -> %q", last, got)
	}
	if h := e.history("kill_m1"); len(h) != 2 || h[1] != `prior_set|-|-|{"prior": {"value": "serving", "source": "env"}}` {
		t.Fatalf("the history of module 1 is %v, want its engage and a prior_set with no administrator and no reason", h)
	}
	if changed, err := set("kill_m1", ""); err != nil || !changed {
		t.Fatalf("forgetting the prior: (%v, %v), want true", changed, err)
	}
	if changed, err := set("kill_m1", ""); err != nil || changed {
		t.Fatalf("forgetting it a second time: (%v, %v), want false (nothing was held)", changed, err)
	}
	if h := e.history("kill_m1"); len(h) != 3 || h[2] != `prior_clear|-|-|{"prior": {"value": "serving", "source": "env"}}` {
		t.Fatalf("the history after the forgetting is %v, want a prior_clear carrying what was forgotten", h)
	}
	if got := e.str("SELECT engaged::text || reason || changed_by::text || changed_at::text FROM platform.switches WHERE name = 'kill_m1'"); got != last {
		t.Fatalf("forgetting a prior changed who last acted or when: %q -> %q", last, got)
	}
	// a prior of the other module's vocabulary is fine where it belongs: the control of the refusals above
	if changed, err := set("kill_m1", `{"value":"reject","source":"override"}`); err != nil || !changed {
		t.Fatalf("the legal prior reject on module 1 after the forgetting: (%v, %v)", changed, err)
	}
}

// TestSwitchTables_OnlyTheTriggerWritesTheHistoryAndTheGuardHoldsTheRows: with the SUPERUSER, who may do anything the database lets him, the rules that do not depend on a privilege still hold. The history: an `engage` row
// with no administrator, a prior row with an administrator, a word the history has not, an engage with no reason, an edit, a delete and a truncate are all refused, each for its own name. The switches: a fifth name
// (switches_name_vocabulary), an existing name (switches_pkey), a delete and a truncate (append-only), a rename, an engage with no administrator and no reason, an engage by a DISABLED administrator, an engage that carries a
// prior, a time that goes back, a reason or a time rewritten on their own, a reason of two characters or with white space at its ends, and (with the guard switched off, inside the test's savepoint) the rows the guard
// would otherwise stop first: an engaged switch with no administrator, and an untouched one with a reason. Each has its LEGAL TWIN: an engage by an active administrator is accepted and the trigger writes its history row.
// It fails if any of these is accepted or is refused for another name, or if the legal twin writes no history.
func TestSwitchTables_OnlyTheTriggerWritesTheHistoryAndTheGuardHoldsTheRows(t *testing.T) {
	e := newSwEnv(t)
	ctx := testCtx(t)
	gone := e.newUUID()               // made before the transaction below takes the superuser connection
	tx := rolesBegin(t, ctx, e.admin) // a superuser connection, in a transaction that is never committed
	ledgerMust(t, tx, "INSERT INTO auth.users (id, email) VALUES ($1, 'sw-gone@example.test')", gone)
	ledgerMust(t, tx, "INSERT INTO public.users (id, auth_user_id, email) VALUES ($1, $1, 'sw-gone@example.test')", gone)
	ledgerMust(t, tx, "INSERT INTO platform.admins (id, display_name) VALUES ($1, 'Gone Admin')", gone)
	ledgerMust(t, tx, "UPDATE platform.admins SET disabled_at = now() WHERE id = $1", gone)

	// the history
	const ins = "INSERT INTO platform.switch_events (switch_name, event, admin_id, reason) VALUES ($1, $2, $3, $4)"
	ledgerExpectRefused(t, tx, "an engage with no administrator", "23514", ledgerWhy{Constraint: "switch_events_shape"}, ins, "panic", "engage", nil, "no one did it")
	ledgerExpectRefused(t, tx, "an engage with no reason", "23514", ledgerWhy{Constraint: "switch_events_shape"}, ins, "panic", "engage", mnyAdminA, nil)
	ledgerExpectRefused(t, tx, "a prior row that names an administrator", "23514", ledgerWhy{Constraint: "switch_events_shape"}, ins, "kill_m1", "prior_set", mnyAdminA, nil)
	ledgerExpectRefused(t, tx, "a word the history has not", "23514", ledgerWhy{Constraint: "switch_events_event_vocabulary"}, ins, "panic", "toggle", mnyAdminA, "x")
	ledgerExpectRefused(t, tx, "a row for a switch that does not exist", "23503", ledgerWhy{Constraint: "switch_events_switch_fk"}, ins, "kill_m9", "engage", mnyAdminA, "x")
	ledgerExpectOK(t, tx, "the legal twin: an engage that names its administrator and its reason", ins, "panic", "engage", mnyAdminA, "written by the superuser")
	ledgerExpectRefused(t, tx, "an edit of the history", "23001", ledgerWhy{Message: "append-only"}, "UPDATE platform.switch_events SET reason = 'edited'")
	ledgerExpectRefused(t, tx, "a delete from the history", "23001", ledgerWhy{Message: "append-only"}, "DELETE FROM platform.switch_events")
	ledgerExpectRefused(t, tx, "a truncate of the history", "23001", ledgerWhy{Message: "append-only"}, "TRUNCATE platform.switch_events")

	// the rows
	ledgerExpectRefused(t, tx, "a fifth switch", "23514", ledgerWhy{Constraint: "switches_name_vocabulary"}, "INSERT INTO platform.switches (name, engaged) VALUES ('kill_m4', false)")
	ledgerExpectRefused(t, tx, "a second row of a switch", "23505", ledgerWhy{Constraint: "switches_pkey"}, "INSERT INTO platform.switches (name, engaged) VALUES ('panic', false)")
	ledgerExpectRefused(t, tx, "a delete of a switch", "23001", ledgerWhy{Message: "append-only"}, "DELETE FROM platform.switches WHERE name = 'panic'")
	ledgerExpectRefused(t, tx, "a truncate of the switches", "23001", ledgerWhy{Message: "append-only"}, "TRUNCATE platform.switches CASCADE")
	ledgerExpectRefused(t, tx, "a rename", "23001", ledgerWhy{Constraint: "switches_name_never_changes"}, "UPDATE platform.switches SET name = 'kill_m4' WHERE name = 'kill_m3'")
	ledgerExpectRefused(t, tx, "an engage with no administrator and no reason", "23514", ledgerWhy{Constraint: "switches_change_is_attributed"}, "UPDATE platform.switches SET engaged = true WHERE name = 'kill_m3'")
	ledgerExpectRefused(t, tx, "an engage by a disabled administrator", "23514", ledgerWhy{Constraint: "admin_is_active"},
		"UPDATE platform.switches SET engaged = true, reason = 'by the disabled', changed_by = $1, changed_at = now() WHERE name = 'kill_m3'", gone)
	ledgerExpectRefused(t, tx, "an engage that carries a prior", "23001", ledgerWhy{Constraint: "switches_change_and_prior_are_two_events"},
		`UPDATE platform.switches SET engaged = true, reason = 'with a prior', changed_by = $1, changed_at = now(), prior = '{"value":"serving","source":"none"}'::jsonb WHERE name = 'kill_m3'`, mnyAdminA)
	ledgerExpectRefused(t, tx, "an engage whose time goes back", "23514", ledgerWhy{Constraint: "switches_change_is_attributed"},
		"UPDATE platform.switches SET engaged = true, reason = 'back in time', changed_by = $1, changed_at = now() - interval '10 years' WHERE name = 'kill_m3'", mnyAdminA)
	ledgerExpectRefused(t, tx, "an engage with a reason of two characters", "23514", ledgerWhy{Constraint: "switches_reason_shape"},
		"UPDATE platform.switches SET engaged = true, reason = 'ab', changed_by = $1, changed_at = now() WHERE name = 'kill_m3'", mnyAdminA)
	ledgerExpectRefused(t, tx, "an engage with a reason that has white space at its ends", "23514", ledgerWhy{Constraint: "switches_reason_shape"},
		"UPDATE platform.switches SET engaged = true, reason = ' padded ', changed_by = $1, changed_at = now() WHERE name = 'kill_m3'", mnyAdminA)
	ledgerExpectRefused(t, tx, "a reason rewritten on its own", "23001", ledgerWhy{Constraint: "switches_attribution_changes_with_the_switch"}, "UPDATE platform.switches SET reason = 'rewritten reason' WHERE name = 'kill_m3'")
	ledgerExpectRefused(t, tx, "a time rewritten on its own", "23001", ledgerWhy{Constraint: "switches_attribution_changes_with_the_switch"}, "UPDATE platform.switches SET changed_at = now() + interval '1 hour' WHERE name = 'kill_m3'")
	ledgerExpectRefused(t, tx, "an administrator rewritten on its own", "23001", ledgerWhy{Constraint: "switches_attribution_changes_with_the_switch"}, "UPDATE platform.switches SET changed_by = $1 WHERE name = 'kill_m3'", mnyAdminA)

	// the CHECKs the guard stops first: reached with the guard switched off, in a savepoint that is rolled back
	ledgerTrial(t, tx, func(sp pgx.Tx) {
		ledgerMust(t, sp, "ALTER TABLE platform.switches DISABLE TRIGGER switches_guard_update")
		ledgerExpectRefused(t, sp, "an engaged switch that names no administrator", "23514", ledgerWhy{Constraint: "switches_engaged_names_who_and_why"}, "UPDATE platform.switches SET engaged = true WHERE name = 'kill_m3'")
		ledgerExpectRefused(t, sp, "an untouched switch that carries a reason", "23514", ledgerWhy{Constraint: "switches_untouched_is_disengaged"}, "UPDATE platform.switches SET reason = 'a reason from nowhere' WHERE name = 'kill_m3'")
		ledgerExpectRefused(t, sp, "an engaged switch that carries no reason", "23514", ledgerWhy{Constraint: "switches_engaged_names_who_and_why"},
			"UPDATE platform.switches SET engaged = true, changed_by = $1 WHERE name = 'kill_m3'", mnyAdminA)
	})
	ledgerExpectRefused(t, tx, "the same engaged switch with no administrator, with the guard back on", "23514", ledgerWhy{Constraint: "switches_change_is_attributed"}, "UPDATE platform.switches SET engaged = true WHERE name = 'kill_m3'")

	// the legal twin of every refusal above: an engage by an active administrator with a reason, and the trigger writes its history row in the same statement
	n := ledgerInt64(t, tx, "SELECT count(*) FROM platform.switch_events WHERE event = 'engage'")
	ledgerExpectOK(t, tx, "the legal twin: an engage by an active administrator", "UPDATE platform.switches SET engaged = true, reason = 'the legal twin', changed_by = $1, changed_at = now() WHERE name = 'kill_m3'", mnyAdminA)
	if got := ledgerInt64(t, tx, "SELECT count(*) FROM platform.switch_events WHERE event = 'engage'"); got != n+1 {
		t.Fatalf("a legal engage by hand wrote %d history row(s), want exactly 1 (the trigger writes it whoever changes the row)", got-n)
	}
	if got := ledgerString(t, tx, "SELECT admin_id::text || '|' || reason FROM platform.switch_events WHERE switch_name = 'kill_m3'"); got != mnyAdminA+"|the legal twin" {
		t.Fatalf("the trigger's row for the legal engage is %q", got)
	}
}
