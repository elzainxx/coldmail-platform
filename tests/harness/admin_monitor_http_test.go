//go:build harness

package harness

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/adminapi"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// Phase 7 C6, over HTTP: the admin API in ONE process against a real database. httptest.NewServer serves the real httpapi handler with the admin API mounted, over the real admin store, the real job store and the
// real tenant resolver on a migrated scratch database; the tokens are minted per run by authtest and verified by the real internal/auth verifier. The unit tests of internal/adminapi prove the HTTP layer against
// fakes; what only a database can prove is proved here: the audit row written first and the 503 when it cannot be, the body of that 503 holding none of the content, the move and its audit row in one transaction,
// and every refusal of the middleware for a login that is no administrator at the right assurance level. Every name starts with `amh`.

type amhEnv struct {
	*amoEnv
	srv  *httptest.Server
	mint *authtest.Minter
}

func newAmhEnv(t *testing.T) *amhEnv {
	t.Helper()
	e := newAmoEnv(t)
	mint := authtest.NewHS256(t)
	res, err := tenant.NewResolver(e.pool, "")
	if err != nil {
		t.Fatalf("tenant.NewResolver: %v", err)
	}
	a, err := adminapi.New(adminapi.Deps{Verifier: mint.Verifier(t), Resolver: res, Admins: e.admins, Store: e.admins, JobMover: e.jobs, ContentRetention: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatalf("adminapi.New: %v", err)
	}
	h := httpapi.NewHandler(httpapi.Deps{Pinger: e.pool, ReadyTimeout: 5 * time.Second, Mount: a.Mount})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &amhEnv{amoEnv: e, srv: srv, mint: mint}
}

// call sends one request as the login `sub` at the assurance level aal ("" sends no token). A body is sent as JSON.
func (e *amhEnv) call(sub, aal, method, path string, body any) japResp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	q, err := http.NewRequest(method, e.srv.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		q.Header.Set("Content-Type", "application/json")
	}
	if sub != "" {
		q.Header.Set("Authorization", "Bearer "+e.mint.Mint(e.mint.Good(sub).With("aal", aal, "session_id", adminTestSession)))
	}
	resp, err := (&http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(q)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("%s %s: reading the answer: %v", method, path, err)
	}
	return japResp{resp.StatusCode, resp.Header, b}
}

// admin sends a request as the active administrator at aal2.
func (e *amhEnv) asAdmin(method, path string, body any) japResp {
	e.t.Helper()
	return e.call(mnyAdminA, "aal2", method, path, body)
}

// noStore asserts that an answer, of whatever status, says it must not be kept.
func amhNoStore(t *testing.T, what string, r japResp) {
	t.Helper()
	if got := r.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("%s: Cache-Control is %q, want no-store (the answer holds a user's content or an operator's action)", what, got)
	}
}

func TestAdminHTTP_TheRoutesAreOpenToAnAdministratorAtTheSecondFactorAndToNobodyElse(t *testing.T) {
	e := newAmhEnv(t)
	j := e.sendJob(mnyUserA, jbsAddrs(2, "h"))
	disabled, plain := e.disabledAdmin(), e.plainUser()
	n, w := e.auditCount(), e.writes()

	routes := []struct {
		method, path string
		body         any
	}{
		{"GET", "/v1/admin/jobs", nil},
		{"GET", "/v1/admin/jobs/" + j.ID, nil},
		{"GET", "/v1/admin/jobs/" + j.ID + "/items", nil},
		{"GET", "/v1/admin/jobs/" + j.ID + "/content", nil},
		{"GET", "/v1/admin/jobs/" + j.ID + "/items/1/message", nil},
		{"POST", "/v1/admin/jobs/" + j.ID + "/cancel", map[string]string{"reason": "a reason for the test"}},
		{"POST", "/v1/admin/jobs/" + j.ID + "/pause", map[string]string{"reason": "a reason for the test"}},
		{"POST", "/v1/admin/jobs/" + j.ID + "/resume", map[string]string{"reason": "a reason for the test"}},
	}
	for _, rt := range routes {
		for _, c := range []struct {
			name, sub, aal string
			status         int
			code           string
		}{
			{"no token", "", "", 401, "unauthenticated"},
			{"a customer at aal2", plain, "aal2", 403, "forbidden"},
			{"a customer at aal1", plain, "aal1", 403, "forbidden"},
			{"the job's owner at aal2", mnyUserA, "aal2", 403, "forbidden"},
			{"a disabled administrator at aal2", disabled, "aal2", 403, "forbidden"},
			{"an administrator at aal1", mnyAdminA, "aal1", 403, "mfa_required"},
		} {
			r := e.call(c.sub, c.aal, rt.method, rt.path, rt.body)
			r.refused(t, c.status, c.code)
			amhNoStore(t, rt.method+" "+rt.path+" as "+c.name, r)
		}
	}
	e.requireWrites("every refused caller of every route", w)
	if e.auditCount() != n || e.jobStatus(j.ID) != "running" {
		t.Fatalf("a refused caller changed something: audit rows %d -> %d, job %s", n, e.auditCount(), e.jobStatus(j.ID))
	}
	// the control: the administrator at aal2 is served by the five reads (the three moves are left out: a running module 2 job may be moved, and this test is about who may ask)
	for _, rt := range routes[:5] {
		r := e.asAdmin(rt.method, rt.path, rt.body)
		if r.Status != 200 {
			t.Errorf("control: %s %s as the administrator: %d %s", rt.method, rt.path, r.Status, r.Body)
		}
		amhNoStore(t, "control "+rt.path, r)
	}
}

func TestAdminHTTP_TheMonitoringAndTheThreeViewsAnswerTheSpecShapesAndAuditBeforeTheyReadAndRefuseWithoutContent(t *testing.T) {
	e := newAmhEnv(t)
	rows := []jobs.RowIn{{Email: "ada@leak.example", Fields: map[string]string{"first_name": "Ada"}}, {Email: "bob@leak.example"}}
	j := e.sendJob(mnyUserA, rows)
	other, _ := e.confirmed(mnyUserB, "m1", 2)

	// the list and the detail (metadata, no audit row)
	n := e.auditCount()
	list := e.asAdmin("GET", "/v1/admin/jobs?module=m2", nil)
	b := list.obj(t, 200)
	jobsOut, _ := b["jobs"].([]any)
	if len(jobsOut) != 1 || b["next_cursor"] != "" {
		t.Fatalf("the list of module 2 jobs: %s", list.Body)
	}
	first, _ := jobsOut[0].(map[string]any)
	if first["id"] != j.ID || dig(first, "user", "email") != "money-a@example.test" || first["kind"] != "send" || first["status"] != "running" || dig(first, "counts", "rows") != float64(2) {
		t.Errorf("the job of the list: %v", first)
	}
	if all := e.asAdmin("GET", "/v1/admin/jobs", nil).obj(t, 200)["jobs"].([]any); len(all) != 2 {
		t.Errorf("the unfiltered list holds %d jobs, want 2 (%s is the other)", len(all), other.ID)
	}
	e.asAdmin("GET", "/v1/admin/jobs?status=confirmed", nil).obj(t, 200) // a status filter is served
	detail := e.asAdmin("GET", "/v1/admin/jobs/"+j.ID, nil).obj(t, 200)
	if dig(detail, "job", "id") != j.ID || detail["events"] == nil || dig(detail, "job", "counts", "by_state") == nil {
		t.Errorf("the detail: %v", detail)
	}
	if e.auditCount() != n {
		t.Fatal("a metadata read wrote an audit row")
	}

	// the three views: the shape, the header and exactly one audit row each
	items := e.asAdmin("GET", "/v1/admin/jobs/"+j.ID+"/items", nil)
	im := items.obj(t, 200)
	arr, _ := im["items"].([]any)
	i0, _ := arr[0].(map[string]any)
	if len(arr) != 2 || i0["ordinal"] != float64(1) || i0["email"] != "ada@leak.example" || i0["outcome"] != "pending" || i0["charge"] != nil || im["next_cursor"] != "" {
		t.Errorf("the items: %s", items.Body)
	}
	amhNoStore(t, "items", items)
	content := e.asAdmin("GET", "/v1/admin/jobs/"+j.ID+"/content", nil)
	cm := content.obj(t, 200)
	if dig(cm, "window", "open") != true || dig(cm, "template", "subject") != "AMO-SUBJECT-7c1d" || dig(cm, "template", "html") != "<p>AMO-HTML-7c1d</p>" || dig(cm, "template", "text") != "AMO-TEXT-7c1d" ||
		strings.Join(toStrings(cm["merge_fields"]), ",") != "first_name" || dig(cm, "window", "expires_at") != nil {
		t.Errorf("the content: %s", content.Body)
	}
	amhNoStore(t, "content", content)
	msg := e.asAdmin("GET", "/v1/admin/jobs/"+j.ID+"/items/2/message", nil)
	mm := msg.obj(t, 200)
	if mm["open"] != true || mm["subject"] != "AMO-SUBJECT-7c1d" || mm["html"] != "<p>AMO-HTML-7c1d</p>" || mm["text"] != "AMO-TEXT-7c1d" {
		t.Errorf("the message: %s", msg.Body)
	}
	amhNoStore(t, "message", msg)
	if got := e.auditCount() - n; got != 3 {
		t.Fatalf("the three views wrote %d audit rows, want 3", got)
	}
	for _, a := range []string{"content.items", "content.template", "content.message"} {
		if r := e.requireOneAudit("the view over HTTP", a, j.ID); r.Admin != mnyAdminA || r.TargetUser != mnyUserA || r.EntryType != "content_view" {
			t.Errorf("%s row: %+v", a, r)
		}
	}

	// A MALFORMED ID OR ORDINAL IS NOT FOUND, NEVER A DATABASE ERROR, on every route that takes one
	for _, p := range []string{"zzz", "not-a-uuid", "0f0f0f0f-0000-4000-8000-000000000000", "'; DROP TABLE platform.jobs; --"} {
		for _, suffix := range []string{"", "/items", "/content", "/items/1/message"} {
			r := e.asAdmin("GET", "/v1/admin/jobs/"+strings.ReplaceAll(p, " ", "%20")+suffix, nil)
			r.refused(t, 404, "not_found")
			amhNoStore(t, p+suffix, r)
		}
		e.asAdmin("POST", "/v1/admin/jobs/"+strings.ReplaceAll(p, " ", "%20")+"/cancel", map[string]string{"reason": "no such job"}).refused(t, 404, "not_found")
	}
	for _, o := range []string{"0", "abc", "-1", "99999999999", "99"} {
		e.asAdmin("GET", "/v1/admin/jobs/"+j.ID+"/items/"+o+"/message", nil).refused(t, 404, "not_found")
	}
	if got := e.auditCount() - n; got != 3 {
		t.Fatalf("what was not found left audit rows: %d in all, want the 3 of the views", got)
	}

	// THE PROPERTY, over HTTP: the database refuses the audit row, the answer is 503 audit_unavailable, and the body holds no byte of the content
	e.refuseAudits()
	n = e.auditCount()
	for _, p := range []string{"/items", "/content", "/items/1/message"} {
		r := e.asAdmin("GET", "/v1/admin/jobs/"+j.ID+p, nil)
		r.refused(t, 503, "audit_unavailable")
		amhNoStore(t, "the refused view "+p, r)
		if body := string(r.Body); strings.Contains(body, "leak.example") || amoMarkerIn(body) != "" || strings.Contains(body, "first_name") || strings.Contains(body, "Ada") {
			t.Errorf("GET %s with the audit refused carries content: %s", p, body)
		}
	}
	if e.auditCount() != n {
		t.Error("a refused view left an audit row")
	}
	// the control: with the audit allowed again the same three routes serve
	e.allowAudits()
	for _, p := range []string{"/items", "/content", "/items/1/message"} {
		if r := e.asAdmin("GET", "/v1/admin/jobs/"+j.ID+p, nil); r.Status != 200 {
			t.Errorf("control: GET %s: %d %s", p, r.Status, r.Body)
		}
	}
}

func toStrings(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, len(arr))
	for i, x := range arr {
		out[i], _ = x.(string)
	}
	return out
}

func TestAdminHTTP_ActingForAUserMovesTheJobAuditsItInTheSameTransactionAndRefusesWhatTheOwnerWouldBeRefused(t *testing.T) {
	e := newAmhEnv(t)
	A := mnyUserA
	e.fund(A, "m2", 100)
	j, p := e.previewed(A, "m2", 5)
	e.confirm(A, j.ID, p.Fingerprint)
	path := func(op string) string { return "/v1/admin/jobs/" + j.ID + "/" + op }

	// a reason is required: none, blank, short and long are 400 reason_required and nothing happens
	before := e.writes()
	for _, body := range []any{map[string]string{}, map[string]string{"reason": "   "}, map[string]string{"reason": "no"}, map[string]string{"reason": strings.Repeat("x", 501)}} {
		e.asAdmin("POST", path("cancel"), body).refused(t, 400, "reason_required")
	}
	e.asAdmin("POST", path("cancel"), map[string]any{"reason": "a good reason", "user_id": mnyUserB}).refused(t, 400, "bad_request") // a body may not name a user
	e.requireWrites("a cancel without a reason", before)

	// a move the lifecycle refuses is 409 conflict with the word, and writes nothing, not even an audit row
	r := e.asAdmin("POST", path("pause"), map[string]string{"reason": "a confirmed job cannot be paused"})
	if d := r.refused(t, 409, "conflict"); d["reason"] != "job_transition_illegal" {
		t.Errorf("the refusal's details: %v", d)
	}
	r = e.asAdmin("POST", path("resume"), map[string]string{"reason": "a confirmed job is not paused"})
	if d := r.refused(t, 409, "conflict"); d["reason"] != "not_paused" {
		t.Errorf("the refusal's details: %v", d)
	}
	e.requireWrites("the refused moves", before)

	// the audit row is refused: 503, and the job is not moved
	e.refuseAudits()
	r = e.asAdmin("POST", path("cancel"), map[string]string{"reason": "the audit row will be refused"})
	r.refused(t, 503, "audit_unavailable")
	amhNoStore(t, "the refused cancel", r)
	e.requireWrites("a cancel whose audit row was refused", before)
	if e.jobStatus(j.ID) != "confirmed" {
		t.Fatalf("the job is %s after a refused audit row", e.jobStatus(j.ID))
	}
	e.allowAudits()

	// the callers that must not move it: a customer, the owner, a disabled administrator, an administrator at aal1
	for _, c := range []struct {
		sub, aal string
		code     string
	}{{e.plainUser(), "aal2", "forbidden"}, {A, "aal2", "forbidden"}, {e.disabledAdmin(), "aal2", "forbidden"}, {mnyAdminA, "aal1", "mfa_required"}} {
		e.call(c.sub, c.aal, "POST", path("cancel"), map[string]string{"reason": "a reason for the test"}).refused(t, 403, c.code)
	}
	e.requireWrites("the callers that may not act", before)

	// THE CANCEL: 200 with the job, one audit row, the reserve back, the slot free
	r = e.asAdmin("POST", path("cancel"), map[string]string{"reason": "customer asked in ticket 7"})
	got := r.obj(t, 200)
	if dig(got, "job", "id") != j.ID || dig(got, "job", "status") != "cancelled" || dig(got, "job", "user", "id") != A || dig(got, "job", "finished_at") == nil || len(got) != 1 {
		t.Fatalf("the cancel's answer: %s", r.Body)
	}
	amhNoStore(t, "the cancel", r)
	e.requireBal("the reserve came back", A, "m2", 100, 0)
	a := e.requireOneAudit("the cancel over HTTP", "job.cancel", j.ID)
	if a.Admin != mnyAdminA || a.TargetUser != A || a.Reason != "customer asked in ticket 7" {
		t.Errorf("the audit row: %+v", a)
	}
	e.requireBooks("after the cancel over HTTP")

	// pause and resume of a scheduled job
	j2, p2 := e.previewed(A, "m2", 3)
	start := time.Now().Add(2 * time.Hour)
	if _, err := e.tryConfirm(A, j2.ID, p2.Fingerprint, e.key(), &start); err != nil {
		t.Fatal(err)
	}
	pr := e.asAdmin("POST", "/v1/admin/jobs/"+j2.ID+"/pause", map[string]string{"reason": "holding the start"}).obj(t, 200)
	if dig(pr, "job", "status") != "paused" || dig(pr, "job", "paused_from") != "scheduled" {
		t.Errorf("the pause's answer: %v", pr)
	}
	rr := e.asAdmin("POST", "/v1/admin/jobs/"+j2.ID+"/resume", map[string]string{"reason": "the owner may start"}).obj(t, 200)
	if dig(rr, "job", "status") != "scheduled" || dig(rr, "job", "paused_from") != nil {
		t.Errorf("the resume's answer: %v", rr)
	}
	e.requireOneAudit("the pause over HTTP", "job.pause", j2.ID)
	e.requireOneAudit("the resume over HTTP", "job.resume", j2.ID)
}
