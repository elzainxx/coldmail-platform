package modops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// The client of module 1's operator API (Phase 8, chunk A5) against a fake that speaks module 1's wire format (m1fake_test.go). Every refusal and every check has its paired control beside it. What is NOT proved
// here: that the fake is module 1 (the harness runs the same calls against the real module 1 built from the pinned commit: TestM1Node_Operator*), and the order of the audit rows (internal/admin).

var m1Actor = M1Actor{Name: "Ada Admin", ID: m1Admin}

func m1OpsFor(t *testing.T, f *m1Fake, retries int) (*Admin, *M1Ops) {
	t.Helper()
	a, err := New(Settings{M1URL: f.srv.URL, M1OperatorKey: config.Secret(m1OpKey), Options: modclient.Options{Timeout: 3 * time.Second, Retries: retries}, SummaryTTL: -1})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(a.Close)
	ops, err := a.M1()
	if err != nil {
		t.Fatalf("M1: %v", err)
	}
	return a, ops
}

func m1Code(t *testing.T, err error) *M1Error {
	t.Helper()
	var e *M1Error
	if !errors.As(err, &e) {
		t.Fatalf("the error is %v (%T), want an *M1Error", err, err)
	}
	return e
}

// noLeak fails when a text carries the module's words, the node's address or token, or the operator key.
func noLeak(t *testing.T, what, text string) {
	t.Helper()
	for _, bad := range []string{"CANARY-M1-WORDS", "postgres://", "10.0.0.9", m1OpKey, "base_url"} {
		if strings.Contains(text, bad) {
			t.Errorf("%s carries %q: %s", what, bad, text)
		}
	}
}

func TestM1Ops_NodesAreBuiltFieldByFieldAndTheKeyIsOnTheWire(t *testing.T) {
	f := newM1Fake(t)
	_, ops := m1OpsFor(t, f, 0)
	nodes, err := ops.Nodes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 3 || nodes[0].ID != "node-a" || nodes[2].ID != "node-c" || nodes[0].Label == nil || *nodes[0].Label != "Frankfurt 1" {
		t.Fatalf("nodes = %+v", nodes)
	}
	if c := nodes[2]; c.State != "quarantined" || !c.Quarantine.Active || c.Quarantine.Source == nil || *c.Quarantine.Source != "health" || c.Eligibility.Eligible {
		t.Errorf("the health-quarantined node = %+v", c)
	}
	raw, _ := json.Marshal(nodes)
	noLeak(t, "the nodes", string(raw))
	for _, k := range []string{`"token"`, `"warnings"`} {
		if strings.Contains(string(raw), k) {
			t.Errorf("a member the type does not name was copied: %s", k)
		}
	}
	// the control: the fake DOES send them, so the absence above is the client's
	f.with(func() {
		if b, _ := json.Marshal(f.nodes["node-a"].view()); !strings.Contains(string(b), "base_url") || !strings.Contains(string(b), "CANARY-M1-WORDS") {
			t.Fatal("control: the fake's node carries no address and no canary, so the check above could not fail")
		}
	})
	n, err := ops.Node(context.Background(), "node-a")
	if err != nil || n.ID != "node-a" {
		t.Fatalf("Node: %+v, %v", n, err)
	}
	for _, r := range f.requests("", "/v1/admin/nodes") {
		if r.Auth != "Bearer "+m1OpKey {
			t.Errorf("a request carried the credential %q", r.Auth)
		}
	}
	// an id module 1 cannot hold is not found WITHOUT a request; one it does not know is not found by its answer
	before := len(f.requests("", ""))
	for _, id := range []string{"", "a/b", "x y", strings.Repeat("n", 65), "../config"} {
		if _, err := ops.Node(context.Background(), id); m1Code(t, err).Code != M1CodeNotFound {
			t.Errorf("Node(%q) = %v, want not_found", id, err)
		}
	}
	if len(f.requests("", "")) != before {
		t.Error("an id that cannot be a node was sent to the module")
	}
	if _, err := ops.Node(context.Background(), "nope"); m1Code(t, err).Code != M1CodeNotFound {
		t.Errorf("Node(nope) = %v, want not_found", err)
	}
}

func TestM1Ops_EveryMoveCarriesTheIdentificationAndTheKeyAndIsVerified(t *testing.T) {
	f := newM1Fake(t)
	_, ops := m1OpsFor(t, f, 0)
	ctx := context.Background()
	verbs := M1Actions()
	if len(verbs) != 5 {
		t.Fatalf("M1Actions = %v, want the five moves", verbs)
	}
	for i, verb := range verbs {
		key := fmt.Sprintf("plat-%d-nonce", i+1)
		res, err := ops.NodeAction(ctx, "node-a", verb, M1Actor{Name: "Ada Admin", ID: strings.ToUpper(m1Admin)}, m1Reason, key)
		if err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
		if res.Operation.Action != "node."+verb || res.Operation.Outcome != M1OutcomeApplied || res.Operation.ID == nil || res.Operation.Target != "node-a" || res.Node.ID != "node-a" {
			t.Errorf("%s: operation %+v", verb, res.Operation)
		}
		posts := f.requests(http.MethodPost, "/v1/admin/nodes/node-a/"+verb)
		if len(posts) != 1 || posts[0].Idem != key {
			t.Fatalf("%s: the requests are %+v, want exactly one with the Idempotency-Key %q", verb, posts, key)
		}
		var body map[string]string
		if err := json.Unmarshal(posts[0].Body, &body); err != nil || len(body) != 3 || body["reason"] != m1Reason || body["requested_by"] != "Ada Admin" || body["requested_by_id"] != m1Admin {
			t.Errorf("%s: the body is %s, want exactly reason, requested_by and requested_by_id (the id in lower case)", verb, posts[0].Body)
		}
		if f.appliedCount() != i+1 {
			t.Errorf("%s: %d changes applied, want %d", verb, f.appliedCount(), i+1)
		}
	}
	// the state the moves left: drained, undrained, held, released, re-audit requested
	n, _ := ops.Node(ctx, "node-a")
	if n.Drained || n.Quarantine.Active || n.LastAudit.ReauditRequestedAt == nil {
		t.Errorf("node-a after the five moves = %+v", n)
	}
	// the control: a repeat is the module's 422, which is the code already_in_state, changed nothing, and says it changed nothing
	_, err := ops.NodeAction(ctx, "node-a", "undrain", m1Actor, m1Reason, "plat-9-nonce")
	e := m1Code(t, err)
	if e.Code != M1CodeAlreadyInState || !e.NoChange() || len(e.Fields) != 1 || e.Fields[0] != (FieldIssue{Field: "drained", Why: "conflict"}) || f.appliedCount() != 5 {
		t.Errorf("a repeat: %+v, %d changes applied", e, f.appliedCount())
	}
	// a move the module does not have
	if _, err := ops.NodeAction(ctx, "node-a", "destroy", m1Actor, m1Reason, "plat-10-nonce"); m1Code(t, err).Code != M1CodeInvalidValue {
		t.Errorf("an unknown verb: %v", err)
	}
}

func TestM1Ops_AMoveThatIsAcknowledgedAndNotInEffectIsNeverASuccess(t *testing.T) {
	f := newM1Fake(t)
	f.with(func() { f.nodes["node-b"].lying = true })
	_, ops := m1OpsFor(t, f, 0)
	for _, verb := range []string{"drain", "quarantine", "reaudit"} {
		_, err := ops.NodeAction(context.Background(), "node-b", verb, m1Actor, m1Reason, "plat-1-"+verb)
		e := m1Code(t, err)
		if e.Code != M1CodeModuleError || !e.Unverified || e.NoChange() {
			t.Errorf("%s on a module that lies: %+v, want module_error and Unverified", verb, e)
		}
	}
	// the control: the same moves on a module that tells the truth are successes
	for _, verb := range []string{"drain", "quarantine", "reaudit"} {
		if _, err := ops.NodeAction(context.Background(), "node-a", verb, m1Actor, m1Reason, "plat-2-"+verb); err != nil {
			t.Errorf("control: %s on the honest node: %v", verb, err)
		}
	}
}

func TestM1Ops_ARetryAfterAnAnswerWasLostCarriesTheSameKeyReplaysAndNeverDoubles(t *testing.T) {
	f := newM1Fake(t)
	_, ops := m1OpsFor(t, f, 2)
	f.fail("nodes.verb", m1FakeFault{applyThenDrop: true})
	res, err := ops.NodeAction(context.Background(), "node-a", "drain", m1Actor, m1Reason, "plat-77-nonce")
	if err != nil {
		t.Fatalf("a lost answer, retried: %v", err)
	}
	if !res.Operation.Replayed || res.Operation.Outcome != M1OutcomeApplied || !res.Node.Drained {
		t.Errorf("the second attempt must be the module's replay of the first answer: %+v", res.Operation)
	}
	posts := f.requests(http.MethodPost, "/v1/admin/nodes/node-a/drain")
	if len(posts) != 2 || posts[0].Idem != "plat-77-nonce" || posts[1].Idem != "plat-77-nonce" {
		t.Fatalf("the attempts were %+v, want two with the one key", posts)
	}
	if f.appliedCount() != 1 {
		t.Fatalf("%d changes applied for a drain that was sent twice, want exactly 1", f.appliedCount())
	}
	// the control: the same key with ANOTHER request is the module's 409, and changes nothing (the key is what makes a retry a retry)
	_, err = ops.NodeAction(context.Background(), "node-a", "drain", m1Actor, "another reason entirely", "plat-77-nonce")
	if e := m1Code(t, err); e.Code != M1CodeModuleError || e.ModuleCode != "idempotency_key_reused" || f.appliedCount() != 1 {
		t.Errorf("a reused key: %+v, %d changes applied", e, f.appliedCount())
	}
}

func TestM1Ops_EveryFailureIsOneClosedCodeAndNeverTheModulesWordsOrTheKey(t *testing.T) {
	f := newM1Fake(t)
	_, ops := m1OpsFor(t, f, 0)
	conflict := []map[string]string{{"field": "drained", "issue": "conflict"}}
	for i, c := range []struct {
		name   string
		fault  m1FakeFault
		code   string
		module string // the module's own code that may be passed on
		fields []FieldIssue
	}{
		{"a dial that needs a restart", m1FakeFault{status: 422, code: "restart_required", details: []map[string]string{{"field": "key", "issue": "forbidden_value"}}}, M1CodeRestartRequired, "", nil},
		{"a repeat of a move", m1FakeFault{status: 422, code: "unprocessable", details: conflict}, M1CodeAlreadyInState, "", []FieldIssue{{"drained", "conflict"}}},
		{"a value the module refuses", m1FakeFault{status: 400, code: "validation_failed", details: []map[string]string{{"field": "value", "issue": "out_of_range"}}}, M1CodeInvalidValue, "", []FieldIssue{{"value", "out_of_range"}}},
		{"an ordering rule", m1FakeFault{status: 400, code: "config_ordering_violation", details: []map[string]string{{"field": "queue_backoff_cap_seconds", "issue": "ordering"}}}, M1CodeInvalidValue, "", []FieldIssue{{"queue_backoff_cap_seconds", "ordering"}}},
		{"a field name that is a sentence", m1FakeFault{status: 400, code: "validation_failed", details: []map[string]string{{"field": "a long sentence", "issue": "whatever"}}}, M1CodeInvalidValue, "", nil},
		{"no health watcher", m1FakeFault{status: 503, code: "unavailable"}, M1CodeModuleUnavailable, "", nil},
		{"a fault of the module", m1FakeFault{status: 500, code: "internal_error"}, M1CodeModuleUnavailable, "", nil},
		{"a gateway", m1FakeFault{status: 502, code: "bad_gateway"}, M1CodeModuleUnavailable, "", nil},
		{"the rate limit", m1FakeFault{status: 429, code: "rate_limited", retry: "3"}, M1CodeRateLimited, "", nil},
		{"no such thing", m1FakeFault{status: 404, code: "not_found"}, M1CodeNotFound, "", nil},
		{"the platform's key refused", m1FakeFault{status: 401, code: "unauthenticated"}, M1CodeModuleError, "unauthenticated", nil},
		{"a key reused", m1FakeFault{status: 409, code: "idempotency_key_reused"}, M1CodeModuleError, "idempotency_key_reused", nil},
		{"a body too large", m1FakeFault{status: 413, code: "payload_too_large"}, M1CodeModuleError, "payload_too_large", nil},
		{"a code that is no identifier", m1FakeFault{status: 422, code: "Weird Code!"}, M1CodeModuleError, "", nil},
		{"a code that holds the key", m1FakeFault{status: 422, code: "x-" + m1OpKey}, M1CodeModuleError, "", nil},
		{"a method the module does not serve", m1FakeFault{status: 405, code: "method_not_allowed"}, M1CodeModuleError, "method_not_allowed", nil},
	} {
		f.fail("nodes.verb", c.fault)
		_, err := ops.NodeAction(context.Background(), "node-b", "drain", m1Actor, m1Reason, fmt.Sprintf("plat-%d-fault", i))
		e := m1Code(t, err)
		if e.Code != c.code || e.ModuleCode != c.module || fmt.Sprint(e.Fields) != fmt.Sprint(c.fields) || e.Unverified {
			t.Errorf("%s: got code %q module code %q fields %v unverified %v, want %q %q %v", c.name, e.Code, e.ModuleCode, e.Fields, e.Unverified, c.code, c.module, c.fields)
		}
		noLeak(t, c.name+": the error text", err.Error())
		noLeak(t, c.name+": the printed error", fmt.Sprintf("%v %+v %#v", e, e, e))
		if e.ModuleReason() != e.Code {
			t.Errorf("%s: the closed word of the audit row is %q, want the code %q", c.name, e.ModuleReason(), e.Code)
		}
	}
	// the control: with no fault planned the same call is a success, so each refusal above was the fault's
	if _, err := ops.NodeAction(context.Background(), "node-b", "drain", m1Actor, m1Reason, "plat-1-clean"); err != nil {
		t.Fatalf("control: %v", err)
	}
	// the set is closed
	known := map[string]bool{}
	for _, c := range M1Codes() {
		known[c] = true
	}
	if len(known) != 7 || M1CodeOf(nil) != "" || !known[M1CodeOf(errors.New("anything"))] || M1CodeOf(context.DeadlineExceeded) != M1CodeModuleUnavailable {
		t.Errorf("the closed set of codes is %v", M1Codes())
	}
}

func TestM1Ops_NoAnswerIsModuleUnavailable(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(400 * time.Millisecond) }))
	defer slow.Close()
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	for name, url := range map[string]string{"a module that does not answer in time": slow.URL, "a module that is not there": deadURL} {
		a, err := New(Settings{M1URL: url, M1OperatorKey: config.Secret(m1OpKey), Options: modclient.Options{Timeout: 100 * time.Millisecond}})
		if err != nil {
			t.Fatal(err)
		}
		ops, _ := a.M1()
		_, err = ops.NodeAction(context.Background(), "node-a", "drain", m1Actor, m1Reason, "plat-1-x")
		if e := m1Code(t, err); e.Code != M1CodeModuleUnavailable {
			t.Errorf("%s: %+v, want module_unavailable", name, e)
		}
		noLeak(t, name, err.Error())
		a.Close()
	}
}

func TestM1Ops_ANotFoundOfAListRouteMeansTheOperatorAPIIsNotMounted(t *testing.T) {
	f := newM1Fake(t)
	_, ops := m1OpsFor(t, f, 0)
	f.fail("nodes.list", m1FakeFault{status: 404, code: "not_found"})
	f.fail("config.list", m1FakeFault{status: 404, code: "not_found"})
	f.fail("audit.list", m1FakeFault{status: 404, code: "not_found"})
	if _, err := ops.Nodes(context.Background()); m1Code(t, err).Code != M1CodeModuleError || m1Code(t, err).ModuleCode != "not_found" {
		t.Errorf("the node list: %v", err)
	}
	if _, err := ops.Config(context.Background()); m1Code(t, err).Code != M1CodeModuleError {
		t.Errorf("the dial list: %v", err)
	}
	if _, err := ops.Audit(context.Background(), "", "", "", 0); m1Code(t, err).Code != M1CodeModuleError {
		t.Errorf("the audit list: %v", err)
	}
	// the control: a 404 of a route that names a thing IS that thing missing
	f.fail("nodes.get", m1FakeFault{status: 404, code: "not_found"})
	if _, err := ops.Node(context.Background(), "node-a"); m1Code(t, err).Code != M1CodeNotFound {
		t.Errorf("a node: %v", err)
	}
	// and a bare 404 (a proxy, a wrong address) is never "no such node"
	bare := httptest.NewServer(http.NotFoundHandler())
	defer bare.Close()
	a, _ := New(Settings{M1URL: bare.URL, M1OperatorKey: config.Secret(m1OpKey), Options: modclient.Options{Timeout: time.Second}})
	defer a.Close()
	o2, _ := a.M1()
	if _, err := o2.Node(context.Background(), "node-a"); m1Code(t, err).Code != M1CodeModuleError {
		t.Errorf("a bare 404: %v, want module_error", err)
	}
}

func TestM1Ops_TheWarmupCapIsSetRemovedAndVerified(t *testing.T) {
	f := newM1Fake(t)
	_, ops := m1OpsFor(t, f, 0)
	ctx := context.Background()
	n25 := 25
	res, err := ops.SetWarmupCap(ctx, "node-a", &n25, m1Actor, m1Reason, "plat-1-cap")
	if err != nil || res.Node.Warmup.CapOverride == nil || *res.Node.Warmup.CapOverride != 25 || res.Operation.Action != "node.warmup_cap.set" {
		t.Fatalf("set: %+v, %v", res, err)
	}
	var body map[string]json.RawMessage
	reqs := f.requests(http.MethodPut, "/v1/admin/nodes/node-a/warmup-cap")
	if err := json.Unmarshal(reqs[0].Body, &body); err != nil || string(body["cap"]) != "25" || len(body) != 4 {
		t.Errorf("the set body is %s, want cap 25 and the three identification fields", reqs[0].Body)
	}
	res, err = ops.SetWarmupCap(ctx, "node-a", nil, m1Actor, m1Reason, "plat-2-cap")
	if err != nil || res.Node.Warmup.CapOverride != nil || res.Operation.Action != "node.warmup_cap.clear" {
		t.Fatalf("clear: %+v, %v", res, err)
	}
	reqs = f.requests(http.MethodPut, "/v1/admin/nodes/node-a/warmup-cap")
	if err := json.Unmarshal(reqs[1].Body, &body); err != nil || string(body["cap"]) != "null" {
		t.Errorf("the clear body is %s, want cap null (the member present, not omitted)", reqs[1].Body)
	}
	// a second removal is a repeat; a cap of 0 is refused WITHOUT a request; one over the ceiling is the module's refusal of the field
	if _, err := ops.SetWarmupCap(ctx, "node-a", nil, m1Actor, m1Reason, "plat-3-cap"); m1Code(t, err).Code != M1CodeAlreadyInState {
		t.Errorf("a second removal: %v", err)
	}
	n0, n9 := 0, 9999
	n := len(f.requests("", ""))
	if _, err := ops.SetWarmupCap(ctx, "node-a", &n0, m1Actor, m1Reason, "plat-4-cap"); m1Code(t, err).Code != M1CodeInvalidValue || len(f.requests("", "")) != n {
		t.Errorf("a cap of 0: %v (requests %d, want %d)", err, len(f.requests("", "")), n)
	}
	_, err = ops.SetWarmupCap(ctx, "node-a", &n9, m1Actor, m1Reason, "plat-5-cap")
	if e := m1Code(t, err); e.Code != M1CodeInvalidValue || len(e.Fields) != 1 || e.Fields[0] != (FieldIssue{"cap", "out_of_range"}) {
		t.Errorf("a cap over the ceiling: %+v", e)
	}
	// the control: a module that answers 200 and does not hold the cap is Unverified
	f.with(func() { f.nodes["node-b"].lying = true })
	if _, err := ops.SetWarmupCap(ctx, "node-b", &n25, m1Actor, m1Reason, "plat-6-cap"); !m1Code(t, err).Unverified {
		t.Errorf("a cap the module did not keep: %v", err)
	}
}

func TestM1Ops_ADialIsReadSetReadBackAndClearedAndEveryWriteIsVerified(t *testing.T) {
	f := newM1Fake(t)
	_, ops := m1OpsFor(t, f, 0)
	ctx := context.Background()
	entries, err := ops.Config(ctx)
	if err != nil || len(entries) != 6 || entries[0].Key != "fallback_mode" {
		t.Fatalf("Config: %d entries (%v), first %q", len(entries), err, entries[0].Key)
	}
	by := map[string]M1ConfigEntry{}
	for _, e := range entries {
		by[e.Key] = e
	}
	if e := by["listen_addr"]; e.Reloadable || e.RestartReason == nil || *e.RestartReason == "" {
		t.Errorf("a restart-only dial = %+v", e)
	}
	if e := by["pepper"]; !e.Secret || string(e.Value) != "null" || !e.EnvSet {
		t.Errorf("a secret dial = %+v: it must carry no value and say it is set", e)
	}
	if e := by["queue_drain_batch_size"]; !e.Reloadable || e.Source != "env" || e.Override != nil || string(e.Value) != "10" {
		t.Errorf("a reloadable dial = %+v", e)
	}

	res, err := ops.SetConfig(ctx, "queue_drain_batch_size", json.RawMessage(`25`), m1Actor, m1Reason, "plat-1-cfg")
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Config.Value) != "25" || res.Config.Source != "override" || res.Config.Override == nil || res.Operation.Action != "config.set" || res.Operation.Outcome != M1OutcomeApplied || res.Operation.ID == nil {
		t.Errorf("set: %+v", res)
	}
	// the READ BACK: a GET of the dial comes after the PUT
	var order []string
	for _, r := range f.requests("", "/v1/admin/config/queue_drain_batch_size") {
		order = append(order, r.Method)
	}
	if strings.Join(order, ",") != "PUT,GET" {
		t.Errorf("the requests on the dial were %v, want the PUT and then the GET that reads it back", order)
	}
	put := f.requests(http.MethodPut, "/v1/admin/config/queue_drain_batch_size")[0]
	var body map[string]json.RawMessage
	if err := json.Unmarshal(put.Body, &body); err != nil || len(body) != 4 || string(body["value"]) != "25" || put.Idem != "plat-1-cfg" {
		t.Errorf("the PUT is %s with the key %q", put.Body, put.Idem)
	}
	// a value equal to the one in force is a success that changed nothing and wrote nothing
	n := f.appliedCount()
	res, err = ops.SetConfig(ctx, "queue_drain_batch_size", json.RawMessage(`25`), m1Actor, m1Reason, "plat-2-cfg")
	if err != nil || res.Operation.Outcome != M1OutcomeUnchanged || res.Operation.ID != nil || f.appliedCount() != n {
		t.Errorf("the same value again: %+v, %v", res.Operation, err)
	}
	// clear: the override goes, the environment's value is back (read again), and a second clear is a repeat
	res, err = ops.ClearConfig(ctx, "queue_drain_batch_size", m1Actor, m1Reason, "plat-3-cfg")
	if err != nil || res.Config.Source != "env" || res.Config.Override != nil || string(res.Config.Value) != "10" || res.Operation.Action != "config.clear" {
		t.Fatalf("clear: %+v, %v", res, err)
	}
	if _, err := ops.ClearConfig(ctx, "queue_drain_batch_size", m1Actor, m1Reason, "plat-4-cfg"); m1Code(t, err).Code != M1CodeAlreadyInState {
		t.Errorf("a second clear: %v", err)
	}

	// refusals: a restart-only dial, an ordering rule, a value of the wrong kind, an unknown dial
	for _, c := range []struct {
		name, key, value, code string
		fields                 []FieldIssue
	}{
		{"a restart-only dial", "listen_addr", `":9090"`, M1CodeRestartRequired, nil},
		{"an ordering rule", "queue_backoff_cap_seconds", `3`, M1CodeInvalidValue, []FieldIssue{{"queue_backoff_cap_seconds", "ordering"}}},
		{"a value of the wrong kind", "queue_drain_batch_size", `"many"`, M1CodeInvalidValue, []FieldIssue{{"value", "malformed"}}},
		{"a value out of range", "queue_drain_batch_size", `0`, M1CodeInvalidValue, []FieldIssue{{"value", "out_of_range"}}},
		{"an unknown dial", "no_such_dial", `1`, M1CodeNotFound, nil},
	} {
		_, err := ops.SetConfig(ctx, c.key, json.RawMessage(c.value), m1Actor, m1Reason, "plat-9-"+c.key)
		if e := m1Code(t, err); e.Code != c.code || fmt.Sprint(e.Fields) != fmt.Sprint(c.fields) {
			t.Errorf("%s: %+v, want %s %v", c.name, e, c.code, c.fields)
		}
	}
	if string(by["listen_addr"].Value) != `":8080"` {
		t.Fatal("setup")
	}
	// values module 1 has no kind for never leave this process
	sent := len(f.requests("", ""))
	for _, v := range []string{`null`, `{"a":1}`, `[1]`, ``, `nope`, strings.Repeat("1", 70<<10)} {
		if _, err := ops.SetConfig(ctx, "queue_drain_batch_size", json.RawMessage(v), m1Actor, m1Reason, "plat-8-x"); m1Code(t, err).Code != M1CodeInvalidValue {
			t.Errorf("the value %.20q: %v, want invalid_value", v, err)
		}
	}
	if len(f.requests("", "")) != sent {
		t.Error("a value that is no scalar was sent to the module")
	}
	// the controls: a module that answers 200 and keeps the old value, and one that keeps the override it was told to clear, are Unverified failures, not successes
	f.with(func() { f.noEffect = true })
	_, err = ops.SetConfig(ctx, "queue_drain_batch_size", json.RawMessage(`77`), m1Actor, m1Reason, "plat-7-cfg")
	if e := m1Code(t, err); e.Code != M1CodeModuleError || !e.Unverified {
		t.Errorf("a write the read back does not show: %+v", e)
	}
	f.with(func() { f.noEffect = false })
	if _, err := ops.SetConfig(ctx, "queue_drain_batch_size", json.RawMessage(`77`), m1Actor, m1Reason, "plat-7b-cfg"); err != nil {
		t.Fatalf("control: the same write on a module that keeps it: %v", err)
	}
	f.with(func() { f.lieCleared = true })
	if _, err := ops.ClearConfig(ctx, "queue_drain_batch_size", m1Actor, m1Reason, "plat-8-cfg"); !m1Code(t, err).Unverified {
		t.Errorf("a clear the read back does not show: %v", err)
	}
}

func TestM1Ops_TheAuditIsReadNewestFirstWithItsFiltersAndNothingElse(t *testing.T) {
	f := newM1Fake(t)
	_, ops := m1OpsFor(t, f, 0)
	ctx := context.Background()
	for i, verb := range []string{"drain", "undrain"} {
		if _, err := ops.NodeAction(ctx, "node-a", verb, m1Actor, m1Reason, fmt.Sprintf("plat-%d-aud", i)); err != nil {
			t.Fatal(err)
		}
	}
	page, err := ops.Audit(ctx, "", "", "", 0)
	if err != nil || len(page.Items) != 2 || page.Items[0].Action != "node.undrain" || page.Items[1].Action != "node.drain" || page.NextCursor != "" {
		t.Fatalf("the audit = %+v, %v", page, err)
	}
	if e := page.Items[0]; e.RequestedBy != "Ada Admin" || e.RequestedByID != m1Admin || e.Reason != m1Reason || e.IdempotencyKey == nil || *e.IdempotencyKey != "plat-1-aud" || e.OperatorKeyID == "" {
		t.Errorf("an entry = %+v", e)
	}
	page, err = ops.Audit(ctx, "node.drain", "node-a", "", 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].Action != "node.drain" {
		t.Fatalf("filtered: %+v, %v", page, err)
	}
	q := f.requests(http.MethodGet, "/v1/admin/audit")
	if got := q[len(q)-1].Query; !strings.Contains(got, "action=node.drain") || !strings.Contains(got, "target=node-a") || !strings.Contains(got, "limit=1") {
		t.Errorf("the query is %q", got)
	}
	// a filter module 1 does not have is refused WITHOUT a request
	n := len(f.requests("", ""))
	for _, c := range []struct {
		action, target, cursor string
		limit                  int
	}{
		{"node.destroy", "", "", 0}, {"", "a b", "", 0}, {"", "", "not a cursor!", 0}, {"", "", "", 201}, {"", "", "", -1},
	} {
		if _, err := ops.Audit(ctx, c.action, c.target, c.cursor, c.limit); m1Code(t, err).Code != M1CodeInvalidValue {
			t.Errorf("the filter %+v: %v, want invalid_value", c, err)
		}
	}
	if len(f.requests("", "")) != n {
		t.Error("a filter that is wrong was sent to the module")
	}
	// every action name module 1 has is one this client lets through
	if len(M1AuditActions()) != 9 {
		t.Errorf("M1AuditActions = %v, want module 1's nine", M1AuditActions())
	}
}

func TestM1Ops_WhatCannotBeSentIsRefusedBeforeAnythingIsSent(t *testing.T) {
	f := newM1Fake(t)
	_, ops := m1OpsFor(t, f, 0)
	ctx := context.Background()
	for _, c := range []struct {
		name string
		who  M1Actor
		why  string
		key  string
		node string
	}{
		{"an administrator id that is no uuid", M1Actor{Name: "Ada", ID: "not-a-uuid"}, m1Reason, "plat-1-a", "node-a"},
		{"a reason that is too short", m1Actor, "ab", "plat-1-b", "node-a"},
		{"a reason with a control character", m1Actor, "the node\nis ill", "plat-1-c", "node-a"},
		{"a reason with white space around it", m1Actor, " a reason ", "plat-1-d", "node-a"},
		{"a key with a space", m1Actor, m1Reason, "plat 1", "node-a"},
		{"a key that is empty", m1Actor, m1Reason, "", "node-a"},
		{"a key that is too long", m1Actor, m1Reason, strings.Repeat("k", 129), "node-a"},
	} {
		_, err := ops.NodeAction(ctx, c.node, "drain", c.who, c.why, c.key)
		if e := m1Code(t, err); e.Code != M1CodeInvalidValue {
			t.Errorf("%s: %+v, want invalid_value", c.name, e)
		}
	}
	if n := len(f.requests("", "")); n != 0 {
		t.Fatalf("%d request(s) reached the module for arguments that can never be sent", n)
	}
	// the control: the same call with good arguments is sent, and a blank display name becomes the id
	if _, err := ops.NodeAction(ctx, "node-a", "drain", M1Actor{Name: "  \n ", ID: m1Admin}, m1Reason, "plat-1-ok"); err != nil {
		t.Fatalf("control: %v", err)
	}
	var body map[string]string
	_ = json.Unmarshal(f.requests(http.MethodPost, "/v1/admin/nodes/node-a/drain")[0].Body, &body)
	if body["requested_by"] != m1Admin {
		t.Errorf("a blank display name was sent as %q, want the administrator's id", body["requested_by"])
	}
	long := M1Actor{Name: strings.Repeat("é", 150), ID: m1Admin}
	if _, err := ops.NodeAction(ctx, "node-a", "undrain", long, m1Reason, "plat-2-ok"); err != nil {
		t.Fatalf("a long name: %v", err)
	}
	_ = json.Unmarshal(f.requests(http.MethodPost, "/v1/admin/nodes/node-a/undrain")[0].Body, &body)
	if n := len([]rune(body["requested_by"])); n != 100 {
		t.Errorf("a 150-character name was sent as %d characters, want 100", n)
	}
}

func TestM1Ops_TheOperatorKeyIsOnTheWireAndNowhereElse(t *testing.T) {
	f := newM1Fake(t)
	a, ops := m1OpsFor(t, f, 0)
	for _, v := range []any{a, *a, ops, *ops} {
		for _, s := range []string{fmt.Sprint(v), fmt.Sprintf("%v", v), fmt.Sprintf("%+v", v), fmt.Sprintf("%#v", v), fmt.Sprintf("%s", v), fmt.Sprintf("%q", v)} {
			if strings.Contains(s, m1OpKey) || strings.Contains(s, "operator-key") {
				t.Errorf("the key was printed: %q", s)
			}
		}
	}
	var sink strings.Builder
	slog.New(slog.NewJSONHandler(&sink, nil)).Info("client", "m1", ops, "admin", a)
	if strings.Contains(sink.String(), m1OpKey) {
		t.Errorf("the key reached a log line: %s", sink.String())
	}
	// an error built from a module that echoes the key (in its code, which is the one text that survives)
	f.fail("nodes.verb", m1FakeFault{status: 400, code: "echo-" + m1OpKey})
	_, err := ops.NodeAction(context.Background(), "node-a", "drain", m1Actor, m1Reason, "plat-1-k")
	noLeak(t, "an error built from an answer that echoes the key", fmt.Sprintf("%v %+v", err, err))
	// the control: the key IS what the module was sent
	if r := f.requests("", "/v1/admin/nodes/node-a/drain"); len(r) != 1 || r[0].Auth != "Bearer "+m1OpKey {
		t.Errorf("the key was not on the wire: %+v", r)
	}
	// a key that cannot be a bearer token is refused at start, and the error names neither the key nor the address
	_, err = New(Settings{M1URL: f.srv.URL, M1OperatorKey: config.Secret("two words-" + strings.Repeat("x", 40))})
	if err == nil || strings.Contains(err.Error(), "two words") || strings.Contains(err.Error(), f.srv.URL) {
		t.Errorf("a key with a space: %v", err)
	}
}

func TestAdmin_M1IsConfiguredByTheAddressAndTheKeyAndTheHealthRowSaysSo(t *testing.T) {
	f := newM1Fake(t)
	f.mu.Lock()
	f.mu.Unlock()
	cases := []struct {
		name       string
		s          Settings
		configured bool
		admin      bool
	}{
		{"the address and the key", Settings{M1URL: f.srv.URL, M1OperatorKey: config.Secret(m1OpKey)}, true, true},
		{"the address alone", Settings{M1URL: f.srv.URL}, false, false},
		{"the key alone", Settings{M1OperatorKey: config.Secret(m1OpKey)}, false, false},
		{"neither", Settings{}, false, false},
	}
	for _, c := range cases {
		c.s.Options = modclient.Options{Timeout: time.Second}
		c.s.SummaryTTL = -1
		a, err := New(c.s)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		ops, err := a.M1()
		var me *Error
		switch {
		case c.configured && (err != nil || ops == nil):
			t.Errorf("%s: M1() = %v, %v, want a client", c.name, ops, err)
		case !c.configured && (!errors.As(err, &me) || me.Reason != ReasonUnconfigured || me.Module != modclient.M1 || ops != nil):
			t.Errorf("%s: M1() = %v, %v, want ReasonUnconfigured for m1", c.name, ops, err)
		}
		if a.M1Configured() != c.configured {
			t.Errorf("%s: M1Configured = %v, want %v", c.name, a.M1Configured(), c.configured)
		}
		rows := a.Health(context.Background())
		if rows[0].Module != "m1" || rows[0].AdminConfigured != c.admin || rows[0].Admin != nil {
			t.Errorf("%s: module 1's health row = %+v, want admin_configured %v and no summary", c.name, rows[0], c.admin)
		}
		if rows[0].Configured != (c.s.M1URL != "") {
			t.Errorf("%s: configured = %v", c.name, rows[0].Configured)
		}
		a.Close()
	}
	// a nil Admin has nothing configured and does not panic
	var none *Admin
	if none.M1Configured() {
		t.Error("a nil Admin says module 1 is configured")
	}
	if _, err := none.M1(); err == nil {
		t.Error("a nil Admin answered a client")
	}
	if rows := none.Health(context.Background()); rows[0].AdminConfigured {
		t.Error("a nil Admin says module 1's operator key is configured")
	}
	// FromConfig reads the dial
	a, err := FromConfig(config.Config{M1URL: f.srv.URL, M1OperatorKey: config.Secret(m1OpKey)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.M1(); err != nil {
		t.Errorf("FromConfig did not build module 1's operator client: %v", err)
	}
	// the module 2 and 3 clients never carry module 1's key: the probe client of module 1 holds a placeholder and sends no credential
	if _, err := a.Ops(modclient.M1); err == nil {
		t.Error("Ops(m1) answered a client: module 1's operator API is M1")
	}
}

// TestFromConfig_EachModuleIsGivenItsOwnOperatorKeyAndNoOther: the three operator keys come from three dials and each reaches only its own module. A module 1 key sent to module 2 or 3 (or module 2's to module 1)
// would hand one module the credential of another, so the test reads what each fake module was presented with. The paired control is the module that is given nothing it should not have: all four reads succeed.
func TestFromConfig_EachModuleIsGivenItsOwnOperatorKeyAndNoOther(t *testing.T) {
	const k2, k3 = "operator-key-of-module-two-canary-canary", "operator-key-of-module-three-canary-canary"
	var seen2, seen3 []string
	var mu sync.Mutex // the fake servers answer on their own goroutines: the slices are shared with the test (the first runner run's race detector said so)
	other := func(seen *[]string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			*seen = append(*seen, r.Header.Get("Authorization"))
			mu.Unlock()
			writeFake(w, 200, map[string]any{"items": []any{}, "next_cursor": nil})
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	s2, s3 := other(&seen2), other(&seen3)
	f := newM1Fake(t)
	a, err := FromConfig(config.Config{
		M1URL: f.srv.URL, M2URL: s2.URL, M3URL: s3.URL,
		M1OperatorKey: config.Secret(m1OpKey), M2AdminToken: config.Secret(k2), M3AdminToken: config.Secret(k3),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	m1, err := a.M1()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m1.Nodes(context.Background()); err != nil {
		t.Fatalf("module 1 refused the key it was configured with (or was given another): %v", err)
	}
	for _, m := range []modclient.Module{modclient.M2, modclient.M3} {
		ops, err := a.Ops(m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ops.ListAccounts(context.Background(), AccountFilter{}, "", 0); err != nil {
			t.Fatalf("%s: %v", m, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen2) != 1 || seen2[0] != "Bearer "+k2 || len(seen3) != 1 || seen3[0] != "Bearer "+k3 {
		t.Errorf("module 2 was presented %v and module 3 %v, want only their own keys", seen2, seen3)
	}
	for _, r := range f.requests("", "") {
		if r.Auth != "Bearer "+m1OpKey {
			t.Errorf("module 1 was presented %q", r.Auth)
		}
	}
	if len(f.requests("", "")) != 1 {
		t.Errorf("module 1 saw %d requests, want the one", len(f.requests("", "")))
	}
	// the anonymous probes of every module send no credential at all (the health route)
	_ = a.Health(context.Background())
	for _, r := range f.requests("", "/v1/admin") {
		if r.Auth != "Bearer "+m1OpKey {
			t.Errorf("an operator request of module 1 carried %q", r.Auth)
		}
	}
}
