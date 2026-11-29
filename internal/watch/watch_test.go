package watch

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/logging"
)

// THE LOOP, with fakes: the election, the store, the lock table, the modules and the disk are scripted; the alerts go to a recorder. What is proved: only a leader judges the conditions (and a standby judges
// nothing, with the same inputs: the control), each condition fires once it is due and not before, the books are checked on their own schedule, a check that fails is tried again and logged once, a lost leader
// and a missing one are told, and nothing a check does can end the loop. The real database is the harness's (tests/harness/watch_*_test.go), the live stack's module-down is a scope's.

type fakeElection struct {
	mu      sync.Mutex
	leads   bool
	losses  uint64
	panics  bool
	ensured int
}

func (e *fakeElection) Ensure(context.Context) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensured++
	if e.panics {
		panic("the election exploded")
	}
	return e.leads
}
func (e *fakeElection) Standing() Standing {
	e.mu.Lock()
	defer e.mu.Unlock()
	return Standing{Leading: e.leads, Losses: e.losses}
}
func (e *fakeElection) set(leads bool, losses uint64) {
	e.mu.Lock()
	e.leads, e.losses = leads, losses
	e.mu.Unlock()
}

type fakeStore struct {
	mu                                    sync.Mutex
	stale                                 []StaleEvent
	drift                                 []DriftCount
	m3                                    M3Stuck
	conns                                 DBConns
	err                                   error
	staleCalls, driftCalls, m3Calls, conC int
	staleWindow                           time.Duration
	m3Older                               time.Duration
}

func (s *fakeStore) RecentStale(_ context.Context, within time.Duration, _ int) ([]StaleEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staleCalls++
	s.staleWindow = within
	return append([]StaleEvent(nil), s.stale...), s.err
}
func (s *fakeStore) Drift(context.Context) ([]DriftCount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.driftCalls++
	return append([]DriftCount(nil), s.drift...), s.err
}
func (s *fakeStore) M3Stuck(_ context.Context, older time.Duration) (M3Stuck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m3Calls++
	s.m3Older = older
	return s.m3, s.err
}
func (s *fakeStore) Connections(context.Context) (DBConns, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conC++
	return s.conns, s.err
}
func (s *fakeStore) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.staleCalls + s.driftCalls + s.m3Calls + s.conC
}

type fakeLocks struct {
	mu   sync.Mutex
	held bool
	err  error
}

func (l *fakeLocks) Held(context.Context) (bool, string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held, "", l.err
}

type fakeModules struct {
	mu      sync.Mutex
	results []ModuleResult
	probes  int
}

func (m *fakeModules) Probe(context.Context) []ModuleResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.probes++
	return append([]ModuleResult(nil), m.results...)
}
func (m *fakeModules) set(r ...ModuleResult) {
	m.mu.Lock()
	m.results = r
	m.mu.Unlock()
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type rig struct {
	w     *Watcher
	el    *fakeElection
	st    *fakeStore
	locks *fakeLocks
	mods  *fakeModules
	rec   *alerts.Recorder
	clk   *clock
	logs  *syncBuf
	disk  *DiskStat
	diskE error
}

func newRig(t *testing.T, mut func(*Config)) *rig {
	t.Helper()
	r := &rig{el: &fakeElection{leads: true}, st: &fakeStore{}, locks: &fakeLocks{}, mods: &fakeModules{}, rec: alerts.NewRecorder(),
		clk: &clock{t: time.Date(2031, 1, 2, 3, 4, 5, 0, time.UTC)}, logs: &syncBuf{}, disk: &DiskStat{Total: 1000, Free: 700, Avail: 700}}
	log, err := logging.New("debug", r.logs)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Interval: 5 * time.Second, NoLeaderAfter: 120 * time.Second}
	if mut != nil {
		mut(&cfg)
	}
	r.w, err = New(cfg, Deps{Election: r.el, Notifier: r.rec, Store: r.st, Locks: r.locks, Modules: r.mods, Instance: "platform-1", Log: log, Now: r.clk.now,
		Disk: func(string) (DiskStat, error) { return *r.disk, r.diskE },
		Pool: func() PoolStat { return PoolStat{InUse: 1, Max: 10} }})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) tick(t *testing.T) {
	t.Helper()
	r.w.Tick(context.Background())
	r.clk.advance(r.w.cfg.Interval)
}

func (r *rig) kinds() []string {
	var k []string
	for _, a := range r.rec.All() {
		k = append(k, a.Key)
	}
	return k
}

func TestOnlyTheLeaderJudgesTheConditionsAndAStandbyWithTheSameInputsJudgesNothing(t *testing.T) {
	setup := func(r *rig) {
		r.st.stale = []StaleEvent{{ID: 1, JobID: "0b000000-0000-4000-8000-000000000001", Module: "m1", Status: "running", StaleAfterSeconds: 900}}
		r.st.drift = []DriftCount{{CheckBalanceDrift, "m1", 2}}
		r.st.m3 = M3Stuck{Users: 3, OldestMinutes: 40}
		r.st.conns = DBConns{Used: 95, Max: 100}
		*r.disk = DiskStat{Total: 1000, Free: 50, Avail: 50}
		r.locks.held = true
	}
	// the standby: the election says no
	sb := newRig(t, func(c *Config) { c.ModuleDownProbes = 1 })
	setup(sb)
	sb.el.set(false, 0)
	sb.mods.set(ModuleResult{Module: "m1", Configured: true, Up: false})
	for i := 0; i < 4; i++ {
		sb.tick(t)
	}
	if sb.st.calls() != 0 || sb.rec.Len() != 0 {
		t.Fatalf("a standby read the store %d times and raised %v", sb.st.calls(), sb.kinds())
	}
	if sb.mods.probes != 4 {
		t.Errorf("a standby probed the modules %d times in 4 passes, want 4 (its metrics and counts stay true)", sb.mods.probes)
	}
	if s := sb.w.Status(); s.Leading || len(s.Modules) != 1 || s.Modules[0].FailedProbes != 4 {
		t.Errorf("the standby's status is %+v", s)
	}
	// the control: the same inputs with the election saying yes raise every condition
	ld := newRig(t, func(c *Config) { c.ModuleDownProbes = 1 })
	setup(ld)
	ld.mods.set(ModuleResult{Module: "m1", Configured: true, Up: false})
	ld.tick(t)
	got := map[string]bool{}
	for _, k := range ld.kinds() {
		got[k] = true
	}
	for _, want := range []string{"module_down:m1", "job_stale:1", "balance_drift:balance_drift:m1", "m3_sync_stuck", "disk_near_full", "db_connections_near:server"} {
		if !got[want] {
			t.Errorf("a leader did not raise %s: %v", want, ld.kinds())
		}
	}
	if ld.st.calls() == 0 {
		t.Error("the leader never read the store")
	}
}

func TestAStandbyThatBecomesTheLeaderAlertsAtOnceForAModuleThatHasBeenDownForLong(t *testing.T) {
	r := newRig(t, nil) // threshold 3
	r.el.set(false, 0)
	r.mods.set(ModuleResult{Module: "m2", Configured: true, Up: false})
	r.tick(t)
	r.tick(t)
	if r.rec.Len() != 0 {
		t.Fatalf("a standby raised %v", r.kinds())
	}
	r.el.set(true, 0) // the leader goes away; this instance takes over with two failures already counted
	r.tick(t)
	if got := r.rec.ByKind(alerts.KindModuleDown); len(got) != 1 || got[0].Key != "module_down:m2" || got[0].Detail["failed_probes"] != 3 {
		t.Fatalf("the new leader raised %v, want module_down:m2 at the third failed probe", r.rec.All())
	}
}

func TestModuleDown_NeedsTheThresholdOfProbesInARowAndRaisesEveryPassWhileItLasts(t *testing.T) {
	r := newRig(t, nil)
	r.mods.set(ModuleResult{Module: "m1", Configured: true, Up: true}, ModuleResult{Module: "m3", Configured: true, Up: false})
	r.tick(t)
	r.tick(t)
	if n := len(r.rec.ByKind(alerts.KindModuleDown)); n != 0 {
		t.Fatalf("%d alerts after two failed probes of three", n)
	}
	r.tick(t)
	r.tick(t)
	got := r.rec.ByKind(alerts.KindModuleDown)
	if len(got) != 2 || got[0].Key != "module_down:m3" || got[1].Key != got[0].Key {
		t.Fatalf("alerts %v, want the same key raised at the third and the fourth pass (the notifier deduplicates)", got)
	}
	r.mods.set(ModuleResult{Module: "m1", Configured: true, Up: true}, ModuleResult{Module: "m3", Configured: true, Up: true})
	r.tick(t)
	r.tick(t)
	if n := len(r.rec.ByKind(alerts.KindModuleDown)); n != 2 {
		t.Errorf("a module that answered again raised more: %d", n)
	}
	if s := r.w.Status(); s.Modules[1].Up != true || s.Modules[1].FailedProbes != 0 {
		t.Errorf("status %+v", s.Modules)
	}
}

func TestStale_EachEventIsToldOnceAndANewLeaderStartsFromTheCatchUpWindow(t *testing.T) {
	r := newRig(t, nil)
	ev := func(id int64) StaleEvent {
		return StaleEvent{ID: id, JobID: "0b000000-0000-4000-8000-00000000000" + string(rune('0'+id)), Module: "m2", Status: "running", StaleAfterSeconds: 900}
	}
	r.st.stale = []StaleEvent{ev(1), ev(2)}
	r.tick(t)
	if n := len(r.rec.ByKind(alerts.KindJobStale)); n != 2 {
		t.Fatalf("%d stale alerts after the first pass, want 2", n)
	}
	r.tick(t)
	r.tick(t)
	if n := len(r.rec.ByKind(alerts.KindJobStale)); n != 2 {
		t.Fatalf("the same events were told again: %d", n)
	}
	r.st.stale = []StaleEvent{ev(1), ev(2), ev(3)}
	r.tick(t)
	if got := r.rec.ByKind(alerts.KindJobStale); len(got) != 3 || got[2].Key != "job_stale:3" {
		t.Fatalf("the new event was not told exactly once: %v", got)
	}
	if r.st.staleWindow != StaleCatchUp {
		t.Errorf("the window is %v, want the catch-up of %v", r.st.staleWindow, StaleCatchUp)
	}
	// a leader that lost the lock and took it again looks at the window afresh (an event written while nobody led is still told)
	r.el.set(false, 1)
	r.tick(t)
	r.el.set(true, 1)
	r.tick(t)
	if n := len(r.rec.ByKind(alerts.KindJobStale)); n != 6 {
		t.Errorf("after a change of leadership %d stale alerts in all, want the three told again (6)", n)
	}
	if got := r.w.Status().StaleTold; got != 6 {
		t.Errorf("StaleTold = %d, want 6", got)
	}
	// the window is at least three passes when the passes are far apart
	long := newRig(t, func(c *Config) { c.Interval = 10 * time.Minute })
	long.tick(t)
	if long.st.staleWindow != 30*time.Minute {
		t.Errorf("with 10 minute passes the window is %v, want 30m", long.st.staleWindow)
	}
}

func TestDrift_IsCheckedAtOnceByANewLeaderThenOnItsOwnScheduleAndAFailedRunIsRetried(t *testing.T) {
	r := newRig(t, func(c *Config) { c.DriftEvery = time.Minute })
	r.st.drift = nil
	r.tick(t) // at once
	if r.st.driftCalls != 1 {
		t.Fatalf("%d drift checks on the first pass, want 1", r.st.driftCalls)
	}
	r.tick(t) // 5 s later: not due
	r.tick(t)
	if r.st.driftCalls != 1 {
		t.Fatalf("%d drift checks 10 s after the first, want 1", r.st.driftCalls)
	}
	r.st.drift = []DriftCount{{CheckBalanceDrift, "m2", 4}, {CheckReserveOverdraw, "m1", 1}}
	r.clk.advance(time.Minute)
	r.tick(t)
	if r.st.driftCalls != 2 {
		t.Fatalf("%d drift checks after a minute, want 2", r.st.driftCalls)
	}
	got := r.rec.ByKind(alerts.KindBalanceDrift)
	if len(got) != 2 || got[0].Severity != alerts.Critical || got[0].Detail["rows"] != int64(4) {
		t.Fatalf("drift alerts %v", got)
	}
	if s := r.w.Status(); len(s.Drift) != 2 || s.DriftCheckedAt.IsZero() {
		t.Errorf("status %+v", s)
	}
	// a run that fails is not a run: the next pass tries again, and one warning says so
	r2 := newRig(t, func(c *Config) { c.DriftEvery = time.Hour })
	r2.st.err = &pgconn.PgError{Code: "57014", Message: "canceling statement due to CANARY-text"}
	r2.tick(t)
	r2.tick(t)
	r2.st.err = nil
	r2.tick(t)
	if r2.st.driftCalls != 3 {
		t.Errorf("%d drift attempts over three passes (two failing), want 3", r2.st.driftCalls)
	}
	if n := strings.Count(r2.logs.String(), "could not be judged"); n < 1 || strings.Contains(r2.logs.String(), "CANARY") || !strings.Contains(r2.logs.String(), "sqlstate_57014") {
		t.Errorf("the failure was logged %d times or with the driver's text:\n%s", n, r2.logs.String())
	}
	if !strings.Contains(r2.logs.String(), "is judged again") {
		t.Errorf("the recovery was not logged:\n%s", r2.logs.String())
	}
}

func TestAFailingCheckIsLoggedOncePerWayOfFailingAndNeverAnAlertAboutItself(t *testing.T) {
	r := newRig(t, nil)
	r.st.err = errors.New("dial tcp 10.1.2.3:5432: connect: connection refused (CANARY-host)")
	for i := 0; i < 6; i++ {
		r.tick(t)
	}
	out := r.logs.String()
	if n := strings.Count(out, `"check":"stale"`); n != 1 {
		t.Errorf("a check that failed six times in a row was logged %d times, want once:\n%s", n, out)
	}
	if strings.Contains(out, "CANARY") || strings.Contains(out, "10.1.2.3") {
		t.Errorf("the error's text reached the log:\n%s", out)
	}
	// nothing but the checks that need no database raised anything: the disk is at 30%, no alert
	if r.rec.Len() != 0 {
		t.Errorf("failures raised %v", r.kinds())
	}
	// a different way of failing is logged again
	r.st.err = context.DeadlineExceeded
	r.tick(t)
	if !strings.Contains(r.logs.String(), `"why":"timeout"`) {
		t.Errorf("a change of failure was not logged:\n%s", r.logs.String())
	}
}

func TestM3DiskAndConnectionsFireAtTheirThresholdThroughTheLoop(t *testing.T) {
	r := newRig(t, func(c *Config) {
		c.M3SyncAfter = 20 * time.Minute
		c.DiskPercent = 90
		c.DBConnPercent = 50
		c.DiskPath = "/data"
	})
	r.st.conns = DBConns{Used: 49, Max: 100}
	*r.disk = DiskStat{Total: 1000, Free: 101, Avail: 101} // 89.9%
	r.tick(t)
	if r.rec.Len() != 0 {
		t.Fatalf("under every threshold: %v", r.kinds())
	}
	if r.st.m3Older != 20*time.Minute {
		t.Errorf("module 3 was asked about states older than %v, want 20m", r.st.m3Older)
	}
	r.st.conns = DBConns{Used: 50, Max: 100}
	*r.disk = DiskStat{Total: 1000, Free: 100, Avail: 100} // 90%
	r.st.m3 = M3Stuck{Users: 2, OldestMinutes: 21}
	r.tick(t)
	if got := r.kinds(); len(got) != 3 {
		t.Fatalf("at every threshold: %v", got)
	}
	s := r.w.Status()
	if s.DB.Used != 50 || s.Pool.Max != 10 || s.Disk.Total != 1000 || s.M3.Users != 2 {
		t.Errorf("status %+v", s)
	}
	// a disk that cannot be read raises nothing and is said once
	r2 := newRig(t, nil)
	r2.diskE = ErrDiskUnsupported
	r2.tick(t)
	r2.tick(t)
	if r2.rec.Len() != 0 || strings.Count(r2.logs.String(), "disk_unsupported") != 1 {
		t.Errorf("an unreadable disk: %v\n%s", r2.kinds(), r2.logs.String())
	}
}

func TestLeaderLost_AnInstanceThatLostItsLockSaysSoOncePerLossAndNotAtStart(t *testing.T) {
	r := newRig(t, nil)
	r.el.set(true, 5) // an election that has lost five times before this watch looked: the first look is a baseline
	r.tick(t)
	if n := len(r.rec.ByKind(alerts.KindLeaderLost)); n != 0 {
		t.Fatalf("the first look raised %d", n)
	}
	r.tick(t)
	r.el.set(true, 6) // a loss that the next tick made good: Leading is true again, the counter says it happened
	r.tick(t)
	got := r.rec.ByKind(alerts.KindLeaderLost)
	if len(got) != 1 || got[0].Key != "leader_lost:platform-1" || got[0].Severity != alerts.Warning || got[0].Detail["losses"] != int64(6) {
		t.Fatalf("lost alerts %v", got)
	}
	r.tick(t)
	if len(r.rec.ByKind(alerts.KindLeaderLost)) != 1 {
		t.Fatal("the same loss was told twice")
	}
	r.el.set(false, 7)
	r.tick(t)
	if got := r.rec.ByKind(alerts.KindLeaderLost); len(got) != 2 || got[1].Detail["leading_now"] != false {
		t.Fatalf("a second loss: %v", got)
	}
	// the shutdown: a context that has ended judges nothing at all
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.el.set(false, 8)
	r.w.Tick(ctx)
	if len(r.rec.ByKind(alerts.KindLeaderLost)) != 2 {
		t.Error("a pass with an ended context told of a loss")
	}
}

func TestNoLeader_IsToldWhenNoLeaderHasBeenSeenForTheDialAndNotBefore(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Interval = 10 * time.Second; c.NoLeaderAfter = 60 * time.Second })
	r.el.set(false, 0)
	r.locks.held = false
	for i := 0; i < 6; i++ { // 0, 10 ... 50 seconds: under the dial
		r.tick(t)
	}
	if n := len(r.rec.ByKind(alerts.KindLeaderLost)); n != 0 {
		t.Fatalf("%d alerts after 50 seconds of no leader", n)
	}
	r.tick(t) // 60 seconds: AT the dial
	got := r.rec.ByKind(alerts.KindLeaderLost)
	if len(got) != 1 || got[0].Key != "leader_lost:none" || got[0].Severity != alerts.Critical || got[0].Detail["seconds"] != int64(60) || got[0].Detail["database_answered"] != true {
		t.Fatalf("the alert at the dial: %v", got)
	}
	if s := r.w.Status(); s.SecondsWithoutLeader != 60 {
		t.Errorf("SecondsWithoutLeader = %v", s.SecondsWithoutLeader)
	}
	// a leader appears (another instance holds the lock): the count starts over and says nothing more
	r.locks.held = true
	r.tick(t)
	n := len(r.rec.ByKind(alerts.KindLeaderLost))
	for i := 0; i < 5; i++ {
		r.tick(t)
	}
	if len(r.rec.ByKind(alerts.KindLeaderLost)) != n || r.w.Status().SecondsWithoutLeader != 0 {
		t.Errorf("a seen leader was still told as missing")
	}
	// the database stops answering: no leader can be seen, and the alert says the database did not answer
	r.locks.held, r.locks.err = false, errors.New("connection refused")
	for i := 0; i < 8; i++ {
		r.tick(t)
	}
	last := r.rec.ByKind(alerts.KindLeaderLost)
	if a := last[len(last)-1]; a.Key != "leader_lost:none" || a.Detail["database_answered"] != false {
		t.Errorf("the alert with the database down: %v", a)
	}
	// this instance leading is a leader seen
	r.locks.err = nil
	r.el.set(true, 0)
	before := len(r.rec.ByKind(alerts.KindLeaderLost))
	for i := 0; i < 12; i++ {
		r.tick(t)
	}
	if len(r.rec.ByKind(alerts.KindLeaderLost)) != before {
		t.Error("a leader was told as missing")
	}
	// with no lock probe at all the condition is off
	off := newRig(t, func(c *Config) { c.NoLeaderAfter = 10 * time.Second })
	off.w.d.Locks = nil
	off.el.set(false, 0)
	for i := 0; i < 8; i++ {
		off.tick(t)
	}
	if off.rec.Len() != 0 {
		t.Errorf("with no probe: %v", off.kinds())
	}
}

func TestNothingACheckDoesEndsThePass(t *testing.T) {
	r := newRig(t, nil)
	r.w.d.Store = panickyStore{}
	r.w.d.Modules = panickyModules{}
	r.tick(t)
	r.tick(t)
	if !strings.Contains(r.logs.String(), `"why":"panicked"`) || strings.Count(r.logs.String(), `"check":"stale"`) != 1 {
		t.Errorf("the panics were not logged once each:\n%s", r.logs.String())
	}
	// a notifier that panics loses its alert and not the pass: the disk check, which runs after it, still ran
	n := newRig(t, nil)
	*n.disk = DiskStat{Total: 1000, Free: 10, Avail: 10}
	n.st.drift = []DriftCount{{CheckBalanceDrift, "m1", 1}}
	n.w.note = panickyNotifier{}
	n.tick(t)
	if !strings.Contains(n.logs.String(), "notifier panicked") || n.w.Status().DiskCheckedAt.IsZero() {
		t.Errorf("a notifier that panicked ended the pass:\n%s", n.logs.String())
	}
	// a panic in the election is "not the leader"
	e := newRig(t, nil)
	e.el.panics = true
	e.tick(t)
	if e.st.calls() != 0 || !strings.Contains(e.logs.String(), "election panicked") {
		t.Errorf("an election that panicked led: %d calls\n%s", e.st.calls(), e.logs.String())
	}
}

type panickyStore struct{}

func (panickyStore) RecentStale(context.Context, time.Duration, int) ([]StaleEvent, error) {
	panic("boom")
}
func (panickyStore) Drift(context.Context) ([]DriftCount, error)             { panic("boom") }
func (panickyStore) M3Stuck(context.Context, time.Duration) (M3Stuck, error) { panic("boom") }
func (panickyStore) Connections(context.Context) (DBConns, error)            { panic("boom") }

type panickyModules struct{}

func (panickyModules) Probe(context.Context) []ModuleResult { panic("boom") }

type panickyNotifier struct{}

func (panickyNotifier) Notify(context.Context, alerts.Alert) { panic("boom") }

func TestRun_PassesAtOnceThenEveryTickAndStopsWhenItsContextEnds(t *testing.T) {
	r := newRig(t, nil)
	ticks := make(chan time.Time)
	var stopped atomic.Bool
	r.w.d.NewTicker = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() { stopped.Store(true) } }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.w.Run(ctx); close(done) }()
	waitUntil(t, "the first pass", func() bool { r.el.mu.Lock(); n := r.el.ensured; r.el.mu.Unlock(); return n == 1 && r.st.calls() > 0 })
	ticks <- time.Now()
	waitUntil(t, "the second pass", func() bool { r.el.mu.Lock(); defer r.el.mu.Unlock(); return r.el.ensured == 2 })
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return when its context ended")
	}
	if !stopped.Load() {
		t.Error("the ticker was not stopped")
	}
	// an ended context: no pass at all
	r.w.Tick(ctx)
	r.el.mu.Lock()
	defer r.el.mu.Unlock()
	if r.el.ensured != 2 {
		t.Errorf("a pass ran after the end: %d", r.el.ensured)
	}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestNew_RefusesWhatItCannotRunWithAndFillsTheDefaults(t *testing.T) {
	el := &fakeElection{}
	for name, c := range map[string]Config{
		"an interval under the minimum": {Interval: 4 * time.Second},
		"a negative interval":           {Interval: -time.Second},
		"a negative drift period":       {DriftEvery: -time.Minute},
		"a percentage over 100":         {DiskPercent: 101},
		"a negative probe count":        {ModuleDownProbes: -1},
		"a db percentage over 100":      {DBConnPercent: 101},
	} {
		if _, err := New(c, Deps{Election: el}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := New(Config{}, Deps{}); err == nil {
		t.Error("no election was accepted")
	}
	w, err := New(Config{}, Deps{Election: el})
	if err != nil {
		t.Fatal(err)
	}
	c := w.Config()
	if c.Interval != 30*time.Second || c.ModuleDownProbes != 3 || c.DriftEvery != time.Hour || c.M3SyncAfter != 15*time.Minute || c.NoLeaderAfter != 120*time.Second ||
		c.DiskPath != "/" || c.DiskPercent != 85 || c.DBConnPercent != 80 {
		t.Errorf("defaults %+v", c)
	}
	w.Tick(context.Background()) // every dependency nil: nothing to judge and nothing breaks
}

func TestTheDefaultsAndTheMinimumAreTheDialsOwn(t *testing.T) {
	cfg, err := config.Load(func(k string) string {
		return map[string]string{config.VarDatabaseURL: "postgres://platform_app:x@h/db", config.VarM3URL: "http://m3:8080", config.VarM3AdminToken: "operator-operator-ok"}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WatchInterval != DefaultInterval || cfg.AlertModuleDownProbes != DefaultModuleDownProbes || cfg.DriftCheck != DefaultDriftEvery || cfg.AlertM3Sync != DefaultM3SyncAfter ||
		cfg.AlertNoLeader != DefaultNoLeaderAfter || cfg.DiskPath != DefaultDiskPath || cfg.AlertDiskPercent != DefaultDiskPercent || cfg.AlertDBConnPercent != DefaultDBConnPercent {
		t.Errorf("the dials' defaults differ from the watch's: %v", cfg)
	}
	if time.Duration(config.MinWatchIntervalSeconds)*time.Second != MinInterval {
		t.Errorf("the dial's lowest is %d s, the watch's minimum is %v", config.MinWatchIntervalSeconds, MinInterval)
	}
	if _, err := New(Config{Interval: MinInterval - time.Second}, Deps{Election: &fakeElection{}}); err == nil {
		t.Error("control: the watch takes an interval under the dial's lowest")
	}
}

func TestFailureWord_IsAClosedWordAndNeverTheErrorsText(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{context.DeadlineExceeded, "timeout"},
		{context.Canceled, "canceled"},
		{errPanicked, "panicked"},
		{ErrDiskUnsupported, "disk_unsupported"},
		{&pgconn.PgError{Code: "42501", Message: "permission denied for table CANARY"}, "sqlstate_42501"},
		{&pgconn.PgError{Code: "", Message: "x"}, "sqlstate_unknown"},
		{&pgconn.PgError{Code: "08 006\n--", Message: "x"}, "sqlstate_08006"},
		{errors.New("password=CANARY"), "failed"},
	} {
		if got := failureWord(c.err); got != c.want || strings.Contains(got, "CANARY") {
			t.Errorf("failureWord(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

// THE WATCH NEVER WRITES: every statement of store.go is a SELECT (the watch runs as platform_app, which can write a great deal, and a check that wrote would be a parallel writer nobody reviewed).
func TestTheStoreHoldsOnlyReads(t *testing.T) {
	src, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	sqlStr := regexp.MustCompile("(?s)`([^`]*)`")
	found := 0
	for _, m := range sqlStr.FindAllStringSubmatch(string(src), -1) {
		stmt := strings.ToLower(m[1])
		if !strings.Contains(stmt, "select") {
			continue // a comment's backticks, not a statement
		}
		found++
		for _, bad := range []string{"insert ", "update ", "delete ", "truncate ", "alter ", "drop ", "create ", "grant ", "revoke ", "set ", "lock ", "pg_advisory", "pg_terminate", "pg_cancel"} {
			if strings.Contains(stmt, bad) {
				t.Errorf("a statement of store.go holds %q:\n%s", bad, m[1])
			}
		}
		for _, table := range regexp.MustCompile(`(?:from|join)\s+([a-z_.]+\(?)`).FindAllStringSubmatch(stmt, -1) {
			if !strings.HasSuffix(table[1], "(") && !strings.Contains(table[1], ".") { // a function call (now()) is not a table
				t.Errorf("a statement of store.go reads %q with no schema", table[1])
			}
		}
	}
	if found < 5 {
		t.Fatalf("found %d statements in store.go: the instrument matched nothing", found)
	}
	// the control: the same instrument sees a write
	if !strings.Contains(strings.ToLower("UPDATE platform.jobs SET status = 'x'"), "update ") {
		t.Fatal("control failed")
	}
}
