//go:build harness

package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/actor/guardcheck"
	"github.com/coldmail-platform/platform/internal/api"
	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/suppress"
	"github.com/coldmail-platform/platform/internal/usersettings"
)

// The user API with the header X-Impersonation, over the REAL stores and a real Postgres (Phase 7, chunk C7). The fixture: customer A (mnyUserA) is the target, administrator A (mnyAdminA) opens the window and
// sends their own aal2 token with the header; customer B and administrator B are the bystanders. The in-process unit tests of internal/api hold the middleware's order of checks against fakes; what only a database
// can show is held here: that the request is really the target's, that the window is the database's clock, that the counter counts, and that NOT ONE ROW of anything a user's write could change moves under a
// window (impSweep: every non-GET route of api.Routes()), with a paired control that the very same requests, without the header, do change it.

func TestAdmin_AnImpersonatedRequestIsTheTargetsAndIsCounted(t *testing.T) {
	e := newImpEnv(t)
	T, A, B := mnyUserA, mnyAdminA, mnyAdminB
	mine := e.create(T, "m1", 2)
	theirs := e.create(mnyUserB, "m1", 2)
	im := impStart(t, e.adm, A, T, time.Hour)
	tok := e.aal2(A)

	// the same token: with the header it is the target's, without it the administrator's own (who has no such job)
	r := e.call(tok, im.ID, "GET", "/v1/jobs/"+mine.ID, "", nil)
	if got := fmt.Sprint(dig(r.obj(t, 200), "job", "id")); got != mine.ID {
		t.Fatalf("with the header, the target's job was answered %s", impWhy(r))
	}
	if r.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q on a viewed answer", r.Header.Get("Cache-Control"))
	}
	e.call(tok, "", "GET", "/v1/jobs/"+mine.ID, "", nil).refused(t, 404, "not_found") // the control: the administrator, as a user, has no such job
	// the list is the target's, and another customer's job is not found for them
	list := e.call(tok, im.ID, "GET", "/v1/jobs", "", nil).obj(t, 200)
	ids := ""
	for _, j := range list["jobs"].([]any) {
		ids += j.(map[string]any)["id"].(string) + " "
	}
	if !strings.Contains(ids, mine.ID) || strings.Contains(ids, theirs.ID) {
		t.Fatalf("the listing under the window is %q, want the target's job %s and not %s", ids, mine.ID, theirs.ID)
	}
	e.call(tok, im.ID, "GET", "/v1/jobs/"+theirs.ID, "", nil).refused(t, 404, "not_found")
	// the three requests above that carried the header were counted by the database, and the one that did not was not
	if got := e.int("SELECT requests FROM platform.impersonations WHERE id = $1", im.ID); got != 3 {
		t.Fatalf("the window counted %d request(s), want 3 (the header was sent on three)", got)
	}
	// who may use the header at all: each of these is the one 403, counts nothing, and has a legal twin above
	for name, c := range map[string]struct{ token, id string }{
		"the target's own token":               {e.aal2(T), im.ID},
		"the other administrator":              {e.aal2(B), im.ID},
		"the administrator at the first level": {e.aal1(A), im.ID},
		"no second-factor claim at all":        {e.mint.Token(A), im.ID},
		"an id that is not a window":           {tok, "00000000-0000-4000-8000-000000000bad"},
	} {
		got := e.call(c.token, c.id, "GET", "/v1/jobs", "", nil)
		got.refused(t, 403, "impersonation_invalid")
		if bytes.Contains(got.Body, []byte(im.ID)) || bytes.Contains(got.Body, []byte(mine.ID)) {
			t.Errorf("%s: the refusal names something: %s", name, got.Body)
		}
	}
	if got := e.int("SELECT requests FROM platform.impersonations WHERE id = $1", im.ID); got != 3 {
		t.Fatalf("refused requests changed the count to %d, want 3", got)
	}
	// a request the header cannot be judged for because the bearer is bad is the ordinary 401
	e.call(e.mint.Forged(e.mint.Good(A).With("aal", "aal2")), im.ID, "GET", "/v1/jobs", "", nil).refused(t, 401, "unauthenticated")
	// what the audit log holds about the target after those reads: the window's start, and one content view for each of the two looks at a job (the list and the refused requests are metadata or nothing:
	// no row); the second look found nothing, and is a look all the same
	for action, want := range map[string]int64{"impersonation.start": 1, "content.impersonated_view": 2} {
		if n := e.int("SELECT count(*) FROM platform.admin_audit WHERE target_user_id = $1 AND action = $2", T, action); n != want {
			t.Fatalf("%d %s row(s) name the target after the reads, want %d", n, action, want)
		}
	}
	if n := e.int("SELECT count(*) FROM platform.admin_audit WHERE target_user_id = $1", T); n != 3 {
		t.Fatalf("%d audit row(s) name the target after the reads, want 3", n)
	}
	impInvariant(t, e.mnyEnv, "after the reads")
}

// TestAdmin_TheHeaderStopsWorkingTheMomentTheDatabaseSaysSo is the expiry sweep (c): the same header is served while the row is valid and refused (the one 403, counting nothing) the moment the database says otherwise: the
// window ends by the database's clock (a two-second window, and a window moved into the past), the window is ended, the administrator is switched off, the target is switched off, the target becomes an
// administrator, and another administrator's window is presented. Each case is judged against its own legal twin, before and after.
func TestAdmin_TheHeaderStopsWorkingTheMomentTheDatabaseSaysSo(t *testing.T) {
	e := newImpEnv(t)
	T, A, B := mnyUserA, mnyAdminA, mnyAdminB
	ctx := testCtx(t)
	served := func(token, id string) bool {
		r := e.call(token, id, "GET", "/v1/jobs", "", nil)
		switch r.Status {
		case 200:
			return true
		case 403:
			r.refused(t, 403, "impersonation_invalid")
			return false
		}
		t.Fatalf("GET /v1/jobs under the header answered %s", impWhy(r))
		return false
	}
	tok := e.aal2(A)

	// 1. the clock: a window of two seconds is served, and after its end it is not; the request that finds it ended closes it with its one end row
	im := impStart(t, e.adm, A, T, 2*time.Second)
	if !served(tok, im.ID) {
		t.Fatal("a window of two seconds was refused at once")
	}
	time.Sleep(2500 * time.Millisecond)
	if served(tok, im.ID) {
		t.Fatal("a window past its end was served: the end is the database's clock")
	}
	if st := impState(e.mnyEnv, im.ID); st != "expired|true|1" || impEndRows(e.mnyEnv, im.ID) != 1 {
		t.Fatalf("the window is %q with %d end row(s) after the stale header, want expired, closed, 1 request, 1 end row", st, impEndRows(e.mnyEnv, im.ID))
	}
	if served(tok, im.ID) || impEndRows(e.mnyEnv, im.ID) != 1 {
		t.Fatal("a second stale header was served or wrote a second end row")
	}

	// 2. a window moved into the past (no sleeping): the same
	im = impStart(t, e.adm, A, T, time.Hour)
	if !served(tok, im.ID) {
		t.Fatal("control: a fresh window of an hour was refused")
	}
	impPast(t, e.mnyEnv, im.ID)
	if served(tok, im.ID) {
		t.Fatal("a window moved into the past was served")
	}
	if st := impState(e.mnyEnv, im.ID); st != "expired|true|1" || impEndRows(e.mnyEnv, im.ID) != 1 {
		t.Fatalf("the moved window is %q with %d end row(s), want closed expired with one", st, impEndRows(e.mnyEnv, im.ID))
	}

	// 3. the others, each against its legal twin, on one window
	im = impStart(t, e.adm, A, T, time.Hour)
	for _, c := range []struct {
		name         string
		break_, fix_ string
	}{
		{"the administrator is switched off", "UPDATE platform.admins SET disabled_at = now() WHERE id = '" + A + "'", "UPDATE platform.admins SET disabled_at = NULL WHERE id = '" + A + "'"},
		{"the target is switched off", "UPDATE public.users SET is_active = false WHERE id = '" + T + "'", "UPDATE public.users SET is_active = true WHERE id = '" + T + "'"},
		{"the target becomes an administrator", "INSERT INTO platform.admins (id, display_name) VALUES ('" + T + "', 'Promoted')", "DELETE FROM platform.admins WHERE id = '" + T + "'"},
	} {
		if !served(tok, im.ID) {
			t.Fatalf("%s: the legal twin was refused", c.name)
		}
		e.exec(c.break_)
		if served(tok, im.ID) {
			t.Errorf("%s: the header was still served", c.name)
		}
		e.exec(c.fix_)
		if !served(tok, im.ID) {
			t.Fatalf("%s: the header was refused after the condition was lifted", c.name)
		}
	}
	// another administrator presents it, with their own aal2 token: refused, and the window's count did not move
	before := e.int("SELECT requests FROM platform.impersonations WHERE id = $1", im.ID)
	if served(e.aal2(B), im.ID) {
		t.Fatal("another administrator used the window")
	}
	if after := e.int("SELECT requests FROM platform.impersonations WHERE id = $1", im.ID); after != before {
		t.Fatalf("a refused request counted: %d -> %d", before, after)
	}
	// the window is ended: the same header is refused, and the end row says how many requests it served
	served1 := e.int("SELECT requests FROM platform.impersonations WHERE id = $1", im.ID)
	if err := e.adm.EndImpersonation(ctx, A, im.ID); err != nil {
		t.Fatal(err)
	}
	if served(tok, im.ID) {
		t.Fatal("an ended window was served")
	}
	if got := e.str("SELECT details->>'requests' FROM platform.admin_audit WHERE action = 'impersonation.end' AND target_id = $1", im.ID); got != fmt.Sprint(served1) {
		t.Fatalf("the end row says %s request(s), the window served %d", got, served1)
	}
	impInvariant(t, e.mnyEnv, "after the expiry sweep")
}

// ---- the sweep of every write route of the user API ------------------------------------------------------------------

// impContentReads are the GET routes whose answer is the user's content: under a window each writes one `content.impersonated_view` row before its handler runs (internal/api impersonation_views.go holds the
// table; this is its twin, so a flipped class fails here too).
var impContentReads = map[string]bool{
	"GET /v1/jobs/{id}": true, "GET /v1/jobs/{id}/results": true, "GET /v1/jobs/{id}/results.csv": true, "GET /v1/suppressions": true, "GET /v1/m3/accounts": true,
}

// impReq is a request of the sweep: the path, the body and its type, and extra header pairs.
type impReq struct {
	path, ctype string
	body        []byte
	hdr         []string
}

// impSpec describes how to drive one non-GET route: prep builds what the request needs (a draft, a previewed job, a list entry: written through the stores, as the test's own set-up, BEFORE the snapshot is taken)
// and returns the request. control says whether the very same request WITHOUT the header changes the database for this fixture (it must then); when it does not, status is what it answers and why says
// why it changes nothing.
type impSpec struct {
	route   string
	prep    func(e *impEnv) impReq
	control bool
	status  int
	why     string
}

func impJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

const impTarget = mnyUserA

// impCleanup cancels every active job of the target through the store (as the test's set-up), so that the next route finds the user's slots free.
func impCleanup(e *impEnv) {
	e.t.Helper()
	for _, id := range e.rows("SELECT id::text FROM platform.jobs WHERE user_id = $1 AND status IN ('confirmed', 'scheduled', 'paused', 'running')", impTarget) {
		if _, err := e.jobs.Cancel(testCtx(e.t), impTarget, id); err != nil {
			e.t.Fatalf("cleaning up job %s: %v", id, err)
		}
	}
}

// impScheduled makes a module 2 job that is scheduled for later (so that it can be paused), and pauses it when paused is true.
func impScheduled(e *impEnv, paused bool) jobs.Job {
	e.t.Helper()
	e.fund(impTarget, "m2", 1000)
	j, p := e.previewed(impTarget, "m2", 2)
	start := time.Now().Add(2 * time.Hour)
	if _, err := e.tryConfirm(impTarget, j.ID, p.Fingerprint, e.key(), &start); err != nil {
		e.t.Fatalf("scheduling a module 2 job: %v", err)
	}
	if paused {
		if _, err := e.jobs.Pause(testCtx(e.t), impTarget, j.ID); err != nil {
			e.t.Fatalf("pausing it: %v", err)
		}
	}
	return j
}

// impWriteSpecs is the table of the sweep, in the order of the control run (the settings last: a user who opted out of the vendor fallback cannot confirm a module 1 job without module 1 to ask).
func impWriteSpecs() []impSpec {
	const json, csv = "application/json", "text/csv"
	return []impSpec{
		{route: "POST /v1/jobs", control: true, prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/jobs", ctype: json, body: impJSON(map[string]any{"module": "m1", "rows": []map[string]any{{"email": "sweep-create@example.test"}}})}
		}},
		{route: "POST /v1/jobs/{id}/preview", control: true, prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/jobs/" + e.create(impTarget, "m1", 2).ID + "/preview"}
		}},
		{route: "POST /v1/jobs/{id}/confirm", control: true, prep: func(e *impEnv) impReq {
			e.fund(impTarget, "m1", 1000)
			j, p := e.previewed(impTarget, "m1", 2)
			return impReq{path: "/v1/jobs/" + j.ID + "/confirm", ctype: json, body: impJSON(map[string]any{"fingerprint": p.Fingerprint}), hdr: []string{"Idempotency-Key", e.key()}}
		}},
		{route: "POST /v1/jobs/{id}/discard", control: true, prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/jobs/" + e.create(impTarget, "m1", 2).ID + "/discard"}
		}},
		{route: "POST /v1/jobs/{id}/reopen", control: true, prep: func(e *impEnv) impReq {
			j, _ := e.previewed(impTarget, "m1", 2)
			return impReq{path: "/v1/jobs/" + j.ID + "/reopen"}
		}},
		{route: "POST /v1/jobs/{id}/cancel", control: true, prep: func(e *impEnv) impReq {
			j, _ := e.confirmed(impTarget, "m1", 2)
			return impReq{path: "/v1/jobs/" + j.ID + "/cancel"}
		}},
		{route: "POST /v1/jobs/{id}/pause", control: true, prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/jobs/" + impScheduled(e, false).ID + "/pause"}
		}},
		{route: "POST /v1/jobs/{id}/resume", control: true, prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/jobs/" + impScheduled(e, true).ID + "/resume"}
		}},
		{route: "POST /v1/templates/check", status: 200, why: "it runs the template code on three strings and touches no store: nothing to change", prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/templates/check", ctype: json, body: impJSON(map[string]any{"subject": "Hello", "html": "<p>hello</p>", "text": "hello"})}
		}},
		{route: "POST /v1/suppressions", control: true, prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/suppressions", ctype: json, body: impJSON(map[string]any{"email": "sweep-add@example.test"})}
		}},
		{route: "POST /v1/suppressions/remove", control: true, prep: func(e *impEnv) impReq {
			e.suppressFor(impTarget, "sweep-remove@example.test")
			return impReq{path: "/v1/suppressions/remove", ctype: json, body: impJSON(map[string]any{"email": "sweep-remove@example.test"})}
		}},
		{route: "POST /v1/suppressions/import", control: true, prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/suppressions/import", ctype: csv, body: []byte("email\nsweep-import-1@example.test\nsweep-import-2@example.test\n")}
		}},
		{route: "POST /v1/m3/accounts", status: 503, why: "module 3 is not configured in the harness's API (the browser suite covers the module): the account routes answer module_unavailable and touch nothing", prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/m3/accounts", ctype: json, body: impJSON(map[string]any{"smtp_host": "smtp.example.test", "smtp_username": "u@example.test", "smtp_secret": "x-secret", "from_address": "u@example.test"})}
		}},
		{route: "POST /v1/m3/accounts/bulk", status: 503, why: "module 3 is not configured in the harness's API", prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/m3/accounts/bulk", ctype: json, body: impJSON(map[string]any{"accounts": []map[string]any{{"smtp_host": "smtp.example.test", "smtp_username": "u@example.test", "smtp_secret": "x-secret", "from_address": "u@example.test"}}})}
		}},
		{route: "POST /v1/m3/accounts/{id}/test", status: 503, why: "module 3 is not configured in the harness's API", prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/m3/accounts/0a000000-0000-4000-8000-0000000000a1/test"}
		}},
		{route: "POST /v1/m3/accounts/{id}/remove", status: 503, why: "module 3 is not configured in the harness's API", prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/m3/accounts/0a000000-0000-4000-8000-0000000000a1/remove"}
		}},
		{route: "PUT /v1/settings", control: true, prep: func(e *impEnv) impReq {
			return impReq{path: "/v1/settings", ctype: json, body: impJSON(map[string]any{"vendor_fallback_opt_out": true})}
		}},
	}
}

func (s impSpec) method() string { return strings.SplitN(s.route, " ", 2)[0] }
func (s impSpec) fixed() string  { return strings.SplitN(s.route, " ", 2)[1] }

// TestAdmin_ImpersonationSweepNoWriteRouteOfTheUserAPIChangesAnythingUnderAWindow is the DB sweep (b). Over a real Postgres with a real window, EVERY non-GET route of api.Routes() is called with a body that would be
// valid for it, as the administrator under the header: each answers 403 impersonation_read_only and the snapshot of every table a write could change (the count and a checksum of every column of every row)
// is IDENTICAL to what it was before the request. The paired control: the same requests, without the header, as the customer, are served and DO change the database (for the routes where the fixture has
// something to change; the others say why they cannot). And the reads (every GET route) are served under the header and change nothing either.
func TestAdmin_ImpersonationSweepNoWriteRouteOfTheUserAPIChangesAnythingUnderAWindow(t *testing.T) {
	e := newImpEnv(t)
	T, A := impTarget, mnyAdminA
	im := impStart(t, e.adm, A, T, time.Hour)
	tok, own := e.aal2(A), e.mint.Token(T)
	specs := impWriteSpecs()

	// the sweep drives every route: the table of specs is the table of routes (a route added to the API without an entry here fails this test, and an entry for a route that is gone does too)
	var writes, reads []string
	for _, r := range api.Routes() {
		if strings.HasPrefix(r, "GET ") {
			reads = append(reads, r)
		} else {
			writes = append(writes, r)
		}
	}
	var have []string
	for _, s := range specs {
		have = append(have, s.route)
	}
	sort.Strings(writes)
	sort.Strings(have)
	if strings.Join(writes, "\n") != strings.Join(have, "\n") {
		t.Fatalf("the sweep's specs are\n%s\nand the API's write routes are\n%s", strings.Join(have, "\n"), strings.Join(writes, "\n"))
	}
	if len(writes) < 15 {
		t.Fatalf("the API has %d write routes: the instrument matched (almost) nothing", len(writes))
	}

	// every request that REACHES the middleware with a valid header is counted, whatever the handler then says (a write refused as read-only, a 503 of module 3, an audit step): decision 12, `requests` is what the window
	// was asked. A request the mux answers (a path no route serves: here the two routes of the account service, which this harness does not wire) never reaches the middleware and is not counted. The count is checked
	// request by request, so a route that was not counted is named.
	counted := func() int64 { return e.int("SELECT requests FROM platform.impersonations WHERE id = $1", im.ID) }
	reached, sent := int64(0), int64(0)
	var uncounted []string
	count := func(route string, before int64, mounted bool) {
		sent++
		want := before
		if mounted {
			want++
			reached++
		}
		if got := counted(); got != want {
			uncounted = append(uncounted, fmt.Sprintf("%s (counted %d, want %d)", route, got-before, want-before))
		}
	}
	for _, s := range specs {
		impCleanup(e)
		rq := s.prep(e)
		before := impSnapshot(e.mnyEnv)
		cBefore := counted()
		r := e.call(tok, im.ID, s.method(), rq.path, rq.ctype, rq.body, rq.hdr...)
		count(s.route, cBefore, true)
		if r.Status != 403 || !bytes.Contains(r.Body, []byte(`"impersonation_read_only"`)) {
			t.Errorf("%s under the window: %s, want 403 impersonation_read_only", s.route, impWhy(r))
		}
		if d := impDiff(before, impSnapshot(e.mnyEnv)); len(d) != 0 {
			t.Errorf("%s under the window changed %v", s.route, d)
		}
	}
	// the reads: served as the target, changing nothing. The routes that are not mounted in this harness (the account service is not wired) are the 404 of any unknown path; module 3's list is 503.
	notMounted := map[string]bool{"GET /v1/me": true, "GET /v1/balances": true}
	job := e.create(T, "m1", 2)
	servedReads := 0
	for _, route := range reads {
		path := strings.ReplaceAll(strings.SplitN(route, " ", 2)[1], "{id}", job.ID)
		before := impSnapshot(e.mnyEnv)
		auditBefore := e.int("SELECT count(*) FROM platform.admin_audit")
		cBefore := counted()
		r := e.call(tok, im.ID, "GET", path, "", nil)
		count(route, cBefore, !notMounted[route])
		want := 200
		switch {
		case notMounted[route]:
			want = 404
		case strings.HasPrefix(route, "GET /v1/m3/accounts"):
			want = 503
		}
		if r.Status != want {
			t.Errorf("%s under the window: %s, want %d", route, impWhy(r), want)
		}
		if want == 200 {
			servedReads++
		}
		// a read leaves everything as it was but for the audit log: a route that returns the user's content writes ONE content view first (decision 11), one that returns metadata or is not there writes none
		if d := impDiffExcept(before, impSnapshot(e.mnyEnv), "platform.admin_audit"); len(d) != 0 {
			t.Errorf("%s under the window changed %v", route, d)
		}
		wantRows := int64(0)
		if impContentReads[route] {
			wantRows = 1
		}
		if got := e.int("SELECT count(*) FROM platform.admin_audit") - auditBefore; got != wantRows {
			t.Errorf("%s under the window wrote %d audit row(s), want %d", route, got, wantRows)
		}
	}
	if servedReads < 6 {
		t.Fatalf("%d read routes were served: the instrument matched (almost) nothing", servedReads)
	}
	// the window counted every request that reached the middleware with the header, the refused writes included, and only those
	if len(uncounted) != 0 {
		t.Errorf("the window did not count as it should for %d request(s): %s", len(uncounted), strings.Join(uncounted, "; "))
	}
	if got := counted(); got != reached || reached != sent-int64(len(notMounted)) {
		t.Fatalf("the window counted %d request(s); the sweep sent %d, of which %d reached the middleware (the routes the mux answers by itself: %v)", got, sent, reached, notMounted)
	}

	// the control: the very same requests without the header, as the customer, are served and change the database (or say why they cannot)
	changed := 0
	for _, s := range specs {
		impCleanup(e)
		rq := s.prep(e)
		before := impSnapshot(e.mnyEnv)
		r := e.call(own, "", s.method(), rq.path, rq.ctype, rq.body, rq.hdr...)
		diff := impDiff(before, impSnapshot(e.mnyEnv))
		if s.control {
			if r.Status < 200 || r.Status > 299 {
				t.Errorf("control: %s without the header: %s, want it served", s.route, impWhy(r))
			}
			if len(diff) == 0 {
				t.Errorf("control: %s without the header changed nothing: the sweep above would prove nothing for it", s.route)
			} else {
				changed++
			}
			continue
		}
		if r.Status != s.status || len(diff) != 0 {
			t.Errorf("control: %s without the header: %s, changed %v; want %d and no change (%s)", s.route, impWhy(r), diff, s.status, s.why)
		}
	}
	if changed < 12 {
		t.Fatalf("the control changed the database through %d route(s), want at least 12 of the %d", changed, len(specs))
	}
	impInvariant(t, e.mnyEnv, "after the sweep")
}

// ---- the stores themselves, with a read-only context and a real database ------------------------------------------

type impStoreCase struct {
	name string // "jobs.Store.Cancel": the package and the key the guard check reports
	prep func(e *impEnv, sup *suppress.Store, set *usersettings.Store) func(ctx context.Context) error
}

func impStoreCases() []impStoreCase {
	T := impTarget
	mk := func(name string, prep func(e *impEnv) func(ctx context.Context) error) impStoreCase {
		return impStoreCase{name: name, prep: func(e *impEnv, _ *suppress.Store, _ *usersettings.Store) func(context.Context) error { return prep(e) }}
	}
	return []impStoreCase{
		mk("jobs.Store.CreateDraft", func(e *impEnv) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := e.jobs.CreateDraft(ctx, T, jobs.CreateReq{Module: "m1", Rows: jbsAddrs(2, "ro")})
				return err
			}
		}),
		mk("jobs.Store.Preview", func(e *impEnv) func(context.Context) error {
			j := e.create(T, "m1", 2)
			return func(ctx context.Context) error { _, err := e.jobs.Preview(ctx, T, j.ID); return err }
		}),
		mk("jobs.Store.Confirm", func(e *impEnv) func(context.Context) error {
			e.fund(T, "m1", 1000)
			j, p := e.previewed(T, "m1", 2)
			key := e.key()
			return func(ctx context.Context) error {
				_, err := e.jobs.Confirm(ctx, T, jobs.ConfirmReq{JobID: j.ID, Fingerprint: p.Fingerprint, Key: key})
				return err
			}
		}),
		mk("jobs.Store.DiscardDraft", func(e *impEnv) func(context.Context) error {
			j := e.create(T, "m1", 2)
			return func(ctx context.Context) error { _, err := e.jobs.DiscardDraft(ctx, T, j.ID); return err }
		}),
		mk("jobs.Store.Reopen", func(e *impEnv) func(context.Context) error {
			j, _ := e.previewed(T, "m1", 2)
			return func(ctx context.Context) error { _, err := e.jobs.Reopen(ctx, T, j.ID); return err }
		}),
		mk("jobs.Store.Cancel", func(e *impEnv) func(context.Context) error {
			j, _ := e.confirmed(T, "m1", 2)
			return func(ctx context.Context) error { _, err := e.jobs.Cancel(ctx, T, j.ID); return err }
		}),
		mk("jobs.Store.CancelBeforeStart", func(e *impEnv) func(context.Context) error {
			j, _ := e.confirmed(T, "m1", 2)
			return func(ctx context.Context) error { _, err := e.jobs.CancelBeforeStart(ctx, T, j.ID); return err }
		}),
		mk("jobs.Store.Pause", func(e *impEnv) func(context.Context) error {
			j := impScheduled(e, false)
			return func(ctx context.Context) error { _, err := e.jobs.Pause(ctx, T, j.ID); return err }
		}),
		mk("jobs.Store.PauseScheduled", func(e *impEnv) func(context.Context) error {
			j := impScheduled(e, false)
			return func(ctx context.Context) error { _, err := e.jobs.PauseScheduled(ctx, T, j.ID); return err }
		}),
		mk("jobs.Store.Resume", func(e *impEnv) func(context.Context) error {
			j := impScheduled(e, true)
			return func(ctx context.Context) error { _, err := e.jobs.Resume(ctx, T, j.ID); return err }
		}),
		mk("jobs.Store.ResumeScheduled", func(e *impEnv) func(context.Context) error {
			j := impScheduled(e, true)
			return func(ctx context.Context) error { _, err := e.jobs.ResumeScheduled(ctx, T, j.ID); return err }
		}),
		{name: "suppress.Store.Add", prep: func(e *impEnv, sup *suppress.Store, _ *usersettings.Store) func(context.Context) error {
			return func(ctx context.Context) error { _, _, err := sup.Add(ctx, T, "ro-store-add@example.test"); return err }
		}},
		{name: "suppress.Store.Remove", prep: func(e *impEnv, sup *suppress.Store, _ *usersettings.Store) func(context.Context) error {
			e.suppressFor(T, "ro-store-remove@example.test")
			return func(ctx context.Context) error {
				_, err := sup.Remove(ctx, T, "ro-store-remove@example.test")
				return err
			}
		}},
		{name: "suppress.Store.Import", prep: func(e *impEnv, sup *suppress.Store, _ *usersettings.Store) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := sup.Import(ctx, T, strings.NewReader("email\nro-store-import@example.test\n"), 10)
				return err
			}
		}},
		mk("suppress.Add", func(e *impEnv) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := suppress.Add(ctx, e.pool, T, "ro-fn-add@example.test", suppress.SourceManual)
				return err
			}
		}),
		mk("suppress.Remove", func(e *impEnv) func(context.Context) error {
			e.suppressFor(T, "ro-fn-remove@example.test")
			return func(ctx context.Context) error {
				_, err := suppress.Remove(ctx, e.pool, T, "ro-fn-remove@example.test")
				return err
			}
		}),
		mk("suppress.AddMany", func(e *impEnv) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := suppress.AddMany(ctx, e.pool, T, []string{"ro-many-1@example.test", "ro-many-2@example.test"}, suppress.SourceImport)
				return err
			}
		}),
		mk("suppress.ImportCSV", func(e *impEnv) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := suppress.ImportCSV(ctx, e.pool, T, strings.NewReader("email\nro-csv@example.test\n"), 10)
				return err
			}
		}),
		{name: "usersettings.Store.Set", prep: func(e *impEnv, _ *suppress.Store, set *usersettings.Store) func(context.Context) error {
			return func(ctx context.Context) error { _, err := set.Set(ctx, T, true); return err }
		}},
	}
}

// TestAdmin_ReadOnlyContextChangesNothingInAnyStoreAndAnyOtherContextDoes is the behavioural half of the store-layer guard against a real database: every write method of the job store, the suppression list (the
// store and the functions under it) and the settings, called with a read-only context, returns actor.ErrReadOnly and leaves the count and the checksum of every table of impTables as they were; the control is the same
// call, on a fresh fixture, with an ordinary context, which does what it says and changes the database. The cases are also held to the source: every method the guard check finds guarded has a case here and every case
// is a guarded method, so a writer that gains the guard without a test, or a test for a method that lost it, fails.
func TestAdmin_ReadOnlyContextChangesNothingInAnyStoreAndAnyOtherContextDoes(t *testing.T) {
	e := newImpEnv(t)
	sup, err := suppress.NewStore(e.pool)
	if err != nil {
		t.Fatal(err)
	}
	set, err := usersettings.New(e.pool)
	if err != nil {
		t.Fatal(err)
	}
	ro := actor.With(testCtx(t), actor.Info{ReadOnly: true, ImpersonationID: "00000000-0000-4000-8000-0000000000aa", AdminID: mnyAdminA})
	cases := impStoreCases()

	// the cases are the guarded methods of the three packages, by the syntax tree
	guarded := map[string]bool{}
	// the sources are found through the repository root the harness mounts (HARNESS_REPO_ROOT): the full harness runs the tests from a directory where "../../internal" does not exist (the first full run on this head)
	root := requireEnv(t, envRepoRoot)
	for pkg, dir := range map[string]string{"jobs": filepath.Join(root, "internal", "jobs"), "suppress": filepath.Join(root, "internal", "suppress"), "usersettings": filepath.Join(root, "internal", "usersettings")} {
		ms, err := guardcheck.Scan(dir, []string{"Store"}, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(ms) == 0 {
			t.Fatalf("%s: the scan found nothing", pkg)
		}
		for _, m := range ms {
			if m.Guarded {
				guarded[pkg+"."+m.Key] = true
			}
		}
	}
	named := map[string]bool{}
	for _, c := range cases {
		named[c.name] = true
		if !guarded[c.name] {
			t.Errorf("case %s is not a method that begins with the guard", c.name)
		}
	}
	for k := range guarded {
		if !named[k] {
			t.Errorf("%s begins with the guard and has no case in impStoreCases", k)
		}
	}
	if len(cases) < 18 {
		t.Fatalf("%d cases: the instrument matched (almost) nothing", len(cases))
	}

	changed := 0
	for _, c := range cases {
		impCleanup(e)
		call := c.prep(e, sup, set)
		before := impSnapshot(e.mnyEnv)
		if err := call(ro); !errors.Is(err, actor.ErrReadOnly) {
			t.Errorf("%s with a read-only context returned %v, want actor.ErrReadOnly", c.name, err)
		}
		if d := impDiff(before, impSnapshot(e.mnyEnv)); len(d) != 0 {
			t.Errorf("%s with a read-only context changed %v", c.name, d)
		}
		// the control: a fresh fixture, an ordinary context, the same call
		impCleanup(e)
		call = c.prep(e, sup, set)
		before = impSnapshot(e.mnyEnv)
		if err := call(testCtx(t)); err != nil {
			t.Errorf("control: %s with an ordinary context returned %v", c.name, err)
		}
		if d := impDiff(before, impSnapshot(e.mnyEnv)); len(d) == 0 {
			t.Errorf("control: %s with an ordinary context changed nothing: the refusal above proves nothing for it", c.name)
		} else {
			changed++
		}
	}
	if changed != len(cases) {
		t.Fatalf("the control changed the database through %d of %d cases", changed, len(cases))
	}
}
