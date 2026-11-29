//go:build harness

package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// THE DATABASE'S OWN TRUTH ABOUT THE JOB (stage J8, Phase 8 chunk A1: diagnostics). The first runner run of J8 against the fixed module 1 showed the platform recording every row module 1 had cancelled in one
// step of nine seconds and then waiting for ever: module 1 said submitted 99960, settled 0, cancelled 93803, pending 6157, complete false, and its cancel route answered `already_cancelled` with the same totals. What
// the module's HTTP answers cannot say is WHAT STATE the 6157 rows are in and WHAT holds them, so this file reads that from the database the harness already has a superuser connection to (module 1's tables are in the
// schema `verify` of the same database; verify.jobs.id is the module reference of the job). Read-only: nothing here writes, locks a row or changes a plan; the one EXPLAIN is never executed.
//
// What is read, at the first sample, in every sample taken at least `--diag-s` (15) seconds after the last such read, and once more at the end (whatever the verdict), each printed as `{"fact":"bigcancel_db",...}`:
//
//	work_items   the job's work items by status: how many, how many hold a lock (locked_by), the oldest and newest lock time, the earliest and latest not_before, the highest attempt, who holds them
//	job          verify.jobs.cancelled_at of the job against the database's now(), and the job's own counters
//	sessions     pg_stat_activity of this database grouped by state and wait event: how many, the oldest open transaction, how long idle, the first 120 characters of a query (a long transaction or an
//	             idle-in-transaction session shows), the sessions whose transaction is older than twenty seconds one by one, who blocks whom, and how many locks are waiting
//	job_rows     how many rows of the job have no work item and how many point at a work item of another job
//	table        the statistics of verify.work_items (live and dead tuples, the last analyze and autoanalyze, rows modified since): a table of 100,000 rows that was filled a minute ago may have none
//	plan         ONCE, the plan the planner makes of a copy of module 1's claim statement (DequeueReady), without running it: a claim planned as a nested loop over a subquery with `FOR UPDATE SKIP LOCKED LIMIT`
//	             may lease more rows than its LIMIT. It is a COPY of the statement of control-plane/internal/store/postgres.go and can drift from it; it is evidence for a hypothesis, not a test
//
// and, once at the end, `bigcancel_m1_status_raw`: module 1's own `GET /v1/jobs/{id}` body, read with the user's key, exactly as the module sent it (counts only: no address, no key).

// bcClaimExplainSQL is a copy of module 1's claim statement for EXPLAIN only (no parameters: a literal limit and now()).
const bcClaimExplainSQL = `EXPLAIN UPDATE verify.work_items SET status = 'in_flight', locked_by = 'j8-diagnostic', locked_at = now()
WHERE id IN (
  SELECT w.id FROM verify.work_items w
  WHERE w.status IN ('ready','waiting_retry') AND w.not_before <= now()
    AND NOT EXISTS (SELECT 1 FROM verify.jobs j WHERE j.id = w.job_id AND j.cancelled_at IS NOT NULL)
  ORDER BY w.domain, w.not_before
  FOR UPDATE OF w SKIP LOCKED
  LIMIT 10
) AND status IN ('ready','waiting_retry')`

// dbTruth reads everything above for the module job ref and returns it as printable lines. Each query is bounded and a failure of one is a line of its own: a diagnostic never fails the stage.
func dbTruth(ctx context.Context, d *db, ref string, withPlan bool) []string {
	qctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var out []string
	add := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }
	fail := func(what string, err error) { add("%s: could not be read: %s", what, clip(d.scrub(err).Error(), 200)) }

	// (1) the job's work items by status
	rs, err := d.c.Query(qctx, `SELECT status, count(*), count(*) FILTER (WHERE locked_by IS NOT NULL) AS locked,
			COALESCE(min(locked_at)::text, '-'), COALESCE(max(locked_at)::text, '-'), COALESCE(min(not_before)::text, '-'), COALESCE(max(not_before)::text, '-'),
			COALESCE(max(attempt), 0), COALESCE(string_agg(DISTINCT locked_by, ',') FILTER (WHERE locked_by IS NOT NULL), '-')
		FROM verify.work_items WHERE job_id = $1::uuid GROUP BY status ORDER BY 1`, ref)
	if err != nil {
		fail("work_items", err)
	} else {
		n := 0
		for rs.Next() {
			var status, lmin, lmax, nmin, nmax, holders string
			var count, locked, attempt int64
			if err := rs.Scan(&status, &count, &locked, &lmin, &lmax, &nmin, &nmax, &attempt, &holders); err != nil {
				fail("work_items", err)
				break
			}
			add("work_items status=%s n=%d locked=%d locked_at=[%s .. %s] not_before=[%s .. %s] max_attempt=%d locked_by=%s", status, count, locked, lmin, lmax, nmin, nmax, attempt, holders)
			n++
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			fail("work_items", err)
		} else if n == 0 {
			add("work_items: module 1 holds no work item for job %s", ref)
		}
	}

	// (2) the job's cancelled_at against now()
	var cancelledAt, now, ago string
	var total, settledCount int64
	if err := d.c.QueryRow(qctx, `SELECT COALESCE(cancelled_at::text, '-'), now()::text, COALESCE(round(extract(epoch FROM (now() - cancelled_at))::numeric, 1)::text, '-'), total_count, settled_count
		FROM verify.jobs WHERE id = $1::uuid`, ref).Scan(&cancelledAt, &now, &ago, &total, &settledCount); err != nil {
		fail("job", err)
	} else {
		add("job cancelled_at=%s now=%s (cancelled %s s ago) total_count=%d settled_count=%d", cancelledAt, now, ago, total, settledCount)
	}

	// (3) the sessions of the database: what is running, waiting or idle in a transaction
	rs, err = d.c.Query(qctx, `SELECT COALESCE(state, '-'), COALESCE(wait_event_type, '-'), COALESCE(wait_event, '-'), count(*),
			COALESCE(max(now() - xact_start)::text, '-'), COALESCE(max(now() - state_change)::text, '-'), COALESCE(regexp_replace(left(min(query), 120), '\s+', ' ', 'g'), '-')
		FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() GROUP BY 1, 2, 3 ORDER BY 4 DESC`)
	if err != nil {
		fail("sessions", err)
	} else {
		for rs.Next() {
			var state, wtype, wevent, oldest, idle, query string
			var count int64
			if err := rs.Scan(&state, &wtype, &wevent, &count, &oldest, &idle, &query); err != nil {
				fail("sessions", err)
				break
			}
			add("sessions state=%s wait=%s/%s n=%d oldest_xact=%s idle_for=%s query=%q", state, wtype, wevent, count, oldest, idle, query)
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			fail("sessions", err)
		}
	}
	var waiting int64
	if err := d.c.QueryRow(qctx, `SELECT count(*) FROM pg_locks WHERE NOT granted`).Scan(&waiting); err != nil {
		fail("locks", err)
	} else {
		add("locks not granted=%d", waiting)
	}
	rs, err = d.c.Query(qctx, `SELECT pid, COALESCE(application_name, ''), COALESCE(state, '-'), COALESCE((now() - xact_start)::text, '-'), COALESCE(wait_event_type, '-') || '/' || COALESCE(wait_event, '-'),
			COALESCE(regexp_replace(left(query, 100), '\s+', ' ', 'g'), '-')
		FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND xact_start < now() - interval '20 seconds' ORDER BY xact_start LIMIT 5`)
	if err != nil {
		fail("old transactions", err)
	} else {
		for rs.Next() {
			var pid int64
			var app, state, age, wait, query string
			if err := rs.Scan(&pid, &app, &state, &age, &wait, &query); err != nil {
				fail("old transactions", err)
				break
			}
			add("transaction older than 20 s: pid=%d app=%q state=%s open_for=%s wait=%s query=%q", pid, app, state, age, wait, query)
		}
		rs.Close()
	}
	rs, err = d.c.Query(qctx, `SELECT pid, pg_blocking_pids(pid)::text, COALESCE(wait_event, '-'), COALESCE(regexp_replace(left(query, 100), '\s+', ' ', 'g'), '-')
		FROM pg_stat_activity WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0 LIMIT 5`)
	if err != nil {
		fail("blocking", err)
	} else {
		for rs.Next() {
			var pid int64
			var by, wait, query string
			if err := rs.Scan(&pid, &by, &wait, &query); err != nil {
				fail("blocking", err)
				break
			}
			add("blocked: pid=%d is blocked by %s (wait %s) query=%q", pid, by, wait, query)
		}
		rs.Close()
	}

	// (4) the job's rows against the work items they point at
	var noItem, otherJob int64
	if err := d.c.QueryRow(qctx, `SELECT count(*) FILTER (WHERE x.work_item_id IS NULL), count(*) FILTER (WHERE w.job_id IS DISTINCT FROM x.job_id)
		FROM verify.job_rows x LEFT JOIN verify.work_items w ON w.id = x.work_item_id WHERE x.job_id = $1::uuid`, ref).Scan(&noItem, &otherJob); err != nil {
		fail("job_rows", err)
	} else {
		add("job_rows with no work item=%d, whose work item is of another job (or missing)=%d", noItem, otherJob)
	}

	// the table's statistics
	var live, dead, modified int64
	var analyzed, autoanalyzed, autovacuumed string
	if err := d.c.QueryRow(qctx, `SELECT n_live_tup, n_dead_tup, COALESCE(last_analyze::text, '-'), COALESCE(last_autoanalyze::text, '-'), COALESCE(last_autovacuum::text, '-'), n_mod_since_analyze
		FROM pg_stat_user_tables WHERE schemaname = 'verify' AND relname = 'work_items'`).Scan(&live, &dead, &analyzed, &autoanalyzed, &autovacuumed, &modified); err != nil {
		fail("table", err)
	} else {
		add("table verify.work_items live=%d dead=%d last_analyze=%s last_autoanalyze=%s last_autovacuum=%s modified_since_analyze=%d", live, dead, analyzed, autoanalyzed, autovacuumed, modified)
	}

	// the claim's plan, once
	if withPlan {
		rs, err = d.c.Query(qctx, bcClaimExplainSQL)
		if err != nil {
			fail("plan", err)
		} else {
			for rs.Next() {
				var line string
				if err := rs.Scan(&line); err != nil {
					fail("plan", err)
					break
				}
				add("plan %s", line)
			}
			rs.Close()
		}
	}
	return out
}

// printDB prints lines of the database's truth, one fact each, with the seconds since the cancel request.
func printDB(t float64, lines []string) {
	for _, l := range lines {
		fact("bigcancel_db", "t", round1(t), "line", l)
	}
}

// rawM1Status prints module 1's own `GET /v1/jobs/{id}` body for the job, read with the user's key, once (the body is counts and words: no address, no key).
func rawM1Status(ctx context.Context, user, ref string) {
	key, err := m1Key(user)
	if err != nil {
		fact("bigcancel_m1_status_raw", "error", clip(err.Error(), 200))
		return
	}
	a, err := call(ctx, httpClient(time.Minute), envOr("JOBS_M1_URL", "http://m1:8080"), http.MethodGet, "/v1/jobs/"+ref, key.Reveal(), nil, nil)
	if err != nil {
		fact("bigcancel_m1_status_raw", "error", clip(err.Error(), 200))
		return
	}
	body := strings.Join(strings.Fields(string(a.Body)), " ")
	fact("bigcancel_m1_status_raw", "http", a.Status, "body", clip(body, 4000))
}
