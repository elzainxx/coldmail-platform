package session

import (
	"strings"
	"testing"
)

// leaks returns the secrets that appear in the log text. It is the instrument of the test below, and the control proves it can find one.
func leaks(logs string, secrets map[string]string) []string {
	var out []string
	for what, s := range secrets {
		if s != "" && strings.Contains(logs, s) {
			out = append(out, what)
		}
	}
	return out
}

// TestSecrets_NothingSecretIsEverLoggedAcrossEveryRouteAndEveryFailure drives every route, successful and failing, at debug level, with GoTrue answering and failing, and then searches the whole log
// (the service's lines and the platform's access log) for every token, password, code, TOTP secret, QR code, cookie value and address that went through.
func TestSecrets_NothingSecretIsEverLoggedAcrossEveryRouteAndEveryFailure(t *testing.T) {
	e := newEnv(t)
	secrets := map[string]string{
		"the password":       userPassword,
		"the address":        userEmail,
		"the new password":   "a-new-password-XYZ",
		"the other password": "another-password-XYZ",
		"the wrong password": "wrong-password-XYZ",
		"the TOTP secret":    "SECRET-TOTP-XYZ",
		"the TOTP URI":       "otpauth://",
		"the QR code":        "QR-XYZ",
		"the TOTP code":      "\"" + totpCode + "\"", // quoted: a bare six digits can be inside a timestamp or an id
		"GoTrue's words":     canary,
		"the anon key":       testAnon,
		"the service key":    testService,
		"the friendly name":  "secret-friendly-name-XYZ",
	}
	add := func(what, v string) {
		if v != "" {
			secrets[what] = v
		}
	}

	// sign in, refresh, enrol, verify, change the password, forgot, set-password, logout: each token that exists is added to the list
	a, rt1 := e.login()
	add("an access token (login)", a.obj(t)["access_token"].(string))
	add("a refresh token (login)", rt1)
	r := e.do(req{path: "/session/refresh", cookie: rt1})
	rt2 := cookieValue(t, r)
	add("a refresh token (refresh)", rt2)
	add("an access token (refresh)", r.obj(t)["access_token"].(string))
	bearer := r.obj(t)["access_token"].(string)
	e.do(req{path: "/session/mfa/enroll", bearer: bearer, noWalls: true})
	v := e.do(req{path: "/session/mfa/verify", bearer: bearer, body: `{"factor_id":"` + factorID + `","code":"` + totpCode + `"}`, noWalls: true})
	add("a refresh token (verify)", cookieValue(t, v))
	add("an access token (verify)", v.obj(t)["access_token"].(string))
	e.do(req{path: "/session/password", bearer: v.obj(t)["access_token"].(string), body: `{"password":"another-password-XYZ"}`, noWalls: true})
	e.do(req{path: "/session/login", body: `{"email":"` + userEmail + `","password":"wrong-password-XYZ"}`, noWalls: true})
	e.do(req{path: "/session/forgot", body: `{"email":"` + userEmail + `"}`, noWalls: true})
	acc, ref := linkTokens(t, e)
	add("a link access token", acc)
	add("a link refresh token", ref)
	sp := e.do(req{path: "/session/set-password", body: setPasswordBody(acc, ref, "a-new-password-XYZ"), noWalls: true})
	add("a refresh token (set-password)", cookieValue(t, sp))

	// the failing paths: GoTrue refusing and GoTrue down, on the routes that log
	e.gt.setForce("POST /token", 500, errJSON(500, "unexpected_failure"))
	e.do(req{path: "/session/refresh", cookie: cookieValue(t, sp)})
	e.do(req{path: "/session/login", body: `{"email":"` + userEmail + `","password":"` + userPassword + `"}`, noWalls: true})
	e.do(req{path: "/session/logout", cookie: cookieValue(t, sp)})
	e.gt.clearForce()
	e.gt.setForce("POST /recover", 500, errJSON(500, "unexpected_failure"))
	e.do(req{path: "/session/forgot", body: `{"email":"` + userEmail + `"}`, noWalls: true})
	e.gt.clearForce()
	e.do(req{path: "/session/refresh", cookie: cookieValue(t, sp), headers: map[string][]string{"Origin": {"https://evil.example"}}}) // a CSRF refusal is logged
	e.do(req{path: "/session/logout", cookie: cookieValue(t, sp)})
	e.gt.srv.Close()
	e.do(req{path: "/session/logout", cookie: cookieValue(t, sp)})
	e.do(req{path: "/session/refresh", cookie: cookieValue(t, sp)})

	logs := e.logs.String()
	if n := strings.Count(logs, "\n"); n < 20 {
		t.Fatalf("the log has %d lines: the instrument read too little (every request has an access log line, and the failures have their own)", n)
	}
	for _, want := range []string{"session route: the session could not be revoked", "session route: the sign-in service could not be used", "session route: the recovery mail could not be requested", "session route: a cookie route was refused"} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log has no %q line: the scenario did not reach that failure path", want)
		}
	}
	if len(secrets) < 20 {
		t.Fatalf("only %d secrets were tracked", len(secrets))
	}
	if got := leaks(logs, secrets); len(got) != 0 {
		t.Fatalf("the log holds: %v\n%s", got, logs)
	}

	// the control: the same instrument finds a token that IS logged
	if got := leaks(logs+"\n"+`{"msg":"x","token":"`+rt1+`"}`, secrets); len(got) != 1 || got[0] != "a refresh token (login)" {
		t.Errorf("control: the instrument found %v in a log that holds a refresh token, want exactly that", got)
	}
	// and a request line with a query string would show it: no route has one, and the access log writes the path only (the cookie and every header are never in it)
	if strings.Contains(logs, CookieName) {
		t.Error("the cookie's name and value are in the log")
	}
}
