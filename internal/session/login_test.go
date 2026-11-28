package session

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// cookieProblems judges a raw Set-Cookie line against the contract: the name, HttpOnly, Secure, SameSite=Strict, Path=/, no Domain, and the given Max-Age. It returns what is wrong, so that a test
// can say exactly what; the controls below run it over cookies that lack one attribute each.
func cookieProblems(raw string, maxAge int) []string {
	parts := strings.Split(raw, "; ")
	var out []string
	name, _, _ := strings.Cut(parts[0], "=")
	if name != CookieName {
		out = append(out, "name is "+name)
	}
	attrs := map[string]string{}
	for _, p := range parts[1:] {
		k, v, _ := strings.Cut(p, "=")
		attrs[strings.ToLower(k)] = v
	}
	if _, ok := attrs["httponly"]; !ok {
		out = append(out, "no HttpOnly")
	}
	if _, ok := attrs["secure"]; !ok {
		out = append(out, "no Secure")
	}
	if attrs["samesite"] != "Strict" {
		out = append(out, "SameSite is not Strict")
	}
	if attrs["path"] != "/" {
		out = append(out, "Path is not /")
	}
	if _, ok := attrs["domain"]; ok {
		out = append(out, "has a Domain")
	}
	if attrs["max-age"] != strconv.Itoa(maxAge) {
		out = append(out, "Max-Age is "+attrs["max-age"])
	}
	return out
}

func TestCookie_HasExactlyTheAttributesOfTheContractAndTheCheckerCanFail(t *testing.T) {
	e := newEnv(t)
	a, rt := e.login()
	cs := a.setCookies()
	if len(cs) != 1 {
		t.Fatalf("login set %d cookies, want one: %v", len(cs), cs)
	}
	if p := cookieProblems(cs[0], 30*24*3600); len(p) != 0 {
		t.Fatalf("the cookie %q is wrong: %v", cs[0], p)
	}
	if rt == "" || strings.Contains(cs[0], "access_token") {
		t.Fatalf("cookie value %q", rt)
	}
	// the exact line, written out (the order of Go's own writer)
	if want := CookieName + "=" + rt + "; Path=/; Max-Age=2592000; HttpOnly; Secure; SameSite=Strict"; cs[0] != want {
		t.Errorf("Set-Cookie = %q, want %q", cs[0], want)
	}

	// the controls of the checker: a cookie missing one attribute is reported for that attribute, and only that one
	for name, c := range map[string]struct{ raw, want string }{
		"no HttpOnly":    {CookieName + "=v; Path=/; Max-Age=60; Secure; SameSite=Strict", "no HttpOnly"},
		"no Secure":      {CookieName + "=v; Path=/; Max-Age=60; HttpOnly; SameSite=Strict", "no Secure"},
		"SameSite=Lax":   {CookieName + "=v; Path=/; Max-Age=60; HttpOnly; Secure; SameSite=Lax", "SameSite is not Strict"},
		"no SameSite":    {CookieName + "=v; Path=/; Max-Age=60; HttpOnly; Secure", "SameSite is not Strict"},
		"another path":   {CookieName + "=v; Path=/session; Max-Age=60; HttpOnly; Secure; SameSite=Strict", "Path is not /"},
		"a Domain":       {CookieName + "=v; Path=/; Domain=example.test; Max-Age=60; HttpOnly; Secure; SameSite=Strict", "has a Domain"},
		"another age":    {CookieName + "=v; Path=/; Max-Age=61; HttpOnly; Secure; SameSite=Strict", "Max-Age is 61"},
		"another name":   {"coldmail_rt=v; Path=/; Max-Age=60; HttpOnly; Secure; SameSite=Strict", "name is coldmail_rt"},
		"no __Host- tag": {"__Secure-coldmail_rt=v; Path=/; Max-Age=60; HttpOnly; Secure; SameSite=Strict", "name is __Secure-coldmail_rt"},
	} {
		if got := cookieProblems(c.raw, 60); len(got) != 1 || got[0] != c.want {
			t.Errorf("control %s: the checker said %v, want exactly %q", name, got, c.want)
		}
	}
	if p := cookieProblems(CookieName+"=v; Path=/; Max-Age=60; HttpOnly; Secure; SameSite=Strict", 60); len(p) != 0 {
		t.Errorf("control: a good cookie was reported: %v", p)
	}
}

func TestCookie_MaxAgeFollowsTheDialAndTheClearingCookieHasTheSameAttributesWithMaxAgeZero(t *testing.T) {
	week := newEnv(t, func(c *Config) { c.MaxAge = 7 * 24 * time.Hour })
	a, _ := week.login()
	if p := cookieProblems(a.setCookies()[0], 7*24*3600); len(p) != 0 {
		t.Fatalf("a 7-day service: %v", p)
	}
	// the twin: the default service says 30 days, so the value really is the dial's
	def := newEnv(t)
	if b, _ := def.login(); cookieProblems(b.setCookies()[0], 30*24*3600) != nil {
		t.Fatal("the default service is not 30 days")
	}

	// the clearing cookie: logout, and a refresh GoTrue refuses
	_, rt := def.login()
	out := def.do(req{path: "/session/logout", cookie: rt})
	if out.code != 204 || len(out.setCookies()) != 1 {
		t.Fatalf("logout = %d %v", out.code, out.setCookies())
	}
	raw := out.setCookies()[0]
	if want := CookieName + "=; Path=/; Max-Age=0; HttpOnly; Secure; SameSite=Strict"; raw != want {
		t.Errorf("the clearing cookie is %q, want %q", raw, want)
	}
	if p := cookieProblems(raw, 0); len(p) != 0 {
		t.Errorf("the clearing cookie: %v", p)
	}
	gone := def.do(req{path: "/session/refresh", cookie: rt})
	if gone.code != 401 || len(gone.setCookies()) != 1 || cookieProblems(gone.setCookies()[0], 0) != nil || cookieValue(t, gone) != "" {
		t.Errorf("a refused refresh = %d %v, want 401 and the clearing cookie", gone.code, gone.setCookies())
	}
}

func TestCookie_APropertyOfTheTokenThatCannotBeStoredIsNeverCutToFit(t *testing.T) {
	s := &Service{maxAge: time.Hour}
	for _, bad := range []string{"", "a b", "a;b", "a\"b", "a,b", "a\\b", "é", strings.Repeat("a", maxCookieValue+1), "a\nb"} {
		rec := newRecorder()
		if s.setCookie(rec, bad) || len(rec.Header().Values("Set-Cookie")) != 0 {
			t.Errorf("a token %.10q was written into a cookie", bad)
		}
	}
	rec := newRecorder()
	if !s.setCookie(rec, "Abc123._~+/=-xyz") || len(rec.Header().Values("Set-Cookie")) != 1 { // the control: a plain token is written
		t.Error("control failed: a plain token was not written")
	}
}

func TestLogin_TheAnswerIsTheSessionBodyAndTheRefreshTokenIsOnlyInTheCookie(t *testing.T) {
	e := newEnv(t)
	e.gt.verified = true // the user has a verified TOTP factor: the screen needs to know to ask for a code
	a, rt := e.login()
	b := a.obj(t)
	keys := make([]string, 0, len(b))
	for k := range b {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "aal,access_token,expires_in,factors" {
		t.Fatalf("the body has the members %v, want exactly aal, access_token, expires_in, factors", keys)
	}
	if b["aal"] != "aal1" || b["expires_in"] != float64(3600) || b["access_token"] == "" {
		t.Errorf("body = %v", b)
	}
	f, ok := b["factors"].([]any)
	if !ok || len(f) != 1 {
		t.Fatalf("factors = %v", b["factors"])
	}
	if got := f[0].(map[string]any); len(got) != 3 || got["id"] != factorID || got["type"] != "totp" || got["status"] != "verified" {
		t.Errorf("factor = %v, want id, type, status only (no friendly name)", got)
	}
	if strings.Contains(a.body, rt) || strings.Contains(a.body, "refresh") {
		t.Errorf("the refresh token is in the body: %s", a.body)
	}
	if strings.Contains(a.setCookies()[0], b["access_token"].(string)) {
		t.Error("the access token is in the cookie")
	}
	if a.header.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", a.header.Get("Content-Type"))
	}
	// no factors: an empty list, never null
	g := newEnv(t)
	n, _ := g.login()
	if !strings.Contains(n.body, `"factors":[]`) {
		t.Errorf("a user with no factor: %s", n.body)
	}
}

func TestLogin_EveryWrongCredentialsCauseIsTheSame401AndNothingIsSet(t *testing.T) {
	e := newEnv(t)
	good := `"email":"` + userEmail + `","password":"` + userPassword + `"`
	envelope := func(a answer) string { // the body without the request id, which differs on every answer
		return requestIDRe.ReplaceAllString(a.body, "REQ")
	}
	var first string
	for name, c := range map[string]struct {
		body  string
		force *forced
	}{
		"a wrong password":          {body: `{"email":"` + userEmail + `","password":"wrong-password-XYZ"}`},
		"an unknown address":        {body: `{"email":"nobody@example.test","password":"` + userPassword + `"}`},
		"an address not confirmed":  {body: `{"email":"` + userEmail + `","password":"` + userPassword + `"}`, force: &forced{400, errJSON(400, "email_not_confirmed")}},
		"a banned user":             {body: `{"email":"` + userEmail + `","password":"` + userPassword + `"}`, force: &forced{400, errJSON(400, "user_banned")}},
		"an address GoTrue refuses": {body: `{"email":"` + userEmail + `","password":"` + userPassword + `"}`, force: &forced{400, errJSON(400, "validation_failed")}},
	} {
		e.gt.clearForce()
		if c.force != nil {
			e.gt.setForce("POST /token", c.force.status, c.force.body)
		}
		a := e.do(req{path: "/session/login", body: c.body, noWalls: true})
		if a.code != 401 || a.errCode() != "invalid_credentials" {
			t.Errorf("%s = %d %s, want 401 invalid_credentials", name, a.code, a.body)
		}
		if len(a.setCookies()) != 0 {
			t.Errorf("%s set a cookie: %v", name, a.setCookies())
		}
		if first == "" {
			first = envelope(a)
		} else if envelope(a) != first {
			t.Errorf("%s answered %s, a different body from the first cause (%s): the causes must not be told apart", name, envelope(a), first)
		}
	}
	// the control: the right credentials, with nothing forced, sign in
	e.gt.clearForce()
	if a := e.do(req{path: "/session/login", body: `{` + good + `}`, noWalls: true}); a.code != 200 {
		t.Fatalf("control: the right credentials = %d %s", a.code, a.body)
	}
}

func TestLogin_OtherOutcomesOfGoTrueAreOtherCodesAndNeverSetACookie(t *testing.T) {
	body := `{"email":"` + userEmail + `","password":"` + userPassword + `"}`
	for name, c := range map[string]struct {
		status int
		body   string
		want   string
		code   int
	}{
		"rate limited":                  {429, errJSON(429, "over_request_rate_limit"), "rate_limited", 429},
		"GoTrue failing":                {500, errJSON(500, "unexpected_failure"), "auth_unavailable", 503},
		"GoTrue answering nonsense":     {200, "<html>" + canary, "auth_unavailable", 503},
		"an answer that is not a token": {200, `{"access_token":"x"}`, "auth_unavailable", 503},
		"a code nobody knows":           {400, errJSON(400, "brand_new_code"), "auth_unavailable", 503},
	} {
		e := newEnv(t)
		e.gt.setForce("POST /token", c.status, c.body)
		a := e.do(req{path: "/session/login", body: body, noWalls: true})
		if a.code != c.code || a.errCode() != c.want || len(a.setCookies()) != 0 {
			t.Errorf("%s = %d %s %v, want %d %s and no cookie", name, a.code, a.body, a.setCookies(), c.code, c.want)
		}
	}
	// GoTrue not there at all
	e := newEnv(t)
	e.gt.srv.Close()
	if a := e.do(req{path: "/session/login", body: body, noWalls: true}); a.code != 503 || a.errCode() != "auth_unavailable" || len(a.setCookies()) != 0 {
		t.Errorf("an unreachable GoTrue = %d %s", a.code, a.body)
	}
}

func TestBody_JSONOnlyCappedUnknownMembersRefusedAndTheControlPasses(t *testing.T) {
	e := newEnv(t)
	good := `{"email":"` + userEmail + `","password":"` + userPassword + `"}`
	for name, c := range map[string]struct {
		q    req
		code int
		want string
	}{
		"a wrong content type":         {req{path: "/session/login", body: good, ctype: "text/plain", noWalls: true}, 415, "unsupported_media_type"},
		"a form body":                  {req{path: "/session/login", body: "email=a&password=b", ctype: "application/x-www-form-urlencoded", noWalls: true}, 415, "unsupported_media_type"},
		"no content type at all":       {req{path: "/session/login", body: good, ctype: "bogus/;;", noWalls: true}, 415, "unsupported_media_type"},
		"an unknown member":            {req{path: "/session/login", body: `{"email":"a@example.test","password":"x","admin":true}`, noWalls: true}, 400, "bad_request"},
		"two objects":                  {req{path: "/session/login", body: good + good, noWalls: true}, 400, "bad_request"},
		"trailing garbage":             {req{path: "/session/login", body: good + " x", noWalls: true}, 400, "bad_request"},
		"not JSON":                     {req{path: "/session/login", body: "email", noWalls: true}, 400, "bad_request"},
		"an array":                     {req{path: "/session/login", body: `[]`, noWalls: true}, 400, "bad_request"},
		"a body over 64 KiB":           {req{path: "/session/login", body: `{"email":"` + strings.Repeat("a", 70<<10) + `","password":"x"}`, noWalls: true}, 400, "bad_request"},
		"no body":                      {req{path: "/session/login", noWalls: true, headers: map[string][]string{"Content-Type": {"application/json"}}}, 400, "bad_request"},
		"an empty address":             {req{path: "/session/login", body: `{"email":"","password":"x"}`, noWalls: true}, 400, "validation_failed"},
		"an address with a line break": {req{path: "/session/login", body: `{"email":"a\n@example.test","password":"x"}`, noWalls: true}, 400, "validation_failed"},
		"an empty password":            {req{path: "/session/login", body: `{"email":"a@example.test","password":""}`, noWalls: true}, 400, "validation_failed"},
		"an address over the limit":    {req{path: "/session/login", body: `{"email":"` + strings.Repeat("a", 400) + `","password":"x"}`, noWalls: true}, 400, "validation_failed"},
	} {
		before := e.gt.calls()
		a := e.do(c.q)
		if a.code != c.code || a.errCode() != c.want {
			t.Errorf("%s = %d %s, want %d %s", name, a.code, a.body, c.code, c.want)
		}
		if e.gt.calls() != before {
			t.Errorf("%s reached GoTrue", name)
		}
		if len(a.setCookies()) != 0 {
			t.Errorf("%s set a cookie", name)
		}
	}
	if a := e.do(req{path: "/session/login", body: good, noWalls: true}); a.code != 200 { // the control: the same body, well formed
		t.Fatalf("control: %d %s", a.code, a.body)
	}
	// a validation answer names the field and never the value
	a := e.do(req{path: "/session/login", body: `{"email":"","password":"secret-XYZ"}`, noWalls: true})
	if !strings.Contains(a.body, `"field":"email"`) || strings.Contains(a.body, "secret-XYZ") {
		t.Errorf("validation answer = %s", a.body)
	}
}

func TestErrorEnvelope_EveryCodeHasItsStatusAndTheOneEnvelopeShape(t *testing.T) {
	e := newEnv(t)
	a := e.do(req{path: "/session/login", body: `{"email":"` + userEmail + `","password":"nope"}`, noWalls: true})
	var env struct {
		Error map[string]any `json:"error"`
	}
	if err := jsonUnmarshal(a.body, &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Error) != 3 || env.Error["code"] != "invalid_credentials" || env.Error["message"] != messages[codeInvalidCredentials] || !requestIDRe.MatchString(env.Error["request_id"].(string)) {
		t.Errorf("envelope = %v, want code, message and request_id and nothing else", env.Error)
	}
	if a.header.Get("X-Request-Id") != env.Error["request_id"] {
		t.Errorf("the request id of the header (%s) and of the body (%v) differ", a.header.Get("X-Request-Id"), env.Error["request_id"])
	}
	// every code has a status and a message, and each message is the platform's own words
	if len(codeStatus) != len(messages) {
		t.Fatalf("%d statuses, %d messages", len(codeStatus), len(messages))
	}
	for code, status := range codeStatus {
		if status < 400 || messages[code] == "" || strings.Contains(messages[code], "GoTrue") || strings.Contains(messages[code], "Supabase") {
			t.Errorf("code %s: status %d, message %q", code, status, messages[code])
		}
	}
	// the mapping from the client's classes to codes is the one function, and an unknown error is the internal one
	if c, _ := codeOf(http.ErrAbortHandler, nil); c != codeInternal {
		t.Errorf("an unknown error = %s, want %s", c, codeInternal)
	}
}
