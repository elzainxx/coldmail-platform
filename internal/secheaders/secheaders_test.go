package secheaders

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func run(h http.Handler, c Config) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	Middleware(c)(h).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	return w
}

func TestMiddleware_SetsEveryDefaultBeforeTheHandlerAndTheHandlerMayReplaceOne(t *testing.T) {
	var seenByHandler http.Header
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seenByHandler = w.Header().Clone()
		w.Header().Set("Referrer-Policy", "no-referrer") // a page that carries a token in its address
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		_, _ = io.WriteString(w, "x")
	})
	w := run(h, Config{})
	for k, v := range Defaults(Config{}) { // every default was already there when the handler began
		if seenByHandler.Get(k) != v {
			t.Errorf("when the handler began %s = %q, want %q", k, seenByHandler.Get(k), v)
		}
	}
	if len(Defaults(Config{})) != 8 {
		t.Errorf("%d default headers, want 8 (nosniff, frame, CSP, referrer, COOP, CORP, permissions, cache)", len(Defaults(Config{})))
	}
	// what the handler replaced is replaced, and nothing else changed
	if got := w.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, the handler's own value should win", got)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q, the handler's own value should win", got)
	}
	if got := w.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q", got)
	}
	if v := w.Header().Get("Strict-Transport-Security"); v != "" {
		t.Errorf("HSTS %q with the dial off", v)
	}
}

func TestMiddleware_HSTSOnlyWhenTold(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	if v := run(h, Config{HSTS: false}).Header().Get("Strict-Transport-Security"); v != "" {
		t.Errorf("off: %q", v)
	}
	if v := run(h, Config{HSTS: true}).Header().Get("Strict-Transport-Security"); v != "max-age=31536000; includeSubDomains" {
		t.Errorf("on: %q", v)
	}
	if strings.Contains(HSTSValue, "preload") {
		t.Error("the HSTS value says preload")
	}
}

func TestMiddleware_NoCORSHeaderLeavesWhateverTheHandlerDoesAndTheControlSendsOne(t *testing.T) {
	setBefore := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("access-control-allow-credentials", "true") // any spelling
		w.Header().Set("Access-Control-Expose-Headers", "X-Request-Id")
		w.WriteHeader(200)
	})
	for name, h := range map[string]http.Handler{
		"before WriteHeader": setBefore,
		"before the first Write": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			_, _ = io.WriteString(w, "x")
		}),
		"a flush first": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.(http.Flusher).Flush()
		}),
	} {
		w := run(h, Config{})
		for k := range w.Header() {
			if strings.HasPrefix(strings.ToLower(k), "access-control-") {
				t.Errorf("%s: %s was sent", name, k)
			}
		}
	}
	// the control: the same handler without the middleware DOES send them
	w := httptest.NewRecorder()
	setBefore.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("control failed: the handler does not set the header, so the absence above proves nothing")
	}
	// an informational answer is not the start of the final one: a header set after a 103 and before the 200 is still stripped
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.WriteHeader(200)
	})
	if v := run(h, Config{}).Header().Get("Access-Control-Allow-Origin"); v != "" {
		t.Errorf("a header set after an informational answer was sent: %q", v)
	}
}

func TestMiddleware_TheResponseControllerStillReachesTheConnection(t *testing.T) {
	// the deadlines the API sets per request go through http.ResponseController, which needs Unwrap all the way down; over a real connection
	var deadlineErr, flushErr error
	srv := httptest.NewServer(Middleware(Config{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rc := http.NewResponseController(w)
		deadlineErr = rc.SetReadDeadline(time.Now().Add(time.Minute))
		flushErr = rc.Flush()
		_, _ = io.WriteString(w, "ok")
	})))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(bufio.NewReader(resp.Body))
	if deadlineErr != nil || flushErr != nil || string(b) != "ok" {
		t.Fatalf("SetReadDeadline: %v, Flush: %v, body %q", deadlineErr, flushErr, b)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers over a real connection: %v", resp.Header)
	}
}
