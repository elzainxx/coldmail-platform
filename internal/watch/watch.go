// Package watch is the alert watch of the platform (Phase 8, chunk B2; Docs/alerts.md, Docs/operations-metrics.md): ONE loop that judges the conditions an operator must be told of and hands each alert to the
// process's alerts.Notifier, which delivers it to the webhook once per key per window.
//
// WHO RAISES. The loop runs in every instance, but only the instance that holds the leader lock (the same election the entitlement loops and the job engine run under: Election.Ensure) judges the conditions of
// the books, the jobs, module 3, the disk and the database. A standby does only what a standby can: it probes the modules (so its metrics are true and its counts are warm for the day it leads), and it watches for a
// missing leader. Two instances never both raise the same alert, and a standby's disk is not judged (a limit of the design, said in Docs/alerts.md).
//
// WHAT IT NEVER DOES: write to the database, move a job, change a balance, or fail the instance. A condition that cannot be judged (the database does not answer, the disk cannot be read) is logged once per way of
// failing and tried again at the next pass; it is never an alert about itself, except that a platform with no leader at all for the dial's time IS the alert `leader_lost`.
//
// THE CONDITIONS are in conditions.go, each a pure function with a table test; the reads are in store.go (SQL) and disk*.go (statfs).
package watch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/logging"
)

// The defaults of Config and the constants of the loop. They equal the dials' defaults (internal/config; a test in internal/app holds the two sets equal).
const (
	DefaultInterval         = 30 * time.Second
	MinInterval             = 5 * time.Second
	DefaultModuleDownProbes = 3
	DefaultDriftEvery       = 60 * time.Minute
	DefaultM3SyncAfter      = 15 * time.Minute
	DefaultNoLeaderAfter    = 120 * time.Second
	DefaultDiskPath         = "/"
	DefaultDiskPercent      = 85
	DefaultDBConnPercent    = 80
	DefaultCheckTimeout     = 20 * time.Second

	// StaleCatchUp is how far back the first pass of a new leader looks for `stale` job events it has not told of: a stale event written while no instance led (or just before this one started) is still told once.
	StaleCatchUp = 10 * time.Minute
	// staleBatch is the most stale events one pass tells of; the rest are told at the next pass.
	staleBatch = 50
)

// Election is the leader election the watch runs under (*entitlements.Leader through an adapter in internal/app): Ensure asks it, at the start of a pass, whether this instance leads (a standby tries the lock
// and does nothing else), and Standing says how this instance stands, including how many times it LOST a lock it held.
type Election interface {
	Ensure(ctx context.Context) bool
	Standing() Standing
}

// Standing is this instance's place in the election.
type Standing struct {
	// Leading is true while this instance holds the lock.
	Leading bool
	// Losses counts the times this instance lost a lock it held (its session failed or answered as another backend); a planned release at shutdown is not a loss.
	Losses uint64
}

// ModuleProber probes the health of the modules: one result per module, in module order. A module with no address is a result with Configured false. internal/app builds it over internal/modops (anonymous probes
// only: the operator keys are not used here).
type ModuleProber interface {
	Probe(ctx context.Context) []ModuleResult
}

// Config is what a Watcher is built from. A zero field means its default (the dials of internal/config); a value outside its bounds is refused by New.
type Config struct {
	// Interval is the time between two passes (PLATFORM_WATCH_INTERVAL_SECONDS); at least MinInterval.
	Interval time.Duration
	// ModuleDownProbes is how many probes in a row must fail before `module_down` (PLATFORM_ALERT_MODULE_DOWN_PROBES).
	ModuleDownProbes int
	// DriftEvery is the time between two runs of the live balance check (PLATFORM_DRIFT_CHECK_MINUTES).
	DriftEvery time.Duration
	// M3SyncAfter is how long a wanted module 3 state may stay unconverged (PLATFORM_ALERT_M3_SYNC_MINUTES).
	M3SyncAfter time.Duration
	// NoLeaderAfter is how long no leader may be seen (PLATFORM_ALERT_NO_LEADER_SECONDS).
	NoLeaderAfter time.Duration
	// DiskPath and DiskPercent are the filesystem judged and its threshold (PLATFORM_DISK_PATH, PLATFORM_ALERT_DISK_PERCENT).
	DiskPath    string
	DiskPercent int
	// DBConnPercent is the share of the connection limit that raises `db_connections_near` (PLATFORM_ALERT_DB_CONN_PERCENT).
	DBConnPercent int
	// CheckTimeout bounds one read (a query, a statfs, a probe round); not a dial.
	CheckTimeout time.Duration
}

// Deps is what a Watcher reads and tells.
type Deps struct {
	// Election is required: without it the watch could not tell a leader from a standby.
	Election Election
	// Notifier receives the alerts; nil means alerts.Nop.
	Notifier alerts.Notifier
	// Store reads the database; nil switches the conditions that need it off (the stale jobs, the books, module 3, the connections).
	Store Store
	// Locks says whether any session holds the leader lock (the `no leader` condition); nil switches that condition off.
	Locks LockProbe
	// Modules probes the modules; nil switches the module conditions off.
	Modules ModuleProber
	// Disk reads a filesystem; nil means ReadDisk.
	Disk DiskReader
	// Pool reports this instance's own pool; nil means the pool is never judged.
	Pool func() PoolStat
	// Instance is this instance's name (the key of its `leader_lost` alert and the label of its logs).
	Instance string
	// Log receives the transitions; nil discards. It never receives anything but words, counts and times.
	Log *slog.Logger
	// Now is the clock; nil means time.Now. NewTicker is the source of the passes of Run; nil is a time.Ticker (a test replaces it).
	Now       func() time.Time
	NewTicker func(d time.Duration) (<-chan time.Time, func())
}

// ModuleStatus is what the last probe of one module said, for the metrics.
type ModuleStatus struct {
	Module     string
	Configured bool
	Up         bool
	// FailedProbes is the number of probes in a row that failed (0 when the last one answered or the module is not configured).
	FailedProbes int
	// LastProbe is when the module was last probed.
	LastProbe time.Time
}

// Status is a snapshot of what the watch last saw, for the metrics endpoint. Every instance fills the module and leader fields; only a leader fills the others (a field a standby never looked at stays zero, and the
// *At time says when it was last judged: zero for never).
type Status struct {
	Leading bool
	Losses  uint64
	// SecondsWithoutLeader is how long no leader has been seen, as this instance counts it (0 while one is).
	SecondsWithoutLeader float64
	Modules              []ModuleStatus
	LastPass             time.Time

	Drift          []DriftCount // the rows of the last live balance check; a (check, module) with no row is absent
	DriftCheckedAt time.Time
	M3             M3Stuck
	M3CheckedAt    time.Time
	Disk           DiskStat
	DiskCheckedAt  time.Time
	DB             DBConns
	Pool           PoolStat
	DBCheckedAt    time.Time
	StaleTold      uint64 // stale events told of since this process started
}

// Watcher is the alert watch. Build it with New and run it with Run; read it with Status.
type Watcher struct {
	cfg  Config
	d    Deps
	now  func() time.Time
	log  *slog.Logger
	disk DiskReader
	note alerts.Notifier

	mu     sync.Mutex // guards status
	status Status

	// owned by the goroutine that runs Tick:
	counters       moduleCounter
	wasLeading     bool
	lastLosses     uint64
	haveLosses     bool
	lastLeaderSeen time.Time
	seenStale      map[int64]time.Time
	lastDrift      time.Time
	failing        map[string]string // the word of the failure each check last logged, "" when it passed
	modules        []ModuleStatus
}

// New builds the watch. A missing election, an interval under MinInterval or any other value out of bounds is an error at start-up.
func New(c Config, d Deps) (*Watcher, error) {
	if d.Election == nil {
		return nil, errors.New("watch.New: no election")
	}
	for name, v := range map[string]time.Duration{"Interval": c.Interval, "DriftEvery": c.DriftEvery, "M3SyncAfter": c.M3SyncAfter, "NoLeaderAfter": c.NoLeaderAfter, "CheckTimeout": c.CheckTimeout} {
		if v < 0 {
			return nil, fmt.Errorf("watch.New: Config.%s must not be negative", name)
		}
	}
	if c.ModuleDownProbes < 0 || c.DiskPercent < 0 || c.DiskPercent > 100 || c.DBConnPercent < 0 || c.DBConnPercent > 100 {
		return nil, errors.New("watch.New: a count or a percentage is out of range")
	}
	if c.Interval == 0 {
		c.Interval = DefaultInterval
	}
	if c.Interval < MinInterval {
		return nil, fmt.Errorf("watch.New: the interval must be at least %s", MinInterval)
	}
	if c.ModuleDownProbes == 0 {
		c.ModuleDownProbes = DefaultModuleDownProbes
	}
	if c.DriftEvery == 0 {
		c.DriftEvery = DefaultDriftEvery
	}
	if c.M3SyncAfter == 0 {
		c.M3SyncAfter = DefaultM3SyncAfter
	}
	if c.NoLeaderAfter == 0 {
		c.NoLeaderAfter = DefaultNoLeaderAfter
	}
	if c.DiskPath == "" {
		c.DiskPath = DefaultDiskPath
	}
	if c.DiskPercent == 0 {
		c.DiskPercent = DefaultDiskPercent
	}
	if c.DBConnPercent == 0 {
		c.DBConnPercent = DefaultDBConnPercent
	}
	if c.CheckTimeout == 0 {
		c.CheckTimeout = DefaultCheckTimeout
	}
	w := &Watcher{cfg: c, d: d, now: d.Now, log: d.Log, disk: d.Disk, note: d.Notifier,
		counters: moduleCounter{}, seenStale: map[int64]time.Time{}, failing: map[string]string{}}
	if w.now == nil {
		w.now = time.Now
	}
	if w.log == nil {
		w.log = slog.New(slog.DiscardHandler)
	}
	w.log = logging.Contextual(w.log)
	if w.disk == nil {
		w.disk = ReadDisk
	}
	if w.note == nil {
		w.note = alerts.Nop
	}
	if w.d.NewTicker == nil {
		w.d.NewTicker = func(dur time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(dur)
			return t.C, t.Stop
		}
	}
	return w, nil
}

// Config returns the settings the watch runs with (the defaults filled in).
func (w *Watcher) Config() Config { return w.cfg }

// Status returns a snapshot. It is safe to call from any goroutine and never waits for a pass.
func (w *Watcher) Status() Status {
	st := w.standing() // the election's own, in memory and read now: a scrape sees a leader the moment it is one, not at the watch's next pass
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.status
	s.Leading, s.Losses = st.Leading, st.Losses
	s.Modules = append([]ModuleStatus(nil), w.status.Modules...)
	s.Drift = append([]DriftCount(nil), w.status.Drift...)
	return s
}

// Run makes a pass at once and then one every Interval until ctx ends. It never returns an error: whatever a pass meets is logged and counted, and the next pass tries again.
func (w *Watcher) Run(ctx context.Context) {
	w.Tick(ctx)
	ticks, stop := w.d.NewTicker(w.cfg.Interval)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			w.Tick(ctx)
		}
	}
}

// Tick is one pass: probe the modules, ask the election, watch for a lost or a missing leader and, if this instance leads, judge the conditions. It is what Run calls; a test calls it with a clock it moves.
func (w *Watcher) Tick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	now := w.now()
	w.probeModules(ctx, now)
	leads := w.ensure(ctx)
	st := w.standing()
	w.watchLeader(ctx, now, leads, st)
	w.mu.Lock()
	w.status.Leading, w.status.Losses, w.status.LastPass = leads, st.Losses, now
	w.mu.Unlock()
	if !leads {
		w.wasLeading = false
		return
	}
	if !w.wasLeading {
		w.becameLeader(ctx)
	}
	w.wasLeading = true

	w.alertModules(ctx)
	w.check(ctx, "stale", w.checkStale)
	w.check(ctx, "drift", w.checkDrift)
	w.check(ctx, "m3", w.checkM3)
	w.check(ctx, "disk", w.checkDisk)
	w.check(ctx, "connections", w.checkConnections)
}

// ensure asks the election and turns a panic in it into "not the leader": a failing election can no more end the watch than a failing check.
func (w *Watcher) ensure(ctx context.Context) (leads bool) {
	defer func() {
		if recover() != nil {
			leads = false
			w.log.ErrorContext(ctx, "the election panicked; this pass judges nothing")
		}
	}()
	return w.d.Election.Ensure(ctx)
}

func (w *Watcher) standing() (s Standing) {
	defer func() {
		if recover() != nil {
			s = Standing{}
		}
	}()
	return w.d.Election.Standing()
}

// becameLeader resets what a leader remembers: the books are checked at once, and the stale events of the last StaleCatchUp are looked at afresh.
func (w *Watcher) becameLeader(ctx context.Context) {
	w.lastDrift = time.Time{}
	w.seenStale = map[int64]time.Time{}
	w.log.InfoContext(ctx, "this instance runs the alert checks: it is the leader", "instance", w.d.Instance)
}

// ---- the modules -----------------------------------------------------------------------------------------------------------------------------------------------------------------------

// probeModules probes every module (in every instance) and counts the failures in a row.
func (w *Watcher) probeModules(ctx context.Context, now time.Time) {
	if w.d.Modules == nil {
		return
	}
	var results []ModuleResult
	w.check(ctx, "modules", func(cctx context.Context) error {
		results = w.d.Modules.Probe(cctx)
		return nil
	})
	if results == nil {
		return
	}
	w.counters.observe(results, w.cfg.ModuleDownProbes)
	st := make([]ModuleStatus, 0, len(results))
	for _, r := range results {
		m := closedModule(r.Module)
		st = append(st, ModuleStatus{Module: m, Configured: r.Configured, Up: r.Configured && r.Up, FailedProbes: w.counters[m], LastProbe: now})
	}
	w.modules = st
	w.mu.Lock()
	w.status.Modules = st
	w.mu.Unlock()
}

// alertModules raises `module_down` for every module whose failures in a row have reached the threshold.
func (w *Watcher) alertModules(ctx context.Context) {
	for _, m := range w.modules {
		if m.Configured && !m.Up && m.FailedProbes >= w.cfg.ModuleDownProbes {
			w.notify(ctx, moduleDownAlert(moduleFailure{Module: m.Module, Probes: m.FailedProbes}, w.cfg.ModuleDownProbes))
		}
	}
}

// ---- the leader ------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// watchLeader raises `leader_lost` for an instance that lost the lock it held, and for a platform in which no leader has been seen for NoLeaderAfter. It runs in every instance.
func (w *Watcher) watchLeader(ctx context.Context, now time.Time, leads bool, st Standing) {
	if w.haveLosses && st.Losses > w.lastLosses && ctx.Err() == nil {
		w.log.WarnContext(ctx, "this instance lost the leader lock it held", "instance", w.d.Instance, "losses", st.Losses, "leading_now", leads)
		w.notify(ctx, leaderLostAlert(w.d.Instance, st.Losses, leads))
	}
	w.lastLosses, w.haveLosses = st.Losses, true

	if w.lastLeaderSeen.IsZero() {
		w.lastLeaderSeen = now // a start has the whole dial to see a leader
	}
	answered := true
	switch {
	case leads:
		w.lastLeaderSeen = now
	case w.d.Locks == nil:
		w.setNoLeader(0)
		return // no way to look: the condition is off
	default:
		var held bool
		var herr error
		w.check(ctx, "leader", func(cctx context.Context) error {
			held, _, herr = w.d.Locks.Held(cctx)
			return herr
		})
		answered = herr == nil
		if answered && held {
			w.lastLeaderSeen = now
		}
	}
	gap := now.Sub(w.lastLeaderSeen)
	w.setNoLeader(gap.Seconds())
	if gap >= w.cfg.NoLeaderAfter && ctx.Err() == nil {
		w.notify(ctx, noLeaderAlert(int64(gap/time.Second), int64(w.cfg.NoLeaderAfter/time.Second), answered))
	}
}

func (w *Watcher) setNoLeader(seconds float64) {
	w.mu.Lock()
	w.status.SecondsWithoutLeader = seconds
	w.mu.Unlock()
}

// ---- the conditions of a leader ---------------------------------------------------------------------------------------------------------------------------------------------------------

// checkStale tells of every `stale` job event of the last window that this leader has not told of. The events are the engine's own (platform.job_events, the database's clock): no second clock decides what is stale.
func (w *Watcher) checkStale(ctx context.Context) error {
	if w.d.Store == nil {
		return nil
	}
	now := w.now()
	window := max(StaleCatchUp, 3*w.cfg.Interval)
	events, err := w.d.Store.RecentStale(ctx, window, staleBatch)
	if err != nil {
		return err
	}
	for id, at := range w.seenStale { // what is older than twice the window can no longer be returned
		if now.Sub(at) > 2*window {
			delete(w.seenStale, id)
		}
	}
	for _, e := range events {
		if _, told := w.seenStale[e.ID]; told {
			continue
		}
		w.seenStale[e.ID] = now
		w.mu.Lock()
		w.status.StaleTold++
		w.mu.Unlock()
		w.notify(ctx, staleAlert(e))
	}
	return nil
}

// checkDrift runs the live balance check when it is due: at once for a new leader, then every DriftEvery.
func (w *Watcher) checkDrift(ctx context.Context) error {
	if w.d.Store == nil {
		return nil
	}
	now := w.now()
	if !w.lastDrift.IsZero() && now.Sub(w.lastDrift) < w.cfg.DriftEvery {
		return nil
	}
	rows, err := w.d.Store.Drift(ctx)
	if err != nil {
		return err // not recorded as done: the next pass tries again
	}
	w.lastDrift = now
	w.mu.Lock()
	w.status.Drift, w.status.DriftCheckedAt = append([]DriftCount(nil), rows...), now
	w.mu.Unlock()
	for _, a := range driftAlerts(rows) {
		w.notify(ctx, a)
	}
	return nil
}

func (w *Watcher) checkM3(ctx context.Context) error {
	if w.d.Store == nil {
		return nil
	}
	s, err := w.d.Store.M3Stuck(ctx, w.cfg.M3SyncAfter)
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.status.M3, w.status.M3CheckedAt = s, w.now()
	w.mu.Unlock()
	if a := m3StuckAlert(s, int(w.cfg.M3SyncAfter/time.Minute)); a != nil {
		w.notify(ctx, *a)
	}
	return nil
}

func (w *Watcher) checkDisk(ctx context.Context) error {
	d, err := w.disk(w.cfg.DiskPath)
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.status.Disk, w.status.DiskCheckedAt = d, w.now()
	w.mu.Unlock()
	if a := diskAlert(d, w.cfg.DiskPercent); a != nil {
		w.notify(ctx, *a)
	}
	return nil
}

func (w *Watcher) checkConnections(ctx context.Context) error {
	var c DBConns
	if w.d.Store != nil {
		var err error
		if c, err = w.d.Store.Connections(ctx); err != nil {
			return err
		}
	}
	var p PoolStat
	if w.d.Pool != nil {
		p = w.d.Pool()
	}
	w.mu.Lock()
	w.status.DB, w.status.Pool, w.status.DBCheckedAt = c, p, w.now()
	w.mu.Unlock()
	for _, a := range dbConnAlerts(c, p, w.cfg.DBConnPercent) {
		w.notify(ctx, a)
	}
	return nil
}

// ---- plumbing --------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// notify hands an alert to the notifier, which never blocks and never fails; a panic in it is a lost alert and never a lost pass.
func (w *Watcher) notify(ctx context.Context, a alerts.Alert) {
	defer func() {
		if recover() != nil {
			w.log.ErrorContext(ctx, "the alert notifier panicked; the alert is lost", "kind", a.Kind)
		}
	}()
	w.note.Notify(ctx, a)
}

// check runs one read under its own timeout and its own recover, and logs a failure once per way of failing (and a recovery once): a database that is down for an hour is one line, not a hundred and twenty.
func (w *Watcher) check(ctx context.Context, name string, fn func(ctx context.Context) error) {
	cctx, cancel := context.WithTimeout(ctx, w.cfg.CheckTimeout)
	defer cancel()
	var err error
	func() {
		defer func() {
			if recover() != nil {
				err = errPanicked
			}
		}()
		err = fn(cctx)
	}()
	if ctx.Err() != nil {
		return // the watch is ending: nothing that failed now is news
	}
	word := ""
	if err != nil {
		word = failureWord(err)
	}
	if prev := w.failing[name]; prev != word {
		w.failing[name] = word
		switch {
		case word != "":
			w.log.WarnContext(ctx, "an alert check could not be judged; it is tried again at the next pass", "check", name, "why", word)
		case prev != "":
			w.log.InfoContext(ctx, "an alert check is judged again", "check", name)
		}
	}
}

var errPanicked = errors.New("panicked")

// failureWord is a closed word for why a read failed. The text of the error is never logged: a connection error names the host and the login, and nothing here needs more than the class.
func failureWord(err error) string {
	var pg *pgconn.PgError
	var conn *pgconn.ConnectError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, errPanicked):
		return "panicked"
	case errors.Is(err, ErrDiskUnsupported):
		return "disk_unsupported"
	case errors.As(err, &conn):
		return "database_unreachable"
	case errors.As(err, &pg):
		return "sqlstate_" + sqlstateWord(pg.Code)
	}
	return "failed"
}

// sqlstateWord keeps a SQLSTATE to its five letters and digits.
func sqlstateWord(code string) string {
	var b strings.Builder
	for _, r := range code {
		if r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
		if b.Len() == 5 {
			break
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}
