package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/breakglass"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/jobengine"
	"github.com/coldmail-platform/platform/internal/metrics"
	"github.com/coldmail-platform/platform/internal/watch"
)

// The collectors (metrics.go) over fake sources: what each source says is what the exposition says, a part the process does not have is not reported, every label is in its closed set whatever the source
// gives, the jobs query is asked once per TTL and a failure keeps the last good answer, and Docs/operations-metrics.md and this file name the same metrics.

var metricsNow = time.Date(2031, 5, 6, 7, 8, 9, 0, time.UTC)

type fakeJobStats struct {
	rows  []jobStatRow
	err   error
	calls atomic.Int64
}

func (f *fakeJobStats) JobStats(context.Context) ([]jobStatRow, error) {
	f.calls.Add(1)
	return f.rows, f.err
}

func fullSources() (metricsSources, *fakeJobStats) {
	js := &fakeJobStats{rows: []jobStatRow{
		{"m1", "running", 3, 120}, {"m1", "confirmed", 1, 400}, {"m1", "succeeded", 50, 99999}, {"m2", "cancelling", 2, 90}, {"m2", "running", 1, 30}, {"m2", "paused", 4, 999999},
		{"m3", "completing", 1, 5}, {"m3", "failed", 7, 77777}, {"m9", "weird-status", 5, 1},
	}}
	return metricsSources{
		Version: "9.9.9", Started: metricsNow.Add(-time.Hour), Now: func() time.Time { return metricsNow },
		Engine: func() (jobengine.Stats, jobengine.Activity) {
			return jobengine.Stats{Ticks: 10, Standby: 2, Steps: 30, Waits: 4, Conflicts: 3, Unexpected: 2, Panics: 1, Refused: 5}, jobengine.Activity{Running: true, LastTickAt: metricsNow.Add(-2 * time.Second)}
		},
		Alerts: func() alerts.Stats {
			return alerts.Stats{Retried: 3, LogOnly: 4, QueueLen: 1, QueueSize: 64, ByKind: map[string]alerts.KindStats{alerts.KindJobStale: {Raised: 5, Delivered: 4, Failed: 1, Dropped: 2, Deduped: 6}}}
		},
		Break: func() breakglass.Status {
			return breakglass.Status{State: breakglass.StateOn, Since: metricsNow.Add(-10 * time.Minute), LastProbe: metricsNow}
		},
		Watch: func() watch.Status {
			return watch.Status{
				Leading: true, Losses: 2, SecondsWithoutLeader: 0,
				Modules: []watch.ModuleStatus{
					{Module: "m1", Configured: true, Up: true, LastProbe: metricsNow.Add(-3 * time.Second)},
					{Module: "m2", Configured: true, Up: false, FailedProbes: 4, LastProbe: metricsNow.Add(-3 * time.Second)},
					{Module: "m3", Configured: false},
				},
				Drift: []watch.DriftCount{{Check: watch.CheckBalanceDrift, Module: "m1", Rows: 2}}, DriftCheckedAt: metricsNow.Add(-5 * time.Minute),
				M3: watch.M3Stuck{Users: 3, OldestMinutes: 40}, M3CheckedAt: metricsNow,
				Disk: watch.DiskStat{Total: 1000, Free: 300, Avail: 300}, DiskCheckedAt: metricsNow,
				DB: watch.DBConns{Used: 40, Max: 100}, DBCheckedAt: metricsNow, StaleTold: 7,
			}
		},
		Pool: func() poolStats { return poolStats{Acquired: 2, Idle: 3, Total: 5, Max: 8, EmptyAcquires: 11} },
		Jobs: js,
	}, js
}

func exposition(t *testing.T, src metricsSources) (string, *metrics.Registry) {
	t.Helper()
	reg := metrics.NewRegistry()
	registerMetrics(reg, src)
	var buf bytes.Buffer
	if err := reg.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.String(), reg
}

func sampleOf(t *testing.T, text, series string) string {
	t.Helper()
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, series+" ") {
			return strings.TrimPrefix(l, series+" ")
		}
	}
	return "(absent)"
}

func TestCollectors_EverySourceIsReportedWithTheValuesItGave(t *testing.T) {
	src, _ := fullSources()
	out, _ := exposition(t, src)
	for series, want := range map[string]string{
		`coldmail_build_info{version="9.9.9"}`:                               "1",
		`coldmail_process_start_time_seconds`:                                strconv.FormatInt(metricsNow.Add(-time.Hour).Unix(), 10),
		`coldmail_jobengine_ticks_total`:                                     "10",
		`coldmail_jobengine_standby_ticks_total`:                             "2",
		`coldmail_jobengine_steps_total`:                                     "30",
		`coldmail_jobengine_waits_total`:                                     "4",
		`coldmail_jobengine_conflicts_total`:                                 "3",
		`coldmail_jobengine_unexpected_total`:                                "2",
		`coldmail_jobengine_panics_total`:                                    "1",
		`coldmail_jobengine_refused_total`:                                   "5",
		`coldmail_jobengine_running`:                                         "1",
		`coldmail_jobengine_last_tick_age_seconds`:                           "2",
		`coldmail_jobs{module="m1",status="running"}`:                        "3",
		`coldmail_jobs{module="m1",status="succeeded"}`:                      "50",
		`coldmail_jobs{module="m2",status="draft"}`:                          "0", // zero-filled: a state with no job is a 0, not an absence
		`coldmail_jobs_oldest_unsettled_age_seconds{module="m1"}`:            "400",
		`coldmail_jobs_oldest_unsettled_age_seconds{module="m2"}`:            "90", // the paused job's 999999 is the user's wait, not the engine's
		`coldmail_jobs_oldest_unsettled_age_seconds{module="m3"}`:            "5",
		`coldmail_jobs_cancelling`:                                           "2",
		`coldmail_jobs_cancelling_oldest_age_seconds`:                        "90",
		`coldmail_jobs_stats_fresh`:                                          "1",
		`coldmail_jobs_query_failures_total`:                                 "0",
		`coldmail_alerts_raised_total{kind="job_stale"}`:                     "5",
		`coldmail_alerts_delivered_total{kind="job_stale"}`:                  "4",
		`coldmail_alerts_failed_total{kind="job_stale"}`:                     "1",
		`coldmail_alerts_dropped_total{kind="job_stale"}`:                    "2",
		`coldmail_alerts_deduped_total{kind="job_stale"}`:                    "6",
		`coldmail_alerts_raised_total{kind="module_down"}`:                   "0",
		`coldmail_alerts_retried_total`:                                      "3",
		`coldmail_alerts_queue_length`:                                       "1",
		`coldmail_alerts_queue_capacity`:                                     "64",
		`coldmail_break_glass_state{state="on"}`:                             "1",
		`coldmail_break_glass_state{state="off"}`:                            "0",
		`coldmail_break_glass_state{state="unknown"}`:                        "0",
		`coldmail_break_glass_on_seconds`:                                    "600",
		`coldmail_db_pool_connections{state="acquired"}`:                     "2",
		`coldmail_db_pool_connections{state="idle"}`:                         "3",
		`coldmail_db_pool_connections{state="max"}`:                          "8",
		`coldmail_db_pool_empty_acquires_total`:                              "11",
		`coldmail_leader`:                                                    "1",
		`coldmail_leader_losses_total`:                                       "2",
		`coldmail_module_up{module="m1"}`:                                    "1",
		`coldmail_module_up{module="m2"}`:                                    "0",
		`coldmail_module_failed_probes{module="m2"}`:                         "4",
		`coldmail_module_last_probe_age_seconds{module="m1"}`:                "3",
		`coldmail_module_configured{module="m3"}`:                            "0",
		`coldmail_balance_drift_rows{check="balance_drift",module="m1"}`:     "2",
		`coldmail_balance_drift_rows{check="reserve_overdrawn",module="m2"}`: "0",
		`coldmail_balance_drift_last_check_age_seconds`:                      "300",
		`coldmail_m3_sync_stuck_users`:                                       "3",
		`coldmail_m3_sync_stuck_oldest_age_seconds`:                          "2400",
		`coldmail_disk_used_percent`:                                         "70",
		`coldmail_db_server_connections`:                                     "40",
		`coldmail_db_server_max_connections`:                                 "100",
		`coldmail_stale_events_told_total`:                                   "7",
	} {
		if got := sampleOf(t, out, series); got != want {
			t.Errorf("%s = %s, want %s", series, got, want)
		}
	}
	// module 3 is not configured: it has no up, no probes and no age (a metric that would say 0 for "not asked" is a lie)
	for _, absent := range []string{`coldmail_module_up{module="m3"}`, `coldmail_module_failed_probes{module="m3"}`, `coldmail_module_last_probe_age_seconds{module="m3"}`} {
		if got := sampleOf(t, out, absent); got != "(absent)" {
			t.Errorf("%s = %s for a module that is not configured, want absent", absent, got)
		}
	}
	// the weird row (module m9, status weird-status) is `unknown`, never a label of its own
	if got := sampleOf(t, out, `coldmail_jobs{module="unknown",status="unknown"}`); got != "(absent)" && strings.Contains(out, "m9") {
		t.Errorf("a module of the database became a label:\n%s", out)
	}
	if strings.Contains(out, "m9") || strings.Contains(out, "weird-status") {
		t.Errorf("a value of the database became a label")
	}
	lintExposition(t, out)
}

func TestCollectors_APartTheProcessDoesNotHaveIsNotReported(t *testing.T) {
	out, _ := exposition(t, metricsSources{Now: func() time.Time { return metricsNow }})
	for _, absent := range []string{"coldmail_jobengine_", "coldmail_jobs", "coldmail_alerts_", "coldmail_break_glass", "coldmail_db_pool", "coldmail_leader", "coldmail_module_", "coldmail_backup_", "coldmail_disk_"} {
		if strings.Contains(out, absent) {
			t.Errorf("an empty source reported %s:\n%s", absent, out)
		}
	}
	if !strings.Contains(out, `coldmail_build_info{version="unknown"} 1`) {
		t.Errorf("the build info is missing:\n%s", out)
	}
	// the control: a standby's watch reports its leader gauge and modules but none of the leader's own checks (they were never judged)
	src, _ := fullSources()
	w := src.Watch()
	w.Leading, w.DriftCheckedAt, w.M3CheckedAt, w.DiskCheckedAt, w.DBCheckedAt = false, time.Time{}, time.Time{}, time.Time{}, time.Time{}
	src.Watch = func() watch.Status { return w }
	out, _ = exposition(t, src)
	if sampleOf(t, out, "coldmail_leader") != "0" || strings.Contains(out, "coldmail_balance_drift_rows") || strings.Contains(out, "coldmail_disk_used_percent") || strings.Contains(out, "coldmail_m3_sync_stuck_users") {
		t.Errorf("a standby reported the leader's checks:\n%s", out)
	}
}

func TestJobStatsCache_AsksOncePerTTLAndAFailureKeepsTheLastGoodAnswer(t *testing.T) {
	src, js := fullSources()
	now := metricsNow
	src.Now = func() time.Time { return now }
	reg := metrics.NewRegistry()
	registerMetrics(reg, src)
	scrape := func() string {
		var b bytes.Buffer
		if err := reg.Write(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	for i := 0; i < 5; i++ { // five scrapes inside 15 seconds: one query
		scrape()
		now = now.Add(2 * time.Second)
	}
	if n := js.calls.Load(); n != 1 {
		t.Fatalf("%d queries for five scrapes within the TTL, want 1", n)
	}
	now = now.Add(jobStatsTTL) // past the TTL: the next scrape asks again
	scrape()
	if n := js.calls.Load(); n != 2 {
		t.Fatalf("%d queries after the TTL, want 2", n)
	}
	// the database goes away: the last good numbers stay, the gauge says they are not fresh, the failure is counted, and the database is asked once per TTL and not once per scrape
	js.err = errors.New("connection refused")
	now = now.Add(jobStatsTTL)
	out := scrape()
	scrape()
	scrape()
	if n := js.calls.Load(); n != 3 {
		t.Fatalf("%d queries after one failed one and two more scrapes, want 3", n)
	}
	if got := sampleOf(t, out, `coldmail_jobs{module="m1",status="running"}`); got != "3" {
		t.Errorf("the last good answer was dropped: %s", got)
	}
	if sampleOf(t, out, "coldmail_jobs_stats_fresh") != "0" || sampleOf(t, out, "coldmail_jobs_query_failures_total") != "1" {
		t.Errorf("a failed query is not visible:\n%s", out)
	}
	js.err = nil
	now = now.Add(jobStatsTTL)
	if out = scrape(); sampleOf(t, out, "coldmail_jobs_stats_fresh") != "1" {
		t.Error("a recovered query is still not fresh")
	}
	// the control of the TTL itself: a source that is never asked costs nothing
	if (&jobStatsCache{}).src != nil {
		t.Error("a zero cache has a source")
	}
}

func TestBackupMarker_TheAgeComesFromTheEpochOfTheMarkerTheScriptsWrite(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "last_success")
	write := func(body string) {
		if err := os.WriteFile(marker, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	scrapeBackup := func() string {
		src := metricsSources{Now: func() time.Time { return metricsNow }, BackupMarker: marker}
		out, _ := exposition(t, src)
		return out
	}
	// the marker as deploy/backup/dump.sh writes it
	write(fmt.Sprintf("epoch=%d\niso=2031-05-06T05:08:09Z\nname=coldmail-20310506T050809Z\nbytes=12345\nsha256=abc\nfacts=40\n", metricsNow.Add(-2*time.Hour).Unix()))
	out := scrapeBackup()
	if sampleOf(t, out, "coldmail_backup_last_success_age_seconds") != "7200" || sampleOf(t, out, "coldmail_backup_marker_present") != "1" || sampleOf(t, out, "coldmail_backup_failure_marker_present") != "0" {
		t.Errorf("a good marker:\n%s", out)
	}
	// the failure marker beside it
	if err := os.WriteFile(filepath.Join(dir, "last_failure"), []byte("epoch=1\nexit=3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out = scrapeBackup(); sampleOf(t, out, "coldmail_backup_failure_marker_present") != "1" {
		t.Errorf("the failure marker was not seen:\n%s", out)
	}
	// no epoch: the modification time of the file is the time of the event
	write("name=x\n")
	old := metricsNow.Add(-30 * time.Hour)
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatal(err)
	}
	if out = scrapeBackup(); sampleOf(t, out, "coldmail_backup_last_success_age_seconds") != "108000" {
		t.Errorf("a marker with no epoch:\n%s", out)
	}
	// a marker from the future is not a fresh backup, a garbled epoch falls back to the file time, and a marker that is not there is `not present` and has no age
	write(fmt.Sprintf("epoch=%d\n", metricsNow.Add(48*time.Hour).Unix()))
	if out = scrapeBackup(); sampleOf(t, out, "coldmail_backup_marker_present") != "0" || strings.Contains(out, "last_success_age") {
		t.Errorf("a marker from the future:\n%s", out)
	}
	write("epoch=not-a-number\n")
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatal(err)
	}
	if out = scrapeBackup(); sampleOf(t, out, "coldmail_backup_last_success_age_seconds") != "108000" {
		t.Errorf("a garbled epoch:\n%s", out)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if out = scrapeBackup(); sampleOf(t, out, "coldmail_backup_marker_present") != "0" || strings.Contains(out, "last_success_age") {
		t.Errorf("a missing marker:\n%s", out)
	}
	// no marker configured: nothing about backups at all
	out, _ = exposition(t, metricsSources{Now: func() time.Time { return metricsNow }})
	if strings.Contains(out, "coldmail_backup_") {
		t.Errorf("backup metrics with no marker configured:\n%s", out)
	}
}

// ---- the documentation of the metrics ----------------------------------------------------------------------------------------------------------------------------------------------------------

// docMetricRow reads the table of Docs/operations-metrics.md: | `name` | type | labels | meaning |
var docMetricRow = regexp.MustCompile("^\\| `(coldmail_[a-z0-9_]+)` \\| (counter|gauge|histogram) \\| ([^|]*) \\|")

func TestOperationsMetricsDoc_NamesExactlyTheMetricsTheServiceCanEmitWithTheirTypesAndLabels(t *testing.T) {
	b, err := os.ReadFile(filepath.FromSlash("../../Docs/operations-metrics.md"))
	if err != nil {
		t.Fatalf("a test that cannot read its document fails: %v", err)
	}
	type docMetric struct{ kind, labels string }
	doc := map[string]docMetric{}
	for _, l := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		if m := docMetricRow.FindStringSubmatch(l); m != nil {
			doc[m[1]] = docMetric{m[2], strings.ReplaceAll(strings.TrimSpace(m[3]), "`", "")}
		}
	}
	if len(doc) < 40 {
		t.Fatalf("found %d metrics in the document: the instrument matched (almost) nothing", len(doc))
	}

	// everything the service can emit: the full sources, a leader, a configured backup marker, and a request of every kind so the request families are there
	src, _ := fullSources()
	src.BackupMarker = filepath.Join(t.TempDir(), "last_success")
	_ = os.WriteFile(src.BackupMarker, []byte("epoch=1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(filepath.Dir(src.BackupMarker), "last_failure"), []byte("x"), 0o644)
	reg := metrics.NewRegistry()
	obs := registerMetrics(reg, src)
	mustSet(t, config.Config{Security: config.SecurityDials{RateLimitEnabled: true, LoginPerMinuteIP: 1, LoginPerMinuteAccount: 1, RefreshPerMinuteIP: 1, SessionPerMinuteIP: 1, APIPerMinuteUser: 1, APIAnonPerMinuteIP: 1, AdminPerMinute: 1}, UnsubscribeRatePerMin: 1}).Limits.Register(reg) // the rate limiter registers its own two metrics (Phase 8 B4, security.go)
	obs.RequestStarted()
	obs.RequestDone("GET /v1/jobs", 200, time.Millisecond)
	// the overflow counter has a series only once a family overflowed: make one that does, and leave it out of the comparison
	const overflowing = "coldmail_test_overflowing_total"
	over := reg.Counter(overflowing, "A family of this test that overflows on purpose.", "k")
	for i := 0; i <= metrics.MaxSeries; i++ {
		over.With(strconv.Itoa(i)).Inc()
	}
	var buf bytes.Buffer
	if err := reg.Write(&buf); err != nil {
		t.Fatal(err)
	}
	type emitted struct {
		kind   string
		labels map[string]bool
	}
	got := map[string]*emitted{}
	typeOf := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if rest, ok := strings.CutPrefix(l, "# TYPE "); ok {
			f := strings.Fields(rest)
			typeOf[f[0]] = f[1]
			continue
		}
		if strings.HasPrefix(l, "#") {
			continue
		}
		m := metricLine.FindStringSubmatch(l)
		name := m[1]
		for _, suffix := range []string{"_bucket", "_sum", "_count"} {
			if base := strings.TrimSuffix(name, suffix); base != name && typeOf[base] == "histogram" {
				name = base
			}
		}
		e := got[name]
		if e == nil {
			e = &emitted{kind: typeOf[name], labels: map[string]bool{}}
			got[name] = e
		}
		for _, p := range labelPair.FindAllStringSubmatch(m[2], -1) {
			if p[1] != "le" {
				e.labels[p[1]] = true
			}
		}
	}
	var missingInDoc, missingInCode, wrong []string
	delete(got, overflowing)
	for name, e := range got {
		d, ok := doc[name]
		if !ok {
			missingInDoc = append(missingInDoc, name)
			continue
		}
		var ls []string
		for l := range e.labels {
			ls = append(ls, l)
		}
		sort.Strings(ls)
		want := strings.Join(ls, ", ")
		if d.kind != e.kind || (d.labels != want && !(d.labels == "none" && want == "")) {
			wrong = append(wrong, fmt.Sprintf("%s: documented %s [%s], emitted %s [%s]", name, d.kind, d.labels, e.kind, want))
		}
	}
	for name := range doc {
		if _, ok := got[name]; !ok {
			missingInCode = append(missingInCode, name)
		}
	}
	sort.Strings(missingInDoc)
	sort.Strings(missingInCode)
	if len(missingInDoc)+len(missingInCode)+len(wrong) != 0 {
		t.Errorf("Docs/operations-metrics.md and the service disagree:\n  emitted and not documented: %v\n  documented and not emitted: %v\n  type or labels differ: %v", missingInDoc, missingInCode, wrong)
	}
}

// mustSet builds the security kit of a configuration (the rate limiter that registers coldmail_ratelimit_*).
func mustSet(t *testing.T, cfg config.Config) securityKit {
	t.Helper()
	k, err := newSecurity(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return k
}
