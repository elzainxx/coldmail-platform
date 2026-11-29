package adminapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The fake module 1 of these tests speaks the wire format of module 1's operator API as its code writes it (control-plane/internal/operator and Docs/operator-api.md at the head the platform is built against): the
// bearer key, the envelope, the three identification fields of every write, the Idempotency-Key that answers the FIRST answer again, the 422 `unprocessable` of a repeated move, the 422 `restart_required`, the
// dials with their ordering rule, the audit list. It plants a CANARY in everything a module might leak (a message in every error, an address and a token in every node) and the tests require that none of it comes out.

const (
	// m1oKey is the fake's operator key, and what the tests require to appear nowhere but on the wire.
	m1oKey = "m1-operator-canary-canary-canary-x"
	// m1oLeak is what the fake puts where a module must not be believed: the `message` of every error and the members of a node the console must never show.
	m1oLeak   = "CANARY-M1-WORDS-6671 postgres://user:pw@10.0.0.9/db"
	m1oReason = "the node is being re-racked"
)

var m1oUUIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type m1oNode struct {
	id               string
	label            string
	drained, hold    bool
	capOverride      int // 0: none
	reauditAt        string
	healthQuarantine bool
	lying            bool // a move answers 200 and changes nothing
}

type m1oDial struct {
	key, vtype    string
	reloadable    bool
	restartReason string
	value, env    json.RawMessage
	override      bool
	secret        bool
	envSet        bool
}

type m1oReq struct {
	Method, Path, Query, Idem, Auth string
	Body                            []byte
}

type m1oStored struct {
	fingerprint string
	status      int
	body        map[string]any
}

type m1oAudit struct {
	ID, At, Action, Target, By, ByID, Reason, Idem string
	Before, After                                  any
}

// m1oFault is an answer the fake gives instead of the real one, once.
type m1oFault struct {
	status        int
	code          string
	details       []map[string]string
	retry         string
	applyThenDrop bool // apply the move, remember the key, and close the connection without answering: an answer lost in the network
}

type m1oFake struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	nodes      map[string]*m1oNode
	dials      map[string]*m1oDial
	idem       map[string]m1oStored
	reqs       []m1oReq
	audit      []m1oAudit
	opSeq      int
	applied    int // changes that really happened (a replay and a refusal add none)
	faults     map[string][]m1oFault
	noEffect   bool // a dial write answers 200 and changes nothing
	lieCleared bool // a clear answers 200 and keeps the override
	noWatcher  bool // a re-audit answers 503
	onWrite    func(r *http.Request)
}

func newM1oFake(t *testing.T) *m1oFake {
	t.Helper()
	f := &m1oFake{t: t, nodes: map[string]*m1oNode{}, dials: map[string]*m1oDial{}, idem: map[string]m1oStored{}, faults: map[string][]m1oFault{}}
	for _, n := range []*m1oNode{{id: "node-a", label: "Frankfurt 1"}, {id: "node-b"}, {id: "node-c", healthQuarantine: true}} {
		f.nodes[n.id] = n
	}
	for _, d := range []*m1oDial{
		{key: "queue_drain_batch_size", vtype: "integer", reloadable: true, value: json.RawMessage(`10`), env: json.RawMessage(`10`)},
		{key: "queue_backoff_base_seconds", vtype: "integer", reloadable: true, value: json.RawMessage(`5`), env: json.RawMessage(`5`)},
		{key: "queue_backoff_cap_seconds", vtype: "integer", reloadable: true, value: json.RawMessage(`600`), env: json.RawMessage(`600`)},
		{key: "fallback_mode", vtype: "string", reloadable: true, value: json.RawMessage(`"off"`), env: json.RawMessage(`"off"`)},
		{key: "listen_addr", vtype: "string", restartReason: "Bound to the listener once, when the server starts.", value: json.RawMessage(`":8080"`), env: json.RawMessage(`":8080"`), envSet: true},
		{key: "pepper", vtype: "string", secret: true, restartReason: "Key material: never shown, never changed through an API.", envSet: true},
		{key: "external_zerobounce_base_url", vtype: "string", restartReason: "The vendor adapter is built once at start with it.", value: json.RawMessage(`"https://vendor.example.test/v2?token=CANARY-URL-TOKEN"`), env: json.RawMessage(`"https://vendor.example.test/v2?token=CANARY-URL-TOKEN"`), envSet: true},
	} {
		f.dials[d.key] = d
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/admin/nodes", f.guard("nodes.list", f.nodeList))
	mux.HandleFunc("GET /v1/admin/nodes/{id}", f.guard("nodes.get", f.nodeGet))
	mux.HandleFunc("POST /v1/admin/nodes/{id}/{verb}", f.guard("nodes.verb", f.nodeVerb))
	mux.HandleFunc("PUT /v1/admin/nodes/{id}/warmup-cap", f.guard("nodes.cap", f.nodeCap))
	mux.HandleFunc("GET /v1/admin/config", f.guard("config.list", f.configList))
	mux.HandleFunc("GET /v1/admin/config/{key}", f.guard("config.get", f.configGet))
	mux.HandleFunc("PUT /v1/admin/config/{key}", f.guard("config.put", f.configPut))
	mux.HandleFunc("POST /v1/admin/config/{key}/clear", f.guard("config.clear", f.configClear))
	mux.HandleFunc("GET /v1/admin/audit", f.guard("audit.list", f.auditList))
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *m1oFake) fail(name string, faults ...m1oFault) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults[name] = append(f.faults[name], faults...)
}

func (f *m1oFake) envelope(w http.ResponseWriter, status int, code string, details []map[string]string, retry string) {
	env := map[string]any{"code": code, "message": m1oLeak, "request_id": "018f0000-0000-7000-8000-00000000ffff"}
	if details != nil {
		env["details"] = details
	}
	if retry != "" {
		w.Header().Set("Retry-After", retry)
	}
	m1oWrite(w, status, map[string]any{"error": env})
}

// guard records the request, checks the key, serves a planned fault and otherwise the handler. The handler runs with the fake's lock held.
func (f *m1oFake) guard(name string, h func(w http.ResponseWriter, r *http.Request, body []byte, idem string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := m1oRead(r)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.reqs = append(f.reqs, m1oReq{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Idem: r.Header.Get("Idempotency-Key"), Auth: r.Header.Get("Authorization"), Body: body})
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Authorization") != "Bearer "+m1oKey {
			f.envelope(w, 401, "unauthenticated", nil, "")
			return
		}
		if q := f.faults[name]; len(q) > 0 {
			ft := q[0]
			f.faults[name] = q[1:]
			if !ft.applyThenDrop {
				f.envelope(w, ft.status, ft.code, ft.details, ft.retry)
				return
			}
			h(httptest.NewRecorder(), r, body, r.Header.Get("Idempotency-Key")) // the move is made and remembered, the answer never arrives
			if hj, ok := w.(http.Hijacker); ok {
				if c, _, err := hj.Hijack(); err == nil {
					_ = c.Close()
				}
			}
			return
		}
		if f.onWrite != nil && r.Method != http.MethodGet {
			f.onWrite(r) // what the platform had on record at the moment module 1 was asked (the lock is held: the hook reads the platform's sink, never the fake)
		}
		h(w, r, body, r.Header.Get("Idempotency-Key"))
	}
}

// ---- the node object ----------------------------------------------------------------------------------------------------------------------------------------------------------

func (n *m1oNode) view() map[string]any {
	state := "active"
	switch {
	case n.hold || n.healthQuarantine:
		state = "quarantined"
	case n.drained:
		state = "drained"
	}
	q := map[string]any{"active": false, "source": nil, "reason": nil, "at": nil, "by": nil}
	switch {
	case n.hold:
		q = map[string]any{"active": true, "source": "operator", "reason": "held by an operator", "at": "2026-11-29T09:00:00Z", "by": "Ada"}
	case n.healthQuarantine:
		q = map[string]any{"active": true, "source": "health", "reason": nil, "at": nil, "by": nil}
	}
	var label, ro any
	if n.label != "" {
		label = n.label
	}
	if n.reauditAt != "" {
		ro = n.reauditAt
	}
	var capOverride any
	eff := 50
	if n.capOverride > 0 {
		capOverride, eff = n.capOverride, n.capOverride
	}
	blocked := any(nil)
	switch {
	case n.drained:
		blocked = "drained"
	case n.hold:
		blocked = "operator_quarantine"
	case n.healthQuarantine:
		blocked = "not_active"
	}
	return map[string]any{
		"id": n.id, "label": label, "state": state, "status": "active", "configured": true, "registered": true, "configured_enabled": true,
		"drained": n.drained, "drained_reason": nil, "drained_at": nil, "drained_by": nil, "quarantine": q, "port25_open": true,
		"registered_at": "2026-11-29T08:00:00Z", "promoted": true,
		"last_audit":  map[string]any{"at": "2026-11-29T09:00:00Z", "green": true, "failed": []string{}, "reaudit_pending": n.reauditAt != "", "reaudit_requested_at": ro},
		"eligibility": map[string]any{"eligible": blocked == nil, "blocked_by": blocked},
		"warmup":      map[string]any{"window_start": "2026-11-29T00:00:00Z", "count": 12, "cap": 50, "current": true, "cap_override": capOverride, "global_cap": 50, "effective_cap": eff, "ceiling": 5000},
		"updated_at":  "2026-11-29T09:00:00Z",
		// what a module must never send and a client must never copy
		"base_url": "http://10.0.0.9:3000", "token": m1oLeak, "warnings": map[string]any{"ptr": m1oLeak},
	}
}

func (n *m1oNode) state() map[string]any {
	var c any
	if n.capOverride > 0 {
		c = n.capOverride
	}
	var ra any
	if n.reauditAt != "" {
		ra = n.reauditAt
	}
	return map[string]any{"drained": n.drained, "quarantine_hold": n.hold, "warmup_cap_override": c, "audit_requested_at": ra}
}

func (f *m1oFake) nodeList(w http.ResponseWriter, _ *http.Request, _ []byte, _ string) {
	ids := make([]string, 0, len(f.nodes))
	for id := range f.nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	items := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		items = append(items, f.nodes[id].view())
	}
	m1oWrite(w, 200, map[string]any{"items": items, "next_cursor": nil})
}

func (f *m1oFake) nodeGet(w http.ResponseWriter, r *http.Request, _ []byte, _ string) {
	n, ok := f.nodes[r.PathValue("id")]
	if !ok {
		f.envelope(w, 404, "not_found", nil, "")
		return
	}
	m1oWrite(w, 200, n.view())
}

// ---- the identification fields, the key, the operation ------------------------------------------------------------------------------------------------------------------------

type m1oIdent struct {
	Reason        *string `json:"reason"`
	RequestedBy   *string `json:"requested_by"`
	RequestedByID *string `json:"requested_by_id"`
}

func (i m1oIdent) problems() []map[string]string {
	var bad []map[string]string
	add := func(field, issue string) { bad = append(bad, map[string]string{"field": field, "issue": issue}) }
	switch {
	case i.Reason == nil:
		add("reason", "required")
	case len([]rune(strings.TrimSpace(*i.Reason))) < 3 || len([]rune(strings.TrimSpace(*i.Reason))) > 500:
		add("reason", "out_of_range")
	}
	switch {
	case i.RequestedBy == nil:
		add("requested_by", "required")
	case len([]rune(strings.TrimSpace(*i.RequestedBy))) < 1 || len([]rune(*i.RequestedBy)) > 100:
		add("requested_by", "out_of_range")
	}
	switch {
	case i.RequestedByID == nil:
		add("requested_by_id", "required")
	case !m1oUUIDRe.MatchString(*i.RequestedByID):
		add("requested_by_id", "malformed")
	}
	return bad
}

// decode reads a write body of the route's own members only (an unknown member is a 400, like module 1's).
func (f *m1oFake) decode(w http.ResponseWriter, body []byte, into any) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		f.envelope(w, 400, "validation_failed", []map[string]string{{"field": "body", "issue": "malformed"}}, "")
		return false
	}
	return true
}

func (f *m1oFake) nextOp() string {
	f.opSeq++
	return fmt.Sprintf("018f0000-0000-7000-8000-%012d", f.opSeq)
}

// replayOrRefuse answers a key that was already used: the same request gets the FIRST answer again (`replayed` true), another request is a 409. It reports whether it answered.
func (f *m1oFake) replayOrRefuse(w http.ResponseWriter, idem, fingerprint string) bool {
	if idem == "" {
		return false
	}
	st, ok := f.idem[idem]
	if !ok {
		return false
	}
	if st.fingerprint != fingerprint {
		f.envelope(w, 409, "idempotency_key_reused", nil, "")
		return true
	}
	out := map[string]any{}
	for k, v := range st.body {
		out[k] = v
	}
	op := map[string]any{}
	for k, v := range st.body["operation"].(map[string]any) {
		op[k] = v
	}
	op["replayed"] = true
	out["operation"] = op
	w.Header().Set("Idempotent-Replayed", "true")
	m1oWrite(w, st.status, out)
	return true
}

func (f *m1oFake) record(action, target string, ident m1oIdent, idem string, before, after any) string {
	id := f.nextOp()
	f.audit = append(f.audit, m1oAudit{ID: id, At: "2026-11-29T09:00:01Z", Action: action, Target: target, By: *ident.RequestedBy, ByID: *ident.RequestedByID, Reason: *ident.Reason, Idem: idem, Before: before, After: after})
	f.applied++
	return id
}

func m1oOp(id any, action, target, outcome string, before, after any) map[string]any {
	var at any
	if id != nil {
		at = "2026-11-29T09:00:01Z"
	}
	return map[string]any{"id": id, "action": action, "target": target, "at": at, "outcome": outcome, "replayed": false, "before": before, "after": after}
}

func (f *m1oFake) conflict(w http.ResponseWriter, field string) {
	f.envelope(w, 422, "unprocessable", []map[string]string{{"field": field, "issue": "conflict"}}, "")
}

func (f *m1oFake) nodeVerb(w http.ResponseWriter, r *http.Request, body []byte, idem string) {
	n, ok := f.nodes[r.PathValue("id")]
	if !ok {
		f.envelope(w, 404, "not_found", nil, "")
		return
	}
	verb := r.PathValue("verb")
	switch verb {
	case "drain", "undrain", "quarantine", "unquarantine", "reaudit":
	default:
		f.envelope(w, 404, "not_found", nil, "")
		return
	}
	var ident m1oIdent
	if !f.decode(w, body, &ident) {
		return
	}
	if bad := ident.problems(); len(bad) > 0 {
		f.envelope(w, 400, "validation_failed", bad, "")
		return
	}
	fp := strings.Join([]string{verb, n.id, *ident.Reason, *ident.RequestedBy, *ident.RequestedByID}, "\x00")
	if f.replayOrRefuse(w, idem, fp) {
		return
	}
	if idem != "" && !regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`).MatchString(idem) {
		f.envelope(w, 400, "validation_failed", []map[string]string{{"field": "Idempotency-Key", "issue": "malformed"}}, "")
		return
	}
	before := n.state()
	switch verb {
	case "drain":
		if n.drained {
			f.conflict(w, "drained")
			return
		}
		if !n.lying {
			n.drained = true
		}
	case "undrain":
		if !n.drained {
			f.conflict(w, "drained")
			return
		}
		if !n.lying {
			n.drained = false
		}
	case "quarantine":
		if n.hold {
			f.conflict(w, "quarantined")
			return
		}
		if !n.lying {
			n.hold = true
		}
	case "unquarantine":
		switch {
		case n.healthQuarantine && !n.hold:
			f.conflict(w, "quarantine_source")
			return
		case !n.hold:
			f.conflict(w, "quarantined")
			return
		}
		if !n.lying {
			n.hold = false
		}
	case "reaudit":
		if f.noWatcher {
			f.envelope(w, 503, "unavailable", nil, "")
			return
		}
		if !n.lying {
			n.reauditAt = "2026-11-29T09:00:01Z"
		}
	}
	id := f.record("node."+verb, n.id, ident, idem, before, n.state())
	resp := map[string]any{"node": n.view(), "operation": m1oOp(id, "node."+verb, n.id, "applied", before, n.state())}
	if idem != "" {
		f.idem[idem] = m1oStored{fingerprint: fp, status: 200, body: resp}
	}
	m1oWrite(w, 200, resp)
}

func (f *m1oFake) nodeCap(w http.ResponseWriter, r *http.Request, body []byte, idem string) {
	n, ok := f.nodes[r.PathValue("id")]
	if !ok {
		f.envelope(w, 404, "not_found", nil, "")
		return
	}
	var req struct {
		m1oIdent
		Cap json.RawMessage `json:"cap"`
	}
	if !f.decode(w, body, &req) {
		return
	}
	bad := req.problems()
	action, capValue := "node.warmup_cap.set", 0
	raw := strings.TrimSpace(string(req.Cap))
	switch {
	case raw == "":
		bad = append(bad, map[string]string{"field": "cap", "issue": "required"})
	case raw == "null":
		action = "node.warmup_cap.clear"
	default:
		v, err := strconv.Atoi(raw)
		switch {
		case err != nil:
			bad = append(bad, map[string]string{"field": "cap", "issue": "malformed"})
		case v < 1 || v > 5000:
			bad = append(bad, map[string]string{"field": "cap", "issue": "out_of_range"})
		default:
			capValue = v
		}
	}
	if len(bad) > 0 {
		f.envelope(w, 400, "validation_failed", bad, "")
		return
	}
	fp := strings.Join([]string{action, n.id, strconv.Itoa(capValue), *req.Reason, *req.RequestedBy, *req.RequestedByID}, "\x00")
	if f.replayOrRefuse(w, idem, fp) {
		return
	}
	before := n.state()
	if action == "node.warmup_cap.clear" && n.capOverride == 0 {
		f.conflict(w, "warmup_cap_override")
		return
	}
	if !n.lying {
		n.capOverride = capValue
	}
	id := f.record(action, n.id, req.m1oIdent, idem, before, n.state())
	resp := map[string]any{"node": n.view(), "operation": m1oOp(id, action, n.id, "applied", before, n.state())}
	if idem != "" {
		f.idem[idem] = m1oStored{fingerprint: fp, status: 200, body: resp}
	}
	m1oWrite(w, 200, resp)
}

// ---- the dials ----------------------------------------------------------------------------------------------------------------------------------------------------------------

func (d *m1oDial) view() map[string]any {
	var restart any
	if !d.reloadable {
		restart = d.restartReason
	}
	val, def, env := any(nil), any(nil), any(nil)
	if !d.secret {
		val, def, env = d.value, d.env, d.env
	}
	source, over := "env", any(nil)
	if d.override {
		source = "override"
		over = map[string]any{"set_by": "Ada", "set_by_id": adminLogin, "set_at": "2026-11-29T09:00:00Z", "reason": m1oReason, "audit_id": "018f0000-0000-7000-8000-000000000099"}
	}
	out := map[string]any{
		"key": d.key, "env": "TM_" + strings.ToUpper(d.key), "value": val, "default_value": def, "env_value": env, "env_set": d.envSet, "value_type": d.vtype, "source": source,
		"reloadable": d.reloadable, "restart_reason": restart, "secret": d.secret, "description": "A dial of module 1.", "constraint": "integer > 0", "override": over, "updated_at": nil,
	}
	if d.key == "fallback_mode" { // module 1 sends `allowed` for an enumerated dial only
		out["allowed"] = []string{"off", "enabled"}
	}
	return out
}

func (f *m1oFake) configList(w http.ResponseWriter, _ *http.Request, _ []byte, _ string) {
	keys := make([]string, 0, len(f.dials))
	for k := range f.dials {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		items = append(items, f.dials[k].view())
	}
	m1oWrite(w, 200, map[string]any{"items": items})
}

func (f *m1oFake) configGet(w http.ResponseWriter, r *http.Request, _ []byte, _ string) {
	d, ok := f.dials[r.PathValue("key")]
	if !ok {
		f.envelope(w, 404, "not_found", nil, "")
		return
	}
	m1oWrite(w, 200, d.view())
}

func m1oDialState(d *m1oDial) map[string]any {
	src := "env"
	if d.override {
		src = "override"
	}
	return map[string]any{"source": src, "value": d.value}
}

func (f *m1oFake) configPut(w http.ResponseWriter, r *http.Request, body []byte, idem string) {
	d, ok := f.dials[r.PathValue("key")]
	if !ok {
		f.envelope(w, 404, "not_found", []map[string]string{{"field": "key", "issue": "not_found"}}, "")
		return
	}
	var req struct {
		m1oIdent
		Value json.RawMessage `json:"value"`
	}
	if !f.decode(w, body, &req) {
		return
	}
	bad := req.problems()
	if len(req.Value) == 0 {
		bad = append(bad, map[string]string{"field": "value", "issue": "required"})
	}
	if len(bad) > 0 {
		f.envelope(w, 400, "validation_failed", bad, "")
		return
	}
	if !d.reloadable {
		f.envelope(w, 422, "restart_required", []map[string]string{{"field": "key", "issue": "forbidden_value"}}, "")
		return
	}
	value := bytes.TrimSpace(req.Value)
	if d.vtype == "integer" {
		n, err := strconv.ParseInt(string(value), 10, 64)
		switch {
		case err != nil:
			f.envelope(w, 400, "validation_failed", []map[string]string{{"field": "value", "issue": "malformed"}}, "")
			return
		case n <= 0:
			f.envelope(w, 400, "validation_failed", []map[string]string{{"field": "value", "issue": "out_of_range"}}, "")
			return
		case d.key == "queue_backoff_cap_seconds" && n < 5, d.key == "queue_backoff_base_seconds" && n > 600:
			f.envelope(w, 400, "config_ordering_violation", []map[string]string{{"field": d.key, "issue": "ordering"}}, "")
			return
		}
	} else if len(value) == 0 || value[0] != '"' {
		f.envelope(w, 400, "validation_failed", []map[string]string{{"field": "value", "issue": "malformed"}}, "")
		return
	}
	fp := strings.Join([]string{"config.set", d.key, string(value), *req.Reason, *req.RequestedBy, *req.RequestedByID}, "\x00")
	if f.replayOrRefuse(w, idem, fp) {
		return
	}
	before := m1oDialState(d)
	if bytes.Equal(value, d.value) { // the value in force: nothing changes and nothing is written
		m1oWrite(w, 200, map[string]any{"config": d.view(), "operation": m1oOp(nil, "config.set", d.key, "unchanged", before, before)})
		return
	}
	if !f.noEffect {
		d.value, d.override = append(json.RawMessage(nil), value...), true
	}
	id := f.record("config.set", d.key, req.m1oIdent, idem, before, m1oDialState(d))
	resp := map[string]any{"config": d.view(), "operation": m1oOp(id, "config.set", d.key, "applied", before, m1oDialState(d))}
	if idem != "" {
		f.idem[idem] = m1oStored{fingerprint: fp, status: 200, body: resp}
	}
	m1oWrite(w, 200, resp)
}

func (f *m1oFake) configClear(w http.ResponseWriter, r *http.Request, body []byte, idem string) {
	d, ok := f.dials[r.PathValue("key")]
	if !ok {
		f.envelope(w, 404, "not_found", nil, "")
		return
	}
	var ident m1oIdent
	if !f.decode(w, body, &ident) {
		return
	}
	if bad := ident.problems(); len(bad) > 0 {
		f.envelope(w, 400, "validation_failed", bad, "")
		return
	}
	fp := strings.Join([]string{"config.clear", d.key, *ident.Reason, *ident.RequestedBy, *ident.RequestedByID}, "\x00")
	if f.replayOrRefuse(w, idem, fp) {
		return
	}
	if !d.override {
		f.conflict(w, "key")
		return
	}
	before := m1oDialState(d)
	if !f.lieCleared {
		d.value, d.override = d.env, false
	}
	id := f.record("config.clear", d.key, ident, idem, before, m1oDialState(d))
	resp := map[string]any{"config": d.view(), "operation": m1oOp(id, "config.clear", d.key, "applied", before, m1oDialState(d))}
	if idem != "" {
		f.idem[idem] = m1oStored{fingerprint: fp, status: 200, body: resp}
	}
	m1oWrite(w, 200, resp)
}

// ---- the audit ----------------------------------------------------------------------------------------------------------------------------------------------------------------

func (f *m1oFake) auditList(w http.ResponseWriter, r *http.Request, _ []byte, _ string) {
	q := r.URL.Query()
	limit := 50
	if v := q.Get("limit"); v != "" {
		limit, _ = strconv.Atoi(v)
	}
	items := []map[string]any{}
	for i := len(f.audit) - 1; i >= 0; i-- { // newest first
		a := f.audit[i]
		if (q.Get("action") != "" && q.Get("action") != a.Action) || (q.Get("target") != "" && q.Get("target") != a.Target) {
			continue
		}
		var idem any
		if a.Idem != "" {
			idem = a.Idem
		}
		items = append(items, map[string]any{"id": a.ID, "at": a.At, "action": a.Action, "target": a.Target, "requested_by": a.By, "requested_by_id": a.ByID, "reason": a.Reason,
			"request_id": "018f0000-0000-7000-8000-0000000000aa", "idempotency_key": idem, "operator_key_id": "0123abcd", "outcome": "applied", "before": a.Before, "after": a.After})
	}
	var next any
	if len(items) > limit {
		items, next = items[:limit], "bmV4dA"
	}
	m1oWrite(w, 200, map[string]any{"items": items, "next_cursor": next})
}

// ---- what the tests read ---------------------------------------------------------------------------------------------------------------------------------------------------------

func (f *m1oFake) requests(method, pathPrefix string) []m1oReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []m1oReq
	for _, r := range f.reqs {
		if (method == "" || r.Method == method) && strings.HasPrefix(r.Path, pathPrefix) {
			out = append(out, r)
		}
	}
	return out
}

func (f *m1oFake) appliedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.applied
}

func (f *m1oFake) with(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func m1oWrite(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func m1oRead(r *http.Request) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r.Body, 1<<20))
}
