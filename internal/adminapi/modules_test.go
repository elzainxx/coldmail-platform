package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/entitlements"
	"github.com/coldmail-platform/platform/internal/jobengine"
	"github.com/coldmail-platform/platform/internal/modops"
)

// No answer, row or log of the module operations may hold a module's text, an operator token or a secret-named member. assertClean is called on every body and every audit row below.
func assertClean(t *testing.T, what, body string) {
	t.Helper()
	for _, banned := range []string{modCanary, "CANARY", modToken, modSecret, "sk-live", "smtp_secret", "smtp_password", "credential_ciphertext", "smtp_username", "SECRETPATH", "OTHERPATH"} {
		if strings.Contains(body, banned) {
			t.Errorf("%s shows %q: %s", what, banned, body)
		}
	}
}

func (r *modRig) assertRowsClean() {
	r.t.Helper()
	b, _ := json.Marshal(r.sink.all())
	assertClean(r.t, "the audit rows", string(b))
}

// asJSON is how a value of an audit row reads once it is written (the rows hold the module's JSON as it is).
func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ---- health ---------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestModules_HealthShowsThreeModulesAndTheLoops(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	loops := fakeLoops{Loops{
		Leader: LeaderState{Held: true, Since: &now, Decided: true}, Engine: EngineState{Enabled: true, Running: true, LastTickAt: &now, Ticks: 9},
		EntitlementSync: SyncState{Unconverged: new(int), LastRunAt: &now},
	}}
	r := newModRig(t, modRigOpts{loops: loops})
	rec := r.req(http.MethodGet, "/v1/admin/modules/health", "")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	assertClean(t, "the health answer", rec.Body.String())
	var body struct {
		Modules []struct {
			Module     string `json:"module"`
			Configured bool   `json:"configured"`
			Healthz    struct{ OK bool }
			Readyz     struct {
				Ready  bool
				Checks map[string]bool
			}
			Admin map[string]any `json:"admin"`
			Error *string        `json:"error"`
		} `json:"modules"`
		Loops struct {
			Leader          struct{ Held bool }
			Engine          struct{ Running bool }
			EntitlementSync struct {
				Unconverged *int `json:"unconverged"`
			} `json:"entitlement_sync"`
		} `json:"loops"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Modules) != 3 || body.Modules[0].Module != "m1" || body.Modules[1].Module != "m2" || body.Modules[2].Module != "m3" {
		t.Fatalf("modules: %+v", body.Modules)
	}
	// module 1 is not configured in this rig (no address): honest
	if m := body.Modules[0]; m.Configured || m.Error == nil || *m.Error != "unconfigured" {
		t.Errorf("module 1: %+v", m)
	}
	for _, m := range body.Modules[1:] {
		if !m.Configured || !m.Healthz.OK || !m.Readyz.Ready || m.Admin == nil || m.Error != nil {
			t.Errorf("%s: %+v", m.Module, m)
		}
	}
	if !body.Loops.Leader.Held || !body.Loops.Engine.Running || body.Loops.EntitlementSync.Unconverged == nil || *body.Loops.EntitlementSync.Unconverged != 0 {
		t.Errorf("loops: %+v", body.Loops)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("no Cache-Control: no-store")
	}
}

func TestModules_HealthWithNothingConfiguredStillAnswers(t *testing.T) {
	r := newModRig(t, modRigOpts{noModules: true})
	rec := r.req(http.MethodGet, "/v1/admin/modules/health", "")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	body := decodeBody(t, rec)
	mods, _ := body["modules"].([]any)
	if len(mods) != 3 {
		t.Fatalf("modules: %v", body["modules"])
	}
	for _, m := range mods {
		row := m.(map[string]any)
		if row["configured"] != false || row["error"] != "unconfigured" {
			t.Errorf("a row of an unconfigured platform: %v", row)
		}
	}
	if v, present := body["loops"]; !present || v != nil {
		t.Errorf("loops is %v, want present and null when no LoopStatus is wired", v)
	}
}

func TestModules_ALoopSnapshotOverTheRealLoopTypes(t *testing.T) {
	t0 := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	ent := fakeEnt{h: entitlements.Health{Leader: true, LeaderSince: t0, LastExpiry: t0.Add(time.Minute), LastReconcile: t0.Add(2 * time.Minute), Unconverged: 3, ConfigFault: true, LastReconcileError: "unavailable"}}
	eng := fakeEngine{st: jobengine.Stats{Ticks: 5, Standby: 2, Steps: 7, Waits: 1, Panics: 1}, act: jobengine.Activity{Running: true, LastTickAt: t0.Add(3 * time.Minute)}}
	l := NewLoopStatus(LoopSources{Entitlements: ent, Engine: eng}).Loops(context.Background())
	if !l.Leader.Held || !l.Leader.Decided || l.Leader.Since == nil || !l.Leader.Since.Equal(t0) {
		t.Errorf("leader: %+v", l.Leader)
	}
	if !l.Engine.Enabled || !l.Engine.Running || l.Engine.Ticks != 5 || l.Engine.StandbyTicks != 2 || l.Engine.Steps != 7 || l.Engine.Waits != 1 || l.Engine.Panics != 1 || l.Engine.LastTickAt == nil || !l.Engine.LastTickAt.Equal(t0.Add(3*time.Minute)) {
		t.Errorf("engine: %+v", l.Engine)
	}
	s := l.EntitlementSync
	if s.Unconverged == nil || *s.Unconverged != 3 || s.LastRunAt == nil || !s.LastRunAt.Equal(t0.Add(2*time.Minute)) || !s.ConfigFault || s.LastError != "unavailable" {
		t.Errorf("entitlement sync: %+v", s)
	}
	// before the first pass: unconverged is unknown (null), nothing ran
	fresh := NewLoopStatus(LoopSources{Entitlements: fakeEnt{h: entitlements.Health{Unconverged: -1}}}).Loops(context.Background())
	if fresh.EntitlementSync.Unconverged != nil || fresh.EntitlementSync.LastRunAt != nil || fresh.Leader.Held || fresh.Leader.Decided || fresh.Engine.Enabled {
		t.Errorf("a fresh instance: %+v", fresh)
	}
	// a standby: decided and not held
	standby := NewLoopStatus(LoopSources{Entitlements: fakeEnt{h: entitlements.Health{Standby: true, Unconverged: -1}}}).Loops(context.Background())
	if standby.Leader.Held || !standby.Leader.Decided {
		t.Errorf("a standby: %+v", standby.Leader)
	}
	// a failure class that is not a plain word is not shown
	odd := NewLoopStatus(LoopSources{Entitlements: fakeEnt{h: entitlements.Health{LastExpiryError: "dial tcp 10.0.0.9:5432: password=hunter2", Unconverged: -1}}}).Loops(context.Background())
	if odd.EntitlementSync.LastError != "failed" {
		t.Errorf("a driver's text came out as %q", odd.EntitlementSync.LastError)
	}
	// typed nils do not become engines or services
	var nilEng *jobengine.Engine
	var nilSvc *entitlements.Service
	none := NewLoopStatus(LoopSources{Entitlements: nilSvc, Engine: nilEng}).Loops(context.Background())
	if none.Engine.Enabled || none.Leader.Held {
		t.Errorf("typed nils: %+v", none)
	}
}

type fakeEnt struct{ h entitlements.Health }

func (f fakeEnt) Health() entitlements.Health { return f.h }

type fakeEngine struct {
	st  jobengine.Stats
	act jobengine.Activity
}

func (f fakeEngine) Stats() jobengine.Stats       { return f.st }
func (f fakeEngine) Activity() jobengine.Activity { return f.act }

// ---- who is asked and what is unconfigured ---------------------------------------------------------------------------------------------------------------------------------------

func TestModules_OnlyModule2And3HaveOperatorRoutesAndAnUnconfiguredOneAnswers503(t *testing.T) {
	r := newModRig(t, modRigOpts{noM2: true})
	for _, c := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"GET", "/v1/admin/modules/m1/accounts", "", 404, "not_found"},
		{"GET", "/v1/admin/modules/m9/accounts", "", 404, "not_found"},
		{"GET", "/v1/admin/modules/m2/accounts", "", 503, "module_unconfigured"},
		{"GET", "/v1/admin/modules/m2/accounts/" + modAcctA, "", 503, "module_unconfigured"},
		{"POST", "/v1/admin/modules/m2/accounts/" + modAcctA + "/pause", `{"reason":"because"}`, 503, "module_unconfigured"},
		{"GET", "/v1/admin/modules/m2/pools", "", 503, "module_unconfigured"},
		{"POST", "/v1/admin/modules/m2/pools/" + modPoolA + "/enabled", `{"enabled":false,"reason":"because"}`, 503, "module_unconfigured"},
		{"GET", "/v1/admin/modules/m2/config", "", 503, "module_unconfigured"},
		{"PUT", "/v1/admin/modules/m2/config/daily_limit_default", `{"value":5,"reason":"because"}`, 503, "module_unconfigured"},
		{"GET", "/v1/admin/modules/m3/accounts", "", 200, ""}, // the control: the configured module answers
	} {
		rec := r.req(c.method, c.path, c.body)
		if rec.Code != c.status || (c.code != "" && code(t, rec) != c.code) {
			t.Errorf("%s %s: %d %s, want %d %s", c.method, c.path, rec.Code, rec.Body.String(), c.status, c.code)
		}
		if c.code == "module_unconfigured" {
			if d := errDetails(t, rec); d["module"] != "m2" {
				t.Errorf("%s %s: details %v, want the module named", c.method, c.path, d)
			}
		}
	}
	if r.sink.count() != 0 || r.m2.mutations() != 0 {
		t.Error("a refused request wrote a row or reached a module")
	}
	// with no module client wired at all, every one of them is 503, never a panic
	r2 := newModRig(t, modRigOpts{noModules: true})
	for _, p := range []string{"/v1/admin/modules/m3/accounts", "/v1/admin/modules/m3/config", "/v1/admin/modules/m2/pools"} {
		if rec := r2.req("GET", p, ""); rec.Code != 503 || code(t, rec) != "module_unconfigured" {
			t.Errorf("GET %s with no modules wired: %d %s", p, rec.Code, rec.Body)
		}
	}
}

// ---- account reads --------------------------------------------------------------------------------------------------------------------------------------------------------

func TestModules_AccountReads(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	rec := r.req("GET", "/v1/admin/modules/m2/accounts?quarantined=false&user_id="+modUserA+"&limit=1", "")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	assertClean(t, "the list", rec.Body.String())
	body := decodeBody(t, rec)
	items, _ := body["items"].([]any)
	if len(items) != 1 || body["next_cursor"] != "bmV4dA" {
		t.Fatalf("list: %v", body)
	}
	a := items[0].(map[string]any)
	if a["id"] != modAcctA || a["module"] != "m2" || a["pool_id"] != modPoolA || a["has_credential"] != true || a["host"] != "smtp.example.test" || a["from_address"] != "s@example.test" || a["paused"] != false {
		t.Errorf("the account: %v", a)
	}
	q := r.m2.queries[len(r.m2.queries)-1]
	for _, want := range []string{"quarantined=false", "user_id=" + modUserA, "limit=1"} {
		if !strings.Contains(q, want) {
			t.Errorf("the module saw %q, want %q", q, want)
		}
	}
	// the quarantine list is the list with ?quarantined=true: nobody is quarantined
	if rec := r.req("GET", "/v1/admin/modules/m3/accounts?quarantined=true", ""); rec.Code != 200 || len(decodeBody(t, rec)["items"].([]any)) != 0 {
		t.Errorf("the quarantine list: %d %s", rec.Code, rec.Body)
	}
	// one, its events
	if rec := r.req("GET", "/v1/admin/modules/m3/accounts/"+modAcctA, ""); rec.Code != 200 {
		t.Errorf("get: %d %s", rec.Code, rec.Body)
	} else {
		assertClean(t, "the account", rec.Body.String())
		if acc := decodeBody(t, rec)["account"].(map[string]any); acc["id"] != modAcctA || acc["module"] != "m3" {
			t.Errorf("get: %v", acc)
		}
	}
	rec = r.req("GET", "/v1/admin/modules/m3/accounts/"+modAcctA+"/events", "")
	if ev := decodeBody(t, rec)["items"].([]any); rec.Code != 200 || len(ev) != 1 || ev[0].(map[string]any)["action"] != "pause" || ev[0].(map[string]any)["reason"] != "ticket 1" {
		t.Errorf("events: %d %s", rec.Code, rec.Body)
	}
	// refusals
	for _, c := range []struct {
		path   string
		status int
		code   string
		field  string
	}{
		{"/v1/admin/modules/m3/accounts/" + modMissing, 404, "not_found", ""},
		{"/v1/admin/modules/m3/accounts/not-a-uuid", 404, "not_found", ""},
		{"/v1/admin/modules/m3/accounts/not-a-uuid/events", 404, "not_found", ""},
		{"/v1/admin/modules/m3/accounts?paused=maybe", 400, "validation_failed", "paused"},
		{"/v1/admin/modules/m3/accounts?quarantined=1", 400, "validation_failed", "quarantined"},
		{"/v1/admin/modules/m3/accounts?disabled=", 200, "", ""},
		{"/v1/admin/modules/m3/accounts?limit=0", 400, "validation_failed", "limit"},
		{"/v1/admin/modules/m3/accounts?limit=201", 400, "validation_failed", "limit"},
		{"/v1/admin/modules/m3/accounts?pool_id=" + modPoolA, 400, "validation_failed", "pool_id"},
		{"/v1/admin/modules/m2/accounts?user_id=nope", 400, "validation_failed", "user_id"},
		{"/v1/admin/modules/m2/accounts?cursor=a%20b", 400, "validation_failed", "cursor"},
	} {
		rec := r.req("GET", c.path, "")
		if rec.Code != c.status || (c.code != "" && code(t, rec) != c.code) {
			t.Errorf("GET %s: %d %s, want %d %s", c.path, rec.Code, rec.Body, c.status, c.code)
			continue
		}
		if c.field != "" {
			if d := errDetails(t, rec); d["field"] != c.field {
				t.Errorf("GET %s: details %v, want field %q", c.path, d, c.field)
			}
		}
	}
	if r.sink.count() != 0 {
		t.Errorf("a read wrote %d audit rows", r.sink.count())
	}
}

// ---- the lifecycle: audited first -------------------------------------------------------------------------------------------------------------------------------------------

func TestModules_AccountActionIsAuditedBeforeTheModuleIsCalledAndOnceAfter(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	rec := r.req("POST", "/v1/admin/modules/m2/accounts/"+modAcctA+"/pause", `{"reason":"  spam complaints, ticket 4411 "}`)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	assertClean(t, "the answer", rec.Body.String())
	body := decodeBody(t, rec)
	acc := body["account"].(map[string]any)
	if acc["paused"] != true || acc["pause_reason"] != "manual" || body["already"] != false {
		t.Errorf("the answer: %v", body)
	}
	// the order, from the module's side: when the POST reached it, the request row already existed
	if len(r.m2.rowsSeen) != 1 || r.m2.rowsSeen[0] != 1 {
		t.Fatalf("rows that existed when the module's POST arrived: %v, want [1] (the request row first)", r.m2.rowsSeen)
	}
	rows := r.sink.all()
	if len(rows) != 2 {
		t.Fatalf("%d rows, want 2", len(rows))
	}
	for i, want := range []string{"requested", "done"} {
		row := rows[i]
		if row.Action != "module.account.pause" || row.TargetType != "module" || row.TargetID != "m2/"+modAcctA || row.TargetUserID != modUserA || row.Reason != "spam complaints, ticket 4411" || row.Details["outcome"] != want {
			t.Errorf("row %d: %+v", i, row)
		}
		if row.Details["module"] != "m2" || row.Details["id"] != modAcctA || row.Details["verb"] != "pause" {
			t.Errorf("row %d details: %v", i, row.Details)
		}
	}
	if rows[1].Details["already"] != false || rows[1].Details["to"] == nil || rows[0].Details["from"] == nil {
		t.Errorf("the rows lack the flags: %v | %v", rows[0].Details, rows[1].Details)
	}
	r.assertRowsClean()
}

func TestModules_ARepeatIsASuccessWithAlready(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	r.req("POST", "/v1/admin/modules/m3/accounts/"+modAcctA+"/quarantine", `{"reason":"first one"}`)
	rec := r.req("POST", "/v1/admin/modules/m3/accounts/"+modAcctA+"/quarantine", `{"reason":"second one"}`)
	body := decodeBody(t, rec)
	if rec.Code != 200 || body["already"] != true || body["account"].(map[string]any)["quarantined"] != true {
		t.Fatalf("the repeat: %d %s", rec.Code, rec.Body)
	}
	rows := r.sink.all()
	if len(rows) != 4 || rows[3].Details["outcome"] != "done" || rows[3].Details["already"] != true {
		t.Errorf("rows after a repeat: %d, last %v", len(rows), rows[len(rows)-1].Details)
	}
}

func TestModules_AccountActionRefusalsWriteNothingAndCallNothing(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	for _, c := range []struct {
		name, path, body string
		status           int
		code             string
	}{
		{"no body", "/v1/admin/modules/m2/accounts/" + modAcctA + "/pause", "", 415, "unsupported_media_type"},
		{"an empty object", "/v1/admin/modules/m2/accounts/" + modAcctA + "/pause", `{}`, 400, "reason_required"},
		{"a short reason", "/v1/admin/modules/m2/accounts/" + modAcctA + "/pause", `{"reason":"ab"}`, 400, "reason_required"},
		{"a blank reason", "/v1/admin/modules/m2/accounts/" + modAcctA + "/pause", `{"reason":"      "}`, 400, "reason_required"},
		{"a long reason", "/v1/admin/modules/m2/accounts/" + modAcctA + "/pause", `{"reason":"` + strings.Repeat("x", 501) + `"}`, 400, "reason_required"},
		{"an unknown member", "/v1/admin/modules/m2/accounts/" + modAcctA + "/pause", `{"reason":"because","id":"x"}`, 400, "bad_request"},
		{"an unknown verb", "/v1/admin/modules/m2/accounts/" + modAcctA + "/delete", `{"reason":"because"}`, 404, "not_found"},
		{"a malformed id", "/v1/admin/modules/m2/accounts/x/pause", `{"reason":"because"}`, 404, "not_found"},
		{"an unknown account", "/v1/admin/modules/m2/accounts/" + modMissing + "/pause", `{"reason":"because"}`, 404, "not_found"},
		{"module 1", "/v1/admin/modules/m1/accounts/" + modAcctA + "/pause", `{"reason":"because"}`, 404, "not_found"},
	} {
		method := "POST"
		var rec = r.req(method, c.path, c.body)
		if c.name == "no body" { // a body-less POST is refused for its content type
			rec = r.req(method, c.path, "")
		}
		if rec.Code != c.status || code(t, rec) != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body, c.status, c.code)
		}
	}
	if r.sink.count() != 0 || r.m2.mutations() != 0 {
		t.Errorf("a refused move wrote %d rows and reached the module %d times", r.sink.count(), r.m2.mutations())
	}
	// the control: the same request with a good body is done
	if rec := r.req("POST", "/v1/admin/modules/m2/accounts/"+modAcctA+"/pause", `{"reason":"because"}`); rec.Code != 200 || r.m2.mutations() != 1 || r.sink.count() != 2 {
		t.Errorf("control: %d, %d calls, %d rows", rec.Code, r.m2.mutations(), r.sink.count())
	}
}

// TestModules_IfTheAuditCannotBeWrittenTheModuleIsNeverCalled is the property of the chunk: an audit failure means zero module calls, at the HTTP level, for every mutating route.
func TestModules_IfTheAuditCannotBeWrittenTheModuleIsNeverCalled(t *testing.T) {
	type call struct{ name, method, path, body string }
	calls := []call{
		{"an account move", "POST", "/v1/admin/modules/m2/accounts/" + modAcctA + "/disable", `{"reason":"because"}`},
		{"a pool switch", "POST", "/v1/admin/modules/m2/pools/" + modPoolA + "/enabled", `{"enabled":false,"reason":"because"}`},
		{"a dial", "PUT", "/v1/admin/modules/m3/config/daily_limit_default", `{"value":50,"reason":"because"}`},
	}
	for _, failure := range []struct {
		name   string
		status int
		code   string
		setup  func(s *memSink)
	}{
		{"the insert fails", 503, "audit_unavailable", func(s *memSink) { s.failAt = map[int]error{1: admin.ErrAuditUnavailable} }},
		{"the database is down", 503, "audit_unavailable", func(s *memSink) { s.failAt = map[int]error{1: errors.New("connection refused 10.0.0.9")} }},
		{"the admin was disabled", 403, "forbidden", func(s *memSink) { s.disabled = true }},
	} {
		for _, c := range calls {
			r := newModRig(t, modRigOpts{})
			failure.setup(r.sink)
			rec := r.req(c.method, c.path, c.body)
			if rec.Code != failure.status || code(t, rec) != failure.code {
				t.Errorf("%s, %s: %d %s, want %d %s", failure.name, c.name, rec.Code, rec.Body, failure.status, failure.code)
			}
			if n := r.m2.mutations() + r.m3.mutations(); n != 0 {
				t.Errorf("%s, %s: %d mutating calls reached a module although no audit row was written", failure.name, c.name, n)
			}
			assertClean(t, failure.name+", "+c.name, rec.Body.String())
			if strings.Contains(rec.Body.String(), "10.0.0.9") {
				t.Errorf("the database's text reached the answer: %s", rec.Body)
			}
		}
	}
	// the control: with the sink working every one of them reaches its module
	for _, c := range calls {
		r := newModRig(t, modRigOpts{})
		if rec := r.req(c.method, c.path, c.body); rec.Code != 200 || r.m2.mutations()+r.m3.mutations() < 1 {
			t.Errorf("control, %s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
}

// TestModules_AModuleFailureIsOneClosedWordAndBothRowsAreWritten: the module answers 500 (with its text), the admin gets 502 module_failed naming the module and a word; the rows are requested then
// failed with the same word; the module's text is in neither.
func TestModules_AModuleFailureIsOneClosedWordAndBothRowsAreWritten(t *testing.T) {
	for _, c := range []struct {
		status int
		reason string
		http   int
	}{{500, "failed", 502}, {503, "unavailable", 502}, {401, "unauthorized", 502}} {
		r := newModRig(t, modRigOpts{})
		r.m2.setStatus("POST /v1/admin/accounts/{id}/{verb}", c.status)
		rec := r.req("POST", "/v1/admin/modules/m2/accounts/"+modAcctA+"/pause", `{"reason":"because"}`)
		if rec.Code != c.http || code(t, rec) != "module_failed" {
			t.Fatalf("module answered %d: %d %s", c.status, rec.Code, rec.Body)
		}
		if d := errDetails(t, rec); d["module"] != "m2" || d["reason"] != c.reason {
			t.Errorf("details %v, want module m2 and reason %q", d, c.reason)
		}
		assertClean(t, "the answer", rec.Body.String())
		rows := r.sink.all()
		if len(rows) != 2 || rows[0].Details["outcome"] != "requested" || rows[1].Details["outcome"] != "failed" || rows[1].Details["module_reason"] != c.reason {
			t.Errorf("rows after a %d: %+v", c.status, rows)
		}
		r.assertRowsClean()
	}
}

func TestModules_IfTheOutcomeRowCannotBeWrittenTheAnswerIsStillGiven(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	r.sink.failAt = map[int]error{2: errors.New("boom")}
	rec := r.req("POST", "/v1/admin/modules/m3/accounts/"+modAcctA+"/disable", `{"reason":"because"}`)
	if rec.Code != 200 || decodeBody(t, rec)["account"].(map[string]any)["disabled"] != true {
		t.Fatalf("%d %s: the call happened and its answer must be given", rec.Code, rec.Body)
	}
	if rows := r.sink.all(); len(rows) != 1 || rows[0].Details["outcome"] != "requested" {
		t.Errorf("rows: %+v", rows)
	}
}

// ---- pools ----------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestModules_Pools(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	rec := r.req("GET", "/v1/admin/modules/m2/pools", "")
	items, _ := decodeBody(t, rec)["items"].([]any)
	if rec.Code != 200 || len(items) != 1 || items[0].(map[string]any)["enabled"] != true || items[0].(map[string]any)["id"] != modPoolA {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	rec = r.req("POST", "/v1/admin/modules/m2/pools/"+modPoolA+"/enabled", `{"enabled":false,"reason":"fallback chain is broken"}`)
	if rec.Code != 200 || decodeBody(t, rec)["pool"].(map[string]any)["enabled"] != false {
		t.Fatalf("switch: %d %s", rec.Code, rec.Body)
	}
	if len(r.m2.rowsSeen) != 1 || r.m2.rowsSeen[0] != 1 {
		t.Errorf("rows when the module's PATCH arrived: %v, want [1]", r.m2.rowsSeen)
	}
	rows := r.sink.all()
	if len(rows) != 2 || rows[0].Action != "module.pool.update" || rows[0].TargetID != "m2/"+modPoolA || rows[0].Details["old"] != true || rows[0].Details["new"] != false ||
		rows[0].Details["verb"] != "enabled" || rows[1].Details["outcome"] != "done" || rows[1].Details["verified"] != true || rows[0].TargetUserID != "" {
		t.Errorf("rows: %+v", rows)
	}
	r2 := newModRig(t, modRigOpts{})
	for _, c := range []struct {
		name, path, body string
		status           int
		code             string
	}{
		{"a body with no enabled", "/v1/admin/modules/m2/pools/" + modPoolA + "/enabled", `{"reason":"because"}`, 400, "validation_failed"},
		{"a null enabled", "/v1/admin/modules/m2/pools/" + modPoolA + "/enabled", `{"enabled":null,"reason":"because"}`, 400, "validation_failed"},
		{"a string enabled", "/v1/admin/modules/m2/pools/" + modPoolA + "/enabled", `{"enabled":"false","reason":"because"}`, 400, "bad_request"},
		{"no reason", "/v1/admin/modules/m2/pools/" + modPoolA + "/enabled", `{"enabled":false}`, 400, "reason_required"},
		{"an unknown pool", "/v1/admin/modules/m2/pools/" + modMissing + "/enabled", `{"enabled":false,"reason":"because"}`, 404, "not_found"},
		{"a malformed id", "/v1/admin/modules/m2/pools/x/enabled", `{"enabled":false,"reason":"because"}`, 404, "not_found"},
		{"a field the console may not change", "/v1/admin/modules/m2/pools/" + modPoolA + "/enabled", `{"enabled":false,"reason":"because","name":"x"}`, 400, "bad_request"},
	} {
		if rec := r2.req("POST", c.path, c.body); rec.Code != c.status || code(t, rec) != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body, c.status, c.code)
		}
	}
	if r2.sink.count() != 0 || r2.m2.mutations() != 0 {
		t.Errorf("a refused switch wrote %d rows and called the module %d times", r2.sink.count(), r2.m2.mutations())
	}
	// module 3 has no pools: there is no such route
	if rec := r.req("GET", "/v1/admin/modules/m3/pools", ""); rec.Code != 404 {
		t.Errorf("module 3 pools: %d, want 404", rec.Code)
	}
	if rec := r.req("POST", "/v1/admin/modules/m3/pools/"+modPoolA+"/enabled", `{"enabled":false,"reason":"because"}`); rec.Code != 404 && rec.Code != 405 {
		t.Errorf("module 3 pool switch: %d, want 404", rec.Code)
	}
}

// ---- config -----------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestModules_ConfigListHidesWhatItsNameSaysIsACredential(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	rec := r.req("GET", "/v1/admin/modules/m3/config", "")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	assertClean(t, "the dial list", rec.Body.String())
	by := map[string]map[string]any{}
	body := decodeBody(t, rec)
	for _, it := range body["items"].([]any) {
		m := it.(map[string]any)
		by[m["key"].(string)] = m
	}
	if len(by) != 5 || body["next_cursor"] != "" {
		t.Fatalf("items: %v, next_cursor %v", by, body["next_cursor"])
	}
	if e := by["alert_webhook_url"]; e["value"] != "[set]" || e["default_value"] != "[unset]" || e["hidden"] != true {
		t.Errorf("a url dial: %v", e)
	}
	if e := by["daily_limit_default"]; e["value"] != float64(100) || e["hidden"] != false || e["value_type"] != "integer" || e["description"] != "A dial." {
		t.Errorf("an ordinary dial: %v", e)
	}
	if e := by["dispatch_mode"]; e["value"] != "serving" {
		t.Errorf("a string dial: %v", e)
	}
}

func TestModules_ConfigPutIsAuditedWithOldAndNewAndVerified(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	rec := r.req("PUT", "/v1/admin/modules/m2/config/daily_limit_default", `{"value":250,"reason":"raise the ceiling for the launch"}`)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	cfg := decodeBody(t, rec)["config"].(map[string]any)
	if cfg["key"] != "daily_limit_default" || cfg["value"] != float64(250) || cfg["hidden"] != false {
		t.Errorf("the answer: %v", cfg)
	}
	if r.m2.cfg["daily_limit_default"] == nil || string(r.m2.cfg["daily_limit_default"]) != "250" {
		t.Errorf("the module holds %s", r.m2.cfg["daily_limit_default"])
	}
	if len(r.m2.rowsSeen) != 1 || r.m2.rowsSeen[0] != 1 {
		t.Errorf("rows when the module's PUT arrived: %v, want [1]", r.m2.rowsSeen)
	}
	rows := r.sink.all()
	if len(rows) != 2 || rows[0].Action != "module.config.update" || rows[0].TargetID != "m2/daily_limit_default" || rows[0].TargetUserID != "" || rows[0].Reason != "raise the ceiling for the launch" {
		t.Fatalf("rows: %+v", rows)
	}
	if asJSON(rows[0].Details["old"]) != "100" || asJSON(rows[0].Details["new"]) != "250" || rows[0].Details["key"] != "daily_limit_default" || rows[0].Details["module"] != "m2" || rows[1].Details["verified"] != true {
		t.Errorf("details: %v | %v", rows[0].Details, rows[1].Details)
	}
}

// TestModules_AConfigWriteOfACredentialNamedDialNeverPutsItsValueInAnyRowOrAnswer: the webhook address carries its token in its path.
func TestModules_AConfigWriteOfACredentialNamedDialNeverPutsItsValueInAnyRowOrAnswer(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	rec := r.req("PUT", "/v1/admin/modules/m3/config/alert_webhook_url", `{"value":"`+modOtherURL+`","reason":"point alerts at the new channel"}`)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	assertClean(t, "the answer", rec.Body.String())
	r.assertRowsClean()
	rows := r.sink.all()
	if len(rows) != 2 || rows[0].Details["old"] != "[set]" || rows[0].Details["new"] != "[set]" {
		t.Errorf("rows: %+v", rows)
	}
	if string(r.m3.cfg["alert_webhook_url"]) != `"`+modOtherURL+`"` {
		t.Errorf("the module does not hold the new address: %s", r.m3.cfg["alert_webhook_url"])
	}
	// clearing it is shown as unset
	r2 := newModRig(t, modRigOpts{})
	if rec := r2.req("PUT", "/v1/admin/modules/m3/config/alert_webhook_url", `{"value":"","reason":"alerts off for the maintenance"}`); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rows := r2.sink.all(); rows[0].Details["new"] != "[unset]" || rows[0].Details["old"] != "[set]" {
		t.Errorf("clearing: %v", rows[0].Details)
	}
	// the control: an ordinary dial shows its values in the rows
	r3 := newModRig(t, modRigOpts{})
	r3.req("PUT", "/v1/admin/modules/m3/config/dispatch_mode", `{"value":"stopped","reason":"incident 77"}`)
	if rows := r3.sink.all(); asJSON(rows[0].Details["old"]) != `"serving"` || asJSON(rows[0].Details["new"]) != `"stopped"` {
		t.Errorf("an ordinary dial: %v", rows[0].Details)
	}
}

func TestModules_ConfigPutRefusals(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	// the ordering rule of the module: field=<key>, why=ordering, and both rows written with the closed word
	rec := r.req("PUT", "/v1/admin/modules/m3/config/send_delay_min_sec", `{"value":60,"reason":"slow it down"}`)
	if rec.Code != 400 || code(t, rec) != "validation_failed" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if d := errDetails(t, rec); d["field"] != "send_delay_min_sec" || d["why"] != "ordering" {
		t.Errorf("details %v, want field=send_delay_min_sec why=ordering", d)
	}
	assertClean(t, "the refusal", rec.Body.String())
	rows := r.sink.all()
	if len(rows) != 2 || rows[1].Details["outcome"] != "failed" || rows[1].Details["module_reason"] != "invalid" {
		t.Errorf("rows after a refusal by the module: %+v", rows)
	}
	for _, c := range []struct {
		name, path, body string
		status           int
		code             string
	}{
		{"no value", "/v1/admin/modules/m3/config/daily_limit_default", `{"reason":"because"}`, 400, "validation_failed"},
		{"no reason", "/v1/admin/modules/m3/config/daily_limit_default", `{"value":5}`, 400, "reason_required"},
		{"an unknown dial", "/v1/admin/modules/m3/config/no_such_dial", `{"value":5,"reason":"because"}`, 404, "not_found"},
		{"a key that is no name", "/v1/admin/modules/m3/config/Not-A-Key", `{"value":5,"reason":"because"}`, 404, "not_found"},
		{"an unknown member", "/v1/admin/modules/m3/config/daily_limit_default", `{"value":5,"reason":"because","default_value":1}`, 400, "bad_request"},
		{"module 1, which has an operator API of its own and no key here", "/v1/admin/modules/m1/config/daily_limit_default", `{"value":5,"reason":"because"}`, 503, "module_unconfigured"},
	} {
		r2 := newModRig(t, modRigOpts{})
		if rec := r2.req("PUT", c.path, c.body); rec.Code != c.status || code(t, rec) != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body, c.status, c.code)
		}
		if r2.sink.count() != 0 || r2.m3.mutations() != 0 {
			t.Errorf("%s: wrote %d rows and called the module %d times", c.name, r2.sink.count(), r2.m3.mutations())
		}
	}
}

// TestModules_AWriteTheReadBackDoesNotShowIsAModuleFailureAndTheRowSaysSo: decision 15.
func TestModules_AWriteTheReadBackDoesNotShowIsAModuleFailureAndTheRowSaysSo(t *testing.T) {
	r := newModRig(t, modRigOpts{})
	r.m2.dropPut = true
	rec := r.req("PUT", "/v1/admin/modules/m2/config/daily_limit_default", `{"value":250,"reason":"because"}`)
	if rec.Code != 502 || code(t, rec) != "module_failed" || errDetails(t, rec)["reason"] != "failed" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rows := r.sink.all()
	if len(rows) != 2 || rows[1].Details["outcome"] != "failed" || rows[1].Details["verified"] != false || rows[1].Details["acknowledged"] != true {
		t.Errorf("rows: %+v", rows)
	}
	r.assertRowsClean()
}

// ---- stuck jobs ----------------------------------------------------------------------------------------------------------------------------------------------------------

func TestModules_StuckJobs(t *testing.T) {
	since := time.Date(2030, 1, 1, 10, 0, 0, 0, time.UTC)
	flagged := since.Add(30 * time.Minute)
	r := newModRig(t, modRigOpts{stuckAfter: 45 * time.Minute})
	r.store.stuck = []admin.StuckJob{
		{ID: "j1", UserID: modUserA, UserEmail: "owner@example.test", Module: "m2", Status: "running", Since: since, LastProgressAt: &since, IdleMinutes: 130, IdlePolls: 4, EngineFlaggedAt: &flagged},
		{ID: "j2", UserID: modUserA, UserEmail: "owner@example.test", Module: "m1", Status: "cancelling", Since: since.Add(time.Hour), IdleMinutes: 70},
	}
	r.store.stuckNext = "next-page"
	rec := r.req("GET", "/v1/admin/ops/stuck-jobs?limit=2&cursor=abc", "")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if r.store.stuckAfter != 45*time.Minute || r.store.stuckLimit != 2 || r.store.stuckCur != "abc" || r.store.stuckAdmin != adminLogin {
		t.Errorf("the store was asked after=%v limit=%d cursor=%q admin=%q", r.store.stuckAfter, r.store.stuckLimit, r.store.stuckCur, r.store.stuckAdmin)
	}
	body := decodeBody(t, rec)
	items := body["items"].([]any)
	if len(items) != 2 || body["next_cursor"] != "next-page" || body["threshold_minutes"] != float64(45) {
		t.Fatalf("body: %v", body)
	}
	j := items[0].(map[string]any)
	if j["id"] != "j1" || j["module"] != "m2" || j["status"] != "running" || j["idle_minutes"] != float64(130) || j["idle_polls"] != float64(4) || j["engine_flagged_at"] == nil || j["last_progress_at"] == nil {
		t.Errorf("job 1: %v", j)
	}
	if u := j["user"].(map[string]any); u["id"] != modUserA || u["email"] != "owner@example.test" {
		t.Errorf("the owner: %v", u)
	}
	if j2 := items[1].(map[string]any); j2["engine_flagged_at"] != nil || j2["last_progress_at"] != nil {
		t.Errorf("job 2 never made progress and was never flagged: %v", j2)
	}
	for _, banned := range []string{"template", "subject", "body", "recipient", "merge"} {
		if strings.Contains(strings.ToLower(rec.Body.String()), banned) {
			t.Errorf("the stuck-job list shows %q, which is content", banned)
		}
	}
	// the default threshold is 30 minutes
	r2 := newModRig(t, modRigOpts{})
	r2.req("GET", "/v1/admin/ops/stuck-jobs", "")
	if r2.store.stuckAfter != DefaultStuckAfter || DefaultStuckAfter != 30*time.Minute || r2.store.stuckLimit != 50 {
		t.Errorf("defaults: after=%v limit=%d", r2.store.stuckAfter, r2.store.stuckLimit)
	}
	if rec := r2.req("GET", "/v1/admin/ops/stuck-jobs", ""); decodeBody(t, rec)["items"] == nil {
		t.Error("an empty list must be [] and not null")
	}
	// refusals
	if rec := r2.req("GET", "/v1/admin/ops/stuck-jobs?limit=0", ""); rec.Code != 400 {
		t.Errorf("limit 0: %d", rec.Code)
	}
	r2.store.stuckErr = admin.ErrNotAdmin
	if rec := r2.req("GET", "/v1/admin/ops/stuck-jobs", ""); rec.Code != 403 {
		t.Errorf("a disabled admin: %d", rec.Code)
	}
	r2.store.stuckErr = admin.Invalid("cursor", "malformed")
	if rec := r2.req("GET", "/v1/admin/ops/stuck-jobs?cursor=zzz", ""); rec.Code != 400 || errDetails(t, rec)["field"] != "cursor" {
		t.Errorf("a bad cursor: %d %s", rec.Code, rec.Body)
	}
}

// ---- the error mapper -------------------------------------------------------------------------------------------------------------------------------------------------------

func TestModules_TheMapperIsTheOnePlaceAModuleFailureBecomesAnAnswer(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{&modops.Error{Module: "m2", Reason: modops.ReasonUnconfigured}, "module_unconfigured"},
		{&modops.Error{Module: "m2", Reason: modops.ReasonNotFound}, "not_found"},
		{&modops.Error{Module: "m2", Reason: modops.ReasonConflict}, "conflict"},
		{&modops.Error{Module: "m2", Reason: modops.ReasonInvalid, Fields: []modops.FieldIssue{{Field: "value", Why: "ordering"}}}, "validation_failed"},
		{&modops.Error{Module: "m2", Reason: modops.ReasonInvalid}, "validation_failed"},
		{&modops.Error{Module: "m3", Reason: modops.ReasonUnauthorized}, "module_failed"},
		{&modops.Error{Module: "m3", Reason: modops.ReasonUnavailable}, "module_failed"},
		{&modops.Error{Module: "m3", Reason: modops.ReasonTimeout}, "module_failed"},
		{&modops.Error{Module: "m3", Reason: modops.ReasonFailed, Unverified: true}, "module_failed"},
		{fmt.Errorf("wrapped: %w", &modops.Error{Module: "m3", Reason: modops.ReasonTimeout}), "module_failed"},
	} {
		if got := classify(c.err).Code; got != c.code {
			t.Errorf("classify(%v) = %q, want %q", c.err, got, c.code)
		}
	}
	// every reason of the closed set is mapped to a code the API answers
	for _, reason := range modops.Reasons() {
		m := classify(&modops.Error{Module: "m2", Reason: reason})
		if _, ok := codeStatus[m.Code]; !ok || m.Code == codeInternal {
			t.Errorf("reason %q maps to %q", reason, m.Code)
		}
	}
	if m := classify(&modops.Error{Module: "m2", Reason: modops.ReasonFailed}); m.Code != codeModuleFailed || fmt.Sprint(m.Details) != "[module m2 reason failed]" {
		t.Errorf("module_failed details: %v", m.Details)
	}
}
