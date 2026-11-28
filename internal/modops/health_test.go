package modops

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

func healthOf(t *testing.T, rows []ModuleHealth, module string) ModuleHealth {
	t.Helper()
	for _, r := range rows {
		if r.Module == module {
			return r
		}
	}
	t.Fatalf("no health row for %s in %+v", module, rows)
	return ModuleHealth{}
}

func newAdminOver(t *testing.T, m1, m2, m3 *fakeModule, opts modclient.Options, budget time.Duration, ttl time.Duration, now func() time.Time) *Admin {
	t.Helper()
	s := Settings{Options: opts, HealthBudget: budget, SummaryTTL: ttl, Now: now}
	if m1 != nil {
		s.M1URL = m1.srv.URL
	}
	if m2 != nil {
		s.M2URL, s.M2Token = m2.srv.URL, config.Secret(m2.token)
	}
	if m3 != nil {
		s.M3URL, s.M3Token = m3.srv.URL, config.Secret(m3.token)
	}
	a, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

// TestHealth_AllThreeModulesAndTheSummaryOfTheTwoThatHaveAnOperatorApi: module 1 has only the anonymous parts, modules 2 and 3 their summary too, reduced to counts and fixed words.
func TestHealth_AllThreeModulesAndTheSummaryOfTheTwoThatHaveAnOperatorApi(t *testing.T) {
	m1, m2, m3 := newFakeModule(t, "m2"), newFakeModule(t, "m2"), newFakeModule(t, "m3")
	a := newAdminOver(t, m1, m2, m3, modclient.Options{Timeout: 3 * time.Second}, 0, -1, nil)
	rows := a.Health(bg)
	if len(rows) != 3 || rows[0].Module != "m1" || rows[1].Module != "m2" || rows[2].Module != "m3" {
		t.Fatalf("the rows are %+v, want m1, m2, m3 in that order", rows)
	}
	for _, r := range rows {
		if !r.Configured || !r.Healthz.OK || !r.Readyz.Ready || r.Readyz.Checks["db"] != true || r.Readyz.Checks["singleton_lock"] != true || r.Error != nil {
			t.Errorf("%s: %+v, want configured, live, ready and no error", r.Module, r)
		}
	}
	if r := healthOf(t, rows, "m1"); r.Admin != nil || r.AdminConfigured {
		t.Errorf("module 1 has no operator API: %+v", r)
	}
	for _, name := range []string{"m2", "m3"} {
		r := healthOf(t, rows, name)
		if !r.AdminConfigured || r.Admin == nil {
			t.Fatalf("%s: no summary: %+v", name, r)
		}
		s := r.Admin
		if s.Dispatch.Paused || s.Dispatch.Rung != "serving" || s.Dispatch.SendsLastWindow != 4 || s.Queue.Queued != 3 || s.Queue.Sent != 40 || s.Boxes.Active != 2 || s.Boxes.Stale != 1 ||
			s.Boxes.OldestActiveHeartbeatAgeSec == nil || *s.Boxes.OldestActiveHeartbeatAgeSec != 4 || s.Accounts.Healthy != 2 || s.Accounts.Paused != 1 || s.ErrorsLastWindow["timeout"] != 2 {
			t.Errorf("%s: the summary is %+v", name, s)
		}
		if len(s.ActiveConditions) != 1 || s.ActiveConditions[0] != (Condition{"worker_death", "critical", "2030-01-01T00:00:00Z"}) {
			t.Errorf("%s: the conditions are %+v", name, s.ActiveConditions)
		}
		b, _ := json.Marshal(r)
		for _, banned := range []string{canaryText, "CANARY", operatorToken, "detail", "pool_id", "recent"} {
			if strings.Contains(string(b), banned) {
				t.Errorf("%s: the row shows %q: %s", name, banned, b)
			}
		}
	}
	// the anonymous probes carry no credential, the operator summary carries the operator token
	if auth := m2.seenAuth["/healthz"]; len(auth) != 1 || auth[0] != "" {
		t.Errorf("/healthz was sent Authorization %q, want none", auth)
	}
	if auth := m2.seenAuth["/readyz"]; len(auth) != 1 || auth[0] != "" {
		t.Errorf("/readyz was sent Authorization %q, want none", auth)
	}
	if auth := m2.seenAuth["/v1/admin/health"]; len(auth) != 1 || auth[0] != "Bearer "+operatorToken {
		t.Errorf("/v1/admin/health was sent Authorization %q, want the operator token", auth)
	}
	if len(m1.seenAuth["/v1/admin/health"]) != 0 {
		t.Error("module 1 was asked for an operator summary it does not have")
	}
}

func TestHealth_ANotReadyAnswerIsAnAnswerAndABrokenOperatorKeyIsNamed(t *testing.T) {
	m2, m3 := newFakeModule(t, "m2"), newFakeModule(t, "m3")
	m2.notReady = true
	a := newAdminOver(t, nil, m2, m3, modclient.Options{Timeout: 3 * time.Second}, 0, -1, nil)
	m3.token = "a-different-operator-key" // the module now holds another key than the one the platform was given
	rows := a.Health(bg)

	r2 := healthOf(t, rows, "m2")
	if !r2.Healthz.OK || r2.Readyz.Ready || r2.Readyz.Checks["singleton_lock"] != false || r2.Readyz.Checks["db"] != true || r2.Error != nil || r2.Admin == nil {
		t.Errorf("module 2, live and not ready: %+v, want the failing check in the row and no error", r2)
	}
	r3 := healthOf(t, rows, "m3")
	if !r3.Healthz.OK || !r3.Readyz.Ready || r3.Admin != nil || r3.Error == nil || *r3.Error != "unauthorized" {
		t.Errorf("module 3 with a wrong operator key: %+v, want the probes fine, no summary and error unauthorized", r3)
	}
	// not configured at all: module 1 has no address
	r1 := healthOf(t, rows, "m1")
	if r1.Configured || r1.Healthz.OK || r1.Readyz.Ready || r1.Error == nil || *r1.Error != "unconfigured" || r1.Readyz.Checks == nil {
		t.Errorf("module 1 without an address: %+v", r1)
	}
}

// TestHealth_ADeadModuleCostsItsBudgetAndNoMore: module 2 hangs on every route; the answer arrives within the budget with module 3 fine and module 2 saying timeout.
func TestHealth_ADeadModuleCostsItsBudgetAndNoMore(t *testing.T) {
	m2, m3 := newFakeModule(t, "m2"), newFakeModule(t, "m3")
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	m2.mu.Lock()
	for _, p := range []string{"GET /healthz", "GET /readyz", "GET /v1/admin/health"} {
		m2.hang[p] = release
	}
	m2.mu.Unlock()
	// a client timeout and retries that would take far longer than the budget: it is the budget that ends the wait
	a := newAdminOver(t, nil, m2, m3, modclient.Options{Timeout: 30 * time.Second, Retries: 3, Backoff: time.Second}, 400*time.Millisecond, -1, nil)
	start := time.Now()
	rows := a.Health(bg)
	took := time.Since(start)
	if took > 3*time.Second {
		t.Fatalf("the health answer took %v with a 400ms budget", took)
	}
	r2 := healthOf(t, rows, "m2")
	if r2.Healthz.OK || r2.Readyz.Ready || r2.Admin != nil || r2.Error == nil || *r2.Error != "timeout" {
		t.Errorf("the dead module: %+v, want timeout", r2)
	}
	if r3 := healthOf(t, rows, "m3"); !r3.Healthz.OK || !r3.Readyz.Ready || r3.Admin == nil || r3.Error != nil {
		t.Errorf("the living module was held back: %+v", r3)
	}
}

// TestHealth_TheModulesAreAskedAtOnce: three modules that each take 300ms answer in about 300ms, not 900ms.
func TestHealth_TheModulesAreAskedAtOnce(t *testing.T) {
	m1, m2, m3 := newFakeModule(t, "m2"), newFakeModule(t, "m2"), newFakeModule(t, "m3")
	var inflight, peak atomic.Int32
	slow := func(f *fakeModule) {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, p := range []string{"GET /healthz", "GET /readyz", "GET /v1/admin/health"} {
			p := p
			f.failNext[p] = func(w http.ResponseWriter) {
				n := inflight.Add(1)
				for {
					old := peak.Load()
					if n <= old || peak.CompareAndSwap(old, n) {
						break
					}
				}
				time.Sleep(300 * time.Millisecond)
				inflight.Add(-1)
				switch p {
				case "GET /healthz":
					writeFake(w, 200, map[string]any{"status": "ok", "at": time.Now().UTC().Format(time.RFC3339)})
				case "GET /readyz":
					writeFake(w, 200, map[string]any{"status": "ready", "checks": map[string]bool{"db": true}})
				default:
					f.handleHealth(w, nil)
				}
			}
		}
	}
	slow(m1)
	slow(m2)
	slow(m3)
	a := newAdminOver(t, m1, m2, m3, modclient.Options{Timeout: 3 * time.Second}, 0, -1, nil)
	start := time.Now()
	rows := a.Health(bg)
	took := time.Since(start)
	if took > 800*time.Millisecond {
		t.Errorf("the health answer took %v for three modules of 300ms each: they were asked one after another", took)
	}
	if peak.Load() < 5 {
		t.Errorf("at most %d probes were in flight at once, want the 3 modules' probes overlapping", peak.Load())
	}
	for _, r := range rows {
		if !r.Healthz.OK || !r.Readyz.Ready {
			t.Errorf("%+v", r)
		}
	}
}

// TestHealth_TheSummaryIsKeptSoThePollingOfTheConsoleIsBounded: the module's GET /v1/admin/health fires its alert webhook, so it is asked once in the TTL however often the console asks. The
// controls: a failure is not kept, and the call is made again once the time has passed.
func TestHealth_TheSummaryIsKeptSoThePollingOfTheConsoleIsBounded(t *testing.T) {
	m2 := newFakeModule(t, "m2")
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	a := newAdminOver(t, nil, m2, nil, modclient.Options{Timeout: 3 * time.Second}, 0, 10*time.Second, func() time.Time { return now })
	for i := 0; i < 5; i++ {
		if r := healthOf(t, a.Health(bg), "m2"); r.Admin == nil {
			t.Fatalf("poll %d: no summary", i)
		}
	}
	if n := m2.callCount("GET /v1/admin/health"); n != 1 {
		t.Fatalf("the module was asked for its summary %d times in five polls, want once", n)
	}
	if n := m2.callCount("GET /healthz"); n != 5 {
		t.Errorf("the anonymous probe was made %d times, want every poll (it has no side effect)", n)
	}
	now = now.Add(11 * time.Second)
	if r := healthOf(t, a.Health(bg), "m2"); r.Admin == nil {
		t.Fatal("no summary after the TTL")
	}
	if n := m2.callCount("GET /v1/admin/health"); n != 2 {
		t.Fatalf("after the TTL the module was asked %d times in all, want 2", n)
	}
	// a failure is not kept: the next poll asks again
	now = now.Add(11 * time.Second)
	m2.setFail("GET /v1/admin/health", func(w http.ResponseWriter) { m2.errorBody(w, 500, "internal_error", nil) })
	if r := healthOf(t, a.Health(bg), "m2"); r.Admin != nil || r.Error == nil || *r.Error != "failed" {
		t.Fatalf("a failing summary: %+v", r)
	}
	m2.setFail("GET /v1/admin/health", nil)
	if r := healthOf(t, a.Health(bg), "m2"); r.Admin == nil || r.Error != nil {
		t.Fatalf("the failure was kept: %+v", r)
	}
	// the cached copy is a copy: changing what a caller got does not change what the next one gets
	first := healthOf(t, a.Health(bg), "m2")
	first.Admin.Queue.Queued = 999
	first.Admin.ErrorsLastWindow["timeout"] = 999
	first.Admin.ActiveConditions[0].Condition = "changed"
	*first.Admin.Boxes.OldestActiveHeartbeatAgeSec = 999
	if second := healthOf(t, a.Health(bg), "m2"); second.Admin.Queue.Queued == 999 || second.Admin.ErrorsLastWindow["timeout"] == 999 || second.Admin.ActiveConditions[0].Condition == "changed" ||
		*second.Admin.Boxes.OldestActiveHeartbeatAgeSec == 999 {
		t.Error("the cache hands out its own memory")
	}
}

// ---- the Admin aggregate ------------------------------------------------------------------------------------------------------------------------------------------------

func TestAdmin_OpsAreForModule2And3OnlyAndNeedTheirOperatorToken(t *testing.T) {
	m2, m3 := newFakeModule(t, "m2"), newFakeModule(t, "m3")
	// module 2 has an address and NO operator token: its probes run, its operator API is unconfigured
	m1 := newFakeModule(t, "m2")
	a, err := New(Settings{M1URL: m1.srv.URL, M2URL: m2.srv.URL, M3URL: m3.srv.URL, M3Token: config.Secret(m3.token), SummaryTTL: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Ops(modclient.M2); !errors.Is(err, ErrUnconfigured) {
		t.Errorf("module 2 without an operator token: %v, want unconfigured", err)
	}
	if _, err := a.Ops(modclient.M3); err != nil {
		t.Errorf("module 3 with both: %v", err)
	}
	if _, err := a.Ops(modclient.M1); !errors.Is(err, ErrNotFound) {
		t.Errorf("module 1: %v, want not_found (no operator API)", err)
	}
	if _, err := a.Ops("m9"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown module: %v, want not_found", err)
	}
	if a.Configured(modclient.M2) || !a.Configured(modclient.M3) {
		t.Error("Configured disagrees with Ops")
	}
	rows := a.Health(bg)
	if r := healthOf(t, rows, "m2"); !r.Configured || r.AdminConfigured || !r.Healthz.OK || r.Admin != nil || r.Error != nil {
		t.Errorf("module 2 with an address and no operator token: %+v, want its probes and no error", r)
	}
	// the placeholder credential of a client with no operator token is never sent
	if auth := m2.seenAuth["/healthz"]; len(auth) != 1 || auth[0] != "" {
		t.Errorf("the probe of module 2 was sent Authorization %q", auth)
	}
	if len(m2.seenAuth["/v1/admin/health"]) != 0 {
		t.Error("module 2 was sent an operator call with no operator token")
	}
}

func TestAdmin_NilAndZeroValuesHaveNothingConfigured(t *testing.T) {
	var nilAdmin *Admin
	for _, a := range []*Admin{nilAdmin, {}} {
		if _, err := a.Ops(modclient.M2); !errors.Is(err, ErrUnconfigured) {
			t.Errorf("Ops on %#v: %v, want unconfigured", a, err)
		}
		rows := a.Health(bg)
		if len(rows) != 3 {
			t.Fatalf("Health on %#v: %d rows, want 3", a, len(rows))
		}
		for _, r := range rows {
			if r.Configured || r.Error == nil || *r.Error != "unconfigured" {
				t.Errorf("an unconfigured row: %+v", r)
			}
		}
		a.Close()
	}
}

func TestAdmin_NewRefusesWhatItCannotUseAndNamesNeitherAddressNorToken(t *testing.T) {
	const secret = "tok-with-a-space CANARY"
	for name, s := range map[string]Settings{
		"a url with credentials": {M2URL: "http://user:pw-CANARY@m2:8080", M2Token: "tok"},
		"a url that is not http": {M3URL: "ftp://m3-CANARY:8080", M3Token: "tok"},
		"a token with a space":   {M2URL: "http://m2:8080", M2Token: secret},
	} {
		_, err := New(s)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), "CANARY") || strings.Contains(err.Error(), "pw-") || strings.Contains(err.Error(), "m2:8080") {
			t.Errorf("%s: the error shows the address or the token: %v", name, err)
		}
	}
	// the control: the same settings made valid
	if _, err := New(Settings{M2URL: "http://m2:8080", M2Token: "tok"}); err != nil {
		t.Errorf("control: %v", err)
	}
}

func TestAdmin_TheOperatorTokenIsOnTheWireAndNowhereElse(t *testing.T) {
	f := newFakeModule(t, "m3")
	a, ops := opsFor(t, f)
	if _, err := ops.ListAccounts(bg, AccountFilter{}, "", 0); err != nil {
		t.Fatal(err)
	}
	if auth := f.seenAuth["/v1/admin/accounts"]; len(auth) != 1 || auth[0] != "Bearer "+operatorToken {
		t.Errorf("the module was sent %q", auth)
	}
	// rendered with every verb, by pointer and by value, the clients and the settings show no token
	s := Settings{M3URL: f.srv.URL, M3Token: config.Secret(operatorToken)}
	for name, v := range map[string]any{"Ops": ops, "*Ops": *ops, "Admin": a, "Admin value": *a, "Settings": s, "*Settings": &s, "client": ops.c} {
		if shown := formatAll(v); strings.Contains(shown, operatorToken) {
			t.Errorf("%s shows its operator token: %s", name, shown)
		}
	}
	var buf strings.Builder
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "ops", ops, "admin", a)
	if strings.Contains(buf.String(), operatorToken) || !strings.Contains(buf.String(), "redacted") {
		t.Errorf("a log line shows the token or does not say it is redacted: %s", buf.String())
	}
	// the control: a struct that merely HOLDS a client prints the token through reflection, which is why Ops renders itself: the instrument above can see a leak when there is one
	type holder struct{ c *modclient.Client }
	if !strings.Contains(formatAll(holder{ops.c}), operatorToken) {
		t.Error("control: a plain holder of the client does not print the token, so the instrument above would pass for nothing")
	}
}

func formatAll(v any) string {
	return fmt.Sprintf("%v|%+v|%#v|%s", v, v, v, v)
}
