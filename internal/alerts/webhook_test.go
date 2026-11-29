package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// THE WEBHOOK, AGAINST REAL HTTP SERVERS (httptest, over the loopback the address rules allow). Every rule of webhook.go has a test and, beside it, a control that fails when the rule is broken: a signature
// is checked by a recomputation written here and not by Sign, a tampered body and a wrong secret must fail the same check; a dedupe is checked with the clock moved past the window; a queue that drops the
// newest is checked by which alerts the sink received; and no log line may hold the address or the secret, which a paired scenario proves the capture CAN see (the host is in the start-up line).

// runtimeSecret is a secret made at run time: nothing key-shaped is committed.
func runtimeSecret(t *testing.T) string {
	t.Helper()
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b) // 48 characters
}

// ---- a log that can be read back ---------------------------------------------------------------------------------------------------------------------------------------

type logCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *logCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *logCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (c *logCapture) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(c, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// lines decodes every log line; a line that is not JSON fails the test.
func (c *logCapture) lines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(c.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("a log line is not JSON: %v: %s", err, l)
		}
		out = append(out, m)
	}
	return out
}

// withMsg returns the lines whose message is msg.
func (c *logCapture) withMsg(t *testing.T, msg string) []map[string]any {
	var out []map[string]any
	for _, m := range c.lines(t) {
		if m["msg"] == msg {
			out = append(out, m)
		}
	}
	return out
}

// ---- a receiver ---------------------------------------------------------------------------------------------------------------------------------------------------------------

type received struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   []byte
}

type sink struct {
	srv *httptest.Server
	mu  sync.Mutex
	got []received
	// answer decides the status of the n-th request (1-based); nil answers 200.
	answer func(n int, w http.ResponseWriter, r *http.Request) int
}

func newSink(t *testing.T, answer func(n int, w http.ResponseWriter, r *http.Request) int) *sink {
	t.Helper()
	s := &sink{answer: answer}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.got = append(s.got, received{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: b})
		n := len(s.got)
		s.mu.Unlock()
		status := http.StatusOK
		if s.answer != nil {
			status = s.answer(n, w, r)
		}
		if status != 0 {
			w.WriteHeader(status)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *sink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.got)
}

func (s *sink) all() []received {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]received(nil), s.got...)
}

func (s *sink) url(path string) string { return s.srv.URL + path }

func waitFor(t *testing.T, what string, within time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", within, what)
}

// startHook builds a webhook with a millisecond backoff, starts its worker and closes it at the end of the test.
func startHook(t *testing.T, cfg WebhookConfig, lc *logCapture) *Webhook {
	t.Helper()
	if cfg.BackoffBase == 0 {
		cfg.BackoffBase = time.Millisecond
	}
	var log *slog.Logger
	if lc != nil {
		log = lc.logger()
	}
	w, err := NewWebhook(cfg, log)
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx)
	t.Cleanup(func() {
		w.Close()
		cancel()
	})
	return w
}

func sampleAlert(key string) Alert {
	return Alert{Key: key, Kind: KindJobStale, Severity: Critical, Summary: "a job made no progress", Detail: map[string]any{"minutes": 31, "module": "m2", "ids": []string{"a", "b"}}}
}

// ---- the body and the headers -----------------------------------------------------------------------------------------------------------------------------------------------

func TestWebhook_PostsTheDocumentedBodyAndHeaders(t *testing.T) {
	s := newSink(t, nil)
	h := startHook(t, WebhookConfig{URL: s.url("/hook?token=T"), Instance: "platform-1"}, nil)
	before := time.Now().UTC().Add(-time.Second)
	if out := h.Submit(context.Background(), sampleAlert("job_stale:42")); out != OutcomeQueued {
		t.Fatalf("Submit = %s, want queued", out)
	}
	waitFor(t, "the delivery", 5*time.Second, func() bool { return s.count() == 1 })
	r := s.all()[0]
	if r.Method != http.MethodPost || r.Path != "/hook" || r.Query != "token=T" {
		t.Errorf("request = %s %s ? %s", r.Method, r.Path, r.Query)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	if r.Header.Get("User-Agent") == "" || strings.Contains(strings.ToLower(r.Header.Get("User-Agent")), "go-http-client") {
		t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
	}
	if r.Header.Get(HeaderTimestamp) == "" {
		t.Errorf("no %s", HeaderTimestamp)
	}
	if r.Header.Get(HeaderSignature) != "" {
		t.Errorf("a signature was sent without a secret")
	}
	var body map[string]any
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, r.Body)
	}
	if len(body) != 7 {
		t.Errorf("body has %d members, want exactly kind, key, severity, summary, detail, instance, at: %s", len(body), r.Body)
	}
	want := map[string]any{"kind": KindJobStale, "key": "job_stale:42", "severity": "critical", "summary": "a job made no progress", "instance": "platform-1"}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("body[%s] = %v, want %v", k, body[k], v)
		}
	}
	detail, _ := body["detail"].(map[string]any)
	if detail["minutes"] != float64(31) || detail["module"] != "m2" || fmt.Sprint(detail["ids"]) != "[a b]" {
		t.Errorf("detail = %v", body["detail"])
	}
	at, ok := body["at"].(string)
	if !ok || !strings.HasSuffix(at, "Z") {
		t.Fatalf("at = %v, want RFC 3339 in UTC", body["at"])
	}
	if ts, err := time.Parse(time.RFC3339, at); err != nil || ts.Before(before) || ts.After(time.Now().UTC().Add(time.Second)) {
		t.Errorf("at = %s (%v), want now", at, err)
	}
}

func TestWebhook_ABodyWithNoDetailSaysAnEmptyObjectAndAnUnknownSeverityIsAWarning(t *testing.T) {
	s := newSink(t, nil)
	h := startHook(t, WebhookConfig{URL: s.url("/h")}, nil)
	h.Notify(context.Background(), Alert{Key: "k", Kind: KindTest, Severity: "loud", Summary: "line one\nline two"})
	waitFor(t, "the delivery", 5*time.Second, func() bool { return s.count() == 1 })
	var body map[string]any
	_ = json.Unmarshal(s.all()[0].Body, &body)
	if d, ok := body["detail"].(map[string]any); !ok || len(d) != 0 {
		t.Errorf("detail = %#v, want {}", body["detail"])
	}
	if body["severity"] != "warning" || body["summary"] != "line one line two" {
		t.Errorf("severity %v, summary %q", body["severity"], body["summary"])
	}
	// a missing key falls back to the kind (so the dedupe still has something to hold)
	h.Notify(context.Background(), Alert{Kind: KindTest, Summary: "x"})
	waitFor(t, "the second delivery", 5*time.Second, func() bool { return s.count() == 2 })
	_ = json.Unmarshal(s.all()[1].Body, &body)
	if body["key"] != KindTest {
		t.Errorf("key = %v, want the kind", body["key"])
	}
}

// ---- the signature --------------------------------------------------------------------------------------------------------------------------------------------------------------

// verify is the receiver's check, written out here independently of Sign: the signature is sha256= and the hex HMAC-SHA256, under the secret, of the timestamp header, a full stop and the raw body.
func verify(secret, timestamp string, body []byte, header string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "." + string(body)))
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(header))
}

func TestWebhook_SignatureIsTheHMACOfTimestampDotBodyAndAnyChangeBreaksIt(t *testing.T) {
	secret := runtimeSecret(t)
	s := newSink(t, nil)
	h := startHook(t, WebhookConfig{URL: s.url("/h"), Secret: secret}, nil)
	h.Notify(context.Background(), sampleAlert("sig"))
	waitFor(t, "the delivery", 5*time.Second, func() bool { return s.count() == 1 })
	r := s.all()[0]
	ts, sig := r.Header.Get(HeaderTimestamp), r.Header.Get(HeaderSignature)
	if !strings.HasPrefix(sig, "sha256=") || len(sig) != len("sha256=")+64 {
		t.Fatalf("signature header = %q", sig)
	}
	if !verify(secret, ts, r.Body, sig) {
		t.Fatalf("the signature does not verify by an independent recomputation")
	}
	// the exported Sign is the same function
	if got := Sign([]byte(secret), ts, r.Body); got != sig {
		t.Errorf("Sign = %s, header = %s", got, sig)
	}
	// the timestamp is the time of the attempt, in seconds
	if n, err := time.ParseDuration(ts + "s"); err != nil || time.Since(time.Unix(int64(n/time.Second), 0)) > time.Minute {
		t.Errorf("timestamp %q is not recent unix seconds (%v)", ts, err)
	}
	// THE CONTROLS: each of these must fail the same check
	tampered := bytes.Replace(r.Body, []byte("critical"), []byte("warning!"), 1)
	if bytes.Equal(tampered, r.Body) {
		t.Fatal("the control did not change the body")
	}
	if verify(secret, ts, tampered, sig) {
		t.Error("a changed body still verifies")
	}
	if verify(runtimeSecret(t), ts, r.Body, sig) {
		t.Error("another secret verifies")
	}
	if verify(secret, "1", r.Body, sig) {
		t.Error("another timestamp verifies (the timestamp is not part of the signed material)")
	}
	if verify(secret, ts, append(append([]byte(nil), r.Body...), '\n'), sig) {
		t.Error("a body with one more byte verifies (the signature is not over the exact bytes)")
	}
	// without the dot between them the material is different
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write(r.Body)
	if "sha256="+hex.EncodeToString(mac.Sum(nil)) == sig {
		t.Error("the signature is over timestamp and body with no separator")
	}
}

func TestWebhook_EachTryIsSignedWithItsOwnTimestamp(t *testing.T) {
	secret := runtimeSecret(t)
	s := newSink(t, func(n int, _ http.ResponseWriter, _ *http.Request) int {
		if n < 3 {
			return http.StatusBadGateway
		}
		return http.StatusOK
	})
	var tick atomic.Int64
	tick.Store(1_700_000_000)
	h := startHook(t, WebhookConfig{URL: s.url("/h"), Secret: secret, Now: func() time.Time { return time.Unix(tick.Add(10), 0) }}, nil)
	h.Notify(context.Background(), sampleAlert("retried"))
	waitFor(t, "three tries", 5*time.Second, func() bool { return s.count() == 3 })
	got := s.all()
	seen := map[string]bool{}
	for i, r := range got {
		ts := r.Header.Get(HeaderTimestamp)
		if !verify(secret, ts, r.Body, r.Header.Get(HeaderSignature)) {
			t.Errorf("try %d does not verify", i+1)
		}
		seen[ts] = true
		if !bytes.Equal(r.Body, got[0].Body) {
			t.Errorf("try %d carries another body", i+1)
		}
	}
	if len(seen) != 3 {
		t.Errorf("the three tries carried %d distinct timestamps, want 3 (a receiver's replay window must see each try's own time)", len(seen))
	}
}

// ---- the dedupe -------------------------------------------------------------------------------------------------------------------------------------------------------------------

type fakeClock struct{ t atomic.Int64 }

func newClock() *fakeClock {
	c := &fakeClock{}
	c.t.Store(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).UnixNano())
	return c
}
func (c *fakeClock) now() time.Time          { return time.Unix(0, c.t.Load()).UTC() }
func (c *fakeClock) advance(d time.Duration) { c.t.Add(int64(d)) }

func TestWebhook_TheSameKeyIsDeliveredOncePerWindow(t *testing.T) {
	s := newSink(t, nil)
	clock := newClock()
	h := startHook(t, WebhookConfig{URL: s.url("/h"), DedupeWindow: 30 * time.Minute, Now: clock.now}, nil)
	ctx := context.Background()
	if out := h.Submit(ctx, sampleAlert("same")); out != OutcomeQueued {
		t.Fatalf("first = %s", out)
	}
	waitFor(t, "the first delivery", 5*time.Second, func() bool { return s.count() == 1 })
	clock.advance(29*time.Minute + 59*time.Second)
	if out := h.Submit(ctx, sampleAlert("same")); out != OutcomeDeduped {
		t.Fatalf("a second within the window = %s, want deduped", out)
	}
	// another key is not swallowed (the control of the rule: the dedupe is by key)
	if out := h.Submit(ctx, sampleAlert("other")); out != OutcomeQueued {
		t.Fatalf("another key = %s, want queued", out)
	}
	waitFor(t, "the other key", 5*time.Second, func() bool { return s.count() == 2 })
	clock.advance(2 * time.Second) // past the window of the first
	if out := h.Submit(ctx, sampleAlert("same")); out != OutcomeQueued {
		t.Fatalf("after the window = %s, want queued", out)
	}
	waitFor(t, "the re-sent alert", 5*time.Second, func() bool { return s.count() == 3 })
	st := h.Stats()
	if st.Deduped != 1 || st.Raised != 3 || st.ByKind[KindJobStale].Deduped != 1 {
		t.Errorf("stats = %+v", st)
	}
}

func TestWebhook_AKeyThatFailedForGoodIsKeptBrieflyNotForTheWholeWindow(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	s := newSink(t, func(int, http.ResponseWriter, *http.Request) int {
		if fail.Load() {
			return http.StatusBadRequest
		}
		return http.StatusOK
	})
	clock := newClock()
	lc := &logCapture{}
	h := startHook(t, WebhookConfig{URL: s.url("/h"), DedupeWindow: 30 * time.Minute, Now: clock.now}, lc)
	ctx := context.Background()
	h.Notify(ctx, sampleAlert("flaky"))
	waitFor(t, "the failure", 5*time.Second, func() bool { return len(lc.withMsg(t, "alert delivery failed")) == 1 })
	fail.Store(false)
	clock.advance(time.Minute)
	if out := h.Submit(ctx, sampleAlert("flaky")); out != OutcomeDeduped {
		t.Fatalf("one minute after a failed delivery = %s, want deduped (the receiver was just asked)", out)
	}
	clock.advance(5 * time.Minute)
	if out := h.Submit(ctx, sampleAlert("flaky")); out != OutcomeQueued {
		t.Fatalf("six minutes after a failed delivery = %s, want queued again (it never arrived)", out)
	}
	waitFor(t, "the delivery", 5*time.Second, func() bool { return h.Stats().Delivered == 1 })
	// the control: a key that WAS delivered stays held for the whole window
	clock.advance(10 * time.Minute)
	if out := h.Submit(ctx, sampleAlert("flaky")); out != OutcomeDeduped {
		t.Fatalf("ten minutes after a delivery = %s, want deduped", out)
	}
}

// ---- the retries ------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestWebhook_BackoffIsOneFourSixteenSecondsByDefault(t *testing.T) {
	w, err := NewWebhook(WebhookConfig{URL: "https://hooks.example.test/x"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []time.Duration{time.Second, 4 * time.Second, 16 * time.Second, 64 * time.Second} {
		if got := w.backoffFor(i); got != want {
			t.Errorf("wait after try %d = %s, want %s", i+1, got, want)
		}
	}
	if w.retries != 3 {
		t.Errorf("default retries = %d, want 3", w.retries)
	}
	// the control: a base changes the whole schedule
	w2, _ := NewWebhook(WebhookConfig{URL: "https://hooks.example.test/x", BackoffBase: 10 * time.Millisecond}, nil)
	if w2.backoffFor(2) != 160*time.Millisecond {
		t.Errorf("a 10 ms base gives %s for the third wait", w2.backoffFor(2))
	}
}

func TestWebhook_ARetryThatSucceedsIsOneDeliveryAndNoErrorLine(t *testing.T) {
	s := newSink(t, func(n int, _ http.ResponseWriter, _ *http.Request) int {
		if n <= 2 {
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	lc := &logCapture{}
	h := startHook(t, WebhookConfig{URL: s.url("/h")}, lc)
	h.Notify(context.Background(), sampleAlert("retry"))
	waitFor(t, "the delivery", 5*time.Second, func() bool { return h.Stats().Delivered == 1 })
	if s.count() != 3 {
		t.Errorf("%d requests, want 3 (two failures and the success)", s.count())
	}
	st := h.Stats()
	if st.Retried != 2 || st.Failed != 0 {
		t.Errorf("stats = %+v", st)
	}
	ok := lc.withMsg(t, "alert delivered")
	if len(ok) != 1 || ok[0]["attempts"] != float64(3) || ok[0]["status"] != float64(200) {
		t.Errorf("delivered lines = %v", ok)
	}
	if n := len(lc.withMsg(t, "alert delivery failed")); n != 0 {
		t.Errorf("%d failure lines for an alert that arrived", n)
	}
}

func TestWebhook_AFailureAfterTheRetriesIsLoggedOnceAndAFinalAnswerIsNotRetried(t *testing.T) {
	always503 := newSink(t, func(int, http.ResponseWriter, *http.Request) int { return http.StatusServiceUnavailable })
	lc := &logCapture{}
	h := startHook(t, WebhookConfig{URL: always503.url("/h")}, lc)
	h.Notify(context.Background(), sampleAlert("down"))
	waitFor(t, "the failure line", 5*time.Second, func() bool { return len(lc.withMsg(t, "alert delivery failed")) == 1 })
	if always503.count() != 4 {
		t.Errorf("%d requests, want 4 (the first try and three retries)", always503.count())
	}
	line := lc.withMsg(t, "alert delivery failed")[0]
	if line["level"] != "ERROR" || line["kind"] != KindJobStale || line["key"] != "down" || line["status"] != float64(503) || line["reason"] != "http_status" || line["attempts"] != float64(4) {
		t.Errorf("failure line = %v", line)
	}
	time.Sleep(30 * time.Millisecond)
	if n := len(lc.withMsg(t, "alert delivery failed")); n != 1 {
		t.Errorf("%d failure lines, want exactly one", n)
	}
	if st := h.Stats(); st.Failed != 1 || st.Retried != 3 || st.Delivered != 0 {
		t.Errorf("stats = %+v", st)
	}

	// THE CONTROL OF THE RULE: an answer that is final (400) is tried once, because a retry of it could not change it; a 429 and a 408 are tried again
	for _, c := range []struct {
		status   int
		requests int
	}{{http.StatusBadRequest, 1}, {http.StatusUnauthorized, 1}, {http.StatusNotFound, 1}, {http.StatusTooManyRequests, 4}, {http.StatusRequestTimeout, 4}, {http.StatusInternalServerError, 4}} {
		sk := newSink(t, func(int, http.ResponseWriter, *http.Request) int { return c.status })
		lc2 := &logCapture{}
		hh := startHook(t, WebhookConfig{URL: sk.url("/h")}, lc2)
		hh.Notify(context.Background(), sampleAlert("s"))
		waitFor(t, fmt.Sprintf("the failure for %d", c.status), 5*time.Second, func() bool { return len(lc2.withMsg(t, "alert delivery failed")) == 1 })
		if sk.count() != c.requests {
			t.Errorf("status %d: %d requests, want %d", c.status, sk.count(), c.requests)
		}
	}
}

func TestWebhook_ANoRetryConfigurationMakesOneTry(t *testing.T) {
	s := newSink(t, func(int, http.ResponseWriter, *http.Request) int { return 500 })
	lc := &logCapture{}
	h := startHook(t, WebhookConfig{URL: s.url("/h"), Retries: -1}, lc)
	h.Notify(context.Background(), sampleAlert("once"))
	waitFor(t, "the failure line", 5*time.Second, func() bool { return len(lc.withMsg(t, "alert delivery failed")) == 1 })
	if s.count() != 1 {
		t.Errorf("%d requests with retries off, want 1", s.count())
	}
}

func TestWebhook_ATimeoutIsAFailureWordAndIsRetried(t *testing.T) {
	release := make(chan struct{})
	s := newSink(t, func(int, http.ResponseWriter, *http.Request) int {
		<-release
		return 200
	})
	defer close(release)
	lc := &logCapture{}
	h := startHook(t, WebhookConfig{URL: s.url("/h"), Timeout: 60 * time.Millisecond, Retries: 1}, lc)
	h.Notify(context.Background(), sampleAlert("slow"))
	waitFor(t, "the failure line", 5*time.Second, func() bool { return len(lc.withMsg(t, "alert delivery failed")) == 1 })
	line := lc.withMsg(t, "alert delivery failed")[0]
	if line["reason"] != "timeout" || line["status"] != float64(0) || line["attempts"] != float64(2) {
		t.Errorf("failure line = %v", line)
	}
}

// ---- redirects, the answer's body ----------------------------------------------------------------------------------------------------------------------------------------

func TestWebhook_ARedirectIsNeverFollowedAndIsAFinalFailure(t *testing.T) {
	target := newSink(t, nil)
	redirector := newSink(t, func(_ int, w http.ResponseWriter, _ *http.Request) int {
		w.Header().Set("Location", target.url("/elsewhere"))
		return http.StatusTemporaryRedirect
	})
	lc := &logCapture{}
	h := startHook(t, WebhookConfig{URL: redirector.url("/h")}, lc)
	h.Notify(context.Background(), sampleAlert("redirected"))
	waitFor(t, "the failure line", 5*time.Second, func() bool { return len(lc.withMsg(t, "alert delivery failed")) == 1 })
	line := lc.withMsg(t, "alert delivery failed")[0]
	if line["reason"] != "redirect" || line["status"] != float64(307) || line["attempts"] != float64(1) {
		t.Errorf("failure line = %v", line)
	}
	time.Sleep(50 * time.Millisecond)
	if target.count() != 0 {
		t.Fatalf("the redirect was followed: the target received %d request(s)", target.count())
	}
	// THE CONTROL: the same target, addressed directly, receives the alert, so the sink can see a request
	h2 := startHook(t, WebhookConfig{URL: target.url("/direct")}, nil)
	h2.Notify(context.Background(), sampleAlert("direct"))
	waitFor(t, "the direct delivery", 5*time.Second, func() bool { return target.count() == 1 })
}

func TestWebhook_TheAnswersBodyIsReadToFourKiBAndNeverLogged(t *testing.T) {
	const marker = "RESPONSE-BODY-MARKER-4471"
	var written atomic.Int64
	var finished atomic.Bool
	const total = 256 << 20
	s := newSink(t, func(_ int, w http.ResponseWriter, _ *http.Request) int {
		defer finished.Store(true)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(marker))
		chunk := bytes.Repeat([]byte("z"), 64<<10)
		for written.Load() < total {
			if _, err := w.Write(chunk); err != nil {
				return 0
			}
			written.Add(int64(len(chunk)))
		}
		return 0
	})
	lc := &logCapture{}
	h := startHook(t, WebhookConfig{URL: s.url("/h"), Timeout: 10 * time.Second}, lc)
	h.Notify(context.Background(), sampleAlert("big-answer"))
	waitFor(t, "the delivery", 15*time.Second, func() bool { return h.Stats().Delivered == 1 })
	waitFor(t, "the receiver to stop writing", 15*time.Second, func() bool { return finished.Load() })
	time.Sleep(100 * time.Millisecond)
	if written.Load() >= total {
		t.Errorf("the receiver wrote its whole %d MiB answer: the client read it all", total>>20)
	}
	if strings.Contains(lc.String(), marker) {
		t.Error("the answer's body is in the log")
	}
}

// ---- the queue --------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestWebhook_AFullQueueDropsTheNewestAndCountsIt(t *testing.T) {
	release := make(chan struct{})
	first := make(chan struct{}, 1)
	s := newSink(t, func(n int, _ http.ResponseWriter, _ *http.Request) int {
		if n == 1 {
			first <- struct{}{}
			<-release
		}
		return 200
	})
	lc := &logCapture{}
	h := startHook(t, WebhookConfig{URL: s.url("/h"), QueueSize: 2}, lc)
	ctx := context.Background()
	h.Notify(ctx, sampleAlert("k1"))
	<-first // the worker holds k1 in flight: the queue is empty and has two places
	outs := []Outcome{h.Submit(ctx, sampleAlert("k2")), h.Submit(ctx, sampleAlert("k3")), h.Submit(ctx, sampleAlert("k4")), h.Submit(ctx, sampleAlert("k5"))}
	want := []Outcome{OutcomeQueued, OutcomeQueued, OutcomeQueueFull, OutcomeQueueFull}
	for i := range want {
		if outs[i] != want[i] {
			t.Errorf("submit %d = %s, want %s", i+2, outs[i], want[i])
		}
	}
	st := h.Stats()
	if st.Dropped != 2 || st.ByKind[KindJobStale].Dropped != 2 || st.QueueLen != 2 || st.QueueSize != 2 {
		t.Errorf("stats = %+v", st)
	}
	close(release)
	waitFor(t, "the three that were kept", 5*time.Second, func() bool { return s.count() == 3 })
	time.Sleep(50 * time.Millisecond)
	var keys []string
	for _, r := range s.all() {
		var b struct{ Key string }
		_ = json.Unmarshal(r.Body, &b)
		keys = append(keys, b.Key)
	}
	if strings.Join(keys, ",") != "k1,k2,k3" {
		t.Errorf("the receiver got %v, want k1,k2,k3 (the OLDEST are kept)", keys)
	}
	if n := len(lc.withMsg(t, "alert dropped: the delivery queue is full")); n != 2 {
		t.Errorf("%d drop lines, want 2", n)
	}
	// a dropped key was never delivered, so it is not held: the same key is accepted now
	if out := h.Submit(ctx, sampleAlert("k4")); out != OutcomeQueued {
		t.Errorf("a dropped key raised again = %s, want queued", out)
	}
}

func TestWebhook_NotifyNeverBlocksEvenWhenTheReceiverIsStuckAndTheQueueIsFull(t *testing.T) {
	release := make(chan struct{})
	s := newSink(t, func(int, http.ResponseWriter, *http.Request) int {
		<-release
		return 200
	})
	defer close(release)
	h := startHook(t, WebhookConfig{URL: s.url("/h"), QueueSize: 4, Timeout: 30 * time.Second}, nil)
	start := time.Now()
	for i := 0; i < 2000; i++ {
		h.Notify(context.Background(), sampleAlert(fmt.Sprintf("k%d", i)))
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("2000 Notify calls took %s against a stuck receiver", d)
	}
	st := h.Stats()
	if st.Dropped < 1990 || st.Raised != 2000 {
		t.Errorf("stats = %+v, want most of them dropped", st)
	}
}

// ---- shutdown ---------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestWebhook_CloseDeliversWhatIsQueuedAndDropsLaterAlerts(t *testing.T) {
	s := newSink(t, nil)
	w, err := NewWebhook(WebhookConfig{URL: s.url("/h"), BackoffBase: time.Millisecond}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// queued BEFORE the worker starts: nothing is delivered yet
	for i := 0; i < 5; i++ {
		w.Notify(ctx, sampleAlert(fmt.Sprintf("early%d", i)))
	}
	time.Sleep(30 * time.Millisecond)
	if s.count() != 0 {
		t.Fatalf("%d alerts were delivered before Start", s.count())
	}
	w.Start(ctx)
	w.Start(ctx) // a second Start does nothing
	w.Close()
	if s.count() != 5 {
		t.Errorf("%d alerts delivered after Close, want the 5 that were queued", s.count())
	}
	// after Close an alert is dropped and counted, never panics, and Close again is harmless
	if out := w.Submit(ctx, sampleAlert("late")); out != OutcomeClosed {
		t.Errorf("Submit after Close = %s", out)
	}
	w.Notify(ctx, sampleAlert("later"))
	w.Close()
	if st := w.Stats(); st.Dropped != 2 || st.Delivered != 5 {
		t.Errorf("stats = %+v", st)
	}
	time.Sleep(20 * time.Millisecond)
	if s.count() != 5 {
		t.Errorf("%d requests, an alert was sent after Close", s.count())
	}
}

func TestWebhook_CloseOfAWebhookThatNeverStartedCountsWhatWasQueuedAsLost(t *testing.T) {
	s := newSink(t, nil)
	lc := &logCapture{}
	w, err := NewWebhook(WebhookConfig{URL: s.url("/h")}, lc.logger())
	if err != nil {
		t.Fatal(err)
	}
	w.Notify(context.Background(), sampleAlert("never"))
	w.Close()
	if s.count() != 0 {
		t.Error("an alert was sent by a webhook that was never started")
	}
	if st := w.Stats(); st.Failed != 1 {
		t.Errorf("stats = %+v, want the queued alert counted as failed", st)
	}
	if n := len(lc.withMsg(t, "alerts were not delivered: the notifier was closed before it was started")); n != 1 {
		t.Errorf("%d lost lines", n)
	}
}

func TestWebhook_CloseIsBoundedWhenTheReceiverNeverAnswers(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 8)
	s := newSink(t, func(int, http.ResponseWriter, *http.Request) int {
		started <- struct{}{}
		<-release
		return 200
	})
	defer close(release)
	h := startHook(t, WebhookConfig{URL: s.url("/h"), Timeout: 30 * time.Second}, nil)
	h.Notify(context.Background(), sampleAlert("hang1"))
	h.Notify(context.Background(), sampleAlert("hang2"))
	<-started
	begin := time.Now()
	h.Close()
	if d := time.Since(begin); d > 4*time.Second {
		t.Fatalf("Close took %s against a receiver that never answers, want about two seconds", d)
	}
}

func TestWebhook_TheContextOfStartEndsTheWorkerAndDeliversWhatIsQueued(t *testing.T) {
	s := newSink(t, nil)
	w, err := NewWebhook(WebhookConfig{URL: s.url("/h"), BackoffBase: time.Millisecond}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx)
	w.Notify(context.Background(), sampleAlert("a"))
	waitFor(t, "the first delivery", 5*time.Second, func() bool { return s.count() == 1 })
	cancel()
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not end when the context of Start ended")
	}
	w.Close() // returns at once: the worker is gone
}

// ---- no delivery: the log is the whole engine --------------------------------------------------------------------------------------------------------------------------------

func TestWebhook_WithNoAddressAlertsAreLoggedAtWarnOrErrorOncePerWindowAndNothingIsSent(t *testing.T) {
	lc := &logCapture{}
	clock := newClock()
	w, err := NewWebhook(WebhookConfig{Now: clock.now}, lc.logger())
	if err != nil {
		t.Fatal(err)
	}
	w.Start(context.Background()) // starts no goroutine
	ctx := context.Background()
	if w.Delivery() != DeliveryLogOnly || w.Host() != "" {
		t.Errorf("Delivery = %s, Host = %q", w.Delivery(), w.Host())
	}
	if out := w.Submit(ctx, Alert{Key: "a:1", Kind: KindJobStale, Severity: Warning, Summary: "slow"}); out != OutcomeLogged {
		t.Fatalf("Submit = %s, want logged", out)
	}
	if out := w.Submit(ctx, Alert{Key: "b:1", Kind: KindModuleDown, Severity: Critical, Summary: "down"}); out != OutcomeLogged {
		t.Fatalf("Submit = %s, want logged", out)
	}
	if out := w.Submit(ctx, Alert{Key: "a:1", Kind: KindJobStale, Severity: Warning, Summary: "slow"}); out != OutcomeDeduped {
		t.Fatalf("a repeat in the window = %s, want deduped (one log line per window)", out)
	}
	raised := lc.withMsg(t, "alert raised")
	if len(raised) != 2 {
		t.Fatalf("%d alert lines, want 2: %v", len(raised), raised)
	}
	if raised[0]["level"] != "WARN" || raised[0]["kind"] != KindJobStale || raised[0]["key"] != "a:1" || raised[0]["delivery"] != DeliveryLogOnly {
		t.Errorf("warning line = %v", raised[0])
	}
	if raised[1]["level"] != "ERROR" || raised[1]["kind"] != KindModuleDown || raised[1]["key"] != "b:1" {
		t.Errorf("critical line = %v", raised[1])
	}
	clock.advance(31 * time.Minute)
	if out := w.Submit(ctx, Alert{Key: "a:1", Kind: KindJobStale, Severity: Warning}); out != OutcomeLogged {
		t.Errorf("after the window = %s, want logged again", out)
	}
	if st := w.Stats(); st.LogOnly != 3 || st.Deduped != 1 || st.Delivered != 0 || st.Failed != 0 {
		t.Errorf("stats = %+v", st)
	}
	w.Close()
	w.Close()
	// THE CONTROL: with an address the same alert is not "logged only"
	s := newSink(t, nil)
	h := startHook(t, WebhookConfig{URL: s.url("/h")}, nil)
	if h.Delivery() != DeliveryWebhook || h.Host() == "" {
		t.Errorf("Delivery = %s, Host = %q", h.Delivery(), h.Host())
	}
}

// ---- the detail filter, end to end -------------------------------------------------------------------------------------------------------------------------------------------

func TestWebhook_OnlyNumbersBoolsShortStringsAndFlatListsLeaveTheProcess(t *testing.T) {
	s := newSink(t, nil)
	h := startHook(t, WebhookConfig{URL: s.url("/h")}, nil)
	h.Notify(context.Background(), Alert{Key: "d", Kind: KindTest, Detail: map[string]any{
		"count": 4, "ok": true, "ratio": 0.5, "id": "abc", "ids": []int{1, 2},
		"record": map[string]any{"email": "someone@example.test"}, "buffer": []byte("raw"), "long": strings.Repeat("x", 500), "nothing": nil,
	}})
	waitFor(t, "the delivery", 5*time.Second, func() bool { return s.count() == 1 })
	body := string(s.all()[0].Body)
	for _, leaked := range []string{"someone@example.test", "raw", strings.Repeat("x", 500), "record", "buffer", "nothing"} {
		if strings.Contains(body, leaked) {
			t.Errorf("the body holds %q: %s", leaked, body)
		}
	}
	for _, kept := range []string{`"count":4`, `"ok":true`, `"ratio":0.5`, `"id":"abc"`, `"ids":[1,2]`} {
		if !strings.Contains(body, kept) {
			t.Errorf("the body lacks %s: %s", kept, body)
		}
	}
	if st := h.Stats(); st.DetailDropped != 4 {
		t.Errorf("DetailDropped = %d, want 4", st.DetailDropped)
	}
}

// ---- nothing secret in a log line ----------------------------------------------------------------------------------------------------------------------------------------------

func TestWebhook_NoLogLineHoldsTheAddressTheTokenOrTheSecret(t *testing.T) {
	const pathToken, queryToken = "PATH-TOKEN-5521", "QUERY-TOKEN-8830"
	secret := runtimeSecret(t)

	// scenario 1: deliveries that succeed, retry and fail, against a receiver
	flaky := newSink(t, func(n int, _ http.ResponseWriter, _ *http.Request) int {
		switch {
		case n == 1:
			return 500
		case n <= 3:
			return 200
		}
		return 503
	})
	lc := &logCapture{}
	h := startHook(t, WebhookConfig{URL: flaky.url("/services/" + pathToken + "?token=" + queryToken), Secret: secret, Instance: "i-1"}, lc)
	h.Notify(context.Background(), sampleAlert("ok-after-retry"))
	waitFor(t, "the first delivery", 5*time.Second, func() bool { return h.Stats().Delivered == 1 })
	h.Notify(context.Background(), sampleAlert("plain-ok"))
	waitFor(t, "the second delivery", 5*time.Second, func() bool { return h.Stats().Delivered == 2 })
	h.Notify(context.Background(), sampleAlert("fails"))
	waitFor(t, "the failure", 5*time.Second, func() bool { return h.Stats().Failed == 1 })

	// scenario 2: a receiver that is not there (the connection is refused): net/http's own error names the address
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL + "/services/" + pathToken + "?token=" + queryToken
	dead.Close()
	h2 := startHook(t, WebhookConfig{URL: deadURL, Secret: secret, Retries: 1}, lc)
	h2.Notify(context.Background(), sampleAlert("refused"))
	waitFor(t, "the refused failure", 30*time.Second, func() bool { return h2.Stats().Failed == 1 })

	// scenario 3: a TLS receiver whose certificate this client does not trust: the error text of crypto/tls names the host
	tlsSrv := httptest.NewTLSServer(http.NotFoundHandler())
	defer tlsSrv.Close()
	h3 := startHook(t, WebhookConfig{URL: tlsSrv.URL + "/services/" + pathToken + "?token=" + queryToken, Secret: secret}, lc)
	h3.Notify(context.Background(), sampleAlert("untrusted"))
	waitFor(t, "the tls failure", 15*time.Second, func() bool { return h3.Stats().Failed == 1 })

	// scenario 4: a queue that overflows, and the start-up with an address that is refused
	if _, err := NewWebhook(WebhookConfig{URL: "https://ops:" + pathToken + "@hooks.example.test/" + queryToken}, lc.logger()); err == nil || strings.Contains(err.Error(), pathToken) || strings.Contains(err.Error(), queryToken) {
		t.Errorf("a refused address: error %v", err)
	}

	// the worker counts a delivery as failed BEFORE it writes the failure's log line: wait for each line the control below needs (the first runner run of the tag read the log in between and missed the tls line)
	for _, word := range []string{`"reason":"connect"`, `"reason":"tls"`, `"reason":"http_status"`} {
		w := word
		waitFor(t, "the log line "+w, 10*time.Second, func() bool { return strings.Contains(lc.String(), w) })
	}

	// what the log may hold
	all := lc.String()
	for _, secretText := range []string{pathToken, queryToken, secret, "sha256=", "Authorization", flaky.srv.URL + "/services", "/services/", "token="} {
		if strings.Contains(all, secretText) {
			t.Errorf("a log line holds %q", secretText)
		}
	}
	// THE CONTROL: the capture sees the host (it is logged on purpose, once, at start-up) and the failure words, so a log that held the address would have been caught
	host := strings.TrimPrefix(flaky.srv.URL, "http://")
	if !strings.Contains(all, host) {
		t.Errorf("the capture did not see the host %s: it cannot prove anything", host)
	}
	for _, word := range []string{`"reason":"connect"`, `"reason":"tls"`, `"reason":"http_status"`} {
		if !strings.Contains(all, word) {
			t.Errorf("the log has no %s line", word)
		}
	}
}

func TestWebhookConfig_PrintsWithoutTheAddressOrTheSecretForEveryVerb(t *testing.T) {
	secret := runtimeSecret(t)
	c := WebhookConfig{URL: "https://hooks.example.test/services/ADDRESS-TOKEN-1", Secret: secret, Instance: "i-1"}
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	log.Info("cfg", "config", c, "ptr", &c)
	outs := []string{
		fmt.Sprint(c), fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c), fmt.Sprintf("%s", c), fmt.Sprintf("%d", c), fmt.Sprintf("%x", c), fmt.Sprintf("%v", &c), buf.String(),
	}
	for i, o := range outs {
		if strings.Contains(o, "ADDRESS-TOKEN-1") || strings.Contains(o, secret) || strings.Contains(o, "hooks.example.test") {
			t.Errorf("rendering %d holds the address or the secret: %s", i, o)
		}
		if !strings.Contains(o, "[set]") {
			t.Errorf("rendering %d does not say the address and the secret are set: %s", i, o)
		}
	}
	// the control: an empty config says unset
	if s := (WebhookConfig{}).String(); !strings.Contains(s, "[unset]") {
		t.Errorf("an empty config renders as %s", s)
	}
}

// ---- construction ------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestNewWebhook_RefusesWhatIsWrongWithAFixedSentenceNeverTheValue(t *testing.T) {
	secret := runtimeSecret(t)
	cases := []struct {
		name string
		cfg  WebhookConfig
		want error
	}{
		{"an address with credentials", WebhookConfig{URL: "https://u:p@hooks.example.test/x"}, ErrURLCredentials},
		{"plain http to a public name", WebhookConfig{URL: "http://hooks.example.com/x"}, ErrURLPlainHTTP},
		{"a secret with no address", WebhookConfig{Secret: secret}, ErrSecretWithoutURL},
		{"a short secret", WebhookConfig{URL: "https://hooks.example.test/x", Secret: "short"}, ErrSecretShape},
		{"a secret with a space", WebhookConfig{URL: "https://hooks.example.test/x", Secret: strings.Repeat("a", 40) + " b"}, ErrSecretShape},
		{"a window over a day", WebhookConfig{DedupeWindow: 25 * time.Hour}, ErrConfigRange},
		{"a negative window", WebhookConfig{DedupeWindow: -time.Second}, ErrConfigRange},
		{"a timeout over a minute", WebhookConfig{Timeout: 2 * time.Minute}, ErrConfigRange},
		{"a queue of a million", WebhookConfig{QueueSize: 1_000_000}, ErrConfigRange},
		{"a negative queue", WebhookConfig{QueueSize: -1}, ErrConfigRange},
		{"seven retries", WebhookConfig{Retries: 7}, ErrConfigRange},
	}
	for _, c := range cases {
		_, err := NewWebhook(c.cfg, nil)
		if err != c.want {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
		if err != nil && (strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "hooks.example")) {
			t.Errorf("%s: the error holds the value: %v", c.name, err)
		}
	}
	// the controls: the edges that are allowed
	for _, ok := range []WebhookConfig{
		{}, {URL: "https://hooks.example.test/x", Secret: secret}, {DedupeWindow: 24 * time.Hour, Timeout: time.Minute, QueueSize: MaxQueueSize, Retries: MaxRetries}, {Retries: -1},
	} {
		if _, err := NewWebhook(ok, nil); err != nil {
			t.Errorf("%v was refused: %v", ok, err)
		}
	}
	if !ValidSecret(strings.Repeat("a", MinSecretBytes)) || ValidSecret(strings.Repeat("a", MinSecretBytes-1)) || ValidSecret(strings.Repeat("a", MaxSecretBytes+1)) || !ValidSecret(strings.Repeat("a", MaxSecretBytes)) {
		t.Error("ValidSecret bounds are not 32 to 256")
	}
}

// ---- never panics, never blocks, is safe to share ----------------------------------------------------------------------------------------------------------------------

func TestWebhook_NotifyNeverPanicsOnAnythingItIsGiven(t *testing.T) {
	var nilHook *Webhook
	nilHook.Notify(context.Background(), Alert{Kind: KindTest})
	nilHook.Start(context.Background())
	nilHook.Close()
	if nilHook.Delivery() != DeliveryLogOnly || nilHook.Stats().ByKind == nil || nilHook.Host() != "" {
		t.Error("a nil Webhook is not harmless")
	}
	s := newSink(t, nil)
	h := startHook(t, WebhookConfig{URL: s.url("/h")}, nil)
	//nolint:staticcheck // a nil context is the point of the case
	h.Notify(nil, Alert{})
	h.Notify(context.Background(), Alert{Kind: "not-on-the-list", Key: strings.Repeat("k", 5000), Summary: strings.Repeat("s\n", 5000), Severity: "x", Detail: map[string]any{"a": make(chan int), "b": func() {}, "c": map[string]any{"d": 1}}})
	waitFor(t, "both deliveries", 5*time.Second, func() bool { return s.count() == 2 })
	var b struct {
		Key, Summary, Kind string
	}
	_ = json.Unmarshal(s.all()[1].Body, &b)
	if len(b.Key) > maxKeyBytes+3 || len(b.Summary) > maxSummaryChars+3 || strings.Contains(b.Summary, "\n") {
		t.Errorf("an alert's own text is not bounded: key %d bytes, summary %d bytes", len(b.Key), len(b.Summary))
	}
	if st := h.Stats(); st.ByKind["other"].Raised != 2 {
		t.Errorf("a kind that is not on the list is counted under other: %+v", st.ByKind)
	}
}

func TestWebhook_ConcurrentSubmitsAreCountedExactlyOnce(t *testing.T) {
	s := newSink(t, nil)
	h := startHook(t, WebhookConfig{URL: s.url("/h"), QueueSize: 16}, nil)
	var wg sync.WaitGroup
	const n = 400
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.Notify(context.Background(), sampleAlert(fmt.Sprintf("k%d", i%40)))
			_ = h.Stats()
		}()
	}
	wg.Wait()
	st := h.Stats()
	if st.Raised+st.Deduped != n {
		t.Errorf("raised %d + deduped %d != %d submitted (dropped %d are counted inside raised)", st.Raised, st.Deduped, n, st.Dropped)
	}
	waitFor(t, "the queue to empty", 10*time.Second, func() bool { return h.Stats().QueueLen == 0 })
}

// the sink answers on a real socket, so make sure the test server itself is on the loopback the address rules allow
func TestTheTestServersAreOnTheLoopback(t *testing.T) {
	s := newSink(t, nil)
	host := strings.TrimPrefix(s.srv.URL, "http://")
	h, _, err := net.SplitHostPort(host)
	if err != nil || net.ParseIP(h) == nil || !net.ParseIP(h).IsLoopback() {
		t.Fatalf("test server at %s is not on the loopback", host)
	}
	if _, err := ParseWebhookURL(s.srv.URL + "/x"); err != nil {
		t.Fatalf("the loopback test server's address is refused by the rules: %v", err)
	}
}
