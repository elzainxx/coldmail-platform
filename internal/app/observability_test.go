package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/logging"
	"github.com/coldmail-platform/platform/internal/metrics"
	"github.com/coldmail-platform/platform/internal/ratelimit"
)

// The wiring of the observability dials (Phase 8, chunk B2): the log format follows PLATFORM_ENV, the request id of a trusted proxy is believed and nobody else's, the metrics listener is private and serves
// nothing but GET /metrics while the public listener has no /metrics at all, and the labels of the exposition stay in their closed sets whatever a client sends.

func TestNewLogger_TheFormatFollowsTheEnvironmentAndTheDialWins(t *testing.T) {
	for _, c := range []struct {
		env, format string
		json        bool
	}{
		{"production", "", true}, {"development", "", false}, {"", "", false}, {"staging", "", false},
		{"production", "text", false}, {"development", "json", true},
	} {
		extra := map[string]string{config.VarDatabaseURL: "postgres://platform_app:x@h/db", config.VarEnv: c.env, config.VarLogFormat: c.format}
		if c.env == "production" { // a production service refuses to start without these (internal/config security.go: productionCrossCheck)
			extra = merge(extra, prodPrerequisites(t))
		}
		cfg, err := config.Load(envOf(merge(m3Env(), extra)))
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		log, err := newLogger(cfg, &buf)
		if err != nil {
			t.Fatal(err)
		}
		log.Info("hello", "password", "CANARY-pw")
		out := strings.TrimSpace(buf.String())
		if isJSON := strings.HasPrefix(out, "{"); isJSON != c.json {
			t.Errorf("env %q format %q: the first line is %q, want json = %v", c.env, c.format, out, c.json)
		}
		if strings.Contains(out, "CANARY-pw") || !strings.Contains(out, logRedacted) {
			t.Errorf("env %q format %q: the logger built by the service has no redaction net: %q", c.env, c.format, out)
		}
	}
}

const logRedacted = "[redacted]"

func TestAlertKeyShaped_OnlyTheKeyOfAnAlertIsKept(t *testing.T) {
	for _, ok := range []string{"job_stale:42", "break_glass_on", "module_down:m1", "balance_drift:reserve_overdrawn:m2", "leader_lost:none", "leader_lost:platform-1.internal", "disk_near_full", "job_cancel_slow:0b000000-0000-4000-8000-000000000001", "test:0123456789abcdef"} {
		if !alertKeyShaped(ok) {
			t.Errorf("alertKeyShaped(%q) = false: the log of a deployment with no webhook would lose the alert's subject", ok)
		}
	}
	for _, bad := range []string{"", "CANARY-secret-key", strings.Repeat("ab", 16), "job_stale", "job_stale:", "job_stale: with space", "job_stale:\nforged", "job_stale:" + strings.Repeat("a", 200), "made_up:1", "xjob_stale:1", "not-an-alert-key-0123456789"} {
		if bad == "job_stale" {
			continue // a kind alone is a key too (the key of a condition with no subject): see below
		}
		if alertKeyShaped(bad) {
			t.Errorf("alertKeyShaped(%q) = true: a value that is not an alert's key would be logged under the name `key`", bad)
		}
	}
	if !alertKeyShaped("job_stale") {
		t.Error("a bare kind is the key of a condition with no subject")
	}
	// every kind of the closed list is a key
	for _, k := range alerts.Kinds() {
		if !alertKeyShaped(k) || !alertKeyShaped(k+":x") {
			t.Errorf("kind %q is not a key", k)
		}
	}
}

// metricsAddrOf waits for the line that says where the private listener is.
func metricsAddrOf(t *testing.T, r *running) string {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if l := find(r.logs.lines(t), "the metrics listener is up (private: GET /metrics only, no authentication)"); l != nil {
			return l["addr"].(string)
		}
	}
	t.Fatalf("the metrics listener never said it was up:\n%s", r.logs.String())
	return ""
}

func scrapeOf(t *testing.T, addr string) (int, http.Header, string) {
	t.Helper()
	resp, err := (&http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

func TestRun_TheMetricsListenerIsPrivateAndServesNothingButMetricsAndThePublicOneHasNoMetrics(t *testing.T) {
	withSuspender(t, &fakeSuspender{}, nil)
	gt, _ := fakeAuth(t)
	env := sessionEnv(t, builtApp(t), gt.URL+"/auth/v1", map[string]string{
		config.VarMetricsAddr: "127.0.0.1:0", config.VarVersion: "2026.12.1-test",
		config.VarM1URL: "http://127.0.0.1:1", config.VarM2URL: "http://127.0.0.1:1", config.VarWatchIntervalSeconds: "5",
	})
	r := startApp(t, env)
	maddr := metricsAddrOf(t, r)
	if maddr == r.addr {
		t.Fatalf("the metrics listener and the public one are the same address: %s", maddr)
	}

	// some traffic for the counters: a good request, a 404 through the web app's catch-all, a hostile path
	for _, p := range []string{"/healthz", "/healthz", "/v1/nothing", "/readyz", "/" + strings.Repeat("x", 5000), "/%00%0a%ff"} {
		if resp, err := http.Get("http://" + r.addr + p); err == nil {
			_ = resp.Body.Close()
		}
	}

	var status int
	var hdr http.Header
	var body string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if status, hdr, body = scrapeOf(t, maddr); strings.Contains(body, `coldmail_module_configured{module="m3"} 1`) { // the watch's first pass has probed
			break
		}
	}
	if status != 200 || hdr.Get("Content-Type") != metrics.ContentType || !strings.Contains(body, "# TYPE coldmail_http_requests_total counter") {
		t.Fatalf("GET /metrics = %d %v\n%s", status, hdr, body)
	}
	for _, want := range []string{
		`coldmail_build_info{version="2026.12.1-test"} 1`,
		`coldmail_http_requests_total{route="/healthz",status_class="2xx"} 2`,
		`coldmail_http_in_flight_requests`,
		`coldmail_http_request_duration_seconds_count{route="/healthz"} 2`,
		`coldmail_leader 0`, // the database is not there: this instance cannot take the lock
		`coldmail_module_configured{module="m1"} 1`,
		`coldmail_module_configured{module="m3"} 1`, // module 3's address is a required dial
		`coldmail_db_pool_connections{state="max"}`,
		`coldmail_jobengine_running`,
		`coldmail_alerts_raised_total{kind="job_stale"} 0`,
		`coldmail_break_glass_state{state="unknown"}`,
		`coldmail_process_start_time_seconds`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the exposition lacks %q", want)
		}
	}
	lintExposition(t, body)

	// the private listener serves GET /metrics and nothing else
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	for _, p := range []string{"/", "/healthz", "/readyz", "/v1/jobs", "/v1/admin/me", "/session/login", "/u/token", "/metrics/", "/metrics/x", "/debug/pprof/"} {
		resp, err := c.Get("http://" + maddr + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound || strings.Contains(string(b), "coldmail_") {
			t.Errorf("the metrics listener answered GET %s with %d %q, want a bare 404", p, resp.StatusCode, b)
		}
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		req, _ := http.NewRequest(m, "http://"+maddr+"/metrics", strings.NewReader("x"))
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s /metrics = %d, want 405", m, resp.StatusCode)
		}
	}

	// the public listener has no /metrics: the platform's own 404 (never the app's page, never an exposition), with the web app on, whatever the verb
	for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
		req, _ := http.NewRequest(m, "http://"+r.addr+"/metrics", nil)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound || strings.Contains(string(b), "# TYPE") || strings.Contains(string(b), testIndex) || (m == http.MethodGet && !strings.Contains(string(b), `"not_found"`)) {
			t.Errorf("%s /metrics on the PUBLIC listener = %d %q, want the platform's JSON 404", m, resp.StatusCode, b)
		}
	}
	// the dial is the whole switch: without it there is no second listener at all
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	off := startApp(t, sessionEnv(t, builtApp(t), gt.URL+"/auth/v1", nil))
	time.Sleep(200 * time.Millisecond)
	if find(off.logs.lines(t), "the metrics listener is up (private: GET /metrics only, no authentication)") != nil {
		t.Error("a metrics listener started with no PLATFORM_METRICS_ADDR")
	}
	if err := off.stop(t); err != nil {
		t.Fatal(err)
	}
}

func TestRun_AMetricsAddressThatCannotBindIsLoggedAndThePlatformGoesOn(t *testing.T) {
	withSuspender(t, &fakeSuspender{}, nil)
	busy := listenBusy(t)
	r := startApp(t, merge(base(closedPortDSN(t)), map[string]string{config.VarMetricsAddr: busy}))
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if find(r.logs.lines(t), "the metrics listener stopped: the platform goes on without it") != nil {
			break
		}
	}
	if find(r.logs.lines(t), "the metrics listener stopped: the platform goes on without it") == nil {
		t.Fatalf("a metrics listener that could not bind was not logged:\n%s", r.logs.String())
	}
	if status, _, _ := fetch(t, "http://"+r.addr+"/healthz"); status != 200 {
		t.Errorf("the platform stopped serving: %d", status)
	}
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
}

func TestRun_TheRequestIDOfATrustedProxyIsBelievedAndNobodyElses(t *testing.T) {
	withSuspender(t, &fakeSuspender{}, nil)
	const inbound = "7f3c2a10-6a53-4c0a-9d6b-0f6b9f3a1e22"
	get := func(r *running) (string, string) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+r.addr+"/nope", nil)
		req.Header.Set(httpapi.RequestIDHeader, inbound)
		resp, err := (&http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.Header.Get(httpapi.RequestIDHeader), string(b)
	}
	// the test client connects from 127.0.0.1: trusted, then not
	trusting := startApp(t, merge(base(closedPortDSN(t)), map[string]string{config.VarTrustedProxies: "127.0.0.1, ::1"}))
	id, body := get(trusting)
	if id != inbound || !strings.Contains(body, inbound) {
		t.Errorf("a trusted proxy's id: header %q, body %q, want %q in both", id, body, inbound)
	}
	if err := trusting.stop(t); err != nil {
		t.Fatal(err)
	}
	var logged bool
	for _, l := range trusting.logs.lines(t) {
		logged = logged || (l["msg"] == "http_request" && l["request_id"] == inbound)
	}
	if !logged {
		t.Errorf("the believed id is not in the access line:\n%s", trusting.logs.String())
	}
	other := startApp(t, merge(base(closedPortDSN(t)), map[string]string{config.VarTrustedProxies: "203.0.113.0/24"}))
	if id, _ := get(other); id == inbound {
		t.Error("an id from a peer outside the trusted ranges was believed")
	}
	none := startApp(t, base(closedPortDSN(t)))
	if id, _ := get(none); id == inbound {
		t.Error("an id was believed with no trusted proxy configured")
	}
	for _, x := range []*running{other, none} {
		if err := x.stop(t); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRun_TheStartupLoggerIsJSONInProductionAndTextOtherwise(t *testing.T) {
	withSuspender(t, &fakeSuspender{}, nil)
	for env, wantJSON := range map[string]bool{"production": true, "development": false} {
		logs := &syncBuffer{}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		e := merge(m3Env(), map[string]string{config.VarDatabaseURL: closedPortDSN(t), config.VarHTTPAddr: "127.0.0.1:0", config.VarEnv: env})
		if env == "production" { // a production service refuses to start without these (internal/config security.go: productionCrossCheck)
			e = merge(e, prodPrerequisites(t))
		}
		go func() { done <- Run(ctx, envOf(e), logs) }()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && !strings.Contains(logs.String(), "listening"); time.Sleep(10 * time.Millisecond) {
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("env %s: %v", env, err)
		}
		first := strings.TrimSpace(strings.SplitN(logs.String(), "\n", 2)[0])
		if strings.HasPrefix(first, "{") != wantJSON {
			t.Errorf("env %s: the first log line is %q, want json = %v", env, first, wantJSON)
		}
	}
}

// ---- the closed sets of the labels -----------------------------------------------------------------------------------------------------------------------------------------------------------

var (
	metricLine = regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)(?:\{(.*)\})? (\S+)$`)
	labelPair  = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="((?:[^"\\]|\\.)*)"`)
	routeShape = regexp.MustCompile(`^([A-Z]+ )?/[A-Za-z0-9/{}._~:*-]*$`)
)

// closedSets are the values each label name may take in this service's exposition. A label name that is not here, or a value that is not in its set, is cardinality nobody reviewed.
func closedSets() map[string]func(string) bool {
	in := func(vals ...string) func(string) bool {
		return func(s string) bool {
			for _, v := range vals {
				if s == v {
					return true
				}
			}
			return false
		}
	}
	with := func(base []string, more ...string) []string { return append(append([]string(nil), base...), more...) }
	return map[string]func(string) bool{
		"route": func(s string) bool {
			return len(s) <= 120 && (routeShape.MatchString(s) || s == httpapi.RouteUnmatched || s == httpapi.RouteOther)
		},
		"status_class": in("1xx", "2xx", "3xx", "4xx", "5xx", "other"),
		"module":       in("m1", "m2", "m3", "unknown"),
		"status":       in(with(metricStatuses, "unknown")...),
		"kind":         in(alerts.Kinds()...),
		"state":        in("on", "off", "unknown", "acquired", "idle", "total", "max"),
		"check":        in("balance_drift", "reserve_overdrawn"),
		"class":        in(rateLimitClasses()...), // the classes of internal/ratelimit (Phase 8 B4)
		"decision":     in("allowed", "limited", "shared_allowed", "shared_limited"),
		"metric":       func(s string) bool { return strings.HasPrefix(s, metrics.Prefix) },
		"version":      func(s string) bool { return len(s) >= 1 && len(s) <= 64 && !strings.ContainsAny(s, " \n\"") },
		"le":           func(s string) bool { return s == "+Inf" || regexp.MustCompile(`^[0-9.e+-]+$`).MatchString(s) },
	}
}

// lintExposition reads an exposition and fails on any label name or value outside the closed sets and on any family that has more series than a closed set can explain.
func lintExposition(t *testing.T, text string) map[string]int {
	t.Helper()
	sets := closedSets()
	series := map[string]map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		m := metricLine.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("a line a scraper would refuse: %q", line)
			continue
		}
		if !strings.HasPrefix(m[1], metrics.Prefix) {
			t.Errorf("a metric without the prefix: %q", line)
		}
		for _, p := range labelPair.FindAllStringSubmatch(m[2], -1) {
			ok, known := sets[p[1]]
			if !known {
				t.Errorf("the label name %q (%s) is in no closed set: %q", p[1], m[1], line)
				continue
			}
			if !ok(p[2]) {
				t.Errorf("the label %s=%q of %s is outside its closed set", p[1], p[2], m[1])
			}
		}
		if series[m[1]] == nil {
			series[m[1]] = map[string]bool{}
		}
		series[m[1]][m[2]] = true
	}
	counts := map[string]int{}
	for name, s := range series {
		counts[name] = len(s)
		if len(s) > metrics.MaxSeries {
			t.Errorf("%s has %d series", name, len(s))
		}
	}
	return counts
}

func TestLintExposition_AUserDataLabelIsCaught(t *testing.T) {
	// the control: the lint is the instrument of the cardinality test above, so it must be able to fail
	reg := metrics.NewRegistry()
	reg.Counter("coldmail_leaky_total", "x", "user").With("someone@example.test").Inc()
	reg.Counter("coldmail_leaky2_total", "x", "route").With("/v1/jobs/0b000000-0000-4000-8000-000000000001/results?email=a@b.c").Inc()
	var buf bytes.Buffer
	if err := reg.Write(&buf); err != nil {
		t.Fatal(err)
	}
	failures := lintFailures(buf.String())
	if len(failures) < 2 {
		t.Fatalf("the lint passed an exposition with a user label and a path as a route: %v", failures)
	}
}

// lintFailures is lintExposition's check without a *testing.T, for the control.
func lintFailures(text string) []string {
	sets := closedSets()
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		m := metricLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		for _, p := range labelPair.FindAllStringSubmatch(m[2], -1) {
			if ok, known := sets[p[1]]; !known || !ok(p[2]) {
				out = append(out, fmt.Sprintf("%s %s=%s", m[1], p[1], p[2]))
			}
		}
	}
	return out
}

func TestRun_HostileRequestsNeverAddASeriesAndEveryLabelIsInItsClosedSet(t *testing.T) {
	withSuspender(t, &fakeSuspender{}, nil)
	withTenants(t, fakeTenants{login: svcLogin, user: svcUser})
	jwt := authtest.NewHS256(t)
	r := startApp(t, merge(base(closedPortDSN(t)), map[string]string{config.VarMetricsAddr: "127.0.0.1:0", config.VarJWTSecret: jwt.Secret(), config.VarUnsubscribeSecret: randomSecret(t) + randomSecret(t), config.VarPublicBaseURL: sessionPublic}))
	maddr := metricsAddrOf(t, r)
	token := jwt.Token(svcLogin)
	scrape := func() map[string]int {
		_, _, body := scrapeOf(t, maddr)
		return lintExposition(t, body)
	}
	call(t, r, "GET", "/v1/jobs", token, "", "") // one of each so the families exist
	call(t, r, "GET", "/healthz", "", "", "")

	// 2 x 200 rounds of 5 requests, each with a path, a user, an address and a token of its own: the first half meets every route there is to meet, so the second half may add no series at all
	hostile := func(from, to int) {
		for i := from; i < to; i++ {
			paths := []string{
				fmt.Sprintf("/v1/jobs/%08x-0000-4000-8000-%012x", i, i),
				fmt.Sprintf("/u/token-%d-%s", i, strings.Repeat("a", i%50)),
				fmt.Sprintf("/session/%d/who-%d@example.test", i, i),
				fmt.Sprintf("/random-%d/%d", i, i*7919),
				fmt.Sprintf("/v1/admin/users/%d", i),
			}
			for _, p := range paths {
				req, _ := http.NewRequest("GET", "http://"+r.addr+p+fmt.Sprintf("?email=user%d@example.test", i), nil)
				req.Header.Set("Authorization", "Bearer "+token)
				if resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req); err == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
			}
		}
	}
	hostile(0, 200)
	first := scrape()
	hostile(200, 400)
	after := scrape()
	for name, n := range after {
		if b := first[name]; n != b && strings.HasPrefix(name, "coldmail_http_") {
			t.Errorf("%s went from %d to %d series between the two halves of 2000 hostile requests: a label follows the client", name, b, n)
		}
	}
	if n := after["coldmail_http_requests_total"]; n < 3 || n > 30 {
		t.Errorf("coldmail_http_requests_total has %d series: the routes are a closed set of the patterns registered", n)
	}
	_, _, body := scrapeOf(t, maddr)
	for _, leak := range []string{"example.test", "token-", "0b000000", "random-", "user1@", svcUser, svcLogin, "Bearer"} {
		if strings.Contains(body, leak) {
			t.Errorf("the exposition holds %q", leak)
		}
	}
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
}

// listenBusy returns the address of a listener this test holds open: an address nothing else can bind.
func listenBusy(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String()
}

// THE LOOPS' LINES: the job engine, the entitlement loops and their election, the watch and the reachability sync write a `loop` attribute, and a request id on none of them (they have none); a request's lines
// have the request id and no `loop`.
func TestRun_LoopsLogWithALoopAttributeAndNeverARequestID(t *testing.T) {
	withSuspender(t, &fakeSuspender{}, nil)
	r := startApp(t, merge(base(closedPortDSN(t)), map[string]string{config.VarM1URL: "http://127.0.0.1:1", config.VarM1KeySecret: randomSecret(t) + randomSecret(t)}))
	call(t, r, "GET", "/healthz", "", "", "")
	want := map[string]string{"job engine started": "jobengine", "loops: ": "entitlements"} // a message (or its start) and the loop that writes it
	seen := map[string]bool{}
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && len(seen) < len(want); time.Sleep(20 * time.Millisecond) {
		for _, l := range r.logs.lines(t) {
			msg, _ := l["msg"].(string)
			for prefix := range want {
				if strings.HasPrefix(msg, prefix) {
					seen[prefix] = true
				}
			}
		}
	}
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	if len(seen) != len(want) {
		t.Fatalf("the loops wrote %v of the lines this test looks for (%v):\n%s", seen, want, r.logs.String())
	}
	loopLines, requestLines := 0, 0
	for _, l := range r.logs.lines(t) {
		msg, _ := l["msg"].(string)
		loop, hasLoop := l["loop"].(string)
		_, hasID := l[logging.RequestIDKey]
		switch {
		case hasLoop:
			loopLines++
			if hasID {
				t.Errorf("a line of the loop %q has a request id: %v", loop, l)
			}
		case msg == "http_request":
			requestLines++
			if !hasID {
				t.Errorf("an access line has no request id: %v", l)
			}
		}
	}
	for prefix, loop := range want {
		found := false
		for _, l := range r.logs.lines(t) {
			if msg, _ := l["msg"].(string); strings.HasPrefix(msg, prefix) && l["loop"] == loop {
				found = true
			}
		}
		if !found {
			t.Errorf("no line %q* carries loop=%s:\n%s", prefix, loop, r.logs.String())
		}
	}
	if loopLines < 2 || requestLines < 1 {
		t.Errorf("%d loop lines and %d access lines: the log is too thin to prove anything", loopLines, requestLines)
	}
}

func TestVersionFrom_ThePlatformsOwnWordsInTheOrderTheDocumentsSay(t *testing.T) {
	info := func(version string, settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version}, Settings: settings}
	}
	rev := debug.BuildSetting{Key: "vcs.revision", Value: "0123456789abcdef0123456789abcdef01234567"}
	for _, c := range []struct {
		name, ld string
		info     *debug.BuildInfo
		want     string
	}{
		{"the ldflags win", "2026.12.1", info("v1.2.3", rev), "2026.12.1"},
		{"dev is no version", "dev", info("v1.2.3", rev), "v1.2.3"},
		{"an empty ldflags", "", info("v1.2.3"), "v1.2.3"},
		{"a devel module takes the commit", "dev", info("(devel)", rev), "0123456789ab"},
		{"no version at all", "dev", info("(devel)"), "dev"},
		{"no build info", "dev", nil, "dev"},
		{"a commit that is not a word is not used", "dev", info("", debug.BuildSetting{Key: "vcs.revision", Value: "not a revision, with spaces"}), "dev"},
	} {
		if got := versionFrom(c.ld, c.info); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	cfg, err := config.Load(envOf(merge(m3Env(), map[string]string{config.VarDatabaseURL: "postgres://platform_app:x@h/db", config.VarVersion: "9.9.9"})))
	if err != nil || versionLabel(cfg) != "9.9.9" {
		t.Errorf("the dial does not win: %q, %v", versionLabel(cfg), err)
	}
}

// rateLimitClasses are the closed set of the `class` label of coldmail_ratelimit_*: the classes of internal/ratelimit (Phase 8 B4).
func rateLimitClasses() []string {
	var out []string
	for _, c := range ratelimit.Classes() {
		out = append(out, string(c))
	}
	return out
}

// prodPrerequisites are the dials a production service refuses to start without (internal/config security.go: productionCrossCheck): an issuer, a key source, an https public address and a trusted proxy.
func prodPrerequisites(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{config.VarJWTSecret: randomSecret(t), config.VarJWTIssuer: "https://abcdefgh.supabase.co/auth/v1", config.VarPublicBaseURL: "https://app.example.test", config.VarTrustedProxies: "127.0.0.1"}
}
