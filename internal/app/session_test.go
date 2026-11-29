package app

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth"
	"github.com/coldmail-platform/platform/internal/config"
)

// The wiring of the session routes (Phase 7 C1, session.go): with the web app served and PLATFORM_GOTRUE_URL set, the real service answers /session/ itself and asks GoTrue at that address; with no
// app it mounts none. internal/session's own tests prove what the routes do; these prove that the SERVICE has them, over a real listener, with the dials reaching their consumer.

const sessionPublic = "https://app.example.test"

// fakeAuth is a GoTrue that refuses every password and counts what it was asked.
func fakeAuth(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/v1/token":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":400,"error_code":"invalid_credentials","msg":"`+canary+`"}`)
		case "/auth/v1/invite":
			_, _ = io.WriteString(w, `{"id":"0b000000-0000-4000-8000-0000000000a1"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func sessionEnv(t *testing.T, dir string, gotrueURL string, extra map[string]string) map[string]string {
	env := webEnv(t, dir)
	env[config.VarGoTrueURL] = gotrueURL
	env[config.VarPublicBaseURL] = sessionPublic
	return merge(env, extra)
}

type sent struct {
	method, url, body string
	header            map[string]string
}

func doReq(t *testing.T, s sent) reply {
	t.Helper()
	req, err := http.NewRequest(s.method, s.url, strings.NewReader(s.body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range s.header {
		req.Header.Set(k, v)
	}
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, resp.Header, string(b)}
}

func TestRun_TheSessionRoutesAreServedWithTheAppAndTalkToTheConfiguredGoTrue(t *testing.T) {
	gt, asked := fakeAuth(t)
	dir := builtApp(t)
	on := startApp(t, sessionEnv(t, dir, gt.URL+"/auth/v1", nil))
	off := startApp(t, merge(base(closedPortDSN(t)), map[string]string{config.VarGoTrueURL: gt.URL + "/auth/v1", config.VarPublicSupabaseAnonKey: testAnonKey})) // the dials, no PLATFORM_WEB_DIR

	login := sent{method: http.MethodPost, url: "http://" + on.addr + "/session/login", header: map[string]string{"Content-Type": "application/json"},
		body: `{"email":"someone@example.test","password":"wrong-password-XYZ123"}`}
	r := doReq(t, login)
	if r.code != http.StatusUnauthorized || !strings.Contains(r.body, `"code":"invalid_credentials"`) || r.header.Get("Cache-Control") != "no-store" || strings.Contains(r.body, canary) || len(r.header.Values("Set-Cookie")) != 0 {
		t.Fatalf("POST /session/login = %d %q (Cache-Control %q), want the platform's 401 invalid_credentials from the fake GoTrue's refusal", r.code, r.body, r.header.Get("Cache-Control"))
	}
	if asked.Load() != 1 {
		t.Fatalf("GoTrue was asked %d times, want once: the dial did not reach the client", asked.Load())
	}

	// a cookie route: no walls is 403, and with the three walls and no cookie it is 401 no_session with the clearing cookie (the public origin is the one the Origin header must carry)
	refresh := sent{method: http.MethodPost, url: "http://" + on.addr + "/session/refresh"}
	if r := doReq(t, refresh); r.code != http.StatusForbidden || !strings.Contains(r.body, `"code":"csrf_refused"`) || len(r.header.Values("Set-Cookie")) != 0 {
		t.Errorf("a refresh with no walls = %d %q %v", r.code, r.body, r.header.Values("Set-Cookie"))
	}
	refresh.header = map[string]string{"X-Platform-Csrf": "1", "Origin": sessionPublic, "Sec-Fetch-Site": "same-origin"}
	r = doReq(t, refresh)
	if sc := r.header.Values("Set-Cookie"); r.code != http.StatusUnauthorized || !strings.Contains(r.body, `"code":"no_session"`) || len(sc) != 1 || !strings.Contains(sc[0], "__Host-coldmail_rt=;") || !strings.Contains(sc[0], "Max-Age=0") {
		t.Errorf("a refresh with the walls and no cookie = %d %q %v", r.code, r.body, sc)
	}
	refresh.header["Origin"] = "https://evil.example"
	if r := doReq(t, refresh); r.code != http.StatusForbidden { // the dial PLATFORM_PUBLIC_BASE_URL decides the origin
		t.Errorf("a refresh from another origin = %d", r.code)
	}

	// a wrong verb is the catch-all's 405 with the route's Allow header: never the app's index.html (the app is on), and never a preflight answer
	for _, m := range []string{http.MethodGet, http.MethodOptions, http.MethodPut} {
		r := doReq(t, sent{method: m, url: "http://" + on.addr + "/session/login"})
		if r.code != http.StatusMethodNotAllowed || r.header.Get("Allow") != "POST" || r.body == testIndex || r.header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s /session/login with the app on = %d %q (Allow %q)", m, r.code, r.body, r.header.Get("Allow"))
		}
	}

	// the twin: with no app the routes are not there, and POST /session/login is the platform's own 404 (the dials alone mount nothing)
	if r := doReq(t, sent{method: http.MethodPost, url: "http://" + off.addr + "/session/login", header: login.header, body: login.body}); r.code != http.StatusNotFound || !strings.Contains(r.body, `"code":"not_found"`) {
		t.Errorf("POST /session/login with no PLATFORM_WEB_DIR = %d %q, want the 404 envelope", r.code, r.body)
	}
	if asked.Load() != 1 {
		t.Errorf("GoTrue was asked %d times in all: only the first login should have reached it", asked.Load())
	}

	for _, x := range []*running{on, off} {
		if err := x.stop(t); err != nil {
			t.Errorf("Run returned %v after the cancel", err)
		}
	}
	l := find(on.logs.lines(t), "session routes mounted")
	if l == nil || l["cookie_days"] != float64(30) || l["origin_pinned"] != true || l["invitations"] != false || l["routes"] != float64(9) || l["admin_side"] != false {
		t.Errorf("the start-up line = %v", l)
	}
	if find(off.logs.lines(t), "session routes mounted") != nil {
		t.Error("the service without the app says it mounted the session routes")
	}
	for _, secret := range []string{testAnonKey, gt.URL, canary, "wrong-password-XYZ123", "someone@example.test"} {
		if strings.Contains(on.logs.String(), secret) || strings.Contains(off.logs.String(), secret) {
			t.Errorf("%q reached the log", secret)
		}
	}
}

func TestRun_SessionMaxDaysIsTheCookiesLifetimeAndTheServiceKeyReachesTheLog(t *testing.T) {
	gt, _ := fakeAuth(t)
	r := startApp(t, sessionEnv(t, builtApp(t), gt.URL+"/auth/v1", map[string]string{config.VarSessionMaxDays: "7", config.VarGoTrueServiceKey: "service-service-service"}))
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	l := find(r.logs.lines(t), "session routes mounted")
	if l == nil || l["cookie_days"] != float64(7) || l["invitations"] != true {
		t.Errorf("the start-up line = %v, want 7 days and invitations on", l)
	}
	if strings.Contains(r.logs.String(), "service-service-service") {
		t.Error("the service key reached the log")
	}
}

func TestGoTrueClient_IsNilWithoutTheAddressAndIsTheAdminStoresInviterWithIt(t *testing.T) {
	gt, asked := fakeAuth(t)
	none, err := gotrueClient(config.Config{})
	if err != nil || none != nil {
		t.Fatalf("no address = %v, %v, want nil, nil", none, err)
	}
	// the lead may hand the result to the admin API as it is: a nil client is an inviter that says invitations are not available
	var inv admin.Inviter = none
	if _, err := inv.Invite(t.Context(), "new@example.test", ""); !errors.Is(err, admin.ErrInviteUnavailable) {
		t.Errorf("a nil client's Invite = %v, want ErrInviteUnavailable", err)
	}
	cfg := config.Config{GoTrueURL: gt.URL + "/auth/v1", PublicSupabaseAnonKey: testAnonKey}
	noKey, err := gotrueClient(cfg)
	if err != nil || noKey == nil || noKey.HasServiceKey() {
		t.Fatalf("a client with no service key = %v, %v", noKey, err)
	}
	if _, err := noKey.Invite(t.Context(), "new@example.test", ""); !errors.Is(err, admin.ErrInviteUnavailable) || asked.Load() != 0 {
		t.Errorf("an invitation with no service key = %v after %d calls", err, asked.Load())
	}
	cfg.GoTrueServiceKey = "service-service-service"
	c, err := gotrueClient(cfg)
	if err != nil || !c.HasServiceKey() {
		t.Fatalf("a client with the service key = %v, %v", c, err)
	}
	inv = c
	if id, err := inv.Invite(t.Context(), "new@example.test", ""); err != nil || id != "0b000000-0000-4000-8000-0000000000a1" || asked.Load() != 1 {
		t.Errorf("the invitation = %q, %v after %d calls", id, err, asked.Load())
	}
}

func TestNewSessionService_OnlyWhenTheAppIsServedAndAClientExists(t *testing.T) {
	gt, _ := fakeAuth(t)
	cfg := config.Config{GoTrueURL: gt.URL + "/auth/v1", PublicSupabaseAnonKey: testAnonKey, SessionMax: 30 * 24 * time.Hour}
	c, err := gotrueClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	for name, tc := range map[string]struct {
		served bool
		client bool
		want   bool
	}{"app and client": {true, true, true}, "no app": {false, true, false}, "no client": {true, false, false}, "neither": {false, false, false}} {
		var cl = c
		if !tc.client {
			cl = nil
		}
		s, err := newSessionService(cfg, cl, tc.served, log)
		if err != nil || (s != nil) != tc.want {
			t.Errorf("%s: %v, %v; want a service = %v", name, s, err, tc.want)
		}
	}
	// a lifetime the service refuses is an error at start-up, never a route that fails later
	bad := cfg
	bad.SessionMax = 0
	if _, err := newSessionService(bad, c, true, log); err == nil {
		t.Error("a zero lifetime was accepted")
	}
	// withSession keeps what it is given when there is no session service, nil included, and adds the routes when there is
	if withSession(nil, nil) != nil {
		t.Error("withSession(nil, nil) is not nil: a service with no job API and no app would mount something")
	}
	called := false
	if got := withSession(func(*http.ServeMux) { called = true }, nil); got == nil {
		t.Fatal("withSession lost the job API's mount")
	} else {
		got(http.NewServeMux())
	}
	if !called {
		t.Error("the job API's mount was not called")
	}
}

// The admin side of the session routes (Phase 8, A2 and A3) is the job API's token verifier and the admin store's enrolment half, both or neither: with a key source the line says so and carries the two dials the
// session service reads (PLATFORM_ADMIN_SESSION_HOURS and PLATFORM_ADMIN_ENROL_ATTEMPTS); without one it says the opposite and warns that nobody can enrol (the platform cannot tell who holds a token).
func TestRun_TheSessionRoutesKnowWhoHoldsATokenOnlyWithAKeySource(t *testing.T) {
	gt, _ := fakeAuth(t)
	with := startApp(t, sessionEnv(t, builtApp(t), gt.URL+"/auth/v1", map[string]string{config.VarJWTSecret: randomSecret(t), config.VarAdminSessionHours: "6", config.VarAdminEnrolAttempts: "3"}))
	without := startApp(t, sessionEnv(t, builtApp(t), gt.URL+"/auth/v1", nil))
	for _, x := range []*running{with, without} {
		if err := x.stop(t); err != nil {
			t.Errorf("Run returned %v after the cancel", err)
		}
	}
	l := find(with.logs.lines(t), "session routes mounted")
	if l == nil || l["admin_side"] != true || l["admin_session_hours"] != float64(6) || l["admin_enrol_attempts"] != float64(3) {
		t.Errorf("with a key source the start-up line = %v, want the admin side on with the two dials", l)
	}
	if find(with.logs.lines(t), "the session routes cannot tell who holds a token") != nil {
		t.Error("with a key source the service warns that it cannot tell who holds a token")
	}
	l = find(without.logs.lines(t), "session routes mounted")
	if l == nil || l["admin_side"] != false {
		t.Errorf("with no key source the start-up line = %v, want the admin side off", l)
	}
	if find(without.logs.lines(t), "the session routes cannot tell who holds a token") == nil {
		t.Error("with no key source the service does not warn that nobody can enrol")
	}
}

func TestAdminSideOf_IsWholeOrEmpty(t *testing.T) {
	if got := adminSideOf(apiDeps{}); got.Verifier != nil || got.Admins != nil {
		t.Fatalf("with no verifier the admin side is %+v, want empty (and no typed nil in an interface)", got)
	}
	if got := adminSideOf(apiDeps{Admin: admin.New(nil)}); got.Verifier != nil || got.Admins != nil {
		t.Fatalf("with no verifier but an admin store the admin side is %+v, want empty", got)
	}
	v, err := auth.New(auth.Options{HMACSecret: []byte(randomSecret(t))})
	if err != nil {
		t.Fatal(err)
	}
	got := adminSideOf(apiDeps{Auth: v, Admin: admin.New(nil)})
	if got.Verifier == nil || got.Admins == nil {
		t.Fatalf("with both the admin side is %+v, want both", got)
	}
}
