package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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

// A compact fake of module 2's and module 3's operator API for the HTTP-level tests, and an in-memory audit sink that runs the REAL orchestration (admin.RunModuleCall), so the order of the rows
// against the module's calls is observed from the module's side: the fake counts the rows that exist at the moment a mutating request reaches it.

const (
	modToken    = "operator-canary-canary"
	modCanary   = "CANARY-MODULE-WORDS-8823 sk-live-ZZZ"
	modSecret   = "CANARY-SMTP-SECRET-3317"
	modAcctA    = "11111111-1111-4111-8111-111111111111"
	modAcctB    = "22222222-2222-4222-8222-222222222222"
	modUserA    = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	modPoolA    = "99999999-9999-4999-8999-999999999991"
	modMissing  = "00000000-0000-4000-8000-0000000000aa"
	modSystem   = "00000000-0000-0000-0000-000000000000"
	modWebhook  = "https://hooks.example.test/T000/B000/SECRETPATH"
	modOtherURL = "https://hooks.example.test/T111/B111/OTHERPATH"
)

type modFake struct {
	t      *testing.T
	module string
	srv    *httptest.Server

	mu       sync.Mutex
	acct     map[string]map[string]any // id -> flags {paused, quarantined, disabled, pause_reason}
	owner    map[string]string
	pools    map[string]bool // id -> enabled
	cfg      map[string]json.RawMessage
	posts    int // mutating requests that reached the module (POST, PATCH, PUT)
	reads    int
	queries  []string
	rowsSeen []int // the number of audit rows that existed when each mutating request arrived
	sink     *memSink
	failNext map[string]int // "METHOD pattern" -> status to answer instead (the body is the module's envelope with the canary)
	dropPut  bool
}

func newModFake(t *testing.T, module string, sink *memSink) *modFake {
	t.Helper()
	f := &modFake{t: t, module: module, sink: sink, failNext: map[string]int{}, pools: map[string]bool{modPoolA: true},
		acct:  map[string]map[string]any{modAcctA: {"paused": false, "quarantined": false, "disabled": false, "pause_reason": nil}, modAcctB: {"paused": true, "quarantined": false, "disabled": false, "pause_reason": "daily_limit"}},
		owner: map[string]string{modAcctA: modUserA, modAcctB: modSystem},
		cfg: map[string]json.RawMessage{"daily_limit_default": json.RawMessage(`100`), "send_delay_min_sec": json.RawMessage(`2`), "send_delay_max_sec": json.RawMessage(`10`),
			"alert_webhook_url": json.RawMessage(`"` + modWebhook + `"`), "dispatch_mode": json.RawMessage(`"serving"`)}}
	mux := http.NewServeMux()
	h := func(pattern string, fn http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.queries = append(f.queries, r.URL.RawQuery)
			if r.Method != http.MethodGet {
				f.posts++
				if f.sink != nil {
					f.rowsSeen = append(f.rowsSeen, f.sink.count())
				}
			} else {
				f.reads++
			}
			status := f.failNext[pattern]
			f.mu.Unlock()
			if strings.HasPrefix(r.URL.Path, "/v1/admin/") && r.Header.Get("Authorization") != "Bearer "+modToken {
				f.errorBody(w, 401, "unauthenticated", nil)
				return
			}
			if status != 0 {
				f.errorBody(w, status, map[int]string{401: "unauthenticated", 404: "not_found", 409: "conflict", 500: "internal_error", 503: "unavailable"}[status], nil)
				return
			}
			fn(w, r)
		})
	}
	h("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeModJSON(w, 200, map[string]any{"status": "ok", "at": time.Now().UTC().Format(time.RFC3339)})
	})
	h("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		writeModJSON(w, 200, map[string]any{"status": "ready", "checks": map[string]bool{"db": true, "singleton_lock": true}})
	})
	h("GET /v1/admin/health", func(w http.ResponseWriter, r *http.Request) {
		writeModJSON(w, 200, map[string]any{"generated_at": time.Now().UTC().Format(time.RFC3339), "window_sec": 300,
			"dispatch": map[string]any{"dispatch_paused": false, "dispatch_rung": "serving", "sends_last_window": 3, "send_rate_per_min": 1.5},
			"queue":    map[string]any{"queued": 2}, "boxes": map[string]any{"active": 1, "stale": 0, "disabled": 0}, "accounts": map[string]any{"healthy": 2},
			"active_conditions": []map[string]any{{"condition": "worker_death", "severity": "critical", "detail": map[string]any{"note": modCanary}, "since": "2030-01-01T00:00:00Z"}}})
	})
	h("GET /v1/admin/accounts", func(w http.ResponseWriter, r *http.Request) {
		items := []map[string]any{}
		q := r.URL.Query()
		for _, id := range []string{modAcctA, modAcctB} {
			a := f.acct[id]
			if v := q.Get("quarantined"); v != "" && (v == "true") != a["quarantined"].(bool) {
				continue
			}
			if v := q.Get("user_id"); v != "" && v != f.owner[id] {
				continue
			}
			items = append(items, f.account(id))
		}
		var next any
		if q.Get("limit") == "1" && q.Get("cursor") == "" {
			next = "bmV4dA"
			items = items[:1]
		}
		writeModJSON(w, 200, map[string]any{"items": items, "next_cursor": next})
	})
	h("GET /v1/admin/accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := f.acct[r.PathValue("id")]; !ok {
			f.errorBody(w, 404, "not_found", nil)
			return
		}
		writeModJSON(w, 200, f.account(r.PathValue("id")))
	})
	h("GET /v1/admin/accounts/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		writeModJSON(w, 200, map[string]any{"items": []map[string]any{{"id": "e1", "actor": "admin", "action": "pause", "from_flags": map[string]any{"paused": false, "quarantined": false, "disabled": false}, "to_flags": map[string]any{"paused": true, "pause_reason": "manual", "quarantined": false, "disabled": false}, "reason": "ticket 1", "created_at": "2030-01-01T00:00:00Z"}}, "next_cursor": nil})
	})
	h("POST /v1/admin/accounts/{id}/{verb}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.PathValue("id")
		a, ok := f.acct[id]
		if !ok {
			f.errorBody(w, 404, "not_found", nil)
			return
		}
		flag, to := map[string]struct {
			flag string
			to   bool
		}{"quarantine": {"quarantined", true}, "unquarantine": {"quarantined", false}, "pause": {"paused", true}, "unpause": {"paused", false}, "disable": {"disabled", true}, "enable": {"disabled", false}}[r.PathValue("verb")].flag,
			map[string]bool{"quarantine": true, "pause": true, "disable": true}[r.PathValue("verb")]
		if a[flag].(bool) == to {
			f.errorBody(w, 422, "unprocessable", []map[string]string{{"field": flag, "issue": "conflict"}})
			return
		}
		a[flag] = to
		if flag == "paused" {
			if to {
				a["pause_reason"] = "manual"
			} else {
				a["pause_reason"] = nil
			}
		}
		writeModJSON(w, 200, f.account(id))
	})
	h("GET /v1/admin/pools", func(w http.ResponseWriter, r *http.Request) {
		writeModJSON(w, 200, map[string]any{"items": []map[string]any{f.pool(modPoolA)}, "next_cursor": nil})
	})
	h("GET /v1/admin/pools/{id}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := f.pools[r.PathValue("id")]; !ok {
			f.errorBody(w, 404, "not_found", nil)
			return
		}
		writeModJSON(w, 200, f.pool(r.PathValue("id")))
	})
	h("PATCH /v1/admin/pools/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var b struct {
			Enabled bool `json:"enabled"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &b)
		f.pools[r.PathValue("id")] = b.Enabled
		writeModJSON(w, 200, f.pool(r.PathValue("id")))
	})
	h("GET /v1/admin/config", func(w http.ResponseWriter, r *http.Request) {
		items := []map[string]any{}
		for _, k := range []string{"alert_webhook_url", "daily_limit_default", "dispatch_mode", "send_delay_max_sec", "send_delay_min_sec"} {
			items = append(items, f.config(k))
		}
		writeModJSON(w, 200, map[string]any{"items": items})
	})
	h("GET /v1/admin/config/{key}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := f.cfg[r.PathValue("key")]; !ok {
			f.errorBody(w, 404, "not_found", nil)
			return
		}
		writeModJSON(w, 200, f.config(r.PathValue("key")))
	})
	h("PUT /v1/admin/config/{key}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		key := r.PathValue("key")
		if _, ok := f.cfg[key]; !ok {
			f.errorBody(w, 404, "not_found", nil)
			return
		}
		var b struct {
			Value json.RawMessage `json:"value"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &b)
		if key == "send_delay_min_sec" && string(b.Value) == "60" {
			f.errorBody(w, 400, "config_ordering_violation", []map[string]string{{"field": "value", "issue": "conflict"}})
			return
		}
		if !f.dropPut {
			f.cfg[key] = b.Value
		}
		writeModJSON(w, 200, f.config(key))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func writeModJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *modFake) errorBody(w http.ResponseWriter, status int, code string, details []map[string]string) {
	env := map[string]any{"code": code, "message": modCanary, "request_id": "req_0123456789abcdef0123456789abcdef"}
	if details != nil {
		env["details"] = details
	}
	writeModJSON(w, status, map[string]any{"error": env})
}

func (f *modFake) account(id string) map[string]any {
	a := f.acct[id]
	status := map[string]any{"paused": a["paused"], "pause_reason": a["pause_reason"], "quarantined": a["quarantined"], "disabled": a["disabled"], "smtp_password": modSecret}
	m := map[string]any{"id": id, "user_id": f.owner[id], "smtp_host": "smtp.example.test", "smtp_port": 587, "smtp_username": "u-" + modSecret, "from_address": "s@example.test",
		"has_credential": true, "status": status, "daily_limit": 100, "daily_sent_count": 4, "created_at": "2030-01-01T00:00:00Z",
		"smtp_secret": modSecret, "password": modSecret, "credential_ciphertext": modSecret}
	if f.module == "m2" {
		m["pool_id"] = modPoolA
	}
	return m
}

func (f *modFake) pool(id string) map[string]any {
	return map[string]any{"id": id, "user_id": modUserA, "kind": "dedicated", "owner_user_id": modUserA, "name": "Pool A", "routing_strategy": "round_robin", "fallback_pool_id": nil,
		"enabled": f.pools[id], "account_count": 2, "created_at": "2030-01-01T00:00:00Z", "updated_at": "2030-01-01T00:00:00Z"}
}

func (f *modFake) config(key string) map[string]any {
	vt := "integer"
	if key == "alert_webhook_url" || key == "dispatch_mode" {
		vt = "string"
	}
	def := json.RawMessage(`100`)
	if vt == "string" {
		def = json.RawMessage(`""`)
	}
	return map[string]any{"key": key, "value": f.cfg[key], "default_value": def, "value_type": vt, "description": "A dial.", "updated_at": "2030-01-01T00:00:00Z"}
}

func (f *modFake) setStatus(pattern string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if status == 0 {
		delete(f.failNext, pattern)
		return
	}
	f.failNext[pattern] = status
}

func (f *modFake) mutations() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.posts
}

// ---- the audit sink and the store the routes run on ----------------------------------------------------------------------------------------------------------------------------

// memSink is an in-memory admin.RowWriter: it records the rows, can fail the n-th write, and says the admin is disabled when told.
type memSink struct {
	mu       sync.Mutex
	rows     []admin.Audit
	writes   int
	failAt   map[int]error
	disabled bool
}

func (m *memSink) WriteRow(ctx context.Context, adminID string, e admin.Audit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes++
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.disabled {
		return admin.ErrNotAdmin
	}
	if err := m.failAt[m.writes]; err != nil {
		return err
	}
	m.rows = append(m.rows, e)
	return nil
}

func (m *memSink) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

func (m *memSink) all() []admin.Audit {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]admin.Audit(nil), m.rows...)
}

// fakeModStore is the ModuleStore of the tests: the real orchestration over the sink, and a canned stuck-jobs answer that records what it was asked.
type fakeModStore struct {
	sink *memSink

	stuck      []admin.StuckJob
	stuckNext  string
	stuckErr   error
	stuckAfter time.Duration
	stuckLimit int
	stuckCur   string
	stuckAdmin string
}

func (s *fakeModStore) RunModuleCall(ctx context.Context, adminID string, c admin.ModuleCall, call admin.ModuleCallFunc) (admin.ModuleRun, error) {
	return admin.RunModuleCall(ctx, s.sink, adminID, c, call)
}

func (s *fakeModStore) StuckJobs(_ context.Context, adminID string, after time.Duration, cursor string, limit int) ([]admin.StuckJob, string, error) {
	s.stuckAdmin, s.stuckAfter, s.stuckCur, s.stuckLimit = adminID, after, cursor, limit
	if s.stuckErr != nil {
		return nil, "", s.stuckErr
	}
	return s.stuck, s.stuckNext, nil
}

// fakeLoops is a LoopStatus with a fixed answer.
type fakeLoops struct{ l Loops }

func (f fakeLoops) Loops(context.Context) Loops { return f.l }

// modRig is the admin API over fake modules and the in-memory audit.
type modRig struct {
	*rig
	m2, m3 *modFake
	sink   *memSink
	store  *fakeModStore
	admin  string // a bearer of the administrator at aal2
}

type modRigOpts struct {
	noM2, noM3 bool
	loops      LoopStatus
	stuckAfter time.Duration
	noModules  bool
}

func newModRig(t *testing.T, o modRigOpts) *modRig {
	t.Helper()
	sink := &memSink{}
	store := &fakeModStore{sink: sink}
	m2, m3 := newModFake(t, "m2", sink), newModFake(t, "m3", sink)
	s := modops.Settings{Options: modclient.Options{Timeout: 3 * time.Second}, SummaryTTL: -1}
	if !o.noM2 {
		s.M2URL, s.M2Token = m2.srv.URL, config.Secret(modToken)
	}
	if !o.noM3 {
		s.M3URL, s.M3Token = m3.srv.URL, config.Secret(modToken)
	}
	mods, err := modops.New(s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mods.Close)

	mint := authtest.NewHS256(t)
	adm := &fakeAdmins{}
	d := Deps{Verifier: mint.Verifier(t), Resolver: fakeResolver{}, Admins: adm, Store: &admin.Store{}, ModuleStore: store, Loops: o.loops, StuckAfter: o.stuckAfter}
	if !o.noModules {
		d.Modules = mods
	}
	a, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	r := &rig{t: t, m: mint, api: a, admins: adm, mux: mux}
	return &modRig{rig: r, m2: m2, m3: m3, sink: sink, store: store, admin: mint.Mint(mint.Good(adminLogin).With("aal", "aal2", "session_id", liveSession))}
}

// req makes a request as the administrator; body is a JSON string ("" for none).
func (r *modRig) req(method, path, body string) *httptest.ResponseRecorder {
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

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("the body is not JSON: %v: %s", err, rec.Body.String())
	}
	return m
}

func errDetails(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	e, _ := decodeBody(t, rec)["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	return d
}

var errUnexpected = errors.New("unexpected")
