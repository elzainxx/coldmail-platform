package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// WHAT A VIEW AS A USER READS IS AUDITED FIRST (impersonation_views.go): which GET routes return content and which metadata (one table, held to Routes()), one audit row on the first look and none on the second inside
// five minutes, none for metadata, none for a write that the backstop refused, and a row that cannot be written means 503 `audit_unavailable` and no handler code. The deduplication is the database's (the fake
// implements the same rule on its own clock; the statement itself is tests/harness TestAdmin_AnImpersonatedContentView...).

// contentRoutes is the classification written out a second time, independently of routeViews, from what each route's JSON holds (views.go, the handlers): the routes that return a user's content, with the
// target type of their row. Every other GET route of the API is metadata.
var contentRoutes = map[string]string{
	"GET /v1/jobs/{id}":             "job",
	"GET /v1/jobs/{id}/results":     "job",
	"GET /v1/jobs/{id}/results.csv": "job",
	"GET /v1/suppressions":          "suppressions",
	"GET /v1/m3/accounts":           "m3_accounts",
}

// unclassified is every GET route of the list that the table does not name, and every GET entry of the table that is not a route.
func unclassified(routes []string, table map[string]string) []string {
	var out []string
	isRoute := map[string]bool{}
	for _, r := range routes {
		if !strings.HasPrefix(r, "GET ") {
			continue
		}
		isRoute[r] = true
		if _, ok := table[r]; !ok {
			out = append(out, "route "+r+" is not classed content or metadata")
		}
	}
	for k := range table {
		if !isRoute[k] {
			out = append(out, "the table names "+k+", which is not a GET route")
		}
	}
	sort.Strings(out)
	return out
}

func TestImpersonation_EveryGETRouteIsClassedContentOrMetadata(t *testing.T) {
	routes := Routes()
	if problems := unclassified(routes, routeViews); len(problems) != 0 {
		t.Fatalf("the table of what a view as a user reads is not the table of GET routes:\n  %s", strings.Join(problems, "\n  "))
	}
	gets := 0
	for _, rt := range routes {
		if !strings.HasPrefix(rt, "GET ") {
			continue
		}
		gets++
		class := routeViews[rt]
		want, isContent := contentRoutes[rt]
		switch {
		case isContent && class != want:
			t.Errorf("%s is classed %q, the content it returns is audited as %q", rt, class, want)
		case !isContent && class != viewMetadata:
			t.Errorf("%s is classed %q, but it returns no user's content: want metadata", rt, class)
		}
		if class != viewMetadata && class != auditJob && class != auditSuppressions && class != auditM3Accounts {
			t.Errorf("%s has the class %q, which is neither metadata nor a target type of the audit", rt, class)
		}
		if class == auditJob && !strings.Contains(rt, "{id}") {
			t.Errorf("%s: a job's content is audited by the job in the route's path, and this route has none", rt)
		}
	}
	if gets < 8 {
		t.Fatalf("found %d GET routes: the instrument matched (almost) nothing", gets)
	}
	for rt := range contentRoutes {
		if _, ok := routeViews[rt]; !ok {
			t.Errorf("the content route %s of the test is not a route of the table", rt)
		}
	}
	// the controls: the check reports a route that is missing, and an entry that is not a route
	short := map[string]string{}
	for k, v := range routeViews {
		if k != "GET /v1/suppressions" {
			short[k] = v
		}
	}
	if got := unclassified(routes, short); len(got) != 1 || !strings.Contains(got[0], "GET /v1/suppressions is not classed") {
		t.Errorf("a table without the suppression list was reported as %v", got)
	}
	extra := map[string]string{"GET /v1/not-a-route": viewMetadata}
	for k, v := range routeViews {
		extra[k] = v
	}
	if got := unclassified(routes, extra); len(got) != 1 || !strings.Contains(got[0], "GET /v1/not-a-route") {
		t.Errorf("a table with an invented route was reported as %v", got)
	}
}

// getAs reads the route as the administrator under the window of impID1 (the target is userA).
func (r *impRig) getAs(path string) (*http.Response, []byte) {
	r.t.Helper()
	return r.view(loginAdm, impID1, http.MethodGet, path, nil)
}

func TestImpersonation_EachContentRouteWritesOneRowOnTheFirstLookAndNoneOnTheSecondAndMetadataNone(t *testing.T) {
	r := newImpRig(t)
	var content, metadata []string
	for _, rt := range routes {
		if rt.method != http.MethodGet {
			continue
		}
		key := rt.method + " " + rt.pattern
		if routeViews[key] == viewMetadata {
			metadata = append(metadata, rt.pattern)
		} else {
			content = append(content, rt.pattern)
		}
	}
	if len(content) != len(contentRoutes) || len(metadata) < 4 {
		t.Fatalf("%d content routes and %d metadata routes: want %d and at least four", len(content), len(metadata), len(contentRoutes))
	}
	for _, pattern := range content {
		path := concretePath(pattern)
		before := r.imp.written()
		resp, body := r.getAs(path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s under the window = %d %s", pattern, resp.StatusCode, body)
		}
		if got := r.imp.written() - before; got != 1 {
			t.Errorf("GET %s: %d audit row(s) written by the first look, want 1", pattern, got)
			continue
		}
		row := r.imp.views[len(r.imp.views)-1]
		wantTarget, wantType := userA, contentRoutes["GET "+pattern]
		if strings.Contains(pattern, "{id}") {
			wantTarget = jobIDA
		}
		if row.admin != userAdm || row.v.ImpersonationID != impID1 || row.v.Route != pattern || row.v.TargetType != wantType || row.v.TargetID != wantTarget || row.v.TargetUserID != userA {
			t.Errorf("GET %s: the row is %+v, want admin %s, window %s, route %s, %s %s of user %s", pattern, row, userAdm, impID1, pattern, wantType, wantTarget, userA)
		}
		// the second look inside the five minutes (and the query string never changes the route): the middleware asks again, the database holds no second row
		asks := r.imp.auditAsks()
		resp, _ = r.getAs(path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s the second time = %d", pattern, resp.StatusCode)
		}
		if r.imp.auditAsks() != asks+1 || r.imp.written()-before != 1 {
			t.Errorf("GET %s: the second look asked %d time(s) and left %d row(s), want one ask and still one row", pattern, r.imp.auditAsks()-asks, r.imp.written()-before)
		}
		// four minutes later it is still the same look; past five it is a new one
		r.imp.advance(4 * time.Minute)
		r.getAs(path)
		if r.imp.written()-before != 1 {
			t.Errorf("GET %s: a look four minutes later wrote a row", pattern)
		}
		r.imp.advance(time.Minute + time.Second)
		r.getAs(path)
		if r.imp.written()-before != 2 {
			t.Errorf("GET %s: a look past five minutes wrote %d row(s) in all, want 2", pattern, r.imp.written()-before)
		}
	}
	// metadata: served, and not one row, not even an ask
	rows, asks := r.imp.written(), r.imp.auditAsks()
	for _, pattern := range metadata {
		path := concretePath(pattern)
		resp, body := r.getAs(path)
		if resp.StatusCode != http.StatusOK && !strings.HasPrefix(pattern, "/v1/m3") {
			t.Errorf("GET %s under the window = %d %s", pattern, resp.StatusCode, body)
		}
	}
	if r.imp.written() != rows || r.imp.auditAsks() != asks {
		t.Errorf("the metadata routes %v wrote %d row(s) and asked %d time(s), want none", metadata, r.imp.written()-rows, r.imp.auditAsks()-asks)
	}
	// the same content route under another window is another look; another job is another look
	r.imp.rows[impID2] = impRow{userAdm, userA}
	before := r.imp.written()
	r.view(loginAdm, impID2, http.MethodGet, "/v1/jobs/"+jobIDA+"/results", nil)
	r.view(loginAdm, impID1, http.MethodGet, "/v1/jobs/"+otherJob+"/results", nil)
	if r.imp.written()-before != 2 {
		t.Errorf("another window and another job wrote %d row(s), want 2", r.imp.written()-before)
	}
	// the window's id in the row is the lower-case id, whatever case the header had
	r.view(loginAdm, strings.ToUpper(impID1), http.MethodGet, "/v1/suppressions?q=ann", nil)
	for _, row := range r.imp.views {
		if row.v.ImpersonationID != strings.ToLower(row.v.ImpersonationID) || strings.ContainsAny(row.v.Route, "?=&") {
			t.Errorf("a row carries %+v: the id must be lower-case and the route a pattern with no query", row)
		}
	}
}

func TestImpersonation_TheRowsHoldOnlyIdsAndTheRoute(t *testing.T) {
	r := newImpRig(t)
	r.view(loginAdm, impID1, http.MethodGet, "/v1/jobs/"+jobIDA+"/results.csv?after=3", nil)
	r.view(loginAdm, impID1, http.MethodGet, "/v1/suppressions?q=someone@example.test", nil)
	if len(r.imp.views) != 2 {
		t.Fatalf("%d rows, want 2", len(r.imp.views))
	}
	for _, row := range r.imp.views {
		for _, text := range []string{row.v.ImpersonationID, row.v.Route, row.v.TargetType, row.v.TargetID, row.v.TargetUserID, row.admin} {
			if strings.Contains(text, "@") || strings.Contains(text, "someone") || strings.Contains(text, "after") {
				t.Errorf("a row carries %q: an address or a query reached the audit row", text)
			}
		}
	}
}

func TestImpersonation_AnAuditRowThatCannotBeWrittenIs503AndNoHandlerRuns(t *testing.T) {
	for _, pattern := range []string{"/v1/jobs/{id}", "/v1/jobs/{id}/results", "/v1/jobs/{id}/results.csv", "/v1/suppressions", "/v1/m3/accounts"} {
		r := newImpRig(t)
		r.imp.auditErr = errors.New("connection reset by peer, password=hunter2")
		resp, body := r.getAs(concretePath(pattern))
		e := r.wantError(resp, body, http.StatusServiceUnavailable, "audit_unavailable")
		if e.Message != messages[codeAuditUnavailable] || e.Details != nil || strings.Contains(string(body), "hunter2") {
			t.Errorf("GET %s: message %q details %v body %s", pattern, e.Message, e.Details, body)
		}
		if r.anythingCalled() {
			t.Errorf("GET %s: a handler's store was reached although the audit row failed (%v)", pattern, r.everyUserSeen())
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s: no Cache-Control: no-store on the refusal", pattern)
		}
		// the control: the same request with the auditor healthy is served and reaches the handler
		r.imp.auditErr = nil
		resp, body = r.getAs(concretePath(pattern))
		if resp.StatusCode != http.StatusOK || !r.anythingCalled() {
			t.Errorf("control: GET %s with a healthy audit = %d %s (stores reached: %v)", pattern, resp.StatusCode, body, r.anythingCalled())
		}
	}
	// a metadata route is not audited, so a broken audit does not touch it
	r := newImpRig(t)
	r.imp.auditErr = errors.New("down")
	resp, body := r.getAs("/v1/jobs")
	r.wantStatus(resp, body, http.StatusOK)
	if !r.anythingCalled() {
		t.Error("a metadata route did not reach its handler while the audit was down")
	}
	// and so does a window whose administrator was disabled between the checks and the row: the one 403, no handler
	r = newImpRig(t)
	r.imp.auditErr = admin.ErrNotAdmin
	resp, body = r.getAs("/v1/jobs/" + jobIDA + "/results")
	r.wantError(resp, body, http.StatusForbidden, "impersonation_invalid")
	if r.anythingCalled() {
		t.Error("a handler ran for an administrator the database refused to name")
	}
}

func TestImpersonation_TheAuditRowIsWrittenBeforeTheHandlerAndNotForARefusedRequest(t *testing.T) {
	r := newImpRig(t)
	var storeCallsAtAudit = -1
	r.imp.onAudit = func() { storeCallsAtAudit = len(r.everyUserSeen()) }
	r.getAs("/v1/jobs/" + jobIDA + "/results")
	if storeCallsAtAudit != 0 {
		t.Fatalf("the stores had been asked %d time(s) when the audit row was written, want 0: the row comes first", storeCallsAtAudit)
	}
	if !r.anythingCalled() {
		t.Fatal("the handler did not run after the row was written")
	}
	// requests that are refused before the audit step write no row: a write, a header that is not accepted, an aal1 token
	rows := r.imp.written()
	asks := r.imp.auditAsks()
	r.view(loginAdm, impID1, http.MethodPost, "/v1/jobs/"+jobIDA+"/cancel", []byte(`{}`))
	r.view(loginAdm, impID2, http.MethodGet, "/v1/jobs/"+jobIDA+"/results", nil) // another administrator's window
	r.do(req{method: http.MethodGet, path: "/v1/jobs/" + jobIDA + "/results", token: r.aalToken(loginAdm, "aal1"), header: http.Header{"X-Impersonation": {impID1}}})
	r.do(req{method: http.MethodGet, path: "/v1/jobs/" + jobIDA + "/results", token: r.token(loginA)}) // no header at all: the user's own request
	if r.imp.written() != rows || r.imp.auditAsks() != asks {
		t.Errorf("refused and ordinary requests wrote %d row(s) and asked %d time(s), want none", r.imp.written()-rows, r.imp.auditAsks()-asks)
	}
	// a job id that cannot be a job is a 404 from the handler's own check, before any store: nothing was looked at, so no row
	rows = r.imp.written()
	resp, body := r.getAs("/v1/jobs/not-a-job-id/results")
	r.wantError(resp, body, http.StatusNotFound, "not_found")
	if r.imp.written() != rows {
		t.Errorf("a path that is no job wrote %d row(s)", r.imp.written()-rows)
	}
}

// TestImpersonation_ARouteTheTableDoesNotKnowIsNeverServed: the middleware's own step, driven with a request whose pattern is not in the table (a route added without a class cannot reach a handler, and the
// classification test above stops it from being added at all). The answer is 503 audit_unavailable and the auditor is not asked.
func TestImpersonation_ARouteTheTableDoesNotKnowIsNeverServed(t *testing.T) {
	r := newImpRig(t)
	for _, pattern := range []string{"GET /v1/something-new", ""} {
		rq := httptest.NewRequest(http.MethodGet, "/v1/something-new", nil)
		rq.Pattern = pattern
		rec := httptest.NewRecorder()
		if r.api.auditImpersonatedView(rec, rq, userAdm, impID1, userA) {
			t.Errorf("pattern %q: the step let the request through", pattern)
		}
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"audit_unavailable"`) {
			t.Errorf("pattern %q: %d %s, want 503 audit_unavailable", pattern, rec.Code, rec.Body.String())
		}
	}
	if r.imp.auditAsks() != 0 {
		t.Errorf("the auditor was asked %d time(s) for a route nobody classed", r.imp.auditAsks())
	}
	// the control: a pattern of the table passes
	rq := httptest.NewRequest(http.MethodGet, "/v1/jobs", nil)
	rq.Pattern = "GET /v1/jobs"
	if !r.api.auditImpersonatedView(httptest.NewRecorder(), rq, userAdm, impID1, userA) {
		t.Error("control: a metadata route was refused")
	}
}
