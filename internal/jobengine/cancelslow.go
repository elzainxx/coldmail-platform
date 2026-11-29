package jobengine

import (
	"context"
	"fmt"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/jobs"
)

// A CANCEL HAS A TARGET (Phase 8, chunk A1; PLATFORM_CANCEL_TARGET_SECONDS, Config.CancelTarget, one minute by default). A user who cancels a job expects it to end: a job of 100,000 rows once stayed
// `cancelling` for a quarter of an hour, the user could do nothing and the owner was told nothing. The engine cannot make a module quicker, and it never ends a cancelling job itself (the rows the module
// settled or cancelled are what the platform records and charges, and an invented end would charge or release wrongly), so what it owes is that SLOW IS SEEN: a job that has been `cancelling` for longer than
// the target gets one `flag` job event (detail kind `cancel_slow`) and one alert (alerts.KindJobCancelSlow), and both again at most once per target for as long as it stays cancelling.
//
// WHY A `flag` AND NOT THE `stale` EVENT. Store.AlertStale is the staleness alarm: its event says "the job made no progress for longer than its module's staleness limit" (a cancel that is slow while it makes
// progress would carry a false reason) and it shares the column stale_alerted_at with the real staleness alarm (a cancel-slow event would hold back the real one for a whole staleness interval). A `flag`
// event is the engine saying "something is not right and nothing was invented" with a reason of its own.
//
// THE CLOCK. How long the job has been cancelling is the DATABASE's: the job's cancel_requested_at (set by the lifecycle's guard at the move into cancelling, whoever made it: the user, the pause limit) against
// the database's `now` read with the work (EngineJob.DBNow), plus what the current step has taken since (measured on the engine's own clock, both ends of that difference being its own). "Once per
// target" is the engine's own clock, in memory, like every other flag of the engine: a restart or a new leader may repeat the event once, and the notifier deduplicates by key.

// DefaultCancelTarget is how long a job may stay cancelling before the engine calls it slow (Config.CancelTarget; the dial PLATFORM_CANCEL_TARGET_SECONDS defaults to the same number, pinned equal by a test).
const DefaultCancelTarget = 60 * time.Second

// cancelBackoffShare: a cancelling job is looked at again at least every CancelTarget/cancelBackoffShare, whatever the general backoff says. The general backoff (up to PLATFORM_JOB_BACKOFF_CAP_SEC, 60 s)
// is for a module that is down or full; a cancelling job whose step made no progress (a cancel the module did not answer in time, a listing page that failed) would otherwise wait out a minute after
// two or three such steps, which is the whole target.
const cancelBackoffShare = 6

// backoffFor is Config.backoff for a job in the given status: the same, except that a cancelling job is never put off for longer than a sixth of the cancel target.
func (c Config) backoffFor(module, status string) (base, ceiling time.Duration) {
	base, ceiling = c.backoff(module)
	if status == jobs.StatusCancelling && c.BackoffCap >= 0 {
		if limit := c.CancelTarget / cancelBackoffShare; limit < ceiling {
			ceiling = limit
			base = min(base, ceiling)
		}
	}
	return base, ceiling
}

// checkCancelSlow raises the cancel-slow event and alert for a job that is still cancelling and has been for longer than the target. spent is how long the step that has just ended took on the engine's clock
// (the work was read before it began). It does nothing for a job with no recorded cancel request, and nothing while the job is inside its target. A failed write is logged and tried again at the next look
// (the alert goes out only after the event was written, so the two stay once per interval together).
func (e *Engine) checkCancelSlow(ctx context.Context, j jobs.EngineJob, spent time.Duration) {
	if j.CancelRequestedAt == nil || ctx.Err() != nil {
		return
	}
	var elapsed time.Duration
	if j.DBNow.IsZero() {
		elapsed = e.now().Sub(*j.CancelRequestedAt)
	} else {
		elapsed = j.DBNow.Sub(*j.CancelRequestedAt) + spent
	}
	target := e.cfg.CancelTarget
	if elapsed < target {
		return
	}
	key := "cancel_slow:" + j.ID
	e.mu.Lock()
	last, seen := e.flagged[key]
	due := !seen || e.now().Sub(last) >= target
	if due {
		e.flagged[key] = e.now()
	}
	e.mu.Unlock()
	if !due {
		return
	}
	seconds, targetSeconds := int64(elapsed/time.Second), int64(target/time.Second)
	if err := e.st.Flag(ctx, j.ID, map[string]any{
		"kind":               "cancel_slow",
		"reason":             fmt.Sprintf("cancel_slow: the job has been cancelling for %d seconds, longer than the target of %d seconds; it stays as it is and nothing is invented: the module's own answer is what ends it", seconds, targetSeconds),
		"module":             j.Module,
		"status":             j.Status,
		"cancelling_seconds": seconds,
		"target_seconds":     targetSeconds,
		"pending":            j.Pending, "submitted": j.Submitted, "results": j.PendingResults, "unresolved": j.Unresolved(),
	}); err != nil {
		e.mu.Lock()
		delete(e.flagged, key) // not written: the next look tries again
		e.mu.Unlock()
		e.log.WarnContext(ctx, "the engine could not write its cancel-slow flag", "job", j.ID, "why", err.Error())
		return
	}
	e.log.WarnContext(ctx, "a job has been cancelling for longer than the cancel target", "job", j.ID, "module", j.Module, "cancelling_seconds", seconds, "target_seconds", targetSeconds,
		"unresolved", j.Unresolved(), "results", j.PendingResults)
	e.alerts.Notify(ctx, alerts.Alert{
		Key:      "job_cancel_slow:" + j.ID,
		Kind:     alerts.KindJobCancelSlow,
		Severity: alerts.Warning,
		Summary:  fmt.Sprintf("a %s job has been cancelling for %d seconds, longer than the target of %d seconds", j.Module, seconds, targetSeconds),
		Detail:   map[string]any{"job": j.ID, "module": j.Module, "cancelling_seconds": seconds, "target_seconds": targetSeconds},
	})
}
