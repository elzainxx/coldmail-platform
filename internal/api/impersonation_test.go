package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/adapters/m3"
	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/logging"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// VIEWING AS A USER (Phase 7 C7), over the real middleware and handlers and fakes of every store: the header is accepted only for the right administrator, at aal2, with the right open row; the request
// then acts as the target; and under it nothing that writes is reached, by the HTTP backstop and, below it, by the guard of each store (the stores' own tests, internal/jobs, internal/suppress,
// internal/usersettings, and tests/harness against a real database, hold that wall alone).

const (
	userAdm   = "ad0ad0ad-0000-4000-8000-0000000000a1" // an administrator (and so a user too)
	loginAdm  = "5e5e5e5e-5d3a-4c53-9f6e-2a1d7c4b8e91"
	userAdm2  = "ad0ad0ad-0000-4000-8000-0000000000a2" // another administrator
	loginAdm2 = "6f6f6f6f-5d3a-4c53-9f6e-2a1d7c4b8e92"
	impID1    = "1c1c1c1c-0000-4000-8000-000000000001" // the open row of userAdm, whose target is userA
	impID2    = "1c1c1c1c-0000-4000-8000-000000000002" // userAdm2's row, whose target is userB
	impEnded  = "1c1c1c1c-0000-4000-8000-0000000000ee" // a row that has ended
)

// fakeImp is the admin store as the middleware sees it: who is an administrator and which rows are open and whose, answering as the database does, with every question recorded.
type fakeImp struct {
	mu         sync.Mutex
	admins     map[string]bool
	rows       map[string]impRow // id -> row
	authErr    error
	resolveErr error
	asks       []string
	sessions   []string // the administrator session each ask carried in its context (admin.SessionFrom)

	// the audit of a look at content: the rows the database would hold (with the deduplication of five minutes by the fake's own clock), how often the middleware asked, and what to answer
	now        time.Time
	views      []impViewRow
	auditCalls int
	auditErr   error
	onAudit    func() // runs inside every ask, before it answers (a test reads what the stores had been asked by then)
}

type impRow struct{ admin, target string }

// impViewRow is one `content.impersonated_view` row as the fake database holds it.
type impViewRow struct {
	admin string
	v     admin.ImpersonatedView
	at    time.Time
}

func newFakeImp() *fakeImp {
	return &fakeImp{
		admins: map[string]bool{userAdm: true, userAdm2: true},
		rows:   map[string]impRow{impID1: {userAdm, userA}, impID2: {userAdm2, userB}},
		now:    t0,
	}
}

// AuditImpersonatedView answers as the database's statement does: a row unless the same look (administrator, window, route, target) is already on record inside the last five minutes of the fake's clock.
func (f *fakeImp) AuditImpersonatedView(ctx context.Context, adminID string, v admin.ImpersonatedView) error {
	f.mu.Lock()
	hook := f.onAudit
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auditCalls++
	f.asks = append(f.asks, "audit:"+adminID+":"+v.Route+":"+v.TargetID)
	f.sessions = append(f.sessions, "audit:"+admin.SessionFrom(ctx))
	if f.auditErr != nil {
		return f.auditErr
	}
	for _, row := range f.views {
		if row.admin == adminID && row.v == v && row.at.After(f.now.Add(-admin.ImpersonatedViewWindow)) {
			return nil
		}
	}
	f.views = append(f.views, impViewRow{adminID, v, f.now})
	return nil
}

// advance moves the fake database's clock.
func (f *fakeImp) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// written is how many audit rows the fake database holds.
func (f *fakeImp) written() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.views)
}

// asked is how many times the middleware asked for an audit row.
func (f *fakeImp) auditAsks() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.auditCalls
}

func (f *fakeImp) Authenticate(ctx context.Context, userID string) (admin.Admin, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, "authenticate:"+userID)
	f.sessions = append(f.sessions, "authenticate:"+admin.SessionFrom(ctx))
	if f.authErr != nil {
		return admin.Admin{}, f.authErr
	}
	if !f.admins[userID] {
		return admin.Admin{}, admin.ErrNotAdmin
	}
	return admin.Admin{ID: userID, DisplayName: "Ada"}, nil
}

func (f *fakeImp) ResolveImpersonation(ctx context.Context, adminID, id string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, "resolve:"+adminID+":"+id)
	f.sessions = append(f.sessions, "resolve:"+admin.SessionFrom(ctx))
	if f.resolveErr != nil {
		return "", false, f.resolveErr
	}
	if row, ok := f.rows[id]; ok && row.admin == adminID {
		return row.target, true, nil
	}
	return "", false, nil
}

func (f *fakeImp) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asks...)
}

func (f *fakeImp) resolves() int {
	n := 0
	for _, a := range f.asked() {
		if strings.HasPrefix(a, "resolve:") {
			n++
		}
	}
	return n
}

// impRig is the ordinary rig with a second API over the same fakes that was given an Impersonation.
type impRig struct {
	*rig
	imp *fakeImp
}

func newImpRig(t *testing.T) *impRig { return newImpRigWith(t, true) }

// newImpRigWith builds the rig; wired false builds the API with NO Impersonation (Deps.Impersonation nil).
func newImpRigWith(t *testing.T, wired bool) *impRig {
	t.Helper()
	base := newRig(t)
	base.res.users[loginAdm] = tenant.Tenant{UserID: userAdm, AuthUserID: loginAdm, Active: true}
	base.res.users[loginAdm2] = tenant.Tenant{UserID: userAdm2, AuthUserID: loginAdm2, Active: true}
	base.account.seedTwoUsers()
	logs := &syncBuf{}
	log, err := logging.New("debug", logs)
	if err != nil {
		t.Fatal(err)
	}
	fi := newFakeImp()
	deps := Deps{Service: base.store, Verifier: base.mint.Verifier(t), Resolver: base.res, Logger: log, Settings: base.settings, Account: base.account, Suppressions: base.supp, M3Accounts: base.m3, M3Gate: base.m3gate}
	if wired {
		deps.Impersonation = fi
	}
	a, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(httpapi.Deps{Logger: log, Pinger: pingOK{}, ReadyTimeout: time.Second, Now: func() time.Time { return t0 }, Mount: a.Mount}))
	t.Cleanup(srv.Close)
	cp := *base
	cp.api, cp.srv, cp.logs = a, srv, logs
	return &impRig{rig: &cp, imp: fi}
}

// aalToken is a legal token of the login at the assurance level ("" mints no aal claim).
func (r *impRig) aalToken(login, aal string) string {
	c := r.mint.Good(login)
	if aal != "" {
		c = c.With("aal", aal)
	}
	return r.mint.Mint(c)
}

// view sends the request as the login at aal2 with the header (id "" sends none).
func (r *impRig) view(login, id, method, path string, body []byte) (*http.Response, []byte) {
	r.t.Helper()
	q := req{method: method, path: path, token: r.aalToken(login, "aal2"), body: body}
	if body != nil {
		q.ctype = "application/json"
	}
	if id != "" {
		q.header = http.Header{"X-Impersonation": {id}}
	}
	return r.do(q)
}

// everyUserSeen is every user any fake was asked about, so that a test can say who the request acted as.
func (r *impRig) everyUserSeen() []string {
	var out []string
	for _, c := range r.store.seen() {
		out = append(out, c.User)
	}
	for _, c := range r.settings.seen() {
		out = append(out, c.User)
	}
	for _, c := range r.supp.seen() {
		out = append(out, c.User)
	}
	for _, c := range r.m3.seen() {
		out = append(out, c.User)
	}
	for _, c := range r.account.seen() {
		out = append(out, c.User)
	}
	r.m3.mu.Lock()
	out = append(out, r.m3.fors...)
	r.m3.mu.Unlock()
	return out
}

// anythingCalled says whether any fake store was reached at all.
func (r *impRig) anythingCalled() bool { return len(r.everyUserSeen()) != 0 }

func (r *impRig) resetFakes() {
	r.store.reset()
	r.settings.reset()
	r.supp.reset()
	r.m3.reset()
	r.account.reset()
}

func TestImpersonation_AValidHeaderMakesTheRequestTheTargetsAndTheSameRequestWithoutItIsTheAdministrators(t *testing.T) {
	r := newImpRig(t)
	resp, body := r.view(loginAdm, impID1, http.MethodGet, "/v1/jobs/"+jobIDA, nil)
	r.wantStatus(resp, body, http.StatusOK)
	if got := r.store.seen(); len(got) != 1 || got[0].Method != "Get" || got[0].User != userA {
		t.Fatalf("with the header the store was asked %v, want Get as the target %s", got, userA)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q on a viewed answer", resp.Header.Get("Cache-Control"))
	}
	// the control: the same request without the header is the administrator's own (the administrator as a user)
	r.store.reset()
	resp, body = r.view(loginAdm, "", http.MethodGet, "/v1/jobs/"+jobIDA, nil)
	r.wantStatus(resp, body, http.StatusOK)
	if got := r.store.seen(); len(got) != 1 || got[0].User != userAdm {
		t.Fatalf("without the header the store was asked %v, want Get as the administrator %s", got, userAdm)
	}
	if n := r.imp.resolves(); n != 1 {
		t.Errorf("the admin store was asked to resolve %d times, want once (the request with the header) and never for the one without", n)
	}
	// HEAD is a read: it is served under the header too
	r.store.reset()
	resp, _ = r.view(loginAdm, impID1, http.MethodHead, "/v1/jobs/"+jobIDA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("HEAD under the header = %d, want 200", resp.StatusCode)
	}
	if got := r.store.seen(); len(got) != 1 || got[0].User != userA {
		t.Errorf("HEAD under the header asked the store %v", got)
	}
}

func TestImpersonation_EveryFailedCheckIsTheSame403AndReachesNoStore(t *testing.T) {
	type mutate func(r *impRig)
	cases := []struct {
		name   string
		login  string
		aal    string
		header []string // the values of X-Impersonation; nil sends none (not a case)
		prep   mutate
		want   int
		code   string
	}{
		{"the row of another administrator", loginAdm, "aal2", []string{impID2}, nil, 403, "impersonation_invalid"},
		{"an id nobody has", loginAdm, "aal2", []string{"1c1c1c1c-0000-4000-8000-0000000000aa"}, nil, 403, "impersonation_invalid"},
		{"an id that is not a uuid", loginAdm, "aal2", []string{"not-an-id"}, nil, 403, "impersonation_invalid"},
		{"an empty header", loginAdm, "aal2", []string{""}, nil, 403, "impersonation_invalid"},
		{"the header given twice", loginAdm, "aal2", []string{impID1, impID1}, nil, 403, "impersonation_invalid"},
		{"a row that has ended (the store says no)", loginAdm, "aal2", []string{impEnded}, nil, 403, "impersonation_invalid"},
		{"a row whose window passed (the store says no)", loginAdm, "aal2", []string{impID1}, func(r *impRig) { delete(r.imp.rows, impID1) }, 403, "impersonation_invalid"},
		{"a caller that is not an administrator", loginA, "aal2", []string{impID1}, nil, 403, "impersonation_invalid"},
		{"an administrator at aal1", loginAdm, "aal1", []string{impID1}, nil, 403, "impersonation_invalid"},
		{"a token with no aal claim", loginAdm, "", []string{impID1}, nil, 403, "impersonation_invalid"},
		{"an administrator who was disabled a moment ago", loginAdm, "aal2", []string{impID1}, func(r *impRig) { r.imp.admins[userAdm] = false }, 403, "impersonation_invalid"},
		{"an administrator whose session the platform has no live row for (signed out, or never verified)", loginAdm, "aal2", []string{impID1}, func(r *impRig) { r.imp.authErr = admin.ErrNoSession }, 403, "impersonation_invalid"},
	}
	for _, c := range cases {
		r := newImpRig(t)
		r.imp.rows[impEnded] = impRow{userAdm2, userB} // an ended row is one the store does not resolve: here, one that is not this administrator's
		if c.prep != nil {
			c.prep(r)
		}
		q := req{method: http.MethodGet, path: "/v1/jobs/" + jobIDA, token: r.aalToken(c.login, c.aal), header: http.Header{"X-Impersonation": c.header}}
		resp, body := r.do(q)
		e := r.wantError(resp, body, c.want, c.code)
		if e.Message != messages[codeImpersonationInvalid] || e.Details != nil {
			t.Errorf("%s: message %q details %v, want the fixed message and no details", c.name, e.Message, e.Details)
		}
		if r.anythingCalled() {
			t.Errorf("%s: a store was reached (%v)", c.name, r.everyUserSeen())
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: no Cache-Control: no-store on the refusal", c.name)
		}
		// the legal twin of every case: the same administrator, at aal2, with their own open row, is served
		twin, tb := r.view(loginAdm, impID1, http.MethodGet, "/v1/jobs/"+jobIDA, nil)
		if c.prep == nil && twin.StatusCode != http.StatusOK {
			t.Errorf("%s: the legal twin was %d %s", c.name, twin.StatusCode, tb)
		}
	}
}

func TestImpersonation_ABearerThatFailsIsTheOrdinary401WhateverTheHeaderSays(t *testing.T) {
	r := newImpRig(t)
	for name, q := range map[string]req{
		"no token":         {method: http.MethodGet, path: "/v1/jobs", header: http.Header{"X-Impersonation": {impID1}}},
		"a forged one":     {method: http.MethodGet, path: "/v1/jobs", token: r.mint.Forged(r.mint.Good(loginAdm).With("aal", "aal2")), header: http.Header{"X-Impersonation": {impID1}}},
		"an unknown login": {method: http.MethodGet, path: "/v1/jobs", token: r.aalToken("0d0d0d0d-5d3a-4c53-9f6e-2a1d7c4b8e00", "aal2"), header: http.Header{"X-Impersonation": {impID1}}},
	} {
		resp, body := r.do(q)
		r.wantError(resp, body, http.StatusUnauthorized, "unauthenticated")
		if n := len(r.imp.asked()); n != 0 {
			t.Errorf("%s: the admin store was asked %d time(s) before the login was judged", name, n)
		}
	}
}

func TestImpersonation_ADatabaseFailureIsA500AndNeverARefusalOfTheHeader(t *testing.T) {
	for name, set := range map[string]func(*fakeImp){
		"the administrator check": func(f *fakeImp) { f.authErr = errors.New("connection reset by peer, password=hunter2") },
		"the row check":           func(f *fakeImp) { f.resolveErr = errors.New("connection reset by peer, password=hunter2") },
	} {
		r := newImpRig(t)
		set(r.imp)
		resp, body := r.view(loginAdm, impID1, http.MethodGet, "/v1/jobs/"+jobIDA, nil)
		r.wantError(resp, body, http.StatusInternalServerError, "internal_error")
		if strings.Contains(string(body), "hunter2") {
			t.Errorf("%s: the database's text reached the client: %s", name, body)
		}
		if r.anythingCalled() {
			t.Errorf("%s: a store was reached", name)
		}
	}
}

func TestImpersonation_AServiceNotWiredForItRefusesTheHeaderAndServesTheRestAsBefore(t *testing.T) {
	r := newImpRigWith(t, false)
	resp, body := r.view(loginAdm, impID1, http.MethodGet, "/v1/jobs/"+jobIDA, nil)
	r.wantError(resp, body, http.StatusForbidden, "impersonation_invalid")
	if r.anythingCalled() {
		t.Fatal("a store was reached by a request that carried the header, on a service with no Impersonation")
	}
	// the control: no header, the same service serves the administrator's own request
	resp, body = r.view(loginAdm, "", http.MethodGet, "/v1/jobs/"+jobIDA, nil)
	r.wantStatus(resp, body, http.StatusOK)
	// and a typed nil *admin.Store is nil, not a wired Impersonation
	var typed *admin.Store
	if a, err := New(Deps{Service: r.store, Verifier: r.mint.Verifier(t), Resolver: r.res, Impersonation: typed}); err != nil || a.imp != nil {
		t.Fatalf("a nil *admin.Store was kept as an Impersonation (err %v)", err)
	}
}

// TestImpersonation_EveryWriteRouteIsRefusedAndNoStoreIsCalled is the unit sweep of the HTTP backstop: for EVERY route of the table with a method other than GET, a request under a valid header is 403
// impersonation_read_only before any handler, and no fake store of any kind is called. The control: the same requests WITHOUT the header, as the administrator, reach the handlers.
func TestImpersonation_EveryWriteRouteIsRefusedAndNoStoreIsCalled(t *testing.T) {
	r := newImpRig(t)
	writes := 0
	for _, rt := range routes {
		if rt.method == http.MethodGet {
			continue
		}
		writes++
		path := concretePath(rt.pattern)
		r.resetFakes()
		// a body that would be valid for the route is not needed: the refusal comes before the body is read; a JSON object is sent so that a handler that was reached would have something to read
		resp, body := r.view(loginAdm, impID1, rt.method, path, []byte(`{}`))
		e := r.wantError(resp, body, http.StatusForbidden, "impersonation_read_only")
		if e.Message != messages[codeImpersonationReadOnly] || e.Details != nil {
			t.Errorf("%s %s: message %q details %v", rt.method, rt.pattern, e.Message, e.Details)
		}
		if r.anythingCalled() {
			t.Errorf("%s %s: a store was reached under a read-only view (%v)", rt.method, rt.pattern, r.everyUserSeen())
		}
		// the control: without the header the very same request is the administrator's own and reaches its handler: a store was called, or the answer is one only a handler gives (a 404 is told from the
		// router's by the store having been asked)
		r.resetFakes()
		resp, body = r.view(loginAdm, "", rt.method, path, []byte(`{}`))
		reached := r.anythingCalled() || (resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed)
		if !reached || strings.Contains(string(body), codeImpersonationReadOnly) {
			t.Errorf("control: %s %s without the header = %d %s (stores called: %v)", rt.method, rt.pattern, resp.StatusCode, body, r.everyUserSeen())
		}
	}
	if writes < 10 {
		t.Fatalf("swept %d write routes: the instrument matched (almost) nothing", writes)
	}
	// the other verbs on a route are the mux's: PUT on /v1/settings is a write route of the table; DELETE and PATCH are no route at all (405 before the middleware)
	r.resetFakes()
	resp, body := r.view(loginAdm, impID1, http.MethodDelete, "/v1/jobs/"+jobIDA, nil)
	r.wantError(resp, body, http.StatusMethodNotAllowed, "method_not_allowed")
}

// TestImpersonation_EveryReadRouteIsServedAsTheTarget: for every GET route, a request under a valid header is served, and every user any store was asked about is the TARGET; the control, the same request
// without the header as the administrator, is served as the administrator. Each route must have called at least one store (a route that reached none would make the check vacuous).
func TestImpersonation_EveryReadRouteIsServedAsTheTarget(t *testing.T) {
	r := newImpRig(t)
	reads := 0
	for _, rt := range routes {
		if rt.method != http.MethodGet {
			continue
		}
		reads++
		path := concretePath(rt.pattern)
		r.resetFakes()
		resp, body := r.view(loginAdm, impID1, rt.method, path, nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s under the header = %d %s, want it served", rt.pattern, resp.StatusCode, body)
			continue
		}
		seen := r.everyUserSeen()
		if len(seen) == 0 {
			t.Errorf("GET %s under the header reached no store: the check would be vacuous", rt.pattern)
		}
		for _, u := range seen {
			if u != userA {
				t.Errorf("GET %s under the header asked a store about %s, want only the target %s", rt.pattern, u, userA)
			}
		}
		r.resetFakes()
		resp, body = r.view(loginAdm, "", rt.method, path, nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("control: GET %s without the header = %d %s", rt.pattern, resp.StatusCode, body)
			continue
		}
		for _, u := range r.everyUserSeen() {
			if u != userAdm {
				t.Errorf("control: GET %s without the header asked a store about %s, want the administrator %s", rt.pattern, u, userAdm)
			}
		}
	}
	if reads < 8 {
		t.Fatalf("swept %d read routes: the instrument matched (almost) nothing", reads)
	}
}

func TestImpersonation_NothingOfItIsLoggedExceptWords(t *testing.T) {
	r := newImpRig(t)
	const canary = "7a7a7a7a-0000-4000-8000-c4a4a4a4a4a4"
	resp, body := r.do(req{method: http.MethodGet, path: "/v1/jobs", token: r.aalToken(loginAdm, "aal2"), header: http.Header{"X-Impersonation": {canary}}})
	r.wantError(resp, body, http.StatusForbidden, "impersonation_invalid")
	if strings.Contains(r.logs.String(), canary) || strings.Contains(string(body), canary) {
		t.Fatalf("the header's value was echoed: log %s body %s", r.logs.String(), body)
	}
	var found bool
	for _, l := range r.logs.lines(t) {
		if l["msg"] == "impersonation refused" && l["reason"] == whyImpRow {
			found = true
		}
	}
	if !found {
		t.Fatalf("the refusal was not logged with its word: %s", r.logs.String())
	}
	// the control: the log reader sees a refusal of another kind too
	r.logs.b.Reset()
	r.do(req{method: http.MethodGet, path: "/v1/jobs", token: r.aalToken(loginAdm, "aal1"), header: http.Header{"X-Impersonation": {impID1}}})
	if !strings.Contains(r.logs.String(), whyImpNoMFA) {
		t.Fatalf("an aal1 refusal was not logged with its word: %s", r.logs.String())
	}
}

// ---- the mapping of the two codes ------------------------------------------------------------------------------------

// impersonationMappingTable is the three codes of Phase 7 C7 with the error that makes each, for the document test (docs_test.go reads codes and statuses from the mapping tables).
func impersonationMappingTable() []mapping {
	return []mapping{
		{"actor.ErrReadOnly", fmt.Errorf("jobs.cancel: %w", actor.ErrReadOnly), 403, "impersonation_read_only", nil},
		{"the header is not accepted", errImpersonationInvalid, 403, "impersonation_invalid", nil},
		{"the audit row of a view could not be written", errAuditUnavailable, 503, "audit_unavailable", nil},
	}
}

func TestImpersonation_TheTwoErrorsAreMappedByTheOneFunction(t *testing.T) {
	for _, m := range impersonationMappingTable() {
		p := classify(m.err)
		if p.status != m.status || p.code != m.code || !p.expected || p.details != nil {
			t.Errorf("%s: classify = %+v, want %d %s expected with no details", m.name, p, m.status, m.code)
		}
	}
	// a write refused by module 3's account layer is wrapped by the account routes' own marker: the refusal still wins
	if p := classify(m3Err(actor.ErrReadOnly, true)); p.code != "impersonation_read_only" || p.status != 403 {
		t.Errorf("a read-only refusal inside the module 3 marker was mapped to %+v", p)
	}
	// the controls: other errors are not mistaken for them
	for _, e := range []error{jobs.ErrNotFound, errors.New("read only"), errors.New("impersonation")} {
		if p := classify(e); strings.HasPrefix(p.code, "impersonation_") {
			t.Errorf("%v was mapped to %s", e, p.code)
		}
	}
	// both codes have the fixed messages of the table, none of which names an internal word
	for _, c := range []string{"impersonation_read_only", "impersonation_invalid", "audit_unavailable"} {
		if messages[c] == "" || strings.Contains(strings.ToLower(messages[c]), "aal") || strings.Contains(strings.ToLower(messages[c]), "token") {
			t.Errorf("message of %s is %q", c, messages[c])
		}
	}
}

// TestImpersonation_AStoreRefusalIsA403WithTheFixedMessage: a store that returns actor.ErrReadOnly (as every real store does for a read-only context) is answered through classify like the backstop's own refusal.
func TestImpersonation_AStoreRefusalIsA403WithTheFixedMessage(t *testing.T) {
	r := newRig(t)
	r.store.fail["Get"] = fmt.Errorf("jobs.get: %w", actor.ErrReadOnly)
	resp, body := r.get(loginA, "/v1/jobs/"+jobIDA)
	e := r.wantError(resp, body, http.StatusForbidden, "impersonation_read_only")
	if e.Message != messages[codeImpersonationReadOnly] || strings.Contains(string(body), "jobs.get") {
		t.Fatalf("the store's error text reached the client: %s", body)
	}
}

// ---- module 3's account calls under a read-only context --------------------------------------------------------------

func readOnlyRequest(method, target, body string) (*http.Request, *httptest.ResponseRecorder) {
	rq := httptest.NewRequest(method, target, strings.NewReader(body))
	rq = rq.WithContext(actor.With(rq.Context(), actor.Info{ReadOnly: true, ImpersonationID: impID1, AdminID: userAdm}))
	if body != "" {
		rq.Header.Set("Content-Type", "application/json")
	}
	return rq, httptest.NewRecorder()
}

const validAccountBody = `{"smtp_host":"smtp.example.test","smtp_username":"u@example.test","smtp_secret":"pw-canary-canary","from_address":"u@example.test"}`

// TestImpersonation_TheModule3WritesRefuseAtTheHandlersHelperBeforeAClientIsBuilt: the first wall of the account routes. The four write handlers are called directly (so that the HTTP backstop is not the
// thing that answers) with a read-only context and a body that is valid; each answers 403 impersonation_read_only and module 3's client was never built, let alone called.
func TestImpersonation_TheModule3WritesRefuseAtTheHandlersHelperBeforeAClientIsBuilt(t *testing.T) {
	r := newRig(t)
	p := principal{UserID: userA}
	for _, c := range []struct {
		name   string
		handle func(*API, http.ResponseWriter, *http.Request, principal)
		target string
		body   string
		id     string
	}{
		{"add", (*API).addM3Account, "/v1/m3/accounts", validAccountBody, ""},
		{"test", (*API).testM3Account, "/v1/m3/accounts/" + acctA1 + "/test", "", acctA1},
		{"bulk", (*API).bulkM3Accounts, "/v1/m3/accounts/bulk", `{"accounts":[` + validAccountBody + `]}`, ""},
		{"remove", (*API).removeM3Account, "/v1/m3/accounts/" + acctA1 + "/remove", "", acctA1}, // last: the fake forgets an account that was removed
	} {
		name := c.name
		r.m3.reset()
		rq, rec := readOnlyRequest(http.MethodPost, c.target, c.body)
		if c.id != "" {
			rq.SetPathValue("id", c.id)
		}
		c.handle(r.api, rec, rq, p)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"impersonation_read_only"`) {
			t.Errorf("%s: %d %s, want 403 impersonation_read_only", name, rec.Code, rec.Body.String())
		}
		if got := r.m3.seen(); len(got) != 0 || len(r.m3.fors) != 0 {
			t.Errorf("%s: module 3's client was built or called (%v, %v)", name, r.m3.fors, got)
		}
		// the control: the same call with a writable context is served by the same handler
		r.m3.reset()
		rq, rec = readOnlyRequest(http.MethodPost, c.target, c.body)
		rq = rq.WithContext(context.Background())
		if c.body != "" {
			rq.Header.Set("Content-Type", "application/json")
		}
		if c.id != "" {
			rq.SetPathValue("id", c.id)
		}
		c.handle(r.api, rec, rq, p)
		if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
			t.Errorf("control: %s with a writable context = %d %s", name, rec.Code, rec.Body.String())
		}
		if len(r.m3.seen()) == 0 {
			t.Errorf("control: %s with a writable context never reached module 3", name)
		}
	}
}

// TestImpersonation_TheModule3ClientRefusesItsWritesAtItsOwnLayer: the second wall. A client taken from the API's helper (whatever M3Accounts built it) refuses the four write calls for a read-only context before
// they reach the module, and passes the list through; a client that is already guarded is not wrapped twice.
func TestImpersonation_TheModule3ClientRefusesItsWritesAtItsOwnLayer(t *testing.T) {
	r := newRig(t)
	rq, _ := readOnlyRequest(http.MethodGet, "/v1/m3/accounts", "")
	c, ok := r.api.m3Client(httptest.NewRecorder(), rq, principal{UserID: userA})
	if !ok {
		t.Fatal("the helper gave no client")
	}
	ro := rq.Context()
	for name, call := range map[string]func() error{
		"CreateAccount":   func() error { _, err := c.CreateAccount(ro, m3.NewAccount{SMTPHost: "h"}); return err },
		"TestAccount":     func() error { _, err := c.TestAccount(ro, acctA1, false); return err },
		"BulkAddAccounts": func() error { _, err := c.BulkAddAccounts(ro, []m3.NewAccount{{SMTPHost: "h"}}); return err },
		"DeleteAccount":   func() error { return c.DeleteAccount(ro, acctA1) },
	} {
		if err := call(); !errors.Is(err, actor.ErrReadOnly) {
			t.Errorf("%s with a read-only context returned %v, want actor.ErrReadOnly", name, err)
		}
	}
	if got := r.m3.seen(); len(got) != 0 {
		t.Fatalf("module 3 was called by a read-only context: %v", got)
	}
	if _, err := c.ListAccounts(ro, ""); err != nil {
		t.Errorf("the list was refused in a read-only context: %v", err)
	}
	// the control: the same four calls with a writable context reach the module
	for name, call := range map[string]func() error{
		"CreateAccount": func() error {
			_, err := c.CreateAccount(context.Background(), m3.NewAccount{SMTPHost: "h"})
			return err
		},
		"TestAccount": func() error { _, err := c.TestAccount(context.Background(), acctA1, false); return err },
		"BulkAddAccounts": func() error {
			_, err := c.BulkAddAccounts(context.Background(), []m3.NewAccount{{SMTPHost: "h"}})
			return err
		},
		"DeleteAccount": func() error { return c.DeleteAccount(context.Background(), acctA1) },
	} {
		if err := call(); errors.Is(err, actor.ErrReadOnly) {
			t.Errorf("control: %s with a writable context was refused as read-only", name)
		}
	}
	if got := r.m3.seen(); len(got) != 5 { // the list and the four writes
		t.Errorf("module 3 saw %d call(s) from the writable context and the list, want 5: %v", len(got), got)
	}
	if again := guardM3(c); fmt.Sprintf("%T", again) != fmt.Sprintf("%T", c) {
		t.Errorf("a guarded client was wrapped again: %T", again)
	}
	if guardM3(nil) != nil {
		t.Error("guardM3(nil) is not nil")
	}
}

// TestImpersonation_EveryStoreRefusalOfAWriteIsTheSame403: the second wall answers through the same mapping as the first. For each write route, the store behind it (a fake that answers as every real store does inside a
// read-only context: actor.ErrReadOnly) is asked, as an ordinary user with no header, and the answer is 403 impersonation_read_only with the fixed message and nothing of the store's text. The route is reached (the
// store was called once), and the control is the same request with the store answering normally.
func TestImpersonation_EveryStoreRefusalOfAWriteIsTheSame403(t *testing.T) {
	fp := strings.Repeat("a", 64)
	const jsonType, csvType = "application/json", "text/csv"
	type routeCase struct {
		name          string
		method, path  string
		ctype         string
		body          string
		header        http.Header
		failOn        func(r *rig, err error) // makes the store behind the route answer err
		calledThrough func(r *rig) int        // how many times the store behind the route was called
	}
	jobFail := func(method string) func(r *rig, err error) {
		return func(r *rig, err error) { r.store.fail[method] = err }
	}
	jobCalls := func(r *rig) int { return len(r.store.seen()) }
	cases := []routeCase{
		{"create", "POST", "/v1/jobs", jsonType, `{"module":"m1","rows":[{"email":"a@example.test"}]}`, nil, jobFail("CreateDraft"), jobCalls},
		{"preview", "POST", "/v1/jobs/" + jobIDA + "/preview", "", "", nil, jobFail("Preview"), jobCalls},
		{"confirm", "POST", "/v1/jobs/" + jobIDA + "/confirm", jsonType, `{"fingerprint":"` + fp + `"}`, http.Header{"Idempotency-Key": {"k-1"}}, jobFail("Confirm"), jobCalls},
		{"discard", "POST", "/v1/jobs/" + jobIDA + "/discard", "", "", nil, jobFail("DiscardDraft"), jobCalls},
		{"reopen", "POST", "/v1/jobs/" + jobIDA + "/reopen", "", "", nil, jobFail("Reopen"), jobCalls},
		{"cancel", "POST", "/v1/jobs/" + jobIDA + "/cancel", "", "", nil, jobFail("Cancel"), jobCalls},
		{"pause", "POST", "/v1/jobs/" + jobIDA + "/pause", "", "", nil, jobFail("Pause"), jobCalls},
		{"resume", "POST", "/v1/jobs/" + jobIDA + "/resume", "", "", nil, jobFail("Resume"), jobCalls},
		{"settings", "PUT", "/v1/settings", jsonType, `{"vendor_fallback_opt_out":true}`, nil,
			func(r *rig, err error) { r.settings.mu.Lock(); r.settings.fail = err; r.settings.mu.Unlock() },
			func(r *rig) int { return len(r.settings.seen()) }},
		{"suppression add", "POST", "/v1/suppressions", jsonType, `{"email":"x@example.test"}`, nil,
			func(r *rig, err error) { r.supp.fail["Add"] = err }, func(r *rig) int { return len(r.supp.seen()) }},
		{"suppression remove", "POST", "/v1/suppressions/remove", jsonType, `{"email":"x@example.test"}`, nil,
			func(r *rig, err error) { r.supp.fail["Remove"] = err }, func(r *rig) int { return len(r.supp.seen()) }},
		{"suppression import", "POST", "/v1/suppressions/import", csvType, "email\nx@example.test\n", nil,
			func(r *rig, err error) { r.supp.fail["Import"] = err }, func(r *rig) int { return len(r.supp.seen()) }},
		{"module 3 add", "POST", "/v1/m3/accounts", jsonType, validAccountBody, nil,
			func(r *rig, err error) { r.m3.fail["CreateAccount"] = err }, func(r *rig) int { return len(r.m3.seen()) }},
		{"module 3 bulk", "POST", "/v1/m3/accounts/bulk", jsonType, `{"accounts":[` + validAccountBody + `]}`, nil,
			func(r *rig, err error) { r.m3.fail["BulkAddAccounts"] = err }, func(r *rig) int { return len(r.m3.seen()) }},
		{"module 3 test", "POST", "/v1/m3/accounts/" + acctA1 + "/test", "", "", nil,
			func(r *rig, err error) { r.m3.fail["TestAccount"] = err }, func(r *rig) int { return len(r.m3.seen()) }},
		{"module 3 remove", "POST", "/v1/m3/accounts/" + acctA1 + "/remove", "", "", nil,
			func(r *rig, err error) { r.m3.fail["DeleteAccount"] = err }, func(r *rig) int { return len(r.m3.seen()) }},
	}
	for _, c := range cases {
		r := newRig(t)
		secret := fmt.Errorf("store.write: %w (a text that must not travel: pw-canary-canary)", actor.ErrReadOnly)
		c.failOn(r, secret)
		resp, body := r.do(req{method: c.method, path: c.path, token: r.token(loginA), ctype: c.ctype, body: []byte(c.body), header: c.header})
		e := r.wantError(resp, body, http.StatusForbidden, "impersonation_read_only")
		if e.Message != messages[codeImpersonationReadOnly] || e.Details != nil || strings.Contains(string(body), "pw-canary") || strings.Contains(string(body), "store.write") {
			t.Errorf("%s: message %q details %v body %s", c.name, e.Message, e.Details, body)
		}
		if n := c.calledThrough(r); n < 1 {
			t.Errorf("%s: the store behind the route was never reached", c.name)
		}
		// the control: the same request with the store answering normally is not this refusal
		r2 := newRig(t)
		resp, body = r2.do(req{method: c.method, path: c.path, token: r2.token(loginA), ctype: c.ctype, body: []byte(c.body), header: c.header})
		if resp.StatusCode == http.StatusForbidden && strings.Contains(string(body), "impersonation_read_only") {
			t.Errorf("control: %s with a store that answers normally was refused as read-only: %s", c.name, body)
		}
	}
}

// A view as a user is an administrator's act like any other: the session of the administrator's token (its session_id claim) is carried in the context of every question the middleware asks the admin store
// (Authenticate, ResolveImpersonation, AuditImpersonatedView), because that store asks the database for the session's live row. A token with no session claim carries none, and the store then refuses it.
func TestImpersonation_TheSessionOfTheAdministratorsTokenReachesEveryQuestionOfTheAdminStore(t *testing.T) {
	r := newImpRig(t)
	const sid = "5e55e550-0000-4000-8000-0000000000a9"
	tok := r.mint.Mint(r.mint.Good(loginAdm).With("aal", "aal2", "session_id", sid))
	resp, body := r.do(req{method: http.MethodGet, path: "/v1/jobs/" + jobIDA + "/results", token: tok, header: http.Header{"X-Impersonation": {impID1}}})
	_ = body
	if resp.StatusCode == http.StatusForbidden {
		t.Fatalf("the legal view was refused: %d %s", resp.StatusCode, body)
	}
	r.imp.mu.Lock()
	got := append([]string(nil), r.imp.sessions...)
	r.imp.mu.Unlock()
	want := map[string]bool{"authenticate:" + sid: false, "resolve:" + sid: false}
	for _, g := range got {
		if _, ok := want[g]; ok {
			want[g] = true
		} else if strings.HasSuffix(g, ":") {
			t.Errorf("a question of the admin store carried no session: %q (all: %v)", g, got)
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("the admin store was never asked %q (asked: %v)", k, got)
		}
	}
	// the control: a token with no session claim carries none, so a real store would refuse it (the fake records what it was given)
	r2 := newImpRig(t)
	r2.view(loginAdm, impID1, http.MethodGet, "/v1/jobs/"+jobIDA, nil)
	r2.imp.mu.Lock()
	defer r2.imp.mu.Unlock()
	if len(r2.imp.sessions) == 0 || r2.imp.sessions[0] != "authenticate:" {
		t.Errorf("a token with no session claim: the admin store was asked with %v, want an empty session", r2.imp.sessions)
	}
}
