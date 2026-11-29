package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/breakglass"
)

// ALERTS AND THE BREAK-GLASS STATUS OF THE ADMIN API (Phase 8, chunk A4): POST /v1/admin/alerts/test, and `break_glass` in GET /v1/admin/me and GET /v1/admin/modules/health. The fakes below stand for the audit
// writer and the alert engine and share ONE event log, so the order the route promises (the record, then the alert) is read from it; the paired controls are the same request with the cause removed.

type alFakes struct {
	mu     sync.Mutex
	events []string // "audit <key>" and "alert <key>", in the order they happened

	audits  []alAudit
	sent    []alerts.Alert
	delivry string
	outcome alerts.Outcome
	auditEr error
}

type alAudit struct{ AdminID, Reason, Key, Delivery string }

func (f *alFakes) AuditAlertTest(_ context.Context, adminID, reason, key, delivery string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.auditEr != nil {
		return f.auditEr
	}
	f.audits = append(f.audits, alAudit{adminID, reason, key, delivery})
	f.events = append(f.events, "audit "+key)
	return nil
}

func (f *alFakes) Notify(ctx context.Context, a alerts.Alert) { f.Submit(ctx, a) }

func (f *alFakes) Submit(_ context.Context, a alerts.Alert) alerts.Outcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, a)
	f.events = append(f.events, "alert "+a.Key)
	if f.outcome != "" {
		return f.outcome
	}
	if f.delivry == alerts.DeliveryLogOnly {
		return alerts.OutcomeLogged
	}
	return alerts.OutcomeQueued
}

func (f *alFakes) Delivery() string {
	if f.delivry == "" {
		return alerts.DeliveryWebhook
	}
	return f.delivry
}

func (f *alFakes) snapshot() ([]alAudit, []alerts.Alert, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]alAudit(nil), f.audits...), append([]alerts.Alert(nil), f.sent...), append([]string(nil), f.events...)
}

type fakeWatch struct{ st breakglass.Status }

func (f fakeWatch) Status() breakglass.Status { return f.st }

func newAlertRig(t *testing.T, mutate func(*Deps)) *rig {
	t.Helper()
	m := authtest.NewHS256(t)
	adm := &fakeAdmins{}
	d := Deps{Verifier: m.Verifier(t), Resolver: fakeResolver{}, Admins: adm, Store: &admin.Store{}}
	if mutate != nil {
		mutate(&d)
	}
	a, err := New(d)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	return &rig{t: t, m: m, api: a, admins: adm, mux: mux}
}

func alertRigWith(t *testing.T, f *alFakes) *rig {
	return newAlertRig(t, func(d *Deps) { d.Alerts, d.AlertAudit = f, f })
}

var testKeyShape = regexp.MustCompile(`^test:[0-9a-f]{32}$`)

func alJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("not a JSON object: %v: %s", err, rec.Body.String())
	}
	return m
}

func alErrCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	e, _ := alJSON(t, rec)["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

func TestAlertTest_AuditsFirstThenSendsAFreshKeyAndAnswersQueued(t *testing.T) {
	f := &alFakes{}
	r := alertRigWith(t, f)
	rec := r.uaSend("POST", "/v1/admin/alerts/test", `{"reason":"checking the receiver after the change"}`)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if got := alJSON(t, rec); len(got) != 2 || got["queued"] != true || got["delivery"] != "webhook" {
		t.Errorf("answer = %v, want exactly {queued: true, delivery: webhook}", got)
	}
	audits, sent, events := f.snapshot()
	if len(audits) != 1 || len(sent) != 1 {
		t.Fatalf("%d audit rows and %d alerts, want one each", len(audits), len(sent))
	}
	a, s := audits[0], sent[0]
	if a.AdminID != adminLogin || a.Reason != "checking the receiver after the change" || a.Delivery != "webhook" || !testKeyShape.MatchString(a.Key) {
		t.Errorf("audit = %+v", a)
	}
	if s.Kind != alerts.KindTest || s.Key != a.Key || s.Severity != alerts.Warning || s.Summary == "" || strings.Contains(s.Summary, "\n") {
		t.Errorf("alert = %+v (its key must be the audited key)", s)
	}
	if s.Detail["requested_by_id"] != adminLogin || s.Detail["delivery"] != "webhook" || len(s.Detail) != 2 {
		t.Errorf("alert detail = %v", s.Detail)
	}
	if len(events) != 2 || events[0] != "audit "+a.Key || events[1] != "alert "+a.Key {
		t.Errorf("order = %v, want the audit row first and the alert second", events)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
}

func TestAlertTest_TheReasonIsOptionalAndTheKeyIsFreshEveryTime(t *testing.T) {
	f := &alFakes{delivry: alerts.DeliveryLogOnly}
	r := alertRigWith(t, f)
	for _, body := range []string{"", "{}", `{"reason":""}`, `{"reason":"   "}`} {
		rec := r.uaSend("POST", "/v1/admin/alerts/test", body)
		if rec.Code != 200 {
			t.Fatalf("body %q: status %d: %s", body, rec.Code, rec.Body.String())
		}
		if got := alJSON(t, rec); got["queued"] != true || got["delivery"] != "log_only" {
			t.Errorf("body %q: answer %v", body, got)
		}
	}
	audits, _, _ := f.snapshot()
	if len(audits) != 4 {
		t.Fatalf("%d audit rows, want 4", len(audits))
	}
	keys := map[string]bool{}
	for _, a := range audits {
		keys[a.Key] = true
		if strings.TrimSpace(a.Reason) != "" {
			t.Errorf("a blank reason reached the store as %q (the store puts the fixed text in)", a.Reason)
		}
		if a.Delivery != "log_only" {
			t.Errorf("delivery %q", a.Delivery)
		}
	}
	if len(keys) != 4 {
		t.Errorf("%d distinct keys for 4 calls: a repeated key would be swallowed by the dedupe", len(keys))
	}
}

// THE CONTROL OF "fresh key": the real notifier, with no address, takes every test alert; the same key twice would have been deduped.
func TestAlertTest_TwoTestsInARowAreBothTakenByTheRealNotifier(t *testing.T) {
	hook, err := alerts.NewWebhook(alerts.WebhookConfig{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hook.Close()
	f := &alFakes{}
	r := newAlertRig(t, func(d *Deps) { d.Alerts, d.AlertAudit = hook, f })
	for i := 0; i < 3; i++ {
		rec := r.uaSend("POST", "/v1/admin/alerts/test", `{}`)
		if got := alJSON(t, rec); rec.Code != 200 || got["queued"] != true || got["delivery"] != "log_only" {
			t.Fatalf("call %d: %d %v", i, rec.Code, got)
		}
	}
	if st := hook.Stats(); st.LogOnly != 3 || st.Deduped != 0 || st.ByKind[alerts.KindTest].Raised != 3 {
		t.Errorf("notifier stats = %+v, want three test alerts and no dedupe", st)
	}
	// and the control of the control: the notifier DOES dedupe a repeated key
	same := alerts.Alert{Key: "test:same", Kind: alerts.KindTest}
	if hook.Submit(context.Background(), same) != alerts.OutcomeLogged || hook.Submit(context.Background(), same) != alerts.OutcomeDeduped {
		t.Error("the notifier did not dedupe a repeated key: the test above proves nothing")
	}
}

func TestAlertTest_IfTheRecordCannotBeWrittenNothingIsSent(t *testing.T) {
	for _, c := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"the audit row cannot be written", admin.ErrAuditUnavailable, 503, "audit_unavailable"},
		{"the administrator was disabled meanwhile", admin.ErrNotAdmin, 403, "forbidden"},
		{"the reason is two characters", admin.ErrReasonRequired, 400, "reason_required"},
		{"the session was revoked meanwhile", admin.ErrNoSession, 403, "mfa_required"},
	} {
		f := &alFakes{auditEr: c.err}
		r := alertRigWith(t, f)
		rec := r.uaSend("POST", "/v1/admin/alerts/test", `{"reason":"ab"}`)
		if rec.Code != c.status || alErrCode(t, rec) != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body.String(), c.status, c.code)
		}
		if _, sent, _ := f.snapshot(); len(sent) != 0 {
			t.Errorf("%s: %d alert(s) were sent though the record was not made", c.name, len(sent))
		}
	}
	// the control: the same request with the cause removed sends
	f := &alFakes{}
	if rec := alertRigWith(t, f).uaSend("POST", "/v1/admin/alerts/test", `{"reason":"abc"}`); rec.Code != 200 {
		t.Fatalf("control: %d %s", rec.Code, rec.Body.String())
	}
	if _, sent, _ := f.snapshot(); len(sent) != 1 {
		t.Errorf("control: %d alerts sent", len(sent))
	}
}

func TestAlertTest_ARequestThatIsNotUnderstoodSendsNothing(t *testing.T) {
	f := &alFakes{}
	r := alertRigWith(t, f)
	for _, c := range []struct {
		name, ctype, body string
		status            int
		code              string
	}{
		{"an unknown member", "application/json", `{"why":"x"}`, 400, "bad_request"},
		{"a reason that is not text", "application/json", `{"reason":5}`, 400, "bad_request"},
		{"two objects", "application/json", `{}{}`, 400, "bad_request"},
		{"not JSON", "application/json", `reason=abc`, 400, "bad_request"},
		{"another content type", "text/plain", `{"reason":"abc"}`, 415, "unsupported_media_type"},
		{"too large", "application/json", `{"reason":"` + strings.Repeat("x", 70<<10) + `"}`, 413, "payload_too_large"},
	} {
		req := httptest.NewRequest("POST", "/v1/admin/alerts/test", strings.NewReader(c.body))
		req.Header.Set("Authorization", "Bearer "+r.adminToken())
		req.Header.Set("Content-Type", c.ctype)
		rec := httptest.NewRecorder()
		r.mux.ServeHTTP(rec, req)
		if rec.Code != c.status || alErrCode(t, rec) != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, abbreviateBody(rec.Body.String()), c.status, c.code)
		}
	}
	if audits, sent, _ := f.snapshot(); len(audits) != 0 || len(sent) != 0 {
		t.Errorf("a request that was not understood wrote %d audit rows and sent %d alerts", len(audits), len(sent))
	}
}

func abbreviateBody(s string) string {
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}

func TestAlertTest_ACallerWhoIsNotAnAdministratorAtTheSecondFactorReachesNothing(t *testing.T) {
	f := &alFakes{}
	r := alertRigWith(t, f)
	for name, tok := range map[string]string{
		"no token":       "",
		"a plain user":   r.m.Mint(r.m.Good(plainLogin).With("aal", "aal2", "session_id", liveSession)),
		"aal1":           r.m.Mint(r.m.Good(adminLogin).With("aal", "aal1", "session_id", liveSession)),
		"a forged token": r.m.Forged(r.m.Good(adminLogin).With("aal", "aal2", "session_id", liveSession)),
	} {
		rec := r.do("POST", "/v1/admin/alerts/test", tok)
		if rec.Code != 401 && rec.Code != 403 {
			t.Errorf("%s: %d, want 401 or 403", name, rec.Code)
		}
	}
	if audits, sent, _ := f.snapshot(); len(audits) != 0 || len(sent) != 0 {
		t.Errorf("a caller who is no administrator reached the audit writer (%d) or the alert engine (%d)", len(audits), len(sent))
	}
	// the control: the administrator at aal2 reaches both
	if rec := r.uaSend("POST", "/v1/admin/alerts/test", `{}`); rec.Code != 200 {
		t.Fatalf("control: %d", rec.Code)
	}
	if audits, sent, _ := f.snapshot(); len(audits) != 1 || len(sent) != 1 {
		t.Errorf("control: %d audit rows, %d alerts", len(audits), len(sent))
	}
}

func TestAlertTest_AnAlertThatCannotBeQueuedIsSaidSo(t *testing.T) {
	for _, out := range []alerts.Outcome{alerts.OutcomeQueueFull, alerts.OutcomeClosed, alerts.OutcomeDeduped} {
		f := &alFakes{outcome: out}
		rec := alertRigWith(t, f).uaSend("POST", "/v1/admin/alerts/test", `{}`)
		got := alJSON(t, rec)
		if rec.Code != 200 || got["queued"] != false || got["reason"] != string(out) || got["delivery"] != "webhook" {
			t.Errorf("outcome %s: %d %v", out, rec.Code, got)
		}
	}
	// the control: queued and logged both say true, and carry no reason
	for _, out := range []alerts.Outcome{alerts.OutcomeQueued, alerts.OutcomeLogged} {
		got := alJSON(t, alertRigWith(t, &alFakes{outcome: out}).uaSend("POST", "/v1/admin/alerts/test", `{}`))
		if got["queued"] != true || got["reason"] != nil {
			t.Errorf("outcome %s: %v", out, got)
		}
	}
}

func TestAlertTest_WithNoAlertEngineItIsModuleUnconfiguredAndTheAuditIsNotWritten(t *testing.T) {
	f := &alFakes{}
	for name, mutate := range map[string]func(*Deps){
		"no engine":       func(d *Deps) { d.AlertAudit = f },
		"a typed nil one": func(d *Deps) { var w *alerts.Webhook; d.Alerts, d.AlertAudit = w, f },
	} {
		r := newAlertRig(t, mutate)
		rec := r.uaSend("POST", "/v1/admin/alerts/test", `{}`)
		e, _ := alJSON(t, rec)["error"].(map[string]any)
		d, _ := e["details"].(map[string]any)
		if rec.Code != 503 || alErrCode(t, rec) != "module_unconfigured" || d["module"] != "alerts" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if audits, _, _ := f.snapshot(); len(audits) != 0 {
		t.Errorf("an audit row was written for a test that could not be sent")
	}
}

func TestAlertsRoute_IsInTheRouteTable(t *testing.T) {
	found := false
	for _, rt := range Routes() {
		if rt == "POST /v1/admin/alerts/test" {
			found = true
		}
	}
	if !found {
		t.Fatal("POST /v1/admin/alerts/test is not in the route table (the sweep of every route would not cover it)")
	}
	// a wrong verb is refused by the router, and the engine is not reached
	f := &alFakes{}
	r := alertRigWith(t, f)
	for _, m := range []string{"GET", "PUT", "DELETE", "PATCH"} {
		if rec := r.uaSend(m, "/v1/admin/alerts/test", ""); rec.Code != 404 && rec.Code != 405 {
			t.Errorf("%s /v1/admin/alerts/test = %d, want 404 or 405", m, rec.Code)
		}
	}
	if _, sent, _ := f.snapshot(); len(sent) != 0 {
		t.Errorf("a wrong verb sent %d alerts", len(sent))
	}
}

// ---- the break-glass status in /me and in the health ----------------------------------------------------------------------------------------------------------------------------------------

func TestMe_CarriesTheBreakGlassStatusAndKeepsEverythingItHad(t *testing.T) {
	since := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	cases := []struct {
		name      string
		watch     BreakGlassWatch
		wantState string
		wantSince any
	}{
		{"no watcher", nil, "unknown", nil},
		{"a typed nil watcher", (*breakglass.Watcher)(nil), "unknown", nil},
		{"on", fakeWatch{breakglass.Status{State: breakglass.StateOn, Since: since}}, "on", "2026-12-01T09:30:00Z"},
		{"off", fakeWatch{breakglass.Status{State: breakglass.StateOff, Since: since}}, "off", "2026-12-01T09:30:00Z"},
		{"unknown", fakeWatch{breakglass.Status{State: breakglass.StateUnknown, Since: since}}, "unknown", "2026-12-01T09:30:00Z"},
		{"before the first probe", fakeWatch{breakglass.Status{}}, "unknown", nil},
		{"a state nobody defined is never shown as off", fakeWatch{breakglass.Status{State: "OFF"}}, "unknown", nil},
	}
	for _, c := range cases {
		r := newAlertRig(t, func(d *Deps) { d.BreakGlassWatch = c.watch })
		rec := r.uaSend("GET", "/v1/admin/me", "")
		got := alJSON(t, rec)
		if rec.Code != 200 {
			t.Fatalf("%s: %d", c.name, rec.Code)
		}
		bg, _ := got["break_glass"].(map[string]any)
		if bg["state"] != c.wantState || bg["since"] != c.wantSince || len(bg) != 2 {
			t.Errorf("%s: break_glass = %v, want state %s since %v and nothing else", c.name, bg, c.wantState, c.wantSince)
		}
		// additive: the members it always had are still there with the same values
		admin, _ := got["admin"].(map[string]any)
		if admin["id"] != adminLogin || admin["display_name"] != "Ada" || got["aal"] != "aal2" {
			t.Errorf("%s: the old members changed: %v", c.name, got)
		}
		if len(got) != 3 {
			t.Errorf("%s: /me has %d members, want admin, aal and break_glass", c.name, len(got))
		}
	}
}

func TestHealth_CarriesTheBreakGlassStatusWithTheProbeTimeAndKeepsEverythingItHad(t *testing.T) {
	since := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	last := since.Add(42 * time.Minute)
	r := newAlertRig(t, func(d *Deps) {
		d.BreakGlassWatch = fakeWatch{breakglass.Status{State: breakglass.StateOn, Since: since, LastProbe: last}}
	})
	rec := r.uaSend("GET", "/v1/admin/modules/health", "")
	got := alJSON(t, rec)
	if rec.Code != 200 {
		t.Fatalf("%d: %s", rec.Code, rec.Body.String())
	}
	bg, _ := got["break_glass"].(map[string]any)
	if bg["state"] != "on" || bg["since"] != "2026-12-01T09:30:00Z" || bg["last_probe"] != "2026-12-01T10:12:00Z" || len(bg) != 3 {
		t.Errorf("break_glass = %v", bg)
	}
	if _, ok := got["modules"].([]any); !ok {
		t.Errorf("`modules` is gone from the health answer: %v", got)
	}
	if _, ok := got["loops"]; !ok {
		t.Errorf("`loops` is gone from the health answer: %v", got)
	}
	// with no watcher: unknown, no times
	rec = newAlertRig(t, nil).uaSend("GET", "/v1/admin/modules/health", "")
	bg, _ = alJSON(t, rec)["break_glass"].(map[string]any)
	if bg["state"] != "unknown" || bg["since"] != nil || bg["last_probe"] != nil {
		t.Errorf("with no watcher: %v", bg)
	}
}
