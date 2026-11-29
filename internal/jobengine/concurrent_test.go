package jobengine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/jobs"
)

// Phase 8 chunk E1: the engine runs several jobs' steps at once (Config.StepConcurrency, concurrent.go). Everything here is proved without a database, with a module whose steps can be held inside it and a store
// that says when a step ended, and every claim of concurrency is FORCED, never hoped for: a barrier that opens only when all the steps it names are inside the module at once, a step that is released by the
// test only after another job's step has ended, a slot pool filled by the test. Where the property is that something does NOT happen, the paired control is the same arrangement with the property switched off
// (one step at a time), and the one wait that is a deadline (a context that ends a step which can never finish) bounds how long the engine of the control gets to do the wrong thing, never the verdict.
//
// Not proved here, and said so: the race detector (go test -race needs cgo; the go workflow runs it on the runner and every double below is written to be clean under it), and the engine against a database with
// real statements and a real module (tests/harness: the `jobs` and `load` scopes run the engine at the dial's default of 4).

const ccWait = 10 * time.Second // how long a test waits for something that MUST happen before it calls the engine stuck

// ---- the doubles ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// ccBarrier opens when `want` callers have arrived; a caller waits for it or for its context.
type ccBarrier struct {
	mu         sync.Mutex
	want, here int
	open       chan struct{}
}

func newCCBarrier(n int) *ccBarrier { return &ccBarrier{want: n, open: make(chan struct{})} }

func (b *ccBarrier) wait(ctx context.Context) error {
	b.mu.Lock()
	b.here++
	if b.here == b.want {
		close(b.open)
	}
	b.mu.Unlock()
	select {
	case <-b.open:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ccMod is a Module whose Observe is where a step spends its time: it counts the steps inside it (in all and per job), keeps the order in which they entered and left, and can hold a job's step until the test
// says so, until a barrier opens or until the step's context ends. Safe for concurrent use.
type ccMod struct {
	mu        sync.Mutex
	inside    map[string]int
	insideMax map[string]int
	nowIn     int
	maxIn     int
	entered   map[string]int
	left      map[string]int
	events    []string // "<job>+" when a step went in, "<job>-" when it came out, in order
	arrivals  map[string]chan struct{}

	hold    map[string]chan struct{} // a job's step stays inside until its channel is closed (or its context ends)
	panicOn map[string]bool
	failOn  map[string]error
	hang    map[string]bool // a job's step stays inside until its context ends
	obs     map[string]Observation
	barrier *ccBarrier
	linger  chan struct{} // when a held step's context ends the step stays inside until this is closed
}

func newCCMod() *ccMod {
	return &ccMod{inside: map[string]int{}, insideMax: map[string]int{}, entered: map[string]int{}, left: map[string]int{}, arrivals: map[string]chan struct{}{},
		hold: map[string]chan struct{}{}, panicOn: map[string]bool{}, failOn: map[string]error{}, hang: map[string]bool{}, obs: map[string]Observation{}}
}

func (m *ccMod) arrivalChan(id string) chan struct{} {
	if c, ok := m.arrivals[id]; ok {
		return c
	}
	c := make(chan struct{}, 4096)
	m.arrivals[id] = c
	return c
}

// arrivals is the channel that gets one value every time a step of the job goes into the module.
func (m *ccMod) arrived(id string) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.arrivalChan(id)
}

// holdJob keeps every step of the job inside the module until the returned function is called.
func (m *ccMod) holdJob(id string) (release func()) {
	ch := make(chan struct{})
	m.mu.Lock()
	m.hold[id] = ch
	m.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

func (m *ccMod) enter(id string) {
	m.mu.Lock()
	m.inside[id]++
	m.insideMax[id] = max(m.insideMax[id], m.inside[id])
	m.nowIn++
	m.maxIn = max(m.maxIn, m.nowIn)
	m.entered[id]++
	m.events = append(m.events, id+"+")
	c := m.arrivalChan(id)
	m.mu.Unlock()
	select {
	case c <- struct{}{}:
	default:
	}
}

func (m *ccMod) leave(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inside[id]--
	m.nowIn--
	m.left[id]++
	m.events = append(m.events, id+"-")
}

func (m *ccMod) Observe(ctx context.Context, j jobs.EngineJob, fn func([]jobs.ResultItem) error) (Observation, error) {
	m.enter(j.ID)
	defer m.leave(j.ID)
	m.mu.Lock()
	hold, held := m.hold[j.ID]
	doPanic, failure, hang, barrier, linger, obs := m.panicOn[j.ID], m.failOn[j.ID], m.hang[j.ID], m.barrier, m.linger, m.obs[j.ID]
	m.mu.Unlock()
	if doPanic {
		panic("the module blew up inside a step")
	}
	if barrier != nil {
		if err := barrier.wait(ctx); err != nil {
			return Observation{}, err
		}
	}
	if held {
		select {
		case <-hold:
		case <-ctx.Done():
			if linger != nil {
				<-linger
			}
			return Observation{}, ctx.Err()
		}
	}
	if hang {
		<-ctx.Done()
		return Observation{}, ctx.Err()
	}
	return obs, failure
}

func (m *ccMod) Submit(context.Context, jobs.EngineJob, []jobs.EngineRow) (SubmitResult, error) {
	return SubmitResult{}, nil
}
func (m *ccMod) Cancel(context.Context, jobs.EngineJob) error { return nil }
func (m *ccMod) Pause(context.Context, jobs.EngineJob) error  { return nil }
func (m *ccMod) Resume(context.Context, jobs.EngineJob) error { return nil }

var _ Module = (*ccMod)(nil)

func (m *ccMod) maxAtOnce() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.maxIn
}

func (m *ccMod) maxOfJob(id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.insideMax[id]
}

func (m *ccMod) enteredCount(id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entered[id]
}

func (m *ccMod) totals() (entered, left int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range m.entered {
		entered += n
	}
	for _, n := range m.left {
		left += n
	}
	return entered, left
}

func (m *ccMod) eventList() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.events...)
}

// firstAt is the position of the first event with this name, -1 when there is none.
func firstAt(events []string, name string) int {
	for i, e := range events {
		if e == name {
			return i
		}
	}
	return -1
}

// ccStore is the engine's store for these tests: the fake of engine_test.go (whose calls a step makes are all safe to make at once while nobody changes its fields), with a work list the test can change under a
// running engine, a count of the reads, and a signal per job when a step of it reached its last call (the note of what came of it).
type ccStore struct {
	*fstore
	wmu     sync.Mutex
	list    []jobs.EngineJob
	reads   chan struct{} // one value per EngineWork
	emu     sync.Mutex
	endings map[string]chan struct{}
}

var _ store = (*ccStore)(nil)

func (s *ccStore) EngineWork(ctx context.Context, limit int) ([]jobs.EngineJob, error) {
	s.log.add("EngineWork")
	select {
	case s.reads <- struct{}{}:
	default:
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return append([]jobs.EngineJob(nil), s.list...), nil
}

func (s *ccStore) setWork(list ...jobs.EngineJob) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.list = list
}

func (s *ccStore) endingChan(id string) chan struct{} {
	s.emu.Lock()
	defer s.emu.Unlock()
	c, ok := s.endings[id]
	if !ok {
		c = make(chan struct{}, 4096)
		s.endings[id] = c
	}
	return c
}

// ended gets one value every time a step of the job reached the note of what came of it: the last call a step makes.
func (s *ccStore) ended(id string) <-chan struct{} { return s.endingChan(id) }

func (s *ccStore) NotePoll(ctx context.Context, id, status string, progressed bool, base, ceiling time.Duration) (bool, error) {
	ok, err := s.fstore.NotePoll(ctx, id, status, progressed, base, ceiling)
	select {
	case s.endingChan(id) <- struct{}{}:
	default:
	}
	return ok, err
}

func ccJob(n int) string { return fmt.Sprintf("cccccccc-0000-4000-8000-%012d", n) }

func ccRunning(n int) jobs.EngineJob    { return ej(ccJob(n), "m1", jobs.StatusRunning) }
func ccCancelling(n int) jobs.EngineJob { return ej(ccJob(n), "m1", jobs.StatusCancelling) }

// newCCRig builds an engine over the doubles. The clock is a constant, so nothing here reads a field another goroutine writes; SettleEvery is negative so that every step of a running job goes into the module.
func newCCRig(t *testing.T, cfg Config, mod *ccMod, list ...jobs.EngineJob) (*Engine, *ccStore) {
	t.Helper()
	st := &ccStore{fstore: newFstore(), list: list, reads: make(chan struct{}, 8192), endings: map[string]chan struct{}{}}
	at := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	if cfg.SettleEvery == 0 {
		cfg.SettleEvery = -1
	}
	e, err := newEngine(st, stubMods{m: mod}, gateFn(func() bool { return true }), nil, func() time.Time { return at }, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e, st
}

func goRun(e *Engine, ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = e.Run(ctx)
	}()
	return done
}

// within waits for a channel for ccWait and fails the test, saying what it was waiting for.
func within(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(ccWait):
		t.Fatalf("timed out after %s waiting for %s", ccWait, what)
	}
}

// stepRunning says whether the engine holds a step of the job in flight.
func stepRunning(e *Engine, id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.inflight[id]
	return ok
}

// ---- one at a time, and several at once ----------------------------------------------------------------------------------------------------------------------------------------------------

func TestStepConcurrency_OneOrZeroRunsTheStepsStrictlyOneAfterTheOtherInTheOrderOfTheWork(t *testing.T) {
	for _, n := range []int{0, 1} {
		mod := newCCMod()
		e, _ := newCCRig(t, Config{StepConcurrency: n}, mod, ccRunning(1), ccRunning(2), ccRunning(3))
		e.Tick(context.Background())
		want := []string{ccJob(1) + "+", ccJob(1) + "-", ccJob(2) + "+", ccJob(2) + "-", ccJob(3) + "+", ccJob(3) + "-"}
		if got := mod.eventList(); !reflect.DeepEqual(got, want) {
			t.Errorf("StepConcurrency %d: the module saw %v, want every step to end before the next begins: %v", n, got, want)
		}
		if mod.maxAtOnce() != 1 || e.Stats().Steps != 3 {
			t.Errorf("StepConcurrency %d: %d steps at once, %d steps run, want 1 and 3", n, mod.maxAtOnce(), e.Stats().Steps)
		}
		if e.general != nil || e.lane != nil {
			t.Errorf("StepConcurrency %d built slots: the one-at-a-time engine has none, so it cannot differ from the engine that was", n)
		}
	}
}

func TestTick_ThreeStepsOfThreeJobsAreInsideTheModuleAtOnceWhenThreeAreAllowed(t *testing.T) {
	mod := newCCMod()
	mod.barrier = newCCBarrier(3) // it opens only when all three are inside at the same time
	e, _ := newCCRig(t, Config{StepConcurrency: 3}, mod, ccRunning(1), ccRunning(2), ccRunning(3))
	ctx, cancel := context.WithTimeout(context.Background(), ccWait)
	defer cancel()
	e.Tick(ctx) // returns when the three steps have ended; a sequential engine would sit in the first step until ctx ends
	if ctx.Err() != nil {
		t.Fatalf("Tick ran until its context ended: the three steps were never in the module together (the barrier waits for all three)")
	}
	if mod.maxAtOnce() != 3 {
		t.Errorf("%d steps were inside the module at once, want exactly 3 (the barrier forced three, the slots allow no more)", mod.maxAtOnce())
	}
	if entered, left := mod.totals(); entered != 3 || left != 3 {
		t.Errorf("%d steps entered and %d left, want 3 and 3 (Tick is synchronous: it returns when every step it started has ended)", entered, left)
	}
	if e.stepsRunning() != 0 || len(e.general) != 0 || len(e.lane) != 0 || e.Stats().Steps != 3 {
		t.Errorf("after Tick: %d steps marked, %d general and %d lane slots held, %d steps counted", e.stepsRunning(), len(e.general), len(e.lane), e.Stats().Steps)
	}
}

func TestTick_TheSameBarrierAtOneStepAtATimeNeverGetsThreeStepsInsideTogether(t *testing.T) {
	// the paired control of the test above: the same jobs, the same module, the one-at-a-time engine. The first step waits for two companions that cannot come; the context ends it (that deadline bounds the
	// wait of an engine that is doing what it should, it does not decide the verdict: one step at a time can never put two inside).
	mod := newCCMod()
	mod.barrier = newCCBarrier(3)
	e, _ := newCCRig(t, Config{StepConcurrency: 1}, mod, ccRunning(1), ccRunning(2), ccRunning(3))
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	e.Tick(ctx)
	if mod.maxAtOnce() != 1 {
		t.Errorf("%d steps were inside the module together with StepConcurrency 1, want 1", mod.maxAtOnce())
	}
	if entered, _ := mod.totals(); entered != 1 {
		t.Errorf("%d steps went in, want only the first (the others wait their turn, and the context ended the pass)", entered)
	}
}

func TestTick_NeverMoreStepsThanTheSlotsAreInsideTogether_AndEverySlotIsUsed(t *testing.T) {
	const n = 3
	mod := newCCMod()
	mod.barrier = newCCBarrier(n) // the first three steps are forced to overlap; the five after them run as slots come free
	jobList := make([]jobs.EngineJob, 0, 8)
	for i := 1; i <= 8; i++ {
		jobList = append(jobList, ccRunning(i))
	}
	e, _ := newCCRig(t, Config{StepConcurrency: n}, mod, jobList...)
	ctx, cancel := context.WithTimeout(context.Background(), ccWait)
	defer cancel()
	e.Tick(ctx)
	if ctx.Err() != nil {
		t.Fatal("Tick did not finish: the first three steps never met at the barrier")
	}
	entered, left := mod.totals()
	if mod.maxAtOnce() != n || entered != 8 || left != 8 || e.Stats().Steps != 8 {
		t.Errorf("at most %d steps at once (want %d), %d entered, %d left, %d steps counted (want 8): every due job gets its step in the pass, N at a time", mod.maxAtOnce(), n, entered, left, e.Stats().Steps)
	}
	if cap(e.general) != n || cap(e.lane) != cancelLaneSlots {
		t.Errorf("the pools hold %d general and %d lane slots, want %d and %d", cap(e.general), cap(e.lane), n, cancelLaneSlots)
	}
}

// ---- Run is continuous ---------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestRun_AJobIsNotKeptWaitingByAnotherJobsLongStep(t *testing.T) {
	mod := newCCMod()
	releaseA := mod.holdJob(ccJob(1))
	e, st := newCCRig(t, Config{StepConcurrency: 2, Tick: time.Millisecond}, mod, ccRunning(1), ccRunning(2))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := goRun(e, ctx)

	within(t, "job 1's step to be inside the module", mod.arrived(ccJob(1)))
	// FORCED: job 1's step is held until this test lets it go, and the test does that only after job 2's step has ended. An engine that waited for job 1's step before it looked at job 2 would sit here until
	// the deadline.
	within(t, "job 2's step to END while job 1's step is still held inside the module", st.ended(ccJob(2)))
	if !stepRunning(e, ccJob(1)) {
		t.Error("job 1's step is no longer running although the test has not released it")
	}
	releaseA()
	cancel()
	within(t, "Run to return", done)
	ev := mod.eventList()
	if firstAt(ev, ccJob(2)+"-") < 0 || firstAt(ev, ccJob(2)+"-") > firstAt(ev, ccJob(1)+"-") {
		t.Errorf("job 2's step did not end before job 1's came out: %v", ev)
	}
}

func TestRun_AtOneAtATimeTheSecondJobWaitsForTheFirstJobsStep(t *testing.T) {
	// the paired control of the test above: the same two jobs, the one-at-a-time engine
	mod := newCCMod()
	releaseA := mod.holdJob(ccJob(1))
	e, st := newCCRig(t, Config{StepConcurrency: 1, Tick: time.Millisecond}, mod, ccRunning(1), ccRunning(2))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := goRun(e, ctx)

	within(t, "job 1's step to be inside the module", mod.arrived(ccJob(1)))
	if n := mod.enteredCount(ccJob(2)); n != 0 {
		t.Errorf("job 2's step went into the module while job 1's was held: %d", n)
	}
	releaseA()
	within(t, "job 2's step to end once job 1's was released", st.ended(ccJob(2)))
	cancel()
	within(t, "Run to return", done)
	ev := mod.eventList()
	if a, b := firstAt(ev, ccJob(1)+"-"), firstAt(ev, ccJob(2)+"+"); a < 0 || b < 0 || a > b {
		t.Errorf("job 2's step began before job 1's step came out: %v", ev)
	}
}

func TestRun_AJobIsNeverSteppedTwiceAtOnce_AndTheTicksThatSawItDueAgainSkippedIt(t *testing.T) {
	mod := newCCMod()
	releaseA := mod.holdJob(ccJob(1))
	e, st := newCCRig(t, Config{StepConcurrency: 3, Tick: time.Millisecond}, mod, ccRunning(1))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := goRun(e, ctx)

	within(t, "job 1's step to be inside the module", mod.arrived(ccJob(1)))
	// the store lists job 1 as due at every read (its step has not ended, so nothing moved its next poll): let five more passes read the work while the step is held. The fifth read is the start of a pass, so
	// the four before it have run their dispatch to the end, and each of them found job 1 due with its step running.
	for len(st.reads) > 0 {
		<-st.reads
	}
	for range 5 {
		within(t, "another pass to read the work", st.reads)
	}
	if got := e.Stats().Skipped; got < 4 {
		t.Errorf("%d skips, want at least 4: the passes that found job 1 due while its step ran did not skip it (they started a second step, or did not look)", got)
	}
	if n := mod.enteredCount(ccJob(1)); n != 1 || mod.maxOfJob(ccJob(1)) != 1 {
		t.Errorf("job 1's step went into the module %d times with %d inside at once, want exactly one", n, mod.maxOfJob(ccJob(1)))
	}
	releaseA()
	// and once the step has ended the job is stepped again (the mark is gone: a skip is never a forgotten job)
	within(t, "job 1 to be stepped a second time after its first step ended", st.ended(ccJob(1)))
	within(t, "job 1's second step", mod.arrived(ccJob(1)))
	cancel()
	within(t, "Run to return", done)
	if mod.maxOfJob(ccJob(1)) != 1 {
		t.Errorf("job 1 had %d steps inside the module at once, want 1", mod.maxOfJob(ccJob(1)))
	}
}

func TestTheDoubleStepDetector_SeesTwoStepsOfOneJobWhenNothingStopsThem(t *testing.T) {
	// the control of the test above: its claim is "never more than one step of a job at once", which is only worth something if the module's count CAN see two. Here the engine's own guard is bypassed (the
	// two steps are started straight, as an engine without the in-flight set would start them) and a barrier forces both inside at once.
	mod := newCCMod()
	mod.barrier = newCCBarrier(2)
	e, _ := newCCRig(t, Config{StepConcurrency: 2}, mod)
	ctx, cancel := context.WithTimeout(context.Background(), ccWait)
	defer cancel()
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.safely(ctx, ccRunning(1))
		}()
	}
	wg.Wait()
	if got := mod.maxOfJob(ccJob(1)); got != 2 {
		t.Errorf("two unguarded steps of one job put %d inside the module together, want 2: the detector cannot see a double step", got)
	}
}

func TestStartStep_AJobWhoseStepEndedAfterTheWorkWasReadIsNotSteppedOnThatReading(t *testing.T) {
	mod := newCCMod()
	e, _ := newCCRig(t, Config{StepConcurrency: 2}, mod)
	ctx := context.Background()
	var wg sync.WaitGroup

	readSeq := e.stepSeq.Load() // a pass notes it before it reads the work
	if !e.startStep(ctx, ccRunning(1), readSeq, &wg, true) {
		t.Fatal("the first step was not started")
	}
	wg.Wait() // the step has ended: after the reading, so the reading holds the job as it was BEFORE that step
	if e.startStep(ctx, ccRunning(1), readSeq, &wg, true) {
		t.Error("the job was stepped again on a reading that is older than its last step")
	}
	wg.Wait()
	if n := mod.enteredCount(ccJob(1)); n != 1 || e.Stats().Skipped != 1 {
		t.Errorf("%d steps went in and %d skips were counted, want 1 and 1", n, e.Stats().Skipped)
	}
	// the control: a reading taken after the step ended is current, and the job is stepped
	if !e.startStep(ctx, ccRunning(1), e.stepSeq.Load(), &wg, true) {
		t.Error("the job was not stepped on a reading taken after its last step ended")
	}
	wg.Wait()
	if n := mod.enteredCount(ccJob(1)); n != 2 {
		t.Errorf("%d steps went in, want 2", n)
	}
}

func TestPass_TheMemoryOfEndedStepsDoesNotGrow(t *testing.T) {
	mod := newCCMod()
	e, st := newCCRig(t, Config{StepConcurrency: 3}, mod, ccRunning(1), ccRunning(2), ccRunning(3))
	e.Tick(context.Background())
	if len(e.endedAt) != 3 {
		t.Fatalf("the engine remembers %d ended steps after a pass over three jobs, want 3 (the control: the memory is used)", len(e.endedAt))
	}
	st.setWork() // nothing is due now: the next pass forgets every step that ended before it read
	e.Tick(context.Background())
	if len(e.endedAt) != 0 || len(e.inflight) != 0 {
		t.Errorf("after a pass that read after every step had ended: %d ended steps and %d running steps remembered, want 0 and 0", len(e.endedAt), len(e.inflight))
	}
	// the one-at-a-time engine keeps no such memory at all
	seq, _ := newCCRig(t, Config{StepConcurrency: 1}, newCCMod(), ccRunning(1), ccRunning(2))
	seq.Tick(context.Background())
	if len(seq.endedAt) != 0 || len(seq.inflight) != 0 {
		t.Errorf("the sequential engine remembers %d ended steps and %d running steps after a pass, want 0 and 0", len(seq.endedAt), len(seq.inflight))
	}
}

// ---- the cancel lane -----------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestRun_ACancellingJobStartsAndEndsWhileEveryGeneralSlotIsHeld(t *testing.T) {
	mod := newCCMod()
	release1, release2 := mod.holdJob(ccJob(1)), mod.holdJob(ccJob(2))
	e, st := newCCRig(t, Config{StepConcurrency: 2, Tick: time.Millisecond}, mod, ccRunning(1), ccRunning(2))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := goRun(e, ctx)

	within(t, "job 1's step to be held inside the module", mod.arrived(ccJob(1)))
	within(t, "job 2's step to be held inside the module", mod.arrived(ccJob(2)))
	// both general slots are now held by steps that cannot end until this test lets them: a third job's step has no general slot to take. A cancelling job is due now.
	st.setWork(ccRunning(1), ccRunning(2), ccCancelling(3))
	within(t, "the cancelling job's step to END while both general slots are held", st.ended(ccJob(3)))
	if len(e.general) != cap(e.general) || !stepRunning(e, ccJob(1)) || !stepRunning(e, ccJob(2)) {
		t.Errorf("the general pool holds %d of %d slots and the two held steps are running=%v/%v: the cancel did not run beside full general slots", len(e.general), cap(e.general),
			stepRunning(e, ccJob(1)), stepRunning(e, ccJob(2)))
	}
	release1()
	release2()
	cancel()
	within(t, "Run to return", done)
	ev := mod.eventList()
	if k := firstAt(ev, ccJob(3)+"-"); k < 0 || k > firstAt(ev, ccJob(1)+"-") || k > firstAt(ev, ccJob(2)+"-") {
		t.Errorf("the cancelling job's step did not end before the two held steps came out: %v", ev)
	}
}

func TestRun_AtOneAtATimeACancelWaitsBehindTheStepInFrontOfIt(t *testing.T) {
	// the paired control of the test above: one step at a time has no lane, so a cancel is behind whatever step is running
	mod := newCCMod()
	release1 := mod.holdJob(ccJob(1))
	e, st := newCCRig(t, Config{StepConcurrency: 1, Tick: time.Millisecond}, mod, ccRunning(1), ccCancelling(2))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := goRun(e, ctx)

	within(t, "job 1's step to be held inside the module", mod.arrived(ccJob(1)))
	if n := mod.enteredCount(ccJob(2)); n != 0 {
		t.Errorf("the cancelling job's step went in while the step in front of it was held: %d", n)
	}
	release1()
	within(t, "the cancelling job's step to end once the first was released", st.ended(ccJob(2)))
	cancel()
	within(t, "Run to return", done)
	ev := mod.eventList()
	if a, b := firstAt(ev, ccJob(1)+"-"), firstAt(ev, ccJob(2)+"+"); a < 0 || b < 0 || a > b {
		t.Errorf("the cancelling job's step began before the held step came out: %v", ev)
	}
}

func TestCancelFirst_IsAStablePartitionOfTheWork(t *testing.T) {
	work := []jobs.EngineJob{ccRunning(1), ccCancelling(2), ccRunning(3), ccCancelling(4), ccRunning(5)}
	ids := func(l []jobs.EngineJob) []string {
		var out []string
		for _, j := range l {
			out = append(out, j.ID)
		}
		return out
	}
	want := []string{ccJob(2), ccJob(4), ccJob(1), ccJob(3), ccJob(5)}
	if got := ids(cancelFirst(work)); !reflect.DeepEqual(got, want) {
		t.Errorf("cancelFirst gave %v, want the cancelling jobs first and every group in the order the store gave: %v", got, want)
	}
	if got := ids(work); !reflect.DeepEqual(got, []string{ccJob(1), ccJob(2), ccJob(3), ccJob(4), ccJob(5)}) {
		t.Errorf("cancelFirst changed the work it was given: %v", got)
	}
	// the control: with nothing cancelling the order is exactly the store's
	plain := []jobs.EngineJob{ccRunning(3), ccRunning(1), ccRunning(2)}
	if got := ids(cancelFirst(plain)); !reflect.DeepEqual(got, ids(plain)) {
		t.Errorf("cancelFirst reordered work with no cancelling job: %v", got)
	}
}

func TestTick_ACancelIsStartedBeforeThePassWaitsForAGeneralSlot(t *testing.T) {
	mod := newCCMod()
	// a running job is listed BEFORE the cancelling one, and every general slot is held (the test fills the pool itself)
	e, st := newCCRig(t, Config{StepConcurrency: 2}, mod, ccRunning(1), ccCancelling(2))
	e.general <- struct{}{}
	e.general <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), ccWait)
	defer cancel()
	ticked := make(chan struct{})
	go func() {
		defer close(ticked)
		e.Tick(ctx)
	}()
	within(t, "the cancelling job's step to END while the running job listed before it still waits for a general slot", st.ended(ccJob(2)))
	if n := mod.enteredCount(ccJob(1)); n != 0 {
		t.Errorf("the running job's step went in with no general slot free: %d", n)
	}
	<-e.general // a general slot comes free: the waiting job takes it and the pass can end
	within(t, "Tick to return once a slot was free", ticked)
	if n := mod.enteredCount(ccJob(1)); n != 1 || e.Stats().Steps != 2 {
		t.Errorf("the running job's step went in %d times and %d steps were counted, want 1 and 2: every due job gets its step in the pass", n, e.Stats().Steps)
	}
}

func TestStartSteps_WithoutTheCancelFirstOrderACancelWaitsBehindTheJobThatWaitsForASlot(t *testing.T) {
	// the paired control of the test above: the same pool, the same two jobs, in the order the store gave them and not partitioned. The loop blocks on the running job's slot and never reaches the cancel.
	mod := newCCMod()
	e, _ := newCCRig(t, Config{StepConcurrency: 2}, mod)
	e.general <- struct{}{}
	e.general <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	e.startSteps(ctx, []jobs.EngineJob{ccRunning(1), ccCancelling(2)}, 0, &wg, true)
	wg.Wait()
	if n := mod.enteredCount(ccJob(2)); n != 0 {
		t.Errorf("the cancelling job's step went in behind a job that is waiting for a slot: %d (the control must show that the order is what saves the cancel)", n)
	}
}

// ---- a step that ends badly, and the end of Run --------------------------------------------------------------------------------------------------------------------------------------------

func TestTick_AStepThatPanicsTimesOutOrFailsFreesItsSlotAndItsMark(t *testing.T) {
	for _, n := range []int{1, 2} {
		for _, kind := range []string{"panics", "times out", "fails"} {
			t.Run(fmt.Sprintf("N=%d, a step that %s", n, kind), func(t *testing.T) {
				mod := newCCMod()
				list := make([]jobs.EngineJob, 0, 6)
				for i := 1; i <= 5; i++ { // five bad jobs: more than the slots, so a slot that leaked would block the pass for good
					id := ccJob(i)
					switch kind {
					case "panics":
						mod.panicOn[id] = true
					case "times out":
						mod.hang[id] = true
					default:
						mod.failOn[id] = errors.New("the module answered something nobody expected")
					}
					list = append(list, ccRunning(i))
				}
				list = append(list, ccRunning(6)) // and a good one, last
				e, _ := newCCRig(t, Config{StepConcurrency: n, StepTimeout: 30 * time.Millisecond}, mod, list...)
				ctx, cancel := context.WithTimeout(context.Background(), ccWait)
				defer cancel()
				e.Tick(ctx)
				if ctx.Err() != nil {
					t.Fatal("Tick did not finish: a slot or a mark was not given back")
				}
				if got := mod.enteredCount(ccJob(6)); got != 1 {
					t.Errorf("the good job's step went in %d times, want 1", got)
				}
				st := e.Stats()
				if st.Steps != 6 || (kind == "panics" && st.Panics != 5) || (kind == "fails" && st.Unexpected != 5) {
					t.Errorf("stats after the pass: %+v, want 6 steps and 5 of the bad kind", st)
				}
				if e.stepsRunning() != 0 || len(e.general) != 0 || len(e.lane) != 0 {
					t.Errorf("%d steps marked, %d general and %d lane slots held after the pass, want none", e.stepsRunning(), len(e.general), len(e.lane))
				}
				// and the engine is whole: the next pass runs the jobs again
				e.Tick(ctx)
				if st := e.Stats(); st.Steps != 12 {
					t.Errorf("the second pass ran %d steps in all, want 12", st.Steps)
				}
			})
		}
	}
}

func TestRun_ReturnsOnlyAfterEveryStepItStartedHasEnded(t *testing.T) {
	mod := newCCMod()
	mod.linger = make(chan struct{}) // when the context ends the held steps stay inside the module until the test lets them out
	for i := 1; i <= 3; i++ {
		mod.holdJob(ccJob(i))
	}
	e, _ := newCCRig(t, Config{StepConcurrency: 3, Tick: time.Millisecond}, mod, ccRunning(1), ccRunning(2), ccRunning(3))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := goRun(e, ctx)
	for i := 1; i <= 3; i++ {
		within(t, fmt.Sprintf("job %d's step to be inside the module", i), mod.arrived(ccJob(i)))
	}
	cancel()
	// The steps have seen the end of their context and are still inside the module. Run must not return while they are: this is the deadline of an engine that does not wait, and the verdict of one that does is
	// exact (it has nothing to return before the steps come out).
	select {
	case <-done:
		t.Fatal("Run returned while three steps were still inside the module: a step goroutine outlives Run")
	case <-time.After(150 * time.Millisecond):
	}
	if e.stepsRunning() != 3 || !e.Activity().Running {
		t.Errorf("while the steps are inside: %d steps marked, Running=%v, want 3 and true", e.stepsRunning(), e.Activity().Running)
	}
	close(mod.linger)
	within(t, "Run to return once the steps came out", done)
	if entered, left := mod.totals(); entered != 3 || left != 3 || e.stepsRunning() != 0 || len(e.general) != 0 {
		t.Errorf("after Run: %d steps entered, %d left, %d marked, %d general slots held, want 3, 3, 0, 0", entered, left, e.stepsRunning(), len(e.general))
	}
	if e.Activity().Running {
		t.Error("Run returned and Running is still true")
	}
}

// ---- the dial, the activity and the housekeeping ---------------------------------------------------------------------------------------------------------------------------------------

func TestConfig_StepConcurrencyBoundsAndTheNumbersThatAreDocumented(t *testing.T) {
	for _, bad := range []int{-1, MaxStepConcurrency + 1, 1000} {
		if _, err := (Config{StepConcurrency: bad}).withDefaults(); err == nil {
			t.Errorf("StepConcurrency %d was accepted", bad)
		}
		if _, err := newEngine(newFstore(), stubMods{}, gateFn(func() bool { return true }), nil, nil, Config{StepConcurrency: bad}); err == nil {
			t.Errorf("an engine with StepConcurrency %d was built", bad)
		}
	}
	for _, c := range []struct{ in, want int }{{0, 1}, {1, 1}, {2, 2}, {MaxStepConcurrency, MaxStepConcurrency}} {
		got, err := Config{StepConcurrency: c.in}.withDefaults()
		if err != nil || got.StepConcurrency != c.want {
			t.Errorf("StepConcurrency %d became %d (%v), want %d", c.in, got.StepConcurrency, err, c.want)
		}
	}
	// the numbers the documents say: the engine's own default is the old one-at-a-time engine, the dial may say 32, the lane has two slots
	if DefaultStepConcurrency != 1 || MaxStepConcurrency != 32 || cancelLaneSlots != 2 {
		t.Errorf("a number moved: default %d (want 1), most %d (want 32), lane %d (want 2): Docs/config-reference.md and Docs/runbook.md say these", DefaultStepConcurrency, MaxStepConcurrency, cancelLaneSlots)
	}
	// an engine at 1 builds no slots and one above builds a pool and a lane
	one, _ := newEngine(newFstore(), stubMods{}, gateFn(func() bool { return true }), nil, nil, Config{StepConcurrency: 1})
	many, _ := newEngine(newFstore(), stubMods{}, gateFn(func() bool { return true }), nil, nil, Config{StepConcurrency: 5})
	if one.general != nil || one.lane != nil || cap(many.general) != 5 || cap(many.lane) != 2 {
		t.Errorf("slots: at 1 %v/%v, at 5 %d/%d, want none and 5/2", one.general, one.lane, cap(many.general), cap(many.lane))
	}
}

func TestActivity_AContinuousRunReportsRunningAndTheLastPassAndAStandbyDoesNothing(t *testing.T) {
	mod := newCCMod()
	e, st := newCCRig(t, Config{StepConcurrency: 2, Tick: time.Millisecond}, mod, ccRunning(1))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if a := e.Activity(); a.Running || !a.LastTickAt.IsZero() {
		t.Fatalf("a new engine reports %+v", a)
	}
	done := goRun(e, ctx)
	within(t, "a pass to read the work", st.reads)
	a := e.Activity()
	if !a.Running || a.LastTickAt.IsZero() {
		t.Errorf("a continuous Run reports %+v, want running with a last pass", a)
	}
	cancel()
	within(t, "Run to return", done)
	if e.Activity().Running {
		t.Error("Run returned and Running is still true")
	}

	// a standby (the gate refuses) does not read the work and starts no step, at any concurrency, and Tick says so the way it always did
	standby, sst := newCCRig(t, Config{StepConcurrency: 3}, newCCMod(), ccRunning(1))
	standby.gate = gateFn(func() bool { return false })
	standby.Tick(context.Background())
	if standby.Stats().Standby != 1 || standby.Stats().Ticks != 0 || standby.Stats().Steps != 0 || len(sst.reads) != 0 || standby.Activity().LastTickAt.IsZero() {
		t.Errorf("a standby: stats %+v, %d reads, activity %+v", standby.Stats(), len(sst.reads), standby.Activity())
	}
}

func TestRun_TheHousekeepingRunsAtEveryPassEvenWhileAStepIsHeld_AndNotAtOneAtATime(t *testing.T) {
	run := func(n int) (sweeps int64, heldStillRunning bool) {
		mod := newCCMod()
		release := mod.holdJob(ccJob(1))
		e, st := newCCRig(t, Config{StepConcurrency: n, Tick: time.Millisecond, SweepEvery: -1}, mod, ccRunning(1))
		f := &fakeSweeps{log: st.log}
		e.pl, e.ret = f, f
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		done := goRun(e, ctx)
		within(t, "job 1's step to be held inside the module", mod.arrived(ccJob(1)))
		if n > 1 {
			for len(st.reads) > 0 {
				<-st.reads
			}
			for range 4 {
				within(t, "another pass to read the work", st.reads)
			}
		}
		sweeps = e.SweepStats().PauseSweeps
		heldStillRunning = stepRunning(e, ccJob(1))
		release()
		cancel()
		within(t, "Run to return", done)
		return sweeps, heldStillRunning
	}
	if sweeps, held := run(3); sweeps < 3 || !held {
		t.Errorf("continuous: %d housekeeping passes while job 1's step was held (running=%v), want at least 3 and the step still running", sweeps, held)
	}
	// the control: one at a time, the loop is inside the held step, so no pass has reached its housekeeping yet
	if sweeps, held := run(1); sweeps != 0 || !held {
		t.Errorf("one at a time: %d housekeeping passes while the first step was held (running=%v), want 0", sweeps, held)
	}
}

func TestRun_ManyJobsAndManyPassesShareTheEnginesMemoryWithoutPanicOrDoubleSteps(t *testing.T) {
	// every kind of memory the steps and the pass touch at once: the observations and the holds (a module that says it holds the campaign), the flags (a module that says complete over rows with no result) and the
	// pruning of all of them by the pass, with jobs coming and going. Under the race detector (the go workflow) this is the instrument that finds an access outside the engine's lock; here it also proves the bounds.
	const n = 8
	mod := newCCMod()
	var list, later []jobs.EngineJob
	for i := 1; i <= 40; i++ {
		id := ccJob(i)
		if i%2 == 0 {
			mod.obs[id] = Observation{Complete: true, Terminal: 3} // complete, but two pending rows have no result: the engine flags it and does not complete it
		} else {
			mod.obs[id] = Observation{Paused: true, Terminal: 1} // the module holds the campaign: the engine tells the store and asks it to resume
		}
		j := ccRunning(i)
		if i%3 == 0 {
			j = ccCancelling(i)
		}
		list = append(list, j)
		if i <= 20 {
			later = append(later, j)
		}
	}
	e, st := newCCRig(t, Config{StepConcurrency: n, Tick: time.Millisecond, SweepEvery: -1}, mod, list...)
	st.fstore.fresh = []jobs.EngineJob{{Job: jobs.Job{ID: "x"}, Pending: 5, PendingResults: 3}}
	f := &fakeSweeps{log: st.log}
	e.pl, e.ret = f, f
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := goRun(e, ctx)
	for pass := 0; pass < 30; pass++ {
		within(t, "a pass to read the work", st.reads)
		if pass == 15 {
			st.setWork(later...) // half of the jobs are gone: the pass prunes what the engine remembers of them
		}
	}
	cancel()
	within(t, "Run to return", done)
	for i := 1; i <= 40; i++ {
		if got := mod.maxOfJob(ccJob(i)); got > 1 {
			t.Errorf("job %d had %d steps inside the module at once", i, got)
		}
	}
	if got := mod.maxAtOnce(); got > n+cancelLaneSlots || got < 1 {
		t.Errorf("%d steps inside the module at once, want between 1 and %d (the general slots and the cancel lane)", got, n+cancelLaneSlots)
	}
	if s := e.Stats(); s.Panics != 0 || s.Steps < 20 {
		t.Errorf("stats after 30 passes: %+v, want no panic and at least 20 steps", s)
	}
	if e.stepsRunning() != 0 || len(e.general) != 0 || len(e.lane) != 0 {
		t.Errorf("%d steps marked and %d+%d slots held after Run returned", e.stepsRunning(), len(e.general), len(e.lane))
	}
}
