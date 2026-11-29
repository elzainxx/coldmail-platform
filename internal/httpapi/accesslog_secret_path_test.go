package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The public unsubscribe routes carry a per-recipient token in the PATH (/u/{token}, internal/unsubscribe/endpoint). Since Phase 8 (chunk B2) the access log records the ROUTE PATTERN the mux matched and never the
// path, so the token cannot be in the log whatever route took the request, or none. The control in each test is a path that is NOT secret: it is not logged either (the log says `GET /v1/thing/{id}`), and the
// pattern is: the log does say which route was served.

func TestAccessLog_TheTokenOfAnUnsubscribePathNeverReachesTheLogWhateverTookTheRequest(t *testing.T) {
	const canary = "TOKEN-CANARY-7714"
	e := mounted(t, func(m *http.ServeMux) {
		m.HandleFunc("/u/{token...}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		m.HandleFunc("GET /v1/thing/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	})
	for _, p := range []string{"/u/" + canary, "/u/" + canary + "/more", "/u/", "/u/%41" + canary, "//u/" + canary, "/./u/" + canary, "/x/../u/" + canary} {
		rec := e.do(http.MethodGet, p+"?q="+canary)
		if rec.Code != http.StatusNoContent && rec.Code/100 != 3 {
			t.Fatalf("GET %s = %d, want the mounted route's 204 (or the mux's redirect to it)", p, rec.Code)
		}
	}
	// a request no route takes is the catch-all's 404 and is kept out of the log just the same (an unmounted service still must not log a token)
	bare := mounted(t, nil)
	if rec := bare.do(http.MethodGet, "/u/"+canary); rec.Code != http.StatusNotFound {
		t.Fatalf("an unmounted /u/ = %d, want 404", rec.Code)
	}
	for name, logs := range map[string]string{"mounted": e.logs.String(), "unmounted": bare.logs.String()} {
		if strings.Contains(logs, canary) || strings.Contains(logs, "%41") {
			t.Fatalf("%s: the access log holds the token:\n%s", name, logs)
		}
		if strings.Contains(logs, `"path"`) {
			t.Fatalf("%s: the access log has a path attribute:\n%s", name, logs)
		}
	}
	if !strings.Contains(e.logs.String(), `"route":"/u/{token...}"`) || !strings.Contains(bare.logs.String(), `"route":"/"`) {
		t.Fatalf("the access log does not name the routes:\n%s\n%s", e.logs.String(), bare.logs.String())
	}
	// the control: an ordinary id in an ordinary path is not logged either, and the route is
	if rec := e.do(http.MethodGet, "/v1/thing/ID-CANARY-3302"); rec.Code != http.StatusNoContent {
		t.Fatalf("control request = %d", rec.Code)
	}
	if strings.Contains(e.logs.String(), "ID-CANARY-3302") || !strings.Contains(e.logs.String(), `"route":"GET /v1/thing/{id}"`) {
		t.Fatalf("control failed: the access log does not hold the route and nothing of the path:\n%s", e.logs.String())
	}
}

func TestRouteLabel_IsAClosedSetOfPatternsAndNeverALiteralOfAnUnsubscribePath(t *testing.T) {
	label := func(pattern string) string {
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		r.Pattern = pattern
		return routeLabel(r)
	}
	for in, want := range map[string]string{
		"":                             RouteUnmatched,
		"/":                            "/",
		"GET /v1/jobs/{id}":            "GET /v1/jobs/{id}",
		"POST /session/mfa/verify":     "POST /session/mfa/verify",
		"/u/{token}":                   "/u/{token}",
		"/u/{token...}":                "/u/{token...}",
		"GET /u/{token}":               "GET /u/{token}",
		"/u/SECRET-TOKEN":              "/u/[token]",
		"/u/":                          "/u/[token]",
		"GET /u/abc/def":               "/u/[token]",
		"/healthz":                     "/healthz",
		"/with space and \"quote\"":    RouteOther,
		"/new\nline":                   RouteOther,
		"/café":                        RouteOther,
		"/" + strings.Repeat("a", 200): RouteOther,
	} {
		if got := label(in); got != want {
			t.Errorf("routeLabel(pattern %q) = %q, want %q", in, got, want)
		}
	}
}

func TestStatusClass_IsOneOfSixWords(t *testing.T) {
	for in, want := range map[int]string{100: "1xx", 200: "2xx", 204: "2xx", 301: "3xx", 404: "4xx", 429: "4xx", 500: "5xx", 599: "5xx", 0: "other", 99: "other", 600: "other", -1: "other"} {
		if got := StatusClass(in); got != want {
			t.Errorf("StatusClass(%d) = %q, want %q", in, got, want)
		}
	}
}
