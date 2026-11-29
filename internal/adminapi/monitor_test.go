package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
)

// The HTTP layer of the job monitoring, the three content views and acting for a user, proved without a database against fakes of the two interfaces the handlers call (JobViews, JobActing). The
// database half (the audit row written first, the move and its release of credits, the paging, the counts) is proved by tests/harness against the real stores. Every name here starts with `jm` so that
// it cannot clash with the helpers of the other slices' tests.

const (
	jmJob    = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	jmOwner  = "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"
	jmSecret = "SECRET-TEMPLATE-TEXT-ada@leak.example"
)

// jmViews is a JobViews whose every method is a function the test sets, and which remembers what it was asked.
type jmViews struct {
	mu      sync.Mutex
	calls   []string
	list    func(f admin.JobFilter, cursor string, limit int) ([]admin.JobSummary, string, error)
	get     func(id string) (admin.JobDetail, error)
	items   func(id, cursor string, limit int) (admin.ItemsPage, error)
	content func(id string) (admin.JobContentView, error)
	message func(id string, ordinal int) (admin.MessageView, error)
}

func (v *jmViews) note(s string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls = append(v.calls, s)
}

func (v *jmViews) called() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.calls...)
}

func (v *jmViews) ListJobs(_ context.Context, adminID string, f admin.JobFilter, cursor string, limit int) ([]admin.JobSummary, string, error) {
	v.note("list " + adminID)
	return v.list(f, cursor, limit)
}
func (v *jmViews) GetJob(_ context.Context, _, id string) (admin.JobDetail, error) {
	v.note("get " + id)
	return v.get(id)
}
func (v *jmViews) JobItems(_ context.Context, _, id, cursor string, limit int) (admin.ItemsPage, error) {
	v.note("items " + id)
	return v.items(id, cursor, limit)
}
func (v *jmViews) JobContent(_ context.Context, _, id string) (admin.JobContentView, error) {
	v.note("content " + id)
	return v.content(id)
}
func (v *jmViews) JobMessage(_ context.Context, _, id string, ordinal int) (admin.MessageView, error) {
	v.note("message " + id)
	return v.message(id, ordinal)
}

// jmActing is a JobActing that records what it was asked.
type jmActing struct {
	mu    sync.Mutex
	calls []string
	do    func(op, adminID, jobID, reason string) (admin.JobSummary, error)
}

func (a *jmActing) run(op, adminID, jobID, reason string) (admin.JobSummary, error) {
	a.mu.Lock()
	a.calls = append(a.calls, op+" "+jobID+" "+reason)
	a.mu.Unlock()
	return a.do(op, adminID, jobID, reason)
}
func (a *jmActing) Cancel(_ context.Context, adminID, jobID, reason string) (admin.JobSummary, error) {
	return a.run("cancel", adminID, jobID, reason)
}
func (a *jmActing) Pause(_ context.Context, adminID, jobID, reason string) (admin.JobSummary, error) {
	return a.run("pause", adminID, jobID, reason)
}
func (a *jmActing) Resume(_ context.Context, adminID, jobID, reason string) (admin.JobSummary, error) {
	return a.run("resume", adminID, jobID, reason)
}

type jmRig struct {
	t     *testing.T
	m     *authtest.Minter
	mux   *http.ServeMux
	views *jmViews
}

// newJMRig mounts the API over the fakes and the given extra dependencies (a retention, a job mover).
func newJMRig(t *testing.T, mod func(*Deps)) *jmRig {
	t.Helper()
	m := authtest.NewHS256(t)
	r := &jmRig{t: t, m: m, views: &jmViews{}}
	d := Deps{Verifier: m.Verifier(t), Resolver: fakeResolver{}, Admins: &fakeAdmins{}, Store: &admin.Store{}, JobViews: r.views}
	if mod != nil {
		mod(&d)
	}
	a, err := New(d)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r.mux = http.NewServeMux()
	a.Mount(r.mux)
	return r
}

func (r *jmRig) adminToken() string {
	return r.m.Mint(r.m.Good(adminLogin).With("aal", "aal2", "session_id", liveSession))
}

func (r *jmRig) do(method, path, body string) *httptest.ResponseRecorder {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+r.adminToken())
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

func jmBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("the body is not a JSON object: %q", rec.Body.String())
	}
	return m
}

func jmSummary(status string) admin.JobSummary {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	return admin.JobSummary{
		ID: jmJob, UserID: jmOwner, UserEmail: "owner@example.test", Module: "m2", Kind: "send", Status: status,
		CreatedAt: now, UpdatedAt: now.Add(time.Minute),
		Counts: admin.JobCounts{Rows: 5, Units: 4, Results: 2},
	}
}

func jmRefused(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) map[string]any {
	t.Helper()
	if rec.Code != status || code == "" {
		t.Fatalf("status %d (want %d): %s", rec.Code, status, rec.Body.String())
	}
	m := jmBody(t, rec)
	e, _ := m["error"].(map[string]any)
	if e == nil || e["code"] != code || len(m) != 1 {
		t.Fatalf("want the envelope %q, got %s", code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("a refusal without Cache-Control: no-store")
	}
	d, _ := e["details"].(map[string]any)
	return d
}

func TestJobsList_PassesTheFilterAndThePageAndAnswersTheSpecShape(t *testing.T) {
	r := newJMRig(t, nil)
	var gotF admin.JobFilter
	var gotCursor string
	var gotLimit int
	r.views.list = func(f admin.JobFilter, cursor string, limit int) ([]admin.JobSummary, string, error) {
		gotF, gotCursor, gotLimit = f, cursor, limit
		j := jmSummary("running")
		j.PausedFrom = ""
		return []admin.JobSummary{j}, "next-token", nil
	}
	rec := r.do(http.MethodGet, "/v1/admin/jobs?user_id="+strings.ToUpper(jmOwner)+"&module=m2&status=active&q=Owner&cursor=abc&limit=7", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if gotF != (admin.JobFilter{UserID: jmOwner, Q: "Owner", Module: "m2", Status: "active"}) || gotCursor != "abc" || gotLimit != 7 {
		t.Fatalf("the store was asked for %+v cursor %q limit %d", gotF, gotCursor, gotLimit)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("no Cache-Control: no-store")
	}
	b := jmBody(t, rec)
	if b["next_cursor"] != "next-token" {
		t.Errorf("next_cursor = %v", b["next_cursor"])
	}
	jobs, _ := b["jobs"].([]any)
	if len(jobs) != 1 {
		t.Fatalf("jobs = %v", b["jobs"])
	}
	j, _ := jobs[0].(map[string]any)
	user, _ := j["user"].(map[string]any)
	counts, _ := j["counts"].(map[string]any)
	if j["id"] != jmJob || j["module"] != "m2" || j["kind"] != "send" || j["status"] != "running" || user["id"] != jmOwner || user["email"] != "owner@example.test" ||
		j["created_at"] != "2026-11-28T10:00:00Z" || j["updated_at"] != "2026-11-28T10:01:00Z" || j["paused_from"] != nil {
		t.Errorf("the job is %v", j)
	}
	if counts["rows"] != float64(5) || counts["units"] != float64(4) || counts["results"] != float64(2) || counts["results_capped"] != false {
		t.Errorf("the counts are %v", counts)
	}
	if _, has := counts["by_state"]; has {
		t.Error("a list carries by_state: only the detail counts by outcome")
	}
	if got := r.views.called(); len(got) != 1 || got[0] != "list "+adminLogin {
		t.Errorf("the store was called as %v, want once, as the authenticated administrator", got)
	}
}

func TestJobsList_AnEmptyListIsAnEmptyArrayAndAUnknownParameterIsRefused(t *testing.T) {
	r := newJMRig(t, nil)
	r.views.list = func(admin.JobFilter, string, int) ([]admin.JobSummary, string, error) { return nil, "", nil }
	rec := r.do(http.MethodGet, "/v1/admin/jobs", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"jobs":[]`) || !strings.Contains(rec.Body.String(), `"next_cursor":""`) {
		t.Fatalf("an empty page is %d %s, want jobs [] and an empty cursor", rec.Code, rec.Body.String())
	}
	// the control: a typo is not read as "no filter"
	before := len(r.views.called())
	for _, q := range []string{"?stauts=running", "?status=running&x=1", "?limit=0", "?limit=201", "?limit=abc"} {
		d := jmRefused(t, r.do(http.MethodGet, "/v1/admin/jobs"+q, ""), 400, "validation_failed")
		if d["field"] == nil {
			t.Errorf("%s: the refusal names no field: %v", q, d)
		}
	}
	if len(r.views.called()) != before {
		t.Error("a refused query reached the store")
	}
}

func TestJobsList_TheStoresRefusalsKeepTheirWords(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"a bad filter":      {admin.Invalid("status", "unknown"), 400, "validation_failed"},
		"a disabled admin":  {admin.ErrNotAdmin, 403, "forbidden"},
		"a database break":  {errors.New("pq: password authentication failed for user x host=db.internal"), 500, "internal_error"},
		"an audit refusal":  {admin.ErrAuditUnavailable, 503, "audit_unavailable"},
		"an unknown thing":  {admin.ErrNotFound, 404, "not_found"},
		"the invalid word":  {admin.Invalid("cursor", "malformed"), 400, "validation_failed"},
		"a wrapped refusal": {errors.Join(errors.New("x"), admin.ErrNotAdmin), 403, "forbidden"},
	} {
		r := newJMRig(t, nil)
		r.views.list = func(admin.JobFilter, string, int) ([]admin.JobSummary, string, error) { return nil, "", c.err }
		rec := r.do(http.MethodGet, "/v1/admin/jobs", "")
		jmRefused(t, rec, c.status, c.code)
		if strings.Contains(rec.Body.String(), "password") || strings.Contains(rec.Body.String(), "db.internal") {
			t.Errorf("%s: the text of a database error reached the client: %s", name, rec.Body.String())
		}
	}
}

func TestJobDetail_ABadIdIsNotFoundAndNeverReachesTheStore(t *testing.T) {
	r := newJMRig(t, nil)
	r.views.get = func(id string) (admin.JobDetail, error) {
		d := admin.JobDetail{JobSummary: jmSummary("cancelled")}
		d.Counts.ByState = map[string]int64{"valid": 3, "cancelled": 1}
		d.Counts.Charged = 3
		d.Events = []admin.JobEvent{
			{ID: 1, Kind: "created", ActorKind: "user", Reason: "created", CreatedAt: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)},
			{ID: 2, Kind: "transition", FromStatus: "confirmed", ToStatus: "cancelled", ActorKind: "admin", ActingAdminID: adminLogin, ActingAdminName: "Ada", Reason: "cancelled by an administrator before it started",
				CreatedAt: time.Date(2026, 11, 28, 9, 5, 0, 0, time.UTC)},
		}
		d.EventsTruncated = true
		return d, nil
	}
	for _, bad := range []string{"x", "not-a-uuid", "aaaaaaaa-1111-4111-8111-aaaaaaaaaaa", "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaag", "aaaaaaaa11114111811aaaaaaaaaaaaaa", "%27%3B%20DROP%20TABLE%20platform.jobs", "..%2F..%2Fadmin"} {
		jmRefused(t, r.do(http.MethodGet, "/v1/admin/jobs/"+bad, ""), 404, "not_found")
	}
	if got := r.views.called(); len(got) != 0 {
		t.Fatalf("a malformed id reached the store: %v", got)
	}
	// the control: a well-formed id does, and the detail has its shape
	rec := r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob, "")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	b := jmBody(t, rec)
	job, _ := b["job"].(map[string]any)
	counts, _ := job["counts"].(map[string]any)
	byState, _ := counts["by_state"].(map[string]any)
	events, _ := b["events"].([]any)
	if counts["charged"] != float64(3) || byState["valid"] != float64(3) || b["events_truncated"] != true || len(events) != 2 {
		t.Fatalf("the detail is %s", rec.Body.String())
	}
	first, _ := events[0].(map[string]any)
	second, _ := events[1].(map[string]any)
	adm, _ := second["acting_admin"].(map[string]any)
	if first["acting_admin"] != nil || first["from_status"] != nil || adm["id"] != adminLogin || adm["display_name"] != "Ada" || second["from_status"] != "confirmed" {
		t.Errorf("the events are %v", events)
	}
	if got := r.views.called(); len(got) != 1 || got[0] != "get "+jmJob {
		t.Errorf("the store was called as %v", got)
	}
	// an uppercase uuid is the same id
	if rec := r.do(http.MethodGet, "/v1/admin/jobs/"+strings.ToUpper(jmJob), ""); rec.Code != 200 {
		t.Errorf("the upper-case spelling of the id: %d", rec.Code)
	}
}

func TestJobDetail_AMissingJobIsNotFound(t *testing.T) {
	r := newJMRig(t, nil)
	r.views.get = func(string) (admin.JobDetail, error) { return admin.JobDetail{}, admin.ErrNotFound }
	jmRefused(t, r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob, ""), 404, "not_found")
}

func TestJobRoutes_EveryRouteOfTheSliceIsBehindTheAdministratorCheck(t *testing.T) {
	// the sweep of adminapi_test.go covers every route of allRoutes; this pins that the slice's eight routes ARE in that table, so the sweep is not vacuous for them
	want := map[string]bool{
		"GET /v1/admin/jobs": false, "GET /v1/admin/jobs/{id}": false, "GET /v1/admin/jobs/{id}/items": false, "GET /v1/admin/jobs/{id}/content": false,
		"GET /v1/admin/jobs/{id}/items/{ordinal}/message": false, "POST /v1/admin/jobs/{id}/cancel": false, "POST /v1/admin/jobs/{id}/pause": false, "POST /v1/admin/jobs/{id}/resume": false,
	}
	for _, rt := range Routes() {
		if _, ok := want[rt]; ok {
			want[rt] = true
		}
	}
	for rt, found := range want {
		if !found {
			t.Errorf("the route %s is not in the route table", rt)
		}
	}
	// and the control: a plain user, at either assurance level, and no token get nothing from the slice's routes (and the fake store is never reached)
	r := newJMRig(t, nil)
	for rt := range want {
		method, path, _ := strings.Cut(rt, " ")
		path = strings.NewReplacer("{id}", jmJob, "{ordinal}", "1").Replace(path)
		for _, tok := range []string{"", r.m.Mint(r.m.Good(plainLogin).With("aal", "aal2")), r.m.Mint(r.m.Good(adminLogin).With("aal", "aal1"))} {
			req := httptest.NewRequest(method, path, strings.NewReader(`{"reason":"a reason"}`))
			req.Header.Set("Content-Type", "application/json")
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			rec := httptest.NewRecorder()
			r.mux.ServeHTTP(rec, req)
			if rec.Code != 401 && rec.Code != 403 {
				t.Errorf("%s with token %q...: %d", rt, tok[:min(len(tok), 8)], rec.Code)
			}
		}
	}
	if got := r.views.called(); len(got) != 0 {
		t.Fatalf("a refused caller reached the store: %v", got)
	}
}

func TestJobDetail_ACountOfNothingIsAnEmptyObjectNotAMissingOne(t *testing.T) {
	r := newJMRig(t, nil)
	r.views.get = func(string) (admin.JobDetail, error) {
		d := admin.JobDetail{JobSummary: jmSummary("running")}
		d.Counts.ByState = map[string]int64{} // a job that has no result yet
		return d, nil
	}
	rec := r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"by_state":{}`) || !strings.Contains(rec.Body.String(), `"charged":0`) || !strings.Contains(rec.Body.String(), `"events":[]`) {
		t.Fatalf("a detail with nothing counted: %d %s", rec.Code, rec.Body.String())
	}
	// the list never carries the breakdown
	r.views.list = func(admin.JobFilter, string, int) ([]admin.JobSummary, string, error) {
		return []admin.JobSummary{jmSummary("running")}, "", nil
	}
	if body := r.do(http.MethodGet, "/v1/admin/jobs", "").Body.String(); strings.Contains(body, "by_state") || strings.Contains(body, "charged") {
		t.Errorf("the list carries the breakdown: %s", body)
	}
}
