package jobengine

import (
	"context"
	"time"

	"github.com/coldmail-platform/platform/internal/jobs"
)

// THE PANIC SWITCH AND THE KILL SWITCHES IN THE ENGINE (Phase 8, chunk B1; internal/switches). While the panic or a module's kill switch is engaged ("the module is halted", Deps.Switches), the engine FEEDS
// that module nothing and goes on with everything else:
//
//   - a confirmed or scheduled job of the module is NOT STARTED (starting hands over no row and does not move the job): it stays confirmed or scheduled, its reserve and its slot held. Its START DEADLINE keeps
//     running (it is the database's clock and no switch moves it): a halt that outlasts a job's start delay (PLATFORM_JOB_MAX_START_DELAY_MIN, 30 minutes by default) expires the job, FREE, its reserve released, exactly as
//     for any job the engine could not start in time; the user starts it again. A scheduled job whose time comes during a halt is the same job.
//   - a running job of the module is handed NO FURTHER ROW (running skips submitRest, and submitRest stops between two batches), but it is still OBSERVED, its results RECORDED and SETTLED and charged as always, so
//     whatever the module had already claimed finishes and is reported once. It does not complete while rows are still to be handed over, it is not failed, and it raises no stale event while the switch is engaged
//     (a job waiting on an operator's decision is not stalled).
//   - NEVER HELD BACK: cancelling, completing, expiry, the repair of an ended job's reserve, the pause limit and the content retention. A user's cancel still works during a panic.
//
// A halted job is looked at again within DefaultHaltedPoll (Config.HaltedPoll) rather than after the full backoff, so a released module starts again within seconds. The switches' state is read through
// jobs.Halter, which never errors and answers from its last known state when the database cannot be read (see internal/switches).

// halted says whether the engine's switches halt the module.
func (e *Engine) halted(module string) (bool, string) {
	if e.halt == nil {
		return false, ""
	}
	return e.halt.Halted(module)
}

// haltLogEvery is how seldom the engine says, per job, that it is not feeding a halted module.
const haltLogEvery = time.Minute

// refuseToFeed reports whether the job's module is halted, so the caller hands over no row. It counts the refusal and says so in the log, once a minute per job (op is "start" or "submit").
func (e *Engine) refuseToFeed(ctx context.Context, j jobs.EngineJob, op string) bool {
	halted, by := e.halted(j.Module)
	if !halted {
		return false
	}
	e.haltedSteps.Add(1)
	key := "halt:" + j.ID
	e.mu.Lock()
	last, seen := e.flagged[key]
	due := !seen || e.now().Sub(last) >= haltLogEvery
	if due {
		e.flagged[key] = e.now()
	}
	e.mu.Unlock()
	if due {
		e.log.InfoContext(ctx, "the module is halted by a switch: no row is handed over and the job waits (what the module holds is still observed and recorded)", "job", j.ID, "module", j.Module, "status", j.Status, "switch", by, "step", op)
	}
	return true
}

// haltedBackoff is the wait of a job that is waiting only because its module is halted: the backoff's, but never longer than HaltedPoll. A switched-off backoff (0, 0) stays off.
func (c Config) haltedBackoff(base, ceiling time.Duration) (time.Duration, time.Duration) {
	if ceiling <= 0 || c.HaltedPoll <= 0 {
		return base, ceiling
	}
	ceiling = min(ceiling, c.HaltedPoll)
	return min(base, ceiling), ceiling
}
