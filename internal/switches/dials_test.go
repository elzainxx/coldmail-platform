package switches

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/modops"
)

// THE DIALS (dials.go) over two fake modules that speak the operator APIs' wire formats as their documents state them: module 1's `/v1/admin/config/frontdoor_mode` (a value, a source, an override, an
// operation with the identification fields and an Idempotency-Key) and modules 2 and 3's `/v1/admin/config/dispatch_mode` (a stored value). What these prove is that the adapters send what the modules take and
// read back what the modules hold; that the modules really pause as documented is the harness's three scopes.

const (
	opKey1 = "m1-operator-key-for-the-switch-tests-0123456789"
	opKey2 = "m2-operator-token-for-the-switch-tests-0123456789"
	admin1 = "11111111-1111-4111-8111-111111111111"
)

type fakeM1 struct {
	mu       sync.Mutex
	srv      *httptest.Server
	value    string
	override bool
	env      string
	puts     []map[string]any
	idem     []string
	auth     []string
	clears   int
	refuse   int // answer this status to a PUT
}

func newFakeM1(t *testing.T) *fakeM1 {
	f := &fakeM1{value: "serving", env: "serving"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeM1) entry() map[string]any {
	src, ov := "env", any(nil)
	if f.override {
		src, ov = "override", map[string]any{"set_by": "Ada", "set_by_id": admin1, "set_at": "2026-12-01T10:00:00Z", "reason": "a reason", "audit_id": "a1"}
	}
	return map[string]any{"key": "frontdoor_mode", "env": "TM_FRONTDOOR_MODE", "value": f.value, "default_value": "serving", "env_value": f.env, "env_set": true, "value_type": "enum",
		"source": src, "reloadable": true, "secret": false, "description": "Kill-switch rung 4", "override": ov}
}

func (f *fakeM1) op(action string) map[string]any {
	return map[string]any{"id": "op-1", "action": action, "target": "frontdoor_mode", "at": "2026-12-01T10:00:00Z", "outcome": "applied", "replayed": false}
}

func (f *fakeM1) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	write := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/admin/config/frontdoor_mode":
		write(200, f.entry())
	case r.Method == http.MethodPut && r.URL.Path == "/v1/admin/config/frontdoor_mode":
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		f.puts, f.idem = append(f.puts, body), append(f.idem, r.Header.Get("Idempotency-Key"))
		if f.refuse != 0 {
			write(f.refuse, map[string]any{"error": map[string]any{"code": "unavailable", "message": "the words of module 1", "request_id": "r"}})
			return
		}
		f.value, f.override = body["value"].(string), true
		write(200, map[string]any{"config": f.entry(), "operation": f.op("config.set")})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/admin/config/frontdoor_mode/clear":
		f.idem = append(f.idem, r.Header.Get("Idempotency-Key"))
		if !f.override {
			write(422, map[string]any{"error": map[string]any{"code": "unprocessable", "message": "no override", "request_id": "r"}})
			return
		}
		f.clears++
		f.value, f.override = f.env, false
		write(200, map[string]any{"config": f.entry(), "operation": f.op("config.clear")})
	default:
		write(404, map[string]any{"error": map[string]any{"code": "not_found", "message": "no", "request_id": "r"}})
	}
}

type fakeOps struct {
	mu    sync.Mutex
	srv   *httptest.Server
	value string
	puts  []string
	auth  []string
	lying bool
}

func newFakeOps(t *testing.T) *fakeOps {
	f := &fakeOps{value: "serving"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOps) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/json")
	entry := func() map[string]any {
		return map[string]any{"key": "dispatch_mode", "value": f.value, "default_value": "serving", "value_type": "string", "description": "the ladder", "updated_at": "2026-12-01T10:00:00Z"}
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/admin/config/dispatch_mode":
		_ = json.NewEncoder(w).Encode(entry())
	case r.Method == http.MethodPut && r.URL.Path == "/v1/admin/config/dispatch_mode":
		b, _ := io.ReadAll(r.Body)
		var body struct {
			Value string `json:"value"`
		}
		_ = json.Unmarshal(b, &body)
		f.puts = append(f.puts, body.Value)
		if !f.lying {
			f.value = body.Value
		}
		_ = json.NewEncoder(w).Encode(entry())
	default:
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"no","request_id":"r"}}`))
	}
}

func newAdmin(t *testing.T, m1, m2, m3 string) *modops.Admin {
	t.Helper()
	a, err := modops.New(modops.Settings{M1URL: m1, M1OperatorKey: config.Secret(opKey1), M2URL: m2, M2Token: config.Secret(opKey2), M3URL: m3, M3Token: config.Secret(opKey2),
		Options: modclient.Options{Timeout: 3 * time.Second, Retries: 0}, SummaryTTL: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func TestM1Dial_ReadsTheDialAndItsSourceSetsAnOverrideAndClearsItBack(t *testing.T) {
	f := newFakeM1(t)
	d := NewM1Dial(newAdmin(t, f.srv.URL, "", ""))
	ctx := context.Background()
	obs, err := d.Read(ctx)
	if err != nil || obs != (Observation{Value: "serving", Source: SourceEnv}) {
		t.Fatalf("Read = %+v, %v", obs, err)
	}
	who := Actor{ID: admin1, Name: "Ada Lovelace"}
	if err := d.Set(ctx, HaltValue, who, "panic engaged: module two is wrong"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if obs, _ = d.Read(ctx); obs != (Observation{Value: "accept_and_defer", Source: SourceOverride}) {
		t.Errorf("after Set: %+v", obs)
	}
	f.mu.Lock()
	put := f.puts[0]
	f.mu.Unlock()
	if put["value"] != "accept_and_defer" || put["requested_by"] != "Ada Lovelace" || put["requested_by_id"] != admin1 || put["reason"] != "panic engaged: module two is wrong" {
		t.Errorf("module 1 was sent %v: its value and the three identification fields of its audit", put)
	}
	if !regexp.MustCompile(`^plat-switch-[0-9a-f]{24}$`).MatchString(f.idem[0]) {
		t.Errorf("the Idempotency-Key is %q", f.idem[0])
	}
	// every push has its own key: module 1 answers a repeat of a key with the FIRST answer, which would not re-assert a dial an operator moved by hand
	if err := d.Set(ctx, HaltValue, who, "again"); err != nil {
		t.Fatal(err)
	}
	if f.idem[0] == f.idem[1] {
		t.Error("two pushes used the same Idempotency-Key")
	}
	for _, a := range f.auth {
		if a != "Bearer "+opKey1 {
			t.Errorf("module 1 saw Authorization %q: the operator key is the credential of this API", a)
		}
	}
	// Clear returns the environment's value, and a clear with no override is a success, not an error (the dial is already as the environment says)
	if err := d.Clear(ctx, who, "panic released: fixed"); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if obs, _ = d.Read(ctx); obs != (Observation{Value: "serving", Source: SourceEnv}) {
		t.Errorf("after Clear: %+v", obs)
	}
	if err := d.Clear(ctx, who, "again"); err != nil {
		t.Errorf("a clear with no override to clear is %v, want nil", err)
	}
}

func TestM1Dial_AControlCharacterInAReasonNeverReachesTheModuleAndTheReasonIsNeverTooShort(t *testing.T) {
	f := newFakeM1(t)
	d := NewM1Dial(newAdmin(t, f.srv.URL, "", ""))
	if err := d.Set(context.Background(), HaltValue, Actor{ID: admin1, Name: "Ada\x00\n"}, "panic engaged: the line\nbreak\x07 and a bell"); err != nil {
		t.Fatalf("a reason with control characters was refused: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.puts[0]["reason"].(string); strings.ContainsAny(r, "\n\x07\x00") || r != strings.TrimSpace(r) {
		t.Errorf("module 1 was sent the reason %q", r)
	}
	for in, want := range map[string]string{"": "switch", "ab": "switch", "  panic engaged: x  ": "panic engaged: x", strings.Repeat("é", 600): strings.Repeat("é", 500)} {
		if got := cleanLine(in); got != want {
			t.Errorf("cleanLine(%.12q) = %.20q, want %.20q", in, got, want)
		}
	}
}

func TestM1Dial_AModuleThatRefusesIsAClosedWordAndAModuleWithoutAKeyIsNotCommandable(t *testing.T) {
	f := newFakeM1(t)
	f.refuse = 503
	a := newAdmin(t, f.srv.URL, "", "")
	err := NewM1Dial(a).Set(context.Background(), HaltValue, Actor{ID: admin1, Name: "Ada"}, "a reason")
	if err == nil || ReasonWord(err) != "module_unavailable" || strings.Contains(err.Error(), "the words of module 1") {
		t.Errorf("a refusal: %v (word %q)", err, ReasonWord(err))
	}
	noKey, err := modops.New(modops.Settings{M1URL: f.srv.URL, SummaryTTL: -1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewM1Dial(noKey).Read(context.Background()); !errors.Is(err, ErrNoOperator) || ReasonWord(err) != "no_operator" {
		t.Errorf("a module whose operator key the platform does not hold: %v", err)
	}
}

func TestOpsDial_ReadsAndSetsDispatchModeOfModules2And3AndHasNothingToClear(t *testing.T) {
	m2, m3 := newFakeOps(t), newFakeOps(t)
	a := newAdmin(t, "", m2.srv.URL, m3.srv.URL)
	d2, d3 := NewOpsDial(a, modclient.M2), NewOpsDial(a, modclient.M3)
	ctx := context.Background()
	if obs, err := d2.Read(ctx); err != nil || obs != (Observation{Value: "serving", Source: SourceNone}) {
		t.Fatalf("Read = %+v, %v", obs, err)
	}
	if err := d2.Set(ctx, HaltValue, Actor{ID: admin1, Name: "Ada"}, "ignored: modules 2 and 3 record only the operator key"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if obs, _ := d2.Read(ctx); obs.Value != "accept_and_defer" {
		t.Errorf("after Set: %+v", obs)
	}
	if m3.value != "serving" || len(m3.puts) != 0 {
		t.Error("module 2's push reached module 3")
	}
	if err := d3.Set(ctx, HaltValue, Actor{}, ""); err != nil || m3.value != "accept_and_defer" {
		t.Errorf("module 3: %v, %q", err, m3.value)
	}
	for _, a := range append(append([]string(nil), m2.auth...), m3.auth...) {
		if a != "Bearer "+opKey2 {
			t.Errorf("a module saw Authorization %q", a)
		}
	}
	if err := d2.Clear(ctx, Actor{}, ""); !errors.Is(err, ErrNoClear) {
		t.Errorf("Clear on a stored value = %v", err)
	}
	// a module that answers the PUT and keeps what it had: modops reads it back and says so (unverified), which is a failure here, never a success
	m2.lying = true
	if err := d2.Set(ctx, "refuse_new", Actor{}, ""); err == nil {
		t.Error("a write the module did not keep was reported as done")
	}
	// no operator token
	bare, _ := modops.New(modops.Settings{M2URL: m2.srv.URL, SummaryTTL: -1})
	if _, err := NewOpsDial(bare, modclient.M2).Read(ctx); !errors.Is(err, ErrNoOperator) {
		t.Errorf("a module without an operator token: %v", err)
	}
}

func TestDials_ForAndTheClosedWords(t *testing.T) {
	d := Dials{M1: fakeDialNil(1), M3: fakeDialNil(3)}
	if d.For(M1) == nil || d.For(M2) != nil || d.For(M3) == nil || d.For("m9") != nil {
		t.Errorf("For: %v %v %v", d.For(M1), d.For(M2), d.For(M3))
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, ""}, {ErrNoOperator, "no_operator"}, {context.DeadlineExceeded, "timeout"}, {closedErr("module_unavailable"), "module_unavailable"},
		{closedErr("Not A Word!"), "failed"}, {closedErr(strings.Repeat("a", 33)), "failed"}, {errors.New("anything else"), "failed"},
	} {
		if got := ReasonWord(c.err); got != c.want {
			t.Errorf("ReasonWord(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

func fakeDialNil(int) Dial { return newDial(M1, &journal{}) }
