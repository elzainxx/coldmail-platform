package adminapi

// JOB MONITORING (Phase 7, C6): every user's jobs, live, and one job's metadata and history. The handlers are thin (decode, call the store, encode): every rule, the admin check, the bounds of a count and the
// keyset of a page are the store's (internal/admin/monitor.go). A job's metadata is not content and is not audited as a view; what IS content (the addresses of a job's rows, its template, a rendered message) is
// content.go's, and every one of those routes is audited by the store before it reads anything. The shapes are the contract of Docs/phase-7-spec.md and Docs/admin-api.md.

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// JobViews is what the handlers of the job monitoring and of the three content views call. *admin.Store satisfies it; the tests of this package give a fake, so that the HTTP layer (validation, the shapes, the
// mapping of errors, what a refusal leaves out of the body) is proved without a database, and tests/harness proves the database half against the real store.
type JobViews interface {
	ListJobs(ctx context.Context, adminID string, f admin.JobFilter, cursor string, limit int) ([]admin.JobSummary, string, error)
	GetJob(ctx context.Context, adminID, jobID string) (admin.JobDetail, error)
	JobItems(ctx context.Context, adminID, jobID, cursor string, limit int) (admin.ItemsPage, error)
	JobContent(ctx context.Context, adminID, jobID string) (admin.JobContentView, error)
	JobMessage(ctx context.Context, adminID, jobID string, ordinal int) (admin.MessageView, error)
}

var _ JobViews = (*admin.Store)(nil)

// jobViews is the store of the monitoring handlers.
func (a *API) jobViews() JobViews {
	if a.deps.JobViews != nil {
		return a.deps.JobViews
	}
	return a.store
}

var jobIDShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// pathJobID reads {id}. Anything that is not a uuid is a 404, as an id nobody has is: a bad id is never a database error and the answer says nothing about what ids look like.
func (a *API) pathJobID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := strings.ToLower(r.PathValue("id"))
	if !jobIDShape.MatchString(id) {
		a.reply(w, r, codeNotFound)
		return "", false
	}
	return id, true
}

// jobQueryParams refuses a query string that names anything but the given parameters: a typo (`?stauts=running`) must not read as "no filter".
func (a *API) jobQueryParams(w http.ResponseWriter, r *http.Request, names ...string) bool {
	allowed := map[string]bool{}
	for _, n := range names {
		allowed[n] = true
	}
	for k := range r.URL.Query() {
		if !allowed[k] {
			a.reply(w, r, codeValidationFailed, "field", "query", "why", "unknown_parameter")
			return false
		}
	}
	return true
}

type jobUserView struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

// jobCountsView is `counts`: what the job holds (rows, units: the frozen preview) and how far it is (results, bounded: results_capped says the number stopped at the cap). by_state and charged are the
// detail's only.
type jobCountsView struct {
	Rows          int64             `json:"rows"`
	Units         int64             `json:"units"`
	Results       int64             `json:"results"`
	ResultsCapped bool              `json:"results_capped"`
	ByState       *map[string]int64 `json:"by_state,omitempty"` // a pointer: a job with no result yet answers {} (omitempty would drop an empty map)
	Charged       *int64            `json:"charged,omitempty"`
}

// jobView is a job as the monitoring shows it: the spec's {id, user:{id,email}, module, kind, status, created_at, updated_at, counts} and the dates a monitor needs to see a job that is stuck.
type jobView struct {
	ID                string        `json:"id"`
	User              jobUserView   `json:"user"`
	Module            string        `json:"module"`
	Kind              string        `json:"kind"`
	Status            string        `json:"status"`
	PausedFrom        *string       `json:"paused_from"`
	ScheduledStart    *time.Time    `json:"scheduled_start"`
	ConfirmedAt       *time.Time    `json:"confirmed_at"`
	StartedAt         *time.Time    `json:"started_at"`
	FinishedAt        *time.Time    `json:"finished_at"`
	CancelRequestedAt *time.Time    `json:"cancel_requested_at"`
	ContentClearedAt  *time.Time    `json:"content_cleared_at"`
	CreatedAt         time.Time     `json:"created_at"`
	UpdatedAt         time.Time     `json:"updated_at"`
	Counts            jobCountsView `json:"counts"`
}

func viewJobSummary(j admin.JobSummary) jobView {
	v := jobView{
		ID: j.ID, User: jobUserView{ID: j.UserID, Email: j.UserEmail}, Module: j.Module, Kind: j.Kind, Status: j.Status,
		ScheduledStart: j.ScheduledStart, ConfirmedAt: j.ConfirmedAt, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt, CancelRequestedAt: j.CancelRequestedAt, ContentClearedAt: j.ContentClearedAt,
		CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt,
		Counts: jobCountsView{Rows: j.Counts.Rows, Units: j.Counts.Units, Results: j.Counts.Results, ResultsCapped: j.Counts.ResultsCapped},
	}
	if j.PausedFrom != "" {
		v.PausedFrom = &j.PausedFrom
	}
	if j.Counts.ByState != nil {
		by := j.Counts.ByState
		v.Counts.ByState = &by
		charged := j.Counts.Charged
		v.Counts.Charged = &charged
	}
	return v
}

type jobEventView struct {
	ID          int64             `json:"id"`
	Kind        string            `json:"kind"`
	FromStatus  *string           `json:"from_status"`
	ToStatus    *string           `json:"to_status"`
	ActorKind   string            `json:"actor_kind"`
	ActingAdmin *admin.NamedAdmin `json:"acting_admin"`
	Reason      string            `json:"reason"`
	CreatedAt   time.Time         `json:"created_at"`
}

func jobStrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func viewJobEvents(in []admin.JobEvent) []jobEventView {
	out := make([]jobEventView, 0, len(in))
	for _, e := range in {
		v := jobEventView{ID: e.ID, Kind: e.Kind, FromStatus: jobStrOrNil(e.FromStatus), ToStatus: jobStrOrNil(e.ToStatus), ActorKind: e.ActorKind, Reason: e.Reason, CreatedAt: e.CreatedAt}
		if e.ActingAdminID != "" {
			v.ActingAdmin = &admin.NamedAdmin{ID: e.ActingAdminID, DisplayName: e.ActingAdminName}
		}
		out = append(out, v)
	}
	return out
}

// GET /v1/admin/jobs?user_id=&module=&status=&q=&cursor=&limit=
func (a *API) listJobs(w http.ResponseWriter, r *http.Request, p principal) {
	if !a.jobQueryParams(w, r, "user_id", "module", "status", "q", "cursor", "limit") {
		return
	}
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	jobs, next, err := a.jobViews().ListJobs(r.Context(), p.AdminID, admin.JobFilter{UserID: strings.ToLower(q.Get("user_id")), Q: q.Get("q"), Module: q.Get("module"), Status: q.Get("status")}, cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	views := make([]jobView, 0, len(jobs))
	for _, j := range jobs {
		views = append(views, viewJobSummary(j))
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": views, "next_cursor": next})
}

// GET /v1/admin/jobs/{id}
func (a *API) getJob(w http.ResponseWriter, r *http.Request, p principal) {
	if !a.jobQueryParams(w, r) {
		return
	}
	id, ok := a.pathJobID(w, r)
	if !ok {
		return
	}
	d, err := a.jobViews().GetJob(r.Context(), p.AdminID, id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": viewJobSummary(d.JobSummary), "events": viewJobEvents(d.Events), "events_truncated": d.EventsTruncated})
}
