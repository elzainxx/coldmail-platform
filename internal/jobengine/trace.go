package jobengine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/coldmail-platform/platform/internal/jobs"
)

// WHERE THE TIME OF A STEP WENT (Phase 8, chunk A1). A cancel of a job of 100,000 rows once stayed `cancelling` for a quarter of an hour with nothing recorded, and nothing the engine logged said whether the
// time was in the module's cancel route, in the walk of its results listing, or in the recording of the pages. So every step carries a small trace (in its context): the calls that are the usual cost of a step
// (the module's submit, its cancel, the observe walk with its pages split into the module's part and the store's, the listing's slowest page, the completion) each add one line to it, and a step that took
// longer than Config.SlowStep (five seconds by default) logs the whole trace once, at info, with the job's id and module. Nothing here decides anything: it is a record, never a branch, and it holds no
// address, no key and no module text beyond the one word an error already is in the log lines of the engine.

// DefaultSlowStep is how long a job's step may take before the engine says so at info level (Config.SlowStep).
const DefaultSlowStep = 5 * time.Second

type tracePhase struct {
	name string
	took time.Duration
	note string
}

// stepTrace is the record of one step. It is used by the goroutine that runs the step (the engine's steps do not fan out), and still takes a lock: the module adapters may add a line from a helper goroutine.
type stepTrace struct {
	mu     sync.Mutex
	phases []tracePhase
	ended  bool // the step ended the job (completed and finished it): a cancel that ended in this step is not a slow cancel that is still going on
}

type traceKey struct{}

func withTrace(ctx context.Context, t *stepTrace) context.Context {
	return context.WithValue(ctx, traceKey{}, t)
}

// traceOf is the trace of the step this context belongs to, or nil (a call made outside a step, as the unit tests of the modules do): every method of a nil trace does nothing.
func traceOf(ctx context.Context) *stepTrace {
	t, _ := ctx.Value(traceKey{}).(*stepTrace)
	return t
}

func (t *stepTrace) add(name string, took time.Duration, note string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.phases = append(t.phases, tracePhase{name: name, took: took, note: note})
}

func (t *stepTrace) markEnded() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ended = true
}

func (t *stepTrace) endedJob() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ended
}

// String is the trace as one line: `cancel 14.9s (timeout) | observe 41.2s (pages 100, items 100000 ...)`, in the order the phases ran.
func (t *stepTrace) String() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	parts := make([]string, 0, len(t.phases))
	for _, p := range t.phases {
		s := fmt.Sprintf("%s %s", p.name, p.took.Round(time.Millisecond))
		if p.note != "" {
			s += " (" + p.note + ")"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " | ")
}

// phaseSince adds a line for a phase that began at `from` by the engine's clock.
func (e *Engine) phaseSince(ctx context.Context, name string, from time.Time, note string) {
	traceOf(ctx).add(name, e.now().Sub(from), note)
}

// stepName is the word the slow-step line gives a step: the step the job's status asks for.
func stepName(j jobs.EngineJob) string {
	switch j.Status {
	case jobs.StatusConfirmed, jobs.StatusScheduled:
		return "starting"
	case jobs.StatusRunning:
		return "running"
	case jobs.StatusPaused:
		return "paused"
	case jobs.StatusCancelling:
		return "cancelling"
	case jobs.StatusCompleting:
		return "completing"
	}
	if jobs.IsTerminal(j.Status) {
		return "repair"
	}
	return "unknown"
}

// errWord is what a phase says of the error it ended with: one short word, never the module's text (the engine's own account line carries the reason, scrubbed, once per step).
func errWord(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return cutReasonAt(err.Error(), 120)
}

// outcomeWord is how a phase says it ended: `ok`, or `failed: ` and the error's word.
func outcomeWord(err error) string {
	if err == nil {
		return "ok"
	}
	return "failed: " + errWord(err)
}

func cutReasonAt(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// logSlowStep writes the one info line of a step that took longer than the limit.
func (e *Engine) logSlowStep(ctx context.Context, j jobs.EngineJob, took time.Duration, progressed bool, err error, tr *stepTrace) {
	attrs := []any{"job", j.ID, "module", j.Module, "step", stepName(j), "status", j.Status, "duration_ms", took.Milliseconds(), "limit_ms", e.cfg.SlowStep.Milliseconds(),
		"progressed", progressed, "phases", tr.String()}
	if err != nil {
		attrs = append(attrs, "why", cutReasonAt(err.Error(), 200))
	}
	e.log.InfoContext(ctx, "a job step took longer than the slow-step limit", attrs...)
}
