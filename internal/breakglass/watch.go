package breakglass

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/logging"
)

// THE BREAK-GLASS WATCH (Phase 8, chunk A4; Docs/phase-8-spec.md decision 5). The credential reveal route of module 3 is OFF in production. The watcher, which runs in EVERY platform instance and only reads,
// asks module 3 (probe.go) at start and then every WatchConfig.Every whether the route is mounted, and keeps the answer for the admin console (Status: GET /v1/admin/me and GET /v1/admin/modules/health carry it, so
// the console can show a banner on every page):
//
//   - the FIRST probe that finds the route ON logs a warning ("module 3's credential break-glass route is ENABLED") with the time it was first seen;
//   - once the route has been ON for WatchConfig.AlertAfter, every probe raises the critical alert `break_glass_on` (key `break_glass_on`) through the notifier. The notifier's own dedupe window turns that into
//     one delivered alert per window while the route stays on (alerts: PLATFORM_ALERT_DEDUPE_MINUTES), so a route left on is reported again every window and not every minute;
//   - a probe that finds it OFF ends the period and clears the status; a probe that could not tell (module 3 unreachable, or not answering as module 3) is UNKNOWN: it is never reported as off, it never
//     clears the period, and it raises nothing (an alert about a state nobody saw would be a guess).
//
// "ON SINCE" survives a gap of unknowns on purpose: a module 3 that is restarted, or made unreachable, between two probes must not give a route that was seen on a fresh two hours before the alert. The period
// ends only when module 3 itself says the route is not there.

// The bounds and the default of WatchConfig.Every (the dial PLATFORM_BREAKGLASS_PROBE_SECONDS, internal/config: MinBreakGlassProbeSeconds, pinned equal by a test).
const (
	DefaultWatchEvery = 60 * time.Second
	MinWatchEvery     = 10 * time.Second
	maxWatchEvery     = 24 * time.Hour
)

// AlertKey is the key of the alert the watcher raises.
const AlertKey = "break_glass_on"

// Status is what the watcher knows now.
type Status struct {
	// State is on, off, or unknown (before the first probe, and whenever module 3 could not be asked or did not answer as itself).
	State State
	// Since is when State began: for `on`, when the route was FIRST SEEN on in this unbroken period (unknown probes do not break it); for `off` and `unknown`, when this answer began. Zero before the first probe.
	Since time.Time
	// LastProbe is the time of the latest probe, whatever it answered. Zero before the first probe.
	LastProbe time.Time
}

// WatchConfig is what a Watcher is built from.
type WatchConfig struct {
	// Prober asks module 3. Required.
	Prober Prober
	// Notifier receives the alert; nil means alerts.Nop.
	Notifier alerts.Notifier
	// Every is the time between probes; 0 means DefaultWatchEvery, and it is at least MinWatchEvery.
	Every time.Duration
	// AlertAfter is how long the route must have been on before every probe raises the alert (PLATFORM_BREAKGLASS_ALERT_AFTER_MINUTES); 0 means at the first probe that finds it on.
	AlertAfter time.Duration
	// Now is the clock; nil means time.Now. Tests inject one.
	Now func() time.Time
	// Log receives the transitions; nil discards. It never receives anything but states, words and times.
	Log *slog.Logger
}

// Watcher runs the watch. Build it with NewWatcher, run it with Run (it ends with its context), read it with Status.
type Watcher struct {
	prober     Prober
	notifier   alerts.Notifier
	every      time.Duration
	alertAfter time.Duration
	now        func() time.Time
	log        *slog.Logger
	// newTicker is the source of the ticks of Run; tests replace it. The stop function ends it.
	newTicker func(d time.Duration) (<-chan time.Time, func())

	mu      sync.Mutex
	status  Status
	onSince time.Time // when the current unbroken period of `on` began; zero when there is none
}

// NewWatcher builds the watcher. A missing prober, an interval outside MinWatchEvery to a day, or a negative AlertAfter is a wiring bug and an error at start-up.
func NewWatcher(c WatchConfig) (*Watcher, error) {
	if c.Prober == nil {
		return nil, errors.New("breakglass.NewWatcher: no prober")
	}
	every := c.Every
	if every == 0 {
		every = DefaultWatchEvery
	}
	if every < MinWatchEvery || every > maxWatchEvery {
		return nil, fmt.Errorf("breakglass.NewWatcher: the probe interval must be %s to %s", MinWatchEvery, maxWatchEvery)
	}
	if c.AlertAfter < 0 {
		return nil, errors.New("breakglass.NewWatcher: the alert delay must not be negative")
	}
	w := &Watcher{prober: c.Prober, notifier: c.Notifier, every: every, alertAfter: c.AlertAfter, now: c.Now, log: c.Log, status: Status{State: StateUnknown}}
	if w.notifier == nil {
		w.notifier = alerts.Nop
	}
	if w.now == nil {
		w.now = time.Now
	}
	if w.log == nil {
		w.log = slog.New(slog.DiscardHandler)
	}
	w.log = logging.Contextual(w.log)
	w.newTicker = func(d time.Duration) (<-chan time.Time, func()) {
		t := time.NewTicker(d)
		return t.C, t.Stop
	}
	return w, nil
}

// Status returns what the watcher knows now. It is safe to call from any goroutine; a nil Watcher says unknown.
func (w *Watcher) Status() Status {
	if w == nil {
		return Status{State: StateUnknown}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

// Run probes once at once and then every Every until ctx ends. It never returns an error and a probe that fails changes nothing but the status.
func (w *Watcher) Run(ctx context.Context) {
	w.Check(ctx)
	ticks, stop := w.newTicker(w.every)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			w.Check(ctx)
		}
	}
}

// Check makes one probe, updates the status and raises the alert when it is due. It is what Run calls; a test calls it with a clock it moves.
func (w *Watcher) Check(ctx context.Context) Status {
	res := w.probe(ctx)
	now := w.now()

	w.mu.Lock()
	prev, first := w.status.State, w.status.LastProbe.IsZero()
	w.status.LastProbe = now
	var warnFirst, wentOff bool
	switch res.State {
	case StateOn:
		if w.onSince.IsZero() {
			w.onSince = now
			warnFirst = true
		}
		w.status.State, w.status.Since = StateOn, w.onSince
	case StateOff:
		wentOff = !w.onSince.IsZero()
		w.onSince = time.Time{}
		if prev != StateOff {
			w.status.Since = now
		}
		w.status.State = StateOff
	default:
		if prev != StateUnknown {
			w.status.Since = now
		}
		w.status.State = StateUnknown
	}
	onSince, st := w.onSince, w.status
	w.mu.Unlock()

	switch {
	case warnFirst:
		w.log.WarnContext(ctx, "module 3's credential break-glass route is ENABLED: an administrator can read one mailbox's SMTP credentials per call until module 3 is restarted without ADMIN_BREAK_GLASS; it is meant to be off in production",
			"first_seen", onSince.UTC().Format(time.RFC3339), "alert_after", w.alertAfter.String())
	case wentOff:
		w.log.InfoContext(ctx, "module 3's credential break-glass route is no longer enabled")
	case res.State == StateUnknown && (first || prev != StateUnknown):
		w.log.WarnContext(ctx, "cannot tell whether module 3's credential break-glass route is enabled: module 3 did not answer as itself (it is NOT taken to be off)", "reason", res.Reason, "status", res.Status)
	}

	if res.State == StateOn {
		if on := now.Sub(onSince); on >= w.alertAfter {
			w.notifier.Notify(ctx, alerts.Alert{
				Key:      AlertKey,
				Kind:     alerts.KindBreakGlassOn,
				Severity: alerts.Critical,
				Summary:  fmt.Sprintf("module 3's credential break-glass route has been enabled for %d minutes", int(on/time.Minute)),
				Detail:   map[string]any{"minutes_on": int(on / time.Minute), "after_minutes": int(w.alertAfter / time.Minute)},
			})
		}
	}
	return st
}

// probe asks the prober and turns anything that is not a clean answer (a state outside the three, a panic) into unknown.
func (w *Watcher) probe(ctx context.Context) (res ProbeResult) {
	defer func() {
		if recover() != nil {
			res = ProbeResult{State: StateUnknown, Reason: ReasonProbeInternal}
		}
	}()
	res = w.prober.Probe(ctx)
	if res.State != StateOn && res.State != StateOff {
		res.State = StateUnknown // a state outside the three is not an answer
		if res.Reason == "" {
			res.Reason = ReasonProbeInternal
		}
	}
	return res
}
