package securityreview

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/gotrue"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/session"
	"github.com/coldmail-platform/platform/internal/unsubscribe"
	"github.com/coldmail-platform/platform/internal/unsubscribe/endpoint"
	"github.com/coldmail-platform/platform/internal/webapp"
)

// THE SECURITY HEADERS ON EVERY CLASS OF RESPONSE (Docs/security-review.md, section 5). The whole service is built the way internal/app builds it (httpapi.NewHandler around a mux with the real unsubscribe
// endpoint, the real session routes, a real built-app directory, and a few routes of this test's own for the kinds of answer no real route gives on demand: a redirect, a panic, a wrong verb, a handler that
// tries to open the API to another site), and a request of every class is asked. Each answer must carry EVERY header with its EXACT value. The values are written out here in full (not read from the package
// that sets them), so that a changed value is a failure of this test until the review says so.

const (
	wantNoSniff     = "nosniff"
	wantFrame       = "DENY"
	wantCOOP        = "same-origin"
	wantCORP        = "same-origin"
	wantReferrerAPI = "strict-origin-when-cross-origin"
	wantPerms       = "accelerometer=(), bluetooth=(), camera=(), display-capture=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), midi=(), payment=(), serial=(), usb=()"
	wantCSPAPI      = "default-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	wantCSPApp      = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data:; font-src 'self'; connect-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	wantCSPUnsub    = "default-src 'none'; form-action 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'"
	wantHSTS        = "max-age=31536000; includeSubDomains"
	wantNoStore     = "no-store"
)

// the headers every class carries, by name; a class overrides the ones it must
func baseline(hsts bool) map[string]string {
	h := map[string]string{
		"X-Content-Type-Options":       wantNoSniff,
		"X-Frame-Options":              wantFrame,
		"Content-Security-Policy":      wantCSPAPI,
		"Referrer-Policy":              wantReferrerAPI,
		"Cross-Origin-Opener-Policy":   wantCOOP,
		"Cross-Origin-Resource-Policy": wantCORP,
		"Permissions-Policy":           wantPerms,
		"Cache-Control":                wantNoStore,
	}
	if hsts {
		h["Strict-Transport-Security"] = wantHSTS
	}
	return h
}

// ---- the fakes behind the real routes --------------------------------------------------------------------------------------------------------------------------------------------------------------

const unsubItem = "0f6c1a52-9b7e-4d1c-8a35-2e7b94c0d1aa"

type oneItem struct{}

func (oneItem) ItemOwner(_ context.Context, id string) (string, string, error) {
	if id == unsubItem {
		return "11111111-1111-4111-8111-111111111111", "recipient@example.test", nil
	}
	return "", "", jobs.ErrNotFound
}

type okSupp struct{}

func (okSupp) Add(context.Context, string, string) (bool, error) { return true, nil }

// downAuth is a sign-in service that is never reachable: enough for the routes whose answers are errors.
type downAuth struct{}

func (downAuth) PasswordLogin(context.Context, string, string) (gotrue.TokenSet, error) {
	return gotrue.TokenSet{}, gotrue.ErrUnavailable
}
func (downAuth) Refresh(context.Context, string) (gotrue.TokenSet, error) {
	return gotrue.TokenSet{}, gotrue.ErrUnavailable
}
func (downAuth) Logout(context.Context, string) error { return gotrue.ErrUnavailable }
func (downAuth) Recover(context.Context, string, string) error {
	return gotrue.ErrUnavailable
}
func (downAuth) UpdatePassword(context.Context, string, string) error { return gotrue.ErrUnavailable }
func (downAuth) MFAEnroll(context.Context, string) (gotrue.Enrollment, error) {
	return gotrue.Enrollment{}, gotrue.ErrUnavailable
}
func (downAuth) MFAVerify(context.Context, string, string, string) (gotrue.TokenSet, error) {
	return gotrue.TokenSet{}, gotrue.ErrUnavailable
}

type okPinger struct{}

func (okPinger) Ping(context.Context) error { return nil }

// builtApp writes a directory that looks like web/dist: an index.html, a hashed asset and one more file.
func builtApp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", `<!doctype html><html><head><script type="module" src="/assets/app-abc123.js"></script></head><body><div id="root"></div></body></html>`)
	write("assets/app-abc123.js", "console.log(1)")
	write("robots.txt", "User-agent: *\nDisallow: /\n")
	return dir
}

// stack builds the service. hsts is PLATFORM_HSTS.
func stack(t *testing.T, hsts bool) (http.Handler, string) {
	t.Helper()
	app, err := webapp.New(webapp.Options{Dir: builtApp(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	secret := []byte(strings.Repeat("review-secret-", 4))
	signer, err := unsubscribe.NewSigner(secret)
	if err != nil {
		t.Fatal(err)
	}
	ep, err := endpoint.New(endpoint.Config{Signer: signer, Items: oneItem{}, Suppressions: okSupp{}, RatePerMin: 600})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := session.New(session.Config{Auth: downAuth{}, PublicBaseURL: "https://app.example.test", MaxAge: 30 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := signer.Token(unsubItem)
	if err != nil {
		t.Fatal(err)
	}
	mount := func(mux *http.ServeMux) {
		ep.Mount(mux)
		sess.Mount(mux)
		mux.HandleFunc("GET /v1/probe/json", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true}`)
		})
		mux.HandleFunc("GET /v1/probe/csv", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/csv")
			_, _ = io.WriteString(w, "a,b\n1,2\n")
		})
		mux.HandleFunc("GET /v1/probe/redirect", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/v1/probe/json")
			w.WriteHeader(http.StatusFound)
		})
		mux.HandleFunc("GET /v1/probe/panic", func(http.ResponseWriter, *http.Request) { panic("a handler broke") })
		mux.HandleFunc("POST /v1/probe/post-only", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		// a route that tries to open the API to every other site, in the three ways a route can
		mux.HandleFunc("GET /v1/probe/cors", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "{}")
		})
		mux.HandleFunc("GET /v1/probe/cors-late", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "{}") // the answer has started: the header set now is the handler's own business, and must not be sent either
			w.Header().Set("Access-Control-Allow-Origin", "*")
		})
	}
	return httpapi.NewHandler(httpapi.Deps{Pinger: okPinger{}, ReadyTimeout: time.Second, Mount: mount, Web: app, HSTS: hsts}), tok
}

type response struct {
	status int
	header http.Header
}

func serve(h http.Handler, method, target string, mut func(*http.Request)) response {
	r := httptest.NewRequest(method, target, nil)
	r.RemoteAddr = "192.0.2.77:4000"
	if mut != nil {
		mut(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	res := w.Result()
	_, _ = io.Copy(io.Discard, res.Body)
	return response{status: res.StatusCode, header: res.Header}
}

// class is one kind of response: a request that produces it, the status it must have, and the headers that differ from the baseline.
type class struct {
	name   string
	method string
	target string
	mut    func(*http.Request)
	status int
	over   map[string]string // overrides of the baseline
}

func classes(tok string) []class {
	app := map[string]string{"Content-Security-Policy": wantCSPApp, "Referrer-Policy": "no-referrer"}
	appWith := func(cache string) map[string]string {
		m := map[string]string{"Cache-Control": cache}
		for k, v := range app {
			m[k] = v
		}
		return m
	}
	unsub := map[string]string{"Content-Security-Policy": wantCSPUnsub, "Referrer-Policy": "no-referrer", "X-Robots-Tag": "noindex"}
	post := func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }
	return []class{
		{"static asset (hashed)", "GET", "/assets/app-abc123.js", nil, 200, appWith("public, max-age=31536000, immutable")},
		{"static file (not hashed)", "GET", "/robots.txt", nil, 200, appWith("no-cache")},
		{"SPA fallback HTML", "GET", "/jobs/42/results", nil, 200, appWith(wantNoStore)},
		{"SPA root", "GET", "/", nil, 200, appWith(wantNoStore)},
		{"404 of a path the app declined", "GET", "/assets/missing.js", nil, 404, appWith(wantNoStore)},
		{"API JSON", "GET", "/v1/probe/json", nil, 200, nil},
		{"API CSV", "GET", "/v1/probe/csv", nil, 200, nil},
		{"error JSON: 404 of an unknown API path", "GET", "/v1/nothing-here", nil, 404, nil},
		{"error JSON: 405 of a wrong verb", "GET", "/v1/probe/post-only", nil, 405, nil},
		{"error JSON: 500 of a recovered panic", "GET", "/v1/probe/panic", nil, 500, nil},
		{"a CORS preflight (never answered)", "OPTIONS", "/v1/probe/json", func(r *http.Request) {
			r.Header.Set("Origin", "https://evil.example.test")
			r.Header.Set("Access-Control-Request-Method", "GET")
		}, 405, nil},
		{"redirect", "GET", "/v1/probe/redirect", nil, 302, nil},
		{"a route that sets Access-Control-Allow-Origin", "GET", "/v1/probe/cors", nil, 200, nil},
		{"a route that sets it after the answer began", "GET", "/v1/probe/cors-late", nil, 200, nil},
		{"liveness probe", "GET", "/healthz", nil, 200, nil},
		{"readiness probe", "GET", "/readyz", nil, 200, nil},
		{"session: an error answer", "POST", "/session/login", post, 415, nil},
		{"session: a cookie route that clears the cookie", "POST", "/session/refresh", func(r *http.Request) {
			r.Header.Set("Origin", "https://app.example.test")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("X-Platform-Csrf", "1")
		}, 401, nil},
		{"unsubscribe: the confirm page", "GET", "/u/" + tok, nil, 200, unsub},
		{"unsubscribe: the thank-you page", "POST", "/u/" + tok, post, 200, unsub},
		{"unsubscribe: a wrong token", "GET", "/u/" + strings.Repeat("A", 54), nil, 404, unsub},
		{"unsubscribe: a wrong verb", "PUT", "/u/" + tok, nil, 405, unsub},
	}
}

// wantFor is the full header set a class must carry.
func wantFor(c class, hsts bool) map[string]string {
	h := baseline(hsts)
	for k, v := range c.over {
		h[k] = v
	}
	return h
}

// problems says what is wrong with a response, header by header: a missing header, a wrong value, a repeated header, a header that must not be there.
func problems(res response, want map[string]string) []string {
	var out []string
	names := make([]string, 0, len(want))
	for k := range want {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		got := res.header.Values(k)
		switch {
		case len(got) == 0:
			out = append(out, k+" is missing")
		case len(got) > 1:
			out = append(out, fmt.Sprintf("%s is sent %d times", k, len(got)))
		case got[0] != want[k]:
			out = append(out, fmt.Sprintf("%s = %q, want %q", k, got[0], want[k]))
		}
	}
	if _, hsts := want["Strict-Transport-Security"]; !hsts && res.header.Get("Strict-Transport-Security") != "" {
		out = append(out, "Strict-Transport-Security is sent though it was not asked for")
	}
	for k := range res.header {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			out = append(out, k+" is sent: the platform is one origin and sends no CORS header")
		}
	}
	return out
}

func TestHeaders_EveryClassOfResponseCarriesEveryHeaderWithItsExactValue(t *testing.T) {
	for _, hsts := range []bool{false, true} {
		h, tok := stack(t, hsts)
		cs := classes(tok)
		if len(cs) < 20 {
			t.Fatalf("the table has %d classes: the instrument matched too little", len(cs))
		}
		for _, c := range cs {
			res := serve(h, c.method, c.target, c.mut)
			if res.status != c.status { // the class is the kind of answer it says it is
				t.Errorf("hsts=%v %s: %s %s answered %d, want %d", hsts, c.name, c.method, c.target, res.status, c.status)
			}
			for _, p := range problems(res, wantFor(c, hsts)) {
				t.Errorf("hsts=%v %s: %s", hsts, c.name, p)
			}
		}
	}
}

// THE CONTROLS. A handler with no middleware gets a named failure for EACH header, so removing the middleware (or one header of it) cannot pass the table above; and the HSTS dial really switches
// the one header that depends on it.
func TestHeaders_TheCheckerNamesEachMissingHeaderOfAHandlerWithoutTheMiddleware(t *testing.T) {
	bare := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	})
	res := serve(bare, "GET", "/v1/x", nil)
	got := problems(res, baseline(true))
	for name := range baseline(true) {
		found := false
		for _, p := range got {
			found = found || strings.HasPrefix(p, name+" is missing")
		}
		if !found {
			t.Errorf("a handler without the middleware did not fail for the header %s: %v", name, got)
		}
	}
	// a wrong value and a repeated header are caught too
	wrong := response{status: 200, header: http.Header{"X-Frame-Options": {"SAMEORIGIN"}, "X-Content-Type-Options": {"nosniff", "nosniff"}, "Access-Control-Allow-Origin": {"*"}}}
	all := strings.Join(problems(wrong, baseline(false)), "\n")
	for _, want := range []string{`X-Frame-Options = "SAMEORIGIN", want "DENY"`, "X-Content-Type-Options is sent 2 times", "Access-Control-Allow-Origin is sent"} {
		if !strings.Contains(all, want) {
			t.Errorf("the checker did not report %q: %s", want, all)
		}
	}
}

func TestHeaders_HSTSIsSentOnlyWhenTheOperatorSaysTLSIsInFront(t *testing.T) {
	off, tok := stack(t, false)
	on, _ := stack(t, true)
	for _, c := range classes(tok) {
		if v := serve(off, c.method, c.target, c.mut).header.Get("Strict-Transport-Security"); v != "" {
			t.Errorf("%s: HSTS %q is sent with PLATFORM_HSTS off", c.name, v)
		}
		if v := serve(on, c.method, c.target, c.mut).header.Get("Strict-Transport-Security"); v != wantHSTS {
			t.Errorf("%s: HSTS %q with PLATFORM_HSTS on, want %q", c.name, v, wantHSTS)
		}
	}
	if strings.Contains(wantHSTS, "preload") {
		t.Error("the HSTS value says preload: that is a one-way door nobody decided to go through")
	}
}

func TestHeaders_NoResponseOfAnyClassSetsAnAccessControlHeader(t *testing.T) {
	h, tok := stack(t, true)
	for _, c := range classes(tok) {
		res := serve(h, c.method, c.target, func(r *http.Request) {
			if c.mut != nil {
				c.mut(r)
			}
			r.Header.Set("Origin", "https://evil.example.test") // a cross-site caller asks for every answer
		})
		for k := range res.header {
			if strings.HasPrefix(strings.ToLower(k), "access-control-") {
				t.Errorf("%s: the response carries %s", c.name, k)
			}
		}
	}
	// the control: the route that sets the header itself DID try (so the absence above is the middleware's doing, not a route that never tried)
	probe := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.WriteHeader(200)
	})
	if v := serve(probe, "GET", "/", nil).header.Get("Access-Control-Allow-Origin"); v != "*" {
		t.Fatalf("control failed: a bare handler's header was not even sent (%q)", v)
	}
}

// What this table does NOT check (printed with the test): a response written by net/http before any handler runs (a request line it cannot parse, headers over the limit: a 400 or 431 with the connection
// closed), a response of the private metrics listener (it is a different server on a private port and says `nosniff` and `no-store` itself), and the real `deploy/Caddyfile`, which is read by its own gate.
func TestHeaders_PrintWhatTheTableDoesNotCheck(t *testing.T) {
	t.Log("NOT CHECKED: responses net/http writes before a handler runs (400, 431); the private metrics listener; the deployment bundle's Caddyfile (its own gate); browsers' actual enforcement (the CSP is judged by its text and, in CI, by the Playwright suite)")
}
