package app

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/breakglass"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/jobengine"
	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/metrics"
	"github.com/coldmail-platform/platform/internal/watch"
)

// THE METRICS OF THE SERVICE (Phase 8, chunk B2; Docs/operations-metrics.md is the list, and a test holds the list and this file to each other). What is registered here is read at SCRAPE time from what the
// process already counts (the job engine, the alert engine, the pool, the watch), plus the one thing only the middleware knows, the requests, which the httpMetrics observer counts as they end. A scrape never
// asks a module anything (the health of a module is what the watch's last probe saw) and asks the database at most once every jobStatsTTL (the jobs by status).
//
// EVERY LABEL VALUE COMES FROM A CLOSED SET: a route pattern (httpapi's routeLabel), a status class, a module id, a job status, an alert kind, a break-glass state, a check name. Nothing that a client sends and
// no id of a job, a user or a mailbox is ever a label, and the registry folds a family that nevertheless grows past metrics.MaxSeries (internal/metrics). A test drives requests with hostile paths and reads the
// exposition back.

// jobStatsTTL is how long the answer of the jobs-by-status query is kept: a scraper that asks every few seconds costs the database one cheap COUNT per this long.
const jobStatsTTL = 15 * time.Second

// jobStatsTimeout bounds that query: a scrape never waits longer for the database.
const jobStatsTimeout = 3 * time.Second

// The closed sets of the job metrics.
var (
	metricModules  = []string{jobs.ModuleVerify, jobs.ModuleSendManaged, jobs.ModuleSendBYO}
	metricStatuses = []string{jobs.StatusDraft, jobs.StatusPreviewed, jobs.StatusConfirmed, jobs.StatusScheduled, jobs.StatusRunning, jobs.StatusPaused, jobs.StatusCancelling, jobs.StatusCompleting,
		jobs.StatusSucceeded, jobs.StatusFailed, jobs.StatusCancelled, jobs.StatusExpired}
	// unsettledStatuses are the statuses whose job the engine is expected to move on: a paused job waits for its user and is not one of them.
	unsettledStatuses = map[string]bool{jobs.StatusConfirmed: true, jobs.StatusScheduled: true, jobs.StatusRunning: true, jobs.StatusCancelling: true, jobs.StatusCompleting: true}
)

// jobStatRow is one (module, status) of the jobs table: how many jobs, and how long ago the oldest of them began waiting (for a cancelling job, since the cancel was asked; for the others, since the confirm).
type jobStatRow struct {
	Module, Status   string
	Count            int64
	OldestAgeSeconds float64
}

// jobStatsSource reads the jobs by module and status. pgJobStats is the real one.
type jobStatsSource interface {
	JobStats(ctx context.Context) ([]jobStatRow, error)
}

type pgJobStats struct{ pool *pgxpool.Pool }

const sqlJobStats = `SELECT module_id, status, count(*)::bigint,
	COALESCE(max(extract(epoch FROM now() - CASE WHEN status = 'cancelling' THEN COALESCE(cancel_requested_at, confirmed_at) ELSE confirmed_at END)), 0)::double precision
	FROM platform.jobs GROUP BY module_id, status`

func (p pgJobStats) JobStats(ctx context.Context) ([]jobStatRow, error) {
	rows, err := p.pool.Query(ctx, sqlJobStats)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []jobStatRow
	for rows.Next() {
		var r jobStatRow
		if err := rows.Scan(&r.Module, &r.Status, &r.Count, &r.OldestAgeSeconds); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// jobStatsCache keeps the answer of a jobStatsSource for ttl, failures included (a database that is down is asked once per ttl, not once per scrape).
type jobStatsCache struct {
	src jobStatsSource
	ttl time.Duration
	now func() time.Time

	mu       sync.Mutex
	at       time.Time
	rows     []jobStatRow
	ok       bool
	failures uint64
}

func (c *jobStatsCache) get(ctx context.Context) (rows []jobStatRow, ok bool, failures uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.src == nil {
		return nil, false, 0
	}
	if now := c.now(); c.at.IsZero() || now.Sub(c.at) >= c.ttl {
		qctx, cancel := context.WithTimeout(ctx, jobStatsTimeout)
		got, err := c.src.JobStats(qctx)
		cancel()
		c.at = now
		if err != nil {
			c.failures++
			c.ok = false // the rows of the last good answer are kept: stale is better than nothing, and the gauge below says it was not fresh
		} else {
			c.rows, c.ok = got, true
		}
	}
	return c.rows, c.ok, c.failures
}

// poolStats is the pool as the metrics report it.
type poolStats struct {
	Acquired, Idle, Total, Max int64
	EmptyAcquires              int64
}

func poolStatsOf(p *pgxpool.Pool) poolStats {
	if p == nil {
		return poolStats{}
	}
	s := p.Stat()
	return poolStats{Acquired: int64(s.AcquiredConns()), Idle: int64(s.IdleConns()), Total: int64(s.TotalConns()), Max: int64(s.MaxConns()), EmptyAcquires: s.EmptyAcquireCount()}
}

// metricsSources is everything the collectors read; a nil source is a part of the service this process does not have (its metrics are simply not reported). Tests fill it with fakes.
type metricsSources struct {
	Version string
	Started time.Time
	Now     func() time.Time

	Engine func() (jobengine.Stats, jobengine.Activity)
	Alerts func() alerts.Stats
	Break  func() breakglass.Status
	Watch  func() watch.Status
	Pool   func() poolStats
	Jobs   jobStatsSource
	// BackupMarker is the path of the backup's last_success marker; "" reports nothing about backups.
	BackupMarker string
}

// httpMetrics is the httpapi.RequestObserver of the service: the requests, their duration and how many are in flight.
type httpMetrics struct {
	requests *metrics.CounterVec
	duration *metrics.HistogramVec
	inFlight metrics.Gauge
}

var _ httpapi.RequestObserver = (*httpMetrics)(nil)

// RequestStarted implements httpapi.RequestObserver.
func (h *httpMetrics) RequestStarted() { h.inFlight.Add(1) }

// RequestDone implements httpapi.RequestObserver.
func (h *httpMetrics) RequestDone(route string, status int, took time.Duration) {
	h.inFlight.Add(-1)
	h.requests.With(route, httpapi.StatusClass(status)).Inc()
	h.duration.With(route).Observe(took.Seconds())
}

// requestBuckets are the upper bounds of the request duration histogram, in seconds: five milliseconds to ten seconds (the longest a handler may take is the step timeout of a module call).
var requestBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// registerMetrics registers every metric of the service in reg and returns the observer of the requests.
func registerMetrics(reg *metrics.Registry, src metricsSources) *httpMetrics {
	if src.Now == nil {
		src.Now = time.Now
	}
	h := &httpMetrics{
		requests: reg.Counter("coldmail_http_requests_total", "Requests served on the public listener, by the route pattern that served them and the class of the status.", "route", "status_class"),
		duration: reg.Histogram("coldmail_http_request_duration_seconds", "Time the public listener took to serve a request, by route pattern.", requestBuckets, "route"),
	}
	h.inFlight = reg.Gauge("coldmail_http_in_flight_requests", "Requests being served on the public listener right now.").With()
	cache := &jobStatsCache{src: src.Jobs, ttl: jobStatsTTL, now: src.Now}

	reg.Collect(func(c *metrics.Collector) {
		version := src.Version
		if version == "" {
			version = "unknown"
		}
		c.Gauge("coldmail_build_info", "The version of this build, always 1.", 1, "version", version)
		if !src.Started.IsZero() {
			c.Gauge("coldmail_process_start_time_seconds", "Start time of this process, in seconds since the Unix epoch.", float64(src.Started.Unix()))
		}
	})
	reg.Collect(func(c *metrics.Collector) { collectEngine(c, src) })
	reg.Collect(func(c *metrics.Collector) { collectJobs(c, src, cache) })
	reg.Collect(func(c *metrics.Collector) { collectAlerts(c, src) })
	reg.Collect(func(c *metrics.Collector) { collectBreakGlass(c, src) })
	reg.Collect(func(c *metrics.Collector) { collectPool(c, src) })
	reg.Collect(func(c *metrics.Collector) { collectWatch(c, src) })
	reg.Collect(func(c *metrics.Collector) { collectBackup(c, src) })
	return h
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// collectEngine reports the job engine's own counters (jobengine.Stats: since the process started, in the instance that has the engine) and whether its loop is running.
func collectEngine(c *metrics.Collector, src metricsSources) {
	if src.Engine == nil {
		return
	}
	st, act := src.Engine()
	for _, m := range []struct {
		name, help string
		v          int64
	}{
		{"coldmail_jobengine_ticks_total", "Passes of the job engine in which this instance led and looked at the jobs.", st.Ticks},
		{"coldmail_jobengine_standby_ticks_total", "Passes of the job engine that the leader gate refused (this instance was a standby).", st.Standby},
		{"coldmail_jobengine_steps_total", "Job steps the engine ran.", st.Steps},
		{"coldmail_jobengine_waits_total", "Steps stopped by a module that could not answer.", st.Waits},
		{"coldmail_jobengine_conflicts_total", "Steps the lifecycle or a race refused: the next pass reads the new state.", st.Conflicts},
		{"coldmail_jobengine_unexpected_total", "Steps that failed for a reason the engine has no word for (logged, retried like a wait).", st.Unexpected},
		{"coldmail_jobengine_panics_total", "Steps (or leader checks) of the engine that panicked; the loop went on.", st.Panics},
		{"coldmail_jobengine_refused_total", "Jobs failed because the module refused them for good.", st.Refused},
	} {
		c.Counter(m.name, m.help, float64(m.v))
	}
	c.Gauge("coldmail_jobengine_running", "1 while the job engine's loop is running in this instance.", b2f(act.Running))
	if !act.LastTickAt.IsZero() {
		c.Gauge("coldmail_jobengine_last_tick_age_seconds", "Seconds since the job engine's last pass began (a standby's passes count: the loop is alive).", src.Now().Sub(act.LastTickAt).Seconds())
	}
}

// collectJobs reports the jobs by module and status, the age of the oldest job the engine has yet to settle, and the cancels. The numbers are the database's, kept for jobStatsTTL.
func collectJobs(c *metrics.Collector, src metricsSources, cache *jobStatsCache) {
	if src.Jobs == nil {
		return
	}
	rows, ok, failures := cache.get(context.Background())
	c.Counter("coldmail_jobs_query_failures_total", "Times the query behind the job metrics failed (the last good numbers are kept).", float64(failures))
	c.Gauge("coldmail_jobs_stats_fresh", "1 when the last query behind the job metrics succeeded.", b2f(ok))
	if rows == nil && !ok {
		return
	}
	known := func(list []string, s string) string {
		for _, x := range list {
			if x == s {
				return s
			}
		}
		return "unknown"
	}
	counts := map[[2]string]int64{}
	oldest := map[string]float64{}
	var cancelling int64
	var cancellingAge float64
	for _, r := range rows {
		mod, status := known(metricModules, r.Module), known(metricStatuses, r.Status)
		counts[[2]string{mod, status}] += r.Count
		if unsettledStatuses[status] && r.OldestAgeSeconds > oldest[mod] {
			oldest[mod] = r.OldestAgeSeconds
		}
		if status == jobs.StatusCancelling {
			cancelling += r.Count
			if r.OldestAgeSeconds > cancellingAge {
				cancellingAge = r.OldestAgeSeconds
			}
		}
	}
	for _, m := range metricModules {
		for _, s := range metricStatuses {
			c.Gauge("coldmail_jobs", "Jobs by module and status.", float64(counts[[2]string{m, s}]), "module", m, "status", s)
		}
		c.Gauge("coldmail_jobs_oldest_unsettled_age_seconds", "Age of the oldest job of the module that the engine has yet to settle (confirmed, scheduled, running, cancelling or completing; a paused job waits for its user and is not counted), 0 when there is none.", oldest[m], "module", m)
	}
	c.Gauge("coldmail_jobs_cancelling", "Jobs that are cancelling, all modules.", float64(cancelling))
	c.Gauge("coldmail_jobs_cancelling_oldest_age_seconds", "Seconds since the oldest cancelling job's cancel was asked, 0 when none is cancelling.", cancellingAge)
}

// collectAlerts reports the alert engine's counters (alerts.Stats), per kind of the closed list and in all.
func collectAlerts(c *metrics.Collector, src metricsSources) {
	if src.Alerts == nil {
		return
	}
	st := src.Alerts()
	for _, kind := range alerts.Kinds() {
		k := st.ByKind[kind]
		c.Counter("coldmail_alerts_raised_total", "Alerts accepted after the dedupe (logged, or queued for delivery), by kind.", float64(k.Raised), "kind", kind)
		c.Counter("coldmail_alerts_delivered_total", "Alerts the receiver answered 2xx, by kind.", float64(k.Delivered), "kind", kind)
		c.Counter("coldmail_alerts_failed_total", "Alerts whose delivery failed for good or were lost at shutdown, by kind.", float64(k.Failed), "kind", kind)
		c.Counter("coldmail_alerts_dropped_total", "Alerts dropped because the delivery queue was full or the notifier was closed, by kind.", float64(k.Dropped), "kind", kind)
		c.Counter("coldmail_alerts_deduped_total", "Alerts not raised because the same key was accepted within the dedupe window, by kind.", float64(k.Deduped), "kind", kind)
	}
	c.Counter("coldmail_alerts_retried_total", "Extra delivery tries made.", float64(st.Retried))
	c.Counter("coldmail_alerts_log_only_total", "Alerts only logged because no webhook address is configured.", float64(st.LogOnly))
	c.Gauge("coldmail_alerts_queue_length", "Alerts waiting for delivery.", float64(st.QueueLen))
	c.Gauge("coldmail_alerts_queue_capacity", "Size of the alert delivery queue.", float64(st.QueueSize))
}

// collectBreakGlass reports the break-glass watch: the state one-hot over its three words, and how long the route has been on.
func collectBreakGlass(c *metrics.Collector, src metricsSources) {
	if src.Break == nil {
		return
	}
	st := src.Break()
	for _, s := range []breakglass.State{breakglass.StateOn, breakglass.StateOff, breakglass.StateUnknown} {
		c.Gauge("coldmail_break_glass_state", "Module 3's credential break-glass route as the watch last saw it: 1 for the state it is in (on, off or unknown: unknown is never off).", b2f(st.State == s), "state", string(s))
	}
	if st.State == breakglass.StateOn && !st.Since.IsZero() {
		c.Gauge("coldmail_break_glass_on_seconds", "Seconds the break-glass route has been seen on without a break.", src.Now().Sub(st.Since).Seconds())
	}
}

func collectPool(c *metrics.Collector, src metricsSources) {
	if src.Pool == nil {
		return
	}
	p := src.Pool()
	for _, s := range []struct {
		state string
		v     int64
	}{{"acquired", p.Acquired}, {"idle", p.Idle}, {"total", p.Total}, {"max", p.Max}} {
		c.Gauge("coldmail_db_pool_connections", "Connections of this instance's database pool, by state (acquired: in use; idle; total opened; max: the pool's limit).", float64(s.v), "state", s.state)
	}
	c.Counter("coldmail_db_pool_empty_acquires_total", "Times a connection was asked of the pool and none was idle (the caller waited or opened one).", float64(p.EmptyAcquires))
}

// collectWatch reports the leader, the modules' health (the watch's last probe: a scrape asks no module) and what the leader's checks last saw.
func collectWatch(c *metrics.Collector, src metricsSources) {
	if src.Watch == nil {
		return
	}
	st := src.Watch()
	now := src.Now()
	c.Gauge("coldmail_leader", "1 on the instance that holds the leader lock (the loops and the alert checks run there), 0 on a standby.", b2f(st.Leading))
	c.Counter("coldmail_leader_losses_total", "Times this instance lost a leader lock it held.", float64(st.Losses))
	c.Gauge("coldmail_seconds_without_leader", "Seconds no instance has been seen holding the leader lock, as this instance counts it (0 while one is).", st.SecondsWithoutLeader)
	for _, m := range st.Modules {
		c.Gauge("coldmail_module_configured", "1 when the platform has an address for the module.", b2f(m.Configured), "module", m.Module)
		if !m.Configured {
			continue
		}
		c.Gauge("coldmail_module_up", "1 when the module's liveness and readiness answered healthy at the last probe, 0 when not.", b2f(m.Up), "module", m.Module)
		c.Gauge("coldmail_module_failed_probes", "Probes of the module in a row that failed.", float64(m.FailedProbes), "module", m.Module)
		c.Gauge("coldmail_module_last_probe_age_seconds", "Seconds since the module was last probed.", now.Sub(m.LastProbe).Seconds(), "module", m.Module)
	}
	c.Counter("coldmail_stale_events_told_total", "Stale job events this process has raised an alert for.", float64(st.StaleTold))
	if !st.DriftCheckedAt.IsZero() {
		rows := map[[2]string]int64{}
		for _, r := range st.Drift {
			rows[[2]string{r.Check, r.Module}] += r.Rows
		}
		for _, check := range []string{watch.CheckBalanceDrift, watch.CheckReserveOverdraw} {
			for _, m := range []string{jobs.ModuleVerify, jobs.ModuleSendManaged} { // the metered modules: module 3 has no credits
				c.Gauge("coldmail_balance_drift_rows", "Rows the last live balance check found, by check and module (0 is healthy). Reported by the leader only.", float64(rows[[2]string{check, m}]), "check", check, "module", m)
			}
		}
		c.Gauge("coldmail_balance_drift_last_check_age_seconds", "Seconds since the live balance check last ran.", now.Sub(st.DriftCheckedAt).Seconds())
	}
	if !st.M3CheckedAt.IsZero() {
		c.Gauge("coldmail_m3_sync_stuck_users", "Users whose wanted module 3 state has not converged for longer than the dial.", float64(st.M3.Users))
		c.Gauge("coldmail_m3_sync_stuck_oldest_age_seconds", "Age of the oldest of them, counted from the change of the entitlement.", float64(st.M3.OldestMinutes*60))
	}
	if !st.DiskCheckedAt.IsZero() {
		c.Gauge("coldmail_disk_used_percent", "Percent of the watched filesystem in use, as df counts it.", st.Disk.UsedPercent())
		c.Gauge("coldmail_disk_total_bytes", "Size of the watched filesystem.", float64(st.Disk.Total))
		c.Gauge("coldmail_disk_available_bytes", "Bytes a user may still write on the watched filesystem.", float64(st.Disk.Avail))
	}
	if !st.DBCheckedAt.IsZero() {
		c.Gauge("coldmail_db_server_connections", "Backends of every database of the server (this platform's included).", float64(st.DB.Used))
		c.Gauge("coldmail_db_server_max_connections", "The server's max_connections.", float64(st.DB.Max))
	}
}

// collectBackup reports the age of the last good backup from the marker the backup scripts write (deploy/backup: `last_success`, a file of key=value lines with `epoch=`; `last_failure` beside it is there when
// the last run failed). It only reads. A marker that cannot be read is reported as absent: the age is not made up.
func collectBackup(c *metrics.Collector, src metricsSources) {
	if src.BackupMarker == "" {
		return
	}
	age, ok := backupMarkerAge(src.BackupMarker, src.Now())
	c.Gauge("coldmail_backup_marker_present", "1 when the backup's last_success marker is there and was read.", b2f(ok))
	if ok {
		c.Gauge("coldmail_backup_last_success_age_seconds", "Seconds since the last complete backup, from the marker the backup scripts write.", age)
	}
	_, err := os.Stat(strings.TrimSuffix(src.BackupMarker, "last_success") + "last_failure")
	c.Gauge("coldmail_backup_failure_marker_present", "1 when the backup's last_failure marker stands beside the success marker (the last run failed).", b2f(err == nil))
}

// backupMarkerAge reads `epoch=<unix seconds>` of the marker; a marker with no usable epoch is judged by its modification time (the scripts say it is the time of the event). It reports false when the file cannot
// be read or the time is in the far future.
func backupMarkerAge(path string, now time.Time) (float64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var at time.Time
	for _, line := range strings.Split(string(b), "\n") {
		if v, found := strings.CutPrefix(strings.TrimSpace(line), "epoch="); found {
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
				at = time.Unix(n, 0)
			}
			break
		}
	}
	if at.IsZero() {
		fi, err := os.Stat(path)
		if err != nil {
			return 0, false
		}
		at = fi.ModTime()
	}
	age := now.Sub(at).Seconds()
	if age < -300 { // a marker from the future is not a backup that ran: a clock that is wrong is not reported as a fresh backup
		return 0, false
	}
	return max(age, 0), true
}
