package adminapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/breakglass"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// THE BREAK-GLASS ROUTE, OVER HTTP, ON THE REAL STACK EXCEPT THE TWO ENDS. The token is verified by the real internal/auth Verifier (a minted token with an `amr` claim), the handler is the real one, the
// Service is the real internal/breakglass.Service, the module 3 client is the real one over the real modclient, talking to a FAKE module 3 (an httptest server that records what it was asked, in order, and
// answers with a CANARY secret made for this run); the audit writer is a fake that appends to the SAME recorder, so the order of module calls and audit rows is data. The database half of the audit rows
// is tests/harness/admin_breakglass_*_test.go (platform_app against a real Postgres).

const (
	bgAdminLogin = "11111111-1111-4111-8111-111111111111"
	bgPlainLogin = "22222222-2222-4222-8222-222222222222"
	bgAccount    = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	bgOwner      = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	bgUnknownAcc = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	bgHost       = "smtp.canary-host.example.test"
	bgUser       = "canary-user@example.test"
	bgModuleKey  = "operator-key-of-the-fake-module-3"
	bgModuleText = "MODULE-OWN-TEXT-must-never-reach-a-client"
	bgReasonText = "customer lost the password of the mailbox"
)

type bgResolver struct{}

func (bgResolver) ByAuthUser(_ context.Context, id string) (tenant.Tenant, error) {
	switch id {
	case bgAdminLogin, bgPlainLogin:
		return tenant.Tenant{UserID: id, AuthUserID: id, Active: true}, nil
	}
	return tenant.Tenant{}, tenant.ErrUnknownLogin
}

type bgAdmins struct{}

func (bgAdmins) Authenticate(ctx context.Context, id string) (admin.Admin, error) {
	if id != bgAdminLogin {
		return admin.Admin{}, admin.ErrNotAdmin
	}
	if admin.SessionFrom(ctx) != liveSession {
		return admin.Admin{}, admin.ErrNoSession
	}
	return admin.Admin{ID: id, DisplayName: "Ada"}, nil
}

type bgClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *bgClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *bgClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type bgRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *bgRecorder) add(e string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *bgRecorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func (r *bgRecorder) count(e string) int {
	n := 0
	for _, x := range r.got() {
		if x == e {
			n++
		}
	}
	return n
}

// bgAudit is the audit writer: it appends every row to the recorder and to a list, and can be told to refuse one outcome.
type bgAudit struct {
	rec  *bgRecorder
	mu   sync.Mutex
	rows []admin.BreakGlassAudit
	ids  []string
	fail map[string]error // by outcome
}

func (a *bgAudit) AuditBreakGlass(_ context.Context, adminID string, e admin.BreakGlassAudit) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.fail[e.Outcome]; err != nil {
		a.rec.add("audit:" + e.Outcome + ":refused")
		return err
	}
	a.rec.add("audit:" + e.Outcome)
	a.rows = append(a.rows, e)
	a.ids = append(a.ids, adminID)
	return nil
}

func (a *bgAudit) setFail(outcome string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail == nil {
		a.fail = map[string]error{}
	}
	a.fail[outcome] = err
}

func (a *bgAudit) snapshot() []admin.BreakGlassAudit {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]admin.BreakGlassAudit(nil), a.rows...)
}

// bgModule3 is the fake module 3.
type bgModule3 struct {
	srv    *httptest.Server
	rec    *bgRecorder
	canary string

	mu       sync.Mutex
	post     func(w http.ResponseWriter, r *http.Request) // overrides the answer of the break-glass POST
	postBody string
	postAuth string
}

func (m *bgModule3) setPost(f func(w http.ResponseWriter, r *http.Request)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.post = f
}

func (m *bgModule3) lastPost() (body, auth string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.postBody, m.postAuth
}

func bgReply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func newBGModule3(t *testing.T, rec *bgRecorder, canary string) *bgModule3 {
	t.Helper()
	m := &bgModule3{rec: rec, canary: canary}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/admin/accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		rec.add("module:GET")
		if r.PathValue("id") != bgAccount {
			bgReply(w, 404, `{"error":{"code":"not_found","message":"`+bgModuleText+`","request_id":"req_0123456789abcdef0123456789abcdef"}}`)
			return
		}
		bgReply(w, 200, `{"id":"`+bgAccount+`","user_id":"`+bgOwner+`","smtp_host":"`+bgHost+`","has_credential":true}`)
	})
	mux.HandleFunc("POST /v1/admin/accounts/{id}/break-glass", func(w http.ResponseWriter, r *http.Request) {
		rec.add("module:POST")
		b, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.postBody, m.postAuth = string(b), r.Header.Get("Authorization")
		post := m.post
		m.mu.Unlock()
		if post != nil {
			post(w, r)
			return
		}
		out, _ := json.Marshal(map[string]any{"account_id": r.PathValue("id"), "user_id": bgOwner, "smtp_host": bgHost, "smtp_port": 587, "smtp_username": bgUser, "smtp_secret": canary})
		bgReply(w, 200, string(out))
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

type bgLogs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *bgLogs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *bgLogs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

type bgRig struct {
	t      *testing.T
	m      *authtest.Minter
	clk    *bgClock
	mux    *http.ServeMux
	rec    *bgRecorder
	mod    *bgModule3
	aud    *bgAudit
	logs   *bgLogs
	canary string
}

func bgCanary(t *testing.T) string {
	t.Helper()
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "CANARY-" + hex.EncodeToString(b)
}

// newBGRig builds the whole route. opts may shorten the module client's timeout.
func newBGRig(t *testing.T, opts modclient.Options) *bgRig {
	t.Helper()
	clk := &bgClock{t: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
	m := authtest.NewHS256(t)
	m.Now = clk.now
	rec := &bgRecorder{}
	canary := bgCanary(t)
	mod := newBGModule3(t, rec, canary)
	aud := &bgAudit{rec: rec}
	logs := &bgLogs{}
	lg := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.Level(-8)}))
	m3, err := breakglass.NewM3(mod.srv.URL, config.Secret(bgModuleKey), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := breakglass.New(breakglass.Config{Module: m3, Audit: aud, MFAFresh: 120 * time.Second, Now: clk.now, Log: lg})
	if err != nil {
		t.Fatal(err)
	}
	api, err := New(Deps{Verifier: m.Verifier(t), Resolver: bgResolver{}, Admins: bgAdmins{}, Store: &admin.Store{}, Logger: lg, BreakGlass: svc})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	api.Mount(mux)
	return &bgRig{t: t, m: m, clk: clk, mux: mux, rec: rec, mod: mod, aud: aud, logs: logs, canary: canary}
}

// token is an administrator's access token at aal2 whose latest TOTP verification was `ago` before the rig's clock; ago < 0 means the token has no amr claim at all.
func (r *bgRig) token(sub string, ago time.Duration) string {
	c := r.m.Good(sub).With("aal", "aal2", "session_id", liveSession)
	if ago >= 0 {
		c = c.With("amr", []map[string]any{{"method": "totp", "timestamp": r.clk.now().Add(-ago).Unix()}, {"method": "password", "timestamp": r.clk.now().Add(-ago - time.Hour).Unix()}})
	}
	return r.m.Mint(c)
}

func (r *bgRig) fresh() string { return r.token(bgAdminLogin, 10*time.Second) }

type bgBody struct {
	AccountID string `json:"account_id"`
	Reason    string `json:"reason"`
	Confirm   string `json:"confirm"`
}

func bgGood() bgBody { return bgBody{AccountID: bgAccount, Reason: bgReasonText, Confirm: bgAccount} }

func (r *bgRig) post(bearer string, body any) *httptest.ResponseRecorder {
	r.t.Helper()
	var b []byte
	switch v := body.(type) {
	case string:
		b = []byte(v)
	default:
		b, _ = json.Marshal(v)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/m3/break-glass", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

type bgEnvelope struct {
	Error struct {
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Details map[string]any `json:"details"`
	} `json:"error"`
}

func bgErr(t *testing.T, rec *httptest.ResponseRecorder) bgEnvelope {
	t.Helper()
	var e bgEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	return e
}

// bgNoLeak fails when a response (headers and body) carries the canary, the host, the username, the module's own text or the module's key.
func (r *bgRig) noLeak(rec *httptest.ResponseRecorder, what string) {
	r.t.Helper()
	all := rec.Body.String()
	for k, v := range rec.Header() {
		all += "\n" + k + ": " + strings.Join(v, ",")
	}
	for name, needle := range map[string]string{"the canary": r.canary, "the SMTP host": bgHost, "the SMTP username": bgUser, "the module's own text": bgModuleText, "the module's key": bgModuleKey, "the module's address": r.mod.srv.URL} {
		if strings.Contains(all, needle) {
			r.t.Errorf("%s: the response carries %s: %s", what, name, all)
		}
	}
}

func (r *bgRig) assertHeaders(rec *httptest.ResponseRecorder, what string) {
	r.t.Helper()
	if got := rec.Header().Get("Cache-Control"); got != "no-store, no-cache" {
		r.t.Errorf("%s: Cache-Control is %q, want %q", what, got, "no-store, no-cache")
	}
	if got := rec.Header().Get("Pragma"); got != "no-cache" {
		r.t.Errorf("%s: Pragma is %q, want no-cache", what, got)
	}
}

// TestBreakGlass_TheCleanRequestRevealsOnceInTheDocumentedOrderAndSaysDoNotKeepIt is the control of the file: all the gates pass, the canary is in the response (and only there), the headers forbid every cache, and the
// events came in the order GET account, audit "requested", POST break-glass, audit "revealed".
func TestBreakGlass_TheCleanRequestRevealsOnceInTheDocumentedOrderAndSaysDoNotKeepIt(t *testing.T) {
	r := newBGRig(t, modclient.Options{})
	rec := r.post(r.fresh(), bgGood())
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	r.assertHeaders(rec, "the success")
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type %q", ct)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %s", rec.Body.String())
	}
	want := map[string]any{"account_id": bgAccount, "smtp_host": bgHost, "smtp_port": float64(587), "smtp_username": bgUser, "smtp_secret": r.canary}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the body is %v, want exactly %v", got, want)
	}
	if order, wantOrder := r.rec.got(), []string{"module:GET", "audit:requested", "module:POST", "audit:revealed"}; !reflect.DeepEqual(order, wantOrder) {
		t.Errorf("the events came in the order %v, want %v", order, wantOrder)
	}
	rows := r.aud.snapshot()
	if len(rows) != 2 || rows[0].Outcome != "requested" || rows[1].Outcome != "revealed" {
		t.Fatalf("audit rows %+v", rows)
	}
	for i, row := range rows {
		if row.AccountID != bgAccount || row.OwnerUserID != bgOwner || row.Reason != bgReasonText || r.aud.ids[i] != bgAdminLogin {
			t.Errorf("row %d = %+v by %s", i, row, r.aud.ids[i])
		}
	}
	body, authHeader := r.mod.lastPost()
	var sent map[string]any
	if json.Unmarshal([]byte(body), &sent) != nil || sent["reason"] != bgReasonText || sent["requested_by"] != "Ada" || sent["requested_by_id"] != bgAdminLogin || len(sent) != 3 || authHeader != "Bearer "+bgModuleKey {
		t.Errorf("module 3 was sent %s with %q", body, authHeader)
	}
}

// TestBreakGlass_EachGateRefusesWithItsOwnCodeAndModule3IsNeverAskedToReveal is the brief's (b): every gate refuses with its own status and code, the fake module receives ZERO break-glass POSTs, no response
// carries the canary, and the paired control (the clean request) is served with the module asked exactly once.
func TestBreakGlass_EachGateRefusesWithItsOwnCodeAndModule3IsNeverAskedToReveal(t *testing.T) {
	type tc struct {
		name    string
		token   func(r *bgRig) string
		body    any
		arrange func(r *bgRig)
		status  int
		code    string
		field   string // details.field of a validation error
		gets    int    // lookups the refusal needed
		rows    int
	}
	stale := func(ago time.Duration) func(r *bgRig) string {
		return func(r *bgRig) string { return r.token(bgAdminLogin, ago) }
	}
	blank, short, long := bgGood(), bgGood(), bgGood()
	blank.Reason, short.Reason, long.Reason = "   ", "ab", strings.Repeat("x", 501)
	noConfirm, otherConfirm, upperConfirm := bgGood(), bgGood(), bgGood()
	noConfirm.Confirm, otherConfirm.Confirm, upperConfirm.Confirm = "", bgUnknownAcc, strings.ToUpper(bgAccount)
	unknown := bgBody{AccountID: bgUnknownAcc, Reason: bgReasonText, Confirm: bgUnknownAcc}
	malformed := bgBody{AccountID: "x", Reason: bgReasonText, Confirm: "x"}
	cases := []tc{
		{"stale: the last code is 3 minutes old", stale(3 * time.Minute), bgGood(), nil, 403, "mfa_stale", "", 0, 0},
		{"stale: one second past the window", stale(121 * time.Second), bgGood(), nil, 403, "mfa_stale", "", 0, 0},
		{"stale: aal2 but no amr claim at all", stale(-1), bgGood(), nil, 403, "mfa_stale", "", 0, 0},
		{"blank reason", nil, blank, nil, 400, "reason_required", "", 0, 0},
		{"two-character reason", nil, short, nil, 400, "reason_required", "", 0, 0},
		{"501-character reason", nil, long, nil, 400, "reason_required", "", 0, 0},
		{"no confirmation", nil, noConfirm, nil, 400, "validation_failed", "confirm", 0, 0},
		{"the confirmation of another account", nil, otherConfirm, nil, 400, "validation_failed", "confirm", 0, 0},
		{"the confirmation in upper case", nil, upperConfirm, nil, 400, "validation_failed", "confirm", 0, 0},
		{"an account id that is not a uuid", nil, malformed, nil, 400, "validation_failed", "account_id", 0, 0},
		{"an account module 3 does not know", nil, unknown, nil, 404, "not_found", "", 1, 0},
		{"the audit row cannot be written", nil, bgGood(), func(r *bgRig) { r.aud.setFail("requested", errors.New("the database is gone")) }, 503, "audit_unavailable", "", 1, 0},
		{"the administrator was disabled at the first row", nil, bgGood(), func(r *bgRig) { r.aud.setFail("requested", admin.ErrNotAdmin) }, 403, "forbidden", "", 1, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newBGRig(t, modclient.Options{})
			if c.arrange != nil {
				c.arrange(r)
			}
			bearer := r.fresh()
			if c.token != nil {
				bearer = c.token(r)
			}
			rec := r.post(bearer, c.body)
			e := bgErr(t, rec)
			if rec.Code != c.status || e.Error.Code != c.code {
				t.Fatalf("got %d %q (%s), want %d %q", rec.Code, e.Error.Code, rec.Body.String(), c.status, c.code)
			}
			if c.field != "" && e.Error.Details["field"] != c.field {
				t.Errorf("details %v, want field %q", e.Error.Details, c.field)
			}
			if n := r.rec.count("module:POST"); n != 0 {
				t.Errorf("module 3 received %d break-glass requests after a refusal, want 0", n)
			}
			if n := r.rec.count("module:GET"); n != c.gets {
				t.Errorf("module 3 received %d lookups, want %d", n, c.gets)
			}
			if n := len(r.aud.snapshot()); n != c.rows {
				t.Errorf("%d audit rows, want %d", n, c.rows)
			}
			r.noLeak(rec, c.name)
			r.assertHeaders(rec, c.name)
		})
	}
	// the paired control, over the same rig: the clean request is served and the module is asked once
	r := newBGRig(t, modclient.Options{})
	if rec := r.post(r.fresh(), bgGood()); rec.Code != 200 || r.rec.count("module:POST") != 1 {
		t.Fatalf("control: %d and %d module calls", rec.Code, r.rec.count("module:POST"))
	}
}

// TestBreakGlass_TheGatesAnswerInTheirOrderOverHTTP: with two causes at once the first gate's code is the answer.
func TestBreakGlass_TheGatesAnswerInTheirOrderOverHTTP(t *testing.T) {
	r := newBGRig(t, modclient.Options{})
	bad := bgBody{AccountID: bgUnknownAcc, Reason: "", Confirm: "x"}
	if rec := r.post(r.token(bgAdminLogin, time.Hour), bad); bgErr(t, rec).Error.Code != "mfa_stale" {
		t.Errorf("stale, blank reason, wrong confirmation, unknown account: %s", rec.Body.String())
	}
	if rec := r.post(r.fresh(), bad); bgErr(t, rec).Error.Code != "reason_required" {
		t.Errorf("blank reason, wrong confirmation, unknown account: %s", rec.Body.String())
	}
	bad.Reason = bgReasonText
	if rec := r.post(r.fresh(), bad); bgErr(t, rec).Error.Code != "validation_failed" || bgErr(t, rec).Error.Details["field"] != "confirm" {
		t.Errorf("wrong confirmation, unknown account: %d %s", rec.Code, rec.Body.String())
	}
	bad.Confirm = bad.AccountID
	if rec := r.post(r.fresh(), bad); bgErr(t, rec).Error.Code != "not_found" {
		t.Errorf("unknown account: %d", rec.Code)
	}
	if r.rec.count("module:POST") != 0 || len(r.aud.snapshot()) != 0 {
		t.Errorf("events %v, rows %v: nothing past the existence gate may have happened", r.rec.got(), r.aud.snapshot())
	}
}

// TestBreakGlass_TheSecondRowIsWrittenBeforeTheSecretIsShown: the module answered, the trail cannot be completed: 503 audit_unavailable, no canary anywhere in the response, and the module WAS asked once
// (so it is the second row that stopped the secret). The control has a working writer and shows the canary.
func TestBreakGlass_TheSecondRowIsWrittenBeforeTheSecretIsShown(t *testing.T) {
	r := newBGRig(t, modclient.Options{})
	r.aud.setFail("revealed", errors.New("insert refused"))
	rec := r.post(r.fresh(), bgGood())
	if rec.Code != 503 || bgErr(t, rec).Error.Code != "audit_unavailable" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	r.noLeak(rec, "the second row refused")
	r.assertHeaders(rec, "the second row refused")
	if r.rec.count("module:POST") != 1 {
		t.Errorf("module 3 was asked %d times, want 1", r.rec.count("module:POST"))
	}
	if order, want := r.rec.got(), []string{"module:GET", "audit:requested", "module:POST", "audit:revealed:refused"}; !reflect.DeepEqual(order, want) {
		t.Errorf("events %v, want %v", order, want)
	}
	// control
	c := newBGRig(t, modclient.Options{})
	if rec := c.post(c.fresh(), bgGood()); rec.Code != 200 || !strings.Contains(rec.Body.String(), c.canary) {
		t.Fatalf("control: %d", rec.Code)
	}
}

// TestBreakGlass_AModuleFailureIs502WithOneWordOfTheClosedSetAndAFailedRow: the module's own text, status and request id never reach the client; the audit trail says failed with the word.
func TestBreakGlass_AModuleFailureIs502WithOneWordOfTheClosedSetAndAFailedRow(t *testing.T) {
	envelope := func(code string) string {
		return `{"error":{"code":"` + code + `","message":"` + bgModuleText + `","request_id":"req_0123456789abcdef0123456789abcdef"}}`
	}
	cases := []struct {
		name   string
		serve  func(w http.ResponseWriter, r *http.Request)
		reason string
	}{
		{"404: the flag is off in module 3", func(w http.ResponseWriter, r *http.Request) { bgReply(w, 404, envelope("not_found")) }, "unsupported"},
		{"404 bare", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }, "unsupported"},
		{"401: the operator key", func(w http.ResponseWriter, r *http.Request) { bgReply(w, 401, envelope("unauthenticated")) }, "refused"},
		{"409: no credential", func(w http.ResponseWriter, r *http.Request) { bgReply(w, 409, envelope("conflict")) }, "refused"},
		{"500", func(w http.ResponseWriter, r *http.Request) { bgReply(w, 500, envelope("internal_error")) }, "internal"},
		{"503", func(w http.ResponseWriter, r *http.Request) { bgReply(w, 503, envelope("unavailable")) }, "unavailable"},
		{"a body that is not the contract", func(w http.ResponseWriter, r *http.Request) { bgReply(w, 200, `{"smtp_secret":"`+bgModuleText+`"}`) }, "contract"},
		{"a slow module", func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(700 * time.Millisecond)
			bgReply(w, 200, `{}`)
		}, "timeout"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newBGRig(t, modclient.Options{Timeout: 300 * time.Millisecond})
			r.mod.setPost(c.serve)
			rec := r.post(r.fresh(), bgGood())
			e := bgErr(t, rec)
			if rec.Code != 502 || e.Error.Code != "module_failed" || e.Error.Details["module"] != "m3" || e.Error.Details["reason"] != c.reason || len(e.Error.Details) != 2 {
				t.Fatalf("got %d %s, want 502 module_failed {module m3, reason %s}", rec.Code, rec.Body.String(), c.reason)
			}
			r.noLeak(rec, c.name)
			r.assertHeaders(rec, c.name)
			rows := r.aud.snapshot()
			if len(rows) != 2 || rows[0].Outcome != "requested" || rows[1].Outcome != "failed" || rows[1].Failure != c.reason {
				t.Errorf("audit rows %+v, want requested then failed/%s", rows, c.reason)
			}
			if r.rec.count("module:POST") != 1 {
				t.Errorf("module 3 received %d break-glass requests, want 1 (never retried)", r.rec.count("module:POST"))
			}
		})
	}
	// every reason the route can answer is one the documentation lists
	listed := breakglass.Reasons()
	for _, c := range cases {
		found := false
		for _, l := range listed {
			found = found || l == c.reason
		}
		if !found {
			t.Errorf("the reason %q is not in breakglass.Reasons()", c.reason)
		}
	}
}

// TestBreakGlass_NothingIsCachedBetweenRequests is the brief's (d): a success does not make the next request easier. The same token is refused after the window, a fresh code without the confirmation is
// refused, and a complete second request is a second full reveal with two more rows.
func TestBreakGlass_NothingIsCachedBetweenRequests(t *testing.T) {
	r := newBGRig(t, modclient.Options{})
	tok := r.fresh()
	if rec := r.post(tok, bgGood()); rec.Code != 200 {
		t.Fatalf("the first reveal: %d %s", rec.Code, rec.Body.String())
	}
	// the clock moves past the window: the very same token (still a valid login) is stale for a second reveal
	r.clk.advance(125 * time.Second)
	rec := r.post(tok, bgGood())
	if rec.Code != 403 || bgErr(t, rec).Error.Code != "mfa_stale" {
		t.Fatalf("the same token after the window: %d %s, want 403 mfa_stale", rec.Code, rec.Body.String())
	}
	r.noLeak(rec, "the second request with the stale token")
	if r.rec.count("module:POST") != 1 {
		t.Fatalf("module 3 was asked %d times, want 1: the stale second request must not reach it", r.rec.count("module:POST"))
	}
	// a fresh code does not carry the first confirmation over
	again := r.token(bgAdminLogin, 5*time.Second)
	noConfirm := bgGood()
	noConfirm.Confirm = ""
	rec = r.post(again, noConfirm)
	if rec.Code != 400 || bgErr(t, rec).Error.Details["field"] != "confirm" {
		t.Fatalf("a fresh code and no confirmation: %d %s", rec.Code, rec.Body.String())
	}
	// both: a second, complete reveal
	rec = r.post(again, bgGood())
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), r.canary) {
		t.Fatalf("the second complete request: %d", rec.Code)
	}
	if r.rec.count("module:POST") != 2 || len(r.aud.snapshot()) != 4 {
		t.Fatalf("after two reveals: %d module calls and %d rows, want 2 and 4 (%v)", r.rec.count("module:POST"), len(r.aud.snapshot()), r.rec.got())
	}
}

// TestBreakGlass_TheTokensNewestTOTPEntryIsTheOneThatCounts: an old TOTP entry beside a new one is fresh; a new one that is not a totp entry does not count; only a `totp` method counts.
func TestBreakGlass_TheTokensNewestTOTPEntryIsTheOneThatCounts(t *testing.T) {
	r := newBGRig(t, modclient.Options{})
	mint := func(entries []map[string]any) string {
		return r.m.Mint(r.m.Good(bgAdminLogin).With("aal", "aal2", "session_id", liveSession, "amr", entries))
	}
	now := r.clk.now()
	cases := []struct {
		name    string
		entries []map[string]any
		ok      bool
	}{
		{"an old totp entry and a new one", []map[string]any{{"method": "totp", "timestamp": now.Add(-time.Hour).Unix()}, {"method": "totp", "timestamp": now.Add(-5 * time.Second).Unix()}}, true},
		{"the new one first", []map[string]any{{"method": "totp", "timestamp": now.Add(-5 * time.Second).Unix()}, {"method": "totp", "timestamp": now.Add(-time.Hour).Unix()}}, true},
		{"only an old totp entry", []map[string]any{{"method": "totp", "timestamp": now.Add(-time.Hour).Unix()}}, false},
		{"a fresh password entry is not a code", []map[string]any{{"method": "totp", "timestamp": now.Add(-time.Hour).Unix()}, {"method": "password", "timestamp": now.Add(-time.Second).Unix()}}, false},
		{"a fresh entry of another method", []map[string]any{{"method": "otp", "timestamp": now.Add(-time.Second).Unix()}}, false},
		{"an entry with no timestamp", []map[string]any{{"method": "totp"}}, false},
		{"no entries", []map[string]any{}, false},
	}
	for _, c := range cases {
		rec := r.post(mint(c.entries), bgGood())
		if c.ok && rec.Code != 200 {
			t.Errorf("%s: %d %s, want served", c.name, rec.Code, rec.Body.String())
		}
		if !c.ok && (rec.Code != 403 || bgErr(t, rec).Error.Code != "mfa_stale") {
			t.Errorf("%s: %d %s, want 403 mfa_stale", c.name, rec.Code, rec.Body.String())
		}
	}
}

// TestBreakGlass_NoLogLineCarriesTheSecret is the brief's (a), log half: with the handler's logger and the service's logger writing into one buffer at the lowest level, every path of the route is driven, and
// the canary, the SMTP host and the SMTP username are in none of the lines. The control shows the search can see (the response of the success has all three) and the log is not empty.
func TestBreakGlass_NoLogLineCarriesTheSecret(t *testing.T) {
	r := newBGRig(t, modclient.Options{Timeout: 300 * time.Millisecond})
	var responses []string
	collect := func(rec *httptest.ResponseRecorder) { responses = append(responses, rec.Body.String()) }
	ok := r.post(r.fresh(), bgGood())
	if ok.Code != 200 {
		t.Fatalf("the success: %d", ok.Code)
	}
	collect(r.post(r.token(bgAdminLogin, time.Hour), bgGood()))
	bad := bgGood()
	bad.Reason = ""
	collect(r.post(r.fresh(), bad))
	bad = bgGood()
	bad.Confirm = "x"
	collect(r.post(r.fresh(), bad))
	collect(r.post(r.fresh(), bgBody{AccountID: bgUnknownAcc, Reason: bgReasonText, Confirm: bgUnknownAcc}))
	collect(r.post(r.fresh(), `{"account_id":`))
	r.mod.setPost(func(w http.ResponseWriter, _ *http.Request) {
		bgReply(w, 500, `{"error":{"code":"internal_error","message":"`+bgModuleText+`"}}`)
	})
	collect(r.post(r.fresh(), bgGood()))
	r.mod.setPost(func(w http.ResponseWriter, _ *http.Request) { time.Sleep(700 * time.Millisecond) })
	collect(r.post(r.fresh(), bgGood()))
	r.mod.setPost(nil)
	r.aud.setFail("revealed", errors.New("insert refused"))
	collect(r.post(r.fresh(), bgGood()))
	r.aud.setFail("revealed", nil)
	r.aud.setFail("requested", errors.New("insert refused"))
	collect(r.post(r.fresh(), bgGood()))

	logs := r.logs.String()
	for name, needle := range map[string]string{"the canary": r.canary, "the SMTP host": bgHost, "the SMTP username": bgUser, "the module's own text": bgModuleText} {
		if strings.Contains(logs, needle) {
			t.Errorf("the log carries %s", name)
		}
	}
	for _, resp := range responses {
		if strings.Contains(resp, r.canary) {
			t.Errorf("a refusal's body carries the canary: %s", resp)
		}
	}
	// the instrument sees: the one answer that holds the secret has all three, and the log has lines of both services
	for name, needle := range map[string]string{"the canary": r.canary, "the SMTP host": bgHost, "the SMTP username": bgUser} {
		if !strings.Contains(ok.Body.String(), needle) {
			t.Errorf("control: the success lacks %s, so the search proves nothing", name)
		}
	}
	if n := strings.Count(logs, "\n"); n < 8 || !strings.Contains(logs, "break-glass refused") || !strings.Contains(logs, "break-glass module call failed") || !strings.Contains(logs, "break-glass audit row could not be written") {
		t.Errorf("the log has %d lines and lacks the expected ones:\n%s", n, logs)
	}
}

// TestBreakGlass_EveryAnswerOfTheRouteForbidsCaching is the brief's (e): over the whole battery of this file's answers (a success and every refusal the handler can give) the headers are the ones that forbid
// every cache, and the success is the only one with credentials.
func TestBreakGlass_EveryAnswerOfTheRouteForbidsCaching(t *testing.T) {
	r := newBGRig(t, modclient.Options{})
	tooLong := bgGood()
	tooLong.Reason = strings.Repeat("x", 600)
	unknown := bgBody{AccountID: bgUnknownAcc, Reason: bgReasonText, Confirm: bgUnknownAcc}
	answers := map[string]*httptest.ResponseRecorder{
		"success":          r.post(r.fresh(), bgGood()),
		"stale":            r.post(r.token(bgAdminLogin, time.Hour), bgGood()),
		"reason":           r.post(r.fresh(), tooLong),
		"unknown account":  r.post(r.fresh(), unknown),
		"not JSON":         r.post(r.fresh(), "{"),
		"unknown member":   r.post(r.fresh(), `{"account_id":"`+bgAccount+`","reason":"a reason","confirm":"`+bgAccount+`","force":true}`),
		"two objects":      r.post(r.fresh(), `{}{}`),
		"no body at all":   r.post(r.fresh(), ""),
		"JSON null":        r.post(r.fresh(), "null"),
		"a JSON array":     r.post(r.fresh(), "[]"),
		"a number as text": r.post(r.fresh(), `{"account_id":5}`),
	}
	for name, rec := range answers {
		r.assertHeaders(rec, name)
		if name != "success" {
			if rec.Code < 400 || strings.Contains(rec.Body.String(), "smtp_secret") {
				t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
			}
			r.noLeak(rec, name)
		}
	}
	if answers["success"].Code != 200 {
		t.Fatalf("control: the success is %d", answers["success"].Code)
	}
	if answers["JSON null"].Code != 400 || bgErr(t, answers["JSON null"]).Error.Code != "reason_required" {
		t.Errorf("JSON null: %d %s", answers["JSON null"].Code, answers["JSON null"].Body.String())
	}
	// a request the handler is never reached by (a plain user, no token) still gets the middleware's no-store
	for name, tok := range map[string]string{"no token": "", "a plain user": r.m.Mint(r.m.Good(bgPlainLogin).With("aal", "aal2"))} {
		rec := r.post(tok, bgGood())
		if rec.Code != 401 && rec.Code != 403 || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
			t.Errorf("%s: %d with Cache-Control %q", name, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	if r.rec.count("module:POST") != 1 {
		t.Errorf("module 3 received %d break-glass requests over the whole battery, want 1 (the success)", r.rec.count("module:POST"))
	}
}

// TestBreakGlass_APlainUserAndAnAdminOnAal1NeverReachTheService: the middleware's refusals, with a counting module behind: zero calls of any kind.
func TestBreakGlass_APlainUserAndAnAdminOnAal1NeverReachTheService(t *testing.T) {
	r := newBGRig(t, modclient.Options{})
	aal1Admin := r.m.Mint(r.m.Good(bgAdminLogin).With("aal", "aal1", "amr", []map[string]any{{"method": "totp", "timestamp": r.clk.now().Unix()}}))
	for name, c := range map[string]struct {
		tok  string
		code int
		want string
	}{
		"a plain user at aal2 with a fresh code": {r.m.Mint(r.m.Good(bgPlainLogin).With("aal", "aal2", "amr", []map[string]any{{"method": "totp", "timestamp": r.clk.now().Unix()}})), 403, "forbidden"},
		"an administrator at aal1":               {aal1Admin, 403, "mfa_required"},
		"a forged token":                         {r.m.Forged(r.m.Good(bgAdminLogin).With("aal", "aal2", "session_id", liveSession)), 401, "unauthenticated"},
	} {
		rec := r.post(c.tok, bgGood())
		if rec.Code != c.code || bgErr(t, rec).Error.Code != c.want {
			t.Errorf("%s: %d %s, want %d %s", name, rec.Code, rec.Body.String(), c.code, c.want)
		}
	}
	if n := len(r.rec.got()); n != 0 {
		t.Errorf("%d events (%v) after refusals of the middleware, want none", n, r.rec.got())
	}
}

// TestBreakGlass_TheBodyIsStrict: only the three members, as JSON, as one object; a wrong verb is not a route. Nothing reaches module 3.
func TestBreakGlass_TheBodyIsStrict(t *testing.T) {
	r := newBGRig(t, modclient.Options{})
	for name, c := range map[string]struct {
		body string
		ct   string
		code int
		want string
	}{
		"an unknown member":        {`{"account_id":"` + bgAccount + `","reason":"a good reason","confirm":"` + bgAccount + `","override":true}`, "application/json", 400, "bad_request"},
		"two objects":              {`{"account_id":"x"}{}`, "application/json", 400, "bad_request"},
		"not JSON":                 {`account_id=x`, "application/json", 400, "bad_request"},
		"a form":                   {`account_id=x`, "application/x-www-form-urlencoded", 415, "unsupported_media_type"},
		"text":                     {`{}`, "text/plain", 415, "unsupported_media_type"},
		"a string for the id":      {`{"account_id":5,"reason":"a good reason","confirm":"5"}`, "application/json", 400, "bad_request"},
		"a 70 KiB body":            {`{"reason":"` + strings.Repeat("x", 70<<10) + `"}`, "application/json", 413, "payload_too_large"},
		"an empty object":          {`{}`, "application/json", 400, "reason_required"},
		"the members in any order": {`{"confirm":"` + bgAccount + `","reason":"a good reason","account_id":"` + bgAccount + `"}`, "application/json", 200, ""},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/m3/break-glass", strings.NewReader(c.body))
		req.Header.Set("Content-Type", c.ct)
		req.Header.Set("Authorization", "Bearer "+r.fresh())
		rec := httptest.NewRecorder()
		r.mux.ServeHTTP(rec, req)
		if rec.Code != c.code || (c.want != "" && bgErr(t, rec).Error.Code != c.want) {
			t.Errorf("%s: %d %s, want %d %s", name, rec.Code, rec.Body.String(), c.code, c.want)
		}
	}
	if r.rec.count("module:POST") != 1 {
		t.Errorf("module 3 received %d break-glass requests, want 1 (only the last, valid, body)", r.rec.count("module:POST"))
	}
	// the other verbs are not routes
	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		req := httptest.NewRequest(m, "/v1/admin/m3/break-glass", nil)
		req.Header.Set("Authorization", "Bearer "+r.fresh())
		rec := httptest.NewRecorder()
		r.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 405 or 404", m, rec.Code)
		}
	}
}

// TestBreakGlass_AnUnconfiguredRouteAnswers503AndTouchesNothing: no service (nil, or a typed nil) is `module_unconfigured`, never a panic.
func TestBreakGlass_AnUnconfiguredRouteAnswers503AndTouchesNothing(t *testing.T) {
	m := authtest.NewHS256(t)
	var typedNil *breakglass.Service
	for name, bg := range map[string]BreakGlass{"nil": nil, "a typed nil": typedNil} {
		api, err := New(Deps{Verifier: m.Verifier(t), Resolver: bgResolver{}, Admins: bgAdmins{}, Store: &admin.Store{}, BreakGlass: bg})
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		api.Mount(mux)
		b, _ := json.Marshal(bgGood())
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/m3/break-glass", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+m.Mint(m.Good(bgAdminLogin).With("aal", "aal2", "session_id", liveSession)))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != 503 || bgErr(t, rec).Error.Code != "module_unconfigured" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

// spyBreakGlass records what the handler hands the service, and refuses.
type spyBreakGlass struct{ got []breakglass.Request }

func (s *spyBreakGlass) Reveal(_ context.Context, in breakglass.Request) (*breakglass.Revealed, error) {
	s.got = append(s.got, in)
	return nil, breakglass.ErrMFAStale
}

// TestBreakGlass_TheHandlerHandsTheServiceTheAdminTheBodyAndTheTokensLastTOTP: the identity is the verified principal's, never the body's; the time is the token's newest totp entry, the zero time when it has none.
func TestBreakGlass_TheHandlerHandsTheServiceTheAdminTheBodyAndTheTokensLastTOTP(t *testing.T) {
	m := authtest.NewHS256(t)
	spy := &spyBreakGlass{}
	api, err := New(Deps{Verifier: m.Verifier(t), Resolver: bgResolver{}, Admins: bgAdmins{}, Store: &admin.Store{}, BreakGlass: spy})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	api.Mount(mux)
	do := func(tok string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(bgGood())
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/m3/break-glass", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	at := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	rec := do(m.Mint(m.Good(bgAdminLogin).With("aal", "aal2", "session_id", liveSession, "amr", []map[string]any{{"method": "totp", "timestamp": at.Unix()}})))
	if rec.Code != 403 || bgErr(t, rec).Error.Code != "mfa_stale" {
		t.Fatalf("the spy's ErrMFAStale came out as %d %s", rec.Code, rec.Body.String())
	}
	do(m.Mint(m.Good(bgAdminLogin).With("aal", "aal2", "session_id", liveSession)))
	if len(spy.got) != 2 {
		t.Fatalf("%d calls", len(spy.got))
	}
	first, second := spy.got[0], spy.got[1]
	if first.AdminID != bgAdminLogin || first.AdminName != "Ada" || first.AccountID != bgAccount || first.Confirm != bgAccount || first.Reason != bgReasonText || !first.TOTPAt.Equal(at) {
		t.Errorf("the first request: %+v, want the verified admin, the body and TOTPAt %s", first, at)
	}
	if !second.TOTPAt.IsZero() {
		t.Errorf("a token with no amr claim carried TOTPAt %s, want the zero time", second.TOTPAt)
	}
}

// TestBreakGlass_TheErrorMapperKnowsTheTwoErrorsOfTheServiceAndNothingElse.
func TestBreakGlass_TheErrorMapperKnowsTheTwoErrorsOfTheServiceAndNothingElse(t *testing.T) {
	if m := classify(breakglass.ErrMFAStale); m.Code != codeMFAStale {
		t.Errorf("ErrMFAStale = %+v", m)
	}
	for _, reason := range breakglass.Reasons() {
		m := classify(&breakglass.ModuleError{Reason: reason, Status: 418, Code: "teapot", RequestID: "req_x"})
		if m.Code != codeModuleFailed || !reflect.DeepEqual(m.Details, []any{"module", "m3", "reason", reason}) {
			t.Errorf("a ModuleError of %s = %+v", reason, m)
		}
	}
	wrapped := errors.Join(errors.New("context"), &breakglass.ModuleError{Reason: breakglass.ReasonTimeout})
	if m := classify(wrapped); m.Code != codeModuleFailed {
		t.Errorf("a wrapped ModuleError = %+v", m)
	}
	for name, c := range map[error]string{admin.ErrReasonRequired: codeReasonRequired, admin.ErrAuditUnavailable: codeAuditUnavailable, admin.ErrNotFound: codeNotFound, admin.ErrNotAdmin: codeForbidden} {
		if got := classify(name).Code; got != c {
			t.Errorf("%v = %s, want %s", name, got, c)
		}
	}
}

// TestBreakGlass_TheDocumentSaysWhatTheRouteDoes holds Docs/admin-api.md to the route's own facts that the generic route-and-code test does not read: the route's section names the gates, the headers, the
// dial, the module contract and every reason of the closed set.
func TestBreakGlass_TheDocumentSaysWhatTheRouteDoes(t *testing.T) {
	b, err := os.ReadFile("../../Docs/admin-api.md")
	if err != nil {
		t.Fatalf("cannot read Docs/admin-api.md: %v", err)
	}
	doc := strings.ReplaceAll(string(b), "\r\n", "\n")
	i := strings.Index(doc, "## Module 3 credential break-glass")
	if i < 0 {
		t.Fatal("Docs/admin-api.md has no `## Module 3 credential break-glass` section")
	}
	section := doc[i:]
	if j := strings.Index(section[3:], "\n## "); j >= 0 {
		section = section[:j+3]
	}
	needles := []string{"POST /v1/admin/m3/break-glass", "PLATFORM_ADMIN_MFA_FRESH_SECONDS", "mfa_stale", "reason_required", "validation_failed", "not_found", "audit_unavailable", "module_failed",
		"Cache-Control: no-store, no-cache", "Pragma: no-cache", "m3.break_glass.reveal", "requested", "revealed", "failed", "PLATFORM_M3_ADMIN_TOKEN", "/v1/admin/accounts/{id}/break-glass", "requested_by_id", "credential_revealed", "ADMIN_BREAK_GLASS"}
	needles = append(needles, breakglass.Reasons()...)
	missing := func(text string) []string {
		var out []string
		for _, n := range needles {
			if !strings.Contains(text, n) {
				out = append(out, n)
			}
		}
		return out
	}
	if m := missing(section); len(m) != 0 {
		t.Errorf("the break-glass section of Docs/admin-api.md does not mention %q", m)
	}
	// the control: a section from which one word of the closed set was removed is reported for exactly that word
	if m := missing(strings.ReplaceAll(section, breakglass.ReasonUnsupported, "")); !reflect.DeepEqual(m, []string{breakglass.ReasonUnsupported}) {
		t.Errorf("control: the section without %q was reported as missing %q", breakglass.ReasonUnsupported, m)
	}
}
