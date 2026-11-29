package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/modops"
)

// MODULE 1'S OPERATOR ROUTES (Phase 8, chunk A5), over a fake module 1 that speaks its wire format (modules_m1_fake_test.go) and an in-memory audit sink that runs the REAL orchestration (admin.RunM1Call): the order of
// the rows against module 1's calls is observed from module 1's side (the fake counts the rows that exist at the moment a write reaches it). What is NOT proved here: the real module 1 (the harness runs the same
// calls against the real node stack: TestM1Node_Operator*), the real store's transaction and the id read back by the nonce (tests/harness/admin_m1calls_audit_test.go), and the browser (the console's own suite).

// m1oSink is an admin.M1RowWriter over memSink: it numbers the request rows the way the database would.
type m1oSink struct {
	memSink
	idMu   sync.Mutex
	nextID int64
	noID   bool // the id could not be read back
}

func (s *m1oSink) WriteIntent(ctx context.Context, adminID string, e admin.Audit, _ string) (int64, error) {
	if err := s.WriteRow(ctx, adminID, e); err != nil {
		return 0, err
	}
	s.idMu.Lock()
	defer s.idMu.Unlock()
	if s.noID {
		return 0, nil
	}
	s.nextID++
	return 100 + s.nextID, nil
}

type m1oStore struct{ sink *m1oSink }

func (s *m1oStore) RunM1Call(ctx context.Context, adminID string, c admin.M1Call, call admin.M1CallFunc) (admin.M1Run, error) {
	return admin.RunM1Call(ctx, s.sink, adminID, c, call)
}

type m1oRig struct {
	*rig
	fake  *m1oFake
	sink  *m1oSink
	admin string // a bearer of the administrator at aal2
	logs  *bytes.Buffer
	mu    sync.Mutex
	seen  []string // "<rows existing> <outcome of the last row>" at the moment each write reached module 1
}

type m1oOpts struct {
	noKey, noModules bool
	retries          int
}

func newM1oRig(t *testing.T, o m1oOpts) *m1oRig {
	t.Helper()
	sink := &m1oSink{}
	fake := newM1oFake(t)
	r := &m1oRig{fake: fake, sink: sink, logs: &bytes.Buffer{}}
	fake.onWrite = func(*http.Request) {
		rows := sink.all()
		last := ""
		if len(rows) > 0 {
			last = fmt.Sprint(rows[len(rows)-1].Details["outcome"])
		}
		r.mu.Lock()
		r.seen = append(r.seen, fmt.Sprintf("%d %s", len(rows), last))
		r.mu.Unlock()
	}
	s := modops.Settings{M1URL: fake.srv.URL, Options: modclient.Options{Timeout: 3 * time.Second, Retries: o.retries}, SummaryTTL: -1}
	if !o.noKey {
		s.M1OperatorKey = config.Secret(m1oKey)
	}
	mods, err := modops.New(s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mods.Close)
	mint := authtest.NewHS256(t)
	adm := &fakeAdmins{}
	d := Deps{Verifier: mint.Verifier(t), Resolver: fakeResolver{}, Admins: adm, Store: &admin.Store{}, M1Store: &m1oStore{sink: sink}, Logger: slog.New(slog.NewTextHandler(r.logs, nil))}
	if !o.noModules {
		d.Modules = mods
	}
	a, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	r.rig = &rig{t: t, m: mint, api: a, admins: adm, mux: mux}
	r.admin = mint.Mint(mint.Good(adminLogin).With("aal", "aal2", "session_id", liveSession))
	return r
}

// req makes a request as the administrator; body is a JSON string ("" for none).
func (r *m1oRig) req(method, path, body string) *httptest.ResponseRecorder {
	r.t.Helper()
	var rd io.Reader = strings.NewReader("")
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Authorization", "Bearer "+r.admin)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

func m1oReasonBody() string { return `{"reason":"` + m1oReason + `"}` }

func (r *m1oRig) rows() []admin.Audit { return r.sink.all() }

func (r *m1oRig) outcomes() []string {
	var out []string
	for _, row := range r.rows() {
		out = append(out, fmt.Sprint(row.Details["outcome"]))
	}
	return out
}

// noM1Leak fails when a text carries module 1's words, an address, the operator key or the canary of a sensitive dial.
func noM1Leak(t *testing.T, what, text string) {
	t.Helper()
	for _, bad := range []string{"CANARY-M1-WORDS", "postgres://", "10.0.0.9", m1oKey, "base_url", "CANARY-URL-TOKEN"} {
		if strings.Contains(text, bad) {
			t.Errorf("%s carries %q: %s", what, bad, text)
		}
	}
}

func rowsJSON(r *m1oRig) string {
	b, _ := json.Marshal(r.rows())
	return string(b)
}

// ---- the moves ----------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestM1Console_EveryMoveIsAuditedFirstAndTheKeyIsDerivedFromTheRequestRowAndTheOutcomeCarriesModule1sOperationId(t *testing.T) {
	r := newM1oRig(t, m1oOpts{})
	for i, verb := range []string{"drain", "undrain", "quarantine", "unquarantine", "reaudit"} {
		rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-a/"+verb, m1oReasonBody())
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", verb, rec.Code, rec.Body)
		}
		var body struct {
			Node      modops.M1Node      `json:"node"`
			Operation modops.M1Operation `json:"operation"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Node.ID != "node-a" || body.Operation.Action != "node."+verb || body.Operation.Outcome != "applied" || body.Operation.ID == nil {
			t.Fatalf("%s: the answer is %s (%v)", verb, rec.Body, err)
		}
		rows := r.rows()
		if len(rows) != 2*(i+1) {
			t.Fatalf("%s: %d rows, want %d", verb, len(rows), 2*(i+1))
		}
		req, done := rows[2*i], rows[2*i+1]
		action := "module.m1.node." + verb
		for _, row := range []admin.Audit{req, done} {
			if row.Action != action || row.TargetType != "module" || row.TargetID != "m1/node-a" || row.TargetUserID != "" || row.Reason != m1oReason || row.Type != "" {
				t.Errorf("%s: a row is %+v", verb, row)
			}
			if row.Details["module"] != "m1" || row.Details["node"] != "node-a" || row.Details["verb"] != verb {
				t.Errorf("%s: the ids of the call are missing from %v", verb, row.Details)
			}
		}
		if req.Details["outcome"] != "requested" || done.Details["outcome"] != "done" {
			t.Errorf("%s: the outcomes are %v and %v, want requested and done", verb, req.Details["outcome"], done.Details["outcome"])
		}
		// the key module 1 was given is the one the request row decides: plat-<id>-<nonce>, and the outcome row records it with module 1's own operation id
		posts := r.fake.requests("POST", "/v1/admin/nodes/node-a/"+verb)
		nonce, _ := req.Details["intent"].(string)
		id := done.Details["intent_id"]
		if len(posts) != 1 || nonce == "" || posts[0].Idem != fmt.Sprintf("plat-%d-%s", id, nonce) || done.Details["idempotency_key"] != posts[0].Idem {
			t.Errorf("%s: the module was given the key %q for the row %v with the nonce %q (the row says %v)", verb, posts[0].Idem, id, nonce, done.Details["idempotency_key"])
		}
		if done.Details["operation_id"] != *body.Operation.ID || done.Details["verified"] != true || done.Details["before"] == nil || done.Details["after"] == nil {
			t.Errorf("%s: the outcome row does not carry module 1's record: %v", verb, done.Details)
		}
		// what module 1 was told of the administrator
		var sent map[string]string
		if err := json.Unmarshal(posts[0].Body, &sent); err != nil || len(sent) != 3 || sent["reason"] != m1oReason || sent["requested_by"] != "Ada" || sent["requested_by_id"] != adminLogin {
			t.Errorf("%s: module 1 was sent %s, want exactly reason, requested_by (the display name) and requested_by_id", verb, posts[0].Body)
		}
	}
	// THE ORDER, from module 1's side: when each write reached it, exactly one row (the request) was on record
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.seen) != 5 {
		t.Fatalf("module 1 saw %d writes, want 5", len(r.seen))
	}
	for i, s := range r.seen {
		want := fmt.Sprintf("%d requested", 2*i+1)
		if s != want {
			t.Errorf("write %d reached module 1 with %q on record, want %q", i+1, s, want)
		}
	}
}

func TestM1Console_ARepeatOfAMoveIs409AlreadyInStateAndTheOutcomeRowSaysUnchanged(t *testing.T) {
	r := newM1oRig(t, m1oOpts{})
	if rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-a/drain", m1oReasonBody()); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	n := r.fake.appliedCount()
	rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-a/drain", m1oReasonBody())
	if rec.Code != 409 || code(t, rec) != "already_in_state" {
		t.Fatalf("a repeat: %d %s", rec.Code, rec.Body)
	}
	if d := errDetails(t, rec); d["field"] != "drained" || d["why"] != "conflict" {
		t.Errorf("details %v, want field drained, why conflict", d)
	}
	if r.fake.appliedCount() != n {
		t.Error("a repeat changed something")
	}
	if got := r.outcomes(); len(got) != 4 || got[2] != "requested" || got[3] != "unchanged" || r.rows()[3].Details["module_reason"] != "already_in_state" {
		t.Errorf("the rows are %v / %v, want requested then unchanged with the reason already_in_state", got, r.rows()[3].Details)
	}
	noM1Leak(t, "the answer", rec.Body.String())
	// the health watcher's own quarantine cannot be lifted by an unquarantine: the module's refusal names the flag
	rec = r.req("POST", "/v1/admin/modules/m1/nodes/node-c/unquarantine", m1oReasonBody())
	if d := errDetails(t, rec); rec.Code != 409 || d["field"] != "quarantine_source" {
		t.Errorf("an unquarantine of a node held by module 1's own health checks: %d %s", rec.Code, rec.Body)
	}
	// a re-audit with no health watcher is the module being unavailable, and nothing is written but the two rows
	r.fake.with(func() { r.fake.noWatcher = true })
	rec = r.req("POST", "/v1/admin/modules/m1/nodes/node-a/reaudit", m1oReasonBody())
	if rec.Code != 503 || code(t, rec) != "module_unavailable" {
		t.Errorf("a re-audit with no watcher: %d %s", rec.Code, rec.Body)
	}
}

func TestM1Console_EveryFailureOfModule1IsOneClosedCodeAndNoRowOrAnswerHoldsItsWords(t *testing.T) {
	r := newM1oRig(t, m1oOpts{})
	for i, c := range []struct {
		name   string
		fault  m1oFault
		status int
		code   string
		detail map[string]any
	}{
		{"a re-audit with no watcher", m1oFault{status: 503, code: "unavailable"}, 503, "module_unavailable", nil},
		{"a fault of module 1", m1oFault{status: 500, code: "internal_error"}, 503, "module_unavailable", nil},
		{"the rate limit", m1oFault{status: 429, code: "rate_limited", retry: "2"}, 429, "rate_limited", nil},
		{"no such node", m1oFault{status: 404, code: "not_found"}, 404, "not_found", nil},
		{"the platform's key refused", m1oFault{status: 401, code: "unauthenticated"}, 502, "module_error", map[string]any{"module": "m1", "module_code": "unauthenticated"}},
		{"a key reused", m1oFault{status: 409, code: "idempotency_key_reused"}, 502, "module_error", map[string]any{"module": "m1", "module_code": "idempotency_key_reused"}},
		{"a code that is no word", m1oFault{status: 422, code: "Weird Code!"}, 502, "module_error", map[string]any{"module": "m1"}},
		{"a code that holds the key", m1oFault{status: 400, code: "x-" + m1oKey}, 502, "module_error", map[string]any{"module": "m1"}},
		{"a refusal of a value", m1oFault{status: 400, code: "validation_failed", details: []map[string]string{{"field": "value", "issue": "out_of_range"}}}, 400, "invalid_value", map[string]any{"field": "value", "why": "out_of_range"}},
	} {
		before := len(r.rows())
		r.fake.fail("nodes.verb", c.fault)
		rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-b/drain", m1oReasonBody())
		if rec.Code != c.status || code(t, rec) != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body, c.status, c.code)
		}
		d := errDetails(t, rec)
		for k, v := range c.detail {
			if d[k] != v {
				t.Errorf("%s: details %v, want %s=%v", c.name, d, k, v)
			}
		}
		if len(d) != len(c.detail) {
			t.Errorf("%s: details %v, want exactly %v", c.name, d, c.detail)
		}
		noM1Leak(t, c.name+": the answer", rec.Body.String())
		rows := r.rows()
		if len(rows) != before+2 || rows[before].Details["outcome"] != "requested" || rows[before+1].Details["outcome"] != "failed" || rows[before+1].Details["module_reason"] != c.code {
			t.Errorf("%s: the rows are %v, want requested then failed with the closed reason %q", c.name, r.outcomes()[before:], c.code)
		}
		_ = i
	}
	noM1Leak(t, "the audit rows", rowsJSON(r))
	noM1Leak(t, "the log", r.logs.String())
	// the control: with no fault the same call is a success, so each refusal above was the fault's
	if rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-b/drain", m1oReasonBody()); rec.Code != 200 {
		t.Fatalf("control: %d %s", rec.Code, rec.Body)
	}
}

func TestM1Console_AMoveThatIsAcknowledgedAndNotInEffectIs502UnverifiedAndTheRowSaysSo(t *testing.T) {
	r := newM1oRig(t, m1oOpts{})
	r.fake.with(func() { r.fake.nodes["node-b"].lying = true })
	rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-b/drain", m1oReasonBody())
	if rec.Code != 502 || code(t, rec) != "module_error" || errDetails(t, rec)["reason"] != "unverified" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rows := r.rows()
	if len(rows) != 2 || rows[1].Details["outcome"] != "failed" || rows[1].Details["verified"] != false || rows[1].Details["acknowledged"] != true {
		t.Errorf("the rows: %+v", rows)
	}
	// the control: the honest node
	if rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-a/drain", m1oReasonBody()); rec.Code != 200 {
		t.Errorf("control: %d %s", rec.Code, rec.Body)
	}
}

func TestM1Console_ARetryAfterAnAnswerWasLostIsTheSameRequestToModule1AndNeverDoubles(t *testing.T) {
	r := newM1oRig(t, m1oOpts{retries: 2})
	r.fake.fail("nodes.verb", m1oFault{applyThenDrop: true})
	rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-a/drain", m1oReasonBody())
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var body struct {
		Operation modops.M1Operation `json:"operation"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	posts := r.fake.requests("POST", "/v1/admin/nodes/node-a/drain")
	if len(posts) != 2 || posts[0].Idem == "" || posts[0].Idem != posts[1].Idem || !body.Operation.Replayed {
		t.Fatalf("the attempts were %+v (replayed %v), want two with one key and the module's replay", posts, body.Operation.Replayed)
	}
	if r.fake.appliedCount() != 1 || len(r.rows()) != 2 {
		t.Errorf("%d changes applied and %d rows for one drain that was sent twice, want 1 and 2", r.fake.appliedCount(), len(r.rows()))
	}
}

func TestM1Console_TheRequestRowIsWrittenBeforeAnUnreachableModuleIsCalledAndNothingIsCalledWhenItCannotBe(t *testing.T) {
	r := newM1oRig(t, m1oOpts{})
	r.fake.srv.Close() // module 1 is down
	rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-a/drain", m1oReasonBody())
	if rec.Code != 503 || code(t, rec) != "module_unavailable" {
		t.Fatalf("a module that is down: %d %s", rec.Code, rec.Body)
	}
	if got := r.outcomes(); len(got) != 2 || got[0] != "requested" || got[1] != "failed" || r.rows()[1].Details["module_reason"] != "module_unavailable" {
		t.Errorf("the rows of an unreachable module: %v, want the request and a failure", got)
	}
	// the control: the request row cannot be written: the module is not called and the answer says the record could not be made
	r2 := newM1oRig(t, m1oOpts{})
	r2.sink.failAt = map[int]error{1: errors.New("the database is down: postgres://platform_app:hunter2@db/platform")}
	rec = r2.req("POST", "/v1/admin/modules/m1/nodes/node-a/drain", m1oReasonBody())
	if rec.Code != 503 || code(t, rec) != "audit_unavailable" || len(r2.fake.requests("POST", "/v1/admin")) != 0 || strings.Contains(rec.Body.String(), "hunter2") {
		t.Errorf("an audit row that cannot be written: %d %s, module writes %d", rec.Code, rec.Body, len(r2.fake.requests("POST", "/v1/admin")))
	}
	// an administrator disabled a moment ago is told so, and module 1 is not asked
	r3 := newM1oRig(t, m1oOpts{})
	r3.sink.disabled = true
	if rec := r3.req("POST", "/v1/admin/modules/m1/nodes/node-a/drain", m1oReasonBody()); rec.Code != 403 || code(t, rec) != "forbidden" || len(r3.fake.requests("POST", "/v1/admin")) != 0 {
		t.Errorf("a disabled administrator: %d %s", rec.Code, rec.Body)
	}
	// and one whose id could not be read back from the database is an unwritable record too
	r4 := newM1oRig(t, m1oOpts{})
	r4.sink.noID = true
	if rec := r4.req("POST", "/v1/admin/modules/m1/nodes/node-a/drain", m1oReasonBody()); rec.Code != 503 || code(t, rec) != "audit_unavailable" || len(r4.fake.requests("POST", "/v1/admin")) != 0 {
		t.Errorf("a request row with no id: %d %s", rec.Code, rec.Body)
	}
}

func TestM1Console_WhatIsWrongWithARequestIsRefusedBeforeAnyRowAndAnyCall(t *testing.T) {
	r := newM1oRig(t, m1oOpts{})
	cases := []struct {
		name, method, path, body string
		status                   int
		code                     string
	}{
		{"no reason", "POST", "/v1/admin/modules/m1/nodes/node-a/drain", `{}`, 400, "reason_required"},
		{"a reason of two characters", "POST", "/v1/admin/modules/m1/nodes/node-a/drain", `{"reason":"ab"}`, 400, "reason_required"},
		{"a reason with a control character", "POST", "/v1/admin/modules/m1/nodes/node-a/drain", `{"reason":"the node\nis ill"}`, 400, "invalid_value"},
		{"an unknown member", "POST", "/v1/admin/modules/m1/nodes/node-a/drain", `{"reason":"` + m1oReason + `","node":"node-b"}`, 400, "bad_request"},
		{"no body", "POST", "/v1/admin/modules/m1/nodes/node-a/drain", ``, 415, "unsupported_media_type"},
		{"a verb that is no move", "POST", "/v1/admin/modules/m1/nodes/node-a/destroy", m1oReasonBody(), 404, "not_found"},
		{"a verb of module 2", "POST", "/v1/admin/modules/m1/nodes/node-a/pause", m1oReasonBody(), 404, "not_found"},
		{"a node id that is no id", "POST", "/v1/admin/modules/m1/nodes/x%20y/drain", m1oReasonBody(), 404, "not_found"},
		{"a node id that is too long", "POST", "/v1/admin/modules/m1/nodes/" + strings.Repeat("n", 65) + "/drain", m1oReasonBody(), 404, "not_found"},
		{"no cap", "PUT", "/v1/admin/modules/m1/nodes/node-a/warmup-cap", m1oReasonBody(), 400, "invalid_value"},
		{"a cap that is a string", "PUT", "/v1/admin/modules/m1/nodes/node-a/warmup-cap", `{"cap":"25","reason":"` + m1oReason + `"}`, 400, "invalid_value"},
		{"a cap that is a fraction", "PUT", "/v1/admin/modules/m1/nodes/node-a/warmup-cap", `{"cap":2.5,"reason":"` + m1oReason + `"}`, 400, "invalid_value"},
		{"a cap of zero", "PUT", "/v1/admin/modules/m1/nodes/node-a/warmup-cap", `{"cap":0,"reason":"` + m1oReason + `"}`, 400, "invalid_value"},
		{"a negative cap", "PUT", "/v1/admin/modules/m1/nodes/node-a/warmup-cap", `{"cap":-5,"reason":"` + m1oReason + `"}`, 400, "invalid_value"},
		{"no value", "PUT", "/v1/admin/modules/m1/config/queue_drain_batch_size", m1oReasonBody(), 400, "invalid_value"},
		{"a null value", "PUT", "/v1/admin/modules/m1/config/queue_drain_batch_size", `{"value":null,"reason":"` + m1oReason + `"}`, 400, "invalid_value"},
		{"an object value", "PUT", "/v1/admin/modules/m1/config/queue_drain_batch_size", `{"value":{"a":1},"reason":"` + m1oReason + `"}`, 400, "invalid_value"},
		{"an array value", "PUT", "/v1/admin/modules/m1/config/queue_drain_batch_size", `{"value":[1],"reason":"` + m1oReason + `"}`, 400, "invalid_value"},
		{"a dial that is no name", "PUT", "/v1/admin/modules/m1/config/Not-A-Key", `{"value":5,"reason":"` + m1oReason + `"}`, 404, "not_found"},
		{"a clear of a dial that is no name", "POST", "/v1/admin/modules/m1/config/Not-A-Key/clear", m1oReasonBody(), 404, "not_found"},
		{"a clear with no reason", "POST", "/v1/admin/modules/m1/config/queue_drain_batch_size/clear", `{}`, 400, "reason_required"},
		{"a source the legacy view does not have", "GET", "/v1/admin/modules/m1/nodes?source=elsewhere", ``, 400, "validation_failed"},
		{"an audit limit of zero", "GET", "/v1/admin/modules/m1/audit?limit=0", ``, 400, "validation_failed"},
		{"an audit limit of 201", "GET", "/v1/admin/modules/m1/audit?limit=201", ``, 400, "validation_failed"},
		{"an audit action that is not module 1's", "GET", "/v1/admin/modules/m1/audit?action=node.destroy", ``, 400, "invalid_value"},
		{"an audit target with a space", "GET", "/v1/admin/modules/m1/audit?target=a%20b", ``, 400, "invalid_value"},
	}
	for _, c := range cases {
		rec := r.req(c.method, c.path, c.body)
		if rec.Code != c.status || code(t, rec) != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body, c.status, c.code)
		}
	}
	if n := len(r.rows()); n != 0 {
		t.Errorf("%d audit rows were written for requests that are wrong before anything is done", n)
	}
	if n := len(r.fake.requests("", "")); n != 0 {
		t.Errorf("%d requests reached module 1 for requests that are wrong before anything is done", n)
	}
	// the control: the first request, made right, is accepted, so the refusals above were not an accident of the rig
	if rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-a/drain", m1oReasonBody()); rec.Code != 200 {
		t.Fatalf("control: %d %s", rec.Code, rec.Body)
	}
}

// ---- the warm-up cap ------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestM1Console_TheWarmupCapIsSetAndRemovedAndEachIsItsOwnAction(t *testing.T) {
	r := newM1oRig(t, m1oOpts{})
	rec := r.req("PUT", "/v1/admin/modules/m1/nodes/node-a/warmup-cap", `{"cap":25,"reason":"`+m1oReason+`"}`)
	var body struct {
		Node      modops.M1Node      `json:"node"`
		Operation modops.M1Operation `json:"operation"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Node.Warmup.CapOverride == nil || *body.Node.Warmup.CapOverride != 25 || body.Operation.Action != "node.warmup_cap.set" {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	rec = r.req("PUT", "/v1/admin/modules/m1/nodes/node-a/warmup-cap", `{"cap":null,"reason":"`+m1oReason+`"}`)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Node.Warmup.CapOverride != nil || body.Operation.Action != "node.warmup_cap.clear" {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body)
	}
	rows := r.rows()
	if len(rows) != 4 || rows[0].Action != "module.m1.node.warmup_cap.set" || rows[2].Action != "module.m1.node.warmup_cap.clear" || rows[0].Details["cap"] != 25 || rows[2].Details["cap"] != nil {
		t.Errorf("the rows: %+v", rows)
	}
	if _, has := rows[2].Details["cap"]; !has {
		t.Error("the clear row does not say that the cap asked for was null")
	}
	// the module's own limits
	rec = r.req("PUT", "/v1/admin/modules/m1/nodes/node-a/warmup-cap", `{"cap":9999,"reason":"`+m1oReason+`"}`)
	if d := errDetails(t, rec); rec.Code != 400 || code(t, rec) != "invalid_value" || d["field"] != "cap" || d["why"] != "out_of_range" {
		t.Errorf("a cap over the ceiling: %d %s", rec.Code, rec.Body)
	}
	rec = r.req("PUT", "/v1/admin/modules/m1/nodes/node-a/warmup-cap", `{"cap":null,"reason":"`+m1oReason+`"}`)
	if rec.Code != 409 || code(t, rec) != "already_in_state" {
		t.Errorf("a second removal: %d %s", rec.Code, rec.Body)
	}
}

// ---- the dials ----------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestM1Console_ADialEditIsReadBackAndAMismatchFailsLoudlyAndAClearIsReadBackToo(t *testing.T) {
	r := newM1oRig(t, m1oOpts{})
	rec := r.req("PUT", "/v1/admin/modules/m1/config/queue_drain_batch_size", `{"value":25,"reason":"`+m1oReason+`"}`)
	var body struct {
		Config    map[string]any     `json:"config"`
		Operation modops.M1Operation `json:"operation"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Config["value"] != float64(25) || body.Config["source"] != "override" || body.Config["hidden"] != false || body.Operation.Action != "config.set" {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	var order []string
	for _, q := range r.fake.requests("", "/v1/admin/config/queue_drain_batch_size") {
		order = append(order, q.Method)
	}
	if strings.Join(order, ",") != "PUT,GET" {
		t.Errorf("module 1 saw %v on the dial, want the PUT and then the GET that reads it back", order)
	}
	rows := r.rows()
	if len(rows) != 2 || rows[0].Action != "module.m1.config.update" || rows[0].TargetID != "m1/queue_drain_batch_size" || string(rows[0].Details["new"].(json.RawMessage)) != "25" || rows[0].Details["verb"] != "set" {
		t.Fatalf("the rows: %+v", rows)
	}
	if d := rows[1].Details; d["outcome"] != "done" || d["verified"] != true || d["operation_id"] != *body.Operation.ID || d["operation_outcome"] != "applied" {
		t.Errorf("the outcome row: %v", d)
	}
	// a value equal to the one in force: a success that changed nothing and the row says unchanged
	n := r.fake.appliedCount()
	rec = r.req("PUT", "/v1/admin/modules/m1/config/queue_drain_batch_size", `{"value":25,"reason":"`+m1oReason+`"}`)
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != 200 || body.Operation.Outcome != "unchanged" || body.Operation.ID != nil || r.fake.appliedCount() != n || r.outcomes()[3] != "unchanged" {
		t.Errorf("the same value again: %d %s, rows %v", rec.Code, rec.Body, r.outcomes())
	}
	// clear
	rec = r.req("POST", "/v1/admin/modules/m1/config/queue_drain_batch_size/clear", m1oReasonBody())
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Config["source"] != "env" || body.Config["value"] != float64(10) || body.Config["override"] != nil || body.Operation.Action != "config.clear" {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body)
	}
	if rec := r.req("POST", "/v1/admin/modules/m1/config/queue_drain_batch_size/clear", m1oReasonBody()); rec.Code != 409 || code(t, rec) != "already_in_state" {
		t.Errorf("a second clear: %d %s", rec.Code, rec.Body)
	}
	if got := r.outcomes(); got[len(got)-1] != "unchanged" || r.rows()[len(got)-1].Action != "module.m1.config.clear" {
		t.Errorf("the rows of the second clear: %v", got)
	}
	// the refusals of module 1
	for _, c := range []struct {
		name, key, value string
		status           int
		code             string
		field, why       string
	}{
		{"a dial that needs a restart", "listen_addr", `":9090"`, 422, "restart_required", "", ""},
		{"an ordering rule", "queue_backoff_cap_seconds", `3`, 400, "invalid_value", "queue_backoff_cap_seconds", "ordering"},
		{"a value of the wrong kind", "queue_drain_batch_size", `"many"`, 400, "invalid_value", "value", "malformed"},
		{"a value out of range", "queue_drain_batch_size", `0`, 400, "invalid_value", "value", "out_of_range"},
		{"an unknown dial", "no_such_dial", `1`, 404, "not_found", "", ""},
	} {
		before := r.fake.appliedCount()
		rec := r.req("PUT", "/v1/admin/modules/m1/config/"+c.key, `{"value":`+c.value+`,"reason":"`+m1oReason+`"}`)
		d := errDetails(t, rec)
		if rec.Code != c.status || code(t, rec) != c.code || d["field"] != nilIfEmptyStr(c.field) || d["why"] != nilIfEmptyStr(c.why) || r.fake.appliedCount() != before {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
		noM1Leak(t, c.name, rec.Body.String())
	}
	// the controls: a module that answers 200 and keeps the old value, and one that keeps the override it was told to clear, fail loudly, and the row says the write was acknowledged and not shown
	r.fake.with(func() { r.fake.noEffect = true })
	rec = r.req("PUT", "/v1/admin/modules/m1/config/queue_drain_batch_size", `{"value":77,"reason":"`+m1oReason+`"}`)
	rows = r.rows()
	if rec.Code != 502 || code(t, rec) != "module_error" || errDetails(t, rec)["reason"] != "unverified" || rows[len(rows)-1].Details["verified"] != false || rows[len(rows)-1].Details["acknowledged"] != true {
		t.Errorf("a write the read back does not show: %d %s, last row %v", rec.Code, rec.Body, rows[len(rows)-1].Details)
	}
	r.fake.with(func() { r.fake.noEffect = false })
	if rec := r.req("PUT", "/v1/admin/modules/m1/config/queue_drain_batch_size", `{"value":77,"reason":"`+m1oReason+`"}`); rec.Code != 200 {
		t.Fatalf("control: %d %s", rec.Code, rec.Body)
	}
	r.fake.with(func() { r.fake.lieCleared = true })
	if rec := r.req("POST", "/v1/admin/modules/m1/config/queue_drain_batch_size/clear", m1oReasonBody()); rec.Code != 502 || errDetails(t, rec)["reason"] != "unverified" {
		t.Errorf("a clear the read back does not show: %d %s", rec.Code, rec.Body)
	}
}

func nilIfEmptyStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ---- the reads ---------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestM1Console_TheReadsAnswerTheDocumentedShapesAndShowNoAddressNoTokenAndNoCredentialOfADial(t *testing.T) {
	r := newM1oRig(t, m1oOpts{})
	rec := r.req("GET", "/v1/admin/modules/m1/nodes", "")
	var list struct {
		Items      []modops.M1Node `json:"items"`
		NextCursor string          `json:"next_cursor"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Items) != 3 || list.Items[0].ID != "node-a" || list.NextCursor != "" {
		t.Fatalf("the node list: %d %s", rec.Code, rec.Body)
	}
	noM1Leak(t, "the node list", rec.Body.String())
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("an answer without no-store")
	}
	rec = r.req("GET", "/v1/admin/modules/m1/nodes/node-a", "")
	var one struct {
		Node modops.M1Node `json:"node"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &one) != nil || one.Node.ID != "node-a" || one.Node.Warmup.Ceiling != 5000 {
		t.Fatalf("a node: %d %s", rec.Code, rec.Body)
	}
	if rec := r.req("GET", "/v1/admin/modules/m1/nodes/nope", ""); rec.Code != 404 || code(t, rec) != "not_found" {
		t.Errorf("an unknown node: %d %s", rec.Code, rec.Body)
	}
	if rec := r.req("GET", "/v1/admin/modules/m1/nodes/x%20y", ""); rec.Code != 404 {
		t.Errorf("a node id that is no id: %d", rec.Code)
	}

	rec = r.req("GET", "/v1/admin/modules/m1/config", "")
	var cfg struct {
		Items []map[string]any `json:"items"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &cfg) != nil || len(cfg.Items) != 7 {
		t.Fatalf("the dial list: %d %s", rec.Code, rec.Body)
	}
	noM1Leak(t, "the dial list", strings.ReplaceAll(rec.Body.String(), "external_zerobounce_base_url", "a_dial")) // the one dial whose NAME has the word
	by := map[string]map[string]any{}
	for _, e := range cfg.Items {
		by[e["key"].(string)] = e
	}
	if e := by["fallback_mode"]; fmt.Sprint(e["allowed"]) != "[off enabled]" {
		t.Errorf("an enumerated dial lists its accepted words: %v", e["allowed"])
	}
	if e := by["queue_drain_batch_size"]; e["reloadable"] != true || e["hidden"] != false || e["value"] != float64(10) || e["restart_reason"] != nil || fmt.Sprint(e["allowed"]) != "[]" {
		t.Errorf("a reloadable dial: %v", e)
	}
	if e := by["listen_addr"]; e["reloadable"] != false || e["restart_reason"] == nil || e["restart_reason"] == "" || e["value"] != ":8080" {
		t.Errorf("a restart-only dial: %v", e)
	}
	// a secret (module 1 says so) and a dial whose NAME says it holds an address with a token (module 1 does not): both hidden
	if e := by["pepper"]; e["secret"] != true || e["hidden"] != true || e["value"] != "[set]" || e["default_value"] != "[set]" || e["env_value"] != "[set]" {
		t.Errorf("a secret dial: %v", e)
	}
	if e := by["external_zerobounce_base_url"]; e["secret"] != false || e["hidden"] != true || e["value"] != "[set]" {
		t.Errorf("a dial whose name says it holds a url: %v", e)
	}
	// the control: the fake's own answer HAS the url and its token, so the absence above is the console's
	r.fake.with(func() {
		if b, _ := json.Marshal(r.fake.dials["external_zerobounce_base_url"].view()); !strings.Contains(string(b), "CANARY-URL-TOKEN") {
			t.Fatal("control: the fake's dial has no canary, so the check above could not fail")
		}
	})
}

func TestM1Console_TheAuditIsModule1sOwnAndIsPassedThroughNewestFirst(t *testing.T) {
	r := newM1oRig(t, m1oOpts{})
	for _, verb := range []string{"drain", "undrain"} {
		if rec := r.req("POST", "/v1/admin/modules/m1/nodes/node-a/"+verb, m1oReasonBody()); rec.Code != 200 {
			t.Fatal(rec.Body)
		}
	}
	rec := r.req("GET", "/v1/admin/modules/m1/audit", "")
	var page modops.M1AuditPage
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Items) != 2 || page.Items[0].Action != "node.undrain" || page.Items[1].Action != "node.drain" {
		t.Fatalf("the audit: %d %s", rec.Code, rec.Body)
	}
	if e := page.Items[1]; e.RequestedBy != "Ada" || e.RequestedByID != adminLogin || e.Reason != m1oReason || e.IdempotencyKey == nil || !strings.HasPrefix(*e.IdempotencyKey, "plat-") {
		t.Errorf("an entry: %+v", e)
	}
	// the join: the id of module 1's row is the operation id of the platform's outcome row
	if page.Items[1].ID != r.rows()[1].Details["operation_id"] {
		t.Errorf("module 1's audit id %q is not the operation_id of the platform's row (%v): the two records do not join", page.Items[1].ID, r.rows()[1].Details["operation_id"])
	}
	rec = r.req("GET", "/v1/admin/modules/m1/audit?action=node.drain&target=node-a&limit=1", "")
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Items) != 1 || page.Items[0].Action != "node.drain" {
		t.Errorf("a filtered audit: %d %s", rec.Code, rec.Body)
	}
	noM1Leak(t, "the audit", rec.Body.String())
	if n := len(r.rows()); n != 4 {
		t.Errorf("a read wrote %d rows of the platform's own", n-4)
	}
}

// ---- unconfigured ---------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestM1Console_WithNoOperatorKeyEveryRouteIs503ModuleUnconfiguredAndNothingIsWrittenOrCalled(t *testing.T) {
	for name, o := range map[string]m1oOpts{"no operator key": {noKey: true}, "no module clients at all": {noModules: true}} {
		r := newM1oRig(t, o)
		n := 0
		for _, rt := range modulesM1Routes {
			path := strings.NewReplacer("{id}", "node-a", "{verb}", "drain", "{key}", "queue_drain_batch_size").Replace(rt.pattern)
			body := ""
			if rt.method != http.MethodGet {
				body = m1oReasonBody()
			}
			rec := r.req(rt.method, path, body)
			if rec.Code != 503 || code(t, rec) != "module_unconfigured" || errDetails(t, rec)["module"] != "m1" {
				t.Errorf("%s: %s %s: %d %s, want 503 module_unconfigured naming m1", name, rt.method, rt.pattern, rec.Code, rec.Body)
			}
			n++
		}
		if n != len(modulesM1Routes) || n < 8 {
			t.Errorf("%s: %d routes tried", name, n)
		}
		if len(r.rows()) != 0 || len(r.fake.requests("", "")) != 0 {
			t.Errorf("%s: %d rows written and %d requests made", name, len(r.rows()), len(r.fake.requests("", "")))
		}
	}
	// the control: with the key the same request is served
	r := newM1oRig(t, m1oOpts{})
	if rec := r.req("GET", "/v1/admin/modules/m1/nodes", ""); rec.Code != 200 {
		t.Fatalf("control: %d %s", rec.Code, rec.Body)
	}
}

func TestM1Console_TheHealthRowSaysWhetherTheOperatorKeyIsHeld(t *testing.T) {
	for name, c := range map[string]struct {
		o    m1oOpts
		want bool
	}{"with the key": {m1oOpts{}, true}, "without it": {m1oOpts{noKey: true}, false}} {
		r := newM1oRig(t, c.o)
		rec := r.req("GET", "/v1/admin/modules/health", "")
		var h struct {
			Modules []struct {
				Module          string `json:"module"`
				Configured      bool   `json:"configured"`
				AdminConfigured bool   `json:"admin_configured"`
			} `json:"modules"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &h) != nil || len(h.Modules) != 3 || h.Modules[0].Module != "m1" || !h.Modules[0].Configured || h.Modules[0].AdminConfigured != c.want {
			t.Errorf("%s: %d %s, want module 1 configured with admin_configured %v", name, rec.Code, rec.Body, c.want)
		}
	}
}

// ---- the legacy view, the codes and the mapper -----------------------------------------------------------------------------------------------------------------------------------------

func TestM1Console_TheSixCodesHaveTheirDocumentedStatusAndSentenceAndOnlyAnM1ErrorIsMapped(t *testing.T) {
	for code, status := range map[string]int{
		codeRestartRequired: 422, codeInvalidValue: 400, codeAlreadyInState: 409, codeModuleUnavailable: 503, codeRateLimited: 429, codeModuleError: 502,
	} {
		if codeStatus[code] != status || messages[code] == "" || !strings.Contains(strings.ToLower(messages[code]), "module 1") {
			t.Errorf("%s: status %d, sentence %q, want %d and a sentence that names module 1", code, codeStatus[code], messages[code], status)
		}
	}
	for c, want := range map[string]string{
		modops.M1CodeRestartRequired: codeRestartRequired, modops.M1CodeInvalidValue: codeInvalidValue, modops.M1CodeAlreadyInState: codeAlreadyInState,
		modops.M1CodeModuleUnavailable: codeModuleUnavailable, modops.M1CodeRateLimited: codeRateLimited, modops.M1CodeNotFound: codeNotFound, modops.M1CodeModuleError: codeModuleError,
	} {
		if got := classify(&modops.M1Error{Code: c}); got.Code != want {
			t.Errorf("classify(%s) = %+v, want %s", c, got, want)
		}
	}
	if len(modops.M1Codes()) != 7 {
		t.Errorf("module 1's codes are %v", modops.M1Codes())
	}
	// a wrapped error is mapped, a plain one that merely says so is not
	if got := classify(fmt.Errorf("call: %w", &modops.M1Error{Code: modops.M1CodeRateLimited})); got.Code != codeRateLimited {
		t.Errorf("a wrapped error: %+v", got)
	}
	if got := classify(errors.New("module 1 is rate_limited")); got.Code != codeInternal {
		t.Errorf("an error that only says so: %+v", got)
	}
	// the unverified mark is a word of the answer, and the module's code only when it sent a plain one
	if got := classify(&modops.M1Error{Code: modops.M1CodeModuleError, Unverified: true, ModuleCode: "ignored"}); fmt.Sprint(got.Details) != "[module m1 reason unverified]" {
		t.Errorf("an unverified failure: %+v", got)
	}
}
