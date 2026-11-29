package breakglass

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// THE PROBE AGAINST A SIMULATION OF MODULE 3'S ROUTER. The signal the probe reads (a GET of the reveal route is 405 `method_not_allowed` when the route is mounted and 404 `not_found` when it is not, in both
// cases before the operator key is looked at) is a property of module 3's code and of Go's mux. The simulation below is built the way module 3 builds its admin handler (services/control/internal/adminapi/
// server.go and method_dispatch.go: a Go 1.22 method-and-path mux whose routes are wrapped in the operator-key check, a method-stripped twin of the mux, and a wrapper that asks the mux first and answers a
// mismatch itself), so these tests exercise the SAME routing behaviour with the toolchain this repository builds with; module 3's own test (breakglass_nodb_test.go, TestBreakGlass_RouteExistsOnlyWithTheFlag)
// holds the real thing, and the harness builds the real module 3 from tools/modules.lock.

const (
	simOwnerKey  = "operator-key-of-the-simulated-module-3"
	simEnvelope  = `{"error":{"code":"%s","message":"fixed sentence","request_id":"req_0123456789abcdef0123456789abcdef"}}`
	zeroAccount  = "00000000-0000-0000-0000-000000000000"
	revealMarker = "REVEALED-CREDENTIAL-MARKER"
)

func envelope(code string) string { return strings.Replace(simEnvelope, "%s", code, 1) }

// sim is module 3's admin handler, with the break-glass route mounted or not.
type sim struct {
	srv     *httptest.Server
	reveals atomic.Int64 // how many times the reveal handler ran: it must stay 0 for anything the probe sends
	mu      sync.Mutex
	seen    []seenRequest
}

func newSim(t *testing.T, mounted bool) *sim {
	t.Helper()
	s := &sim{}
	type route struct {
		method, pattern string
		h               http.HandlerFunc
	}
	plain := func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 200, `{"ok":true}`) }
	routes := []route{
		{"POST", "/v1/admin/accounts", plain},
		{"GET", "/v1/admin/accounts", plain},
		{"GET", "/v1/admin/accounts/{id}", plain},
		{"PATCH", "/v1/admin/accounts/{id}", plain},
		{"DELETE", "/v1/admin/accounts/{id}", plain},
		{"GET", "/v1/admin/accounts/{id}/events", plain},
		{"POST", "/v1/admin/accounts/{id}/pause", plain},
		{"GET", "/v1/admin/health", plain},
		{"GET", "/v1/admin/users/{id}/suspension", plain},
	}
	if mounted {
		routes = append(routes, route{"POST", "/v1/admin/accounts/{id}/break-glass", func(w http.ResponseWriter, _ *http.Request) {
			s.reveals.Add(1)
			jsonReply(w, 200, `{"smtp_secret":"`+revealMarker+`"}`)
		}})
	}
	requireAuth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+simOwnerKey {
				jsonReply(w, 401, envelope("unauthenticated"))
				return
			}
			next(w, r)
		}
	}
	mux := http.NewServeMux()
	shape := http.NewServeMux()
	allow := map[string][]string{}
	for _, r := range routes {
		mux.HandleFunc(r.method+" "+r.pattern, requireAuth(r.h))
		allow[r.pattern] = append(allow[r.pattern], r.method)
	}
	for p := range allow {
		shape.HandleFunc(p, func(http.ResponseWriter, *http.Request) {})
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		if _, pattern := shape.Handler(r); pattern != "" {
			w.Header().Set("Allow", strings.Join(allow[pattern], ", "))
			jsonReply(w, 405, envelope("method_not_allowed"))
			return
		}
		jsonReply(w, 404, envelope("not_found"))
	})
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.seen = append(s.seen, seenRequest{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), string(b)})
		s.mu.Unlock()
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *sim) requests() []seenRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]seenRequest(nil), s.seen...)
}

func newProbe(t *testing.T, url string, opts modclient.Options) *Probe {
	t.Helper()
	p, err := NewProbe(url, config.Secret(simOwnerKey), nil, opts)
	if err != nil {
		t.Fatalf("NewProbe: %v", err)
	}
	return p
}

func TestProbe_OnWhenTheRouteIsMountedAndOffWhenItIsNot(t *testing.T) {
	on, off := newSim(t, true), newSim(t, false)
	if got := newProbe(t, on.srv.URL, modclient.Options{}).Probe(context.Background()); got.State != StateOn || got.Status != 405 || got.Reason != "" {
		t.Errorf("a mounted route read as %+v, want on (405)", got)
	}
	if got := newProbe(t, off.srv.URL, modclient.Options{}).Probe(context.Background()); got.State != StateOff || got.Status != 404 || got.Reason != "" {
		t.Errorf("an unmounted route read as %+v, want off (404)", got)
	}
}

func TestProbe_IsReadOnlyAnonymousAndNeverReachesTheRevealHandler(t *testing.T) {
	on, off := newSim(t, true), newSim(t, false)
	for _, s := range []*sim{on, off} {
		p := newProbe(t, s.srv.URL, modclient.Options{Retries: 3})
		for i := 0; i < 3; i++ {
			p.Probe(context.Background())
		}
		reqs := s.requests()
		if len(reqs) != 3 {
			t.Fatalf("%d requests for 3 probes (a probe is one request, and a failed one is not retried)", len(reqs))
		}
		for _, r := range reqs {
			if r.Method != http.MethodGet || r.Path != ProbePath {
				t.Errorf("the probe sent %s %s", r.Method, r.Path)
			}
			if r.Auth != "" {
				t.Errorf("the probe sent an Authorization header (%d bytes): the operator key is never put on a question", len(r.Auth))
			}
			if r.Body != "" || r.ContentType != "" {
				t.Errorf("the probe sent a body %q (%q)", r.Body, r.ContentType)
			}
		}
		if s.reveals.Load() != 0 {
			t.Errorf("the reveal handler ran %d time(s) for probes", s.reveals.Load())
		}
	}
	// THE CONTROLS: the counter sees a reveal. The same route, asked with the right method and the key, reaches the handler (so a probe that sent a POST would have been caught above), and without
	// the key it is refused before the handler, which is why a GET needs no key to be answered 405 but a POST does.
	post := func(auth string) int {
		req, _ := http.NewRequest(http.MethodPost, on.srv.URL+ProbePath, strings.NewReader("{}"))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if post("") != 401 || on.reveals.Load() != 0 {
		t.Errorf("a POST with no key must be refused before the handler")
	}
	if post("Bearer "+simOwnerKey) != 200 || on.reveals.Load() != 1 {
		t.Errorf("control: a POST with the key must reach the reveal handler (reveals = %d)", on.reveals.Load())
	}
	// and an unmounted route is 404 for the very same POST: the route is absent, not refusing
	req, _ := http.NewRequest(http.MethodPost, off.srv.URL+ProbePath, strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+simOwnerKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 404 || off.reveals.Load() != 0 {
		t.Errorf("POST to the unmounted route = %d", resp.StatusCode)
	}
}

func TestProbe_AsksTheRouteThatTheRevealPosts(t *testing.T) {
	f := newFakeM3(t, func(w http.ResponseWriter, _ *http.Request, _ int) { jsonReply(w, 404, envNotFound) })
	m := f.client(t, modclient.Options{})
	_, _ = m.Reveal(context.Background(), zeroAccount, RevealIn{Reason: "abc", RequestedBy: "n", RequestedByID: zeroAccount})
	seen := f.seen()
	if len(seen) != 1 || seen[0].Method != http.MethodPost || seen[0].Path != ProbePath {
		t.Errorf("Reveal sent %+v, the probe asks GET %q: they must be the same route", seen, ProbePath)
	}
}

func TestProbe_EverythingThatIsNotModule3sOwnAnswerIsUnknownAndNeverOff(t *testing.T) {
	const bareText = "404 page not found\n"
	cases := []struct {
		name   string
		serve  func(w http.ResponseWriter, r *http.Request)
		want   State
		reason string
		status int
	}{
		// the two answers that mean something
		{"405 with module 3's envelope", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 405, envelope("method_not_allowed")) }, StateOn, "", 405},
		{"404 with module 3's envelope", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 404, envelope("not_found")) }, StateOff, "", 404},
		// everything else is unknown
		{"404 that is plain text (a proxy, a wrong address)", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(404)
			_, _ = io.WriteString(w, bareText)
		}, StateUnknown, ReasonProbeContract, 404},
		{"405 that is plain text", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(405)
			_, _ = io.WriteString(w, "method not allowed")
		}, StateUnknown, ReasonProbeContract, 405},
		{"404 with an envelope of another code", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 404, envelope("forbidden")) }, StateUnknown, ReasonProbeContract, 404},
		{"405 with an envelope of another code", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 405, envelope("not_found")) }, StateUnknown, ReasonProbeContract, 405},
		{"404 with a malformed envelope", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 404, `{"error":"nope"}`) }, StateUnknown, ReasonProbeContract, 404},
		{"404 with JSON that is no envelope", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 404, `{"hello":"world"}`) }, StateUnknown, ReasonProbeContract, 404},
		{"401 (not module 3's answer to a GET of this route)", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 401, envelope("unauthenticated")) }, StateUnknown, ReasonProbeRefused, 401},
		{"403", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 403, envelope("forbidden")) }, StateUnknown, ReasonProbeRefused, 403},
		{"429", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 429, envelope("rate_limited")) }, StateUnknown, ReasonProbeUnavailable, 429},
		{"500", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 500, envelope("internal_error")) }, StateUnknown, ReasonProbeInternal, 500},
		{"502", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502) }, StateUnknown, ReasonProbeUnavailable, 502},
		{"503 not ready", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 503, envelope("unavailable")) }, StateUnknown, ReasonProbeUnavailable, 503},
		{"503 paused", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 503, envelope("paused")) }, StateUnknown, ReasonProbeUnavailable, 503},
		{"200 with JSON", func(w http.ResponseWriter, _ *http.Request) { jsonReply(w, 200, `{"smtp_secret":"x"}`) }, StateUnknown, ReasonProbeContract, 200},
		{"204", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, StateUnknown, ReasonProbeContract, 204},
	}
	for _, c := range cases {
		f := newFakeM3(t, func(w http.ResponseWriter, r *http.Request, _ int) { c.serve(w, r) })
		got := newProbe(t, f.srv.URL, modclient.Options{}).Probe(context.Background())
		if got.State != c.want || got.Reason != c.reason {
			t.Errorf("%s: read as %+v, want state %s reason %q", c.name, got, c.want, c.reason)
		}
		if c.status != 0 && got.Status != c.status && !(c.status == 204 && got.Status == 204) {
			t.Errorf("%s: status %d, want %d", c.name, got.Status, c.status)
		}
		if len(f.seen()) != 1 {
			t.Errorf("%s: %d requests, want 1", c.name, len(f.seen()))
		}
	}
}

func TestProbe_AModuleThatCannotBeReachedOrNeverAnswersIsUnknown(t *testing.T) {
	// refused: a server that was there and is gone
	gone := httptest.NewServer(http.NotFoundHandler())
	url := gone.URL
	gone.Close()
	if got := newProbe(t, url, modclient.Options{}).Probe(context.Background()); got.State != StateUnknown || got.Reason != ReasonProbeUnavailable || got.Status != 0 {
		t.Errorf("a refused connection read as %+v", got)
	}
	// a module that takes the request and never answers: bounded by the module timeout
	release := make(chan struct{})
	slow := newFakeM3(t, func(http.ResponseWriter, *http.Request, int) { <-release })
	defer close(release)
	start := time.Now()
	got := newProbe(t, slow.srv.URL, modclient.Options{Timeout: 150 * time.Millisecond}).Probe(context.Background())
	if got.State != StateUnknown || got.Reason != ReasonProbeTimeout {
		t.Errorf("a module that never answers read as %+v", got)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the probe took %s against a module that never answers", d)
	}
	// a canceled context is unknown too
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := newProbe(t, slow.srv.URL, modclient.Options{}).Probe(ctx); got.State != StateUnknown || got.Reason != ReasonProbeUnavailable {
		t.Errorf("a canceled probe read as %+v", got)
	}
	// the control of all three: a module that answers is read
	if got := newProbe(t, newSim(t, false).srv.URL, modclient.Options{}).Probe(context.Background()); got.State != StateOff {
		t.Errorf("control: %+v", got)
	}
}

func TestProbe_ARedirectIsNeverFollowed(t *testing.T) {
	target := newSim(t, true)
	redirector := newFakeM3(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Location", target.srv.URL+ProbePath)
		w.WriteHeader(307)
	})
	got := newProbe(t, redirector.srv.URL, modclient.Options{}).Probe(context.Background())
	if got.State != StateUnknown || got.Reason != ReasonProbeContract {
		t.Errorf("a redirect read as %+v, want unknown", got)
	}
	if n := len(target.requests()); n != 0 {
		t.Errorf("the redirect was followed: the target saw %d request(s)", n)
	}
}

func TestNewProbe_RefusesWhatModclientRefusesAndSaysNothingOfTheValue(t *testing.T) {
	for _, c := range []struct{ url, token string }{
		{"https://user:pw@m3.example.test/", simOwnerKey},
		{"ftp://m3.example.test/", simOwnerKey},
		{"https://m3.example.test/", ""},
		{"https://m3.example.test/", "has a space"},
	} {
		_, err := NewProbe(c.url, config.Secret(c.token), nil, modclient.Options{})
		if err == nil {
			t.Errorf("NewProbe(%q, token of %d bytes) was accepted", "…", len(c.token))
			continue
		}
		if strings.Contains(err.Error(), "m3.example") || strings.Contains(err.Error(), "pw") || (c.token != "" && strings.Contains(err.Error(), c.token)) {
			t.Errorf("the error holds the value: %v", err)
		}
	}
	var nilProbe *Probe
	if got := nilProbe.Probe(context.Background()); got.State != StateUnknown {
		t.Errorf("a nil probe read as %+v", got)
	}
}
