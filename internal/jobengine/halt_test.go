package jobengine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/jobs"
)

// THE PANIC SWITCH AND THE KILL SWITCHES IN THE ENGINE (Phase 8 B1; halt.go). Every halt point has a paired control that fails when the property breaks: the same job with the switch off, and the same switch
// engaged for ANOTHER module, both do what the engine always did.

// fakeHalter is jobs.Halter over a set of halted modules; the answer can be changed between two calls.
type fakeHalter struct {
	mu     sync.Mutex
	halted map[string]string // module -> the switch that halts it
	onAsk  func(module string)
}

func haltedBy(by string, modules ...string) *fakeHalter {
	h := &fakeHalter{halted: map[string]string{}}
	for _, m := range modules {
		h.halted[m] = by
	}
	return h
}

func (h *fakeHalter) Halted(module string) (bool, string) {
	h.mu.Lock()
	by, ok := h.halted[module]
	cb := h.onAsk
	h.mu.Unlock()
	if cb != nil {
		cb(module)
	}
	return ok, by
}

func (h *fakeHalter) set(module, by string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if by == "" {
		delete(h.halted, module)
	} else {
		h.halted[module] = by
	}
}

// ---- starting --------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestHalted_AConfirmedJobOfAHaltedModuleIsNotStartedAndStaysWhereItIs(t *testing.T) {
	for _, by := range []string{"panic", "kill_m2"} {
		r := newRig(t, Config{}, ej(jobA, "m2", jobs.StatusConfirmed))
		r.st.pending = rows(3)
		r.e.halt = haltedBy(by, "m2")
		r.e.Tick(context.Background())
		if got := r.st.log.joined(); got != "EngineWork" {
			t.Errorf("%s: calls = %s, want only EngineWork (nothing is handed over, nothing is started, nothing is failed, nothing is expired)", by, got)
		}
		if len(r.st.pending) != 3 {
			t.Errorf("%s: %d rows still pending, want all 3", by, len(r.st.pending))
		}
		if s := r.e.Stats(); s.Halted != 1 || s.Refused != 0 || s.Unexpected != 0 {
			t.Errorf("%s: stats %+v, want one halted step and no failure", by, s)
		}
	}
	// THE CONTROLS: the same job with no switch starts; the same job with the kill switch of ANOTHER module starts; a scheduled job is judged the same way
	for name, h := range map[string]*fakeHalter{"no switch": nil, "another module's kill switch": haltedBy("kill_m1", "m1", "m3")} {
		r := newRig(t, Config{}, ej(jobA, "m2", jobs.StatusConfirmed))
		r.st.pending = rows(3)
		if h != nil {
			r.e.halt = h
		}
		r.e.Tick(context.Background())
		if r.st.log.count("Submit") != 1 || r.st.log.count("Start") != 1 || r.e.Stats().Halted != 0 {
			t.Errorf("%s: the job did not start: %v", name, r.st.log.list())
		}
	}
	js := newRig(t, Config{}, ej(jobA, "m1", jobs.StatusScheduled))
	js.st.pending = rows(2)
	js.e.halt = haltedBy("panic", "m1", "m2", "m3")
	js.e.Tick(context.Background())
	if js.st.log.joined() != "EngineWork" {
		t.Errorf("a scheduled job whose time came during a panic: %v", js.st.log.list())
	}
}

// A halt does not move the job's start deadline: a job past it expires, free, whether or not its module is halted (the user starts it again), and that is the documented consequence of a long halt.
func TestHalted_TheStartDeadlineStillRunsAndExpiresTheJobFree(t *testing.T) {
	j := ej(jobA, "m2", jobs.StatusConfirmed)
	j.DeadlinePassed = true
	r := newRig(t, Config{}, j)
	r.st.pending = rows(2)
	r.e.halt = haltedBy("panic", "m1", "m2", "m3")
	r.e.Tick(context.Background())
	if got := r.st.log.joined(); got != "EngineWork,Expire" {
		t.Errorf("calls = %s, want EngineWork,Expire: a halt never holds an expiry back", got)
	}
}

// ---- running --------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestHalted_ARunningJobIsHandedNoFurtherRowButIsStillObservedAndItsResultsRecorded(t *testing.T) {
	run := func(h *fakeHalter) *rig {
		r := newRig(t, Config{SettleEvery: -1, SubmitBatch: 2}, ej(jobA, "m2", jobs.StatusRunning))
		r.st.pending = rows(5)
		r.mod.observe = func(_ context.Context, fn func([]jobs.ResultItem) error) (Observation, error) {
			if err := fn([]jobs.ResultItem{{ItemRef: rows(1)[0].ID}}); err != nil { // an item the module finished: it must still be recorded
				return Observation{}, err
			}
			return Observation{Total: 5, Terminal: 1}, nil
		}
		if h != nil {
			r.e.halt = h
		}
		r.e.Tick(context.Background())
		return r
	}
	halted := run(haltedBy("kill_m2", "m2"))
	if halted.st.log.count("Submit") != 0 || halted.st.log.count("PendingRows") != 0 || len(halted.st.pending) != 5 {
		t.Errorf("a halted module was handed rows: %v, %d pending", halted.st.log.list(), len(halted.st.pending))
	}
	if len(halted.mod.observed) != 1 || len(halted.st.recorded) != 1 {
		t.Errorf("observed %d time(s), recorded %d page(s); want the module observed once and its item recorded (the in-flight work finishes and is reported once)", len(halted.mod.observed), len(halted.st.recorded))
	}
	if halted.st.log.count("NoteProgress") != 1 {
		t.Errorf("a recorded result is progress: %v", halted.st.log.list())
	}
	// THE CONTROLS: the same job with no switch, and with another module's switch, is handed the rest of its rows
	for name, h := range map[string]*fakeHalter{"no switch": nil, "another module's switch": haltedBy("kill_m3", "m3")} {
		r := run(h)
		if r.st.log.count("Submit") != 3 || len(r.st.pending) != 0 {
			t.Errorf("%s: %v, %d pending; want 3 batches and none left", name, r.st.log.list(), len(r.st.pending))
		}
	}
}

func TestHalted_ARunningJobWithRowsToHandOverDoesNotCompleteAndDoesNotFail(t *testing.T) {
	complete := func(h *fakeHalter) *rig {
		r := newRig(t, Config{SettleEvery: -1, StaleAfter: map[string]time.Duration{"m2": time.Hour}}, ej(jobA, "m2", jobs.StatusRunning))
		r.st.pending = rows(2)
		r.mod.observe = func(context.Context, func([]jobs.ResultItem) error) (Observation, error) {
			return Observation{Complete: true, Total: 3, Terminal: 3}, nil
		}
		r.st.fresh = []jobs.EngineJob{freshJob(5, 3, 2)} // five rows, three results, two never handed over
		if h != nil {
			r.e.halt = h
		}
		r.e.Tick(context.Background())
		return r
	}
	r := complete(haltedBy("panic", "m1", "m2", "m3"))
	for _, forbidden := range []string{"Complete", "Finish", "FailJob", "Expire", "Flag"} {
		if r.st.log.count(forbidden) != 0 {
			t.Errorf("a halted job with rows still to hand over called %s: %v", forbidden, r.st.log.list())
		}
	}
	// the control: the module's complete report with the rest of the rows handed over in the same step does not complete the job either (the rows are submitted, and the job is completed by a later look), and the halted
	// one differs from it only in that nothing is submitted
	c := complete(nil)
	if c.st.log.count("Submit") == 0 {
		t.Errorf("control: the unhalted job handed nothing over: %v", c.st.log.list())
	}
}

func TestHalted_AJobWaitingOnAHaltRaisesNoStaleEvent(t *testing.T) {
	last := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	tick := func(h *fakeHalter) *rig {
		j := ej(jobA, "m2", jobs.StatusRunning)
		j.LastProgressAt = &last
		r := newRig(t, Config{SettleEvery: -1, StaleAfter: map[string]time.Duration{"m2": 15 * time.Minute}}, j)
		*r.now = last.Add(2 * time.Hour)
		r.mod.observe = func(context.Context, func([]jobs.ResultItem) error) (Observation, error) {
			return Observation{Total: 5}, nil
		}
		if h != nil {
			r.e.halt = h
		}
		r.e.Tick(context.Background())
		return r
	}
	if r := tick(haltedBy("panic", "m2")); r.st.log.count("AlertStale(15m0s)") != 0 {
		t.Errorf("a job waiting on a halt was called stale: %v", r.st.log.list())
	}
	if r := tick(nil); r.st.log.count("AlertStale(15m0s)") != 1 { // THE CONTROL: the same job with no switch is stale, so the check above can fail
		t.Errorf("control: the same quiet job with no switch raised no stale event: %v", r.st.log.list())
	}
}

// A switch thrown while the batches go stops the NEXT batch (submitRest asks between two batches), and what was handed over is stamped.
func TestHalted_ASwitchThrownBetweenTwoBatchesStopsTheNextOne(t *testing.T) {
	r := newRig(t, Config{SettleEvery: -1, SubmitBatch: 2}, ej(jobA, "m2", jobs.StatusRunning))
	r.st.pending = rows(6)
	h := haltedBy("panic") // no module halted at first
	thrown := false
	r.e.halt = h
	r.mod.submit = func(_ context.Context, rs []jobs.EngineRow) (SubmitResult, error) {
		if !thrown {
			thrown = true
			h.set("m2", "panic") // the administrator throws the switch while the first batch is at the module
		}
		out := SubmitResult{}
		for _, row := range rs {
			out.Accepted = append(out.Accepted, row.ID)
		}
		return out, nil
	}
	r.e.Tick(context.Background())
	if r.st.log.count("Submit") != 1 || len(r.st.pending) != 4 || r.st.log.count("MarkSubmitted") != 1 {
		t.Errorf("%v, %d pending; want ONE batch handed over and stamped (the module holds it) and the other four rows left for the release", r.st.log.list(), len(r.st.pending))
	}
	h.set("m2", "")
	r.e.Tick(context.Background())
	if len(r.st.pending) != 0 {
		t.Errorf("after the release %d rows are still pending: the resume hands over exactly the rest", len(r.st.pending))
	}
}

// ---- what a halt never holds back -------------------------------------------------------------------------------------------------------------------------------------------------------

func TestHalted_ACancelACompletionAnExpiryAndTheRepairOfAnEndedJobAreNeverHeldBack(t *testing.T) {
	all := haltedBy("panic", "m1", "m2", "m3")
	cancelling := newRig(t, Config{}, ej(jobA, "m2", jobs.StatusCancelling))
	cancelling.e.halt = all
	cancelling.e.Tick(context.Background())
	if len(cancelling.mod.observed) != 1 || !strings.Contains(cancelling.st.log.joined(), "EngineWork") || cancelling.st.log.count("Cancel") != 1 {
		t.Errorf("cancelling during a panic: the module was asked to cancel %d time(s), observed %d time(s): %v", cancelling.st.log.count("Cancel"), len(cancelling.mod.observed), cancelling.st.log.list())
	}
	completing := newRig(t, Config{}, ej(jobA, "m2", jobs.StatusCompleting))
	completing.e.halt = all
	completing.e.Tick(context.Background())
	if completing.st.log.count("Finish") != 1 {
		t.Errorf("completing during a panic: %v", completing.st.log.list())
	}
	ended := newRig(t, Config{}, ej(jobA, "m2", jobs.StatusSucceeded))
	ended.e.halt = all
	ended.e.Tick(context.Background())
	if ended.st.log.count("Release") != 1 {
		t.Errorf("the repair of an ended job during a panic: %v", ended.st.log.list())
	}
	jp := ej(jobA, "m2", jobs.StatusPaused)
	jp.PausedFrom, jp.DeadlinePassed = jobs.StatusScheduled, true
	paused := newRig(t, Config{}, jp)
	paused.e.halt = all
	paused.e.Tick(context.Background())
	if paused.st.log.count("Expire") != 1 {
		t.Errorf("a paused job past its deadline during a panic: %v", paused.st.log.list())
	}
	// a job paused while running is still told to hold, and still observed
	pr := ej(jobA, "m2", jobs.StatusPaused)
	pr.PausedFrom = jobs.StatusRunning
	pausedRunning := newRig(t, Config{}, pr)
	pausedRunning.e.halt = all
	pausedRunning.e.Tick(context.Background())
	if len(pausedRunning.mod.observed) == 0 {
		t.Errorf("a job paused while running was not observed during a panic")
	}
	if s := cancelling.e.Stats(); s.Halted != 0 {
		t.Errorf("a cancel was counted as a halted step: %+v", s)
	}
}

// ---- how soon a released module starts again ---------------------------------------------------------------------------------------------------------------------------------------

func TestHalted_AJobWaitingOnAHaltIsLookedAtAgainWithinTheHaltedPollNotTheFullBackoff(t *testing.T) {
	cfg := Config{BackoffCap: 60 * time.Second, HaltedPoll: 5 * time.Second, StaleAfter: map[string]time.Duration{"m2": time.Hour}}
	poll := func(status string, h *fakeHalter) pollNote {
		r := newRig(t, cfg, ej(jobA, "m2", status))
		r.st.pending = rows(2)
		if h != nil {
			r.e.halt = h
		}
		r.e.Tick(context.Background())
		if len(r.st.polls) != 1 {
			t.Fatalf("%s: %d poll notes, want one", status, len(r.st.polls))
		}
		return r.st.polls[0]
	}
	for _, status := range []string{jobs.StatusConfirmed, jobs.StatusScheduled} {
		if n := poll(status, haltedBy("panic", "m2")); n.progressed || n.ceiling != 5*time.Second || n.base > n.ceiling {
			t.Errorf("%s waiting on a halt: note %+v, want no progress and a ceiling of 5 s", status, n)
		}
		// THE CONTROL: with no switch, the same job that makes no progress (a module that holds nothing) has the full ceiling
		if n := poll(status, nil); n.ceiling != 60*time.Second {
			t.Errorf("%s with no switch: ceiling %s, want the backoff's own", status, n.ceiling)
		}
	}
	// a cancelling job is never given the halted cap (it has its own: a sixth of the cancel target), and a switched-off backoff stays off
	if n := poll(jobs.StatusCancelling, haltedBy("panic", "m2")); n.ceiling != DefaultCancelTarget/6 {
		t.Errorf("a cancelling job was given the halted poll: %+v", n)
	}
	off := newRig(t, Config{BackoffCap: -1, HaltedPoll: 5 * time.Second}, ej(jobA, "m2", jobs.StatusConfirmed))
	off.st.pending = rows(1)
	off.e.halt = haltedBy("panic", "m2")
	off.e.Tick(context.Background())
	if n := off.st.polls[0]; n.base != 0 || n.ceiling != 0 {
		t.Errorf("a switched-off backoff was switched on by a halt: %+v", n)
	}
}

func TestHaltedBackoff_NeverLengthensAndNeverSwitchesOnWhatIsOff(t *testing.T) {
	c := Config{HaltedPoll: 5 * time.Second}
	for _, tc := range []struct{ base, ceil, wantBase, wantCeil time.Duration }{
		{1500 * time.Millisecond, 60 * time.Second, 1500 * time.Millisecond, 5 * time.Second},
		{10 * time.Second, 60 * time.Second, 5 * time.Second, 5 * time.Second}, // a base above the cap is cut with it
		{time.Second, 3 * time.Second, time.Second, 3 * time.Second},           // a ceiling already below the cap stays
		{0, 0, 0, 0}, // the backoff is off
	} {
		if b, cl := c.haltedBackoff(tc.base, tc.ceil); b != tc.wantBase || cl != tc.wantCeil {
			t.Errorf("haltedBackoff(%s, %s) = (%s, %s), want (%s, %s)", tc.base, tc.ceil, b, cl, tc.wantBase, tc.wantCeil)
		}
	}
	if _, err := (Config{HaltedPoll: -time.Second}).withDefaults(); err == nil {
		t.Error("a negative HaltedPoll was accepted")
	}
	if c, err := (Config{}).withDefaults(); err != nil || c.HaltedPoll != DefaultHaltedPoll {
		t.Errorf("the default HaltedPoll = %s, %v, want %s", c.HaltedPoll, err, DefaultHaltedPoll)
	}
}

// An engine given no switches halts nothing: the whole of the rest of this package's tests run that way.
func TestHalted_AnEngineWithNoSwitchesHaltsNothing(t *testing.T) {
	r := newRig(t, Config{}, ej(jobA, "m1", jobs.StatusConfirmed))
	r.st.pending = rows(2)
	if halted, _ := r.e.halted("m1"); halted {
		t.Fatal("an engine with no switches reported a module halted")
	}
	r.e.Tick(context.Background())
	if r.st.log.count("Submit") != 1 {
		t.Errorf("%v", r.st.log.list())
	}
}
