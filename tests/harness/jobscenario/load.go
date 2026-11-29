//go:build harness

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// THE LOAD COMMANDS (Phase 8, chunk B5; the scope `load`, tests/harness/load/stage.sh; the numbers are Docs/load-test.md). They drive the PLATFORM'S OWN HTTP API at the size of a real day: users that already
// exist (the stage made them at the login service, with passwords, so that a browser can sign in as them) are funded through the ledger, given a sending account at module 2, and each makes a job through the API; the
// program then waits for every job to end, cancels one big one, and holds the books, the sink and the clock against what the database says. Nothing is mocked and nothing is written to a job table: the program is
// a caller, like the scenario program of the other scopes.
//
//	load-ready       --users ids | --new N [--tag T] [--grant-m1 N] [--grant-m2 N] [--m2-sink HOST [--m2-accounts N] [--m2-daily-limit N]]   credits through the ledger and, for a sender, a pool and accounts at module 2
//	load-job         --api URL --user ID --module m1|m2 --rows N --label L [--bad K] [--dup D] [--no-confirm]   one job through the API (create, preview, confirm), its seconds printed
//	load-wait        --jobs label=id,... [--until terminal|started] [--timeout S] [--every S]   waits for every job, naming what it waited for
//	load-cancel      --api URL --job ID --user ID [--target S] [--margin S]   the user's cancel of a running job, and the seconds until it is `cancelled`, against the target and a margin for the load
//	load-books       --jobs label=id,... --api URL [--leader NAME]   the books of every job and every user, the drift views, the stale events, the leader lock, and that no user's result is another's
//	load-sink        --jobs label=id@sink-url,...   the sink against the platform's results and module 2's own table
//	load-sink-reset  --url URL ...   forgets what a sink holds
//	load-report      --jobs label=id,... [--slack S]   every job's clock (confirmed, started, finished), its rate and the platform's recording span, the module's aggregate, and the fairness bound of each small job
//	load-dial        --module m1|m2 [--set key=json ...] [--read key ...]   a module's live dials, read before and after, with the module's own default
//
// Every line is a JSON fact (`fact`) or an `OK <name>` line; a failure is a non-zero exit with the reason on stderr; a secret and a token are never printed.

func runLoad(cmd string, args []string) error {
	switch cmd {
	case "load-ready":
		return cmdLoadReady(args)
	case "load-job":
		return cmdLoadJob(args)
	case "load-wait":
		return cmdLoadWait(args)
	case "load-cancel":
		return cmdLoadCancel(args)
	case "load-books":
		return cmdLoadBooks(args)
	case "load-sink":
		return cmdLoadSink(args)
	case "load-sink-reset":
		return cmdLoadSinkReset(args)
	case "load-report":
		return cmdLoadReport(args)
	case "load-dial":
		return cmdLoadDial(args)
	}
	return failf(exitUsage, "unknown load command %q", cmd)
}

// loadMulti is a flag that may be given more than once.
type loadMulti []string

func (m *loadMulti) String() string     { return strings.Join(*m, ",") }
func (m *loadMulti) Set(v string) error { *m = append(*m, v); return nil }

// ---- load-ready ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// loadM2Accounts makes the user's dedicated pool at module 2 and n accounts in it naming a sink's private address (module 2's operator surface; the credential is write-only). daily is each account's daily
// limit (module 2's own ceiling is 100,000): the default of 1,000 that the other scopes use would stop a list of 100,000 recipients after the first thousand.
func (e *sendEnv) loadM2Accounts(ctx context.Context, user, prefix, sinkHost string, n, daily int) ([]string, error) {
	sinkIP, err := privateAddr(ctx, sinkHost)
	if err != nil {
		return nil, err
	}
	b, err := e.expect(ctx, "module 2's pool of the user", http.MethodPost, e.url+"/v1/admin/pools", e.admin, map[string]any{"kind": "dedicated", "owner_user_id": user, "name": "load " + prefix}, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	var pool struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(b, &pool) != nil || !isUUID(strings.ToLower(pool.ID)) {
		return nil, failf(exitFail, "module 2's answer to the pool is not a pool: %s", e.scrub(string(b)))
	}
	var ids []string
	for k := 1; k <= n; k++ {
		name := strings.TrimSuffix(prefix, "-")
		b, err = e.expect(ctx, "module 2's account of the user", http.MethodPost, e.url+"/v1/admin/accounts", e.admin, map[string]any{
			"pool_id": pool.ID, "smtp_host": sinkIP, "smtp_port": sjSMTPPort, "smtp_username": fmt.Sprintf("load-%s-%d", name, k), "smtp_secret": e.sinkPass.Reveal(),
			"from_address": fmt.Sprintf("sender-%s-%d@example.test", name, k), "from_name": "Harness", "daily_limit": daily,
		}, http.StatusCreated)
		if err != nil {
			return nil, err
		}
		var acc struct {
			ID            string `json:"id"`
			UserID        string `json:"user_id"`
			HasCredential bool   `json:"has_credential"`
		}
		if json.Unmarshal(b, &acc) != nil || acc.ID == "" || acc.UserID != user || !acc.HasCredential {
			return nil, failf(exitFail, "module 2's answer to the account is not an account of the user holding a credential: %s", e.scrub(string(b)))
		}
		ids = append(ids, acc.ID)
	}
	return ids, nil
}

func cmdLoadReady(args []string) error {
	fs := flags("load-ready")
	var users, tag, sink string
	var newN, accounts, daily int
	var g1, g2 int
	fs.StringVar(&users, "users", "", "comma-separated ids of users that exist already (a login and a platform user)")
	fs.IntVar(&newN, "new", 0, "make this many new users (a login row and a platform user; no password: the program mints their tokens)")
	fs.StringVar(&tag, "tag", "load", "a word for the new users' addresses")
	fs.IntVar(&g1, "grant-m1", 0, "credits to grant each user at module 1")
	fs.IntVar(&g2, "grant-m2", 0, "credits to grant each user at module 2")
	fs.StringVar(&sink, "m2-sink", "", "the service name of the sink module 2's accounts name (smtp-ctl or load-sink-big); empty: no account at module 2")
	fs.IntVar(&accounts, "m2-accounts", 1, "accounts at module 2 for each user")
	fs.IntVar(&daily, "m2-daily-limit", 5000, "the daily limit of each account (module 2's ceiling is 100000)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if (users == "") == (newN == 0) {
		return failf(exitUsage, "give --users (existing ids) or --new N, not both and not neither")
	}
	if sink != "" && (accounts < 1 || daily < 1 || daily > 100000) {
		return failf(exitUsage, "--m2-accounts is at least 1 and --m2-daily-limit 1 to 100000")
	}
	ctx, cancel := ctxFor(15 * time.Minute)
	defer cancel()
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	var ids []string
	for _, u := range strings.Split(users, ",") {
		if u = strings.ToLower(strings.TrimSpace(u)); u != "" {
			if !isUUID(u) {
				return failf(exitUsage, "%q is not a user id", u)
			}
			ids = append(ids, u)
		}
	}
	for i := 0; i < newN; i++ {
		u, err := d.newUser(ctx, tag)
		if err != nil {
			return err
		}
		ids = append(ids, u)
		fact("load_user", "tag", tag, "n", i+1, "user", u)
	}
	var e *sendEnv
	if sink != "" {
		if e, err = loadSendEnv("m2"); err != nil {
			return err
		}
	}
	for _, u := range ids {
		if g1 > 0 {
			if err := d.grantModule(ctx, u, "m1", g1); err != nil {
				return err
			}
		}
		if g2 > 0 {
			if err := d.grantModule(ctx, u, "m2", g2); err != nil {
				return err
			}
		}
		var accs []string
		if e != nil {
			if accs, err = e.loadM2Accounts(ctx, u, userPrefix(u), sink, accounts, daily); err != nil {
				return err
			}
		}
		fact("load_ready", "user", u, "granted_m1", g1, "granted_m2", g2, "m2_accounts", len(accs), "sink", sink)
	}
	return nil
}

// ---- load-job -----------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func cmdLoadJob(args []string) error {
	fs := flags("load-job")
	var o createOpts
	var user, label string
	var noConfirm bool
	fs.StringVar(&o.api, "api", "http://e2e-platform:8080", "the platform instance to call")
	fs.StringVar(&user, "user", "", "the user (an id): the job is made as that user through the API")
	fs.StringVar(&o.module, "module", "m1", "m1 (a verification list) or m2 (a send list)")
	fs.IntVar(&o.rows, "rows", 0, "lines in the list")
	fs.IntVar(&o.bad, "bad", 2, "of which malformed")
	fs.IntVar(&o.dup, "dup", 2, "of which repeats of an earlier address")
	fs.StringVar(&label, "label", "", "the job's name in the stage's tables")
	fs.StringVar(&o.tag, "tag", "load", "a send job: a word naming the scenario in the campaign's subject")
	fs.BoolVar(&noConfirm, "no-confirm", false, "stop after the preview")
	if err := parse(fs, args); err != nil {
		return err
	}
	if !isUUID(user) || o.rows < 1 || label == "" || (o.module != "m1" && o.module != "m2") {
		return failf(exitUsage, "--user (an id), --rows, --label and --module m1|m2 are required")
	}
	o.httpTimeout = 10 * time.Minute // a list of 100,000 lines is several megabytes the platform classifies and stores row by row
	ctx, cancel := ctxFor(30 * time.Minute)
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
	var lines []string
	var merge []map[string]string
	var content map[string]string
	switch o.module {
	case "m1":
		prefix := loadVerifyPrefix(user)
		lines, err = genRowsWith(o.rows, o.bad, o.dup, func(i int) string { return fmt.Sprintf("%s%06d@%s", prefix, i, domainFor(i)) }, prefix)
	default:
		prefix := userPrefix(user)
		lines, err = genRowsWith(o.rows, o.bad, o.dup, func(i int) string { return fmt.Sprintf("%s%06d@example.test", prefix, i+1) }, prefix)
		if err == nil {
			seen, good := map[string]bool{}, 0
			merge = make([]map[string]string, len(lines))
			for i, l := range lines {
				if strings.HasPrefix(l, prefix) && strings.HasSuffix(l, "@example.test") && !seen[l] {
					seen[l] = true
					merge[i] = sendMergeData(good)
					good++
				}
			}
			content, err = sendContent(o.tag, textGenerated)
		}
	}
	if err != nil {
		return err
	}
	t := time.Now()
	job, prev, err := apiDraft(ctx, sg, o, user, lines, merge, content)
	if err != nil {
		return err
	}
	createS := time.Since(t).Seconds()
	confirmS := 0.0
	if !noConfirm {
		t = time.Now()
		if err := confirmJob(ctx, d, sg, confirmOpts{api: o.api, job: job, expect: "ok", timeout: 10 * time.Minute}); err != nil {
			return err
		}
		confirmS = time.Since(t).Seconds()
	}
	p := prev.Job.Preview
	fact("load_job", "label", label, "job", job, "user", user, "module", o.module, "rows", o.rows, "pending", p.Pending, "credits", p.Credits, "create_s", round1(createS), "confirm_s", round1(confirmS), "confirmed", !noConfirm)
	return nil
}

// ---- load-wait ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------

type loadState struct {
	Label, ID, Status, Ref, Module string
}

// started says whether the job is running (or past it) with its module holding it: a module 1 job is held when the platform has recorded the module's job (module_job_ref), a sender's job (modules 2 and 3 run one
// row at a time and hold no job of the platform's) when the engine has made it `running`.
func (s loadState) started() bool {
	if terminal(s.Status) || pastRunning(s.Status) {
		return true
	}
	return s.Status == "running" && (s.Module != "m1" || s.Ref != "")
}

func (d *db) loadStates(ctx context.Context, ids []string, labels map[string]string) ([]loadState, error) {
	rs, err := d.c.Query(ctx, `SELECT id::text, status, COALESCE(module_job_ref, ''), module_id FROM platform.jobs WHERE id::text = ANY($1::text[]) ORDER BY created_at, id`, ids)
	if err != nil {
		return nil, d.scrub(err)
	}
	defer rs.Close()
	var out []loadState
	for rs.Next() {
		var s loadState
		if err := rs.Scan(&s.ID, &s.Status, &s.Ref, &s.Module); err != nil {
			return nil, d.scrub(err)
		}
		s.Label = labels[s.ID]
		out = append(out, s)
	}
	if err := rs.Err(); err != nil {
		return nil, d.scrub(err)
	}
	if len(out) != len(ids) {
		return nil, failf(exitFail, "%d of the %d jobs named exist in platform.jobs", len(out), len(ids))
	}
	return out, nil
}

func cmdLoadWait(args []string) error {
	fs := flags("load-wait")
	var spec, until string
	var timeout, every int
	fs.StringVar(&spec, "jobs", "", "label=job,label=job")
	fs.StringVar(&until, "until", "terminal", "terminal: every job ended; started: every job is running (or past it) and module 1 holds it")
	fs.IntVar(&timeout, "timeout", 3600, "seconds to wait")
	fs.IntVar(&every, "every", 30, "seconds between two progress lines")
	if err := parse(fs, args); err != nil {
		return err
	}
	labels, ids, err := loadSplitJobs(spec)
	if err != nil {
		return err
	}
	if (until != "terminal" && until != "started") || timeout < 1 || every < 1 {
		return failf(exitUsage, "--until is terminal or started, --timeout and --every at least 1")
	}
	byID := map[string]string{}
	for i, id := range ids {
		byID[id] = labels[i]
	}
	ctx, cancel := ctxFor(time.Duration(timeout)*time.Second + 2*time.Minute)
	defer cancel()
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	start := time.Now()
	lastProgress := time.Time{}
	announced := map[string]bool{}
	for {
		states, err := d.loadStates(ctx, ids, byID)
		if err != nil {
			return err
		}
		met, counts := 0, map[string]int{}
		for _, s := range states {
			counts[s.Status]++
			ok := terminal(s.Status)
			if until == "started" {
				ok = s.started()
			}
			if ok {
				met++
				if !announced[s.ID] {
					announced[s.ID] = true
					fact("load_done", "label", s.Label, "job", s.ID, "status", s.Status, "at_s", round1(time.Since(start).Seconds()), "until", until)
				}
			}
		}
		if met == len(states) {
			fact("load_waited", "until", until, "jobs", len(states), "seconds", round1(time.Since(start).Seconds()))
			return nil
		}
		if lastProgress.IsZero() || time.Since(lastProgress) >= time.Duration(every)*time.Second {
			lastProgress = time.Now()
			var keys []string
			for k := range counts {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			var parts []string
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf("%s %d", k, counts[k]))
			}
			var m1r, m2r int64
			_ = d.c.QueryRow(ctx, `SELECT COALESCE(sum(CASE WHEN j.module_id = 'm1' THEN 1 ELSE 0 END), 0), COALESCE(sum(CASE WHEN j.module_id = 'm2' THEN 1 ELSE 0 END), 0)
				FROM platform.job_results r JOIN platform.jobs j ON j.id = r.job_id WHERE r.job_id::text = ANY($1::text[]) AND r.origin = 'module'`, ids).Scan(&m1r, &m2r)
			fact("load_progress", "t_s", round1(time.Since(start).Seconds()), "waiting_for", until, "states", strings.Join(parts, ", "), "m1_results", m1r, "m2_results", m2r)
		}
		if time.Since(start) > time.Duration(timeout)*time.Second {
			var names []string
			for _, s := range states {
				ok := terminal(s.Status)
				if until == "started" {
					ok = s.started()
				}
				if !ok {
					names = append(names, fmt.Sprintf("%s (%s)", s.Label, s.Status))
					fact("load_pending", "label", s.Label, "job", s.ID, "status", s.Status)
				}
			}
			return failf(exitFail, "waited %d s for every job to reach %q; %d of %d have not: %s", timeout, until, len(names), len(states), strings.Join(names, ", "))
		}
		time.Sleep(2 * time.Second)
	}
}

// ---- load-cancel --------------------------------------------------------------------------------------------------------------------------------------------------------------------------

var loadCancelOKs = []string{
	"cancel_reached_cancelled_within_the_target_plus_the_margin",
}

func cmdLoadCancel(args []string) error {
	fs := flags("load-cancel")
	var api, job, user string
	var target, margin, startTimeout int
	fs.StringVar(&api, "api", "http://e2e-platform:8080", "the platform instance to call")
	fs.StringVar(&job, "job", "", "the job to cancel")
	fs.StringVar(&user, "user", "", "its user")
	fs.IntVar(&target, "target", config.DefaultCancelTargetSeconds, "seconds a cancel may take: the default of PLATFORM_CANCEL_TARGET_SECONDS (the instance runs with the default)")
	fs.IntVar(&margin, "margin", 60, "seconds added to the target for the load the other jobs put on the engine and the module: a documented margin, never a bound of its own")
	fs.IntVar(&startTimeout, "start-timeout", 900, "seconds to wait for module 1 to hold the job before the cancel")
	if err := parse(fs, args); err != nil {
		return err
	}
	if !isUUID(job) || !isUUID(user) || target < 1 || margin < 0 || startTimeout < 10 {
		return failf(exitUsage, "--job and --user (ids), --target at least 1, --margin at least 0, --start-timeout at least 10")
	}
	ctx, cancel := ctxFor(time.Duration(startTimeout+target+margin+600) * time.Second)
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
	t := time.Now()
	for {
		h, err := d.head(ctx, job)
		if err != nil {
			return err
		}
		if h.Status == "running" && h.ModuleRef != "" {
			break
		}
		if terminal(h.Status) || pastRunning(h.Status) {
			return failf(exitFail, "job %s is %s before it was seen running: nothing to cancel", job, h.Status)
		}
		if time.Since(t) > time.Duration(startTimeout)*time.Second {
			return failf(exitFail, "waited %d s for module 1 to hold job %s (it is %s): the engine did not start it", startTimeout, job, h.Status)
		}
		time.Sleep(250 * time.Millisecond)
	}
	heldS := time.Since(t).Seconds()
	t0 := time.Now()
	a, err := call(ctx, httpClient(2*time.Minute), api, http.MethodPost, "/v1/jobs/"+job+"/cancel", sg.mint(user, time.Now()), nil, nil)
	reqMS := time.Since(t0).Milliseconds()
	if err != nil {
		return err
	}
	var cj jobBody
	if a.Status != http.StatusOK || json.Unmarshal(a.Body, &cj) != nil || cj.Job.Status != "cancelling" {
		return failf(exitRefused, "the user's cancel of the running job answered %d %s with the job %q, want 200 and cancelling (request %s)", a.Status, orDash(a.ErrorCode), cj.Job.Status, orDash(a.RequestID))
	}
	limit := time.Duration(target+margin) * time.Second
	grace := time.Duration(120) * time.Second // the wait goes on past the bound, for the number: the assertion has failed by then
	var final string
	for {
		h, err := d.head(ctx, job)
		if err == nil {
			final = h.Status
			if terminal(h.Status) {
				break
			}
		}
		if time.Since(t0) > limit+grace || ctx.Err() != nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	clientS := time.Since(t0).Seconds()
	var dbS *float64
	if err := d.c.QueryRow(ctx, `SELECT extract(epoch FROM (finished_at - cancel_requested_at))::float8 FROM platform.jobs WHERE id = $1::uuid`, job).Scan(&dbS); err != nil {
		return d.scrub(err)
	}
	took := clientS
	if dbS != nil {
		took = *dbS
	}
	var cancelled, settled int64
	_ = d.c.QueryRow(ctx, `SELECT count(*) FILTER (WHERE module_state = 'cancelled'), count(*) FILTER (WHERE module_state <> 'cancelled') FROM platform.job_results WHERE job_id = $1::uuid AND origin = 'module'`, job).Scan(&cancelled, &settled)
	var problems []string
	switch {
	case final != "cancelled":
		problems = append(problems, fmt.Sprintf("the job is %s %.0f s after the cancel request, want cancelled within %.0f s (the target %d s and a margin of %d s for the load)", orDash(final), clientS, limit.Seconds(), target, margin))
	case took > limit.Seconds():
		problems = append(problems, fmt.Sprintf("the job took %.1f s to reach cancelled (the database's clock), the target is %d s and the margin for the load %d s", took, target, margin))
	}
	fact("load_cancel", "job", job, "status", final, "held_after_s", round1(heldS), "cancel_request_ms", reqMS, "cancel_to_cancelled_client_s", round1(clientS), "cancel_to_cancelled_db_s", round1(took),
		"target_s", target, "margin_s", margin, "bound_s", int(limit/time.Second), "module_results_cancelled", cancelled, "module_results_settled", settled)
	var v verdict
	v.check("cancel_reached_cancelled_within_the_target_plus_the_margin", problems)
	if len(v.failed) > 0 {
		return failf(exitFail, "%s", strings.Join(v.failed, "; "))
	}
	return nil
}

// ---- load-books ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// loadBookOKs are the properties load-books prints as `OK <name>`, in order; the stage's LOAD_OKS holds them too (stage-selftest.sh compares the two).
var loadBookOKs = []string{
	"every_job_ended_as_expected",
	"rows_equal_results",
	"every_pending_row_has_one_result",
	"results_name_their_rows",
	"one_charge_per_item",
	"charges_equal_results_with_a_unit",
	"reserve_closed_per_job",
	"one_release_per_reserve",
	"user_balances_closed",
	"module_holds_each_job_once",
	"events_legal_and_once_each",
	"no_cross_user_results",
	"no_cross_user_api_access",
	"settlement_drift_empty",
	"balance_drift_empty",
	"reserve_overdrawn_empty",
	"no_stale_events",
	"leader_lock_held_by_the_instance",
	"control_checks_detect_corruption",
}

// loadExpectedStatus: the one job the stage cancels (its label begins `cancel`) ends cancelled; every other ends succeeded.
func loadExpectedStatus(label string) string {
	if strings.HasPrefix(label, "cancel") {
		return "cancelled"
	}
	return "succeeded"
}

// jobMoney is the money of one job: its reserve, what was charged and released.
type jobMoney struct {
	Reserves, Releases, ReleasedCredits, Reserved, Charged, Released, UnitCostSum int64
}

func (d *db) jobMoneyOf(ctx context.Context, job string) (jobMoney, error) {
	var f jobMoney
	err := d.c.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM platform.ledger WHERE job_id = $1::uuid AND kind = 'reserve'),
		(SELECT count(*) FROM platform.ledger WHERE job_id = $1::uuid AND kind = 'release'),
		COALESCE((SELECT sum(available_delta) FROM platform.ledger WHERE job_id = $1::uuid AND kind = 'release'), 0)::bigint,
		COALESCE((SELECT reserved FROM platform.reserves WHERE job_id = $1::uuid), 0),
		COALESCE((SELECT charged FROM platform.reserves WHERE job_id = $1::uuid), 0),
		COALESCE((SELECT released FROM platform.reserves WHERE job_id = $1::uuid), 0),
		COALESCE((SELECT sum(units::bigint * unit_cost::bigint) FROM platform.ledger WHERE job_id = $1::uuid AND kind = 'charge'), 0)::bigint`, job).
		Scan(&f.Reserves, &f.Releases, &f.ReleasedCredits, &f.Reserved, &f.Charged, &f.Released, &f.UnitCostSum)
	if err != nil {
		return jobMoney{}, d.scrub(err)
	}
	return f, nil
}

// loadReserveProblems: one reserve, nothing left in it, what it says was charged is what the charge rows add up to (the per-JOB half of reserveClosed; the user's balance is judged once for every job of the user).
func loadReserveProblems(f jobMoney) []string {
	var out []string
	if f.Reserves != 1 {
		out = append(out, fmt.Sprintf("the ledger holds %s for the job, want exactly one", plural(int(f.Reserves), "reserve row")))
	}
	if f.Reserved-f.Charged-f.Released != 0 {
		out = append(out, fmt.Sprintf("reserved %d - charged %d - released %d = %d, want 0", f.Reserved, f.Charged, f.Released, f.Reserved-f.Charged-f.Released))
	}
	if f.Charged != f.UnitCostSum {
		out = append(out, fmt.Sprintf("platform.reserves says %d credits were charged, the job's charge rows add up to %d", f.Charged, f.UnitCostSum))
	}
	return out
}

// userMoney is a user's balance at one module against the ledger: what is reserved (nothing, once every job of the user has ended) and what is available (the grants less every charge).
type userMoney struct{ Reserved, Available, Granted, Charges int64 }

func (d *db) userMoneyOf(ctx context.Context, user, module string) (userMoney, error) {
	var m userMoney
	err := d.c.QueryRow(ctx, `SELECT
		COALESCE((SELECT reserved FROM platform.balances WHERE user_id = $1::uuid AND module_id = $2), 0),
		COALESCE((SELECT available FROM platform.balances WHERE user_id = $1::uuid AND module_id = $2), 0),
		COALESCE((SELECT sum(available_delta) FROM platform.ledger WHERE user_id = $1::uuid AND module_id = $2 AND kind = 'grant'), 0)::bigint,
		COALESCE((SELECT sum(units::bigint * unit_cost::bigint) FROM platform.ledger WHERE user_id = $1::uuid AND module_id = $2 AND kind = 'charge'), 0)::bigint`, user, module).
		Scan(&m.Reserved, &m.Available, &m.Granted, &m.Charges)
	if err != nil {
		return userMoney{}, d.scrub(err)
	}
	return m, nil
}

func loadUserMoneyProblems(m userMoney) []string {
	var out []string
	if m.Reserved != 0 {
		out = append(out, fmt.Sprintf("the user still holds %d reserved credits after every job ended", m.Reserved))
	}
	if m.Available != m.Granted-m.Charges {
		out = append(out, fmt.Sprintf("the user holds %d credits, the grants %d less the charges %d is %d", m.Available, m.Granted, m.Charges, m.Granted-m.Charges))
	}
	return out
}

func cmdLoadBooks(args []string) error {
	fs := flags("load-books")
	var spec, api, leader string
	fs.StringVar(&spec, "jobs", "", "label=job,label=job: every job of the run (every job of every user in it: a user's balance is judged against all of them)")
	fs.StringVar(&api, "api", "http://e2e-platform:8080", "the platform instance (the cross-user probe)")
	fs.StringVar(&leader, "leader", "e2e-platform", "the instance name that must hold the engine's leader lock now")
	if err := parse(fs, args); err != nil {
		return err
	}
	labels, ids, err := loadSplitJobs(spec)
	if err != nil {
		return err
	}
	ctx, cancel := ctxFor(45 * time.Minute)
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
	allowed, err := d.allowedHops(ctx)
	if err != nil {
		return err
	}
	probs := map[string][]string{}
	add := func(name, label string, ps []string) {
		for _, p := range ps {
			probs[name] = append(probs[name], label+": "+p)
		}
	}
	type userModule struct{ user, module string }
	pairs := map[userModule]bool{}
	firstJobOf := map[string]string{} // user -> one of the user's jobs (the cross-user probe)
	var users []string
	for i, id := range ids {
		label := labels[i]
		h, err := d.head(ctx, id)
		if err != nil {
			return err
		}
		pairs[userModule{h.User, h.Module}] = true
		if _, ok := firstJobOf[h.User]; !ok {
			firstJobOf[h.User] = id
			users = append(users, h.User)
		}
		if want := loadExpectedStatus(label); h.Status != want {
			add("every_job_ended_as_expected", label, []string{fmt.Sprintf("the job is %s, want %s", h.Status, want)})
		}
		if !h.Confirmed || !h.Started || !h.Finished {
			add("every_job_ended_as_expected", label, []string{fmt.Sprintf("confirmed_at, started_at and finished_at set: %t, %t, %t, want all three", h.Confirmed, h.Started, h.Finished)})
		}
		rows, results, charges, err := d.loadJob(ctx, id)
		if err != nil {
			return err
		}
		pending := map[string]rowInfo{}
		for _, w := range rows {
			if w.State == "pending" {
				pending[w.ID] = w
			}
		}
		add("rows_equal_results", label, rowsEqualResults(rows, results))
		add("every_pending_row_has_one_result", label, everyPendingRowHasOneResult(rows, results))
		add("results_name_their_rows", label, resultsNameTheirRows(rows, results))
		add("one_charge_per_item", label, atMostOneChargePerItem(charges))
		add("charges_equal_results_with_a_unit", label, chargesEqualResultsWithAUnit(charges, results))
		jm, err := d.jobMoneyOf(ctx, id)
		if err != nil {
			return err
		}
		add("reserve_closed_per_job", label, loadReserveProblems(jm))
		add("one_release_per_reserve", label, oneReleasePerReserve(reserveFacts{Reserved: jm.Reserved, Charged: jm.Charged, Releases: jm.Releases, ReleasedCredits: jm.ReleasedCredits}))
		// the job holds nothing of another user's: every row and every result names an address of the job's own user
		var foreign []string
		for _, w := range rows {
			if !loadOwnsAddress(h.User, w.Email) {
				foreign = append(foreign, "row "+w.Email)
			}
		}
		for _, r := range results {
			if !loadOwnsAddress(h.User, r.Email) {
				foreign = append(foreign, "result "+r.Email)
			}
		}
		if len(foreign) > 0 {
			add("no_cross_user_results", label, []string{fmt.Sprintf("%s hold an address that is not of the job's user: %s", plural(len(foreign), "row or result"), sample(foreign))})
		}
		// the module holds the job once
		switch h.Module {
		case "m1":
			once, count, err := d.loadModuleOneHolds(ctx, h, len(pending))
			if err != nil {
				return err
			}
			add("module_holds_each_job_once", label, append(once, count...))
		default:
			mj, ji, err := d.moduleJobsOf(ctx, h.Module, id)
			if err != nil {
				return err
			}
			stamped, _, err := d.sendRowFacts(ctx, id)
			if err != nil {
				return err
			}
			add("module_holds_each_job_once", label, moduleHoldsEachOnce(mj, ji, pending, stamped))
		}
		evs, err := d.events(ctx, id)
		if err != nil {
			return err
		}
		want := normalPath
		if h.Status == "cancelled" {
			want = bigCancelPath
		}
		add("events_legal_and_once_each", label, eventsFollowPath(evs, allowed, h.Status, want))
		fact("load_books", "label", label, "job", id, "module", h.Module, "status", h.Status, "rows", len(rows), "pending", len(pending), "results", len(results), "charge_rows", len(charges), "reserved", jm.Reserved, "charged", jm.Charged, "released", jm.Released)
	}
	// every user's balance at every module the user has a job at, against the ledger
	var upairs []userModule
	for p := range pairs {
		upairs = append(upairs, p)
	}
	sort.Slice(upairs, func(i, j int) bool { return upairs[i].user+upairs[i].module < upairs[j].user+upairs[j].module })
	for _, p := range upairs {
		m, err := d.userMoneyOf(ctx, p.user, p.module)
		if err != nil {
			return err
		}
		add("user_balances_closed", short(p.user)+" "+p.module, loadUserMoneyProblems(m))
	}
	// a result of a user's jobs that names an address of nobody's own is another user's, whichever job it sits in (the same test as above, in SQL, over EVERY job of the user, the ones this list names or not)
	for _, u := range users {
		var n int64
		if err := d.c.QueryRow(ctx, `SELECT count(*) FROM platform.job_results r JOIN platform.jobs j ON j.id = r.job_id WHERE j.user_id = $1::uuid
			AND strpos(lower(r.email), $2) = 0 AND strpos(lower(r.email), $3) = 0`, u, loadVerifyPrefix(u), userPrefix(u)).Scan(&n); err != nil {
			return d.scrub(err)
		}
		if n != 0 {
			add("no_cross_user_results", short(u), []string{fmt.Sprintf("%s in the user's jobs name an address that is not the user's", plural(int(n), "result"))})
		}
	}
	// the API: a user is refused another user's job and its results
	probes := 0
	for i, u := range users {
		other := users[(i+1)%len(users)]
		if other == u {
			continue
		}
		for _, path := range []string{"/v1/jobs/" + firstJobOf[other], "/v1/jobs/" + firstJobOf[other] + "/results?limit=5"} {
			a, err := call(ctx, httpClient(time.Minute), api, http.MethodGet, path, sg.mint(u, time.Now()), nil, nil)
			if err != nil {
				return err
			}
			probes++
			if a.Status != http.StatusNotFound && a.Status != http.StatusForbidden {
				add("no_cross_user_api_access", short(u), []string{fmt.Sprintf("GET %s as another user answered %d, want 404 or 403", strings.SplitN(path, "?", 2)[0], a.Status)})
			}
		}
	}
	if probes == 0 {
		add("no_cross_user_api_access", "probe", []string{"no pair of users was probed: the check holds of an empty set"})
	}
	// the drift views and the stale events, over the whole run
	sd, err := d.driftRows(ctx, `SELECT job_id::text || ' ' || COALESCE(item_ref, '-') || ' ' || problem FROM platform.job_settlement_drift ORDER BY 1 LIMIT 6`)
	if err != nil {
		return err
	}
	add("settlement_drift_empty", "view", prefixed("platform.job_settlement_drift is not empty: ", sd))
	bd, err := d.driftRows(ctx, `SELECT user_id::text || ' ' || module_id || ' stored ' || stored_available || '/' || stored_reserved || ' ledger ' || ledger_available || '/' || ledger_reserved FROM platform.balance_drift ORDER BY 1 LIMIT 6`)
	if err != nil {
		return err
	}
	add("balance_drift_empty", "view", prefixed("platform.balance_drift is not empty: ", bd))
	ro, err := d.driftRows(ctx, `SELECT row_to_json(t)::text FROM platform.reserve_overdrawn t ORDER BY 1 LIMIT 6`)
	if err != nil {
		return err
	}
	add("reserve_overdrawn_empty", "view", prefixed("platform.reserve_overdrawn is not empty: ", ro))
	stale, err := d.driftRows(ctx, `SELECT job_id::text || ' ' || created_at::text FROM platform.job_events WHERE kind = 'stale' ORDER BY id LIMIT 6`)
	if err != nil {
		return err
	}
	add("no_stale_events", "events", prefixed("the engine raised a stale event: ", stale))
	flagKinds, err := d.driftRows(ctx, `SELECT COALESCE(detail->>'kind', '-') || ' x' || count(*) FROM platform.job_events WHERE kind = 'flag' GROUP BY COALESCE(detail->>'kind', '-') ORDER BY 1`)
	if err != nil {
		return err
	}
	fact("load_flags", "flag_events", strings.Join(flagKinds, ", "))
	names, locks, err := d.holders(ctx)
	if err != nil {
		return err
	}
	var lp []string
	if locks != 1 || joinNames(names) != leader {
		lp = append(lp, fmt.Sprintf("%d granted lock(s) on the leader key held by %q, want exactly one, held by %q (the engine's loop is not running in the instance that serves the load)", locks, joinNames(names), leader))
	}
	add("leader_lock_held_by_the_instance", "lock", lp)

	var v verdict
	for _, name := range loadBookOKs {
		switch name {
		case "control_checks_detect_corruption":
			v.check(name, controlDetectsCorruption())
		default:
			v.check(name, probs[name])
		}
	}
	fact("load_books_summary", "jobs", len(ids), "users", len(users), "user_module_pairs", len(upairs), "cross_user_probes", probes, "ok", len(v.ok), "failed", len(v.failed))
	if len(v.failed) > 0 {
		return failf(exitFail, "%d of %d properties failed: %s", len(failedNames(v.failed)), len(loadBookOKs), strings.Join(failedNames(v.failed), ", "))
	}
	return nil
}

// loadModuleOneHolds is moduleHolding without its "no other job of the caller" rule (a load user may have a seed job beside its main one): module 1 holds this platform job once under its idempotency key,
// platform.jobs.module_job_ref names it, and its item count is the pending rows.
func (d *db) loadModuleOneHolds(ctx context.Context, h jobHead, pending int) (once, count []string, err error) {
	caller := tenant.M1CallerID(h.User)
	var keyed, total, items int64
	var held, ref string
	if err = d.c.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM verify.jobs WHERE idem_caller_id = $1 AND idempotency_key = $2),
		COALESCE((SELECT id::text FROM verify.jobs WHERE idem_caller_id = $1 AND idempotency_key = $2 LIMIT 1), ''),
		COALESCE((SELECT module_job_ref FROM platform.jobs WHERE id = $3::uuid), ''),
		COALESCE((SELECT total_count FROM verify.jobs WHERE idem_caller_id = $1 AND idempotency_key = $2 LIMIT 1), -1)::bigint`, caller, h.ID, h.ID).Scan(&keyed, &held, &ref, &total); err != nil {
		return nil, nil, d.scrub(err)
	}
	if keyed != 1 {
		once = append(once, fmt.Sprintf("module 1 holds %s under the idempotency key of the platform job, want exactly one", plural(int(keyed), "job")))
	}
	if held == "" {
		return append(once, "module 1 holds no job under the idempotency key of the platform job"), []string{"module 1 holds no job, so it has no item count"}, nil
	}
	if ref != held {
		once = append(once, fmt.Sprintf("platform.jobs.module_job_ref is %q, the job module 1 holds is %q", ref, held))
	}
	if err = d.c.QueryRow(ctx, `SELECT count(*) FROM verify.job_rows WHERE job_id = $1::uuid`, held).Scan(&items); err != nil {
		return nil, nil, d.scrub(err)
	}
	if total != int64(pending) || items != int64(pending) {
		count = append(count, fmt.Sprintf("module 1's job counts %d item(s) and holds %d row(s), the platform's job has %d pending row(s)", total, items, pending))
	}
	return once, count, nil
}
