package jobengine

import (
	"context"
	"sync"

	"github.com/coldmail-platform/platform/internal/jobs"
)

// THE CONCURRENT ENGINE (Phase 8, chunk E1). The first `load` run showed what one step at a time costs: a step may take as long as Config.StepTimeout (a send job's `running` step submits batch after batch; a
// verification job of 100,000 rows records 100,000 results in about 45 seconds), so every other job waited for every step in front of it in the same pass: a verification job took 338 seconds from its confirm to
// running, and the user's cancel of a running job took 220 seconds to end although the module answered it in 1.4 seconds. One customer's big job must not stop everybody else's, and a cancel must not queue behind
// other jobs' work.
//
// WHAT CONFIG.STEPCONCURRENCY CHANGES (1, or zero, changes NOTHING: the engine is then exactly the one this file extends, one step at a time, no lane, every existing test and fake of a module keeps its order).
//
//   - UP TO N STEPS AT ONCE, EACH OF A DIFFERENT JOB. A job is never stepped twice at once, whatever starts it: the ids of the jobs whose step is running are a set under Engine.mu (claim and finished), and a pass that
//     finds a job due whose step is still running skips it (counted: Stats.Skipped) and reads it again at the next pass. A step releases its slot and its mark in a defer, so a panic, a timeout or a failure frees both.
//   - A CANCEL LANE. The steps of `cancelling` jobs run in a pool of their own (cancelLaneSlots, beside the N general slots) and are started FIRST in every pass (cancelFirst: a stable partition of the work), so a
//     cancel never waits for a free general slot, and a pass that must wait for a general slot has already started every cancel by then.
//   - RUN IS CONTINUOUS. A pass reads the work, starts a step for every due job that is not already running and has a free slot (a job without one is simply not started: the next pass reads it again), and does NOT
//     wait for the steps; the housekeeping (sweep.go) runs at the end of every pass as before. Run waits for the steps it started when its context ends, so no step goroutine outlives it.
//   - TICK IS SYNCHRONOUS. The tests and the harness call it and count on it: it runs the due jobs on the pool, BLOCKING for a free slot (every due job gets its step in the pass, as it did when they ran in turn), and
//     returns when every step it started has ended.
//
// WHY A READING OF THE WORK CAN BE OLDER THAN A JOB. The work is read at the start of a pass; in a continuous engine a job's step can END after that reading and before the pass reaches the job. The reading
// then holds the job as it was BEFORE that step (its counts, its status): stepping it again on that would redo what the step just did (a 100,000-row listing walked again for results already recorded). So the
// pass notes stepSeq before it reads, every step that ends takes the next number and writes it to endedAt for its job, and a job whose last step ended after the number the pass noted is skipped (and counted) for
// this pass: the next pass reads it fresh. Nothing stale is acted on, and nothing is lost: a skipped job is still due.
//
// WHAT A STEP SHARES, AND WHAT KEEPS IT SAFE (each read once more for this change). Everything the engine remembers about jobs (lastObs, flagged, refusals, holds, the in-flight set, endedAt) is under Engine.mu, and
// so is prune; the walk memory and the sweep state have a mutex of their own; the counters are atomic; the step trace is one per step and takes its own lock; the Registry's `provisioned` and `pauseCapable` are
// sync.Maps. The module adapters hold no per-call state (one http client per factory, one Module per call of Registry.For). The store: every method is its own transaction, takes the (user, module) money lock FIRST
// and the job's row second, so two jobs of the same user and module take turns and no cycle exists (internal/jobs engineTx); jobs of different users or modules share no row a step locks.

// claim marks the job's step as running. It is false when a step of the job is already running, or (a concurrent engine) when the job's last step ended after the pass noted readSeq: the pass's reading of the job
// is older than that step and must not be acted on. Every true is paired with one finished.
func (e *Engine) claim(id string, readSeq uint64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, busy := e.inflight[id]; busy || e.endedAt[id] > readSeq {
		return false
	}
	e.inflight[id] = struct{}{}
	return true
}

// finished ends what claim began, after the step's last write to the store (notePoll is inside the step), and, for a concurrent engine, takes the next step number for the job.
func (e *Engine) finished(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.inflight, id)
	if e.general != nil {
		e.endedAt[id] = e.stepSeq.Add(1)
	}
}

// stepsRunning is how many steps are running now (for the tests).
func (e *Engine) stepsRunning() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.inflight)
}

// runClaimed is the sequential engine's step: claim, run, finish, on the caller's goroutine. A job whose step is somehow already running (two goroutines ticking one engine, which is not supported) is skipped.
func (e *Engine) runClaimed(ctx context.Context, j jobs.EngineJob) {
	if !e.claim(j.ID, 0) {
		e.skipped.Add(1)
		return
	}
	defer e.finished(j.ID)
	e.safely(ctx, j)
}

// passConcurrent is one pass of a concurrent engine: the gate, the work, the steps, the housekeeping. wait is Tick's: block for a free slot for every job and return only when the steps have ended; without it
// (Run's) a job with no free slot is left for the next pass and the steps are not waited for. The steps started are counted in steps, which the caller waits on at the end of its life (Run) or at once (Tick).
func (e *Engine) passConcurrent(ctx context.Context, steps *sync.WaitGroup, wait bool) {
	e.lastTick.Store(e.now().UnixNano())
	if !e.leads(ctx) {
		e.standby.Add(1)
		return
	}
	e.ticks.Add(1)
	readSeq := e.stepSeq.Load() // BEFORE the read: a step that ends after this makes the reading older than its job
	work, err := e.st.EngineWork(ctx, e.cfg.WorkLimit)
	if err != nil {
		e.account(ctx, "", "", err)
		return
	}
	e.prune(work)
	e.forgetEnded(readSeq)
	e.startSteps(ctx, cancelFirst(work), readSeq, steps, wait)
	if wait {
		steps.Wait()
	}
	e.sweep(ctx) // after the jobs were started (Tick: after they ended), never before: the pause limit and the content retention (sweep.go)
}

// forgetEnded drops the step numbers no pass can still be misled by: a job whose last step ended before the number noted by this pass (and so before this pass's reading) is not older than its job.
func (e *Engine) forgetEnded(readSeq uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, seq := range e.endedAt {
		if seq <= readSeq {
			delete(e.endedAt, id)
		}
	}
}

// startSteps starts the step of every job of the work, in the order given. A context that ends stops the loop.
func (e *Engine) startSteps(ctx context.Context, work []jobs.EngineJob, readSeq uint64, steps *sync.WaitGroup, wait bool) {
	for _, j := range work {
		if ctx.Err() != nil {
			return
		}
		e.startStep(ctx, j, readSeq, steps, wait)
	}
}

// startStep starts one job's step on a goroutine of its own and says whether it did. The job takes a slot of the cancel lane when it is cancelling and a general slot otherwise; with wait the call blocks for the
// slot (and gives up when ctx ends), without it a job with no free slot is not started and nothing is counted (it is still due at the next pass).
func (e *Engine) startStep(ctx context.Context, j jobs.EngineJob, readSeq uint64, steps *sync.WaitGroup, wait bool) bool {
	slots := e.general
	if j.Status == jobs.StatusCancelling {
		slots = e.lane
	}
	if !e.claim(j.ID, readSeq) {
		e.skipped.Add(1)
		return false
	}
	if wait {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			e.abandon(j.ID)
			return false
		}
	} else {
		select {
		case slots <- struct{}{}:
		default:
			e.abandon(j.ID)
			return false
		}
	}
	steps.Add(1)
	go func() {
		defer steps.Done()
		defer func() { <-slots }() // the slot is free again only after the mark is gone (the defers run last to first)
		defer e.finished(j.ID)
		e.safely(ctx, j) // recovers a panic, bounds the step by StepTimeout, tells the store what came of it
	}()
	return true
}

// abandon takes back a claim whose step was never started (no free slot, or the pass was cut off): the job's last step did not end now, so nothing is written to endedAt.
func (e *Engine) abandon(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.inflight, id)
}

// cancelFirst is the work with the cancelling jobs in front: a stable partition, the cancelling jobs and the others each in the order the store gave them (the one that has been due longest first). A pass
// that must block for a general slot has by then already started every cancel.
func cancelFirst(work []jobs.EngineJob) []jobs.EngineJob {
	out := make([]jobs.EngineJob, 0, len(work))
	for _, j := range work {
		if j.Status == jobs.StatusCancelling {
			out = append(out, j)
		}
	}
	for _, j := range work {
		if j.Status != jobs.StatusCancelling {
			out = append(out, j)
		}
	}
	return out
}
