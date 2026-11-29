//go:build harness

package harness

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/entitlements"
	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/watch"
)

// THE ALERT CONDITIONS AGAINST A REAL DATABASE (Phase 8, chunk B2; internal/watch, Docs/alerts.md). Each test seeds the condition in a migrated scratch database of its own, runs a pass of the real watch over the
// platform_app pool as the leader of a real election, and waits for the alert at an HTTP receiver that verifies the signature of the body, which the real alerts.Webhook delivered. Every one has its paired control:
// the same pass over a database that holds nothing to report raises nothing of the kind (so a condition that fires always is red), and a second pass raises nothing more (the key is stable and the window is the
// webhook's). helpers: watch_helpers_test.go.
//
// WHAT THIS DOES NOT PROVE (and says so): `module_down` and the `no leader` case of `leader_lost` need modules that go away and a database that does not answer (the live stack's), and are proved at unit level
// against a fake health and a fake election (internal/watch); the disk alert is proved against a fake statfs and the real one on the runner's own filesystem (internal/watch). The scopes can fold a live
// module-down proof in if it is cheap.

// ---- the books ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestWatch_ADriftInTheLiveBooksReachesTheWebhookOnceAndSigned(t *testing.T) {
	e := newJeEnv(t)
	s := newWchStack(t, e, "watch-drift", watch.Config{DriftEvery: time.Millisecond}, nil) // due at every pass: the schedule is proved in internal/watch

	// the control: books that add up raise nothing, and the check really ran (the status says when)
	e.fund(mnyUserA, "m1", 25)
	s.tick(t)
	s.flush(t)
	s.requireLeading(t)
	s.requireNoKind(t, alerts.KindBalanceDrift)
	if st := s.w.Status(); st.DriftCheckedAt.IsZero() || len(st.Drift) != 0 {
		t.Fatalf("the live check did not run, or found rows in clean books: %+v", st)
	}

	// the fault the check exists for: a grant that went into the ledger and not into the balance (the trigger that keeps them equal is off for one insert), committed
	e.exec("ALTER TABLE platform.ledger DISABLE TRIGGER ledger_apply_to_balance")
	e.fund(mnyUserA, "m1", 7)
	e.exec("ALTER TABLE platform.ledger ENABLE TRIGGER ledger_apply_to_balance")
	if got := e.rows("SELECT user_id::text || '|' || module_id FROM platform.balance_drift"); len(got) != 1 {
		t.Fatalf("the seeded drift is %v, want exactly one row", got)
	}

	s.tick(t)
	s.flush(t)
	a := s.requireN(t, "balance_drift:balance_drift:m1", 1)
	if a.Kind != alerts.KindBalanceDrift || a.Severity != "critical" || a.Instance != "watch-drift" || a.Detail["module"] != "m1" || a.Detail["check"] != watch.CheckBalanceDrift || a.Detail["rows"] != float64(1) {
		t.Fatalf("the alert is %+v", a)
	}
	// nothing of the row: no user, no amount, no credit figure
	for _, banned := range []string{mnyUserA, "money-a@example.test", `"7"`, `"amount"`, `"available"`, `"user`} {
		if strings.Contains(a.raw, banned) {
			t.Errorf("the alert carries %q: %s", banned, a.raw)
		}
	}
	if len(a.Detail) != 3 {
		t.Errorf("the detail is %v, want exactly check, module and rows", a.Detail)
	}
	// a second pass: the same condition, the same key, one alert per window
	s.tick(t)
	s.flush(t)
	s.requireN(t, "balance_drift:balance_drift:m1", 1)
	if st := s.w.Status(); len(st.Drift) != 1 || st.Drift[0].Rows != 1 {
		t.Errorf("the status says %+v", st.Drift)
	}
}

// ---- the jobs ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestWatch_AStaleEventTheEngineWroteIsToldOncePerEvent(t *testing.T) {
	e := newJeEnv(t)
	user := e.newUser()
	job := e.running(user, jobs.ModuleVerify, 3)
	s := newWchStack(t, e, "watch-stale", watch.Config{}, nil)
	ctx := testCtx(t)

	// the control: a running job that has made no stale event is not a stale alert
	s.tick(t)
	s.flush(t)
	s.requireNoKind(t, alerts.KindJobStale)

	// the engine's own writer, as it calls it when a job has made no progress for longer than its limit
	detail := map[string]any{"module": job.Module, "status": job.Status, "stale_after_seconds": int64(900), "pending": 3}
	wrote, err := e.jobs.AlertStale(ctx, job.ID, time.Hour, detail)
	if err != nil || !wrote {
		t.Fatalf("AlertStale = %v, %v", wrote, err)
	}
	first := e.int("SELECT id FROM platform.job_events WHERE job_id = $1 AND kind = 'stale' ORDER BY id LIMIT 1", job.ID)
	s.tick(t)
	s.flush(t)
	a := s.requireN(t, "job_stale:"+strconv.FormatInt(first, 10), 1)
	if a.Kind != alerts.KindJobStale || a.Severity != "warning" || a.Detail["job"] != job.ID || a.Detail["module"] != "m1" || a.Detail["status"] != "running" || a.Detail["stale_after_seconds"] != float64(900) || a.Detail["event"] != float64(first) {
		t.Fatalf("the stale alert is %+v", a)
	}
	if strings.Contains(a.raw, user) || strings.Contains(a.raw, "example.test") {
		t.Errorf("the stale alert names the owner of the job: %s", a.raw)
	}

	// the engine writes at most one event per limit: asked again within the hour it writes nothing, and the watch has nothing new to tell
	if again, err := e.jobs.AlertStale(ctx, job.ID, time.Hour, detail); err != nil || again {
		t.Fatalf("a second AlertStale within the limit wrote: %v, %v", again, err)
	}
	s.tick(t)
	s.tick(t)
	s.flush(t)
	if n := len(s.recv.ofKind(alerts.KindJobStale)); n != 1 {
		t.Fatalf("%d stale alerts after two more passes and no new event, want 1", n)
	}

	// a NEW event (the job is still stale after another limit) is a new alert with its own key
	if again, err := e.jobs.AlertStale(ctx, job.ID, 0, detail); err != nil || !again {
		t.Fatalf("an AlertStale with a limit of 0 did not write: %v, %v", again, err)
	}
	second := e.int("SELECT max(id) FROM platform.job_events WHERE job_id = $1 AND kind = 'stale'", job.ID)
	if second == first {
		t.Fatal("the second event has the first one's id")
	}
	s.tick(t)
	s.flush(t)
	s.requireN(t, "job_stale:"+strconv.FormatInt(second, 10), 1)
	s.requireN(t, "job_stale:"+strconv.FormatInt(first, 10), 1)

	// a restart (a new watcher: a new leader term) looks back over the catch-up window and tells the events it finds once more: this is the documented price of a memory that is not kept
	if err := s.leader.Release(ctx); err != nil { // the first leader steps down, as a stopped instance does
		t.Fatal(err)
	}
	s2 := newWchStack(t, e, "watch-stale-2", watch.Config{}, nil)
	s2.tick(t)
	s2.flush(t)
	s2.requireLeading(t)
	if n := len(s2.recv.ofKind(alerts.KindJobStale)); n != 2 {
		t.Fatalf("a new leader told %d stale events, want the two of the catch-up window", n)
	}
}

// ---- module 3 ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestWatch_AWantedModule3StateThatDoesNotConvergeIsToldAfterTheDialAndNotBefore(t *testing.T) {
	e := newJeEnv(t)
	user := e.newUser()
	e.enableM3(user) // the entitlement's trigger raises the wanted state in platform.m3_sync (want_version 1, converged 0)
	if got := e.int("SELECT count(*) FROM platform.m3_sync WHERE converged_version < want_version"); got != 1 {
		t.Fatalf("%d unconverged m3_sync rows after enabling module 3 for a user, want 1", got)
	}

	// the dial's time has not passed: nothing (the control for "fires at the threshold, not below")
	young := newWchStack(t, e, "watch-m3-young", watch.Config{M3SyncAfter: time.Hour}, nil)
	young.tick(t)
	young.flush(t)
	young.requireLeading(t)
	young.requireNoKind(t, alerts.KindM3SyncStuck)
	if st := young.w.Status(); st.M3.Users != 0 || st.M3CheckedAt.IsZero() {
		t.Fatalf("status %+v: the check must have run and found nothing yet", st.M3)
	}
	young.stepDown(t) // the first stack took the leader lock at its first pass: the next one can judge only when it has given it up

	// the dial's time has passed
	time.Sleep(700 * time.Millisecond)
	old := newWchStack(t, e, "watch-m3-old", watch.Config{M3SyncAfter: 500 * time.Millisecond}, nil)
	old.tick(t)
	old.flush(t)
	old.requireLeading(t)
	a := old.requireN(t, "m3_sync_stuck", 1)
	if a.Kind != alerts.KindM3SyncStuck || a.Severity != "warning" || a.Detail["users"] != float64(1) || a.Detail["after_minutes"] != float64(0) {
		t.Fatalf("the alert is %+v", a)
	}
	if strings.Contains(a.raw, user) {
		t.Errorf("the alert names the user: %s", a.raw)
	}
	old.tick(t)
	old.flush(t)
	old.requireN(t, "m3_sync_stuck", 1)
	old.stepDown(t)

	// the control: module 3 was SEEN in the wanted state (the very convergence the platform's rule allows): the same pass, with the same dial, says nothing
	e.exec(`UPDATE platform.m3_sync SET observed = 'active', observed_at = now(), observed_version = want_version, converged_version = want_version WHERE user_id = $1`, user)
	conv := newWchStack(t, e, "watch-m3-conv", watch.Config{M3SyncAfter: 500 * time.Millisecond}, nil)
	conv.tick(t)
	conv.flush(t)
	conv.requireLeading(t) // it WAS allowed to raise the alert, and found nothing to raise it for
	conv.requireNoKind(t, alerts.KindM3SyncStuck)
	if st := conv.w.Status(); st.M3.Users != 0 || st.M3CheckedAt.IsZero() {
		t.Fatalf("status %+v: the check must have run and found the converged state converged", st.M3)
	}
}

// ---- the leader --------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestWatch_TheLockTableTellsWhoHoldsTheLeaderLockAndALostLockIsToldEvenWhenTheNextPassTookItBack(t *testing.T) {
	e := newJeEnv(t)
	locks := watch.PGLocks{Pool: e.pool, Key: entitlements.LeaderLockKey}
	ctx := testCtx(t)

	held, _, err := locks.Held(ctx)
	if err != nil || held {
		t.Fatalf("on a database nobody leads Held = %v, %v", held, err)
	}
	s := newWchStack(t, e, "watch-leader", watch.Config{}, nil)
	if !s.leader.Ensure(ctx) {
		t.Fatal("the instance could not take the free lock")
	}
	held, name, err := locks.Held(ctx)
	if err != nil || !held || name != "watch-leader" {
		t.Fatalf("with a leader Held = %v %q, %v; want held by the session named after the instance", held, name, err)
	}

	// a pass as the leader: nothing is lost
	s.tick(t)
	s.flush(t)
	s.requireNoKind(t, alerts.KindLeaderLost)

	// the leader's session is terminated by the server (a failover, an admin, a network cut): the very next pass finds the session dead
	if n := e.int("SELECT count(*) FROM (SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = 'watch-leader' AND pid <> pg_backend_pid()) x"); n != 1 {
		t.Fatalf("%d sessions named watch-leader were terminated, want the leader's one", n)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if h, _, _ := locks.Held(ctx); !h {
			break
		}
	}
	s.tick(t)
	s.flush(t)
	a := s.requireN(t, "leader_lost:watch-leader", 1)
	if a.Kind != alerts.KindLeaderLost || a.Severity != "warning" || a.Detail["instance"] != "watch-leader" || a.Detail["losses"] != float64(1) {
		t.Fatalf("the alert is %+v", a)
	}
	// the next pass takes the lock again (it is a loss made good), and does not tell the same loss twice
	s.tick(t)
	s.flush(t)
	s.requireN(t, "leader_lost:watch-leader", 1)
	if h, name, err := locks.Held(ctx); err != nil || !h || name != "watch-leader" {
		t.Fatalf("the instance did not lead again: %v %q %v", h, name, err)
	}
	if s.w.Status().Losses != 1 {
		t.Fatalf("losses = %d", s.w.Status().Losses)
	}

	// a clean release is not a loss: the instance gives the lock up, and the next pass of a standby that sees it free takes it
	if err := s.leader.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if h, _, err := locks.Held(ctx); err != nil || h {
		t.Fatalf("after Release Held = %v, %v", h, err)
	}
	s.requireN(t, "leader_lost:watch-leader", 1)
}

func TestWatch_AStandbyDoesNotJudgeTheBooksTheLeaderDoes(t *testing.T) {
	e := newJeEnv(t)
	e.exec("ALTER TABLE platform.ledger DISABLE TRIGGER ledger_apply_to_balance")
	e.fund(mnyUserB, "m2", 9)
	e.exec("ALTER TABLE platform.ledger ENABLE TRIGGER ledger_apply_to_balance")

	recv := newWchReceiver(t, randomHex(t, 32))
	leader := newWchStack(t, e, "watch-lead", watch.Config{DriftEvery: time.Millisecond}, recv)
	standby := newWchStack(t, e, "watch-standby", watch.Config{DriftEvery: time.Millisecond}, recv)

	leader.tick(t) // takes the lock
	standby.tick(t)
	standby.tick(t)
	leader.flush(t)
	standby.flush(t)
	if got := recv.ofKind(alerts.KindBalanceDrift); len(got) != 1 || got[0].Instance != "watch-lead" || got[0].Key != "balance_drift:balance_drift:m2" {
		t.Fatalf("drift alerts %v: exactly one, from the leader, was expected", wchKeys(got))
	}
	if st := standby.w.Status(); st.Leading || !st.DriftCheckedAt.IsZero() {
		t.Fatalf("the standby judged the books: %+v", st)
	}
	if st := leader.w.Status(); !st.Leading || st.DriftCheckedAt.IsZero() {
		t.Fatalf("the leader did not judge the books: %+v", st)
	}
	// the standby sees the leader's lock held: it is not alone, and no `no leader` alert is near
	if st := standby.w.Status(); st.SecondsWithoutLeader != 0 {
		t.Fatalf("the standby counts %v seconds without a leader beside a live one", st.SecondsWithoutLeader)
	}
}

// ---- the database's connections ---------------------------------------------------------------------------------------------------------------------------------------------------------

func TestWatch_TheServersConnectionsAreReadAndJudgedAtTheThreshold(t *testing.T) {
	e := newJeEnv(t)
	store := watch.PGStore{Pool: e.pool}
	read := func() watch.DBConns {
		t.Helper()
		c, err := store.Connections(testCtx(t))
		if err != nil || c.Used < 1 || c.Max < c.Used {
			t.Fatalf("Connections = %+v, %v: want at least this test's own backend and a limit above it", c, err)
		}
		return c
	}
	c := read()

	// the control: at 100 percent of the limit nothing is raised (this test's database is nowhere near its limit); the stack takes the leader lock, so it WAS the one allowed to raise it
	calm := newWchStack(t, e, "watch-conn-calm", watch.Config{DBConnPercent: 100}, nil)
	calm.tick(t)
	calm.flush(t)
	calm.requireLeading(t)
	calm.requireNoKind(t, alerts.KindDBConnectionsNear)
	if st := calm.w.Status(); st.DB.Max != c.Max || st.DBCheckedAt.IsZero() {
		t.Fatalf("the check did not read the server's limit: %+v against %+v", st.DB, c)
	}
	calm.stepDown(t)

	// the seed is derived from the numbers the database gives, so that it is deterministic: the dial at 1 percent is crossed when the backends in use are at least a hundredth of max_connections; if the
	// test's own sessions are fewer than that, open idle sessions until they are not (and wait until the server counts them)
	need := (c.Max+99)/100 - c.Used
	if need > 40 {
		t.Fatalf("max_connections is %d and %d backends are in use: a hundredth of the limit needs %d more sessions, which is more than a test should open; this harness's database has a limit the proof was not written for", c.Max, c.Used, need)
	}
	for i := int64(0); i < need; i++ {
		dial(t, e.s.DSN, nil)
	}
	deadline := time.Now().Add(15 * time.Second)
	for c = read(); c.Used*100 < c.Max; c = read() {
		if time.Now().After(deadline) {
			t.Fatalf("the server counts %d backends of a limit of %d after %d more sessions were opened", c.Used, c.Max, need)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// one percent is crossed: the alert arrives, with the numbers and not a thing more
	busy := newWchStack(t, e, "watch-conn-busy", watch.Config{DBConnPercent: 1}, nil)
	busy.tick(t)
	busy.flush(t)
	busy.requireLeading(t)
	a := busy.requireN(t, "db_connections_near:server", 1)
	if a.Kind != alerts.KindDBConnectionsNear || a.Severity != "warning" || a.Detail["scope"] != "server" || a.Detail["threshold_percent"] != float64(1) {
		t.Fatalf("the alert is %+v", a)
	}
	in, _ := a.Detail["in_use"].(float64)
	max, _ := a.Detail["max"].(float64)
	if in < 1 || max != float64(c.Max) || in*100 < max {
		t.Errorf("the alert says %v of %v connections are in use (the server's limit is %d)", a.Detail["in_use"], a.Detail["max"], c.Max)
	}
}
