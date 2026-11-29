package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/breakglass"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/logging"
)

// THE ALERT ENGINE AND THE BREAK-GLASS WATCH IN THE SERVICE (Phase 8, chunk A4; alerts.go). No database is needed: the pool points at a closed port. The receiver of the alerts is an httptest server, module 3 is
// a fake that answers the probe the way module 3's router does (405 `method_not_allowed` when the credential reveal route is mounted, 404 `not_found` when it is not), and every claim has the paired control
// of the same service with the cause removed.

type alertSink struct {
	srv  *httptest.Server
	mu   sync.Mutex
	got  []sunkAlert
	stop func()
}

type sunkAlert struct {
	Header http.Header
	Body   []byte
	Path   string
}

func newAlertSink(t *testing.T) *alertSink {
	t.Helper()
	s := &alertSink{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.got = append(s.got, sunkAlert{Header: r.Header.Clone(), Body: b, Path: r.URL.RequestURI()})
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *alertSink) alerts() []sunkAlert {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sunkAlert(nil), s.got...)
}

func (s *alertSink) waitFor(t *testing.T, kind string, within time.Duration) (map[string]any, sunkAlert) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		for _, a := range s.alerts() {
			var m map[string]any
			if json.Unmarshal(a.Body, &m) == nil && m["kind"] == kind {
				return m, a
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no alert of kind %s reached the receiver within %s (it got %d)", kind, within, len(s.alerts()))
	return nil, sunkAlert{}
}

// fakeModule3 answers the break-glass probe the way module 3's router does: with the route mounted a GET of it is 405 with module 3's envelope, without it 404 with module 3's envelope.
func fakeModule3(t *testing.T, mounted bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if mounted && r.Method == http.MethodGet && r.URL.Path == breakglass.ProbePath {
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = io.WriteString(w, `{"error":{"code":"method_not_allowed","message":"fixed","request_id":"req_0123456789abcdef0123456789abcdef"}}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"fixed","request_id":"req_0123456789abcdef0123456789abcdef"}}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func alertTestSecret(t *testing.T) string {
	t.Helper()
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func alertEnv(t *testing.T, extra map[string]string) map[string]string {
	t.Helper()
	return merge(base("postgres://platform_app:x@h/db"), extra)
}

// ---- the bundle ------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestNewAlerts_WithNoAddressTheBundleLogsAndWatches(t *testing.T) {
	cfg := mustLoad(t, alertEnv(t, nil))
	b, err := newAlerts(cfg, "instance-1", discardLog())
	if err != nil {
		t.Fatal(err)
	}
	if b.Webhook == nil || b.Webhook.Delivery() != alerts.DeliveryLogOnly || b.Webhook.Host() != "" {
		t.Errorf("with no address the notifier must be log-only: %+v", b.Webhook)
	}
	if b.Watcher == nil {
		t.Fatal("module 3's address and operator key are set (they are required), so there is a watch")
	}
	if b.Notifier() != alerts.Notifier(b.Webhook) || b.Sender() == nil || b.Watch() == nil {
		t.Errorf("the accessors do not give the bundle's parts")
	}
	if st := b.Watch().Status(); st.State != breakglass.StateUnknown {
		t.Errorf("before the first probe the status is %+v, want unknown", st)
	}
	if got := b.Background(); len(got) != 2 {
		t.Errorf("Background has %d functions, want the webhook's worker and the watch", len(got))
	}
}

func TestNewAlerts_ANilBundleOrOneWithNoModule3IsSafeAndNeverNil(t *testing.T) {
	var none *alertsBundle
	if none.Notifier() != alerts.Nop {
		t.Error("a nil bundle's Notifier is not alerts.Nop")
	}
	if none.Sender() != nil || none.Watch() != nil || none.Background() != nil {
		t.Error("a nil bundle gives non-nil parts")
	}
	// the nil-ness is of the INTERFACE: a typed nil would pass `!= nil` in adminapi and panic at the first call
	var empty alertsBundle
	if empty.Sender() != nil || empty.Watch() != nil || len(empty.Background()) != 0 || empty.Notifier() != alerts.Nop {
		t.Error("an empty bundle gives non-nil parts")
	}
	// no module 3 address or key: the notifier is built, the watch is not
	b, err := newAlerts(config.Config{}, "i", discardLog())
	if err != nil {
		t.Fatal(err)
	}
	if b.Webhook == nil || b.Watcher != nil || b.Watch() != nil || b.Sender() == nil || len(b.Background()) != 1 {
		t.Errorf("a process that cannot ask module 3: webhook %v, watcher %v, watch %v, background %d", b.Webhook != nil, b.Watcher != nil, b.Watch() != nil, len(b.Background()))
	}
}

func TestNewAlerts_ADialTheAlertPackageRefusesIsAConfigErrorNamingTheVariableNeverTheValue(t *testing.T) {
	secret := alertTestSecret(t)
	cases := []struct {
		name string
		cfg  config.Config
		want string
	}{
		{"plain http to a public name", config.Config{AlertWebhookURL: "http://hooks.example.com/TOKEN-9921"}, config.VarAlertWebhookURL},
		{"credentials in the address", config.Config{AlertWebhookURL: "https://u:TOKEN-9921@hooks.example.test/"}, config.VarAlertWebhookURL},
		{"a secret with no address", config.Config{AlertWebhookSecret: config.Secret(secret)}, config.VarAlertWebhookSecret},
		{"a short secret", config.Config{AlertWebhookURL: "https://hooks.example.test/x", AlertWebhookSecret: "short"}, config.VarAlertWebhookSecret},
		{"a window over a day", config.Config{AlertDedupe: 48 * time.Hour}, config.VarAlertDedupeMinutes},
	}
	for _, c := range cases {
		_, err := newAlerts(c.cfg, "i", discardLog())
		var ce *config.Error
		if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != c.want {
			t.Errorf("%s: got %v, want a config error naming %s", c.name, err, c.want)
			continue
		}
		if ExitCode(err) != ExitConfig {
			t.Errorf("%s: exit code %d, want %d", c.name, ExitCode(err), ExitConfig)
		}
		if strings.Contains(err.Error(), "TOKEN-9921") || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "hooks.example") {
			t.Errorf("%s: the error holds the value: %v", c.name, err)
		}
	}
	// the control: the same dials, right, build
	good := config.Config{AlertWebhookURL: "https://hooks.example.test/x", AlertWebhookSecret: config.Secret(secret), AlertDedupe: time.Hour, AlertTimeout: 3 * time.Second}
	if b, err := newAlerts(good, "i", discardLog()); err != nil || b.Webhook.Delivery() != alerts.DeliveryWebhook {
		t.Errorf("control: %v", err)
	}
}

// discardLog is a logger that discards (the tests that read the log build their own with jsonLog).
func discardLog() *slog.Logger { return slog.New(slog.DiscardHandler) }

// jsonLog is the service's own logger writing to w at the lowest level.
func jsonLog(t *testing.T, w io.Writer) *slog.Logger {
	t.Helper()
	l, err := logging.New("debug", w)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// ---- the whole path through the bundle ------------------------------------------------------------------------------------------------------------------------------

func TestAlertsBundle_TheWatchReachesTheSignedWebhookThroughBackground(t *testing.T) {
	sink := newAlertSink(t)
	m3 := fakeModule3(t, true)
	secret := alertTestSecret(t)
	cfg := mustLoad(t, alertEnv(t, map[string]string{
		config.VarM3URL:                       m3.URL,
		config.VarAlertWebhookURL:             sink.srv.URL + "/services/PATH-TOKEN-5521?token=QUERY-TOKEN-8830",
		config.VarAlertWebhookSecret:          secret,
		config.VarBreakGlassAlertAfterMinutes: "0",
		config.VarBreakGlassProbeSeconds:      "10",
		config.VarAlertDedupeMinutes:          "30",
	}))
	logs := &syncBuffer{}
	b, err := newAlerts(cfg, "instance-alerts-test", jsonLog(t, logs))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for _, f := range b.Background() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f(ctx)
		}()
	}
	body, got := sink.waitFor(t, alerts.KindBreakGlassOn, 10*time.Second)
	if body["key"] != "break_glass_on" || body["severity"] != "critical" || body["instance"] != "instance-alerts-test" {
		t.Errorf("alert = %v", body)
	}
	if got.Path != "/services/PATH-TOKEN-5521?token=QUERY-TOKEN-8830" {
		t.Errorf("the receiver was asked at %q: the address is used exactly as configured", got.Path)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(got.Header.Get("X-Alert-Timestamp") + "." + string(got.Body)))
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); got.Header.Get("X-Alert-Signature") != want {
		t.Errorf("the signature does not verify by an independent recomputation")
	}
	if st := b.Watch().Status(); st.State != breakglass.StateOn {
		t.Errorf("status = %+v, want on", st)
	}
	// one more alert, raised just before the end: the worker drains it
	b.Notifier().Notify(context.Background(), alerts.Alert{Key: "last-words", Kind: alerts.KindJobStale, Severity: alerts.Warning, Summary: "raised just before the end"})
	cancel()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Background did not end with its context")
	}
	sink.waitFor(t, alerts.KindJobStale, time.Second)
	for _, secretText := range []string{"PATH-TOKEN-5521", "QUERY-TOKEN-8830", secret, "/services/"} {
		if strings.Contains(logs.String(), secretText) {
			t.Errorf("%q reached the log", secretText)
		}
	}
	if n := strings.Count(logs.String(), "credential break-glass route is ENABLED"); n != 1 {
		t.Errorf("the ENABLED warning was logged %d times, want once", n)
	}
	// THE CONTROL: module 3 with the route not mounted raises nothing and warns of nothing
	off := fakeModule3(t, false)
	sink2 := newAlertSink(t)
	logs2 := &syncBuffer{}
	cfg2 := mustLoad(t, alertEnv(t, map[string]string{config.VarM3URL: off.URL, config.VarAlertWebhookURL: sink2.srv.URL + "/h", config.VarBreakGlassAlertAfterMinutes: "0"}))
	b2, err := newAlerts(cfg2, "i2", jsonLog(t, logs2))
	if err != nil {
		t.Fatal(err)
	}
	b2.Watcher.Check(context.Background())
	time.Sleep(100 * time.Millisecond)
	if st := b2.Watch().Status(); st.State != breakglass.StateOff {
		t.Errorf("control: status = %+v, want off", st)
	}
	if len(sink2.alerts()) != 0 || strings.Contains(logs2.String(), "ENABLED") {
		t.Errorf("control: an unmounted route raised %d alerts / %s", len(sink2.alerts()), logs2.String())
	}
}

// ---- the whole service --------------------------------------------------------------------------------------------------------------------------------------------------

func TestRun_TheBreakGlassWatchAndTheWebhookAreWiredIntoTheService(t *testing.T) {
	sink := newAlertSink(t)
	m3 := fakeModule3(t, true)
	secret := alertTestSecret(t)
	env := merge(base(closedPortDSN(t)), map[string]string{
		config.VarM3URL:                       m3.URL,
		config.VarAlertWebhookURL:             sink.srv.URL + "/h",
		config.VarAlertWebhookSecret:          secret,
		config.VarBreakGlassAlertAfterMinutes: "0",
		config.VarInstanceID:                  "run-instance-7",
	})
	r := startApp(t, env)
	body, got := sink.waitFor(t, alerts.KindBreakGlassOn, 10*time.Second)
	if body["instance"] != "run-instance-7" || got.Header.Get("X-Alert-Signature") == "" {
		t.Errorf("alert = %v headers %v", body, got.Header)
	}
	if err := r.stop(t); err != nil {
		t.Errorf("Run returned %v after the cancel", err)
	}
	warn := 0
	for _, l := range r.logs.lines(t) {
		if msg, _ := l["msg"].(string); strings.Contains(msg, "credential break-glass route is ENABLED") {
			warn++
			if l["level"] != "WARN" {
				t.Errorf("the ENABLED line is level %v", l["level"])
			}
		}
	}
	if warn != 1 {
		t.Errorf("the ENABLED warning was logged %d times, want once", warn)
	}
	if strings.Contains(r.logs.String(), secret) || strings.Contains(r.logs.String(), sink.srv.URL+"/h") {
		t.Error("the secret or the address reached the log")
	}
	// the control: the same service over a module 3 whose route is not mounted warns of nothing and sends nothing
	sink2 := newAlertSink(t)
	r2 := startApp(t, merge(env, map[string]string{config.VarM3URL: fakeModule3(t, false).URL, config.VarAlertWebhookURL: sink2.srv.URL + "/h"}))
	time.Sleep(300 * time.Millisecond)
	if err := r2.stop(t); err != nil {
		t.Errorf("control: Run returned %v", err)
	}
	if len(sink2.alerts()) != 0 || strings.Contains(r2.logs.String(), "ENABLED") {
		t.Errorf("control: an unmounted route raised %d alerts", len(sink2.alerts()))
	}
}

func TestRun_AnInvalidAlertAddressStopsTheServiceNamingTheVariableAndNeverTheValue(t *testing.T) {
	logs := &syncBuffer{}
	err := Run(context.Background(), envOf(merge(base(closedPortDSN(t)), map[string]string{config.VarAlertWebhookURL: "http://hooks.example.com/TOKEN-4417"})), logs)
	var ce *config.Error
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), config.VarAlertWebhookURL) || ExitCode(err) != ExitConfig {
		t.Fatalf("Run = %v (exit %d), want a config error naming %s", err, ExitCode(err), config.VarAlertWebhookURL)
	}
	if strings.Contains(err.Error(), "TOKEN-4417") || strings.Contains(err.Error(), "hooks.example") || strings.Contains(logs.String(), "TOKEN-4417") {
		t.Errorf("the value reached the error or the log: %v", err)
	}
	// the control: the same address over https starts
	r := startApp(t, merge(base(closedPortDSN(t)), map[string]string{config.VarAlertWebhookURL: "https://hooks.example.test/TOKEN-4417"}))
	if err := r.stop(t); err != nil {
		t.Errorf("control: %v", err)
	}
}

// ---- the hooks are in the wiring ---------------------------------------------------------------------------------------------------------------------------------------

// TestWiring_EveryPartThatRaisesOrShowsAlertsIsHandedTheBundle reads the wiring's source: a gate, not a comment. The bundle is built in Run, kept in apiDeps, started beside the loops, and handed to the admin API.
func TestWiring_EveryPartThatRaisesOrShowsAlertsIsHandedTheBundle(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("cannot read %s (a test that cannot run must fail): %v", name, err)
		}
		return string(b)
	}
	app, adminSrc := read("app.go"), read("admin.go")
	for _, c := range []struct{ file, text, why string }{
		{"app.go", "newAlerts(cfg, instance, log)", "Run builds the bundle once the instance is named"},
		{"app.go", "deps.Alerts.Background()", "Run starts the webhook's worker and the watch beside the loops"},
		{"admin.go", "deps.Alerts.Sender()", "the admin API's test route gets the engine"},
		{"admin.go", "deps.Alerts.Watch()", "the admin API's status fields get the watch"},
	} {
		src := app
		if c.file == "admin.go" {
			src = adminSrc
		}
		if !strings.Contains(src, c.text) {
			t.Errorf("%s does not contain %q: %s", c.file, c.text, c.why)
		}
	}
	// the control: the check can fail
	if strings.Contains(strings.ReplaceAll(app, "deps.Alerts.Background()", ""), "deps.Alerts.Background()") {
		t.Error("control: the check cannot fail")
	}
}

func TestAlertsBundle_StatsAreTheEnginesAndANilBundleReportsZeros(t *testing.T) {
	var none *alertsBundle
	if st := none.Stats(); st.Raised != 0 || st.ByKind == nil {
		t.Errorf("a nil bundle's stats = %+v", st)
	}
	b, err := newAlerts(config.Config{}, "i", discardLog())
	if err != nil {
		t.Fatal(err)
	}
	b.Notifier().Notify(context.Background(), alerts.Alert{Key: "k", Kind: alerts.KindLeaderLost, Severity: alerts.Critical})
	b.Notifier().Notify(context.Background(), alerts.Alert{Key: "k", Kind: alerts.KindLeaderLost, Severity: alerts.Critical})
	if st := b.Stats(); st.Raised != 1 || st.Deduped != 1 || st.LogOnly != 1 || st.ByKind[alerts.KindLeaderLost].Raised != 1 {
		t.Errorf("stats = %+v, want one raised, one deduplicated, one logged", st)
	}
}
