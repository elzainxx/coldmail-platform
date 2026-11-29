package app

import (
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// THE SIZE OF THE DATABASE POOL (Phase 8, chunk E1). The driver's own default is the larger of 4 and the number of CPUs, which is 4 on a small host. The job engine used to need little of it: it ran one step at a
// time. With PLATFORM_JOB_STEP_CONCURRENCY steps at once (4 by default) and a cancel lane of two, each step holding a connection while it works, a pool of 4 would be spent by the leader's own session and the pass,
// and every step (and the API) would queue for what is left: the cancel lane would be a lane in name only.
//
// WHAT THE PROCESS NEEDS, READ FROM THE CODE (Docs/runbook.md section 12 has the same arithmetic):
//
//	1                     the leader's session: one connection taken once and kept for as long as the instance leads (internal/entitlements, leader.go)
//	1                     the engine's pass: the read of the work and the housekeeping, one statement at a time on one goroutine
//	N                     the general steps (PLATFORM_JOB_STEP_CONCURRENCY): each store call of a step is ONE statement or ONE transaction on ONE connection, and no step takes a second connection while it
//	                      holds one (every statement of a transaction runs on the transaction), so a step needs one at a time and the pool can never deadlock on itself
//	2                     the cancel lane (jobengine cancelLaneSlots)
//	3                     the other loops of the leader (the entitlement expiry and reconcile, the switch reconcile, the watch), a statement at a time
//	5                     the HTTP API: the requests in flight at once that reach the database
//
// So the pool wants N + 12, and never fewer than 16. A connection string that names no size (`pool_max_conns`) gets that; one that names a size is the operator's word (the database server's own limit may be
// the tighter one) and is only warned about when it is below the number the engine wants: the steps then wait for a connection, and their step timeout still bounds them.
const (
	poolMinConns = 16
	poolOverhead = 12 // everything that is not a general step: the numbers above, 1 + 1 + 2 + 3 + 5
)

// poolConnsWanted is the pool the process asks for when the connection string says nothing about it.
func poolConnsWanted(stepConcurrency int) int32 {
	return int32(max(poolMinConns, stepConcurrency+poolOverhead))
}

// poolSizing says what sizePool did.
type poolSizing struct {
	Max      int32 // the pool's size
	Wanted   int32 // what the job engine wants (poolConnsWanted)
	Explicit bool  // the connection string named a size (pool_max_conns): it was left as it says
}

// Short is true when the operator named a size that is below what the engine wants.
func (s poolSizing) Short() bool { return s.Explicit && s.Max < s.Wanted }

// sizePool sets the pool's size when the connection string did not. It is the driver's default or poolConnsWanted, whichever is larger; a size the string names is never changed. The string is only searched for
// the parameter's name (the driver deletes the parameter from what it keeps, so the parsed config cannot say whether it was there), never logged.
func sizePool(pc *pgxpool.Config, dsn string, stepConcurrency int) poolSizing {
	s := poolSizing{Wanted: poolConnsWanted(stepConcurrency), Explicit: strings.Contains(dsn, "pool_max_conns")}
	if !s.Explicit {
		pc.MaxConns = max(pc.MaxConns, s.Wanted)
	}
	s.Max = pc.MaxConns
	return s
}

// logPool says how big the pool is and, when the operator's own size is too small for the engine, so.
func logPool(log *slog.Logger, s poolSizing, stepConcurrency int) {
	if s.Short() {
		log.Warn("the database pool named by pool_max_conns in PLATFORM_DATABASE_URL is smaller than the job engine wants: steps will wait for a connection; raise it or lower PLATFORM_JOB_STEP_CONCURRENCY",
			"pool_max_conns", s.Max, "wanted", s.Wanted, "step_concurrency", stepConcurrency)
		return
	}
	log.Info("database pool", "max_conns", s.Max, "wanted_by_engine", s.Wanted, "set_by_operator", s.Explicit)
}
