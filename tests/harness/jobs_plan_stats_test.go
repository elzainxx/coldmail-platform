//go:build harness

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/jobs"
)

// THE ENGINE'S STATEMENTS OVER A WHOLE JOB MUST NOT DEPEND ON THE TABLE STATISTICS (internal/jobs/plan_guard.go has the argument; Phase 8, the browser test of the verification cancel).
//
// THE CONDITION, built here exactly: platform.job_rows and platform.job_results are ANALYSED while they hold two small jobs (so the planner holds a most-common-values list that covers every job it has ever
// seen), autovacuum is switched off on both for the test, and only THEN a job of 30,000 rows and its results are bulk-loaded. For a job id the statistics have never met, the planner expects one row from
// each table; asked for the rows that have no result it takes a nested loop that reads the job's whole results again for every one of its rows (30,000 x 30,000: 40 s on a runner; the same statement takes
// 0.2 s for 100,000 rows once autovacuum has analysed the tables, which is why it came and went with the runner's day and not with the code).
//
// WHAT EACH TEST PROVES, and what a red or a green of each means on the runner (this machine cannot run a database: the tests are written for the db-tests workflow and have never run anywhere else):
//
//   - TestJobsPlanStats_TheOldStatementsAreQuadraticWhenThePlannerKnowsNothingOfTheJob is the CONTROL. It replays the old statements of the store (a copy of their text) and shows two things, separately.
//     (1) The planner's OWN choice on the stale statistics is run under a statement timeout and PRINTED, with its plan: a line `NATURAL ... CANCELLED` says the hypothesis (a quadratic plan on stale
//     statistics) is true of that statement on this runner, a line `NATURAL ... finished in N ms` says it is not (and then the property test below prints which statement of the engine is slow). Nothing
//     is asserted about it: it is the planner's, and a control that depended on the planner choosing the bad plan would not be a control. (2) The same statements with the planner HELD to a nested loop over
//     sequential scans (hash and merge joins and every index scan switched off, transaction-local) are CANCELLED by the same kind of timeout: the shape is quadratic when the planner takes it, which is what the
//     fix removes. A control that finished would mean the job is too small to show the hazard (red: the property test would prove nothing).
//   - TestJobsPlanStats_TheEngineStatementsDoNotDependOnTheTableStatistics is the PROPERTY, on the same condition and the real store: every call of the engine over a whole job finishes in under two seconds
//     (the numbers are logged), counts what it should, and the plan of each statement written as a set difference holds no nested loop that reads the job's rows or results for every row of its outer side. It
//     FAILS on the old statements if the planner takes the quadratic plan on this runner, and passes on the fix.
//   - TestJobsPlanStats_PlanRuleBites is the control of the plan reader: a plan that has the bad shape is found, one that has not is not.

const (
	jppRows           = 30000
	jppUnansweredB    = 6000             // the rows of job B that nothing answered for: what FailJob writes a result for, and what PendingRows hands over
	jppDeadline       = 2 * time.Second  // what a call of the engine over a whole job may take
	jppCallLimit      = 20 * time.Second // after this a call is cancelled and the test says so (a quadratic plan takes 40 s)
	jppNaturalTimeout = 8 * time.Second
	jppControlTimeout = 3 * time.Second
)

// the old statements, as the store ran them until this change: the missing-results count of Complete and Finish, the counts of EngineWork and EngineJobByID, and the platform's results for the rows that
// have none (Expire, FailJob, Release). $1 is the job id.
const (
	jppOldMissing = `SELECT count(*) FROM platform.job_rows w WHERE w.job_id = $1::uuid AND w.state = 'pending'
		AND NOT EXISTS (SELECT 1 FROM platform.job_results r WHERE r.job_id = w.job_id AND r.item_ref = w.id)`
	jppOldCounts = `SELECT c.n_rows, c.n_pending, c.n_submitted, c.n_results, c.n_pending_results, c.n_unsubmitted
		FROM platform.jobs j CROSS JOIN LATERAL (
			SELECT count(*)::bigint AS n_rows,
			       count(*) FILTER (WHERE w.state = 'pending')::bigint AS n_pending,
			       count(*) FILTER (WHERE w.state = 'pending' AND w.submitted_at IS NOT NULL)::bigint AS n_submitted,
			       count(r.item_ref)::bigint AS n_results,
			       count(r.item_ref) FILTER (WHERE w.state = 'pending')::bigint AS n_pending_results,
			       count(*) FILTER (WHERE w.state = 'pending' AND w.submitted_at IS NULL AND r.item_ref IS NULL)::bigint AS n_unsubmitted
			FROM platform.job_rows w
			LEFT JOIN platform.job_results r ON r.job_id = w.job_id AND r.item_ref = w.id
			WHERE w.job_id = j.id
		) c WHERE j.id = $1::uuid`
	jppOldPlatformEnd = `INSERT INTO platform.job_results (job_id, user_id, item_ref, ordinal, email, origin, module_state, reason, decision, rule)
		SELECT r.job_id, r.user_id, r.id, r.ordinal, COALESCE(r.email_norm, r.email_raw), 'platform', 'infrastructure_failure', NULL, 'free', 'P-04'
		FROM platform.job_rows r
		WHERE r.job_id = $1::uuid
		  AND NOT EXISTS (SELECT 1 FROM platform.job_results x WHERE x.job_id = r.job_id AND x.item_ref = r.id)`
)

// jppInsertResults gives the first $2 rows of the job $1 a result of the module, in ONE statement (what the engine's recording does in pages): free, so that no ledger is involved.
const jppInsertResults = `INSERT INTO platform.job_results (job_id, user_id, item_ref, ordinal, email, origin, module_state, decision, rule)
	SELECT w.job_id, w.user_id, w.id, w.ordinal, COALESCE(w.email_norm, w.email_raw), 'module', 'valid', 'free', 'M1-19'
	FROM platform.job_rows w WHERE w.job_id = $1 AND w.state = 'pending' AND w.ordinal <= $2 ORDER BY w.ordinal`

// jppHostile holds the planner to a nested loop over sequential scans, for the transaction: the plan the old statements take when the planner believes the job is one row, whatever it believes.
var jppHostile = [][2]string{{"enable_hashjoin", "off"}, {"enable_mergejoin", "off"}, {"enable_indexscan", "off"}, {"enable_indexonlyscan", "off"}, {"enable_bitmapscan", "off"}}

type jppWorld struct {
	*jeEnv
}

// newJppWorld migrates a database, switches autovacuum off on the two tables (restored when the test ends), gives each table two small jobs with their results and ANALYSES them. No job exists yet that the
// statistics have seen anything of: bigJob makes them, after this.
func newJppWorld(t *testing.T) *jppWorld {
	t.Helper()
	w := &jppWorld{jeEnv: newJeEnv(t)}
	for _, tbl := range []string{"platform.job_rows", "platform.job_results"} {
		tbl := tbl
		w.exec("ALTER TABLE " + tbl + " SET (autovacuum_enabled = false)")
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := w.admin.Exec(ctx, "ALTER TABLE "+tbl+" RESET (autovacuum_enabled)"); err != nil {
				t.Errorf("cannot restore autovacuum on %s: %v", tbl, err)
			}
		})
	}
	for i := 0; i < 2; i++ {
		j := w.confirmN(w.newUser(), jobs.ModuleVerify, 3)
		jobWalkTo(t, w.admin, j.ID, "running")
		w.exec(jppInsertResults, j.ID, 3)
		jobWalkTo(t, w.admin, j.ID, "succeeded")
	}
	w.exec("ANALYZE platform.job_rows, platform.job_results")
	if n := w.int(`SELECT count(*) FROM pg_stats WHERE schemaname = 'platform' AND tablename IN ('job_rows', 'job_results') AND attname = 'job_id' AND most_common_vals IS NOT NULL`); n != 2 {
		t.Fatalf("the instrument is wrong: %d of the two tables have a most-common-values list for job_id after the ANALYZE, want 2 (the small jobs did not give the statistics a shape)", n)
	}
	return w
}

// bigJob creates, previews, confirms and starts a job of jppRows rows for a user of its own, then, in one statement each, gives the first `results` rows a result of the module and stamps them as handed
// over (the rest are rows no module was given and nothing answered for). The tables hold no statistic of this job. It returns the owner and the job.
func (w *jppWorld) bigJob(results int) (user, job string) {
	w.t.Helper()
	user = w.newUser()
	j := w.confirmN(user, jobs.ModuleVerify, jppRows, jeConfirmOpts{Fund: 2 * jppRows})
	if _, err := w.jobs.Start(testCtx(w.t), j.ID, ""); err != nil {
		w.t.Fatalf("Start(%s): %v", j.ID, err)
	}
	w.exec(jppInsertResults, j.ID, results)
	w.exec("UPDATE platform.job_rows SET submitted_at = now() WHERE job_id = $1 AND ordinal <= $2", j.ID, results)
	return user, j.ID
}

// requireStale proves the condition holds now: neither table has been analysed since the load (the size the statistics were taken at is a page or two, the table is hundreds of pages), and says so in the log.
func (w *jppWorld) requireStale() {
	w.t.Helper()
	for _, tbl := range []string{"platform.job_rows", "platform.job_results"} {
		relpages := w.int("SELECT relpages FROM pg_class WHERE oid = $1::text::regclass", tbl)
		pages := w.int("SELECT pg_relation_size($1::text::regclass) / 8192", tbl)
		w.t.Logf("STALE %-22s statistics taken at %d page(s); the table is %d pages now; autovacuum off", tbl, relpages, pages)
		if relpages > 2 || pages < 100 {
			w.t.Fatalf("the statistics of %s are not stale (they describe %d pages, the table has %d): the test would prove nothing", tbl, relpages, pages)
		}
	}
}

// inRolledBackTx runs fn in a transaction of the superuser connection with the settings applied (transaction-local) and a statement timeout; the transaction is ALWAYS rolled back, so a statement that wrote
// writes nothing.
func (w *jppWorld) inRolledBackTx(settings [][2]string, timeout time.Duration, fn func(ctx context.Context, tx pgx.Tx) error) error {
	w.t.Helper()
	ctx := testCtx(w.t)
	tx, err := w.admin.Begin(ctx)
	if err != nil {
		w.t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, s := range settings {
		if _, err := tx.Exec(ctx, "SELECT set_config($1, $2, true)", s[0], s[1]); err != nil {
			w.t.Fatalf("set %s: %v", s[0], err)
		}
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", fmt.Sprint(timeout.Milliseconds())); err != nil {
		w.t.Fatalf("set statement_timeout: %v", err)
	}
	return fn(ctx, tx)
}

// run runs one statement ($1 the job) under the settings and the timeout, rolled back, and says how long it took and what it answered (nil: it finished).
func (w *jppWorld) run(settings [][2]string, timeout time.Duration, sql, job string) (time.Duration, error) {
	w.t.Helper()
	var took time.Duration
	err := w.inRolledBackTx(settings, timeout, func(ctx context.Context, tx pgx.Tx) error {
		start := time.Now()
		_, err := tx.Exec(ctx, sql, job)
		took = time.Since(start)
		return err
	})
	return took, err
}

// jppCancelled says whether an error is the server's statement timeout (SQLSTATE 57014).
func jppCancelled(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "57014"
}

// literal is the statement with the job id written into it, for EXPLAIN (which plans the statement as the store's custom plan sees it: the value known).
func jppLiteral(sql, job string) string { return strings.ReplaceAll(sql, "$1", "'"+job+"'") }

// explainText is the plan of the statement as text, under the settings.
func (w *jppWorld) explainText(settings [][2]string, sql, job string) string {
	w.t.Helper()
	var lines []string
	err := w.inRolledBackTx(settings, time.Minute, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "EXPLAIN "+jppLiteral(sql, job))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l string
			if err := rows.Scan(&l); err != nil {
				return err
			}
			lines = append(lines, l)
		}
		return rows.Err()
	})
	if err != nil {
		w.t.Fatalf("EXPLAIN: %v", err)
	}
	return strings.Join(lines, "\n")
}

// explainJSON is the plan of the statement as the JSON the plan reader walks.
func (w *jppWorld) explainJSON(sql, job string) []byte {
	w.t.Helper()
	var raw []byte
	err := w.inRolledBackTx(nil, time.Minute, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "EXPLAIN (FORMAT JSON) "+jppLiteral(sql, job)).Scan(&raw)
	})
	if err != nil {
		w.t.Fatalf("EXPLAIN (FORMAT JSON): %v", err)
	}
	return raw
}

// call runs one call of the engine's store under a limit after which it is cancelled, logs how long it took, and fails the test when it took more than jppDeadline.
func (w *jppWorld) call(name string, fn func(ctx context.Context) error) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(testCtx(w.t), jppCallLimit)
	defer cancel()
	start := time.Now()
	err := fn(ctx)
	took := time.Since(start)
	w.t.Logf("TIMING %-44s %9.1f ms (limit %d ms)", name, float64(took.Microseconds())/1000, jppDeadline.Milliseconds())
	switch {
	case ctx.Err() != nil:
		w.t.Fatalf("%s was cancelled after %s without an answer: a statement over the job is quadratic in its size on these statistics", name, jppCallLimit)
	case err != nil:
		w.t.Fatalf("%s: %v", name, err)
	case took > jppDeadline:
		w.t.Errorf("%s took %s, more than %s: it depends on the table statistics (the plans printed above say how)", name, took.Round(time.Millisecond), jppDeadline)
	}
}

// ---- the plan reader ----

// jppPlanProblems reads an EXPLAIN (FORMAT JSON) plan and says where a NESTED LOOP reads the job's rows or results for every row of its outer side: a Nested Loop node whose inner side reaches a scan of
// platform.job_rows or platform.job_results without passing an Aggregate or a SetOp (those return one row, or the difference, once per execution; a lateral join over the jobs of a pass re-runs one per job,
// never one per row). The rule is about the SHAPE and so it also names a primary-key probe per row: the statements it is applied to are written without any join between the rows and the results.
func jppPlanProblems(raw []byte) ([]string, error) {
	var top []map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	if len(top) == 0 {
		return nil, errors.New("the plan is empty")
	}
	root, _ := top[0]["Plan"].(map[string]any)
	if root == nil {
		return nil, errors.New("the output has no Plan")
	}
	var out []string
	jppWalk(root, &out)
	return out, nil
}

func jppKids(n map[string]any) []map[string]any {
	var out []map[string]any
	if ps, ok := n["Plans"].([]any); ok {
		for _, p := range ps {
			if m, ok := p.(map[string]any); ok {
				out = append(out, m)
			}
		}
	}
	return out
}

func jppWalk(n map[string]any, out *[]string) {
	if n["Node Type"] == "Nested Loop" {
		for _, c := range jppKids(n) {
			if c["Parent Relationship"] == "Inner" && jppScansTheJob(c) {
				*out = append(*out, fmt.Sprintf("a Nested Loop (%v join) reads the job's rows or results on its inner side for every row of its outer side", n["Join Type"]))
			}
		}
	}
	for _, c := range jppKids(n) {
		jppWalk(c, out)
	}
}

func jppScansTheJob(n map[string]any) bool {
	switch n["Node Type"] {
	case "Aggregate", "SetOp":
		return false
	}
	if rel, _ := n["Relation Name"].(string); (rel == "job_rows" || rel == "job_results") && strings.Contains(fmt.Sprint(n["Node Type"]), "Scan") {
		return true
	}
	for _, c := range jppKids(n) {
		if jppScansTheJob(c) {
			return true
		}
	}
	return false
}

// ---- the tests ----

func TestJobsPlanStats_TheOldStatementsAreQuadraticWhenThePlannerKnowsNothingOfTheJob(t *testing.T) {
	w := newJppWorld(t)
	_, job := w.bigJob(jppRows - 1000) // 29,000 rows answered, 1,000 not: the anti join has 4.5 x 10^8 comparisons to make when it is a nested loop over scans
	w.requireStale()
	for _, c := range []struct{ name, sql string }{
		{"missing results (Complete, Finish)", jppOldMissing},
		{"the counts (EngineWork, EngineJobByID)", jppOldCounts},
		{"results for the rows with none (Expire, FailJob, Release)", jppOldPlatformEnd},
	} {
		// (1) the planner's own choice on the stale statistics: printed, never asserted
		t.Logf("PLAN (the planner's own, stale statistics) %s:\n%s", c.name, w.explainText(nil, c.sql, job))
		took, err := w.run(nil, jppNaturalTimeout, c.sql, job)
		switch {
		case jppCancelled(err):
			t.Logf("NATURAL %-62s CANCELLED after %s: the planner's own plan on the stale statistics is QUADRATIC (the hypothesis holds for this statement)", c.name, took.Round(time.Millisecond))
		case err != nil:
			t.Fatalf("NATURAL %s: %v", c.name, err)
		default:
			t.Logf("NATURAL %-62s finished in %s: the planner's own plan on the stale statistics is NOT quadratic for this statement here", c.name, took.Round(time.Millisecond))
		}
		// (2) the control: the planner held to a nested loop over sequential scans. The statement must be cancelled, and the plan must be the one that was asked for.
		plan := w.explainText(jppHostile, c.sql, job)
		if !strings.Contains(plan, "Nested Loop") || !strings.Contains(plan, "Seq Scan on job_results") {
			t.Fatalf("the control's plan for %s is not a nested loop over a sequential scan of job_results (the settings did not hold the planner):\n%s", c.name, plan)
		}
		took, err = w.run(jppHostile, jppControlTimeout, c.sql, job)
		switch {
		case err == nil:
			t.Errorf("CONTROL %s finished in %s although the planner was held to a nested loop over sequential scans of a job of %d rows: the job is too small to show the hazard, or the statement is not quadratic", c.name, took.Round(time.Millisecond), jppRows)
		case !jppCancelled(err):
			t.Errorf("CONTROL %s: %v, want the statement timeout (57014)", c.name, err)
		case took < jppControlTimeout*9/10:
			t.Errorf("CONTROL %s was cancelled after only %s, before its %s timeout", c.name, took.Round(time.Millisecond), jppControlTimeout)
		default:
			t.Logf("CONTROL %-62s CANCELLED after %s (timeout %s): a nested loop over the job's rows and results is quadratic", c.name, took.Round(time.Millisecond), jppControlTimeout)
		}
	}
}

func TestJobsPlanStats_TheEngineStatementsDoNotDependOnTheTableStatistics(t *testing.T) {
	w := newJppWorld(t)
	// A is the cancel of the browser test: 400 rows that no module was given, the rest handed over and answered. B is a job of which 6,000 rows are still to hand over and the rest are answered, which an
	// engine that restarted (PendingRows) or a job that fails (FailJob) meets.
	userA, a := w.bigJob(jppRows - 400)
	_, b := w.bigJob(jppRows - jppUnansweredB)
	w.requireStale()

	// the plans of the statements written as a set difference: printed, and none of them holds a nested loop that reads the job for every row of its outer side
	for name, sql := range jobs.PlanProbes() {
		t.Logf("PLAN (the planner's own, stale statistics) %s:\n%s", name, w.explainText(nil, sql, a))
		problems, err := jppPlanProblems(w.explainJSON(sql, a))
		if err != nil {
			t.Fatalf("the plan of %s cannot be read: %v", name, err)
		}
		for _, p := range problems {
			t.Errorf("%s: %s", name, p)
		}
	}

	// B: the rows to hand over (PendingRows is an anti join of the rows to the results, guarded)
	w.call("PendingRows(B, every row)", func(ctx context.Context) error {
		rows, err := w.jobs.PendingRows(ctx, b, jobs.MaxEngineIDs)
		if err == nil && len(rows) != jppUnansweredB {
			err = fmt.Errorf("got %d rows to hand over, want %d", len(rows), jppUnansweredB)
		}
		return err
	})

	// A: the user's cancel, then the engine's step as the browser test meets it
	if cj, err := w.jobs.CancelBeforeStart(testCtx(t), userA, a); err != nil || cj.Status != jobs.StatusCancelling {
		t.Fatalf("the user's cancel of the running job: %v, %v", cj.Status, err)
	}
	var ea, eb jobs.EngineJob
	w.call("EngineJobByID(A)", func(ctx context.Context) error {
		var err error
		ea, err = w.jobs.EngineJobByID(ctx, a)
		return err
	})
	if ea.Rows != jppRows || ea.Pending != jppRows || ea.Submitted != jppRows-400 || ea.Results != jppRows-400 || ea.PendingResults != jppRows-400 || ea.Unsubmitted != 400 || ea.Unresolved() != 400 {
		t.Fatalf("the counts of A: %+v, want %d rows, %d pending, %d submitted, %d results, %d of them for pending rows, 400 unsubmitted, 400 unresolved", ea, jppRows, jppRows, jppRows-400, jppRows-400, jppRows-400)
	}
	w.call("EngineWork(10) with A and B", func(ctx context.Context) error {
		work, err := w.jobs.EngineWork(ctx, 10)
		if err != nil {
			return err
		}
		for _, j := range work {
			switch j.ID {
			case a:
				if j.Rows != ea.Rows || j.Pending != ea.Pending || j.Submitted != ea.Submitted || j.Results != ea.Results || j.PendingResults != ea.PendingResults || j.Unsubmitted != ea.Unsubmitted {
					return fmt.Errorf("EngineWork counts A differently from EngineJobByID: %+v and %+v", j, ea)
				}
			case b:
				eb = j
			}
		}
		if eb.ID != b {
			return fmt.Errorf("EngineWork(10) holds %d jobs and not B", len(work))
		}
		return nil
	})
	if answered := jppRows - jppUnansweredB; eb.Rows != jppRows || eb.Pending != jppRows || eb.Submitted != answered || eb.Results != answered || eb.PendingResults != answered || eb.Unsubmitted != jppUnansweredB || eb.Unresolved() != jppUnansweredB {
		t.Fatalf("the counts of B: %+v, want %d rows, %d submitted, %d answered, %d unsubmitted", eb, jppRows, answered, answered, jppUnansweredB)
	}

	w.call("CancelUnsubmitted(A)", func(ctx context.Context) error {
		n, err := w.jobs.CancelUnsubmitted(ctx, a)
		if err == nil && n != 400 {
			err = fmt.Errorf("wrote %d platform results, want 400", n)
		}
		return err
	})
	w.call("EngineJobByID(A) after it", func(ctx context.Context) error {
		var err error
		ea, err = w.jobs.EngineJobByID(ctx, a)
		if err == nil && (ea.Unsubmitted != 0 || ea.Unresolved() != 0 || ea.Results != jppRows) {
			err = fmt.Errorf("after CancelUnsubmitted: %d unsubmitted, %d unresolved, %d results", ea.Unsubmitted, ea.Unresolved(), ea.Results)
		}
		return err
	})
	w.call("Complete(A)", func(ctx context.Context) error {
		j, err := w.jobs.Complete(ctx, a)
		if err == nil && j.Status != jobs.StatusCompleting {
			err = fmt.Errorf("the job is %s, want completing", j.Status)
		}
		return err
	})
	w.call("Finish(A)", func(ctx context.Context) error {
		j, err := w.jobs.Finish(ctx, a)
		if err == nil && j.Status != jobs.StatusCancelled {
			err = fmt.Errorf("the job is %s, want cancelled (a cancel was accepted)", j.Status)
		}
		return err
	})
	// B: the job fails; the platform writes a result for each of the rows nobody answered
	w.call("FailJob(B)", func(ctx context.Context) error {
		j, err := w.jobs.FailJob(ctx, b, "the plan-statistics test fails the job")
		if err == nil && j.Status != jobs.StatusFailed {
			err = fmt.Errorf("the job is %s, want failed", j.Status)
		}
		return err
	})

	// the books: every row has exactly one result, the platform's own for the rows nobody answered, and the reserve of each job went back once
	for _, c := range []struct {
		job, platformRule string
		platform          int64
	}{{a, "P-01", 400}, {b, "P-04", jppUnansweredB}} {
		if n := w.int("SELECT count(*) FROM platform.job_results WHERE job_id = $1", c.job); n != jppRows {
			t.Errorf("job %s holds %d results, want one for each of its %d rows", c.job, n, jppRows)
		}
		if n := w.int("SELECT count(*) FROM platform.job_results WHERE job_id = $1 AND origin = 'platform' AND rule = $2", c.job, c.platformRule); n != c.platform {
			t.Errorf("job %s holds %d platform results of rule %s, want %d", c.job, n, c.platformRule, c.platform)
		}
		if n := w.releaseRows(c.job); n != 1 {
			t.Errorf("job %s has %d release rows, want exactly one", c.job, n)
		}
		if n := w.int("SELECT reserved - charged - released FROM platform.reserves WHERE job_id = $1", c.job); n != 0 {
			t.Errorf("job %s still holds %d credits of its reserve", c.job, n)
		}
	}
	t.Logf("NOT CHECKED: RecordResults (a page of reported items joined to the job's rows by key: page x job at worst, in the transaction that settles the ledger) and the module-facing items of a send job (EnsureJobItems, markNeverSubmittedItems on a send job: the harness has no 30,000-recipient send here); the statements guarded rather than rewritten are held to the clock above and to internal/jobs/plan_guard_test.go, not to a plan")
}

// The control of the plan reader: a nested loop that reads the job's results for every row of its outer side is found, a set difference and a lateral join over one job's aggregates are not.
func TestJobsPlanStats_PlanRuleBites(t *testing.T) {
	const bad = `[{"Plan":{"Node Type":"Aggregate","Plans":[{"Node Type":"Nested Loop","Join Type":"Anti","Parent Relationship":"Outer","Plans":[
		{"Node Type":"Seq Scan","Parent Relationship":"Outer","Relation Name":"job_rows"},
		{"Node Type":"Materialize","Parent Relationship":"Inner","Plans":[{"Node Type":"Seq Scan","Parent Relationship":"Outer","Relation Name":"job_results"}]}]}]}}]`
	const probe = `[{"Plan":{"Node Type":"Nested Loop","Join Type":"Anti","Plans":[
		{"Node Type":"Seq Scan","Parent Relationship":"Outer","Relation Name":"job_rows"},
		{"Node Type":"Index Only Scan","Parent Relationship":"Inner","Relation Name":"job_results"}]}}]`
	const setDifference = `[{"Plan":{"Node Type":"Aggregate","Plans":[{"Node Type":"Subquery Scan","Parent Relationship":"Outer","Plans":[{"Node Type":"SetOp","Strategy":"Hashed","Plans":[
		{"Node Type":"Append","Parent Relationship":"Outer","Plans":[
			{"Node Type":"Index Scan","Parent Relationship":"Member","Relation Name":"job_rows"},
			{"Node Type":"Index Only Scan","Parent Relationship":"Member","Relation Name":"job_results"}]}]}]}]}}]`
	const lateral = `[{"Plan":{"Node Type":"Nested Loop","Join Type":"Inner","Plans":[
		{"Node Type":"Index Scan","Parent Relationship":"Outer","Relation Name":"jobs"},
		{"Node Type":"Aggregate","Parent Relationship":"Inner","Plans":[{"Node Type":"Index Scan","Parent Relationship":"Outer","Relation Name":"job_rows"}]}]}}]`
	for _, c := range []struct {
		name, plan string
		want       int
	}{
		{"a nested loop over a materialised scan of the results", bad, 1},
		{"a nested loop that probes the results for every row (the rule is about the shape)", probe, 1},
		{"a set difference of the two reads", setDifference, 0},
		{"a lateral join of one job to the aggregates over its rows", lateral, 0},
	} {
		got, err := jppPlanProblems([]byte(c.plan))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(got) != c.want {
			t.Errorf("%s: the plan reader found %v, want %d problem(s)", c.name, got, c.want)
		}
	}
	if _, err := jppPlanProblems([]byte(`[]`)); err == nil {
		t.Error("an empty plan was read as a plan without problems: the reader must refuse what it cannot read")
	}
}
