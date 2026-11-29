package switches

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
)

// THE RECONCILE LOOP (reconcile.go) against fake dials and an in-memory table of switches. Each scenario has a control that differs in the one thing it proves.

// fakeDial is one module's dial. It keeps the order of what it was asked in the shared journal, so a test can say that the prior was written BEFORE the push.
type fakeDial struct {
	mu       sync.Mutex
	module   string
	obs      Observation
	envValue string // what module 1's dial returns to when its override is cleared
	readErr  error  // every Read fails with it
	setErr   error  // every Set fails with it
	lying    bool   // Set answers nil and changes nothing
	panicOn  string // "read": Read panics
	reads    int
	sets     []string
	clears   int
	actors   []Actor
	reasons  []string
	journal  *journal
}

type journal struct {
	mu sync.Mutex
	ev []string
}

func (j *journal) add(s string) {
	j.mu.Lock()
	j.ev = append(j.ev, s)
	j.mu.Unlock()
}

func (j *journal) list() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]string(nil), j.ev...)
}

func newDial(module string, jr *journal) *fakeDial {
	d := &fakeDial{module: module, obs: Observation{Value: ServingValue, Source: SourceNone}, envValue: ServingValue, journal: jr}
	if module == M1 {
		d.obs.Source = SourceEnv
	}
	return d
}

func (d *fakeDial) Read(context.Context) (Observation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reads++
	if d.panicOn == "read" {
		panic("a dial that blew up")
	}
	if d.readErr != nil {
		return Observation{}, d.readErr
	}
	return d.obs, nil
}

func (d *fakeDial) Set(_ context.Context, value string, who Actor, reason string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.journal.add(d.module + ".set." + value)
	d.sets = append(d.sets, value)
	d.actors = append(d.actors, who)
	d.reasons = append(d.reasons, reason)
	if d.setErr != nil {
		return d.setErr
	}
	if !d.lying {
		d.obs.Value = value
		if d.module == M1 {
			d.obs.Source = SourceOverride
		}
	}
	return nil
}

func (d *fakeDial) Clear(_ context.Context, who Actor, reason string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.module != M1 {
		return ErrNoClear
	}
	d.journal.add(d.module + ".clear")
	d.clears++
	d.actors = append(d.actors, who)
	d.reasons = append(d.reasons, reason)
	d.obs = Observation{Value: d.envValue, Source: SourceEnv}
	return nil
}

func (d *fakeDial) value() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.obs.Value
}

func (d *fakeDial) hand(value, source string) { // an operator edits the dial in the module's console
	d.mu.Lock()
	d.obs = Observation{Value: value, Source: source}
	d.mu.Unlock()
}

func (d *fakeDial) counts() (reads, sets, clears int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.reads, len(d.sets), d.clears
}

type closedErr string

func (e closedErr) Error() string        { return "a module's words that must never be logged: " + string(e) }
func (e closedErr) ModuleReason() string { return string(e) }

type recAlerts struct {
	mu  sync.Mutex
	got []alerts.Alert
}

func (r *recAlerts) Notify(_ context.Context, a alerts.Alert) {
	r.mu.Lock()
	r.got = append(r.got, a)
	r.mu.Unlock()
}

func (r *recAlerts) list() []alerts.Alert {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]alerts.Alert(nil), r.got...)
}

type loopRig struct {
	t      *testing.T
	st     *memState
	store  *Store
	clock  *fakeClock
	dials  [3]*fakeDial
	jr     *journal
	alerts *recAlerts
	rec    *Reconciler
	leader bool
	asked  int // how many times the gate was asked
	logs   *bytes.Buffer
}

func newLoopRig(t *testing.T) *loopRig {
	t.Helper()
	r := &loopRig{t: t, st: newMemState(), clock: newClock(), jr: &journal{}, alerts: &recAlerts{}, leader: true, logs: &bytes.Buffer{}}
	// the store's own journal of priors, in order with the dials' pushes
	inner := r.st.setPrior
	r.store = NewStoreFunc(r.st.load, func(ctx context.Context, name string, prior *Prior) (bool, error) {
		changed, err := inner(ctx, name, prior)
		if changed {
			if prior == nil {
				r.jr.add(name + ".prior.forget")
			} else {
				r.jr.add(name + ".prior.record." + prior.Value + "/" + prior.Source)
			}
		}
		return changed, err
	}, WithClock(r.clock.now), WithTTL(time.Hour))
	for i, m := range Modules() {
		r.dials[i] = newDial(m, r.jr)
	}
	gate := gateFn(func() bool { r.asked++; return r.leader })
	rec, err := NewReconciler(ReconcilerConfig{
		Store: r.store, Dials: Dials{M1: r.dials[0], M2: r.dials[1], M3: r.dials[2]}, Gate: gate, Alerts: r.alerts,
		Every: time.Second, AlertAfter: 60 * time.Second, Log: slog.New(slog.NewTextHandler(r.logs, nil)), Now: r.clock.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.rec = rec
	return r
}

type gateFn func() bool

func (g gateFn) Ensure(context.Context) bool { return g() }

func (r *loopRig) pass() { r.rec.Tick(context.Background()) }

func (r *loopRig) engage(name string) {
	r.st.engage(name, "11111111-1111-4111-8111-111111111111", "Ada", "module two is sending the wrong template", r.clock.now())
}

func (r *loopRig) release(name string) {
	r.st.release(name, "22222222-2222-4222-8222-222222222222", "Bo", "the template is fixed", r.clock.now())
}

func (r *loopRig) dial(module string) *fakeDial {
	for i, m := range Modules() {
		if m == module {
			return r.dials[i]
		}
	}
	return nil
}

func (r *loopRig) status(module string) ModuleStatus {
	for _, s := range r.rec.Status() {
		if s.Module == module {
			return s
		}
	}
	r.t.Fatalf("no status for %s", module)
	return ModuleStatus{}
}

func indexOf(list []string, want string) int {
	for i, s := range list {
		if s == want {
			return i
		}
	}
	return -1
}

// ---- nothing engaged -----------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestReconcile_ANormalPlatformNeverTouchesAModule(t *testing.T) {
	r := newLoopRig(t)
	for i := 0; i < 3; i++ {
		r.pass()
	}
	for _, m := range Modules() {
		if reads, sets, clears := r.dial(m).counts(); reads != 0 || sets != 0 || clears != 0 {
			t.Errorf("%s was touched with no switch engaged and no prior held: %d reads, %d sets, %d clears (nothing may fight a console edit)", m, reads, sets, clears)
		}
	}
	if r.store.ReadFailures() != 0 || r.rec.Passes() != 3 {
		t.Errorf("passes %d, read failures %d", r.rec.Passes(), r.store.ReadFailures())
	}
	// THE CONTROL: with the panic engaged every module is read
	r.engage(Panic)
	r.pass()
	for _, m := range Modules() {
		if reads, _, _ := r.dial(m).counts(); reads == 0 {
			t.Errorf("control: %s was not read with the panic engaged", m)
		}
	}
}

// ---- the panic -----------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestReconcile_ThePanicRecordsWhatEachDialHoldsThenPushesTheHaltAndReadsItBack(t *testing.T) {
	r := newLoopRig(t)
	r.dial(M1).hand("serving", SourceEnv)
	r.dial(M2).hand("serving", SourceNone)
	r.engage(Panic)
	r.pass()
	for _, m := range Modules() {
		if v := r.dial(m).value(); v != HaltValue {
			t.Errorf("%s holds %q after the pass, want %q", m, v, HaltValue)
		}
		s := r.status(m)
		if !s.Converged || s.Desired != HaltValue || s.Observed != HaltValue || s.Pushes != 1 || s.UnconvergedFor != 0 {
			t.Errorf("%s status %+v, want converged on accept_and_defer after one push", m, s)
		}
	}
	// what the platform recorded, and that it did so BEFORE it pushed (a crash between the two loses nothing)
	if p := r.st.prior(KillM1); p == nil || *p != (Prior{Value: "serving", Source: "env"}) {
		t.Errorf("module 1's prior = %+v, want serving from its environment", p)
	}
	if p := r.st.prior(KillM2); p == nil || *p != (Prior{Value: "serving", Source: "none"}) {
		t.Errorf("module 2's prior = %+v, want serving, no source", p)
	}
	if p := r.st.prior(Panic); p != nil {
		t.Errorf("the panic row holds a prior: %+v", p)
	}
	ev := r.jr.list()
	for _, m := range Modules() {
		k, _ := KillOf(m)
		a, b := indexOf(ev, k+".prior.record.serving/"+map[bool]string{true: "env", false: "none"}[m == M1]), indexOf(ev, m+".set.accept_and_defer")
		if a < 0 || b < 0 || a > b {
			t.Errorf("%s: the prior was recorded at %d and the halt pushed at %d in %v: the prior must come first", m, a, b, ev)
		}
	}
	// module 1 is told, for its own audit, who threw the switch and why; the reason carries the switch and what was done
	m1 := r.dial(M1)
	if len(m1.actors) != 1 || m1.actors[0] != (Actor{ID: "11111111-1111-4111-8111-111111111111", Name: "Ada"}) || !strings.HasPrefix(m1.reasons[0], "panic engaged: module two is sending") {
		t.Errorf("module 1 was told %+v / %q", m1.actors, m1.reasons)
	}
	// a second pass changes nothing: converged modules are read and left alone
	reads, sets, _ := r.dial(M2).counts()
	r.pass()
	if r2, s2, _ := r.dial(M2).counts(); s2 != sets || r2 <= reads || r.st.priors == nil || len(r.st.priors) != 3 {
		t.Errorf("a converged module was pushed again or its prior rewritten: sets %d -> %d, priors %v", sets, s2, r.st.priors)
	}
}

func TestReconcile_ARelease_PutsBackWhatTheModuleHeldAndForgetsItAndThenTouchesNothing(t *testing.T) {
	r := newLoopRig(t)
	r.dial(M1).envValue = "serving"
	r.engage(Panic)
	r.pass()
	r.clock.advance(time.Minute)
	r.release(Panic)
	r.pass()
	// module 1's prior was its environment value: the override is cleared, not set again
	if m1 := r.dial(M1); m1.clears != 1 || m1.value() != "serving" || m1.obs.Source != SourceEnv || len(m1.sets) != 1 {
		t.Errorf("module 1: %d clears, value %q from %q, sets %v; want the override cleared once and the environment's value back", m1.clears, m1.value(), m1.obs.Source, m1.sets)
	}
	for _, m := range []string{M2, M3} {
		if d := r.dial(m); d.value() != "serving" || len(d.sets) != 2 || d.sets[1] != "serving" {
			t.Errorf("%s: value %q, sets %v; want it set back to serving", m, d.value(), d.sets)
		}
	}
	for _, k := range []string{KillM1, KillM2, KillM3} {
		if p := r.st.prior(k); p != nil {
			t.Errorf("%s still holds a prior after the module was restored: %+v", k, p)
		}
	}
	for _, m := range Modules() {
		if s := r.status(m); !s.Converged || s.Desired != "serving" || s.Observed != "serving" {
			t.Errorf("%s status after the restore: %+v, want converged on serving", m, s)
		}
	}
	r.pass() // the next pass finds nothing asked of any module
	for _, m := range Modules() {
		if s := r.status(m); !s.Converged || s.Desired != "" {
			t.Errorf("%s status after the pass that followed: %+v, want nothing asked", m, s)
		}
	}
	// the restore is in the name of the one who released it
	if m1 := r.dial(M1); len(m1.actors) != 2 || m1.actors[1].Name != "Bo" || !strings.HasPrefix(m1.reasons[1], "panic released: the template is fixed") {
		t.Errorf("module 1 was told %+v / %q for the restore", m1.actors, m1.reasons)
	}
	// and after that the modules are not touched at all
	var total [3]int
	for i := range r.dials {
		total[i], _, _ = r.dials[i].counts()
	}
	r.pass()
	r.pass()
	for i, m := range Modules() {
		if reads, _, _ := r.dials[i].counts(); reads != total[i] {
			t.Errorf("%s was read %d more time(s) after it had been restored", m, reads-total[i])
		}
	}
}

func TestReconcile_AModuleKeptByAnotherSwitchIsNotRestoredUntilTheLastIsReleased(t *testing.T) {
	r := newLoopRig(t)
	r.engage(KillM2)
	r.engage(Panic)
	r.pass()
	if len(r.dial(M2).sets) != 1 {
		t.Fatalf("module 2 was pushed %v, want once", r.dial(M2).sets)
	}
	r.release(Panic) // the kill switch of module 2 still halts it; modules 1 and 3 are restored
	r.pass()
	if d := r.dial(M2); d.value() != HaltValue || len(d.sets) != 1 {
		t.Errorf("module 2 while its own kill switch is engaged: value %q, sets %v; want it still halted and not pushed again", d.value(), d.sets)
	}
	if p := r.st.prior(KillM2); p == nil || p.Value != "serving" {
		t.Errorf("module 2's prior was forgotten while it was still halted: %+v", p)
	}
	if r.dial(M1).value() != "serving" || r.dial(M3).value() != "serving" {
		t.Errorf("modules 1 and 3 were not restored by the release of the panic: %q %q", r.dial(M1).value(), r.dial(M3).value())
	}
	r.release(KillM2)
	r.pass()
	if d := r.dial(M2); d.value() != "serving" || r.st.prior(KillM2) != nil {
		t.Errorf("module 2 after the last release: %q, prior %+v", d.value(), r.st.prior(KillM2))
	}
}

// ---- a module that does not take it ----------------------------------------------------------------------------------------------------------------------------------------------------

func TestReconcile_AReadBackThatDoesNotShowTheHaltIsNotConvergedAndIsTriedAgain(t *testing.T) {
	r := newLoopRig(t)
	d := r.dial(M2)
	d.lying = true // the module answers 200 and keeps what it had
	r.engage(KillM2)
	r.pass()
	s := r.status(M2)
	if s.Converged || s.LastFailure != "read_back_differs" || s.Failures != 1 || d.value() != "serving" {
		t.Errorf("a module that did not take the halt: %+v, value %q", s, d.value())
	}
	r.clock.advance(5 * time.Second)
	r.pass()
	if _, sets, _ := d.counts(); sets != 2 {
		t.Errorf("the push was made %d times in two passes, want 2: the loop retries every pass", sets)
	}
	if got := r.st.priors; len(got) != 1 {
		t.Errorf("the prior was written %d times (%v): it is recorded once and never overwritten", len(got), got)
	}
	d.lying = false
	r.pass()
	if s := r.status(M2); !s.Converged || s.UnconvergedFor != 0 || d.value() != HaltValue {
		t.Errorf("after the module began to take it: %+v, value %q", s, d.value())
	}
}

func TestReconcile_AModuleThatIsDownIsHaltedWhenItComesBackAndTheOwnerIsToldAfterTheDial(t *testing.T) {
	r := newLoopRig(t)
	d := r.dial(M3)
	d.readErr = closedErr("unavailable")
	r.engage(Panic)
	r.pass()
	if s := r.status(M3); s.Converged || s.LastFailure != "unavailable" || s.Desired != HaltValue {
		t.Fatalf("a module that is down: %+v", s)
	}
	if r.dial(M1).value() != HaltValue || r.dial(M2).value() != HaltValue {
		t.Error("a module that is down held the others back")
	}
	r.clock.advance(30 * time.Second)
	r.pass()
	if n := len(r.alerts.list()); n != 0 {
		t.Errorf("%d alert(s) after 30 seconds, want none before the dial's 60", n)
	}
	r.clock.advance(31 * time.Second)
	r.pass()
	got := r.alerts.list()
	if len(got) != 1 || got[0].Kind != alerts.KindSwitchNotConverged || got[0].Key != "switch_not_converged:m3" || got[0].Severity != alerts.Critical {
		t.Fatalf("alerts after 61 seconds: %+v", got)
	}
	det := got[0].Detail
	if det["module"] != "m3" || det["desired"] != HaltValue || det["observed"] != "unknown" || det["reason"] != "unavailable" || det["seconds"].(int64) < 60 {
		t.Errorf("the alert's detail is %+v", det)
	}
	if strings.Contains(r.logs.String(), "must never be logged") {
		t.Errorf("a module's words reached the log: %s", r.logs.String())
	}
	// it comes back: halted at the next pass, no further alert, the clock of the trouble is reset
	d.mu.Lock()
	d.readErr = nil
	d.mu.Unlock()
	r.pass()
	if s := r.status(M3); !s.Converged || s.UnconvergedFor != 0 || d.value() != HaltValue {
		t.Errorf("after the module came back: %+v, value %q", s, d.value())
	}
	r.clock.advance(5 * time.Minute)
	r.pass()
	if n := len(r.alerts.list()); n != 1 {
		t.Errorf("%d alerts in all, want the one", n)
	}
}

func TestReconcile_ADialAnOperatorMovedBackByHandIsPushedAgainWithTheOldPriorKept(t *testing.T) {
	r := newLoopRig(t)
	r.engage(Panic)
	r.pass()
	d := r.dial(M2)
	d.hand("serving", SourceNone)
	r.pass()
	if d.value() != HaltValue || len(d.sets) != 2 {
		t.Errorf("after a hand edit: value %q, sets %v; want the halt re-asserted", d.value(), d.sets)
	}
	if len(r.st.priors) != 3 { // one per module, ever
		t.Errorf("the prior was rewritten: %v", r.st.priors)
	}
}

func TestReconcile_AStricterRungOfTheOperatorsIsNeverLoosenedAndNeverRemembered(t *testing.T) {
	r := newLoopRig(t)
	r.dial(M2).hand("stopped", SourceNone)
	r.dial(M1).hand("reject", SourceOverride)
	r.engage(Panic)
	r.pass()
	if d := r.dial(M2); d.value() != "stopped" || len(d.sets) != 0 {
		t.Errorf("module 2: %q, sets %v: the operator's stricter rung was loosened", d.value(), d.sets)
	}
	if d := r.dial(M1); d.value() != "reject" || len(d.sets) != 0 {
		t.Errorf("module 1: %q, sets %v", d.value(), d.sets)
	}
	if r.st.prior(KillM1) != nil || r.st.prior(KillM2) != nil {
		t.Error("a prior was recorded for a module the platform did not change")
	}
	if !r.status(M2).Converged || !r.status(M1).Converged {
		t.Error("a module that holds a stricter rung is halted: it must count as converged")
	}
	r.release(Panic)
	r.pass()
	if r.dial(M2).value() != "stopped" || len(r.dial(M2).sets) != 0 {
		t.Errorf("the release touched a module the platform had not changed: %q %v", r.dial(M2).value(), r.dial(M2).sets)
	}
	if reads, _, _ := r.dial(M2).counts(); reads != 1 {
		t.Errorf("module 2 was read %d times, want only the one of the engaged pass (the release has nothing to put back)", reads)
	}
}

func TestReconcile_ADialChangedByHandAfterTheReleaseIsLeftAloneAndThePriorForgotten(t *testing.T) {
	r := newLoopRig(t)
	r.engage(KillM2)
	r.pass()
	r.release(KillM2)
	r.dial(M2).hand("refuse_new", SourceNone) // an operator pulled a stricter rung before the platform restored
	r.pass()
	if d := r.dial(M2); d.value() != "refuse_new" || len(d.sets) != 1 {
		t.Errorf("module 2: %q, sets %v; the operator's own value was overwritten by a restore", d.value(), d.sets)
	}
	if r.st.prior(KillM2) != nil {
		t.Error("the prior was kept for a dial the platform no longer owns")
	}
}

func TestReconcile_ARestartLosesNothing_ANewLoopOverTheSameTableFinishesTheJob(t *testing.T) {
	r := newLoopRig(t)
	r.engage(Panic)
	r.dial(M2).setErr = closedErr("unavailable") // the push fails after the prior was recorded
	r.pass()
	if r.st.prior(KillM2) == nil || r.dial(M2).value() != "serving" {
		t.Fatalf("the prior or the push of the failed pass: %+v / %q", r.st.prior(KillM2), r.dial(M2).value())
	}
	// the platform restarts: a new loop (no memory) over the same rows and the same module
	r.dial(M2).setErr = nil
	rec, err := NewReconciler(ReconcilerConfig{Store: NewStoreFunc(r.st.load, r.st.setPrior, WithClock(r.clock.now)), Dials: Dials{M1: r.dials[0], M2: r.dials[1], M3: r.dials[2]},
		Gate: gateFn(func() bool { return true }), Alerts: r.alerts, Every: time.Second, Now: r.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	rec.Tick(context.Background())
	if r.dial(M2).value() != HaltValue || len(r.st.priors) != 3 {
		t.Errorf("a new loop did not finish the halt: %q, priors %v", r.dial(M2).value(), r.st.priors)
	}
}

// ---- who runs it, and what it does without a state ---------------------------------------------------------------------------------------------------------------------------

func TestReconcile_AStandbyDoesNothingAtAll(t *testing.T) {
	r := newLoopRig(t)
	r.engage(Panic)
	r.leader = false
	before := r.st.loadCount()
	r.pass()
	r.pass()
	if r.asked != 2 || r.st.loadCount() != before {
		t.Errorf("a standby: gate asked %d times, table read %d more time(s); want asked twice and nothing read", r.asked, r.st.loadCount()-before)
	}
	for _, m := range Modules() {
		if reads, _, _ := r.dial(m).counts(); reads != 0 {
			t.Errorf("a standby read %s", m)
		}
	}
	r.leader = true // THE CONTROL
	r.pass()
	if r.dial(M1).value() != HaltValue {
		t.Error("control: the leader did not halt the module")
	}
}

func TestReconcile_APassThatCannotReadTheSwitchesPushesNothing(t *testing.T) {
	r := newLoopRig(t)
	r.engage(Panic)
	r.st.mu.Lock()
	r.st.fail = errors.New("the database is away")
	r.st.mu.Unlock()
	r.pass()
	for _, m := range Modules() {
		if reads, sets, _ := r.dial(m).counts(); reads != 0 || sets != 0 {
			t.Errorf("%s was touched on a state the loop could not read", m)
		}
	}
	if r.rec.Passes() != 0 || !strings.Contains(r.logs.String(), "cannot read the switches") {
		t.Errorf("passes %d, log %q", r.rec.Passes(), r.logs.String())
	}
}

func TestReconcile_AModuleWithNoAddressHasNothingToHaltAndNeverRaisesAnAlert(t *testing.T) {
	r := newLoopRig(t)
	rec, err := NewReconciler(ReconcilerConfig{Store: r.store, Dials: Dials{M1: r.dials[0]}, Gate: gateFn(func() bool { return true }), Alerts: r.alerts, Every: time.Second, AlertAfter: 5 * time.Second, Now: r.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	r.engage(Panic)
	rec.Tick(context.Background())
	r.clock.advance(time.Hour)
	rec.Tick(context.Background())
	if r.dial(M1).value() != HaltValue {
		t.Error("module 1 was not halted")
	}
	for _, s := range rec.Status() {
		if !s.Converged {
			t.Errorf("%s has no dial here and is not converged: %+v", s.Module, s)
		}
	}
	if n := len(r.alerts.list()); n != 0 {
		t.Errorf("%d alert(s) for modules the platform cannot command because it has no address for them", n)
	}
}

func TestReconcile_ADialThatPanicsCostsItsOwnModuleOnePassAndNothingElse(t *testing.T) {
	r := newLoopRig(t)
	r.dial(M2).panicOn = "read"
	r.engage(Panic)
	r.pass()
	if r.dial(M1).value() != HaltValue || r.dial(M3).value() != HaltValue {
		t.Error("a panic in one module's dial stopped the others")
	}
	if s := r.status(M2); s.Converged || s.LastFailure != "panic" {
		t.Errorf("the module whose dial panicked: %+v", s)
	}
	if strings.Contains(r.logs.String(), "the others") {
		t.Error("unexpected text in the log")
	}
}

func TestReconcile_TheNoOperatorKeyCaseIsNotConvergedAndAlerts(t *testing.T) {
	r := newLoopRig(t)
	r.dial(M3).readErr = ErrNoOperator // the platform holds the module's address but not its operator key
	r.engage(KillM3)
	r.pass()
	r.clock.advance(2 * time.Minute)
	r.pass()
	got := r.alerts.list()
	if len(got) != 1 || got[0].Detail["reason"] != "no_operator" {
		t.Errorf("alerts: %+v", got)
	}
}

func TestNewReconciler_RefusesWhatItCannotRunWith(t *testing.T) {
	st := NewStoreFunc(newMemState().load, nil)
	g := gateFn(func() bool { return true })
	for name, c := range map[string]ReconcilerConfig{
		"no store": {Gate: g}, "no gate": {Store: st}, "a negative time": {Store: st, Gate: g, Every: -time.Second},
	} {
		if _, err := NewReconciler(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	rec, err := NewReconciler(ReconcilerConfig{Store: st, Gate: g})
	if err != nil || rec.every != DefaultEvery || rec.after != DefaultAlertAfter || rec.budget != DefaultCallBudget {
		t.Errorf("the defaults: %v %+v", err, rec)
	}
}

func TestRun_PassesUntilTheContextEndsAndNeverEndsOnAFailure(t *testing.T) {
	r := newLoopRig(t)
	r.engage(Panic)
	r.dial(M1).readErr = errors.New("down")
	rec, err := NewReconciler(ReconcilerConfig{Store: r.store, Dials: Dials{M1: r.dials[0], M2: r.dials[1], M3: r.dials[2]}, Gate: gateFn(func() bool { return true }), Every: 5 * time.Millisecond, Now: r.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- rec.Run(ctx) }()
	deadline := time.After(10 * time.Second)
	for rec.Passes() < 3 {
		select {
		case <-deadline:
			t.Fatal("the loop did not pass three times")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return when its context ended")
	}
}

// ---- who is named --------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestActorFor_IsTheAdministratorWhoLastChangedASwitchThatConcernsTheModule(t *testing.T) {
	m := newMemState()
	t1, t2, t3 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	m.engage(Panic, "aaaaaaaa-0000-4000-8000-000000000001", "Ada", "the panic is on", t1)
	m.engage(KillM2, "bbbbbbbb-0000-4000-8000-000000000002", "Bo", "module two is wrong", t2)
	m.release(Panic, "cccccccc-0000-4000-8000-000000000003", "Cy", "all clear", t3)
	st, _ := m.load(context.Background())
	// halting module 2: the last who ENGAGED a switch that concerns it (the release of the panic is not an engage)
	if who, reason := actorFor(st, M2, true); who.Name != "Bo" || reason != "kill_m2 engaged: module two is wrong" {
		t.Errorf("halting module 2: %+v / %q", who, reason)
	}
	// restoring module 1: the last who changed either switch that concerns it: the panic, released by Cy
	if who, reason := actorFor(st, M1, false); who.Name != "Cy" || reason != "panic released: all clear" {
		t.Errorf("restoring module 1: %+v / %q", who, reason)
	}
	// module 3's kill switch was never touched: the panic's last change is the one
	if who, _ := actorFor(st, M3, false); who.Name != "Cy" {
		t.Errorf("restoring module 3: %+v", who)
	}
	if who, reason := actorFor(State{}, M1, true); who.ID != "" || reason == "" {
		t.Errorf("with no switch to name: %+v / %q", who, reason)
	}
}

func TestStatus_ListsTheThreeModulesInOrderAndAFreshLoopHasNothingAsked(t *testing.T) {
	r := newLoopRig(t)
	got := r.rec.Status()
	if len(got) != 3 || got[0].Module != M1 || got[1].Module != M2 || got[2].Module != M3 {
		t.Fatalf("%+v", got)
	}
	for _, s := range got {
		if !s.Converged || s.Desired != "" || s.Pushes != 0 || fmt.Sprint(s.LastPass) != fmt.Sprint(time.Time{}) {
			t.Errorf("a loop that has not passed: %+v", s)
		}
	}
}

// blockingDial is a dial whose Read waits until released: a module that does not answer for the length of its budget.
type blockingDial struct {
	*fakeDial
	release chan struct{}
	entered chan struct{}
}

func (b *blockingDial) Read(ctx context.Context) (Observation, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
	case <-ctx.Done():
		return Observation{}, ctx.Err()
	}
	return b.fakeDial.Read(ctx)
}

// ONE MODULE THAT DOES NOT ANSWER NEVER HOLDS BACK THE OTHERS: Run starts the module passes and does not wait for them, a module whose earlier pass is still running is skipped (not started a second time), and
// the others are halted, put back by hand edit and restored at the pace of the tick. Tick, the pass the tests and the loop's first statement use, waits for the three.
func TestReconcile_AModuleThatDoesNotAnswerHoldsBackNeitherTheOthersNorTheNextTick(t *testing.T) {
	r := newLoopRig(t)
	slow := &blockingDial{fakeDial: r.dials[2], release: make(chan struct{}), entered: make(chan struct{}, 1)}
	rec, err := NewReconciler(ReconcilerConfig{Store: r.store, Dials: Dials{M1: r.dials[0], M2: r.dials[1], M3: slow}, Gate: gateFn(func() bool { return true }), Alerts: r.alerts, Every: time.Second, Now: r.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	r.engage(Panic)
	rec.pass(context.Background(), false) // returns at once: module 3's Read is stuck
	<-slow.entered
	waitFor(t, "modules 1 and 2 halted while module 3 is stuck", func() bool { return r.dials[0].value() == HaltValue && r.dials[1].value() == HaltValue })
	// a second pass while module 3's first is still running: modules 1 and 2 are looked at again, module 3 is NOT started a second time
	r1, _, _ := r.dials[0].counts()
	rec.pass(context.Background(), false)
	waitFor(t, "module 1 read again by the second pass", func() bool { n, _, _ := r.dials[0].counts(); return n > r1 })
	if n, _, _ := slow.counts(); n != 0 {
		t.Errorf("module 3 was read %d times while its first read had not returned (a second pass over it must be skipped)", n)
	}
	// a dial changed by hand at module 1 is put back by the NEXT pass although module 3 is still stuck
	r.dials[0].hand("serving", SourceOverride)
	rec.pass(context.Background(), false)
	waitFor(t, "module 1's hand edit put back while module 3 is stuck", func() bool { return r.dials[0].value() == HaltValue })
	close(slow.release)
	waitFor(t, "module 3 halted once it answers", func() bool { return r.dials[2].value() == HaltValue })
	rec.inflight.Wait()
	rec.mu.Lock()
	busy := len(rec.busy)
	rec.mu.Unlock()
	if busy != 0 {
		t.Errorf("%d module(s) are still marked busy after every pass ended", busy)
	}
	// THE CONTROL: Tick waits for all three (the synchronous pass of the tests): with every dial answering it returns with the work done
	r.release(Panic)
	rec.Tick(context.Background())
	if r.dials[0].value() != "serving" || r.dials[1].value() != "serving" || r.dials[2].value() != "serving" {
		t.Errorf("Tick returned before the three modules were restored: %q %q %q", r.dials[0].value(), r.dials[1].value(), r.dials[2].value())
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
