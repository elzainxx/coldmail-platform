//go:build harness

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

// THE NUMBERS OF THE RUN (Phase 8, chunk B5): every job's clock, its rate and the platform's recording span, each module's aggregate, and the fairness bound of each small job; and the live dials of a module,
// read before and after the stage sets them. The facts are what the stage prints in its `LOAD RESULT` table and what Docs/load-test.md quotes.

// loadSmall is the label of a small job of the 20 concurrent users: v01..v10 (verification) and s01..s10 (send). Only these are judged for fairness.
var loadSmall = regexp.MustCompile(`^[vs][0-9]{2}$`)

var loadFairOKs = []string{
	"every_small_job_within_its_derived_bound",
	"fairness_check_detects_a_starved_job",
}

type loadJobFacts struct {
	Label, ID, Module, Status string
	Rows, Pending             int64
	Results, ModuleResults    int64
	Cancelled, Charges        int64
	Confirmed, Started        *time.Time
	Finished, First, Last     *time.Time
}

func secs(a, b *time.Time) float64 {
	if a == nil || b == nil {
		return -1
	}
	return b.Sub(*a).Seconds()
}

func (d *db) loadFactsOf(ctx context.Context, label, id string) (loadJobFacts, error) {
	f := loadJobFacts{Label: label, ID: id}
	if err := d.c.QueryRow(ctx, `SELECT module_id, status, confirmed_at, started_at, finished_at FROM platform.jobs WHERE id = $1::uuid`, id).Scan(&f.Module, &f.Status, &f.Confirmed, &f.Started, &f.Finished); err != nil {
		return f, d.scrub(err)
	}
	if err := d.c.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE state = 'pending') FROM platform.job_rows WHERE job_id = $1::uuid`, id).Scan(&f.Rows, &f.Pending); err != nil {
		return f, d.scrub(err)
	}
	if err := d.c.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE origin = 'module'), count(*) FILTER (WHERE origin = 'module' AND module_state = 'cancelled'),
			min(created_at) FILTER (WHERE origin = 'module'), max(created_at) FILTER (WHERE origin = 'module') FROM platform.job_results WHERE job_id = $1::uuid`, id).
		Scan(&f.Results, &f.ModuleResults, &f.Cancelled, &f.First, &f.Last); err != nil {
		return f, d.scrub(err)
	}
	if err := d.c.QueryRow(ctx, `SELECT count(*) FROM platform.ledger WHERE job_id = $1::uuid AND kind = 'charge'`, id).Scan(&f.Charges); err != nil {
		return f, d.scrub(err)
	}
	return f, nil
}

func cmdLoadReport(args []string) error {
	fs := flags("load-report")
	var spec string
	var slack int
	var judge bool
	fs.StringVar(&spec, "jobs", "", "label=job,label=job (v01..v10 and s01..s10 are the small jobs of the 20 users: they are judged for fairness)")
	fs.IntVar(&slack, "slack", 120, "seconds added to every fairness bound for the engine's own lag (a pass, the settle interval, the page it records)")
	fs.BoolVar(&judge, "fairness", true, "judge the small jobs for fairness (false for a call that has none, the send pilot's)")
	if err := parse(fs, args); err != nil {
		return err
	}
	labels, ids, err := loadSplitJobs(spec)
	if err != nil {
		return err
	}
	if slack < 0 {
		return failf(exitUsage, "--slack is at least 0")
	}
	ctx, cancel := ctxFor(20 * time.Minute)
	defer cancel()
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	var all []loadJobFacts
	for i, id := range ids {
		f, err := d.loadFactsOf(ctx, labels[i], id)
		if err != nil {
			return err
		}
		all = append(all, f)
		settled := f.ModuleResults - f.Cancelled
		runS := secs(f.Started, f.Finished)
		rate := 0.0
		if runS > 0 {
			rate = float64(settled) / runS
		}
		fact("load_result", "label", f.Label, "job", f.ID, "module", f.Module, "status", f.Status, "rows", f.Rows, "pending", f.Pending, "module_results", f.ModuleResults, "cancelled_results", f.Cancelled,
			"charge_rows", f.Charges, "confirm_to_start_s", round1(secs(f.Confirmed, f.Started)), "run_s", round1(runS), "confirm_to_end_s", round1(secs(f.Confirmed, f.Finished)),
			"results_per_s", round1(rate), "recording_span_s", round1(secs(f.First, f.Last)), "end_after_last_result_s", round1(secs(f.Last, f.Finished)))
	}
	// the aggregate of each module over the jobs of the run: the rows its engine pass settled (not the rows a cancel swept), the span from the first result to the last, and the rate between them
	type agg struct {
		n          int64
		first, end *time.Time
	}
	aggs := map[string]*agg{}
	for _, f := range all {
		if strings.HasPrefix(f.Label, "seed") || f.Label == "pilot" { // the seeds and the pilot ran before the load: the module's rate of the main phase is the rate of the jobs of the main phase
			continue
		}
		a := aggs[f.Module]
		if a == nil {
			a = &agg{}
			aggs[f.Module] = a
		}
		a.n += f.ModuleResults - f.Cancelled
		if f.First != nil && (a.first == nil || f.First.Before(*a.first)) {
			t := *f.First
			a.first = &t
		}
		if f.Last != nil && (a.end == nil || f.Last.After(*a.end)) {
			t := *f.Last
			a.end = &t
		}
	}
	rate := map[string]float64{}
	var mods []string
	for m := range aggs {
		mods = append(mods, m)
	}
	sort.Strings(mods)
	for _, m := range mods {
		a := aggs[m]
		span := secs(a.first, a.end)
		if span > 0 {
			rate[m] = float64(a.n) / span
		}
		fact("load_aggregate", "module", m, "results", a.n, "span_s", round1(span), "per_s", round1(rate[m]))
	}
	// the fairness of the small jobs
	var fair []loadFairRow
	for _, f := range all {
		if !loadSmall.MatchString(f.Label) || f.Confirmed == nil || f.Finished == nil {
			continue
		}
		// THE BACKLOG IS THE MODULE'S WHOLE WORK, not the work "ahead" of the job: the first runs refuted the queue the earlier bound assumed. Module 1 drains by domain across every job (its claim orders by
		// domain, to spread a mail server's load), so a small job ends with the big one it shares the module with; module 2 receives its rows through one call per row at a rate of its own, so the platform's hand-over
		// is part of every send job's time. A job is starved when it outlives the time the module needs for everything confirmed with it, at the rate the module measured: the results of ALL the module's jobs of the
		// run recorded after this job was confirmed (a result a cancel swept is no work).
		var n int64
		if err := d.c.QueryRow(ctx, `SELECT count(*) FROM platform.job_results r JOIN platform.jobs j ON j.id = r.job_id
			WHERE j.id::text = ANY($1::text[]) AND j.module_id = $3 AND r.origin = 'module' AND r.module_state <> 'cancelled' AND r.created_at > $2`, ids, *f.Confirmed, f.Module).Scan(&n); err != nil {
			return d.scrub(err)
		}
		backlog := int(n)
		// the module's rate is measured from its first result to its last, but the job's time is measured from ITS CONFIRM: the time before the module had a first result in the run (the platform's hand-over of
		// the rows: one call per row to module 2, the whole list to module 1) belongs to every job's time and is added to the bound as it was seen
		lead := 0.0
		if a := aggs[f.Module]; a != nil && a.first != nil {
			lead = maxf(0, a.first.Sub(*f.Confirmed).Seconds())
		}
		r := loadFairRow{Label: f.Label, Backlog: backlog, Rate: rate[f.Module], Observed: secs(f.Confirmed, f.Finished), Lead: lead}
		r.Bound = loadFairBound(backlog, r.Rate, float64(slack)) + lead
		fair = append(fair, r)
		fact("load_fair", "label", r.Label, "module", f.Module, "backlog_rows", r.Backlog, "module_rate_per_s", round1(r.Rate), "lead_s", round1(lead), "slack_s", slack, "bound_s", round1(r.Bound), "took_s", round1(r.Observed),
			"fraction_of_bound", round1(r.Observed/maxf(r.Bound, 1)))
	}
	if !judge {
		return nil
	}
	var v verdict
	v.check("every_small_job_within_its_derived_bound", loadFairProblems(fair))
	v.check("fairness_check_detects_a_starved_job", loadFairControlIsDetected())
	if len(v.failed) > 0 {
		return failf(exitFail, "%d of %d fairness properties failed: %s", len(failedNames(v.failed)), len(loadFairOKs), strings.Join(failedNames(v.failed), ", "))
	}
	return nil
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// ---- load-dial ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// loadDialEntry is the part of a module's config entry the stage records: the value in force, the module's own default and where the value comes from. Module 1's entry and module 2's are both these.
type loadDialEntry struct {
	Key     string          `json:"key"`
	Value   json.RawMessage `json:"value"`
	Default json.RawMessage `json:"default_value"`
	Source  string          `json:"source"`
}

func cmdLoadDial(args []string) error {
	fs := flags("load-dial")
	var module string
	var sets, reads, defaults loadMulti
	fs.StringVar(&module, "module", "", "m1 (its operator API, the operator key) or m2 (its operator API, the operator key)")
	fs.Var(&sets, "set", "key=<json value>: set a live dial and read it back (repeatable)")
	fs.Var(&reads, "read", "a key to read (repeatable)")
	fs.Var(&defaults, "default", "a key to put back to the module's own default value (repeatable)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if module != "m1" && module != "m2" {
		return failf(exitUsage, "--module is m1 or m2")
	}
	if len(sets)+len(reads)+len(defaults) == 0 {
		return failf(exitUsage, "--set or --read is required")
	}
	ctx, cancel := ctxFor(5 * time.Minute)
	defer cancel()
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	var admin string
	if err := d.c.QueryRow(ctx, `SELECT id::text FROM platform.admins WHERE disabled_at IS NULL ORDER BY created_at, id LIMIT 1`).Scan(&admin); err != nil {
		return failf(exitFail, "platform.admins holds no active admin to name in module 1's audit: %v", d.scrub(err))
	}
	var base, key string
	var do func(method, path string, body any) (int, []byte, error)
	switch module {
	case "m1":
		base = strings.TrimRight(envOr("JOBS_M1_URL", "http://m1j:8080"), "/")
		if key, err = env("JOBS_M1_OPERATOR_KEY"); err != nil {
			return err
		}
		hc := httpClient(time.Minute)
		do = func(method, path string, body any) (int, []byte, error) {
			a, err := call(ctx, hc, base, method, path, key, nil, body)
			if err != nil {
				return 0, nil, err
			}
			return a.Status, a.Body, nil
		}
	default:
		e, err := loadSendEnv("m2")
		if err != nil {
			return err
		}
		do = func(method, path string, body any) (int, []byte, error) {
			return e.do(ctx, method, e.url+path, e.admin, body)
		}
	}
	read := func(k string) (loadDialEntry, error) {
		status, b, err := do(http.MethodGet, "/v1/admin/config/"+k, nil)
		if err != nil {
			return loadDialEntry{}, err
		}
		var en loadDialEntry
		if status != http.StatusOK || json.Unmarshal(b, &en) != nil || en.Key != k {
			return en, failf(exitFail, "module %s's dial %s: GET answered %d, want 200 and the entry", module, k, status)
		}
		return en, nil
	}
	for _, k := range reads {
		en, err := read(k)
		if err != nil {
			return err
		}
		fact("dial", "system", module, "name", k, "default", rawOrNull(en.Default), "value", rawOrNull(en.Value), "source", en.Source, "changed", false)
	}
	type setting struct{ k, val string }
	var todo []setting
	for _, s := range sets {
		k, val, ok := strings.Cut(s, "=")
		if !ok || k == "" || !json.Valid([]byte(val)) {
			return failf(exitUsage, "--set %q: want key=<json value>", s)
		}
		todo = append(todo, setting{k, val})
	}
	for _, k := range defaults {
		en, err := read(k)
		if err != nil {
			return err
		}
		if len(en.Default) == 0 || string(en.Default) == "null" {
			return failf(exitFail, "module %s's dial %s has no default to go back to", module, k)
		}
		todo = append(todo, setting{k, string(en.Default)})
	}
	for _, st := range todo {
		k, val := st.k, st.val
		before, err := read(k)
		if err != nil {
			return err
		}
		body := map[string]any{"value": json.RawMessage(val)}
		if module == "m1" {
			body["reason"], body["requested_by"], body["requested_by_id"] = "the load test sets a live dial for a realistic drain", "Load Harness", admin
		}
		status, b, err := do(http.MethodPut, "/v1/admin/config/"+k, body)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return failf(exitFail, "module %s answered %d to the dial %s = %s (want 200): %s", module, status, k, val, clip(string(b), 200))
		}
		after, err := read(k)
		if err != nil {
			return err
		}
		var want, got any
		if json.Unmarshal([]byte(val), &want) != nil || json.Unmarshal(after.Value, &got) != nil || fmt.Sprint(want) != fmt.Sprint(got) {
			return failf(exitFail, "module %s answered 200 to the dial %s but reads %s back, want %s", module, k, string(after.Value), val)
		}
		fact("dial", "system", module, "name", k, "default", rawOrNull(after.Default), "before", rawOrNull(before.Value), "value", rawOrNull(after.Value), "source", after.Source, "changed", string(before.Value) != string(after.Value))
	}
	return nil
}

// rawOrNull is a JSON value as a fact member: the module's own JSON as it came (a number stays a number, an object an object), null when the module said none.
func rawOrNull(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("null")
	}
	return r
}
