package adminapi

// ACTING FOR A USER (Phase 7, C6; Docs/phase-7-spec.md, decision 13): cancel, pause and resume a user's job as the administrator. The handlers decode the reason and call the admin store's Acting, which runs
// the job store's own move (the same state machine and refusals as the owner's) with the actor kind `admin` and the administrator's id, and writes the audit row in the same transaction: if the audit
// row cannot be written the job is not moved (503 `audit_unavailable`). The refusals the lifecycle gives (a job that cannot be paused, a resume of a job that is not paused, ...) are 409 `conflict` with
// the closed word of the refusal in `details.reason`; an unknown job is 404 `not_found`.

import (
	"context"
	"errors"
	"net/http"

	"github.com/coldmail-platform/platform/internal/admin"
)

// JobActing is what the cancel, pause and resume handlers call. *admin.Acting satisfies it; the tests of this package give a fake.
type JobActing interface {
	Cancel(ctx context.Context, adminID, jobID, reason string) (admin.JobSummary, error)
	Pause(ctx context.Context, adminID, jobID, reason string) (admin.JobSummary, error)
	Resume(ctx context.Context, adminID, jobID, reason string) (admin.JobSummary, error)
}

var _ JobActing = (*admin.Acting)(nil)

func init() { registerMapper(actingErrors) }

// actingErrors maps a refused move to `conflict` with the word of the refusal (the database's constraint name, or the job store's word): a closed set, never an address.
func actingErrors(err error) (Mapped, bool) {
	var refused *admin.MoveRefusedError
	if errors.As(err, &refused) {
		return Mapped{Code: codeConflict, Details: []any{"reason", refused.Why}}, true
	}
	return Mapped{}, false
}

// jobActing is the acting side of the monitoring slice: the fake the test gave, or an Acting over the store and the job store; ok is false when neither exists (the job store was not wired).
func (a *API) jobActing() (JobActing, bool) {
	if a.deps.JobActing != nil {
		return a.deps.JobActing, true
	}
	if a.deps.JobMover == nil {
		return nil, false
	}
	act, err := admin.NewActing(a.store, a.deps.JobMover)
	if err != nil {
		return nil, false
	}
	return act, true
}

// POST /v1/admin/jobs/{id}/cancel|pause|resume {reason}
func (a *API) actOnJob(w http.ResponseWriter, r *http.Request, p principal, do func(JobActing, *http.Request, string, string, string) (admin.JobSummary, error)) {
	id, ok := a.pathJobID(w, r)
	if !ok {
		return
	}
	act, ok := a.jobActing()
	if !ok {
		a.reply(w, r, codeModuleUnconfig)
		return
	}
	var body reasonBody
	if !a.readJSON(w, r, &body) {
		return
	}
	j, err := do(act, r, p.AdminID, id, body.Reason)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": viewJobSummary(j)})
}

func (a *API) cancelJob(w http.ResponseWriter, r *http.Request, p principal) {
	a.actOnJob(w, r, p, func(act JobActing, r *http.Request, adminID, id, reason string) (admin.JobSummary, error) {
		return act.Cancel(r.Context(), adminID, id, reason)
	})
}

func (a *API) pauseJob(w http.ResponseWriter, r *http.Request, p principal) {
	a.actOnJob(w, r, p, func(act JobActing, r *http.Request, adminID, id, reason string) (admin.JobSummary, error) {
		return act.Pause(r.Context(), adminID, id, reason)
	})
}

func (a *API) resumeJob(w http.ResponseWriter, r *http.Request, p principal) {
	a.actOnJob(w, r, p, func(act JobActing, r *http.Request, adminID, id, reason string) (admin.JobSummary, error) {
		return act.Resume(r.Context(), adminID, id, reason)
	})
}
