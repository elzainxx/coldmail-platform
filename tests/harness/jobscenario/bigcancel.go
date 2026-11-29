//go:build harness

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	m1 "github.com/coldmail-platform/platform/internal/adapters/m1"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// STAGE J8: A CANCEL OF A BIG JOB (Phase 8, chunk A1; tests/harness/jobs/stage.sh, jobs_j8). A verification job of 100,000 distinct addresses (the longest list the job API takes) is created, previewed and confirmed
// through the platform's HTTP API, the engine starts it, and the moment module 1 holds it (and has settled its first row, so that the money half of the proof has something to hold) its user CANCELS it through
// the API. What is measured is the time from the cancel request until the platform job is `cancelled`, and the assertion is the target of the dial (PLATFORM_CANCEL_TARGET_SECONDS: this program reads the dial's
// DEFAULT from internal/config, it names no number of its own). A job of 10,240 rows ended in seconds and one of 50,000 or 100,000 stayed `cancelling` for a quarter of an hour with nothing recorded: the
// numbers this prints are what says WHERE the time went.
//
// THE MEASUREMENT IS NOT HELPED: while the platform job is cancelling, this program only READS (the job, its results count, module 1's own status, one page of the platform's results). It does not call module 1's
// cancel route, which would do the engine's work for it and hide a cancel that does not end. Only when the window (the target plus a grace) has passed with the job still not terminal does it call module 1's cancel
// route ITSELF, once, with a long timeout, to learn how long that route takes (the engine's own calls are cut off at the client's per-attempt timeout), and it then waits a while longer to see the job end: the
// assertion has already failed by then; what follows is evidence.
//
// WHAT IS PRINTED (one JSON object per line; `bigcancel` is the compact summary and is ALWAYS printed once the job exists; `bigcancel_sample` is one sample every five seconds and is printed in full only when
// the stage fails; `OK <name>` one line per property that holds, the names are bigCancelOKs and the stage's JOBS_J8_OKS).
//
//	bigcancel_phase    create+preview, confirm and the start (confirm until the job is running), each with its seconds
//	bigcancel_sample   t (seconds since the cancel request), the job's status, its results (all, and module 1's), module 1's own totals read with the user's key and how long that read took, and how long
//	                   one `GET /v1/jobs/{id}/results?limit=1000` page of the platform took
//	bigcancel_m1_cancel  (only when the window passed) module 1's cancel route called by hand: its seconds and its answer or its failure
//	bigcancel_db       the DATABASE's own truth about the job (bigcancel_db.go), at the first sample, about every 15 seconds and once at the end: module 1's work items of the job by status with their locks,
//	                   the job's cancelled_at against now(), the sessions and locks of the database, the job's rows against their work items, the table's statistics, and once the plan of the claim
//	bigcancel_m1_status_raw  module 1's own GET /v1/jobs/{id} body, once at the end
//	bigcancel          the summary: the seconds from the cancel request to `cancelled` by this program's clock and by the database's, the database's split (cancelling to completing, completing to
//	                   cancelled), module 1's own totals at the end, the slowest page and the slowest status read of the samples

// bigCancelOKs are the names of the properties bigcancel prints as `OK <name>`, in order. The stage's JOBS_J8_OKS holds the same list, in the same order (stage-selftest.sh compares the two).
var bigCancelOKs = []string{
	"cancel_reached_cancelled_within_the_target",
	"job_cancelled_with_its_dates",
	"every_row_has_one_result_and_results_equal_rows",
	"one_charge_per_item",
	"charges_equal_results_with_a_unit",
	"charges_only_for_rows_module_1_settled",
	"settlement_drift_empty",
	"balance_drift_empty",
	"reserve_closed",
	"one_release_per_reserve",
	"module_report_covers_the_pending_rows",
	"module_report_equals_results",
	"module_totals_settled_plus_cancelled_equal_submitted",
	"module_holds_the_job_once",
	"events_legal_and_once_each",
	"cancel_slow_event_only_when_past_the_target",
	"proof_not_vacuous",
	"control_checks_detect_corruption",
}

// bigCancelPath is the path of a job that ran and was cancelled while it ran: every hop once, in this order.
var bigCancelPath = []string{"draft>previewed", "previewed>confirmed", "confirmed>running", "running>cancelling", "cancelling>completing", "completing>cancelled"}

// bigCancelMinSweep is how many rows module 1 must have cancelled for the proof to be a proof of a BIG sweep: the job of 10,240 rows that passes today is the floor.
const bigCancelMinSweep = 10000

// m1Key is the caller key the platform derives for a user (the secret and key version the instances were given): the scenario reads module 1's own report with it, as verify does.
func m1Key(user string) (config.Secret, error) {
	secret, err := env("JOBS_M1_KEY_SECRET")
	if err != nil {
		return "", err
	}
	version := 1
	if v := envOr("JOBS_M1_KEY_VERSION", "1"); v != "1" {
		n, perr := strconv.Atoi(v)
		if perr != nil {
			return "", failf(exitFail, "JOBS_M1_KEY_VERSION is not a number")
		}
		version = n
	}
	derived, err := tenant.DeriveM1KeyVersion(config.Secret(secret), version, user)
	if err != nil {
		return "", failf(exitFail, "the user's module 1 key cannot be derived: %v", err)
	}
	return derived, nil
}

// m1Client is module 1's adapter for a user, with that key.
func m1Client(user string, timeout time.Duration, retries int) (*m1.Adapter, error) {
	derived, err := m1Key(user)
	if err != nil {
		return nil, err
	}
	ad, err := m1.New(envOr("JOBS_M1_URL", "http://m1:8080"), derived, nil, modclient.Options{Timeout: timeout, Retries: retries, Backoff: 250 * time.Millisecond})
	if err != nil {
		return nil, failf(exitFail, "the module 1 client cannot be built: %v", err)
	}
	return ad, nil
}

// bcSample is what was read of the job at one instant of the wait.
type bcSample struct {
	T          float64 // seconds since the cancel request
	Status     string
	Results    int64 // every result the job holds
	ModResults int64 // the results of module 1's answers
	M1         string
	M1MS       int64 // how long the read of module 1's status took
	PageMS     int64 // how long one page of the platform's results took
	PageCode   int   // the HTTP status of that page (0: no answer)
	PageRows   int
	Err        string
}

func (s bcSample) line() string {
	out := fmt.Sprintf("t=%.1fs job=%s results=%d (module %d) module1[%s] module1_status=%dms results_page=%dms (http %d, %d rows)", s.T, s.Status, s.Results, s.ModResults, s.M1, s.M1MS, s.PageMS, s.PageCode, s.PageRows)
	if s.Err != "" {
		out += " error: " + s.Err
	}
	return out
}

func m1Brief(st m1.JobStatus) string {
	return fmt.Sprintf("%s complete=%t submitted=%d settled=%d cancelled=%d pending=%d cancel_requested=%t", st.Status, st.Complete, st.Totals.Submitted, st.Totals.Settled, st.Totals.Cancelled, st.Totals.Pending, st.CancelRequested)
}

type bigCancel struct {
	d    *db
	sg   *signer
	api  string
	user string
	job  string
	ref  string

	rows, pending int
	target        time.Duration
	grace, diag   time.Duration // how long the wait went on after the target, and after module 1's cancel route was called by hand
	diagEvery     time.Duration // how often the database's own truth about the job is read (bigcancel_db.go)

	mu      sync.Mutex
	samples []bcSample

	createS, confirmS, startS float64
	cancelReqMS               int64
	clientSeconds             float64 // from the cancel request to the poll that saw the job cancelled; -1 while it has not
	dbSeconds                 float64 // finished_at - cancel_requested_at, the database's clock; -1 while it is unknown
	toCompleting, toCancelled float64 // the database's split of the wait (seconds from the cancel request); -1 when unknown
	seen                      map[string]float64
	m1CancelS                 float64 // module 1's cancel route called by hand; -1 when it was not
	m1CancelAnswer            string
	finalStatus               string
	m1Final                   string
	charged                   int
	failed                    bool
}

func (b *bigCancel) addSample(s bcSample) {
	b.mu.Lock()
	b.samples = append(b.samples, s)
	b.mu.Unlock()
}

func (b *bigCancel) snapshot() []bcSample {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]bcSample(nil), b.samples...)
}

// sampleOnce reads the job, module 1's own status and one page of the platform's results, each with its own bound, and never fails: what could not be read is in the sample.
func (b *bigCancel) sampleOnce(ctx context.Context, d *db, ad *m1.Adapter, t0 time.Time) bcSample {
	s := bcSample{T: time.Since(t0).Seconds()}
	if h, err := d.head(ctx, b.job); err == nil {
		s.Status = h.Status
	} else {
		s.Err += "job: " + clip(err.Error(), 100) + "; "
	}
	if err := d.c.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE origin = 'module') FROM platform.job_results WHERE job_id = $1::uuid`, b.job).Scan(&s.Results, &s.ModResults); err != nil {
		s.Err += "results: " + clip(d.scrub(err).Error(), 100) + "; "
	}
	m0 := time.Now()
	if st, err := ad.Status(ctx, b.ref); err == nil {
		s.M1 = m1Brief(st)
	} else {
		s.M1 = "error: " + clip(err.Error(), 100)
	}
	s.M1MS = time.Since(m0).Milliseconds()
	p0 := time.Now()
	a, err := call(ctx, httpClient(2*time.Minute), b.api, http.MethodGet, "/v1/jobs/"+b.job+"/results?limit=1000", b.sg.mint(b.user, time.Now()), nil, nil)
	s.PageMS = time.Since(p0).Milliseconds()
	if err != nil {
		s.Err += "page: " + clip(err.Error(), 100) + "; "
	} else {
		s.PageCode = a.Status
		var body struct {
			Results []json.RawMessage `json:"results"`
		}
		if json.Unmarshal(a.Body, &body) == nil {
			s.PageRows = len(body.Results)
		}
	}
	return s
}

// sampler takes a sample at once and then every `every`, until ctx ends (a read that is still waiting for module 1 ends with it). It has a database connection of its own (a connection is for one goroutine).
func (b *bigCancel) sampler(ctx context.Context, t0 time.Time, every time.Duration, done chan<- struct{}) {
	defer close(done)
	d, err := connect(ctx)
	if err != nil {
		b.addSample(bcSample{T: time.Since(t0).Seconds(), Err: "the sampler could not connect: " + clip(err.Error(), 100)})
		return
	}
	defer d.close()
	ad, err := m1Client(b.user, 90*time.Second, 0)
	if err != nil {
		b.addSample(bcSample{T: time.Since(t0).Seconds(), Err: "the sampler has no module 1 client: " + clip(err.Error(), 100)})
		return
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	var lastDB time.Time
	for {
		b.addSample(b.sampleOnce(ctx, d, ad, t0))
		if first := lastDB.IsZero(); first || time.Since(lastDB) >= b.diagEvery { // the database's own truth: at the first sample and then about every diagEvery (15 s)
			printDB(time.Since(t0).Seconds(), dbTruth(ctx, d, b.ref, first))
			lastDB = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// hops is the status moves of a job, in order, with the database's time of each.
type bcHop struct {
	To string
	At time.Time
}

func (d *db) hops(ctx context.Context, job string) ([]bcHop, error) {
	rs, err := d.c.Query(ctx, `SELECT to_status, created_at FROM platform.job_events WHERE job_id = $1::uuid AND kind = 'transition' ORDER BY id`, job)
	if err != nil {
		return nil, d.scrub(err)
	}
	defer rs.Close()
	var out []bcHop
	for rs.Next() {
		var h bcHop
		if err := rs.Scan(&h.To, &h.At); err != nil {
			return nil, d.scrub(err)
		}
		out = append(out, h)
	}
	return out, d.scrub(rs.Err())
}

func cmdBigCancel(args []string) error {
	fs := flags("bigcancel")
	var api string
	var rows, bad, dup, target, grace, startTimeout, diagWait, sampleEvery int
	fs.StringVar(&api, "api", "http://jobs-a:8080", "the platform instance to call")
	fs.IntVar(&rows, "rows", 100000, "lines in the list (the job API takes at most 100000)")
	fs.IntVar(&bad, "bad", 20, "of which malformed")
	fs.IntVar(&dup, "dup", 20, "of which repeats of an earlier address")
	fs.IntVar(&target, "target", config.DefaultCancelTargetSeconds, "seconds a cancel may take: the default of PLATFORM_CANCEL_TARGET_SECONDS (the instances run with the default)")
	fs.IntVar(&grace, "grace", 120, "seconds to go on waiting after the target, for the measurement: the assertion is the target, the rest is evidence")
	fs.IntVar(&startTimeout, "start-timeout", 900, "seconds to wait for the engine to start the job (module 1 takes the whole list in one request)")
	fs.IntVar(&diagWait, "diag-wait", 180, "seconds to wait after module 1's cancel route was called by hand (only when the window passed with the job not terminal)")
	fs.IntVar(&sampleEvery, "sample-s", 5, "seconds between two samples")
	var diagEvery int
	fs.IntVar(&diagEvery, "diag-s", 15, "seconds between two reads of the database's own truth about the job (module 1's work items by status, the sessions, the locks: bigcancel_db.go)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if rows < 1000 || rows > 100000 || target < 1 || grace < 0 || startTimeout < 10 || diagWait < 0 || sampleEvery < 1 || diagEvery < 1 {
		return failf(exitUsage, "--rows is 1000 to 100000, --target at least 1, --grace and --diag-wait at least 0, --start-timeout at least 10, --sample-s and --diag-s at least 1")
	}
	ctx, cancel := ctxFor(75 * time.Minute)
	defer cancel()
	sg, err := newSigner()
	if err != nil {
		return err
	}
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	b := &bigCancel{d: d, sg: sg, api: api, rows: rows, target: time.Duration(target) * time.Second, grace: time.Duration(grace) * time.Second, diag: time.Duration(diagWait) * time.Second, diagEvery: time.Duration(diagEvery) * time.Second, clientSeconds: -1, dbSeconds: -1, toCompleting: -1, toCancelled: -1, m1CancelS: -1, seen: map[string]float64{}}
	err = b.run(ctx, bad, dup, grace, startTimeout, diagWait, sampleEvery)
	if b.job != "" {
		b.failed = b.failed || err != nil
		b.summary()
		if err != nil {
			b.printSamples()
		}
	}
	return err
}

func (b *bigCancel) run(ctx context.Context, bad, dup, grace, startTimeout, diagWait, sampleEvery int) error {
	// ---- the list, the draft, the preview and the confirm, through the API ----
	t := time.Now()
	job, user, err := createJob(ctx, b.d, b.sg, createOpts{api: b.api, module: "m1", rows: b.rows, bad: bad, dup: dup, httpTimeout: 10 * time.Minute})
	b.job, b.user = job, user
	if err != nil {
		return err
	}
	b.pending = b.rows - bad - dup
	b.createS = time.Since(t).Seconds()
	fact("bigcancel_phase", "phase", "create_and_preview", "seconds", round1(b.createS), "rows", b.rows)
	t = time.Now()
	if err := confirmJob(ctx, b.d, b.sg, confirmOpts{api: b.api, job: job, expect: "ok", timeout: 10 * time.Minute}); err != nil {
		return err
	}
	b.confirmS = time.Since(t).Seconds()
	fact("bigcancel_phase", "phase", "confirm", "seconds", round1(b.confirmS))

	// ---- the engine starts the job: module 1 holds it ----
	t = time.Now()
	deadline := t.Add(time.Duration(startTimeout) * time.Second)
	for {
		h, err := b.d.head(ctx, job)
		if err != nil {
			return err
		}
		if h.Status == "running" && h.ModuleRef != "" {
			b.ref = h.ModuleRef
			break
		}
		if terminal(h.Status) || pastRunning(h.Status) {
			return failf(exitFail, "job %s is %s before it was ever seen running: the engine did not start it as a job to cancel (waited %.0f s)", job, h.Status, time.Since(t).Seconds())
		}
		if time.Now().After(deadline) {
			return failf(exitFail, "job %s is still %s %d s after its confirm: the engine did not hand the list of %d rows to module 1 (see the engine's slow-step lines for it)", job, h.Status, startTimeout, b.pending)
		}
		time.Sleep(250 * time.Millisecond)
	}
	b.startS = time.Since(t).Seconds()
	fact("bigcancel_phase", "phase", "start", "seconds", round1(b.startS), "module_ref", b.ref)

	// module 1 holds the job; it is given until it has settled its first row (so that the money half of the proof holds something), at most thirty seconds, and then the user cancels
	ad, err := m1Client(user, 60*time.Second, 1)
	if err != nil {
		return err
	}
	settleBy := time.Now().Add(30 * time.Second)
	for time.Now().Before(settleBy) {
		if st, err := ad.Status(ctx, b.ref); err == nil && st.Totals.Settled >= 1 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}

	// ---- THE CANCEL, as the user, through the API ----
	t0 := time.Now()
	a, err := call(ctx, httpClient(2*time.Minute), b.api, http.MethodPost, "/v1/jobs/"+job+"/cancel", b.sg.mint(user, time.Now()), nil, nil)
	b.cancelReqMS = time.Since(t0).Milliseconds()
	if err != nil {
		return err
	}
	var cj jobBody
	if a.Status != http.StatusOK || json.Unmarshal(a.Body, &cj) != nil || cj.Job.Status != "cancelling" {
		fact("bigcancel_cancel", "outcome", "refused", "status", a.Status, "code", orDash(a.ErrorCode), "job_status", cj.Job.Status)
		return failf(exitRefused, "the user's cancel of the running job answered %d %s with the job %q, want 200 and cancelling (request %s)", a.Status, orDash(a.ErrorCode), cj.Job.Status, orDash(a.RequestID))
	}
	fact("bigcancel_cancel", "outcome", "ok", "request_ms", b.cancelReqMS, "job_status", cj.Job.Status)
	b.seen["cancelling"] = 0

	sctx, stopSampler := context.WithCancel(ctx)
	done := make(chan struct{})
	go b.sampler(sctx, t0, time.Duration(sampleEvery)*time.Second, done)
	defer func() { // the sampler ends before the job's own numbers are read, whatever way this function ends
		stopSampler()
		<-done
	}()

	// ---- the wait: this program only reads ----
	window := time.Now().Add(b.target + time.Duration(grace)*time.Second)
	termAt := b.waitTerminal(ctx, t0, window)
	if termAt < 0 {
		// the window passed with the job not terminal: module 1's cancel route is called by hand, once, with a long timeout, to learn how long it takes; then the job gets a while longer
		ad5, err := m1Client(user, 5*time.Minute, 0)
		if err != nil {
			return err
		}
		c0 := time.Now()
		res, cerr := ad5.Cancel(ctx, b.ref)
		b.m1CancelS = time.Since(c0).Seconds()
		if cerr != nil {
			b.m1CancelAnswer = "failed: " + clip(cerr.Error(), 200)
		} else {
			b.m1CancelAnswer = res.Outcome + " (" + m1Brief(res.Status) + ")"
		}
		fact("bigcancel_m1_cancel", "after_s", round1(time.Since(t0).Seconds()), "seconds", round1(b.m1CancelS), "answer", b.m1CancelAnswer)
		termAt = b.waitTerminal(ctx, t0, time.Now().Add(time.Duration(diagWait)*time.Second))
	}
	stopSampler()
	<-done
	// the last look, whatever the verdict: the database's own truth once more (with the claim's plan) and module 1's raw status body, before anything else is read
	printDB(time.Since(t0).Seconds(), dbTruth(ctx, b.d, b.ref, true))
	rawM1Status(ctx, user, b.ref)
	return b.verify(ctx, t0, termAt)
}

// waitTerminal polls the job every 250 ms until it is terminal (it returns the seconds since t0 by this program's clock) or the window ends (-1). It records when each status was first seen.
func (b *bigCancel) waitTerminal(ctx context.Context, t0, until time.Time) float64 {
	for {
		h, err := b.d.head(ctx, b.job)
		if err == nil {
			at := time.Since(t0).Seconds()
			b.mu.Lock()
			if _, ok := b.seen[h.Status]; !ok {
				b.seen[h.Status] = at
			}
			b.finalStatus = h.Status
			b.mu.Unlock()
			if terminal(h.Status) {
				return at
			}
		}
		if time.Now().After(until) || ctx.Err() != nil {
			return -1
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

// timeline is "cancelling 0.0 s, completing 38.2 s, cancelled 41.0 s" by the database's clock when it is known, else by this program's.
func (b *bigCancel) timeline() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	type kv struct {
		s string
		t float64
	}
	var all []kv
	for s, t := range b.seen {
		all = append(all, kv{s, t})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].t < all[j].t })
	var parts []string
	for _, e := range all {
		parts = append(parts, fmt.Sprintf("%s first seen %.1f s", e.s, e.t))
	}
	return strings.Join(parts, ", ")
}

func (b *bigCancel) peaks() (pageMS, m1MS int64) {
	for _, s := range b.snapshot() {
		pageMS, m1MS = max(pageMS, s.PageMS), max(m1MS, s.M1MS)
	}
	return pageMS, m1MS
}

func (b *bigCancel) lastSample() string {
	s := b.snapshot()
	if len(s) == 0 {
		return "no sample was taken"
	}
	return s[len(s)-1].line()
}

// summary prints the compact line: always, once the job exists.
func (b *bigCancel) summary() {
	pageMS, m1MS := b.peaks()
	b.mu.Lock()
	defer b.mu.Unlock()
	fact("bigcancel", "job", b.job, "rows", b.rows, "pending", b.pending, "target_s", int(b.target/time.Second), "status", b.finalStatus,
		"cancel_to_cancelled_s", round1(b.clientSeconds), "cancel_to_cancelled_db_s", round1(b.dbSeconds), "cancelling_to_completing_db_s", round1(b.toCompleting), "completing_to_cancelled_db_s", round1(b.toCancelled-b.toCompleting),
		"cancel_request_ms", b.cancelReqMS, "create_s", round1(b.createS), "confirm_s", round1(b.confirmS), "start_s", round1(b.startS), "samples", len(b.samples),
		"max_results_page_ms", pageMS, "max_module1_status_ms", m1MS, "module1_cancel_route_s", round1(b.m1CancelS), "module1_final", b.m1Final, "charged", b.charged, "verdict", map[bool]string{true: "FAILED", false: "ok"}[b.failed])
}

// printSamples prints every sample (the stage failed: the evidence is all of them).
func (b *bigCancel) printSamples() {
	for i, s := range b.snapshot() {
		fact("bigcancel_sample", "n", i+1, "line", s.line())
	}
}

// verify judges the finished (or never finished) job. termAt is when this program saw it terminal, or -1.
func (b *bigCancel) verify(ctx context.Context, t0 time.Time, termAt float64) error {
	d := b.d
	var v verdict
	h, err := d.head(ctx, b.job)
	if err != nil {
		return err
	}
	pageMS, m1MS := b.peaks()
	checkTarget := func(problems []string) { v.check("cancel_reached_cancelled_within_the_target", problems) } // the one place this property is checked, for the job that never ended and for the one that did
	if termAt < 0 {
		b.failed = true
		b.finalStatus = h.Status
		msg := fmt.Sprintf("the job is still %s %.0f s after the cancel request (the target is %.0f s; it was given the target and a grace of %.0f s, then module 1's cancel route was called by hand and it was given %.0f s more). Statuses seen: %s. Last sample: %s. "+
			"Module 1's cancel route, called by hand after the window: %s. Slowest results page through the API: %d ms; slowest read of module 1's status: %d ms. The engine's own lines for the job (a step slower than five seconds names where its time went) are in the log tails the stage prints",
			h.Status, time.Since(t0).Seconds(), b.target.Seconds(), b.grace.Seconds(), b.diag.Seconds(), b.timeline(), b.lastSample(), cancelRouteNote(b), pageMS, m1MS)
		checkTarget([]string{msg})
		return failf(exitFail, "job %s: %s", b.job, msg)
	}
	b.clientSeconds = termAt
	// the database's own clock for the same interval, and its split
	var dbs *float64
	if err := d.c.QueryRow(ctx, `SELECT extract(epoch FROM (finished_at - cancel_requested_at))::float8 FROM platform.jobs WHERE id = $1::uuid`, b.job).Scan(&dbs); err != nil {
		return d.scrub(err)
	}
	if dbs != nil {
		b.dbSeconds = *dbs
	}
	var cancelAt time.Time
	if err := d.c.QueryRow(ctx, `SELECT COALESCE(cancel_requested_at, now()) FROM platform.jobs WHERE id = $1::uuid`, b.job).Scan(&cancelAt); err != nil {
		return d.scrub(err)
	}
	hops, err := d.hops(ctx, b.job)
	if err != nil {
		return err
	}
	for _, hp := range hops {
		switch hp.To {
		case "completing":
			b.toCompleting = hp.At.Sub(cancelAt).Seconds()
		case "cancelled":
			b.toCancelled = hp.At.Sub(cancelAt).Seconds()
		}
	}
	b.finalStatus = h.Status

	// (1) the target
	var tp []string
	switch {
	case h.Status != "cancelled":
		tp = append(tp, fmt.Sprintf("the job ended %s, want cancelled", h.Status))
	case b.clientSeconds > b.target.Seconds():
		tp = append(tp, fmt.Sprintf("the job took %.1f s to reach cancelled after the cancel request (the database's clock: %.1f s), the target is %.0f s. The database's split: cancelling to completing %.1f s (the engine's observe and record, and module 1's cancel), completing to cancelled %.1f s. "+
			"Statuses seen: %s. Last sample: %s. Module 1's cancel route, called by hand after the window: %s. Slowest results page through the API: %d ms; slowest read of module 1's status: %d ms",
			b.clientSeconds, b.dbSeconds, b.target.Seconds(), b.toCompleting, b.toCancelled-b.toCompleting, b.timeline(), b.lastSample(), cancelRouteNote(b), pageMS, m1MS))
	}
	checkTarget(tp)

	// (2) the rows, their results and the ledger
	rows, results, charges, err := d.loadJob(ctx, b.job)
	if err != nil {
		return err
	}
	byRef := map[string]resultInfo{}
	for _, r := range results {
		byRef[r.Ref] = r
	}
	pending := map[string]rowInfo{}
	for _, w := range rows {
		if w.State == "pending" {
			pending[w.ID] = w
		}
	}
	var dp []string
	if !h.Confirmed || !h.Started || !h.Finished {
		dp = append(dp, fmt.Sprintf("confirmed_at, started_at and finished_at set: %t, %t, %t, want all three", h.Confirmed, h.Started, h.Finished))
	}
	var cancelReq bool
	if err := d.c.QueryRow(ctx, `SELECT cancel_requested_at IS NOT NULL FROM platform.jobs WHERE id = $1::uuid`, b.job).Scan(&cancelReq); err != nil {
		return d.scrub(err)
	}
	if !cancelReq {
		dp = append(dp, "the job has no cancel_requested_at")
	}
	v.check("job_cancelled_with_its_dates", dp)
	v.check("every_row_has_one_result_and_results_equal_rows", append(append(rowsEqualResults(rows, results), everyPendingRowHasOneResult(rows, results)...), resultsNameTheirRows(rows, results)...))
	v.check("one_charge_per_item", atMostOneChargePerItem(charges))
	v.check("charges_equal_results_with_a_unit", chargesEqualResultsWithAUnit(charges, results))
	b.charged = len(charges)

	// (3) module 1's own report, read with the user's key: its totals and its whole listing
	ad, err := m1Client(b.user, 60*time.Second, 2)
	if err != nil {
		return err
	}
	st, serr := ad.Status(ctx, b.ref)
	var report []m1.Row
	var rp []string
	if serr != nil {
		rp = append(rp, "module 1 cannot report the job: "+serr.Error())
	} else {
		b.m1Final = m1Brief(st)
		report, rp = bigCancelListing(ctx, ad, b.ref, len(pending), rp)
	}
	var tot []string
	if serr == nil {
		if !st.Complete {
			tot = append(tot, fmt.Sprintf("module 1 does not call the job complete (%s)", m1Brief(st)))
		}
		if st.Totals.Submitted != len(pending) || st.Totals.Settled+st.Totals.Cancelled != st.Totals.Submitted || st.Totals.Pending != 0 {
			tot = append(tot, fmt.Sprintf("module 1's totals are submitted %d, settled %d, cancelled %d, pending %d: want submitted = settled + cancelled = the platform's %d pending rows, nothing pending", st.Totals.Submitted, st.Totals.Settled, st.Totals.Cancelled, st.Totals.Pending, len(pending)))
		}
		if st.Counts.Cancelled != st.Totals.Cancelled {
			tot = append(tot, fmt.Sprintf("module 1's counts say %d cancelled and its totals %d", st.Counts.Cancelled, st.Totals.Cancelled))
		}
		if st.Totals.Cancelled > 0 && !st.CancelRequested {
			tot = append(tot, fmt.Sprintf("module 1 cancelled %d row(s) and does not report cancel_requested", st.Totals.Cancelled))
		}
		if st.Totals.Duplicates != 0 || st.Totals.Malformed != 0 {
			tot = append(tot, fmt.Sprintf("module 1 counts %d duplicate and %d malformed row(s): the platform sends neither", st.Totals.Duplicates, st.Totals.Malformed))
		}
	} else {
		tot = rp
	}
	var covers, equalsResults, equalsLedger []string
	if len(report) == 0 && len(pending) > 0 {
		covers = append([]string{"module 1's report could not be read"}, rp...)
		equalsResults, equalsLedger = covers, covers
	} else {
		for _, r := range report {
			if r.Status != m1.StatusCancelled && r.Status != "valid" && r.Status != "invalid" && r.Status != "risky" && r.Status != "unknown" {
				rp = append(rp, fmt.Sprintf("module 1's listing holds a row (ordinal %d) that is neither a verdict nor cancelled: %q", r.Ordinal, r.Status))
				break
			}
		}
		covers = append(rp, reportCovers(report, pending)...)
		equalsResults, equalsLedger = reportEqualsResults(report, byRef), reportEqualsLedger(report, charges)
	}
	v.check("module_report_covers_the_pending_rows", covers)
	v.check("module_report_equals_results", equalsResults)
	v.check("charges_only_for_rows_module_1_settled", equalsLedger)
	v.check("module_totals_settled_plus_cancelled_equal_submitted", tot)
	sd, err := d.driftRows(ctx, `SELECT job_id::text || ' ' || COALESCE(item_ref, '-') || ' ' || problem FROM platform.job_settlement_drift ORDER BY 1 LIMIT 6`)
	if err != nil {
		return err
	}
	v.check("settlement_drift_empty", prefixed("platform.job_settlement_drift is not empty: ", sd))
	bd, err := d.driftRows(ctx, `SELECT user_id::text || ' ' || module_id || ' stored ' || stored_available || '/' || stored_reserved || ' ledger ' || ledger_available || '/' || ledger_reserved FROM platform.balance_drift ORDER BY 1 LIMIT 6`)
	if err != nil {
		return err
	}
	v.check("balance_drift_empty", prefixed("platform.balance_drift is not empty: ", bd))
	rf, err := d.reserveFactsOf(ctx, b.job, h.User, "m1")
	if err != nil {
		return err
	}
	v.check("reserve_closed", reserveClosed(rf))
	v.check("one_release_per_reserve", oneReleasePerReserve(rf))
	once, count, err := d.moduleHolding(ctx, h, len(pending))
	if err != nil {
		return err
	}
	v.check("module_holds_the_job_once", append(once, count...))

	// (4) the events, and the cancel-slow flag exactly when the cancel was slower than the target (with ten seconds of leeway where the engine's own step decides)
	evs, err := d.events(ctx, b.job)
	if err != nil {
		return err
	}
	allowed, err := d.allowedHops(ctx)
	if err != nil {
		return err
	}
	v.check("events_legal_and_once_each", eventsFollowPath(evs, allowed, h.Status, bigCancelPath))
	var slowFlags, otherFlags int
	if err := d.c.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind = 'flag' AND detail->>'kind' = 'cancel_slow'),
			count(*) FILTER (WHERE kind IN ('flag', 'stale') AND COALESCE(detail->>'kind', '') <> 'cancel_slow') FROM platform.job_events WHERE job_id = $1::uuid`, b.job).Scan(&slowFlags, &otherFlags); err != nil {
		return d.scrub(err)
	}
	var fp []string
	switch {
	case b.dbSeconds <= b.target.Seconds() && slowFlags != 0:
		fp = append(fp, fmt.Sprintf("the cancel took %.1f s, inside the target of %.0f s, and the job holds %d cancel_slow flag event(s)", b.dbSeconds, b.target.Seconds(), slowFlags))
	case b.dbSeconds >= b.target.Seconds()+10 && slowFlags == 0:
		fp = append(fp, fmt.Sprintf("the cancel took %.1f s, more than the target of %.0f s by over ten seconds, and the engine raised no cancel_slow flag event (a slow cancel went unseen)", b.dbSeconds, b.target.Seconds()))
	}
	v.check("cancel_slow_event_only_when_past_the_target", fp)

	// (5) the proof is not empty: a big sweep, a settled row, a charge, and every one of module 1's cancelled rows recorded as the platform's cancelled result
	var np []string
	if serr == nil {
		floor := min(bigCancelMinSweep, len(pending)/10)
		if st.Totals.Cancelled < floor {
			np = append(np, fmt.Sprintf("module 1 cancelled %d row(s), fewer than %d: it had settled %d of the %d before the cancel reached it, so the sweep was not a big one (the job is too small or module 1 too fast for this proof)", st.Totals.Cancelled, floor, st.Totals.Settled, len(pending)))
		}
		if st.Totals.Settled < 1 || len(charges) < 1 {
			np = append(np, fmt.Sprintf("module 1 settled %d row(s) and the ledger holds %d charge(s): the money half of the proof holds of an empty set", st.Totals.Settled, len(charges)))
		}
		cancelledResults := 0
		for _, r := range results {
			if r.Origin == "module" && r.State == "cancelled" {
				cancelledResults++
				if r.Decision != "free" || r.Unit != "" || r.Rule != "M1-24" || r.Reason != m1.ReasonCancelledByCaller {
					np = append(np, fmt.Sprintf("a cancelled row's result is %+v, want module 1's cancelled_by_caller, free, no unit, rule M1-24", r))
					break
				}
			}
		}
		if cancelledResults != st.Totals.Cancelled {
			np = append(np, fmt.Sprintf("the job holds %d cancelled module result(s), module 1 says it cancelled %d row(s)", cancelledResults, st.Totals.Cancelled))
		}
	} else {
		np = rp
	}
	v.check("proof_not_vacuous", np)
	v.check("control_checks_detect_corruption", controlDetectsCorruption())

	if len(v.failed) > 0 {
		b.failed = true
		return failf(exitFail, "job %s: %d of %d properties failed: %s. %s", b.job, len(failedNames(v.failed)), len(bigCancelOKs), strings.Join(failedNames(v.failed), ", "), evidenceLine(b, pageMS, m1MS, otherFlags))
	}
	return nil
}

func evidenceLine(b *bigCancel, pageMS, m1MS int64, otherFlags int) string {
	return fmt.Sprintf("Evidence: cancel to cancelled %.1f s (database %.1f s, target %.0f s); statuses seen: %s; module 1 at the end: %s; charges %d; other flag or stale events %d; slowest results page %d ms; slowest module 1 status read %d ms; last sample: %s",
		b.clientSeconds, b.dbSeconds, b.target.Seconds(), b.timeline(), orNone(b.m1Final), b.charged, otherFlags, pageMS, m1MS, b.lastSample())
}

func cancelRouteNote(b *bigCancel) string {
	if b.m1CancelS < 0 {
		return "not called by hand (the job ended inside the window)"
	}
	return fmt.Sprintf("%.1f s, %s", b.m1CancelS, orNone(b.m1CancelAnswer))
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// bigCancelListing reads module 1's whole listing of the job (every page), as verify's moduleReport does, and says what it met.
func bigCancelListing(ctx context.Context, ad *m1.Adapter, ref string, pending int, problems []string) ([]m1.Row, []string) {
	var report []m1.Row
	cursor := ""
	for page := 0; ; page++ {
		if page >= 1000 {
			return report, append(problems, "module 1's results listing did not end within 1000 pages")
		}
		rows, next, err := ad.Results(ctx, ref, cursor, m1.MaxPageLimit)
		if err != nil {
			return report, append(problems, "module 1 cannot list the results: "+err.Error())
		}
		report = append(report, rows...)
		if next == "" {
			break
		}
		if next == cursor {
			return report, append(problems, "module 1's results cursor does not advance")
		}
		cursor = next
	}
	if len(report) != pending {
		problems = append(problems, fmt.Sprintf("module 1's listing holds %d row(s), the job sent %d", len(report), pending))
	}
	return report, problems
}
