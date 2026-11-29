package session

import (
	"sort"
	"strings"
	"testing"
	"time"
)

// ---- forgot ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestForgot_IsAlways202WhateverGoTrueSaysAboutTheAddressAndRealFailuresAreLogged(t *testing.T) {
	type tc struct {
		name   string
		f      *forced
		logged bool // a real failure: the sign-in service down or answering what the platform does not know
	}
	for _, c := range []tc{
		{"an address with an account", nil, false},
		{"an address GoTrue refuses", &forced{400, errJSON(400, "validation_failed")}, false},
		{"an address that is banned", &forced{400, errJSON(400, "user_banned")}, false},
		{"rate limited", &forced{429, errJSON(429, "over_email_send_rate_limit")}, false},
		{"GoTrue failing", &forced{500, errJSON(500, "unexpected_failure")}, true},
		{"GoTrue answering what nobody knows", &forced{404, errJSON(404, "not_found")}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			if c.f != nil {
				e.gt.setForce("POST /recover", c.f.status, c.f.body)
			}
			a := e.do(req{path: "/session/forgot", body: `{"email":"` + userEmail + `"}`, noWalls: true})
			if a.code != 202 || a.body != "" || len(a.setCookies()) != 0 {
				t.Fatalf("forgot = %d %q %v, want 202, no body, no cookie", a.code, a.body, a.setCookies())
			}
			logs := e.logs.String()
			got := strings.Contains(logs, "recovery mail could not be requested")
			if got != c.logged {
				t.Errorf("logged = %v, want %v: %s", got, c.logged, logs)
			}
			if strings.Contains(logs, userEmail) || strings.Contains(logs, canary) {
				t.Errorf("the log holds the address or GoTrue's words: %s", logs)
			}
		})
	}
	// an unreachable GoTrue is the same 202, and logged
	e := newEnv(t)
	e.gt.srv.Close()
	if a := e.do(req{path: "/session/forgot", body: `{"email":"` + userEmail + `"}`, noWalls: true}); a.code != 202 || !strings.Contains(e.logs.String(), "recovery mail could not be requested") {
		t.Errorf("an unreachable GoTrue: %d; log %s", a.code, e.logs.String())
	}
	// the request is what GoTrue is given: the address and the public address as the place the link ends
	e = newEnv(t)
	e.do(req{path: "/session/forgot", body: `{"email":"` + userEmail + `"}`, noWalls: true})
	r := e.gt.requests()[0]
	if r.Path != "/recover" || r.Query != "redirect_to=https%3A%2F%2Fapp.example.test" || !strings.Contains(r.Body, userEmail) {
		t.Errorf("GoTrue was asked %+v", r)
	}
	// without a public address there is no redirect_to (GoTrue's own site address is used)
	e = newEnv(t, func(c *Config) { c.PublicBaseURL = "" })
	e.do(req{path: "/session/forgot", body: `{"email":"` + userEmail + `"}`, noWalls: true})
	if q := e.gt.requests()[0].Query; q != "" {
		t.Errorf("query without a public address = %q", q)
	}
	// a request that is not one is refused (and is the only thing that is not 202), without a call
	e = newEnv(t)
	for name, c := range map[string]struct {
		q    req
		want string
	}{
		"no address":     {req{path: "/session/forgot", body: `{"email":""}`, noWalls: true}, "validation_failed"},
		"another member": {req{path: "/session/forgot", body: `{"email":"a@example.test","x":1}`, noWalls: true}, "bad_request"},
		"not JSON":       {req{path: "/session/forgot", body: `a@example.test`, noWalls: true}, "bad_request"},
		"a form":         {req{path: "/session/forgot", body: `email=a`, ctype: "application/x-www-form-urlencoded", noWalls: true}, "unsupported_media_type"},
	} {
		if a := e.do(c.q); a.errCode() != c.want || e.gt.calls() != 0 {
			t.Errorf("%s = %d %s (%d GoTrue calls), want %s", name, a.code, a.body, e.gt.calls(), c.want)
		}
	}
}

// ---- set-password ----------------------------------------------------------------------------------------------------------------------------------------------------------------------

// linkTokens makes the tokens of an invite link: a session at GoTrue whose access token and refresh token are in the link.
func linkTokens(t *testing.T, e *env) (access, refresh string) {
	t.Helper()
	_, rt := e.login() // a session exists at GoTrue; the link carries its tokens
	sess, _ := e.gt.sessionOfRefresh(rt)
	return e.gt.accessOf(sess.latest), rt
}

func setPasswordBody(access, refresh, password string) string {
	return `{"access_token":"` + access + `","refresh_token":"` + refresh + `","password":"` + password + `"}`
}

func TestSetPassword_SetsThePasswordWithTheLinksAccessTokenThenRotatesAndSetsTheCookie(t *testing.T) {
	e := newEnv(t)
	access, refresh := linkTokens(t, e)
	before := len(e.gt.requests())
	a := e.do(req{path: "/session/set-password", body: setPasswordBody(access, refresh, "a-new-password-XYZ"), noWalls: true})
	if a.code != 200 {
		t.Fatalf("set-password = %d %s", a.code, a.body)
	}
	rt := cookieValue(t, a)
	if rt == "" || rt == refresh || cookieProblems(a.setCookies()[0], 30*24*3600) != nil {
		t.Errorf("cookie = %v: want a ROTATED token with the contract's attributes", a.setCookies())
	}
	if a.obj(t)["access_token"] == access || a.obj(t)["aal"] != "aal1" {
		t.Errorf("body = %s", a.body)
	}
	// the order at GoTrue: the password with the link's access token, then the rotation of the link's refresh token
	got := e.gt.requests()[before:]
	if len(got) != 2 || got[0].Method != "PUT" || got[0].Path != "/user" || got[0].Header.Get("Authorization") != "Bearer "+access || got[1].Path != "/token" || !strings.Contains(got[1].Body, refresh) {
		t.Fatalf("GoTrue was asked %+v, want PUT /user (with the link's bearer) then the refresh of the link's refresh token", got)
	}
	if !strings.Contains(got[0].Body, "a-new-password-XYZ") {
		t.Error("the new password was not sent")
	}
	// the cookie it set is a live session
	if b := e.do(req{path: "/session/refresh", cookie: rt}); b.code != 200 {
		t.Errorf("the cookie from set-password = %d", b.code)
	}
}

func TestSetPassword_ABadLinkIsLinkInvalidAWeakPasswordIsWeakPasswordAndNeitherSetsACookie(t *testing.T) {
	e := newEnv(t)
	access, refresh := linkTokens(t, e)
	for name, c := range map[string]struct {
		body string
		want string
		code int
	}{
		"an access token GoTrue does not know": {setPasswordBody("not.a.known-token", refresh, "a-new-password-XYZ"), "link_invalid", 400},
		"a weak password":                      {setPasswordBody(access, refresh, "abc"), "weak_password", 400},
		"no access token":                      {`{"access_token":"","refresh_token":"` + refresh + `","password":"a-new-password-XYZ"}`, "link_invalid", 400},
		"no refresh token":                     {`{"access_token":"` + access + `","refresh_token":"","password":"a-new-password-XYZ"}`, "link_invalid", 400},
		"a refresh token that cannot be one":   {`{"access_token":"` + access + `","refresh_token":"a b","password":"a-new-password-XYZ"}`, "link_invalid", 400},
		"no password":                          {setPasswordBody(access, refresh, ""), "validation_failed", 400},
		"an unknown member":                    {`{"access_token":"` + access + `","refresh_token":"` + refresh + `","password":"x","email":"a@example.test"}`, "bad_request", 400},
	} {
		a := e.do(req{path: "/session/set-password", body: c.body, noWalls: true})
		if a.code != c.code || a.errCode() != c.want || len(a.setCookies()) != 0 {
			t.Errorf("%s = %d %s %v, want %d %s and no cookie", name, a.code, a.body, a.setCookies(), c.code, c.want)
		}
	}
	// GoTrue refusing the password does not spend the link's refresh token: the very same link still works with a good password (the control)
	if a := e.do(req{path: "/session/set-password", body: setPasswordBody(access, refresh, "a-new-password-XYZ"), noWalls: true}); a.code != 200 {
		t.Fatalf("control: the same link with a good password = %d %s", a.code, a.body)
	}
	// GoTrue down: 503, no cookie; rate limited: 429
	for name, f := range map[string]forced{"down": {500, errJSON(500, "unexpected_failure")}, "rate limited": {429, errJSON(429, "over_request_rate_limit")}} {
		e2 := newEnv(t)
		a2, r2 := linkTokens(t, e2)
		e2.gt.setForce("PUT /user", f.status, f.body)
		got := e2.do(req{path: "/session/set-password", body: setPasswordBody(a2, r2, "a-new-password-XYZ"), noWalls: true})
		want := map[string]string{"down": "auth_unavailable", "rate limited": "rate_limited"}[name]
		if got.errCode() != want || len(got.setCookies()) != 0 {
			t.Errorf("GoTrue %s = %d %s", name, got.code, got.body)
		}
	}
}

func TestSetPassword_AThePasswordWasSetButTheRotationIsRefusedIsNoSessionAndNoCookie(t *testing.T) {
	e := newEnv(t)
	access, refresh := linkTokens(t, e)
	e.gt.setForce("POST /token", 400, errJSON(400, "refresh_token_not_found"))
	a := e.do(req{path: "/session/set-password", body: setPasswordBody(access, refresh, "a-new-password-XYZ"), noWalls: true})
	if a.code != 401 || a.errCode() != "no_session" || len(a.setCookies()) != 0 {
		t.Errorf("= %d %s %v", a.code, a.body, a.setCookies())
	}
}

// ---- password --------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestPassword_NeedsABearerPassesItUnchangedAndNeverTakesTheCookie(t *testing.T) {
	e := newEnv(t)
	_, rt := e.login()
	bearer := e.gt.mintBearer()
	a := e.do(req{path: "/session/password", body: `{"password":"another-password-XYZ"}`, bearer: bearer, noWalls: true})
	if a.code != 204 || a.body != "" || len(a.setCookies()) != 0 {
		t.Fatalf("password = %d %q %v, want 204 and nothing set", a.code, a.body, a.setCookies())
	}
	r := e.gt.requests()
	last := r[len(r)-1]
	if last.Method != "PUT" || last.Path != "/user" || last.Header.Get("Authorization") != "Bearer "+bearer || !strings.Contains(last.Body, "another-password-XYZ") {
		t.Errorf("GoTrue was asked %+v: the bearer must be passed unchanged", last)
	}
	before := e.gt.calls()
	for name, q := range map[string]req{
		"no Authorization at all":                             {path: "/session/password", body: `{"password":"another-password-XYZ"}`, noWalls: true, cookie: rt},
		"a good access token in the cookie, no Authorization": {path: "/session/password", body: `{"password":"another-password-XYZ"}`, noWalls: true, cookie: bearer},
		"another scheme":                                      {path: "/session/password", body: `{"password":"another-password-XYZ"}`, noWalls: true, headers: map[string][]string{"Authorization": {"Basic " + bearer}}},
		"two Authorization lines":                             {path: "/session/password", body: `{"password":"another-password-XYZ"}`, noWalls: true, headers: map[string][]string{"Authorization": {"Bearer " + bearer, "Bearer " + bearer}}},
		"an empty token":                                      {path: "/session/password", body: `{"password":"another-password-XYZ"}`, noWalls: true, headers: map[string][]string{"Authorization": {"Bearer "}}},
	} {
		got := e.do(q)
		if got.code != 401 || got.errCode() != "no_session" || e.gt.calls() != before {
			t.Errorf("%s = %d %s (%d GoTrue calls), want 401 no_session and none", name, got.code, got.body, e.gt.calls()-before)
		}
	}
	// the answers of GoTrue
	for name, c := range map[string]struct {
		body, bearer, want string
		code               int
	}{
		"a weak password":               {`{"password":"abc"}`, bearer, "weak_password", 400},
		"a bearer GoTrue does not know": {`{"password":"another-password-XYZ"}`, "unknown.bearer.token", "no_session", 401},
		"no password":                   {`{"password":""}`, bearer, "validation_failed", 400},
	} {
		got := e.do(req{path: "/session/password", body: c.body, bearer: c.bearer, noWalls: true})
		if got.code != c.code || got.errCode() != c.want {
			t.Errorf("%s = %d %s, want %d %s", name, got.code, got.body, c.code, c.want)
		}
	}
}

// ---- mfa -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// The body of the enrolment is what it always was (the factor, the secret, the URI, the QR as SVG); since Phase 8 it is given only to an active administrator who brings a live enrolment code. The refusals of
// the others are in adminflow_test.go.
func TestMFAEnroll_ReturnsTheFactorAndTheQRAsSVGAndLogsNoneOfIt(t *testing.T) {
	e := newAdminEnv(t, 5)
	code := e.side.issue(e.admin, 30*time.Minute)
	bearer, _, _ := e.signIn()
	a := e.enroll(bearer, code)
	if a.code != 200 {
		t.Fatalf("enroll = %d %s", a.code, a.body)
	}
	b := a.obj(t)
	keys := make([]string, 0, len(b))
	for k := range b {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "factor_id,qr_svg,secret,uri" {
		t.Fatalf("the body has %v, want exactly factor_id, qr_svg, secret, uri", keys)
	}
	if b["factor_id"] != factorID || b["secret"] != "SECRET-TOTP-XYZ" || !strings.HasPrefix(b["uri"].(string), "otpauth://") || !strings.HasPrefix(b["qr_svg"].(string), "<svg") {
		t.Errorf("body = %v", b)
	}
	if len(a.setCookies()) != 0 {
		t.Error("enrolling set a cookie")
	}
	// nothing of the factor in the log
	logs := e.logs.String()
	for _, leak := range []string{"SECRET-TOTP-XYZ", "otpauth", "QR-XYZ", "<svg", bearer, code} {
		if strings.Contains(logs, leak) {
			t.Errorf("the log holds %q: %s", leak, logs)
		}
	}
	// the Bearer is passed to GoTrue unchanged
	r := e.gt.requests()
	if last := r[len(r)-1]; last.Path != "/factors" || last.Header.Get("Authorization") != "Bearer "+bearer {
		t.Errorf("GoTrue was asked %+v", last)
	}
	// the controls: no bearer is no session and no call; a bearer the platform cannot verify is no session; a body that is not JSON is not taken
	before := e.gt.calls()
	if x := e.do(req{path: "/session/mfa/enroll", noWalls: true}); x.code != 401 || x.errCode() != "no_session" || e.gt.calls() != before {
		t.Errorf("no bearer = %d %s", x.code, x.body)
	}
	if x := e.do(req{path: "/session/mfa/enroll", bearer: "unknown.bearer.token", body: `{"enrolment_code":"x"}`, noWalls: true}); x.code != 401 || x.errCode() != "no_session" {
		t.Errorf("a bearer the platform cannot verify = %d %s", x.code, x.body)
	}
	if x := e.do(req{path: "/session/mfa/enroll", bearer: bearer, body: "enrolment_code=x", ctype: "text/plain", noWalls: true}); x.code != 415 {
		t.Errorf("a body that is not JSON = %d %s", x.code, x.body)
	}
	if x := e.do(req{path: "/session/mfa/enroll", bearer: bearer, body: `{"enrolment_code":"x","extra":1}`, noWalls: true}); x.code != 400 || x.errCode() != "bad_request" {
		t.Errorf("an unknown member = %d %s", x.code, x.body)
	}
}

func TestMFAVerify_GivesTheAAL2SessionAndANewCookieAndAWrongCodeIsMFAInvalidCode(t *testing.T) {
	e := newEnv(t)
	_, rt := e.login()
	sess, _ := e.gt.sessionOfRefresh(rt)
	bearer := e.gt.accessOf(sess.latest)
	good := `{"factor_id":"` + factorID + `","code":"` + totpCode + `"}`

	// wrong code first: 400, no cookie, and the session is still aal1
	bad := e.do(req{path: "/session/mfa/verify", body: `{"factor_id":"` + factorID + `","code":"000000"}`, bearer: bearer, noWalls: true})
	if bad.code != 400 || bad.errCode() != "mfa_invalid_code" || len(bad.setCookies()) != 0 {
		t.Fatalf("a wrong code = %d %s %v", bad.code, bad.body, bad.setCookies())
	}
	a := e.do(req{path: "/session/mfa/verify", body: good, bearer: bearer, noWalls: true})
	if a.code != 200 || a.obj(t)["aal"] != "aal2" {
		t.Fatalf("verify = %d %s, want 200 and aal2", a.code, a.body)
	}
	if v := cookieValue(t, a); v == "" || v == rt || cookieProblems(a.setCookies()[0], 30*24*3600) != nil {
		t.Errorf("cookie = %v, want a NEW token with the contract's attributes", a.setCookies())
	}
	if !strings.Contains(a.body, `"status":"verified"`) {
		t.Errorf("the user's factors after verifying: %s", a.body)
	}
	// the refresh that follows keeps aal2 (the session is the same)
	if r := e.do(req{path: "/session/refresh", cookie: cookieValue(t, a)}); r.code != 200 || r.obj(t)["aal"] != "aal2" {
		t.Errorf("the refresh after verify = %d %s", r.code, r.body)
	}
	// what is refused before GoTrue is asked
	before := e.gt.calls()
	for name, c := range map[string]struct {
		q    req
		want string
	}{
		"no bearer":                  {req{path: "/session/mfa/verify", body: good, noWalls: true}, "no_session"},
		"a factor id that is a path": {req{path: "/session/mfa/verify", body: `{"factor_id":"../../admin/users","code":"123456"}`, bearer: bearer, noWalls: true}, "validation_failed"},
		"no factor id":               {req{path: "/session/mfa/verify", body: `{"factor_id":"","code":"123456"}`, bearer: bearer, noWalls: true}, "validation_failed"},
		"no code":                    {req{path: "/session/mfa/verify", body: `{"factor_id":"` + factorID + `","code":""}`, bearer: bearer, noWalls: true}, "mfa_invalid_code"},
		"a code with a line break":   {req{path: "/session/mfa/verify", body: `{"factor_id":"` + factorID + `","code":"12\n34"}`, bearer: bearer, noWalls: true}, "mfa_invalid_code"},
		"an unknown member":          {req{path: "/session/mfa/verify", body: `{"factor_id":"` + factorID + `","code":"123456","x":1}`, bearer: bearer, noWalls: true}, "bad_request"},
	} {
		if got := e.do(c.q); got.errCode() != c.want {
			t.Errorf("%s = %d %s, want %s", name, got.code, got.body, c.want)
		}
	}
	// a factor id that is a UUID but not the user's goes to GoTrue, and GoTrue's refusal is the wrong-code answer
	if e.gt.calls() != before {
		t.Errorf("%d GoTrue calls for requests that cannot be right", e.gt.calls()-before)
	}
}

// ---- the table of routes ---------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestRoutes_AreTheNineOfTheSpecInOrderAndEachIsMounted(t *testing.T) {
	want := []string{
		"POST /session/login", "POST /session/refresh", "POST /session/logout", "POST /session/forgot",
		"POST /session/set-password", "POST /session/password", "POST /session/mfa/enroll", "POST /session/mfa/verify",
		"GET /session/me",
	}
	if got := Routes(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("Routes() = %v, want %v", got, want)
	}
	if len(CookieRoutes()) != 2 {
		t.Fatalf("cookie routes = %v", CookieRoutes())
	}
	// every one is answered by the service (not by the catch-all) when called with its own verb
	e := newEnv(t)
	for _, r := range Routes() {
		method, path, _ := strings.Cut(r, " ")
		a := e.do(req{method: method, path: path, noWalls: true})
		if a.code == 404 || a.code == 405 || a.errCode() == "" {
			t.Errorf("%s = %d %s: not answered by the session service", r, a.code, a.body)
		}
	}
}

func TestNew_RefusesWhatItCannotRunWith(t *testing.T) {
	e := newEnv(t)
	good := Config{Auth: e.svc.auth, MaxAge: 30 * 24 * time.Hour}
	if _, err := New(good); err != nil {
		t.Fatalf("control: %v", err)
	}
	for name, mutate := range map[string]func(*Config){
		"no client":                        func(c *Config) { c.Auth = nil },
		"a zero lifetime":                  func(c *Config) { c.MaxAge = 0 },
		"under a day":                      func(c *Config) { c.MaxAge = 23 * time.Hour },
		"over ninety days":                 func(c *Config) { c.MaxAge = 91 * 24 * time.Hour },
		"a public address that is not one": func(c *Config) { c.PublicBaseURL = "not a url" },
		"a public address with a scheme that is not http": func(c *Config) { c.PublicBaseURL = "ftp://app.example.test" },
	} {
		c := good
		mutate(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
