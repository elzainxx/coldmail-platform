package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/switches"
)

// THE PANIC SWITCH AND KILL SWITCH ROUTES (Phase 8 B1; switches.go): the shapes, the reason, the name in the path, the mapping of every refusal, the cache dropped and the owner told only after a change that
// was made. The rules, the one transaction with the audit row and the refusal of a repeat are the store's (the harness proves them against a real database).

type swFake struct {
	mu      sync.Mutex
	calls   []string
	adminID string
	name    string
	engaged bool
	reason  string
	err     error // what SetSwitch answers
	readErr error
	at      time.Time
	state   switches.State
}

func newSwFake() *swFake {
	f := &swFake{at: time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)}
	for _, n := range switches.Names() {
		f.state.Switches = append(f.state.Switches, switches.Switch{Name: n, ChangedAt: time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)})
	}
	return f
}

func (f *swFake) SetSwitch(_ context.Context, adminID, name string, engaged bool, reason string) (admin.SwitchChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "set")
	f.adminID, f.name, f.engaged, f.reason = adminID, name, engaged, reason
	if f.err != nil {
		return admin.SwitchChange{}, f.err
	}
	why, err := admin.CleanReason(reason)
	if err != nil {
		return admin.SwitchChange{}, err
	}
	return admin.SwitchChange{Name: name, Engaged: engaged, Reason: why, ChangedBy: adminID, ChangedByName: "Ada", ChangedAt: f.at}, nil
}

func (f *swFake) Switches(context.Context, string) (switches.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "read")
	if f.readErr != nil {
		return switches.State{}, f.readErr
	}
	return f.state, nil
}

func (f *swFake) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

type swCache struct{ n int }

func (c *swCache) Invalidate() { c.n++ }

// swSender is the alert engine as the routes see it: it records what it was handed.
type swSender struct{ rec *alerts.Recorder }

func (s swSender) Notify(ctx context.Context, a alerts.Alert) { s.rec.Notify(ctx, a) }
func (s swSender) Submit(ctx context.Context, a alerts.Alert) alerts.Outcome {
	s.rec.Notify(ctx, a)
	return alerts.OutcomeQueued
}
func (s swSender) Delivery() string { return alerts.DeliveryLogOnly }

type swDial struct {
	mu    sync.Mutex
	obs   switches.Observation
	err   error
	reads int
}

func (d *swDial) Read(context.Context) (switches.Observation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reads++
	return d.obs, d.err
}
func (d *swDial) Set(context.Context, string, switches.Actor, string) error { return nil }
func (d *swDial) Clear(context.Context, switches.Actor, string) error       { return nil }

type swRig struct {
	*amRig
	fake  *swFake
	cache *swCache
	rec   *alerts.Recorder
	dials [3]*swDial
}

func newSwRig(t *testing.T, mutate ...func(*Deps)) *swRig {
	t.Helper()
	f, c, rec := newSwFake(), &swCache{}, alerts.NewRecorder()
	var dials [3]*swDial
	for i := range dials {
		dials[i] = &swDial{obs: switches.Observation{Value: "serving", Source: switches.SourceNone}}
	}
	rig := newAmRig(t, append([]func(*Deps){func(d *Deps) {
		d.SwitchAdmin, d.SwitchCache, d.Alerts = f, c, swSender{rec: rec}
		d.SwitchDials = switches.Dials{M1: dials[0], M2: dials[1], M3: dials[2]}
	}}, mutate...)...)
	return &swRig{amRig: rig, fake: f, cache: c, rec: rec, dials: dials}
}

func decode(t *testing.T, rec interface{ Bytes() []byte }) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Bytes(), &m); err != nil {
		t.Fatalf("not JSON: %v: %s", err, rec.Bytes())
	}
	return m
}

func TestSwitches_TheRoutesAreInTheRouteTableAndNothingElseIs(t *testing.T) {
	want := []string{"GET /v1/admin/switches", "POST /v1/admin/switches/{name}/engage", "POST /v1/admin/switches/{name}/release"}
	have := map[string]bool{}
	for _, r := range Routes() {
		have[r] = true
	}
	for _, w := range want {
		if !have[w] {
			t.Errorf("%s is not in the route table", w)
		}
	}
	for r := range have {
		if strings.Contains(r, "/switches") && !contains(want, r) {
			t.Errorf("a route nobody specified is mounted: %s", r)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestSwitches_GetListsTheFourInOrderAndTheThreeModulesAndReadsOnlyTheModulesSomethingConcerns(t *testing.T) {
	r := newSwRig(t)
	rec := r.send(http.MethodGet, "/v1/admin/switches", "")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	body := decode(t, rec.Body)
	list := body["switches"].([]any)
	if len(list) != 4 {
		t.Fatalf("%d switches, want 4: %v", len(list), list)
	}
	for i, n := range switches.Names() {
		sw := list[i].(map[string]any)
		if sw["name"] != n || sw["engaged"] != false || sw["reason"] != nil || sw["changed_by_name"] != nil || sw["changed_at"] != "2026-11-29T08:00:00Z" || len(sw) != 5 {
			t.Errorf("switch %d = %v, want %s, off, reason and name null, and exactly five members", i, sw, n)
		}
	}
	mods := body["modules"].([]any)
	if len(mods) != 3 {
		t.Fatalf("%d modules", len(mods))
	}
	for i, m := range switches.Modules() {
		v := mods[i].(map[string]any)
		if v["module"] != m || v["halted"] != false || v["configured"] != true || v["desired"] != nil || v["observed"] != nil || v["converged"] != true || v["since"] != nil || len(v) != 7 {
			t.Errorf("module %s = %v, want nothing asked of it", m, v)
		}
		if r.dials[i].reads != 0 {
			t.Errorf("module %s was read with no switch engaged: a normal platform asks its modules nothing", m)
		}
	}
	if got := r.fake.callList(); len(got) != 1 || got[0] != "read" || r.fake.adminID != "" {
		t.Errorf("calls %v", got)
	}

	// the panic engaged; module 2 has taken it, module 3 has not, module 1 cannot be read
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i := range r.fake.state.Switches {
		if r.fake.state.Switches[i].Name == switches.Panic {
			r.fake.state.Switches[i] = switches.Switch{Name: switches.Panic, Engaged: true, Reason: "module two is wrong", ChangedBy: amTarget, ChangedByName: "Ada", ChangedAt: at}
		}
	}
	r.dials[0].err = errors.New("down")
	r.dials[1].obs.Value = "accept_and_defer"
	body = decode(t, r.send(http.MethodGet, "/v1/admin/switches", "").Body)
	sw := body["switches"].([]any)[0].(map[string]any)
	if sw["engaged"] != true || sw["reason"] != "module two is wrong" || sw["changed_by_name"] != "Ada" || sw["changed_at"] != "2026-12-01T10:00:00Z" {
		t.Errorf("the panic = %v", sw)
	}
	mods = body["modules"].([]any)
	m1, m2, m3 := mods[0].(map[string]any), mods[1].(map[string]any), mods[2].(map[string]any)
	if m1["halted"] != true || m1["observed"] != nil || m1["converged"] != false || m1["desired"] != "accept_and_defer" {
		t.Errorf("module 1 (cannot be read): %v", m1)
	}
	if m2["observed"] != "accept_and_defer" || m2["converged"] != true || m2["since"] != "2026-12-01T10:00:00Z" {
		t.Errorf("module 2 (took it): %v", m2)
	}
	if m3["observed"] != "serving" || m3["converged"] != false {
		t.Errorf("module 3 (has not taken it): %v", m3)
	}
}

func TestSwitches_GetAnswersTheStoresRefusalsAndNeverTheirText(t *testing.T) {
	r := newSwRig(t)
	r.fake.readErr = admin.ErrNoSession
	if rec := r.send(http.MethodGet, "/v1/admin/switches", ""); rec.Code != 403 || !strings.Contains(rec.Body.String(), "mfa_required") {
		t.Errorf("a session that is not live: %d %s", rec.Code, rec.Body)
	}
	r.fake.readErr = errors.New("password authentication failed for user platform_app host=10.0.0.5")
	rec := r.send(http.MethodGet, "/v1/admin/switches", "")
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "10.0.0.5") || strings.Contains(rec.Body.String(), "password") {
		t.Errorf("an unknown failure: %d %s", rec.Code, rec.Body)
	}
}

func TestSwitches_EngageAndReleaseTakeTheNameFromThePathTheAdministratorFromTheTokenAndTellTheOwnerAfterTheChange(t *testing.T) {
	r := newSwRig(t)
	rec := r.send(http.MethodPost, "/v1/admin/switches/panic/engage", `{"reason":"module two is sending a wrong template"}`)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	sw := decode(t, rec.Body)["switch"].(map[string]any)
	if sw["name"] != "panic" || sw["engaged"] != true || sw["reason"] != "module two is sending a wrong template" || sw["changed_by_name"] != "Ada" || sw["changed_at"] != "2026-12-01T10:00:00Z" {
		t.Errorf("switch = %v", sw)
	}
	if r.fake.adminID != adminLogin || r.fake.name != "panic" || !r.fake.engaged {
		t.Errorf("the store was called for %q %q %v: the administrator is the token's and the name the path's", r.fake.adminID, r.fake.name, r.fake.engaged)
	}
	if r.cache.n != 1 {
		t.Errorf("the cached reading was dropped %d times, want once", r.cache.n)
	}
	got := r.rec.ByKind(alerts.KindPanicSwitch)
	if len(got) != 1 || got[0].Severity != alerts.Critical || got[0].Key != "panic_switch:panic:engage:"+itoa(r.fake.at.UnixNano()) || got[0].Detail["switch"] != "panic" || got[0].Detail["engaged"] != true || got[0].Detail["changed_by_id"] != adminLogin {
		t.Fatalf("alerts: %+v", got)
	}
	if strings.Contains(got[0].Summary, "wrong template") || len(got[0].Detail) != 3 {
		t.Errorf("the reason reached the alert: %+v", got[0])
	}

	// a kill switch is a warning; a release is its own alert with its own key
	r.fake.at = r.fake.at.Add(time.Minute)
	if rec := r.send(http.MethodPost, "/v1/admin/switches/kill_m3/engage", `{"reason":"module three is slow"}`); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	r.fake.at = r.fake.at.Add(time.Minute)
	if rec := r.send(http.MethodPost, "/v1/admin/switches/kill_m3/release", `{"reason":"module three is fine"}`); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got = r.rec.ByKind(alerts.KindPanicSwitch)
	if len(got) != 3 || got[1].Severity != alerts.Warning || got[2].Severity != alerts.Warning || got[1].Key == got[2].Key || !strings.Contains(got[2].Key, ":release:") || got[2].Detail["engaged"] != false {
		t.Errorf("alerts: %+v", got)
	}
	if r.cache.n != 3 {
		t.Errorf("cache dropped %d times for three changes", r.cache.n)
	}
}

func TestSwitches_ARefusedChangeIsNeitherAnAlertNorAnInvalidation(t *testing.T) {
	r := newSwRig(t)
	for name, c := range map[string]struct {
		err    error
		status int
		code   string
		reason string
	}{
		"a repeat":            {&admin.ConflictError{Reason: "already_engaged"}, 409, "conflict", "already_engaged"},
		"a release of an off": {&admin.ConflictError{Reason: "not_engaged"}, 409, "conflict", "not_engaged"},
		"no audit row":        {admin.ErrAuditUnavailable, 503, "audit_unavailable", ""},
		"not an admin":        {admin.ErrNotAdmin, 403, "forbidden", ""},
		"no live session":     {admin.ErrNoSession, 403, "mfa_required", ""},
		"a bad reason":        {admin.ErrReasonRequired, 400, "reason_required", ""},
		"no such switch":      {admin.ErrNotFound, 404, "not_found", ""},
	} {
		r.fake.err = c.err
		rec := r.send(http.MethodPost, "/v1/admin/switches/panic/engage", `{"reason":"a reason that is long enough"}`)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), `"`+c.code+`"`) || (c.reason != "" && !strings.Contains(rec.Body.String(), `"`+c.reason+`"`)) {
			t.Errorf("%s: %d %s, want %d %s %s", name, rec.Code, rec.Body, c.status, c.code, c.reason)
		}
	}
	if r.rec.Len() != 0 || r.cache.n != 0 {
		t.Errorf("a change that was refused told the owner (%d alerts) or dropped the cache (%d)", r.rec.Len(), r.cache.n)
	}
	// THE CONTROL: the same request, accepted, does both
	r.fake.err = nil
	if rec := r.send(http.MethodPost, "/v1/admin/switches/panic/engage", `{"reason":"a reason that is long enough"}`); rec.Code != 200 || r.rec.Len() != 1 || r.cache.n != 1 {
		t.Errorf("control: %d, %d alerts, cache %d", rec.Code, r.rec.Len(), r.cache.n)
	}
}

func TestSwitches_AnUnknownNameIsA404BeforeTheBodyIsReadAndNeverReachesTheStore(t *testing.T) {
	r := newSwRig(t)
	for _, name := range []string{"panics", "kill_m4", "PANIC", "kill_m1%20", "all"} {
		for _, verb := range []string{"engage", "release"} {
			rec := r.send(http.MethodPost, "/v1/admin/switches/"+name+"/"+verb, `{"reason":"a reason that is long enough"}`)
			if rec.Code != 404 {
				t.Errorf("%s/%s: %d %s, want 404", name, verb, rec.Code, rec.Body)
			}
		}
	}
	// not even a body that would be refused is looked at
	if rec := r.send(http.MethodPost, "/v1/admin/switches/panics/engage", `not json`); rec.Code != 404 {
		t.Errorf("a bad body to an unknown name: %d", rec.Code)
	}
	if len(r.fake.callList()) != 0 {
		t.Errorf("the store was called for an unknown switch: %v", r.fake.callList())
	}
}

func TestSwitches_BodiesAreStrictAndTheReasonIsRequired(t *testing.T) {
	r := newSwRig(t)
	for name, body := range map[string]string{
		"not json": `engage`, "an unknown member": `{"reason":"a reason that is long enough","admin":"x"}`, "two objects": `{"reason":"a reason that is long enough"}{}`, "a number": `{"reason":7}`,
	} {
		if rec := r.send(http.MethodPost, "/v1/admin/switches/panic/engage", body); rec.Code != 400 {
			t.Errorf("%s: %d %s, want 400", name, rec.Code, rec.Body)
		}
	}
	if rec := r.send(http.MethodPost, "/v1/admin/switches/panic/engage", `{"reason":"no"}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "reason_required") {
		t.Errorf("a two-letter reason: %d %s", rec.Code, rec.Body)
	}
	if rec := r.send(http.MethodPost, "/v1/admin/switches/panic/engage", ``); rec.Code != 415 && rec.Code != 400 {
		t.Errorf("no body: %d", rec.Code)
	}
	if r.rec.Len() != 0 || r.cache.n != 0 {
		t.Error("a refused body changed something")
	}
}

func TestSwitches_ARunWithNoAlertEngineStillChangesTheSwitch(t *testing.T) {
	r := newSwRig(t, func(d *Deps) { d.Alerts = nil })
	if rec := r.send(http.MethodPost, "/v1/admin/switches/kill_m2/engage", `{"reason":"a reason that is long enough"}`); rec.Code != 200 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if r.cache.n != 1 {
		t.Error("the cache was not dropped")
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// THE DOCUMENT THE HARNESS STAGES ARE WRITTEN AGAINST. tests/harness/jobscenario/testdata holds three answers of GET /v1/admin/switches (idle, halted, restoring); the scenario program's own tests (switches_test.go there,
// tag harness) judge its waits on them, and THIS test makes the real handler produce exactly them, member for member, so that what the stages believe the API says and what it says cannot drift apart. The first run of
// stage J9 on the runner went red after the release because the stage waited for `observed` to be `serving`, which the answer leaves null by design for a module nothing concerns.
func TestSwitches_TheAnswerIsExactlyTheDocumentsOfTheHarnessStages(t *testing.T) {
	golden := func(name string) any {
		b, err := os.ReadFile("../../tests/harness/jobscenario/testdata/" + name + ".json")
		if err != nil {
			t.Fatalf("cannot read the golden answer %s (a test that cannot run must fail): %v", name, err)
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatalf("the golden answer %s is not JSON: %v", name, err)
		}
		return v
	}
	setSw := func(f *swFake, sw switches.Switch) {
		for i := range f.state.Switches {
			if f.state.Switches[i].Name == sw.Name {
				f.state.Switches[i] = sw
			}
		}
	}
	prior := &switches.Prior{Value: "serving", Source: switches.SourceNone}
	for _, c := range []struct {
		name  string
		build func(r *swRig)
	}{
		{"switches-idle", func(r *swRig) {}},
		{"switches-halted", func(r *swRig) {
			setSw(r.fake, switches.Switch{Name: switches.Panic, Engaged: true, Reason: "module two is wrong", ChangedBy: amTarget, ChangedByName: "Ada", ChangedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)})
			for i := range r.dials {
				r.dials[i].obs = switches.Observation{Value: "accept_and_defer", Source: switches.SourceNone}
			}
		}},
		{"switches-restoring", func(r *swRig) {
			setSw(r.fake, switches.Switch{Name: switches.Panic, Reason: "all clear", ChangedBy: amTarget, ChangedByName: "Bo", ChangedAt: time.Date(2026, 12, 1, 10, 5, 0, 0, time.UTC)})
			for _, k := range []string{switches.KillM1, switches.KillM2} { // modules 1 and 2 hold the value they are to be put back to; module 3 holds none
				setSw(r.fake, switches.Switch{Name: k, ChangedAt: time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC), Prior: prior})
			}
			r.dials[0].obs = switches.Observation{Value: "accept_and_defer", Source: switches.SourceOverride} // not yet put back
			r.dials[1].obs = switches.Observation{Value: "serving", Source: switches.SourceNone}              // put back, and the platform has not forgotten the value yet
		}},
	} {
		r := newSwRig(t)
		c.build(r)
		rec := r.send(http.MethodGet, "/v1/admin/switches", "")
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
		var got any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !reflect.DeepEqual(got, golden(c.name)) {
			t.Errorf("%s: the answer of GET /v1/admin/switches is not the document the harness stages are written against (tests/harness/jobscenario/testdata/%s.json)\n  got  %s\n  want %v", c.name, c.name, strings.TrimSpace(rec.Body.String()), golden(c.name))
		}
	}
	// THE CONTROL: the comparison can fail: a module that says observed instead of null where nothing concerns it is not the idle document
	r := newSwRig(t)
	rec := r.send(http.MethodGet, "/v1/admin/switches", "")
	var idle map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &idle)
	idle["modules"].([]any)[0].(map[string]any)["observed"] = "serving"
	if reflect.DeepEqual(idle, golden("switches-idle")) {
		t.Error("control: a changed member compared equal to the golden answer")
	}
}
