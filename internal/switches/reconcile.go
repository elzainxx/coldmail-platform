package switches

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
)

// THE RECONCILE LOOP (Phase 8, B1): the leader drives each module's own dial to what the switches ask, every PLATFORM_SWITCH_RECONCILE_SECONDS, and never gives up.
//
//	engaged (the panic or the module's kill switch) -> the dial is read; if it is not already at accept_and_defer or stricter, what it held is RECORDED (platform.switch_prior_set) and then accept_and_defer is
//	                                                   pushed through the module's operator API, which reads the value back; the loop reads it back again before it says the module converged.
//	released, a prior held                          -> the dial is read; if it still says what the platform pushed, the prior is put back (module 1 whose prior was its environment value: the override is
//	                                                   cleared) and read back, and then the prior is forgotten. A dial that says anything else was changed by hand: it is left as it is.
//	nothing engaged, no prior held                  -> the module is NOT touched, not even read: nothing fights a console edit in normal operation.
//
// A module that is down is retried at every pass, so it is halted (or restored) as soon as it answers; a dial an operator moved by hand while the switch is engaged is pushed again at the next pass. The state of
// the switches is read from the database at every pass (never from a memory), so a new leader, a restart and a second instance all do the same thing. A pass that cannot read the switches pushes nothing.
//
// WHO ACTS. Nobody is signed in: the platform's own audit log records an ADMINISTRATOR's act, and the engage or release was one (the `switch.engage` and `switch.release` rows, written in the same transaction as
// the change). The pushes that follow are the platform carrying out that decision; each is logged (module, the dial's value before and after, a closed word for a failure; never an operator key or a module's text),
// counted (Status), and, for module 1, recorded in module 1's own audit under the name of the administrator who threw or released the switch.

// Gate says whether this instance leads. The entitlements Leader satisfies it.
type Gate interface {
	Ensure(ctx context.Context) bool
}

// Defaults of the loop's dials (PLATFORM_SWITCH_RECONCILE_SECONDS, PLATFORM_SWITCH_CONVERGE_ALERT_SECONDS).
const (
	DefaultEvery      = 5 * time.Second
	DefaultAlertAfter = 60 * time.Second
	// DefaultCallBudget bounds one module's whole pass (its read, its push and its read back).
	DefaultCallBudget = 30 * time.Second
)

// ReconcilerConfig is what the loop is built from.
type ReconcilerConfig struct {
	Store *Store
	Dials Dials
	Gate  Gate
	// Alerts is told of a module that has not converged in time; nil means alerts.Nop.
	Alerts alerts.Notifier
	// Every is the time between passes (default DefaultEvery); AlertAfter how long a module may stay unconverged before the alert (default DefaultAlertAfter); CallBudget bounds one module's pass.
	Every, AlertAfter, CallBudget time.Duration
	Log                           *slog.Logger
	Now                           func() time.Time
}

// Reconciler is the loop. Run ticks until its context ends; Tick is one pass.
type Reconciler struct {
	store  *Store
	dials  Dials
	gate   Gate
	alerts alerts.Notifier
	every  time.Duration
	after  time.Duration
	budget time.Duration
	log    *slog.Logger
	now    func() time.Time

	mu       sync.Mutex
	mods     map[string]*moduleTrack
	lastFail time.Time // the last time a failed read of the switches was logged
	passes   int64
	looping  bool
	busy     map[string]bool // module -> a pass over it is still running (a module that does not answer must not hold the others back)
	inflight sync.WaitGroup  // the module passes Run started and has not yet seen end
}

// moduleTrack is what the loop remembers of one module (memory only: a new leader starts again, and judges the module afresh from what it reads).
type moduleTrack struct {
	desired    string
	observed   string
	converged  bool
	since      time.Time // when the module was first seen not converged (zero while it is)
	pushes     int64
	failures   int64
	lastWord   string
	lastWarned map[string]time.Time
	lastPass   time.Time
}

// NewReconciler builds the loop. A missing store or gate is a wiring error (a loop with no gate would act in every instance).
func NewReconciler(c ReconcilerConfig) (*Reconciler, error) {
	switch {
	case c.Store == nil:
		return nil, errors.New("switches: the reconcile loop needs the switch store")
	case c.Gate == nil:
		return nil, errors.New("switches: the reconcile loop needs a leader gate: without one it would act in every instance")
	case c.Every < 0 || c.AlertAfter < 0 || c.CallBudget < 0:
		return nil, errors.New("switches: the reconcile loop's times cannot be negative")
	}
	r := &Reconciler{store: c.Store, dials: c.Dials, gate: c.Gate, alerts: c.Alerts, every: c.Every, after: c.AlertAfter, budget: c.CallBudget, log: c.Log, now: c.Now, mods: map[string]*moduleTrack{}, busy: map[string]bool{}}
	if r.alerts == nil {
		r.alerts = alerts.Nop
	}
	if r.every == 0 {
		r.every = DefaultEvery
	}
	if r.after == 0 {
		r.after = DefaultAlertAfter
	}
	if r.budget == 0 {
		r.budget = DefaultCallBudget
	}
	if r.log == nil {
		r.log = slog.New(slog.DiscardHandler)
	}
	if r.now == nil {
		r.now = time.Now
	}
	return r, nil
}

// Run passes at once and then every Every until ctx ends. Nothing a pass does ends it.
func (r *Reconciler) Run(ctx context.Context) error {
	r.mu.Lock()
	r.looping = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.looping = false
		r.mu.Unlock()
	}()
	r.log.InfoContext(ctx, "the switch reconcile loop started", "every", r.every.String(), "alert_after", r.after.String())
	defer r.inflight.Wait() // a pass over a module that is still running is ended by the same context, and waited for before Run returns
	for ctx.Err() == nil {
		r.pass(ctx, false)
		t := time.NewTimer(r.every)
		select {
		case <-ctx.Done():
			t.Stop()
		case <-t.C:
		}
	}
	return nil
}

// Tick is one pass, waited for: ask the gate (a standby does nothing), read the switches from the database, and reconcile the three modules at once, each within its own budget. It returns when the three are done.
func (r *Reconciler) Tick(ctx context.Context) { r.pass(ctx, true) }

// pass is Tick; with wait false (Run's) it returns as soon as the module passes are started and does not wait for them, and a module whose pass of an earlier tick is STILL RUNNING is skipped this time: one
// module that answers slowly (or not at all, for the length of its budget) never holds back the halt or the restore of another, nor the next tick. Run waits for what is still running before it returns.
func (r *Reconciler) pass(ctx context.Context, wait bool) {
	if !r.leads(ctx) {
		return
	}
	st, err := r.store.Fresh(ctx)
	if err != nil {
		r.mu.Lock()
		due := r.lastFail.IsZero() || r.now().Sub(r.lastFail) >= time.Minute
		if due {
			r.lastFail = r.now()
		}
		r.mu.Unlock()
		if due && ctx.Err() == nil {
			r.log.WarnContext(ctx, "the switch reconcile loop cannot read the switches; it pushes nothing this pass", "why", errWord(err))
		}
		return
	}
	var started sync.WaitGroup
	for _, m := range Modules() {
		if !r.begin(m) {
			continue // its pass of an earlier tick has not ended: that pass is still working on it
		}
		started.Add(1)
		r.inflight.Add(1)
		go func() {
			defer r.inflight.Done()
			defer started.Done()
			defer r.end(m)
			r.reconcileModule(ctx, st, m)
		}()
	}
	if wait {
		started.Wait()
	}
	r.mu.Lock()
	r.passes++
	r.mu.Unlock()
}

// begin marks the module's pass as running and says whether the caller may start it (false: one is running already).
func (r *Reconciler) begin(module string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.busy[module] {
		return false
	}
	r.busy[module] = true
	return true
}

func (r *Reconciler) end(module string) {
	r.mu.Lock()
	delete(r.busy, module)
	r.mu.Unlock()
}

// leads asks the gate and turns a panic in it into "not the leader".
func (r *Reconciler) leads(ctx context.Context) (leading bool) {
	defer func() {
		if p := recover(); p != nil {
			leading = false
			r.log.ErrorContext(ctx, "the switch reconcile loop's leader check panicked; this pass is skipped", "panic", fmt.Sprint(p))
		}
	}()
	return r.gate.Ensure(ctx)
}

// track is the module's memory (created on first use); the caller holds no lock.
func (r *Reconciler) track(module string) *moduleTrack {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.mods[module]
	if t == nil {
		t = &moduleTrack{lastWarned: map[string]time.Time{}, converged: true}
		r.mods[module] = t
	}
	return t
}

// reconcileModule is one module's pass. A panic is logged and counted as a failure: it ends this module's pass and nothing else.
func (r *Reconciler) reconcileModule(ctx context.Context, st State, module string) {
	defer func() {
		if p := recover(); p != nil {
			r.log.ErrorContext(ctx, "the switch reconcile loop's pass over a module panicked; the loop goes on", "module", module, "panic", fmt.Sprint(p))
			r.fail(ctx, module, "", "", errors.New("panic"), "panic")
		}
	}()
	t := r.track(module)
	dial := r.dials.For(module)
	engaged, by := st.Halted(module)
	prior := st.Prior(module)
	kill, _ := KillOf(module)

	r.mu.Lock()
	t.lastPass = r.now()
	r.mu.Unlock()
	if dial == nil || (!engaged && prior == nil) {
		// a module with no address here has nothing to halt; a module nothing concerns is not touched at all (not even read)
		r.settle(ctx, module, t, "", "", true, "")
		return
	}
	cctx, cancel := context.WithTimeout(ctx, r.budget)
	defer cancel()

	want := ""
	if engaged {
		want = HaltValue
	}
	obs, err := dial.Read(cctx)
	if err != nil {
		r.fail(ctx, module, want, "", err, "")
		return
	}
	d := Decide(module, engaged, prior, obs)
	if d.Desired != "" {
		want = d.Desired
	}
	if d.ForgetPrior {
		if _, err := r.store.SetPrior(ctx, kill, nil); err != nil {
			r.fail(ctx, module, want, obs.Value, err, "")
			return
		}
		r.log.InfoContext(ctx, "a module's dial was changed by hand since the switch halted it: the platform leaves it as it is and forgets what it held", "module", module, "dial", DialKey(module), "value", obs.Value)
		r.settle(ctx, module, t, "", obs.Value, true, "")
		return
	}
	if d.Converged {
		r.settle(ctx, module, t, want, obs.Value, true, "")
		return
	}

	who, reason := actorFor(st, module, engaged)
	if d.RecordPrior != nil {
		// the prior is written BEFORE the push: a platform that dies between the two has recorded what it was about to overwrite, and one that dies after has lost nothing
		if _, err := r.store.SetPrior(ctx, kill, d.RecordPrior); err != nil {
			r.fail(ctx, module, want, obs.Value, err, "")
			return
		}
		prior = d.RecordPrior
	}
	switch {
	case d.Clear:
		err = dial.Clear(cctx, who, reason)
	case d.Push != "":
		err = dial.Set(cctx, d.Push, who, reason)
	}
	if err != nil {
		r.fail(ctx, module, want, obs.Value, err, "")
		return
	}
	r.mu.Lock()
	t.pushes++
	r.mu.Unlock()
	back, err := dial.Read(cctx) // the push was verified by the module's client; this is the loop's own reading, the one it judges by
	if err != nil {
		r.fail(ctx, module, want, obs.Value, err, "")
		return
	}
	var ok bool
	if engaged {
		ok = Severity(module, back.Value) >= Severity(module, HaltValue)
	} else if prior != nil {
		ok = Restored(*prior, back)
	}
	if !ok {
		r.fail(ctx, module, want, back.Value, errors.New("read back differs"), "read_back_differs")
		return
	}
	r.log.InfoContext(ctx, "the switch reconcile loop set a module's dial and read it back", "module", module, "dial", DialKey(module), "was", obs.Value, "now", back.Value, "halted", engaged, "by", by)
	if d.ForgetAfter {
		if _, err := r.store.SetPrior(ctx, kill, nil); err != nil {
			r.fail(ctx, module, want, back.Value, err, "")
			return
		}
	}
	r.settle(ctx, module, t, want, back.Value, true, "")
}

// settle records that the module is as asked (converged) and forgets how long it was not.
func (r *Reconciler) settle(_ context.Context, _ string, t *moduleTrack, desired, observed string, converged bool, word string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t.desired, t.observed, t.converged, t.lastWord = desired, observed, converged, word
	if converged {
		t.since = time.Time{}
	}
}

// fail records a pass that did not converge, logs it (once a minute per module and word), and raises the alert when the module has been away from what is asked for longer than AlertAfter. word, when given,
// overrides the closed word taken from err (it must be one of the closed words of Docs/alerts.md).
func (r *Reconciler) fail(ctx context.Context, module, desired, observed string, err error, word string) {
	if word == "" {
		word = ReasonWord(err)
	}
	now := r.now()
	r.mu.Lock()
	t := r.mods[module]
	if t == nil {
		t = &moduleTrack{lastWarned: map[string]time.Time{}}
		r.mods[module] = t
	}
	t.failures++
	t.desired, t.observed, t.converged, t.lastWord = desired, observed, false, word
	if t.since.IsZero() {
		t.since = now
	}
	since := t.since
	warn := t.lastWarned[word].IsZero() || now.Sub(t.lastWarned[word]) >= time.Minute
	if warn {
		t.lastWarned[word] = now
	}
	r.mu.Unlock()
	if warn && ctx.Err() == nil {
		r.log.WarnContext(ctx, "a module has not taken what the switches ask; the loop tries again at the next pass", "module", module, "dial", DialKey(module), "why", word, "desired", desired)
	}
	if now.Sub(since) >= r.after && ctx.Err() == nil {
		seen := observed
		if seen == "" {
			seen = "unknown"
		}
		r.alerts.Notify(ctx, alerts.Alert{
			Key:      alerts.KindSwitchNotConverged + ":" + module,
			Kind:     alerts.KindSwitchNotConverged,
			Severity: alerts.Critical,
			Summary:  "module " + module + " has not taken what the platform's switches ask of it",
			Detail:   map[string]any{"module": module, "desired": desired, "observed": seen, "seconds": int64(now.Sub(since) / time.Second), "reason": word},
		})
	}
}

// actorFor picks who a push is made in the name of and what reason module 1 records: the administrator who last changed a switch that concerns the module (for a halt, the last who ENGAGED one; for a
// restore, the last who changed either), and the switch's own reason with its name and what was done.
func actorFor(st State, module string, halting bool) (Actor, string) {
	names := []string{Panic}
	if kill, ok := KillOf(module); ok {
		names = append(names, kill)
	}
	var best Switch
	for _, n := range names {
		sw := st.Get(n)
		if sw.ChangedBy == "" || (halting && !sw.Engaged) {
			continue
		}
		if best.Name == "" || sw.ChangedAt.After(best.ChangedAt) {
			best = sw
		}
	}
	if best.Name == "" {
		return Actor{}, "switch"
	}
	verb := "released"
	if best.Engaged {
		verb = "engaged"
	}
	return Actor{ID: best.ChangedBy, Name: best.ChangedByName}, best.Name + " " + verb + ": " + best.Reason
}

// ModuleStatus is what the loop knows of one module (for the health screen and the metrics).
type ModuleStatus struct {
	Module    string
	Desired   string // "" when nothing is asked
	Observed  string // what the dial was last read to say; "" when it could not be read
	Converged bool
	// UnconvergedFor is how long the module has been away from what is asked; zero while it is converged.
	UnconvergedFor time.Duration
	Pushes         int64
	Failures       int64
	// LastFailure is the closed word of the last failure ("" after a success).
	LastFailure string
	LastPass    time.Time
}

// Status is the loop's account of the three modules, in order. A module it has not judged yet is converged with nothing asked.
func (r *Reconciler) Status() []ModuleStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ModuleStatus, 0, 3)
	for _, m := range Modules() {
		s := ModuleStatus{Module: m, Converged: true}
		if t := r.mods[m]; t != nil {
			s.Desired, s.Observed, s.Converged, s.Pushes, s.Failures, s.LastFailure, s.LastPass = t.desired, t.observed, t.converged, t.pushes, t.failures, t.lastWord, t.lastPass
			if !t.since.IsZero() {
				s.UnconvergedFor = r.now().Sub(t.since)
			}
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Module < out[j].Module })
	return out
}

// Passes is how many passes have completed while leading (for the tests).
func (r *Reconciler) Passes() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.passes
}
