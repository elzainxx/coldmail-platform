//go:build harness

package harness

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/switches"
)

// THE SWITCHES ON THE PLATFORM'S SIDE (Phase 8, B1): the Store of internal/switches over the real database, and what the job store does while a module is halted (internal/jobs/halt.go). The engine's half (it
// submits no further row and starts no job of a halted module) is proved against the fake module in internal/jobengine; the module's half (its own dial) in the runner's stages. Every name here starts with `sw`.

// swHalter is a Halter the test moves by hand: module -> the switch that halts it ("" is not halted).
type swHalter struct {
	mu sync.Mutex
	by map[string]string
}

func (h *swHalter) Halted(module string) (bool, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	by := h.by[module]
	return by != "", by
}

// set halts the module by the named switch, or lifts the halt with "".
func (h *swHalter) set(module, by string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.by == nil {
		h.by = map[string]string{}
	}
	h.by[module] = by
}

// ---------------------------------------------------------------------------------------------------------------------
// the Store over the real database
// ---------------------------------------------------------------------------------------------------------------------

// TestSwitchesStore_ReadsTheFourFromTheDatabaseAndAnswersHaltedPerModule: the Store reads the four switches in order with who last changed each, and answers Halted per module: a kill switch halts ITS module only (the
// CONTROL: the other two are not halted), the panic halts all three and wins the name when both are engaged, a word that is not a module is halted by the panic alone, and a release of the panic leaves the kill switch
// in force. SetPrior records a module's prior through platform.switch_prior_set (the next reading shows it), never over one held, forgets it once, and refuses a switch that is no module's (nothing written).
// It fails if a kill switch halts another module, if the panic does not halt every module, or if the prior can be overwritten or recorded on the panic.
func TestSwitchesStore_ReadsTheFourFromTheDatabaseAndAnswersHaltedPerModule(t *testing.T) {
	e := newSwEnv(t)
	ctx := testCtx(t)
	st := switches.NewStore(e.pool)
	got, err := st.Fresh(ctx)
	if err != nil || got.Unreadable || len(got.Switches) != 4 {
		t.Fatalf("Fresh = %+v, %v", got, err)
	}
	for i, n := range switches.Names() {
		if sw := got.Switches[i]; sw.Name != n || sw.Engaged || sw.Prior != nil || sw.ChangedAt.IsZero() || sw.ChangedBy != "" {
			t.Fatalf("switch %d of a fresh database is %+v, want %s, disengaged, untouched", i, sw, n)
		}
	}
	for _, m := range switches.Modules() {
		if h, by := st.Halted(m); h || by != "" {
			t.Fatalf("a fresh database halts %s = %v by %q", m, h, by)
		}
	}

	if _, err := e.st.SetSwitch(ctx, mnyAdminA, "kill_m2", true, "module two only"); err != nil {
		t.Fatal(err)
	}
	if got, err = st.Fresh(ctx); err != nil {
		t.Fatal(err)
	}
	if sw := got.Get("kill_m2"); !sw.Engaged || sw.Reason != "module two only" || sw.ChangedBy != mnyAdminA || sw.ChangedByName != "Money Admin A" {
		t.Fatalf("kill_m2 as read: %+v", sw)
	}
	for m, want := range map[string]bool{"m1": false, "m2": true, "m3": false} {
		if h, by := st.Halted(m); h != want || (want && by != "kill_m2") || (!want && by != "") {
			t.Errorf("with kill_m2 engaged, %s is halted = %v by %q, want halted %v", m, h, by, want)
		}
	}
	if h, _ := st.Halted("m9"); h {
		t.Error("a kill switch halted a word that is no module")
	}
	if mods := st.HaltedModules(); len(mods) != 1 || mods[0] != "m2" {
		t.Errorf("HaltedModules = %v, want [m2]", mods)
	}

	if _, err := e.st.SetSwitch(ctx, mnyAdminB, "panic", true, "every module"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Fresh(ctx); err != nil {
		t.Fatal(err)
	}
	for _, m := range append(switches.Modules(), "m9") {
		if h, by := st.Halted(m); !h || by != "panic" {
			t.Errorf("with the panic engaged, %s is halted = %v by %q, want halted by the panic (which wins the name over kill_m2)", m, h, by)
		}
	}
	if mods := st.HaltedModules(); len(mods) != 3 {
		t.Errorf("HaltedModules with the panic = %v, want all three", mods)
	}
	if _, err := e.st.SetSwitch(ctx, mnyAdminB, "panic", false, "the panic is over"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Fresh(ctx); err != nil {
		t.Fatal(err)
	}
	if h, by := st.Halted("m2"); !h || by != "kill_m2" {
		t.Errorf("after the panic was released module 2 is halted = %v by %q, want still halted by its own kill switch", h, by)
	}
	if h, _ := st.Halted("m1"); h {
		t.Error("after the panic was released module 1 is still halted")
	}

	// the prior
	histBefore := e.historyCount()
	if changed, err := st.SetPrior(ctx, "panic", &switches.Prior{Value: "serving", Source: "none"}); err == nil || changed {
		t.Errorf("a prior on the panic: (%v, %v), want an error", changed, err)
	}
	if e.historyCount() != histBefore {
		t.Error("a refused prior wrote history")
	}
	if changed, err := st.SetPrior(ctx, "kill_m2", &switches.Prior{Value: "serving", Source: "none"}); err != nil || !changed {
		t.Fatalf("SetPrior(kill_m2) = (%v, %v), want recorded", changed, err)
	}
	if changed, err := st.SetPrior(ctx, "kill_m2", &switches.Prior{Value: "accept_and_defer", Source: "none"}); err != nil || changed {
		t.Fatalf("a second SetPrior = (%v, %v), want (false, nil): the first stands", changed, err)
	}
	if got, err = st.Fresh(ctx); err != nil || got.Get("kill_m2").Prior == nil || *got.Get("kill_m2").Prior != (switches.Prior{Value: "serving", Source: "none"}) || got.Prior("m2") == nil || got.Prior("m1") != nil {
		t.Fatalf("the prior as read: %+v, %v", got.Get("kill_m2").Prior, err)
	}
	if changed, err := st.SetPrior(ctx, "kill_m2", nil); err != nil || !changed {
		t.Fatalf("forgetting the prior = (%v, %v)", changed, err)
	}
	if changed, err := st.SetPrior(ctx, "kill_m2", nil); err != nil || changed {
		t.Fatalf("forgetting it twice = (%v, %v), want (false, nil)", changed, err)
	}
	if got, err = st.Fresh(ctx); err != nil || got.Get("kill_m2").Prior != nil {
		t.Fatalf("after the forgetting the prior is %+v, %v", got.Get("kill_m2").Prior, err)
	}
	// the prior changed nobody's attribution: the last change of kill_m2 is still the administrator's engage
	if sw := got.Get("kill_m2"); !sw.Engaged || sw.ChangedBy != mnyAdminA || sw.Reason != "module two only" {
		t.Fatalf("recording and forgetting a prior changed kill_m2: %+v", sw)
	}
}

// TestSwitchesStore_TheCacheIsKeptForItsTTLAndDroppedByInvalidateAndFresh: with a TTL of an hour and a clock the test moves, a change made behind the Store's back is NOT seen (the CONTROL that it caches), is seen at once
// after Invalidate and after Fresh, and is seen without either once the TTL has passed. A Store whose database became unreadable keeps the last state it read (an engaged switch stays engaged: an error is NEVER "not
// engaged"), and a Store that never could read it halts every module as `unreadable`; both count and log the failure (ReadFailures).
// It fails if the Store asks the database at every call, if it never asks again, or if a failed read lifts a halt.
func TestSwitchesStore_TheCacheIsKeptForItsTTLAndDroppedByInvalidateAndFresh(t *testing.T) {
	e := newSwEnv(t)
	ctx := testCtx(t)
	now := time.Now()
	clock := func() time.Time { return now }
	st := switches.NewStore(e.pool, switches.WithTTL(time.Hour), switches.WithClock(clock))
	if h, _ := st.Halted("m1"); h {
		t.Fatal("a fresh database halts module 1")
	}
	if _, err := e.st.SetSwitch(ctx, mnyAdminA, "kill_m1", true, "behind the store's back"); err != nil {
		t.Fatal(err)
	}
	if h, _ := st.Halted("m1"); h {
		t.Fatal("the Store saw a change inside its TTL: it asks the database at every call (the control that it caches)")
	}
	st.Invalidate()
	if h, by := st.Halted("m1"); !h || by != "kill_m1" {
		t.Fatalf("after Invalidate module 1 is halted = %v by %q, want halted by kill_m1", h, by)
	}
	if _, err := e.st.SetSwitch(ctx, mnyAdminA, "kill_m1", false, "released behind its back"); err != nil {
		t.Fatal(err)
	}
	if h, _ := st.Halted("m1"); !h {
		t.Fatal("the Store saw the release inside its TTL")
	}
	now = now.Add(2 * time.Hour)
	if h, _ := st.Halted("m1"); h {
		t.Fatal("two hours later the Store still says module 1 is halted: it never asks again")
	}
	if _, err := e.st.SetSwitch(ctx, mnyAdminA, "kill_m3", true, "seen by Fresh"); err != nil {
		t.Fatal(err)
	}
	if h, _ := st.Halted("m3"); h {
		t.Fatal("the Store saw a change inside its TTL (second round)")
	}
	if got, err := st.Fresh(ctx); err != nil || !got.Get("kill_m3").Engaged {
		t.Fatalf("Fresh = %+v, %v, want the engaged kill_m3", got.Get("kill_m3"), err)
	}
	if h, by := st.Halted("m3"); !h || by != "kill_m3" {
		t.Fatalf("after Fresh the cache holds the new state: module 3 is halted = %v by %q", h, by)
	}

	// a database that cannot be read: the last state stands, and a Store that never read anything halts everything
	pool := mnyPool(t, e.s.DSN)
	lost := switches.NewStore(pool, switches.WithTTL(time.Millisecond))
	if _, err := lost.Fresh(ctx); err != nil {
		t.Fatal(err)
	}
	if h, by := lost.Halted("m3"); !h || by != "kill_m3" {
		t.Fatalf("a Store with a working database: module 3 is halted = %v by %q, want halted by kill_m3", h, by)
	}
	pool.Close()
	time.Sleep(20 * time.Millisecond) // past its TTL: the next question asks the (closed) pool
	if h, by := lost.Halted("m3"); !h || by != "kill_m3" {
		t.Fatalf("with the database gone, module 3 is halted = %v by %q: the last state read must stand (an error is never 'not engaged')", h, by)
	}
	if h, _ := lost.Halted("m1"); h {
		t.Fatal("with the database gone, the last state said module 1 was free: it must stay so (the last state stands, in both directions)")
	}
	if lost.ReadFailures() < 1 {
		t.Fatal("the failed read was not counted")
	}
	never := mnyPool(t, e.s.DSN)
	never.Close()
	blind := switches.NewStore(never)
	for _, m := range switches.Modules() {
		if h, by := blind.Halted(m); !h || by != switches.ByUnreadable {
			t.Fatalf("a Store that never read the switches: %s is halted = %v by %q, want halted by %q", m, h, by, switches.ByUnreadable)
		}
	}
	if blind.ReadFailures() < 1 {
		t.Fatal("the Store that never could read counted no failure")
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the job store while a module is halted
// ---------------------------------------------------------------------------------------------------------------------

// TestSwitchesHalt_AConfirmOfAHaltedModuleIsRefusedAndWritesNothing: with module 1 halted, the confirm of a previewed module 1 job (immediate and scheduled) is ErrHalted, the job stays previewed, no reserve is taken, no
// ledger row, no event, the balance is exactly what it was (the writes fingerprint of the money and the job tables is equal before and after). A DRAFT and a PREVIEW of a module 1 job still work while halted. The
// CONTROLS: the same confirm of a module 2 job (not halted) succeeds and reserves; the module 1 job confirms once the halt is lifted; and a REPLAY of a confirm that already happened (the same key) is still answered while
// halted (nothing is started by it).
// It fails if a confirm gets past a halt, if a refusal leaves anything behind, if a halt blocks drafts, previews or a replay, or if a halt of one module stops another.
func TestSwitchesHalt_AConfirmOfAHaltedModuleIsRefusedAndWritesNothing(t *testing.T) {
	h := &swHalter{}
	e := newJbsEnv(t, jobs.WithHalter(h))
	ctx := testCtx(t)
	u1, u2, u3, u4 := e.newUser(), e.newUser(), e.newUser(), e.newUser()
	e.fund(u1, "m1", 1000)
	e.fund(u2, "m2", 1000)
	e.fund(u3, "m1", 1000)
	e.fund(u4, "m1", 1000)
	j1, p1 := e.previewed(u1, "m1", 3)
	j2, p2 := e.previewed(u2, "m2", 3)
	jSched, pSched := e.previewed(u3, "m1", 2)
	// a module 1 job confirmed BEFORE the halt, for the replay
	jDone, pDone := e.previewed(u4, "m1", 2)
	key := e.key()
	first, err := e.tryConfirm(u4, jDone.ID, pDone.Fingerprint, key, nil)
	if err != nil || first.Replayed {
		t.Fatalf("the confirm before the halt: %+v, %v", first, err)
	}

	h.set("m1", "panic")
	before := e.writes()
	_, err = e.tryConfirm(u1, j1.ID, p1.Fingerprint, e.key(), nil)
	jbsIs(t, "an immediate confirm of a halted module", err, jobs.ErrHalted)
	start := time.Now().Add(2 * time.Hour)
	_, err = e.tryConfirm(u3, jSched.ID, pSched.Fingerprint, e.key(), &start)
	jbsIs(t, "a scheduled confirm of a halted module", err, jobs.ErrHalted)
	e.requireWrites("the two refused confirms", before)
	for _, id := range []string{j1.ID, jSched.ID} {
		if got := e.str("SELECT status FROM platform.jobs WHERE id = $1", id); got != "previewed" {
			t.Fatalf("job %s is %s after a refused confirm, want previewed", id, got)
		}
		if n := e.reserveRows(id); n != 0 {
			t.Fatalf("a refused confirm of %s took %d reserve row(s)", id, n)
		}
	}
	e.requireBal("the refused confirm of a halted module held nothing", u1, "m1", 1000, 0)

	// drafts and previews are never refused
	draft := e.create(u1, "m1", 2)
	if p := e.preview(u1, draft.ID); p.Fingerprint == "" {
		t.Fatal("a preview made while halted has no fingerprint")
	}

	// the replay of a confirm that already happened is answered, whatever the switches say
	replay, err := e.tryConfirm(u4, jDone.ID, pDone.Fingerprint, key, nil)
	if err != nil || !replay.Replayed || jbsView(replay) != jbsView(first) {
		t.Fatalf("a replay while halted: %+v, %v; want the first answer again", replay, err)
	}

	// the controls: another module is not halted, and the halted one goes through when the halt is lifted
	if r := e.confirm(u2, j2.ID, p2.Fingerprint); r.Job.Status != "confirmed" || r.Reserved == 0 {
		t.Fatalf("the control: the confirm of module 2 while module 1 is halted: %+v", r)
	}
	h.set("m1", "")
	if r := e.confirm(u1, j1.ID, p1.Fingerprint); r.Job.Status != "confirmed" || r.Reserved == 0 {
		t.Fatalf("the control: the confirm of the very job that was refused, once the halt is lifted: %+v", r)
	}
	if _, err := e.tryConfirm(u3, jSched.ID, pSched.Fingerprint, e.key(), &start); err != nil {
		t.Fatalf("the control: the scheduled confirm that was refused, once the halt is lifted: %v", err)
	}
	e.requireBooks("after the refusals and the confirms that followed")
	_ = ctx
}

// TestSwitchesHalt_AResumeIsRefusedAndAPauseACancelAreNot: with module 2 halted, the resume of a job paused BEFORE its start (from scheduled) and of one paused WHILE RUNNING is ErrHalted: the job stays paused with its
// paused_from, nothing is written (the writes fingerprint is equal), and the module 1 job paused the same way resumes (the CONTROL: module 1 is not halted). Once the halt is lifted the very same resumes succeed. What
// a halt NEVER stops: a pause of a running job, the cancel of a running job (it goes to cancelling, which the engine ends), the cancel of a confirmed job (cancelled, its whole reserve released) and the cancel of a
// paused one.
// It fails if a halt lets a resume through, if a refused resume writes anything, if a pause or a cancel is refused, or if the halt of one module stops another's resume.
func TestSwitchesHalt_AResumeIsRefusedAndAPauseACancelAreNot(t *testing.T) {
	h := &swHalter{}
	e := newJbsEnv(t, jobs.WithHalter(h))
	ctx := testCtx(t)
	start := time.Now().Add(2 * time.Hour)
	mk := func(module string) (user string, job jobs.Job, fp string) {
		t.Helper()
		user = e.newUser()
		e.fund(user, module, 1000)
		job, p := e.previewed(user, module, 3)
		return user, job, p.Fingerprint
	}
	// a job paused before its start (module 2 and module 1)
	uS, jS, fpS := mk("m2")
	if _, err := e.tryConfirm(uS, jS.ID, fpS, e.key(), &start); err != nil {
		t.Fatal(err)
	}
	if p, err := e.jobs.Pause(ctx, uS, jS.ID); err != nil || p.Status != "paused" || p.PausedFrom != "scheduled" {
		t.Fatalf("pausing a scheduled job: %+v, %v", p, err)
	}
	uC, jC, fpC := mk("m1")
	if _, err := e.tryConfirm(uC, jC.ID, fpC, e.key(), &start); err != nil {
		t.Fatal(err)
	}
	if _, err := e.jobs.Pause(ctx, uC, jC.ID); err != nil {
		t.Fatal(err)
	}
	// a job paused while running (module 2)
	uR, jR, fpR := mk("m2")
	e.confirm(uR, jR.ID, fpR)
	jobWalkTo(t, e.admin, jR.ID, "running")
	if p, err := e.jobs.Pause(ctx, uR, jR.ID); err != nil || p.PausedFrom != "running" {
		t.Fatalf("pausing a running job: %+v, %v", p, err)
	}

	// the jobs the halt must NOT stop are made BEFORE it (a confirm during a halt is refused: that is the other test): a running job to pause, a running job to cancel, a confirmed job to cancel
	uP, jP, fpP := mk("m2")
	e.confirm(uP, jP.ID, fpP)
	jobWalkTo(t, e.admin, jP.ID, "running")
	uK, jK, fpK := mk("m2")
	e.confirm(uK, jK.ID, fpK)
	jobWalkTo(t, e.admin, jK.ID, "running")
	uF, jF, fpF := mk("m2")
	e.confirm(uF, jF.ID, fpF)

	h.set("m2", "kill_m2")
	before := e.writes()
	for _, c := range []struct{ what, user, job, from string }{{"a job paused before its start", uS, jS.ID, "scheduled"}, {"a job paused while running", uR, jR.ID, "running"}} {
		_, err := e.jobs.Resume(ctx, c.user, c.job)
		jbsIs(t, "the resume of "+c.what, err, jobs.ErrHalted)
		if got := e.str("SELECT status || '/' || COALESCE(paused_from, '-') FROM platform.jobs WHERE id = $1", c.job); got != "paused/"+c.from {
			t.Fatalf("%s is %q after a refused resume, want paused/%s", c.what, got, c.from)
		}
	}
	if _, err := e.jobs.ResumeScheduled(ctx, uS, jS.ID); !errors.Is(err, jobs.ErrHalted) {
		t.Fatalf("ResumeScheduled while halted: %v, want ErrHalted", err)
	}
	e.requireWrites("the refused resumes", before)
	// the control: module 1 is not halted, and its paused job resumes
	if r, err := e.jobs.Resume(ctx, uC, jC.ID); err != nil || r.Status != "scheduled" {
		t.Fatalf("the control: the resume of a module 1 job while module 2 is halted: %+v, %v", r, err)
	}

	// what a halt never stops
	if p, err := e.jobs.Pause(ctx, uP, jP.ID); err != nil || p.Status != "paused" {
		t.Fatalf("a pause of a running job while halted: %+v, %v", p, err)
	}
	if c, err := e.jobs.Cancel(ctx, uR, jR.ID); err != nil || c.Status != "cancelling" {
		t.Fatalf("the cancel of a paused-while-running job while halted: %+v, %v", c, err)
	}
	if c, err := e.jobs.Cancel(ctx, uK, jK.ID); err != nil || c.Status != "cancelling" {
		t.Fatalf("the cancel of a running job while halted: %+v, %v", c, err)
	}
	if c, err := e.jobs.Cancel(ctx, uF, jF.ID); err != nil || c.Status != "cancelled" {
		t.Fatalf("the cancel of a confirmed job while halted: %+v, %v", c, err)
	}
	e.requireBal("a cancelled confirmed job gave its whole reserve back", uF, "m2", 1000, 0)
	if c, err := e.jobs.Cancel(ctx, uS, jS.ID); err != nil || c.Status != "cancelled" {
		t.Fatalf("the cancel of a job paused before its start while halted: %+v, %v", c, err)
	}

	// the same resumes, the halt lifted: they succeed (the twin of the refusals), and the job paused while running resumes to running
	h.set("m2", "")
	uA, jA, fpA := mk("m2")
	e.confirm(uA, jA.ID, fpA)
	jobWalkTo(t, e.admin, jA.ID, "running")
	if _, err := e.jobs.Pause(ctx, uA, jA.ID); err != nil {
		t.Fatal(err)
	}
	h.set("m2", "panic")
	if _, err := e.jobs.Resume(ctx, uA, jA.ID); !errors.Is(err, jobs.ErrHalted) {
		t.Fatalf("the resume under the panic: %v, want ErrHalted", err)
	}
	h.set("m2", "")
	if r, err := e.jobs.Resume(ctx, uA, jA.ID); err != nil || r.Status != "running" {
		t.Fatalf("the twin: the resume once the halt is lifted: %+v, %v (want the job back to running)", r, err)
	}
	e.requireBooks("after the halted resumes, pauses and cancels")
}

// TestSwitchesHalt_AnAdministratorsResumeIsRefusedToo: the admin surface is a parallel write path and every user-path rule is enforced where all writers pass. With module 2 halted an administrator's resume of a user's paused
// job (admin.Acting, the owner's own move taken as the administrator) is ErrHalted: no audit row, the job still paused. An administrator's cancel is NOT refused while halted (it writes its audit row and the job moves).
// The control: the same resume once the halt is lifted succeeds and writes its ONE `job.resume` audit row.
// It fails if the administrator can start a job the owner cannot, or if a refused resume leaves an audit row.
func TestSwitchesHalt_AnAdministratorsResumeIsRefusedToo(t *testing.T) {
	h := &swHalter{}
	e := newJbsEnv(t, jobs.WithHalter(h))
	ctx := testCtx(t)
	act, err := admin.NewActing(admin.New(e.pool), e.jobs)
	if err != nil {
		t.Fatalf("admin.NewActing: %v", err)
	}
	start := time.Now().Add(2 * time.Hour)
	u := e.newUser()
	e.fund(u, "m2", 1000)
	j, p := e.previewed(u, "m2", 3)
	if _, err := e.tryConfirm(u, j.ID, p.Fingerprint, e.key(), &start); err != nil {
		t.Fatal(err)
	}
	if _, err := e.jobs.Pause(ctx, u, j.ID); err != nil {
		t.Fatal(err)
	}
	h.set("m2", "panic")
	audits := e.int("SELECT count(*) FROM platform.admin_audit")
	before := e.writes()
	if _, err := act.Resume(ctx, mnyAdminA, j.ID, "an administrator tries to start it under the panic"); !errors.Is(err, jobs.ErrHalted) {
		t.Fatalf("an administrator's resume while halted: %v, want ErrHalted", err)
	}
	if e.int("SELECT count(*) FROM platform.admin_audit") != audits {
		t.Fatal("a refused resume wrote an audit row")
	}
	e.requireWrites("the administrator's refused resume", before)
	h.set("m2", "")
	if r, err := act.Resume(ctx, mnyAdminA, j.ID, "the halt is over"); err != nil || r.Status != "scheduled" {
		t.Fatalf("the control: the administrator's resume once the halt is lifted: %+v, %v", r, err)
	}
	if e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'job.resume'") != 1 {
		t.Fatal("the resume that went through did not write its one audit row")
	}
	// a cancel is never held back
	h.set("m2", "panic")
	if c, err := act.Cancel(ctx, mnyAdminA, j.ID, "cancelling under the panic"); err != nil || c.Status != "cancelled" {
		t.Fatalf("an administrator's cancel while halted: %+v, %v", c, err)
	}
	e.requireBooks("after the administrator's moves")
}
