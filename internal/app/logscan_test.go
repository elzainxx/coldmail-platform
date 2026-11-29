package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/logging"
)

// THE LOG SCAN (Phase 8, chunk B2). The real service is started (app.Run: the real router with the session routes, the job API, the admin API and the public unsubscribe routes, the real logger with its redaction
// net) over a database that is not there and a sign-in service that is a fake, and is driven through the requests the brief names: a login, a refresh, an unsubscribe, an admin call, an enrolment attempt and a
// job creation, each carrying CANARY strings where a secret or a person's data would be (a password, an address, a token in a path, a cookie, a code, a body, a query string, a header, the bearer token itself).
// Everything the process logs is captured, and no canary may be in it. The scan is the part of the log's promise that a unit test can keep: the e2e stage's canary scan (tests/harness/e2e) reads the logs of the
// real stack with a real database, and is not weakened by anything here.
//
// WHAT THIS DOES NOT CHECK: the lines a real database would make (the database is down, so the stores fail at their first statement: what a store logs after a successful statement is the harness's), the lines
// of a module (modules are not started), and a secret logged under an innocent name inside a message the scan has no canary for.
//
// THE PAIRED CONTROLS: the scanner is run on a router whose handler logs a canary on purpose (the scan must find it), and on one that logs it under a secret-shaped key (the net must replace it); and the
// preconditions below fail the test when the drive did not exercise what it claims (an access line per request, request-scoped lines other than the access line, an error line from a failing store).

const (
	scanPassword  = "CANARY-pw-scancanary"
	scanEmail     = "canary-person-7731@canary.example"
	scanRefresh   = "CANARY-refresh-cookie-5b21"
	scanUnsubTok  = "CANARY-unsub-token-9c08"
	scanMFACode   = "CANARY-mfa-code-4417"
	scanEnrolCode = "CANARY-enrol-code-2299"
	scanQuery     = "CANARY-query-string-6613"
	scanHeader    = "CANARY-x-api-key-8841"
	scanCookie    = "CANARY-session-cookie-3307"
	scanRowA      = "canary-row-a-1102@canary.example"
	scanRowB      = "canary-row-b-1103@canary.example"
	scanBody      = "CANARY-body-text-7790"
	scanPath      = "CANARY-path-segment-5521"
	scanForgedID  = "CANARY-forged-request-id-1010"
)

// scanLeaks returns the canaries (by name) that appear in text.
func scanLeaks(text string, canaries map[string]string) []string {
	var out []string
	for name, c := range canaries {
		if c != "" && strings.Contains(text, c) {
			out = append(out, name)
		}
	}
	return out
}

func TestScanLeaks_TheInstrumentSeesACanaryAndSaysWhichOne(t *testing.T) {
	cs := map[string]string{"a": "CANARY-a", "b": "CANARY-b", "empty": ""}
	if got := scanLeaks("nothing here", cs); len(got) != 0 {
		t.Fatalf("a clean text leaked %v", got)
	}
	if got := scanLeaks(`{"msg":"x","note":"see CANARY-b"}`, cs); len(got) != 1 || got[0] != "b" {
		t.Fatalf("a text with one canary leaked %v", got)
	}
	if got := scanLeaks("", map[string]string{"empty": ""}); len(got) != 0 {
		t.Fatalf("an empty canary matched: %v", got)
	}
}

// scanRouter is the real middleware chain over one route that logs what its handler is told to: the control of the scan.
func scanRouter(t *testing.T, logs io.Writer, handler func(log *slog.Logger, r *http.Request)) http.Handler {
	t.Helper()
	log, err := logging.NewWith(logging.Options{Level: "debug", Format: "json", SafeKey: alertKeyShaped}, logs)
	if err != nil {
		t.Fatal(err)
	}
	return httpapi.NewHandler(httpapi.Deps{
		Logger: log, Pinger: scanPinger{}, ReadyTimeout: time.Second,
		Mount: func(m *http.ServeMux) {
			m.HandleFunc("POST /v1/oops", func(w http.ResponseWriter, r *http.Request) {
				handler(log, r)
				w.WriteHeader(http.StatusNoContent)
			})
		},
	})
}

type scanPinger struct{}

func (scanPinger) Ping(context.Context) error { return nil }

func TestScan_ARouteThatLogsACanaryOnPurposeIsCaughtAndASecretShapedKeyIsRedacted(t *testing.T) {
	canaries := map[string]string{"deliberate": "CANARY-deliberate-7007", "redacted": "CANARY-under-a-secret-key-7008"}

	var leaky syncBuffer
	h := scanRouter(t, &leaky, func(log *slog.Logger, r *http.Request) {
		log.InfoContext(r.Context(), "a careless line", "note", canaries["deliberate"]) // an innocent key: no net can see it
	})
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/oops", strings.NewReader("{}")))
	if got := scanLeaks(leaky.String(), canaries); len(got) != 1 || got[0] != "deliberate" {
		t.Fatalf("CONTROL: the scan did not catch the canary logged on purpose: %v\n%s", got, leaky.String())
	}

	var net syncBuffer
	h = scanRouter(t, &net, func(log *slog.Logger, r *http.Request) {
		log.InfoContext(r.Context(), "a careless line under a secret key", "password", canaries["redacted"], "refresh_token", canaries["redacted"])
	})
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/oops", nil))
	if got := scanLeaks(net.String(), canaries); len(got) != 0 {
		t.Fatalf("the redaction net let %v through:\n%s", got, net.String())
	}
	if !strings.Contains(net.String(), logging.RedactedText) {
		t.Fatalf("control failed: the net replaced nothing, so the absence above proves nothing:\n%s", net.String())
	}
}

func TestLogScan_NoCanaryOfAnythingTheServiceIsToldReachesItsLog(t *testing.T) {
	withSuspender(t, &fakeSuspender{}, nil)
	withTenants(t, fakeTenants{login: svcLogin, user: svcUser})
	gt, asked := fakeAuth(t) // its refusal carries the text `canary` of app_test.go in `msg`: the sign-in service's words must not be logged either
	jwt := authtest.NewHS256(t)
	token := jwt.Token(svcLogin)
	unsubSecret := randomSecret(t) + randomSecret(t) // 96 bytes

	canaries := map[string]string{
		"password": scanPassword, "email": scanEmail, "refresh cookie": scanRefresh, "unsubscribe token": scanUnsubTok, "mfa code": scanMFACode, "enrolment code": scanEnrolCode,
		"query string": scanQuery, "x-api-key header": scanHeader, "cookie": scanCookie, "row a": scanRowA, "row b": scanRowB, "body": scanBody, "path segment": scanPath, "forged request id": scanForgedID,
		"bearer token": token, "jwt secret": jwt.Secret(), "unsubscribe secret": unsubSecret, "database password": canary, "module 3 operator key": m3Canary, "sign-in service's words": canary,
	}

	env := sessionEnv(t, builtApp(t), gt.URL+"/auth/v1", map[string]string{
		config.VarJWTSecret: jwt.Secret(), config.VarJWTIssuer: authtest.Issuer, config.VarUnsubscribeSecret: unsubSecret,
		config.VarLogLevel: "debug", // every line the service can write, not only the ones at info
	})
	r := startApp(t, env)
	base := "http://" + r.addr
	walls := map[string]string{"X-Platform-Csrf": "1", "Origin": sessionPublic, "Sec-Fetch-Site": "same-origin"}
	with := func(h map[string]string, more map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range h {
			out[k] = v
		}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	json := map[string]string{"Content-Type": "application/json"}
	bearer := map[string]string{"Authorization": "Bearer " + token, "X-Api-Key": scanHeader, "Cookie": "session=" + scanCookie}

	type drive struct {
		name string
		req  sent
		// the statuses a correct service answers: the drive is meant to meet the real code paths, so a status that says the request never got there fails the test
		want []int
	}
	drives := []drive{
		{"login", sent{method: "POST", url: base + "/session/login?next=" + scanQuery, header: json, body: `{"email":"` + scanEmail + `","password":"` + scanPassword + `"}`}, []int{401}},
		{"refresh", sent{method: "POST", url: base + "/session/refresh", header: with(walls, map[string]string{"Cookie": "__Host-coldmail_rt=" + scanRefresh}), body: ""}, []int{401}},
		{"unsubscribe (GET)", sent{method: "GET", url: base + "/u/" + scanUnsubTok + "?x=" + scanQuery, header: map[string]string{"Cookie": "c=" + scanCookie}}, []int{404}},
		{"unsubscribe (one-click POST)", sent{method: "POST", url: base + "/u/" + scanUnsubTok, header: map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, body: "List-Unsubscribe=One-Click&email=" + scanEmail}, []int{404}},
		{"admin call", sent{method: "GET", url: base + "/v1/admin/me?probe=" + scanQuery, header: bearer}, []int{500}},
		{"admin write", sent{method: "POST", url: base + "/v1/admin/alerts/test", header: with(json, bearer), body: `{"reason":"` + scanBody + `"}`}, []int{500, 400, 403}},
		{"enrolment attempt", sent{method: "POST", url: base + "/session/mfa/enroll", header: with(with(json, walls), bearer), body: `{"enrolment_code":"` + scanEnrolCode + `","friendly_name":"` + scanBody + `"}`}, []int{500, 401, 403, 503}},
		{"second factor", sent{method: "POST", url: base + "/session/mfa/verify", header: with(with(json, walls), bearer), body: `{"factor_id":"0b000000-0000-4000-8000-0000000000f1","code":"` + scanMFACode + `"}`}, []int{500, 400, 401, 403, 503}},
		{"job creation", sent{method: "POST", url: base + "/v1/jobs?note=" + scanQuery, header: with(json, bearer), body: `{"module":"m1","rows":[{"email":"` + scanRowA + `"},{"email":"` + scanRowB + `"}]}`}, []int{500}},
		{"job creation (CSV)", sent{method: "POST", url: base + "/v1/jobs?module=m1", header: with(bearer, map[string]string{"Content-Type": "text/csv"}), body: "email\n" + scanRowA + "\n" + scanRowB + "\n"}, []int{500}},
		{"an unknown path", sent{method: "GET", url: base + "/" + scanPath + "/" + scanQuery, header: map[string]string{"X-Request-Id": scanForgedID}}, []int{200, 404}}, // the web app answers a page, or the 404
	}
	for _, d := range drives {
		got := doReq(t, d.req)
		ok := false
		for _, w := range d.want {
			ok = ok || got.code == w
		}
		if !ok {
			t.Errorf("%s: the answer was %d %q, want one of %v: the drive did not reach the code path it is meant to cover", d.name, got.code, got.body, d.want)
		}
		if id := got.header.Get(httpapi.RequestIDHeader); !httpapi.ValidRequestID(id) || id == scanForgedID {
			t.Errorf("%s: the response's request id is %q", d.name, id)
		}
	}
	if asked.Load() < 2 {
		t.Errorf("the sign-in service was asked %d times: the login and the refresh did not reach it", asked.Load())
	}
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}

	logs := r.logs.String()
	if leaks := scanLeaks(logs, canaries); len(leaks) != 0 {
		var offending []string
		for _, l := range strings.Split(logs, "\n") {
			for _, name := range leaks {
				if strings.Contains(l, canaries[name]) {
					offending = append(offending, name+": "+l)
				}
			}
		}
		t.Fatalf("the log holds %v:\n%s", leaks, strings.Join(offending, "\n"))
	}

	// THE PRECONDITIONS: what was scanned is what the claim is about
	lines := r.logs.lines(t)
	access := 0
	var requestScoped, errorsFromStores int
	routes := map[string]bool{}
	for _, l := range lines {
		id, _ := l[logging.RequestIDKey].(string)
		if l["msg"] == "http_request" {
			access++
			routes[fmt.Sprint(l["route"])] = true
			if _, has := l["path"]; has {
				t.Errorf("an access line carries a path: %v", l)
			}
			if !httpapi.ValidRequestID(id) {
				t.Errorf("an access line has no request id: %v", l)
			}
			continue
		}
		if id != "" {
			requestScoped++
			if l["level"] == "ERROR" || l["level"] == "WARN" {
				errorsFromStores++
			}
		}
	}
	if access != len(drives) {
		t.Errorf("%d access lines for %d requests (plus none for anything else): the log of a request is not one line", access, len(drives))
	}
	if requestScoped < 3 || errorsFromStores < 2 {
		t.Errorf("only %d request-scoped lines other than the access line, %d of them warnings or errors: the scan did not cover the lines a failing request writes:\n%s", requestScoped, errorsFromStores, logs)
	}
	for _, want := range []string{"POST /session/login", "POST /session/refresh", "POST /v1/jobs"} {
		if !routes[want] {
			t.Errorf("no access line names the route %q: %v", want, routes)
		}
	}
	unsub := false
	for route := range routes {
		unsub = unsub || strings.Contains(route, "/u/{")
	}
	if !unsub {
		t.Errorf("no access line names the unsubscribe route's pattern: %v", routes)
	}
	for route := range routes {
		if strings.Contains(route, scanUnsubTok) || strings.Contains(route, scanPath) {
			t.Errorf("a route label holds a path: %q", route)
		}
	}
}

func TestLogScan_TheAdminAndJobUsersAreLoggedOnlyAsThePlatformsOwnUUID(t *testing.T) {
	withSuspender(t, &fakeSuspender{}, nil)
	withTenants(t, fakeTenants{login: svcLogin, user: svcUser})
	jwt := authtest.NewHS256(t)
	token := jwt.Token(svcLogin)
	r := startApp(t, merge(base(closedPortDSN(t)), map[string]string{config.VarJWTSecret: jwt.Secret(), config.VarJWTIssuer: authtest.Issuer}))
	if status, _, _ := call(t, r, "GET", "/v1/jobs", token, "", ""); status != 500 {
		t.Fatalf("GET /v1/jobs = %d, want the request to reach the (absent) database", status)
	}
	if status, _, _ := call(t, r, "GET", "/v1/jobs", "", "", ""); status != 401 {
		t.Fatalf("GET /v1/jobs with no token = %d", status)
	}
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	var authed, anonymous *map[string]any
	for _, l := range r.logs.lines(t) {
		if l["msg"] != "http_request" || l["route"] != "GET /v1/jobs" {
			continue
		}
		l := l
		if _, has := l["user_id"]; has {
			authed = &l
		} else {
			anonymous = &l
		}
	}
	if authed == nil || (*authed)["user_id"] != svcUser {
		t.Fatalf("the authenticated request's access line has no user_id of the platform: %v", authed)
	}
	if anonymous == nil {
		t.Fatal("the unauthenticated request's access line is missing, or has a user_id")
	}
}
