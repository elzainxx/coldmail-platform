package modops

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// The fake module of these tests speaks the wire format of module 2 and module 3's operator API as their code writes it (the survey in the chunk brief, and the handlers of
// services/control/internal/adminapi in both modules): the same envelope, the same 422 `conflict` on the flag a repeated move names, the `{items, next_cursor}` lists, the dials with their
// ordering rule. It plants a CANARY in everything a module might leak (a message in every error, secret-named members in every account) and the tests require that none of it comes out.

const (
	// canaryText is what the fake puts in the `message` of every error it sends, and in details it should never be believed on.
	canaryText = "CANARY-MODULE-WORDS-7734 sk-live-ABCDEF0123456789"
	// canarySecret is what the fake puts in every secret-named member of an account.
	canarySecret = "CANARY-SMTP-SECRET-5521"
	// operatorToken is the fake's operator key, and what the tests require to appear nowhere.
	operatorToken = "operator-canary-canary-x"

	idA     = "11111111-1111-4111-8111-111111111111"
	idB     = "22222222-2222-4222-8222-222222222222"
	idC     = "33333333-3333-4333-8333-333333333333"
	userA   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	userB   = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	poolA   = "99999999-9999-4999-8999-999999999991"
	poolB   = "99999999-9999-4999-8999-999999999992"
	missing = "00000000-0000-4000-8000-0000000000aa"
)

type fakeAccount struct {
	ID, UserID, PoolID            string
	Paused, Quarantined, Disabled bool
	PauseReason, QuarantineReason string
	Host, From                    string
	Limit, Sent                   int
	created                       time.Time
	lyingNoOp                     bool // a lifecycle move answers 200 and changes nothing
	extra                         map[string]any
	alignment                     string
}

type fakeConfig struct {
	key, vtype, desc string
	value, def       json.RawMessage
	min, max         int64
}

type fakeEvent struct {
	ID, Actor, Action, Reason string
	From, To                  map[string]any
	At                        time.Time
}

type fakeModule struct {
	t      *testing.T
	module string
	token  string
	srv    *httptest.Server

	mu       sync.Mutex
	accounts map[string]*fakeAccount
	pools    map[string]map[string]any
	cfg      map[string]*fakeConfig
	cfgOrder []string
	events   map[string][]fakeEvent
	calls    []string
	seenAuth map[string][]string
	queries  []string
	bodies   []string

	healthHits   int
	notReady     bool
	hang         map[string]chan struct{} // pattern -> released when closed
	failNext     map[string]func(w http.ResponseWriter)
	dropWrites   bool // PUT config answers 200 and stores nothing
	failReadBack bool // GET config/{key} fails after a PUT
	putDone      bool
	patchLies    bool // PATCH pool answers 200 and changes nothing
}

func newFakeModule(t *testing.T, module string) *fakeModule {
	t.Helper()
	f := &fakeModule{t: t, module: module, token: operatorToken, accounts: map[string]*fakeAccount{}, pools: map[string]map[string]any{}, cfg: map[string]*fakeConfig{},
		events: map[string][]fakeEvent{}, seenAuth: map[string][]string{}, hang: map[string]chan struct{}{}, failNext: map[string]func(http.ResponseWriter){}}
	base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	f.accounts[idA] = &fakeAccount{ID: idA, UserID: userA, Host: "smtp.example.test", From: "sender-a@example.test", Limit: 100, Sent: 7, created: base, alignment: "aligned"}
	f.accounts[idB] = &fakeAccount{ID: idB, UserID: userB, Host: "smtp.example.test", From: "sender-b@example.test", Limit: 50, created: base.Add(time.Minute), alignment: "unaligned_warned"}
	f.accounts[idC] = &fakeAccount{ID: idC, UserID: userA, Host: "smtp2.example.test", From: "sender-c@example.test", Limit: 50, created: base.Add(2 * time.Minute), alignment: "aligned"}
	if module == "m2" {
		for _, a := range f.accounts {
			a.PoolID = poolA
		}
		f.accounts[idC].PoolID = poolB
		f.pools[poolA] = map[string]any{"id": poolA, "user_id": userA, "kind": "dedicated", "owner_user_id": userA, "name": "Pool A", "routing_strategy": "round_robin", "fallback_pool_id": nil, "enabled": true, "account_count": 2,
			"created_at": "2030-01-01T00:00:00Z", "updated_at": "2030-01-01T00:00:00Z"}
		f.pools[poolB] = map[string]any{"id": poolB, "user_id": "00000000-0000-0000-0000-000000000000", "kind": "shared", "owner_user_id": nil, "name": "Shared", "routing_strategy": "round_robin", "fallback_pool_id": poolA, "enabled": true, "account_count": 1,
			"created_at": "2030-01-01T00:01:00Z", "updated_at": "2030-01-01T00:01:00Z"}
	}
	for _, c := range []*fakeConfig{
		{key: "daily_limit_default", vtype: "integer", desc: "Default daily limit.", value: json.RawMessage(`100`), def: json.RawMessage(`100`), min: 1, max: 1000},
		{key: "send_delay_min_sec", vtype: "integer", desc: "Lowest pause between sends.", value: json.RawMessage(`2`), def: json.RawMessage(`2`), min: 0, max: 3600},
		{key: "send_delay_max_sec", vtype: "integer", desc: "Highest pause between sends.", value: json.RawMessage(`10`), def: json.RawMessage(`10`), min: 0, max: 3600},
		{key: "dispatch_mode", vtype: "string", desc: "The kill switch ladder.", value: json.RawMessage(`"serving"`), def: json.RawMessage(`"serving"`)},
		{key: "alert_webhook_url", vtype: "string", desc: "Where alerts go.", value: json.RawMessage(`""`), def: json.RawMessage(`""`)},
		{key: "status_score_weights", vtype: "object", desc: "Weights.", value: json.RawMessage(`{"bounce":3,"ok":1}`), def: json.RawMessage(`{"bounce":3,"ok":1}`)},
		{key: "retry_backoff_schedule", vtype: "array", desc: "Backoff.", value: json.RawMessage(`[5,30,300]`), def: json.RawMessage(`[5,30,300]`)},
		{key: "variation_ratio", vtype: "number", desc: "A ratio.", value: json.RawMessage(`0.25`), def: json.RawMessage(`0.25`)},
	} {
		f.cfg[c.key] = c
		f.cfgOrder = append(f.cfgOrder, c.key)
	}
	sort.Strings(f.cfgOrder)

	mux := http.NewServeMux()
	handle := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.calls = append(f.calls, r.Method+" "+r.URL.Path)
			f.seenAuth[r.URL.Path] = append(f.seenAuth[r.URL.Path], r.Header.Get("Authorization"))
			f.queries = append(f.queries, r.URL.RawQuery)
			ch := f.hang[pattern]
			fail := f.failNext[pattern]
			f.mu.Unlock()
			if ch != nil {
				select {
				case <-ch:
				case <-r.Context().Done():
					return
				}
			}
			if strings.HasPrefix(r.URL.Path, "/v1/admin/") && r.Header.Get("Authorization") != "Bearer "+f.token {
				f.errorBody(w, http.StatusUnauthorized, "unauthenticated", nil)
				return
			}
			if fail != nil {
				fail(w)
				return
			}
			h(w, r)
		})
	}
	handle("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.healthHits++
		f.mu.Unlock()
		writeFake(w, 200, map[string]any{"status": "ok", "at": time.Now().UTC().Format(time.RFC3339)})
	})
	handle("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		nr := f.notReady
		f.mu.Unlock()
		if nr {
			writeFake(w, 503, map[string]any{"status": "not_ready", "checks": map[string]bool{"db": true, "singleton_lock": false}, "at": time.Now().UTC().Format(time.RFC3339)})
			return
		}
		writeFake(w, 200, map[string]any{"status": "ready", "checks": map[string]bool{"db": true, "singleton_lock": true}, "at": time.Now().UTC().Format(time.RFC3339)})
	})
	handle("GET /v1/admin/health", f.handleHealth)
	handle("GET /v1/admin/accounts", f.handleAccountList)
	handle("GET /v1/admin/accounts/{id}", f.handleAccountGet)
	handle("GET /v1/admin/accounts/{id}/events", f.handleEvents)
	handle("POST /v1/admin/accounts/{id}/{verb}", f.handleVerb)
	handle("GET /v1/admin/pools", f.handlePoolList)
	handle("GET /v1/admin/pools/{id}", f.handlePoolGet)
	handle("PATCH /v1/admin/pools/{id}", f.handlePoolPatch)
	handle("GET /v1/admin/config", f.handleConfigList)
	handle("GET /v1/admin/config/{key}", f.handleConfigGet)
	handle("PUT /v1/admin/config/{key}", f.handleConfigPut)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func writeFake(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// errorBody writes the module's envelope with the CANARY as its message and, when details are given, them; the request id has the module's own shape.
func (f *fakeModule) errorBody(w http.ResponseWriter, status int, code string, details []map[string]string) {
	env := map[string]any{"code": code, "message": canaryText, "request_id": "req_0123456789abcdef0123456789abcdef"}
	if details != nil {
		env["details"] = details
	}
	writeFake(w, status, map[string]any{"error": env})
}

func (f *fakeModule) account(a *fakeAccount) map[string]any {
	m := map[string]any{
		"id": a.ID, "user_id": a.UserID, "smtp_host": a.Host, "smtp_port": 587, "smtp_username": "user-" + canarySecret, "from_address": a.From, "from_name": "Sender",
		"has_credential": true,
		"status":         map[string]any{"paused": a.Paused, "pause_reason": nilIfEmpty(a.PauseReason), "quarantined": a.Quarantined, "disabled": a.Disabled},
		"daily_limit":    a.Limit, "daily_sent_count": a.Sent, "daily_reset_day": "2030-01-01", "account_status_score": 100,
		"last_success_at": nil, "last_failure_at": nil, "created_at": a.created.Format(time.RFC3339), "updated_at": a.created.Format(time.RFC3339),
		// everything a module must never be believed to put in an account, under the names a leak would use
		"smtp_secret": canarySecret, "password": canarySecret, "credential_ciphertext": canarySecret, "credential_nonce": canarySecret, "key_id": canarySecret, "token": canarySecret,
	}
	if f.module == "m2" {
		m["pool_id"] = a.PoolID
	} else {
		st := m["status"].(map[string]any)
		st["quarantine_reason"] = nilIfEmpty(a.QuarantineReason)
		m["from_alignment"] = map[string]any{"state": a.alignment, "message": canaryText, "last_attempt_error": canaryText}
	}
	for k, v := range a.extra {
		m[k] = v
	}
	m["status"].(map[string]any)["smtp_password"] = canarySecret
	return m
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (f *fakeModule) sortedAccounts() []*fakeAccount {
	out := make([]*fakeAccount, 0, len(f.accounts))
	for _, a := range f.accounts {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].created.Before(out[j].created) })
	return out
}

// page cuts a sorted list into a page by the fake's cursor (the index of the next item, base64url) and returns the next cursor or nil.
func page(r *http.Request, n int) (from, to int, next any, bad bool) {
	limit := 50
	if s := r.URL.Query().Get("limit"); s != "" {
		limit, _ = strconv.Atoi(s)
	}
	if c := r.URL.Query().Get("cursor"); c != "" {
		raw, err := base64.RawURLEncoding.DecodeString(c)
		if err != nil {
			return 0, 0, nil, true
		}
		from, _ = strconv.Atoi(string(raw))
	}
	to = from + limit
	if to >= n {
		return from, n, nil, false
	}
	return from, to, base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(to))), false
}

func (f *fakeModule) handleAccountList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query()
	var list []*fakeAccount
	for _, a := range f.sortedAccounts() {
		if v := q.Get("user_id"); v != "" && a.UserID != v {
			continue
		}
		if v := q.Get("pool_id"); v != "" && a.PoolID != v {
			continue
		}
		if v := q.Get("paused"); v != "" && (v == "true") != a.Paused {
			continue
		}
		if v := q.Get("quarantined"); v != "" && (v == "true") != a.Quarantined {
			continue
		}
		if v := q.Get("disabled"); v != "" && (v == "true") != a.Disabled {
			continue
		}
		list = append(list, a)
	}
	from, to, next, bad := page(r, len(list))
	if bad || from > len(list) {
		f.errorBody(w, 400, "validation_failed", []map[string]string{{"field": "cursor", "issue": "malformed"}})
		return
	}
	items := []map[string]any{}
	for _, a := range list[from:to] {
		items = append(items, f.account(a))
	}
	writeFake(w, 200, map[string]any{"items": items, "next_cursor": next})
}

func (f *fakeModule) handleAccountGet(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.accounts[r.PathValue("id")]
	if a == nil {
		f.errorBody(w, 404, "not_found", nil)
		return
	}
	writeFake(w, 200, f.account(a))
}

func (f *fakeModule) handleEvents(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := r.PathValue("id")
	if f.accounts[id] == nil {
		f.errorBody(w, 404, "not_found", nil)
		return
	}
	evs := f.events[id]
	from, to, next, bad := page(r, len(evs))
	if bad || from > len(evs) {
		f.errorBody(w, 400, "validation_failed", []map[string]string{{"field": "cursor", "issue": "malformed"}})
		return
	}
	items := []map[string]any{}
	for _, e := range evs[from:to] {
		items = append(items, map[string]any{"id": e.ID, "account_id": id, "user_id": f.accounts[id].UserID, "actor": e.Actor, "action": e.Action, "from_flags": e.From, "to_flags": e.To,
			"reason": nilIfEmpty(e.Reason), "request_id": "req_0123456789abcdef0123456789abcdef", "created_at": e.At.Format(time.RFC3339)})
	}
	writeFake(w, 200, map[string]any{"items": items, "next_cursor": next})
}

func flagsOf(a *fakeAccount) map[string]any {
	return map[string]any{"paused": a.Paused, "pause_reason": nilIfEmpty(a.PauseReason), "quarantined": a.Quarantined, "disabled": a.Disabled}
}

// handleVerb is the module's lifecycle: the precondition of each move, a 422 with details[{field: <flag>, issue: conflict}] for a repeat, and for unpause of a pause that is not manual the same 422
// naming `pause_reason`.
func (f *fakeModule) handleVerb(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.accounts[r.PathValue("id")]
	if a == nil {
		f.errorBody(w, 404, "not_found", nil)
		return
	}
	var body struct {
		Reason *string `json:"reason"`
	}
	raw, _ := readAll(r)
	f.bodies = append(f.bodies, string(raw))
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	conflict := func(flag string) {
		f.errorBody(w, 422, "unprocessable", []map[string]string{{"field": flag, "issue": "conflict"}})
	}
	from := flagsOf(a)
	switch verb := r.PathValue("verb"); verb {
	case "quarantine":
		if a.Quarantined {
			conflict("quarantined")
			return
		}
		if !a.lyingNoOp {
			a.Quarantined, a.QuarantineReason = true, "manual"
		}
	case "unquarantine":
		if !a.Quarantined {
			conflict("quarantined")
			return
		}
		if !a.lyingNoOp {
			a.Quarantined, a.QuarantineReason = false, ""
		}
	case "disable":
		if a.Disabled {
			conflict("disabled")
			return
		}
		if !a.lyingNoOp {
			a.Disabled = true
		}
	case "enable":
		if !a.Disabled {
			conflict("disabled")
			return
		}
		if !a.lyingNoOp {
			a.Disabled = false
		}
	case "pause":
		if a.Paused {
			conflict("paused")
			return
		}
		if !a.lyingNoOp {
			a.Paused, a.PauseReason = true, "manual"
		}
	case "unpause":
		if !a.Paused {
			conflict("paused")
			return
		}
		if a.PauseReason != "manual" {
			conflict("pause_reason")
			return
		}
		if !a.lyingNoOp {
			a.Paused, a.PauseReason = false, ""
		}
	default:
		f.errorBody(w, 404, "not_found", nil)
		return
	}
	reason := ""
	if body.Reason != nil {
		reason = *body.Reason
	}
	f.events[a.ID] = append(f.events[a.ID], fakeEvent{ID: "ev" + strconv.Itoa(len(f.events[a.ID])+1), Actor: "admin", Action: r.PathValue("verb"), Reason: reason, From: from, To: flagsOf(a), At: time.Now().UTC()})
	writeFake(w, 200, f.account(a))
}

func (f *fakeModule) handlePoolList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.pools))
	for id := range f.pools {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	items := []map[string]any{}
	for _, id := range ids {
		if v := r.URL.Query().Get("enabled"); v != "" && (v == "true") != f.pools[id]["enabled"].(bool) {
			continue
		}
		items = append(items, f.pools[id])
	}
	writeFake(w, 200, map[string]any{"items": items, "next_cursor": nil})
}

func (f *fakeModule) handlePoolGet(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.pools[r.PathValue("id")]
	if p == nil {
		f.errorBody(w, 404, "not_found", nil)
		return
	}
	writeFake(w, 200, p)
}

func (f *fakeModule) handlePoolPatch(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.pools[r.PathValue("id")]
	if p == nil {
		f.errorBody(w, 404, "not_found", nil)
		return
	}
	raw, _ := readAll(r)
	f.bodies = append(f.bodies, string(raw))
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	if v, ok := body["enabled"].(bool); ok && !f.patchLies {
		p["enabled"] = v
	}
	writeFake(w, 200, p)
}

func (f *fakeModule) configJSON(c *fakeConfig) map[string]any {
	return map[string]any{"key": c.key, "value": c.value, "default_value": c.def, "value_type": c.vtype, "description": c.desc, "updated_at": "2030-01-01T00:00:00Z"}
}

func (f *fakeModule) handleConfigList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := []map[string]any{}
	for _, k := range f.cfgOrder {
		items = append(items, f.configJSON(f.cfg[k]))
	}
	writeFake(w, 200, map[string]any{"items": items})
}

func (f *fakeModule) handleConfigGet(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cfg[r.PathValue("key")]
	if c == nil {
		f.errorBody(w, 404, "not_found", nil)
		return
	}
	if f.failReadBack && f.putDone {
		f.errorBody(w, 500, "internal_error", nil)
		return
	}
	writeFake(w, 200, f.configJSON(c))
}

func (f *fakeModule) handleConfigPut(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cfg[r.PathValue("key")]
	if c == nil {
		f.errorBody(w, 404, "not_found", nil)
		return
	}
	raw, _ := readAll(r)
	f.bodies = append(f.bodies, string(raw))
	var body struct {
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Value) == 0 {
		f.errorBody(w, 400, "validation_failed", []map[string]string{{"field": "value", "issue": "required"}})
		return
	}
	switch c.vtype {
	case "integer":
		var n int64
		if err := json.Unmarshal(body.Value, &n); err != nil {
			f.errorBody(w, 400, "validation_failed", []map[string]string{{"field": "value", "issue": "malformed"}, {"field": "Bad Field With Spaces " + canaryText, "issue": "free text " + canaryText}})
			return
		}
		if n < c.min || n > c.max {
			f.errorBody(w, 400, "validation_failed", []map[string]string{{"field": "value", "issue": "out_of_range"}})
			return
		}
		// the ordering rule between the two delays
		if c.key == "send_delay_min_sec" && n > mustInt(f.cfg["send_delay_max_sec"].value) || c.key == "send_delay_max_sec" && n < mustInt(f.cfg["send_delay_min_sec"].value) {
			f.errorBody(w, 400, "config_ordering_violation", []map[string]string{{"field": "value", "issue": "conflict"}})
			return
		}
	case "string":
		var s string
		if err := json.Unmarshal(body.Value, &s); err != nil {
			f.errorBody(w, 400, "validation_failed", []map[string]string{{"field": "value", "issue": "malformed"}})
			return
		}
	}
	f.putDone = true
	if !f.dropWrites {
		c.value = body.Value
	}
	writeFake(w, 200, f.configJSON(c))
}

func mustInt(raw json.RawMessage) int64 {
	var n int64
	_ = json.Unmarshal(raw, &n)
	return n
}

func (f *fakeModule) handleHealth(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.healthHits++
	cond := []map[string]any{{"condition": "worker_death", "severity": "critical", "detail": map[string]any{"box": "b1", "note": canaryText}, "since": "2030-01-01T00:00:00Z"}}
	writeFake(w, 200, map[string]any{
		"generated_at": time.Now().UTC().Format(time.RFC3339), "window_sec": 300,
		"dispatch":           map[string]any{"dispatch_paused": false, "dispatch_rung": "serving", "ticks_per_min": 12.5, "sends_last_window": 4, "send_rate_per_min": 0.8},
		"queue":              map[string]any{"queued": 3, "assigned": 0, "sending": 1, "sent": 40, "failed": 2, "bounced": 1, "cancelled": 0, "waiting_for_capacity": 0},
		"boxes":              map[string]any{"active": 2, "stale": 1, "disabled": 0, "oldest_active_heartbeat_age_sec": 4},
		"accounts":           map[string]any{"healthy": 2, "paused": 1, "quarantined": 0, "disabled": 0, "at_daily_limit": 0},
		"pools":              []map[string]any{{"pool_id": poolA, "kind": "dedicated", "eligible_accounts": 2, "headroom": "ok"}},
		"errors_last_window": map[string]int{"bounce_permanent": 1, "timeout": 2},
		"shadow":             map[string]any{"autoquarantine_mode": "shadow", "would_quarantine_count": 0, "recent": []any{}},
		"active_conditions":  cond,
	})
}

func readAll(r *http.Request) ([]byte, error) {
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return []byte(b.String()), nil
}

// ---- helpers the tests use ----------------------------------------------------------------------------------------------------------------------------------------------

func (f *fakeModule) callCount(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeModule) account_(id string) *fakeAccount {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.accounts[id]
}

func (f *fakeModule) setFail(pattern string, fn func(w http.ResponseWriter)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fn == nil {
		delete(f.failNext, pattern)
		return
	}
	f.failNext[pattern] = fn
}

// opsFor builds an Admin over the fake and returns the operator client of its module. No retries and no summary cache, so a test counts the calls it makes.
func opsFor(t *testing.T, f *fakeModule) (*Admin, *Ops) {
	t.Helper()
	s := Settings{Options: modclient.Options{Timeout: 3 * time.Second, Retries: 0}, SummaryTTL: -1}
	switch f.module {
	case "m2":
		s.M2URL, s.M2Token = f.srv.URL, config.Secret(f.token)
	default:
		s.M3URL, s.M3Token = f.srv.URL, config.Secret(f.token)
	}
	a, err := New(s)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(a.Close)
	ops, err := a.Ops(modclient.Module(f.module))
	if err != nil {
		t.Fatalf("Ops: %v", err)
	}
	return a, ops
}
