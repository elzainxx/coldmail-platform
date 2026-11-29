package adminapi

import (
	"net/http"
	"time"

	"github.com/coldmail-platform/platform/internal/modops"
)

// moduleHealth answers GET /v1/admin/modules/health: a row for each of module 1, 2 and 3 (their anonymous liveness and readiness and, for 2 and 3 with an operator token, their own summary), each asked
// within its own five-second budget and all at once, so one dead module never holds the answer back; and the platform's own loops. It reads; it writes nothing and audits nothing. The row of a module
// that could not be asked says why in one closed word (`error`), never in the module's.
func (a *API) moduleHealth(w http.ResponseWriter, r *http.Request, _ principal) {
	var mods ModuleOps = (*modops.Admin)(nil) // nothing configured: three rows that say so
	if a.deps.Modules != nil {
		mods = a.deps.Modules
	}
	// `break_glass` is the watch of module 3's credential reveal route (alerts.go): additive, so a console that does not know it ignores it
	body := map[string]any{"modules": mods.Health(r.Context()), "loops": nil, "break_glass": a.breakGlassView(true)}
	if a.deps.Loops != nil {
		body["loops"] = a.deps.Loops.Loops(r.Context())
	}
	writeJSON(w, http.StatusOK, body)
}

// stuckJob is the metadata of one stuck job: who owns it, which module, where it is and since when. No recipient, template or message.
type stuckJob struct {
	ID             string     `json:"id"`
	User           stuckOwner `json:"user"`
	Module         string     `json:"module"`
	Status         string     `json:"status"`
	Since          time.Time  `json:"since"`
	LastProgressAt *time.Time `json:"last_progress_at"`
	IdleMinutes    int64      `json:"idle_minutes"`
	IdlePolls      int        `json:"idle_polls"`
	// EngineFlaggedAt is when the job engine itself raised a `stale` event for the job (it uses a limit per module), null when it never did.
	EngineFlaggedAt *time.Time `json:"engine_flagged_at"`
}

type stuckOwner struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

// stuckJobs answers GET /v1/admin/ops/stuck-jobs: the jobs that are being executed (running, cancelling, completing; a paused job is the user's and is never listed) and have made no progress for
// longer than PLATFORM_STUCK_JOB_MINUTES, oldest first. The signal is the engine's own (platform.jobs.last_progress_at, with its fallback to the start and the confirm), measured by the database's
// clock. A listing of metadata, like the other job monitors: it writes no audit row, and the store still checks that the administrator is active inside its own transaction.
func (a *API) stuckJobs(w http.ResponseWriter, r *http.Request, p principal) {
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	after := a.deps.StuckAfter
	if after <= 0 {
		after = DefaultStuckAfter
	}
	jobs, next, err := a.modStore().StuckJobs(r.Context(), p.AdminID, after, cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	items := make([]stuckJob, 0, len(jobs))
	for _, j := range jobs {
		items = append(items, stuckJob{
			ID: j.ID, User: stuckOwner{ID: j.UserID, Email: j.UserEmail}, Module: j.Module, Status: j.Status,
			Since: j.Since.UTC(), LastProgressAt: modTimePtr(modDeref(j.LastProgressAt)), IdleMinutes: j.IdleMinutes, IdlePolls: j.IdlePolls, EngineFlaggedAt: modTimePtr(modDeref(j.EngineFlaggedAt)),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next, "threshold_minutes": int(after / time.Minute)})
}

func modDeref(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
