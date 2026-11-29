package app

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
)

// THE SECURITY WIRING (security.go; Phase 8, chunk B4): the dials reach every consumer. The packages each prove their own limit with a fake clock and a fake behind them; what only the whole service can prove is
// that app.Run hands the limiter, the client-address reader and the HSTS flag to the session routes, the job API, the admin API, the unsubscribe endpoint and the header middleware. The rates are two a minute,
// the peer is a trusted proxy (the test's own address) and every "client" is an X-Forwarded-For value, so a wire that is missing shows as a request that is not limited, or as one client using up another's.

func securityEnv(t *testing.T, more map[string]string) map[string]string {
	t.Helper()
	return merge(webEnv(t, builtApp(t)), merge(map[string]string{
		config.VarJWTSecret:              randomSecret(t),
		config.VarTrustedProxies:         "127.0.0.1, ::1",
		config.VarUnsubscribeSecret:      strings.Repeat("review-secret-", 4),
		config.VarPublicBaseURL:          "https://app.example.test",
		config.VarRateAPIAnonPerMinuteIP: "2",
		config.VarRateSessionPerMinuteIP: "2",
		config.VarUnsubscribeRatePerMin:  "2",
		config.VarHSTS:                   "on",
		config.VarRateLoginPerMinuteIP:   "2",
		config.VarRateRefreshPerMinuteIP: "2",
	}, more))
}

// as sends one request as the given client (an X-Forwarded-For value from the trusted peer; "" sends none).
func as(t *testing.T, addr, client, method, path, body string) (int, http.Header) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r, err := http.NewRequest(method, "http://"+addr+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if client != "" {
		r.Header.Set("X-Forwarded-For", client)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header
}

func TestRun_TheSecurityDialsReachTheHeadersTheEndpointTheAPIsAndTheSessionRoutes(t *testing.T) {
	r := startApp(t, securityEnv(t, nil))
	wrong := "/u/" + strings.Repeat("A", 54) // a token that is wrong in every way: the endpoint answers its own 404 page without the database

	// the header middleware and HSTS (PLATFORM_HSTS=on)
	if code, h := as(t, r.addr, "", "GET", "/healthz", ""); code != 200 || h.Get("Strict-Transport-Security") != "max-age=31536000; includeSubDomains" || h.Get("X-Frame-Options") != "DENY" || h.Get("Cross-Origin-Opener-Policy") != "same-origin" || h.Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
		t.Errorf("/healthz = %d with headers %v", code, h)
	}

	// the unsubscribe endpoint: two a minute for EACH client behind the trusted proxy (the forwarded address is read), the third of one client is a 429 and the next client is not
	for i := 1; i <= 2; i++ {
		if code, _ := as(t, r.addr, "198.51.100.1", "GET", wrong, ""); code != 404 {
			t.Fatalf("recipient one, request %d = %d, want the endpoint's own 404", i, code)
		}
	}
	if code, h := as(t, r.addr, "198.51.100.1", "GET", wrong, ""); code != 429 || h.Get("Retry-After") == "" {
		t.Errorf("recipient one's third request = %d (Retry-After %q), want 429", code, h.Get("Retry-After"))
	}
	if code, _ := as(t, r.addr, "198.51.100.2", "GET", wrong, ""); code != 404 {
		t.Errorf("recipient two was limited by recipient one: %d (the unsubscribe endpoint is not reading the forwarded address)", code)
	}

	// the job API: requests that authentication refuses are counted per client address, the third is a 429 instead of the 401
	for i := 1; i <= 2; i++ {
		if code, _ := as(t, r.addr, "198.51.100.3", "GET", "/v1/jobs", ""); code != 401 {
			t.Fatalf("a refused job API request %d = %d, want 401", i, code)
		}
	}
	if code, _ := as(t, r.addr, "198.51.100.3", "GET", "/v1/jobs", ""); code != 429 {
		t.Errorf("the third refused job API request = %d, want 429 (the job API has no limiter)", code)
	}
	// the admin API has the same limiter in its own class of refusals (its own client here, so the job API's count is not what is seen)
	for i := 1; i <= 2; i++ {
		if code, _ := as(t, r.addr, "198.51.100.4", "GET", "/v1/admin/me", ""); code != 401 {
			t.Fatalf("a refused admin API request %d = %d, want 401", i, code)
		}
	}
	if code, _ := as(t, r.addr, "198.51.100.4", "GET", "/v1/admin/me", ""); code != 429 {
		t.Errorf("the third refused admin API request = %d, want 429 (the admin API has no limiter)", code)
	}

	// the session routes: two a minute for each client on the routes that share the session allowance (a recovery request is always a 202 until the limit)
	forgot := `{"email":"someone@example.test"}`
	for i := 1; i <= 2; i++ {
		if code, _ := as(t, r.addr, "198.51.100.5", "POST", "/session/forgot", forgot); code != 202 {
			t.Fatalf("recovery request %d = %d, want 202", i, code)
		}
	}
	if code, h := as(t, r.addr, "198.51.100.5", "POST", "/session/forgot", forgot); code != 429 || h.Get("Retry-After") == "" {
		t.Errorf("the third recovery request = %d (Retry-After %q), want 429 (the session routes have no limiter)", code, h.Get("Retry-After"))
	}
	if code, _ := as(t, r.addr, "198.51.100.6", "POST", "/session/forgot", forgot); code != 202 {
		t.Errorf("another client's recovery request = %d, want 202", code)
	}
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
}

func TestRun_WithTheLimiterSwitchedOffNothingButTheUnsubscribeEndpointIsLimitedAndTheHeadersStay(t *testing.T) {
	r := startApp(t, securityEnv(t, map[string]string{config.VarRateLimitEnabled: "false", config.VarHSTS: "off"}))
	for i := 0; i < 8; i++ {
		if code, _ := as(t, r.addr, "198.51.100.3", "GET", "/v1/jobs", ""); code != 401 {
			t.Fatalf("a refused job API request %d = %d with the limiter off, want 401", i+1, code)
		}
		if code, _ := as(t, r.addr, "198.51.100.5", "POST", "/session/forgot", `{"email":"someone@example.test"}`); code != 202 {
			t.Fatalf("recovery request %d = %d with the limiter off, want 202", i+1, code)
		}
	}
	// the public unsubscribe endpoint keeps its own limit (it is a write that needs no credential)
	limited := 0
	for i := 0; i < 8; i++ {
		if code, _ := as(t, r.addr, "198.51.100.1", "GET", "/u/"+strings.Repeat("A", 54), ""); code == 429 {
			limited++
		}
	}
	if limited == 0 {
		t.Error("the unsubscribe endpoint was not limited with the limiter off")
	}
	// the headers have no switch, and HSTS is off because the dial says so
	code, h := as(t, r.addr, "", "GET", "/healthz", "")
	if code != 200 || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Strict-Transport-Security") != "" {
		t.Errorf("/healthz with the limiter off: %d %v", code, h)
	}
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
}
