package breakglass

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
)

// THE WATCHER, driven by a prober that says what the test wants and a clock the test moves. Every rule has its paired control: an alert is raised at exactly the delay and not a minute before; a period of `on`
// that is interrupted by "could not tell" continues, and one interrupted by "off" does not; "could not tell" is never "off"; and the notifier's own dedupe turns the per-probe raise into one alert per window.

// script is a prober that answers from a list (the last answer repeats) and counts how often it was asked.
type script struct {
	mu    sync.Mutex
	steps []ProbeResult
	n     int
}

func (s *script) Probe(context.Context) ProbeResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.n
	if i >= len(s.steps) {
		i = len(s.steps) - 1
	}
	s.n++
	return s.steps[i]
}

func (s *script) asked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

func (s *script) set(r ProbeResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steps = []ProbeResult{r}
	s.n = 0
}

var (
	probeOn      = ProbeResult{State: StateOn, Status: 405}
	probeOff     = ProbeResult{State: StateOff, Status: 404}
	probeUnknown = ProbeResult{State: StateUnknown, Reason: ReasonProbeUnavailable}
)

type wrig struct {
	t     *testing.T
	w     *Watcher
	p     *script
	clk   *clock
	rec   *alerts.Recorder
	log   *logBuf
	count func(substr string) int
}

func newWRig(t *testing.T, alertAfter time.Duration, first ProbeResult) *wrig {
	t.Helper()
	r := &wrig{t: t, p: &script{steps: []ProbeResult{first}}, clk: newClock(), rec: alerts.NewRecorder(), log: &logBuf{}}
	w, err := NewWatcher(WatchConfig{Prober: r.p, Notifier: r.rec, Every: time.Minute, AlertAfter: alertAfter, Now: r.clk.now, Log: r.log.logger()})
	if err != nil {
		t.Fatal(err)
	}
	r.w = w
	r.count = func(substr string) int { return strings.Count(r.log.String(), substr) }
	return r
}

// step moves the clock and probes once.
func (r *wrig) step(d time.Duration, res ProbeResult) Status {
	r.t.Helper()
	r.clk.advance(d)
	r.p.set(res)
	return r.w.Check(context.Background())
}

const enabledWarning = "credential break-glass route is ENABLED"

func TestWatcher_StatusBeforeTheFirstProbeIsUnknownNotOff(t *testing.T) {
	r := newWRig(t, time.Hour, probeOff)
	if st := r.w.Status(); st.State != StateUnknown || !st.Since.IsZero() || !st.LastProbe.IsZero() {
		t.Errorf("before the first probe: %+v", st)
	}
	var none *Watcher
	if st := none.Status(); st.State != StateUnknown {
		t.Errorf("a nil watcher says %+v", st)
	}
}

func TestWatcher_OffRaisesNothingAndSaysSince(t *testing.T) {
	r := newWRig(t, time.Hour, probeOff)
	t0 := r.clk.now()
	st := r.w.Check(context.Background())
	if st.State != StateOff || !st.Since.Equal(t0) || !st.LastProbe.Equal(t0) {
		t.Errorf("status = %+v", st)
	}
	st = r.step(10*time.Minute, probeOff)
	if st.State != StateOff || !st.Since.Equal(t0) || !st.LastProbe.Equal(t0.Add(10*time.Minute)) {
		t.Errorf("a second off: %+v (Since stays, LastProbe moves)", st)
	}
	if r.rec.Len() != 0 || r.count(enabledWarning) != 0 || r.count(`"level":"WARN"`) != 0 {
		t.Errorf("an off route raised something: alerts %d, log %s", r.rec.Len(), r.log.String())
	}
}

func TestWatcher_OnWarnsOnTheFirstProbeAndAlertsExactlyAfterTheDial(t *testing.T) {
	r := newWRig(t, 120*time.Minute, probeOn)
	t0 := r.clk.now()
	st := r.w.Check(context.Background())
	if st.State != StateOn || !st.Since.Equal(t0) {
		t.Fatalf("status = %+v", st)
	}
	if r.count(enabledWarning) != 1 || r.count(`"level":"WARN"`) != 1 {
		t.Errorf("the first probe that finds it on must log ONE warning: %s", r.log.String())
	}
	if r.rec.Len() != 0 {
		t.Fatalf("an alert at the first probe with a two-hour dial")
	}
	// one minute short of the dial: nothing
	r.step(119*time.Minute+59*time.Second, probeOn)
	if r.rec.Len() != 0 {
		t.Fatalf("an alert 1 s before the dial")
	}
	// at the dial: the alert
	st = r.step(time.Second, probeOn)
	if st.State != StateOn || !st.Since.Equal(t0) {
		t.Errorf("status at the dial = %+v (Since is the first sighting)", st)
	}
	got := r.rec.ByKind(alerts.KindBreakGlassOn)
	if len(got) != 1 {
		t.Fatalf("%d alerts at the dial, want 1", len(got))
	}
	a := got[0]
	if a.Key != "break_glass_on" || a.Severity != alerts.Critical || a.Kind != alerts.KindBreakGlassOn || a.Detail["minutes_on"] != 120 || a.Detail["after_minutes"] != 120 ||
		!strings.Contains(a.Summary, "120 minutes") || strings.ContainsAny(a.Summary, "\n") {
		t.Errorf("alert = %+v", a)
	}
	// every later probe asks the notifier again (its dedupe decides whether it is sent)
	r.step(time.Minute, probeOn)
	if r.rec.Len() != 2 {
		t.Errorf("%d notifications after two probes past the dial, want 2", r.rec.Len())
	}
	// the warning is the FIRST probe's alone
	if r.count(enabledWarning) != 1 {
		t.Errorf("the ENABLED warning was logged %d times, want once", r.count(enabledWarning))
	}
	// the control: a dial of zero alerts at the first probe that finds it on
	z := newWRig(t, 0, probeOn)
	z.w.Check(context.Background())
	if z.rec.Len() != 1 {
		t.Errorf("a dial of 0: %d alerts at the first probe, want 1", z.rec.Len())
	}
}

func TestWatcher_TheNotifiersDedupeTurnsEveryProbeIntoOneAlertPerWindow(t *testing.T) {
	// the real notifier, with no address (it only logs), the watcher's own clock, a 30 minute window and a 10 minute dial
	clk, lg := newClock(), &logBuf{}
	hook, err := alerts.NewWebhook(alerts.WebhookConfig{DedupeWindow: 30 * time.Minute, Now: clk.now}, lg.logger())
	if err != nil {
		t.Fatal(err)
	}
	defer hook.Close()
	w, err := NewWatcher(WatchConfig{Prober: ProberFunc(func(context.Context) ProbeResult { return probeOn }), Notifier: hook, Every: time.Minute, AlertAfter: 10 * time.Minute, Now: clk.now, Log: lg.logger()})
	if err != nil {
		t.Fatal(err)
	}
	for minute := 0; minute <= 100; minute++ {
		w.Check(context.Background())
		clk.advance(time.Minute)
	}
	raised := strings.Count(lg.String(), `"msg":"alert raised"`)
	if raised != 4 { // minutes 10, 40, 70 and 100
		t.Errorf("%d alerts in 100 minutes of a route left on, want 4 (one per 30 minute window after the 10 minute dial): %s", raised, lg.String())
	}
	if st := hook.Stats(); st.Raised != 4 || st.Deduped != 87 {
		t.Errorf("notifier stats = %+v", st)
	}
	// the control: the same run with no window raises at every probe past the dial
	clk2, lg2 := newClock(), &logBuf{}
	h2, _ := alerts.NewWebhook(alerts.WebhookConfig{DedupeWindow: time.Nanosecond, Now: clk2.now}, lg2.logger())
	defer h2.Close()
	w2, _ := NewWatcher(WatchConfig{Prober: ProberFunc(func(context.Context) ProbeResult { return probeOn }), Notifier: h2, Every: time.Minute, AlertAfter: 10 * time.Minute, Now: clk2.now, Log: lg2.logger()})
	for minute := 0; minute <= 100; minute++ {
		w2.Check(context.Background())
		clk2.advance(time.Minute)
	}
	if n := strings.Count(lg2.String(), `"msg":"alert raised"`); n != 91 {
		t.Errorf("control: %d alerts with no dedupe, want 91 (minutes 10 to 100)", n)
	}
}

func TestWatcher_ModuleThatCannotBeAskedIsUnknownNeverOff(t *testing.T) {
	r := newWRig(t, time.Hour, probeUnknown)
	st := r.w.Check(context.Background())
	if st.State != StateUnknown || st.State == StateOff {
		t.Fatalf("an unreachable module 3 read as %+v", st)
	}
	if r.count("cannot tell whether module 3's credential break-glass route is enabled") != 1 {
		t.Errorf("the first unknown must be logged once: %s", r.log.String())
	}
	r.step(time.Minute, probeUnknown)
	r.step(time.Minute, probeUnknown)
	if r.count("cannot tell") != 1 {
		t.Errorf("a run of unknowns logged %d times, want once", r.count("cannot tell"))
	}
	if r.rec.Len() != 0 {
		t.Errorf("an alert about a state nobody saw")
	}
	// off, then the module goes away again: the state is unknown, it does not stay "off"
	if st := r.step(time.Minute, probeOff); st.State != StateOff {
		t.Fatalf("%+v", st)
	}
	st = r.step(time.Minute, probeUnknown)
	if st.State != StateUnknown || !st.Since.Equal(r.clk.now()) {
		t.Errorf("after an off, an unreachable module read as %+v, want unknown since now", st)
	}
	if r.count("cannot tell") != 2 {
		t.Errorf("the second run of unknowns was not logged: %d", r.count("cannot tell"))
	}
	if strings.Contains(r.log.String(), "Authorization") {
		t.Error("the log mentions a credential")
	}
}

func TestWatcher_AnUnknownDoesNotBreakAPeriodOfOnButAnOffDoes(t *testing.T) {
	// on, then module 3 is restarted (unknown), then on again: the period continues, so the alert comes at the dial counted from the FIRST sighting
	r := newWRig(t, 60*time.Minute, probeOn)
	t0 := r.clk.now()
	r.w.Check(context.Background())
	if st := r.step(30*time.Minute, probeUnknown); st.State != StateUnknown {
		t.Fatalf("%+v", st)
	}
	st := r.step(31*time.Minute, probeOn) // 61 minutes after the first sighting
	if st.State != StateOn || !st.Since.Equal(t0) {
		t.Errorf("status after the gap = %+v, want on since the first sighting %v", st, t0)
	}
	if r.rec.Len() != 1 {
		t.Errorf("%d alerts after 61 minutes of on-with-a-gap, want 1", r.rec.Len())
	}
	if r.count(enabledWarning) != 1 {
		t.Errorf("the warning was logged %d times, want once (it is the same period)", r.count(enabledWarning))
	}
	// THE CONTROL: the same timeline with an OFF in the gap is a new period: nothing at 61 minutes, a second warning, the alert only 60 minutes after the new first sighting
	c := newWRig(t, 60*time.Minute, probeOn)
	c.w.Check(context.Background())
	c.step(30*time.Minute, probeOff)
	st = c.step(31*time.Minute, probeOn)
	if !st.Since.Equal(c.clk.now()) || c.rec.Len() != 0 {
		t.Errorf("control: after an off in the gap, since %v alerts %d", st.Since, c.rec.Len())
	}
	if c.count(enabledWarning) != 2 {
		t.Errorf("control: the warning was logged %d times, want twice (two periods)", c.count(enabledWarning))
	}
	c.step(59*time.Minute+59*time.Second, probeOn)
	if c.rec.Len() != 0 {
		t.Errorf("control: an alert 1 s before the new dial")
	}
	c.step(time.Second, probeOn)
	if c.rec.Len() != 1 {
		t.Errorf("control: %d alerts at the new dial, want 1", c.rec.Len())
	}
}

func TestWatcher_OnToOffClearsTheStatusAndStopsAlerting(t *testing.T) {
	r := newWRig(t, 0, probeOn)
	r.w.Check(context.Background())
	if r.rec.Len() != 1 {
		t.Fatalf("setup: %d alerts", r.rec.Len())
	}
	st := r.step(time.Minute, probeOff)
	if st.State != StateOff || !st.Since.Equal(r.clk.now()) {
		t.Errorf("after the flip: %+v", st)
	}
	r.step(time.Minute, probeOff)
	r.step(time.Minute, probeOff)
	if r.rec.Len() != 1 {
		t.Errorf("%d alerts after the route went off, want the one from before", r.rec.Len())
	}
	if r.count("no longer enabled") != 1 {
		t.Errorf("the end of the period was logged %d times, want once", r.count("no longer enabled"))
	}
	// and a later enabling is a new period with its own warning
	r.step(time.Minute, probeOn)
	if r.count(enabledWarning) != 2 || r.rec.Len() != 2 {
		t.Errorf("a second enabling: warnings %d (want 2), alerts %d (want 2)", r.count(enabledWarning), r.rec.Len())
	}
}

func TestWatcher_AProberThatPanicsOrAnswersAStateOutsideTheThreeIsUnknown(t *testing.T) {
	for name, p := range map[string]Prober{
		"panics":      ProberFunc(func(context.Context) ProbeResult { panic("boom") }),
		"a made-up":   ProberFunc(func(context.Context) ProbeResult { return ProbeResult{State: "banana"} }),
		"the zero":    ProberFunc(func(context.Context) ProbeResult { return ProbeResult{} }),
		"off in case": ProberFunc(func(context.Context) ProbeResult { return ProbeResult{State: "OFF"} }),
	} {
		rec := alerts.NewRecorder()
		w, err := NewWatcher(WatchConfig{Prober: p, Notifier: rec, Now: newClock().now})
		if err != nil {
			t.Fatal(err)
		}
		if st := w.Check(context.Background()); st.State != StateUnknown {
			t.Errorf("%s: read as %+v", name, st)
		}
		if rec.Len() != 0 {
			t.Errorf("%s: an alert was raised", name)
		}
	}
}

func TestWatcher_RunProbesAtStartAndOnEveryTickAndStopsWithItsContext(t *testing.T) {
	p := &script{steps: []ProbeResult{probeOff}}
	w, err := NewWatcher(WatchConfig{Prober: p, Every: MinWatchEvery, Now: newClock().now})
	if err != nil {
		t.Fatal(err)
	}
	ticks := make(chan time.Time)
	var stopped atomic.Bool
	w.newTicker = func(d time.Duration) (<-chan time.Time, func()) {
		if d != MinWatchEvery {
			t.Errorf("the ticker was built for %v, want the interval %v", d, MinWatchEvery)
		}
		return ticks, func() { stopped.Store(true) }
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	waitUntil(t, "the probe at start", func() bool { return p.asked() == 1 })
	time.Sleep(20 * time.Millisecond)
	if p.asked() != 1 {
		t.Fatalf("%d probes with no tick, want exactly the one at start", p.asked())
	}
	ticks <- time.Now()
	ticks <- time.Now()
	waitUntil(t, "two more probes", func() bool { return p.asked() == 3 })
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not end with its context")
	}
	if !stopped.Load() {
		t.Error("the ticker was not stopped")
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestNewWatcher_RefusesWhatIsWrongAndTakesTheDefaults(t *testing.T) {
	ok := ProberFunc(func(context.Context) ProbeResult { return probeOff })
	for name, c := range map[string]WatchConfig{
		"no prober":              {},
		"an interval under 10":   {Prober: ok, Every: MinWatchEvery - time.Nanosecond},
		"an interval over a day": {Prober: ok, Every: 25 * time.Hour},
		"a negative delay":       {Prober: ok, AlertAfter: -time.Minute},
	} {
		if _, err := NewWatcher(c); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	w, err := NewWatcher(WatchConfig{Prober: ok})
	if err != nil || w.every != DefaultWatchEvery || w.notifier == nil || w.now == nil || w.log == nil {
		t.Errorf("the defaults: %v %+v", err, w)
	}
	for _, edge := range []time.Duration{MinWatchEvery, 24 * time.Hour} {
		if _, err := NewWatcher(WatchConfig{Prober: ok, Every: edge}); err != nil {
			t.Errorf("an interval of %v was refused: %v", edge, err)
		}
	}
}
