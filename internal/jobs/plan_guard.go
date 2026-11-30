package jobs

// plan_guard.go: what the engine asks the database about a WHOLE job does not depend on the table statistics (Phase 8, the cancel of a 30,000-row verification job that stayed `cancelling` for more than the
// browser test's two minutes; module 1's ADR-0025, amendment 3, is the same lesson learned three times).
//
// THE HAZARD. A job's list (platform.job_rows) and its results (platform.job_results) are bulk-loaded seconds before the engine counts them, into tables whose statistics were taken when they held a few
// small jobs, and autovacuum looks at a table about a minute after it changed. The role the service runs as owns neither table, so it cannot ANALYZE them, and a fix that waits for statistics is not a fix.
// For a job id the statistics have never seen the planner expects ONE row from each table. Asked for the rows that have no result, `rows ANTI JOIN results`, it then takes a NESTED LOOP and does not probe the
// results by the row's key: both sides share the restriction `job_id = $1`, so the inner side is "the job's results", one row as far as the planner knows, and it is read AGAIN for every one of the job's rows:
// 30,000 rows x 30,000 results is about 4.5 x 10^8 row visits, 40 s on a runner, in the one step (`finish`: Complete, then Finish) that has to end the job. The same statement takes 0.2 s for 100,000 rows
// once the statistics have caught up, which is why the failure came and went with the runner's day and not with the code.
//
// THE RULE. A statement that joins a job's rows to its results must not depend on statistics. Two forms, and which one is used is decided by what the statement has to return:
//
//  1. SHAPE, for a statement that only COUNTS: no join. The rows without a result are `rows EXCEPT results`, two single-table reads of the job (`job_id = $1`) and one set operation over them: a hashed
//     or a sorted pass, every plan the planner can pick is linear in the size of the job, whatever it believes the size is. missingResults and the counts of engineJobFrom (EngineWork, EngineJobByID) are
//     written so. (A row's id is unique in its job and so is a result's item reference, so the difference is the same number as the anti join counted.)
//  2. THE GUARD, for a statement that has to carry the row's own columns (the INSERT of the platform's results for the rows without one, the UPDATE of the module-facing items, the rows PendingRows hands
//     over): `enable_nestloop = off` for that one statement. A hash or a merge join reads each side of the job once; the nested loop is the only join that re-reads one side per row of the other, and it is
//     the only one the guard takes away. It is local to the transaction (set_config with is_local = true), user-settable (no privilege) and never makes a statement fail: it adds a cost, and a plan
//     that needs a nested loop (a lateral join) still runs. It is put on before the statement and taken off after it (guardedExec), or the transaction is read-only and rolled back (readGuarded), so it
//     never reaches a statement the caller runs later in a transaction of its own (an administrator's cancel writes its audit row in the same transaction as the moves below).
//
// WHAT THIS DOES NOT DO. It does not set `enable_nestloop` for EngineWork or EngineJobByID as a whole: their joins to platform.jobs and platform.reserves (one row per job, a primary-key probe each) are
// exactly the nested loops that must stay. Their counts are the shape of form 1 instead.
//
// A TEST READS THE STATEMENTS, not a comment: plan_guard_test.go lists every statement of this package that joins rows to results, and fails for one that is neither written as a set operation nor passed
// through the guard nor listed with its reason; tests/harness/jobs_plan_stats_test.go builds the condition (a job bulk-loaded into tables analysed while they held two small jobs, no analyse since) and
// holds the engine's calls to a deadline, with the old statements replayed as the control.

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The guard and its release (see the header). set_config(..., true) is SET LOCAL; RESET puts the setting back to what the connection was configured with.
const (
	planGuardOnSQL  = `SELECT set_config('enable_nestloop', 'off', true)`
	planGuardOffSQL = `RESET enable_nestloop`
)

// guardedExec runs one write statement of a transaction the caller owns with the guard on and takes the guard off again after it. An error is the statement's own, unwrapped (the caller maps it with
// fail as it does for any Exec): the transaction is then aborted and nothing more runs in it, so the guard is not taken off.
func (s *Store) guardedExec(ctx context.Context, tx pgx.Tx, sql string, args ...any) (pgconn.CommandTag, error) {
	if _, err := tx.Exec(ctx, planGuardOnSQL); err != nil {
		return pgconn.CommandTag{}, err
	}
	tag, err := tx.Exec(ctx, sql, args...)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	if _, err := tx.Exec(ctx, planGuardOffSQL); err != nil {
		return pgconn.CommandTag{}, err
	}
	return tag, nil
}

// readGuarded runs fn in a READ ONLY transaction with the guard on and rolls it back at the end (a read has nothing to commit, and the guard goes with the transaction). fn's own error comes back as
// it is; the database's errors of the transaction's own statements are mapped by fail.
func (s *Store) readGuarded(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return s.fail(err)
	}
	defer func() {
		rb, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = tx.Rollback(rb)
	}()
	if _, err := tx.Exec(ctx, planGuardOnSQL); err != nil {
		return s.fail(err)
	}
	return fn(tx)
}

// PlanProbes are the statements of this package that read all of one job and that are written so that no plan of them is quadratic (form 1 of the header), by name, with the job id as $1 (a uuid). They are
// exported for ONE reader, the plan test of the harness (tests/harness/jobs_plan_stats_test.go): it EXPLAINs the very text the store runs and not a copy of it, so a statement that is later changed back
// into a join is seen there. Nothing else calls this.
func PlanProbes() map[string]string {
	return map[string]string{
		"missing results": missingResultsSQL,
		"engine job":      engineJobByIDSQL,
	}
}
