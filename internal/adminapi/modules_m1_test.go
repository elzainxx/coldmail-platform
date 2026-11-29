package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/modops"
)

// The HTTP layer of module 1's read-only view, over a fake store: the shape of the answer, the quarantine list derived from the nodes, the closed errors (a missing install step is `module_unconfigured`, a real
// fault is a 500 that says nothing), that only GET exists, and that a caller the middleware refuses never reaches the store. The real function, the real rows and the admin check inside the transaction are the
// harness's (TestM1LiveNodes_* and TestAdmin_M1Nodes_*).

type fakeM1Nodes struct {
	calls   int
	adminID string
	nodes   []admin.M1Node
	err     error
}

func (f *fakeM1Nodes) M1Nodes(_ context.Context, adminID string) ([]admin.M1Node, error) {
	f.calls++
	f.adminID = adminID
	return f.nodes, f.err
}

func newM1Rig(t *testing.T, src M1NodeSource) *rig {
	t.Helper()
	m := authtest.NewHS256(t)
	adm := &fakeAdmins{}
	a, err := New(Deps{Verifier: m.Verifier(t), Resolver: fakeResolver{}, Admins: adm, Store: &admin.Store{}, M1Nodes: src})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	return &rig{t: t, m: m, api: a, admins: adm, mux: mux}
}

func m1Tok(r *rig) string {
	return r.m.Mint(r.m.Good(adminLogin).With("aal", "aal2", "session_id", liveSession))
}

var m1Now = time.Date(2026, 11, 20, 13, 30, 0, 0, time.UTC)

func m1Label(s string) *string { return &s }

func m1Fleet() []admin.M1Node {
	yes, no := true, false
	return []admin.M1Node{
		{ID: "node-a", Label: m1Label("Frankfurt 1"), Status: "active", Enabled: true, Port25Open: &yes, CreatedAt: m1Now, RegisteredAt: &m1Now, Promoted: true,
			LastAudit: &admin.M1Audit{At: m1Now, OK: true, FailedChecks: []string{}},
			Warmup:    &admin.M1Warmup{WindowStart: m1Now, Used: 12, Cap: 50, UpdatedAt: m1Now, Current: true}},
		{ID: "node-b", Status: "quarantined", Enabled: true, Port25Open: &no, CreatedAt: m1Now,
			LastAudit: &admin.M1Audit{At: m1Now, OK: false, FailedChecks: []string{"dns", "ptr"}}},
		{ID: "node-c", Status: "provisioning", Enabled: true, CreatedAt: m1Now},
		{ID: "node-d", Status: "recovering", Enabled: true, CreatedAt: m1Now, LastAudit: &admin.M1Audit{At: m1Now, OK: true, FailedChecks: []string{}}},
	}
}

func m1DecodeObj(t *testing.T, rec *httptest.ResponseRecorder) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("not a JSON object: %s (%v)", rec.Body.String(), err)
	}
	return m
}

// TestM1Nodes_AnswersTheNodesTheQuarantineListAndWhatTheScreenCannotDo: the administrator at aal2 gets the nodes in the store's order, the quarantine list derived from their status (quarantined and recovering, not
// provisioning or active), `editable: false` and the note; the store is asked once, for THIS administrator; the answer is JSON and never cached. The paired control is the all-active fleet, whose quarantine list is
// empty (not missing, not null).
func TestM1Nodes_AnswersTheNodesTheQuarantineListAndWhatTheScreenCannotDo(t *testing.T) {
	src := &fakeM1Nodes{nodes: m1Fleet()}
	r := newM1Rig(t, src)
	rec := r.do(http.MethodGet, "/v1/admin/modules/m1/nodes?source=database", m1Tok(r))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("content type %q, cache control %q", ct, rec.Header().Get("Cache-Control"))
	}
	if src.calls != 1 || src.adminID != adminLogin {
		t.Fatalf("the store was asked %d time(s) for %q, want once for the administrator %q", src.calls, src.adminID, adminLogin)
	}
	var body struct {
		Nodes       []admin.M1Node `json:"nodes"`
		Quarantined []string       `json:"quarantined"`
		Editable    *bool          `json:"editable"`
		Note        string         `json:"note"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Nodes) != 4 || body.Nodes[0].ID != "node-a" || body.Nodes[3].ID != "node-d" {
		t.Fatalf("nodes = %+v, want the four in the store's order", body.Nodes)
	}
	if want := []string{"node-b", "node-d"}; !reflect.DeepEqual(body.Quarantined, want) {
		t.Fatalf("quarantined = %v, want %v (quarantined and recovering; not provisioning, not active)", body.Quarantined, want)
	}
	if body.Editable == nil || *body.Editable || body.Note != modops.M1Note {
		t.Fatalf("editable %v note %q: want editable false and the module 1 note", body.Editable, body.Note)
	}
	if a := body.Nodes[1].LastAudit; a == nil || a.OK || !reflect.DeepEqual(a.FailedChecks, []string{"dns", "ptr"}) {
		t.Fatalf("the quarantined node's audit = %+v", a)
	}
	if body.Nodes[2].LastAudit != nil || body.Nodes[2].Warmup != nil {
		t.Fatalf("a node with no audit and no window must say null for both: %+v", body.Nodes[2])
	}
	// the control: nothing quarantined is an empty list
	src2 := &fakeM1Nodes{nodes: m1Fleet()[:1]}
	r2 := newM1Rig(t, src2)
	got := m1DecodeObj(t, r2.do(http.MethodGet, "/v1/admin/modules/m1/nodes?source=database", m1Tok(r2)))
	if string(got["quarantined"]) != "[]" {
		t.Fatalf("control: an all-active fleet has quarantined = %s, want []", got["quarantined"])
	}
}

// TestM1Nodes_NoNodeIsAnEmptyListNotNull: a module 1 with no node answers `nodes: []` and `quarantined: []` (a screen must never have to treat null as empty), still `editable: false` with the note. The paired
// control is a store that returns nil, which must read the same.
func TestM1Nodes_NoNodeIsAnEmptyListNotNull(t *testing.T) {
	for name, nodes := range map[string][]admin.M1Node{"an empty list": {}, "nil": nil} {
		r := newM1Rig(t, &fakeM1Nodes{nodes: nodes})
		rec := r.do(http.MethodGet, "/v1/admin/modules/m1/nodes?source=database", m1Tok(r))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		if want := `{"nodes":[],"quarantined":[],"editable":false,"note":"` + modops.M1Note + `"}`; strings.TrimSpace(rec.Body.String()) != want {
			t.Fatalf("%s: body %s, want %s", name, rec.Body.String(), want)
		}
	}
}

// TestM1Nodes_TheAnswerHoldsNoAddressTokenOrAuditText: whatever a node row holds, the answer's text carries none of the words that would mean a base address, a token, a credential or an audit's own message: the
// type has no member for them (the audit's checks are a closed set of words) and the test looks at the bytes. The paired control hands the same check a body that does carry one, which must be flagged.
func TestM1Nodes_TheAnswerHoldsNoAddressTokenOrAuditText(t *testing.T) {
	r := newM1Rig(t, &fakeM1Nodes{nodes: m1Fleet()})
	body := strings.ToLower(r.do(http.MethodGet, "/v1/admin/modules/m1/nodes?source=database", m1Tok(r)).Body.String())
	bad := []string{"base_url", "baseurl", "http://", "https://", "token", "secret", "password", "credential", "authorization", "current_host_ip", "warnings", "bearer"}
	for _, w := range bad {
		if strings.Contains(body, w) {
			t.Errorf("the answer contains %q", w)
		}
	}
	leak := `{"nodes":[{"id":"n","base_url":"https://user:pw@10.0.0.5"}]}`
	hit := false
	for _, w := range bad {
		if strings.Contains(strings.ToLower(leak), w) {
			hit = true
		}
	}
	if !hit {
		t.Fatal("control: a body with a base_url was not flagged: the check cannot fail")
	}
}

// TestM1Nodes_TheInstallStepNotRunIsModuleUnconfiguredAndARealFaultIsASilent500: the closed sentinel is 503 `module_unconfigured` naming the module (and the step's own words are in the document, not the answer); a
// database failure with secret-looking text is a 500 `internal_error` whose body carries none of it, and a store that says the admin was disabled is 403 `forbidden`. The paired control is the success above.
func TestM1Nodes_TheInstallStepNotRunIsModuleUnconfiguredAndARealFaultIsASilent500(t *testing.T) {
	for _, c := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"step 3b not run", admin.ErrM1NodesUnavailable, 503, "module_unconfigured"},
		{"the sentinel wrapped", errors.Join(errors.New("x"), admin.ErrM1NodesUnavailable), 503, "module_unconfigured"},
		{"a real fault", errors.New("could not connect to postgres://platform_app:hunter2@db:5432/platform"), 500, "internal_error"},
		{"the admin was disabled a moment ago", admin.ErrNotAdmin, 403, "forbidden"},
	} {
		r := newM1Rig(t, &fakeM1Nodes{err: c.err})
		rec := r.do(http.MethodGet, "/v1/admin/modules/m1/nodes?source=database", m1Tok(r))
		if rec.Code != c.status || code(t, rec) != c.code {
			t.Errorf("%s: %d %q, want %d %q (%s)", c.name, rec.Code, code(t, rec), c.status, c.code, rec.Body.String())
		}
		if b := rec.Body.String(); strings.Contains(b, "hunter2") || strings.Contains(b, "postgres://") || strings.Contains(b, "m1_nodes") || strings.Contains(b, "42883") {
			t.Errorf("%s: the answer carries internal text: %s", c.name, b)
		}
	}
	r := newM1Rig(t, &fakeM1Nodes{err: admin.ErrM1NodesUnavailable})
	var env struct {
		Error struct {
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(r.do(http.MethodGet, "/v1/admin/modules/m1/nodes?source=database", m1Tok(r)).Body.Bytes(), &env)
	if env.Error.Details["module"] != "m1" || len(env.Error.Details) != 1 {
		t.Fatalf("details = %v, want exactly module = m1", env.Error.Details)
	}
}

// TestM1LegacyView_StillAnswersAndNeedsNoOperatorKey: the Phase 7 database view is superseded by module 1's operator API (the same route without `?source=database`), and it still answers, additively: on a
// platform with NO operator key (nothing of module 1 is configured here) the administrator at aal2 gets the legacy shape (`nodes`, `quarantined`, `editable: false`, the note that says it is the database view)
// from the store, and the same route without the parameter says `module_unconfigured`. The paired control is a source value the route does not know, which is a refusal, and a verb that is not GET, which is a 405.
func TestM1LegacyView_StillAnswersAndNeedsNoOperatorKey(t *testing.T) {
	src := &fakeM1Nodes{nodes: m1Fleet()}
	r := newM1Rig(t, src) // no Modules: no module is configured
	rec := r.do(http.MethodGet, "/v1/admin/modules/m1/nodes?source=database", m1Tok(r))
	if rec.Code != http.StatusOK {
		t.Fatalf("the legacy view with no operator key: %d %s", rec.Code, rec.Body.String())
	}
	got := m1DecodeObj(t, rec)
	for _, k := range []string{"nodes", "quarantined", "editable", "note"} {
		if _, ok := got[k]; !ok {
			t.Errorf("the legacy answer lacks %q: %s", k, rec.Body.String())
		}
	}
	if string(got["editable"]) != "false" || !strings.Contains(string(got["note"]), "database view") {
		t.Errorf("the legacy answer says editable %s, note %s", got["editable"], got["note"])
	}
	if src.calls != 1 {
		t.Fatalf("the store was asked %d time(s), want once", src.calls)
	}
	// the same route without the parameter is the operator API: with no key it is unconfigured, and the store is not asked
	rec = r.do(http.MethodGet, "/v1/admin/modules/m1/nodes", m1Tok(r))
	if rec.Code != http.StatusServiceUnavailable || code(t, rec) != "module_unconfigured" || src.calls != 1 {
		t.Fatalf("the operator list with no key: %d %q (store asked %d times), want 503 module_unconfigured and the store untouched", rec.Code, code(t, rec), src.calls)
	}
	// the control
	if rec := r.do(http.MethodGet, "/v1/admin/modules/m1/nodes?source=elsewhere", m1Tok(r)); rec.Code != http.StatusBadRequest || code(t, rec) != "validation_failed" {
		t.Errorf("control: an unknown source: %d %q, want 400 validation_failed", rec.Code, code(t, rec))
	}
	if rec := r.do(http.MethodDelete, "/v1/admin/modules/m1/nodes?source=database", m1Tok(r)); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("control: DELETE on the node list = %d, want 405", rec.Code)
	}
}

// TestM1Nodes_ACallerTheMiddlewareRefusesNeverReachesTheStoreOrTheModule: a plain user, an administrator on aal1 and a request with no token are refused before the store (the legacy view) and before any module call, on
// every route of module 1; the administrator at aal2 is the paired control and reaches the store. The route table lists every row of the group.
func TestM1Nodes_ACallerTheMiddlewareRefusesNeverReachesTheStoreOrTheModule(t *testing.T) {
	src := &fakeM1Nodes{nodes: m1Fleet()}
	r := newM1Rig(t, src)
	var mine []route
	for _, rt := range allRoutes() {
		if strings.HasPrefix(rt.pattern, "/v1/admin/modules/m1/") {
			mine = append(mine, rt)
		}
	}
	if len(mine) != len(modulesM1Routes) || len(mine) < 8 {
		t.Fatalf("found %d module 1 routes in the table, want the %d of modulesM1Routes (and at least 8)", len(mine), len(modulesM1Routes))
	}
	for _, rt := range mine {
		p := concretePath(rt.pattern)
		for name, bearer := range map[string]string{
			"no token":           "",
			"a plain user, aal2": r.m.Mint(r.m.Good(plainLogin).With("aal", "aal2")),
			"an admin on aal1":   r.m.Mint(r.m.Good(adminLogin).With("aal", "aal1")),
		} {
			if rec := r.do(rt.method, p+"?source=database", bearer); rec.Code != 401 && rec.Code != 403 {
				t.Errorf("%s %s as %s = %d, want a refusal", rt.method, rt.pattern, name, rec.Code)
			}
		}
	}
	if src.calls != 0 {
		t.Fatalf("the store was asked %d time(s) by requests that must never reach it", src.calls)
	}
	if rec := r.do(http.MethodGet, "/v1/admin/modules/m1/nodes?source=database", m1Tok(r)); rec.Code != http.StatusOK || src.calls != 1 {
		t.Fatalf("control: GET as the administrator at aal2 = %d, store asked %d time(s), want 200 and once", rec.Code, src.calls)
	}
	have := map[string]bool{}
	for _, route := range Routes() {
		have[route] = true
	}
	for _, want := range []string{
		"GET /v1/admin/modules/m1/nodes", "GET /v1/admin/modules/m1/nodes/{id}", "POST /v1/admin/modules/m1/nodes/{id}/{verb}", "PUT /v1/admin/modules/m1/nodes/{id}/warmup-cap",
		"GET /v1/admin/modules/m1/config", "PUT /v1/admin/modules/m1/config/{key}", "POST /v1/admin/modules/m1/config/{key}/clear", "GET /v1/admin/modules/m1/audit",
	} {
		if !have[want] {
			t.Errorf("route %q is not in the route table", want)
		}
	}
}

// TestM1Nodes_TheStoresSentinelIsMappedByTheMapperAndNowhereElse: classify maps exactly the sentinel to `module_unconfigured`; an error that merely mentions module 1, or the database's own SQLSTATE text, is
// the generic internal error.
func TestM1Nodes_TheStoresSentinelIsMappedByTheMapperAndNowhereElse(t *testing.T) {
	if got := classify(admin.ErrM1NodesUnavailable); got.Code != codeModuleUnconfig || !reflect.DeepEqual(got.Details, []any{"module", "m1"}) {
		t.Fatalf("classify(sentinel) = %+v", got)
	}
	for _, e := range []error{errors.New("module 1 is not installed"), errors.New("function platform.m1_nodes() does not exist (SQLSTATE 42883)"), admin.ErrNotFound} {
		if got := classify(e); got.Code == codeModuleUnconfig {
			t.Errorf("classify(%v) = module_unconfigured: only the sentinel may be", e)
		}
	}
}
