package jobengine

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/jobs"
)

// Phase 8 chunk A1: a cancel has a target (PLATFORM_CANCEL_TARGET_SECONDS), a job that stays cancelling past it is seen (one `flag` event and one alert, once per target interval), a cancelling job is looked
// at again soon, and a step that takes long says where its time went. All without a database: the doubles of engine_test.go, a fake clock, and a notifier that records.

// recNotifier is an alerts.Notifier that keeps what it was told.
type recNotifier struct {
	mu  sync.Mutex
	got []alerts.Alert
}

func (n *recNotifier) Notify(_ context.Context, a alerts.Alert) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.got = append(n.got, a)
}

func (n *recNotifier) list() []alerts.Alert {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]alerts.Alert(nil), n.got...)
}

var _ alerts.Notifier = (*recNotifier)(nil)

// cancellingFor is a cancelling job whose cancel was requested `age` before the database's clock of the work read.
func cancellingFor(id, module string, age time.Duration) jobs.EngineJob {
	j := ej(id, module, jobs.StatusCancelling)
	req := time.Date(2030, 1, 1, 11, 0, 0, 0, time.UTC)
	j.CancelRequestedAt = &req
	j.DBNow = req.Add(age)
	j.Pending, j.Submitted, j.PendingResults = 100, 100, 40
	return j
}

func slowRig(t *testing.T, cfg Config, jobList ...jobs.EngineJob) (*rig, *recNotifier) {
	t.Helper()
	r := newRig(t, cfg, jobList...)
	n := &recNotifier{}
	r.e.alerts = n
	return r, n
}

func cancelFlags(r *rig) []map[string]any {
	r.st.mu.Lock()
	defer r.st.mu.Unlock()
	var out []map[string]any
	for _, f := range r.st.flags {
		if f["kind"] == "cancel_slow" {
			out = append(out, f)
		}
	}
	return out
}

func TestCancelSlow_AJobCancellingPastTheTargetRaisesTheEventAndTheAlertOncePerInterval(t *testing.T) {
	r, n := slowRig(t, Config{CancelTarget: time.Minute}, cancellingFor(jobA, "m1", 75*time.Second))
	r.e.Tick(context.Background())
	fl, al := cancelFlags(r), n.list()
	if len(fl) != 1 || len(al) != 1 {
		t.Fatalf("a job cancelling for 75 s against a target of 60 s raised %d event(s) and %d alert(s), want one of each", len(fl), len(al))
	}
	if fl[0]["cancelling_seconds"] != int64(75) || fl[0]["target_seconds"] != int64(60) || fl[0]["module"] != "m1" || fl[0]["status"] != jobs.StatusCancelling {
		t.Errorf("the event's detail is %v", fl[0])
	}
	if reason, _ := fl[0]["reason"].(string); !strings.Contains(reason, "cancel_slow") || !strings.Contains(reason, "75 seconds") || !strings.Contains(reason, "60 seconds") {
		t.Errorf("the event's reason is %q", reason)
	}
	a := al[0]
	if a.Key != "job_cancel_slow:"+jobA || a.Kind != alerts.KindJobCancelSlow || a.Severity != alerts.Warning || a.Summary == "" || strings.Contains(a.Summary, "\n") {
		t.Errorf("the alert is %+v: want the key job_cancel_slow:<job>, the kind job_cancel_slow, a warning and a one-line summary", a)
	}
	if a.Detail["job"] != jobA || a.Detail["module"] != "m1" || a.Detail["cancelling_seconds"] != int64(75) || a.Detail["target_seconds"] != int64(60) || len(a.Detail) != 4 {
		t.Errorf("the alert's detail is %v, want exactly job, module, cancelling_seconds, target_seconds", a.Detail)
	}
	// at the next ticks, inside the same interval, nothing more is raised
	r.e.Tick(context.Background())
	*r.now = r.now.Add(30 * time.Second)
	r.e.Tick(context.Background())
	if len(cancelFlags(r)) != 1 || len(n.list()) != 1 {
		t.Fatalf("inside one interval the job raised %d event(s) and %d alert(s), want still one of each", len(cancelFlags(r)), len(n.list()))
	}
	// a whole target later it is raised again, and again only once
	*r.now = r.now.Add(31 * time.Second)
	r.e.Tick(context.Background())
	r.e.Tick(context.Background())
	if len(cancelFlags(r)) != 2 || len(n.list()) != 2 {
		t.Fatalf("a target later the job raised %d event(s) and %d alert(s) in all, want two of each", len(cancelFlags(r)), len(n.list()))
	}
}

func TestCancelSlow_UnderTheTargetNothingIsRaised_AndTheDialIsWhatDecides(t *testing.T) {
	// the control of the test above: the same job at 45 s, and the 75 s job against a longer target
	r, n := slowRig(t, Config{CancelTarget: time.Minute}, cancellingFor(jobA, "m1", 45*time.Second))
	r.e.Tick(context.Background())
	if len(cancelFlags(r)) != 0 || len(n.list()) != 0 || r.st.log.count("Flag") != 0 {
		t.Errorf("a job cancelling for 45 s raised %d event(s) and %d alert(s) against a target of 60 s", len(cancelFlags(r)), len(n.list()))
	}
	r2, n2 := slowRig(t, Config{CancelTarget: 2 * time.Minute}, cancellingFor(jobA, "m1", 75*time.Second))
	r2.e.Tick(context.Background())
	if len(cancelFlags(r2)) != 0 || len(n2.list()) != 0 {
		t.Errorf("the target is 120 s and a job cancelling for 75 s raised %d event(s) and %d alert(s)", len(cancelFlags(r2)), len(n2.list()))
	}
	// exactly at the target is slow (the target is how long a cancel may take, and it has taken it)
	r3, n3 := slowRig(t, Config{CancelTarget: time.Minute}, cancellingFor(jobA, "m1", time.Minute))
	r3.e.Tick(context.Background())
	if len(cancelFlags(r3)) != 1 || len(n3.list()) != 1 {
		t.Errorf("a job cancelling for exactly the target raised %d event(s) and %d alert(s), want one of each", len(cancelFlags(r3)), len(n3.list()))
	}
}

func TestCancelSlow_OneJobPerKey_TwoSlowJobsAreTwoAlerts_AJobWithNoRecordedCancelAndAJobThatIsNotCancellingAreNone(t *testing.T) {
	slowA, slowB := cancellingFor(jobA, "m1", 90*time.Second), cancellingFor(jobB, "m2", 61*time.Second)
	noReq := cancellingFor("cccccccc-0000-4000-8000-00000000000c", "m1", 900*time.Second)
	noReq.CancelRequestedAt = nil
	running := ej("dddddddd-0000-4000-8000-00000000000d", "m1", jobs.StatusRunning)
	req := time.Date(2030, 1, 1, 10, 0, 0, 0, time.UTC)
	running.CancelRequestedAt, running.DBNow = &req, req.Add(time.Hour) // a stale value on a job that is not cancelling must not count
	r, n := slowRig(t, Config{CancelTarget: time.Minute}, slowA, slowB, noReq, running)
	r.e.Tick(context.Background())
	keys := map[string]bool{}
	for _, a := range n.list() {
		keys[a.Key] = true
	}
	if len(n.list()) != 2 || !keys["job_cancel_slow:"+jobA] || !keys["job_cancel_slow:"+jobB] || len(cancelFlags(r)) != 2 {
		t.Errorf("alerts %+v and %d event(s): want one each for the two slow cancelling jobs and none for the others", n.list(), len(cancelFlags(r)))
	}
}

func TestCancelSlow_TheTimeTheStepItselfTookCounts_AndACancelThatEndedInTheStepIsNotSlow(t *testing.T) {
	// 50 s since the request when the work was read and a step that takes 20 s: 70 s
	r, n := slowRig(t, Config{CancelTarget: time.Minute}, cancellingFor(jobA, "m1", 50*time.Second))
	r.mod.cancel = func() error { *r.now = r.now.Add(20 * time.Second); return nil }
	r.e.Tick(context.Background())
	if len(n.list()) != 1 || n.list()[0].Detail["cancelling_seconds"] != int64(70) {
		t.Fatalf("a step of 20 s on a job cancelling for 50 s: alerts %+v, want one at 70 s", n.list())
	}
	// the control: the same job and a step of 5 s
	c, cn := slowRig(t, Config{CancelTarget: time.Minute}, cancellingFor(jobA, "m1", 50*time.Second))
	c.mod.cancel = func() error { *c.now = c.now.Add(5 * time.Second); return nil }
	c.e.Tick(context.Background())
	if len(cn.list()) != 0 || len(cancelFlags(c)) != 0 {
		t.Errorf("a step of 5 s on a job cancelling for 50 s raised %d alert(s) and %d event(s)", len(cn.list()), len(cancelFlags(c)))
	}
	// a job that is slow but whose cancel ENDED in this very step (the module is complete and every pending row has a result) is not a slow cancel that is still going on
	e, en := slowRig(t, Config{CancelTarget: time.Minute}, cancellingFor(jobA, "m1", 300*time.Second))
	e.mod.observe = func(context.Context, func([]jobs.ResultItem) error) (Observation, error) {
		return Observation{Complete: true, Total: 100, Terminal: 100}, nil
	}
	done := cancellingFor(jobA, "m1", 300*time.Second)
	done.Pending, done.PendingResults, done.Unsubmitted = 100, 100, 0
	e.st.fresh = []jobs.EngineJob{done}
	e.e.Tick(context.Background())
	if e.st.log.count("Finish") != 1 || len(en.list()) != 0 || len(cancelFlags(e)) != 0 {
		t.Errorf("a cancel that ended in the step: calls %v, %d alert(s), %d event(s); want it finished and nothing raised", e.st.log.list(), len(en.list()), len(cancelFlags(e)))
	}
	// the control of that: the same, but the module is not complete: it is slow and still going
	g, gn := slowRig(t, Config{CancelTarget: time.Minute}, cancellingFor(jobA, "m1", 300*time.Second))
	g.e.Tick(context.Background())
	if len(gn.list()) != 1 {
		t.Errorf("a cancel that did not end raised %d alert(s), want one", len(gn.list()))
	}
}

func TestCancelSlow_AnAlertGoesOutOnlyAfterTheEventWasWritten_AndAFailedWriteIsTriedAgain(t *testing.T) {
	r, n := slowRig(t, Config{CancelTarget: time.Minute}, cancellingFor(jobA, "m1", 120*time.Second))
	r.st.errs["Flag"] = errors.New("the database is away")
	r.e.Tick(context.Background())
	if len(n.list()) != 0 || len(cancelFlags(r)) != 0 {
		t.Fatalf("the event could not be written and %d alert(s) went out", len(n.list()))
	}
	delete(r.st.errs, "Flag")
	r.e.Tick(context.Background())
	if len(n.list()) != 1 || len(cancelFlags(r)) != 1 {
		t.Fatalf("at the next look: %d alert(s) and %d event(s), want one of each", len(n.list()), len(cancelFlags(r)))
	}
	r.e.Tick(context.Background())
	if len(n.list()) != 1 {
		t.Errorf("a third look raised another alert: %d", len(n.list()))
	}
}

func TestCancelSlow_TheMemoryOfAFlagOutlivesTheLongestIntervalItHolds(t *testing.T) {
	// a target longer than every staleness limit: prune must not forget the flag of a job that is only waiting out a backoff before the target has passed
	cfg, err := Config{CancelTarget: 3 * time.Hour}.withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.longestStale() != 3*time.Hour {
		t.Errorf("the longest interval of the engine's memories is %s, want the 3 h target", cfg.longestStale())
	}
	if d, _ := (Config{}).withDefaults(); d.longestStale() != DefaultStaleAfter {
		t.Errorf("with the defaults the longest interval is %s, want the staleness default %s", d.longestStale(), DefaultStaleAfter)
	}
}

func TestCancelSlow_TheConfigAndTheDeps(t *testing.T) {
	c, err := Config{}.withDefaults()
	if err != nil || c.CancelTarget != DefaultCancelTarget || DefaultCancelTarget != time.Minute || c.SlowStep != DefaultSlowStep || DefaultSlowStep != 5*time.Second {
		t.Fatalf("the defaults: %+v, %v (a minute to cancel, five seconds for a slow step)", c, err)
	}
	for name, cfg := range map[string]Config{"a negative cancel target": {CancelTarget: -time.Second}, "a negative slow step": {SlowStep: -time.Second}} {
		if _, err := newEngine(newFstore(), stubMods{}, gateFn(func() bool { return true }), nil, nil, cfg); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// a nil notifier is the Nop, never a nil pointer at the first slow cancel
	e, err := New(Deps{Store: new(jobs.Store), Modules: stubMods{}, Leader: gateFn(func() bool { return true })}, Config{})
	if err != nil || e.alerts == nil {
		t.Fatalf("an engine with no notifier: %v, %v", e, err)
	}
	n := &recNotifier{}
	e2, err := New(Deps{Store: new(jobs.Store), Modules: stubMods{}, Leader: gateFn(func() bool { return true }), Alerts: n}, Config{})
	if err != nil || e2.alerts != alerts.Notifier(n) {
		t.Fatalf("the notifier given was not the one kept: %v, %v", e2, err)
	}
	r := newRig(t, Config{CancelTarget: time.Minute}, cancellingFor(jobA, "m1", 90*time.Second)) // the Nop of newEngine: a slow cancel with no notifier does not panic and still writes its event
	r.e.Tick(context.Background())
	if len(cancelFlags(r)) != 1 {
		t.Errorf("with the default notifier the event was not written: %d", len(cancelFlags(r)))
	}
}

// ---- the looks at a cancelling job --------------------------------------------------------------------------------------------------------------------------------------------------------

func TestBackoffFor_ACancellingJobIsNeverPutOffForMoreThanASixthOfTheTarget(t *testing.T) {
	d, _ := Config{}.withDefaults()
	for _, tc := range []struct {
		name         string
		cfg          Config
		module, st   string
		base, ceilng time.Duration
	}{
		{"a running job keeps the general ceiling (a minute)", d, "m1", jobs.StatusRunning, DefaultTick, time.Minute},
		{"a cancelling job is looked at again within 10 s (a sixth of the target of a minute)", d, "m1", jobs.StatusCancelling, DefaultTick, 10 * time.Second},
		{"a longer target allows a longer wait", func() Config { c, _ := Config{CancelTarget: 5 * time.Minute}.withDefaults(); return c }(), "m1", jobs.StatusCancelling, DefaultTick, 50 * time.Second},
		{"a ceiling that is already shorter is kept", func() Config { c, _ := Config{BackoffCap: 2 * time.Second}.withDefaults(); return c }(), "m1", jobs.StatusCancelling, 1500 * time.Millisecond, 2 * time.Second},
		{"a tick longer than the new ceiling: the first wait is the ceiling", func() Config { c, _ := Config{Tick: 30 * time.Second}.withDefaults(); return c }(), "m1", jobs.StatusCancelling, 10 * time.Second, 10 * time.Second},
		{"switched off stays off", func() Config { c, _ := Config{BackoffCap: -1}.withDefaults(); return c }(), "m1", jobs.StatusCancelling, 0, 0},
	} {
		if base, ceiling := tc.cfg.backoffFor(tc.module, tc.st); base != tc.base || ceiling != tc.ceilng {
			t.Errorf("%s: backoffFor = (%s, %s), want (%s, %s)", tc.name, base, ceiling, tc.base, tc.ceilng)
		}
	}
}

func TestNotePoll_ACancellingJobThatMadeNoProgressIsToldWithTheShorterCeiling(t *testing.T) {
	r := newRig(t, Config{Tick: time.Second}, ej(jobA, "m1", jobs.StatusCancelling), ej(jobB, "m1", jobs.StatusRunning))
	r.mod.cancel = func() error { return Wait("module 1 did not answer") }
	r.mod.observe = func(context.Context, func([]jobs.ResultItem) error) (Observation, error) {
		return Observation{}, Wait("module 1 did not answer")
	}
	r.e.Tick(context.Background())
	polls := pollsOf(t, r, 2)
	byID := map[string]pollNote{}
	for _, p := range polls {
		byID[p.id] = p
	}
	if byID[jobA].progressed || byID[jobA].ceiling != 10*time.Second || byID[jobB].ceiling != time.Minute {
		t.Errorf("the notes are %+v: want the cancelling job put off for at most 10 s and the running one for a minute", polls)
	}
}

// ---- where the time of a step went ----------------------------------------------------------------------------------------------------------------------------------------------------

// recStore wraps the doubles' store so that recording a page takes time on the fake clock.
type recStore struct {
	*fstore
	now  *time.Time
	each time.Duration
}

func (s *recStore) RecordResults(ctx context.Context, id string, items []jobs.ResultItem) (jobs.RecordSummary, error) {
	*s.now = s.now.Add(s.each)
	return s.fstore.RecordResults(ctx, id, items)
}

func logRig(t *testing.T, level slog.Level, cfg Config, jobList ...jobs.EngineJob) (*rig, *bytes.Buffer) {
	t.Helper()
	r := newRig(t, cfg, jobList...)
	buf := &bytes.Buffer{}
	r.e.log = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: level}))
	return r, buf
}

func TestSlowStep_AStepOverTheLimitLogsTheJobTheStepTheDurationAndWhereTheTimeWent(t *testing.T) {
	r, buf := logRig(t, slog.LevelInfo, Config{}, ej(jobA, "m1", jobs.StatusCancelling))
	r.e.st = &recStore{fstore: r.st, now: r.now, each: 3 * time.Second}
	r.mod.cancel = func() error { *r.now = r.now.Add(7 * time.Second); return Wait("module 1 did not answer in time") }
	r.mod.observe = func(_ context.Context, fn func([]jobs.ResultItem) error) (Observation, error) {
		*r.now = r.now.Add(2 * time.Second) // the module's part of the walk
		for _, items := range [][]jobs.ResultItem{rowsAsItems(2), rowsAsItems(3)} {
			if err := fn(items); err != nil {
				return Observation{}, err
			}
		}
		return Observation{Complete: false, Total: 10, Terminal: 5}, nil
	}
	r.e.Tick(context.Background())
	out := buf.String()
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "a job step took longer than the slow-step limit") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no slow-step line in the log:\n%s", out)
	}
	for _, want := range []string{"level=INFO", "job=" + jobA, "module=m1", "step=cancelling", "status=cancelling", "duration_ms=15000", "limit_ms=5000", "progressed=true",
		"cancel 7s (failed: ", "observe 8s (pages 2, items 5, recorded 5, module 2s, store 6s, ok)"} {
		if !strings.Contains(line, want) {
			t.Errorf("the slow-step line lacks %q:\n%s", want, line)
		}
	}
	if strings.Contains(out, "the observe walk ended") {
		t.Errorf("the walk's own line is for the debug level, and the log is at info:\n%s", out)
	}
}

func TestSlowStep_AStepUnderTheLimitSaysNothingAtInfo_AndTheWalkIsAtDebug(t *testing.T) {
	r, buf := logRig(t, slog.LevelInfo, Config{}, ej(jobA, "m1", jobs.StatusCancelling))
	r.mod.cancel = func() error { *r.now = r.now.Add(2 * time.Second); return nil }
	r.e.Tick(context.Background())
	if strings.Contains(buf.String(), "slow-step") {
		t.Errorf("a step of 2 s was called slow:\n%s", buf.String())
	}
	// exactly the limit is not over it
	e, ebuf := logRig(t, slog.LevelInfo, Config{}, ej(jobA, "m1", jobs.StatusCancelling))
	e.mod.cancel = func() error { *e.now = e.now.Add(5 * time.Second); return nil }
	e.e.Tick(context.Background())
	if strings.Contains(ebuf.String(), "slow-step") {
		t.Errorf("a step of exactly 5 s was called slow:\n%s", ebuf.String())
	}
	// at the debug level the walk says its pages and its time, in numbers
	d, dbuf := logRig(t, slog.LevelDebug, Config{}, ej(jobA, "m1", jobs.StatusRunning))
	d.e.st = &recStore{fstore: d.st, now: d.now, each: time.Second}
	d.mod.observe = func(_ context.Context, fn func([]jobs.ResultItem) error) (Observation, error) {
		*d.now = d.now.Add(500 * time.Millisecond)
		_ = fn(rowsAsItems(4))
		return Observation{Terminal: 4}, nil
	}
	d.e.Tick(context.Background())
	out := dbuf.String()
	for _, want := range []string{"the observe walk ended", "job=" + jobA, "module=m1", "pages=1", "items=4", "recorded=4", "duration_ms=1500", "module_ms=500", "store_ms=1000", "failed=false"} {
		if !strings.Contains(out, want) {
			t.Errorf("the walk's debug line lacks %q:\n%s", want, out)
		}
	}
}

func TestSlowStep_AStepThatIsCutOffIsStillReportedWithTheReason(t *testing.T) {
	r, buf := logRig(t, slog.LevelInfo, Config{StepTimeout: time.Minute}, ej(jobA, "m1", jobs.StatusRunning))
	r.mod.observe = func(ctx context.Context, fn func([]jobs.ResultItem) error) (Observation, error) {
		*r.now = r.now.Add(time.Minute)
		return Observation{}, context.DeadlineExceeded
	}
	r.e.Tick(context.Background())
	out := buf.String()
	if !strings.Contains(out, "a job step took longer than the slow-step limit") || !strings.Contains(out, "step=running") || !strings.Contains(out, "observe 1m0s (pages 0, items 0, recorded 0, module 1m0s, store 0s, failed: timed out)") ||
		!strings.Contains(out, "why=") {
		t.Errorf("the cut-off step's line:\n%s", out)
	}
}

func rowsAsItems(n int) []jobs.ResultItem {
	out := make([]jobs.ResultItem, n)
	for i := range out {
		out[i] = jobs.ResultItem{ItemRef: rows(n)[i].ID}
	}
	return out
}
