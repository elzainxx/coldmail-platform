package session

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/auth"
	"github.com/coldmail-platform/platform/internal/enrolcode"
)

// The unit tests of the administrator half of the session routes (Phase 8, A2 and A3): who may enrol, the one refusal of a code, the code kept until the first verification, only the platform's own factor
// counts, the platform writes the session's row, the attempt limit, the sign-out that revokes the row before GoTrue, and what says which screen to show. The fakes follow the store's rules (adminfake_test.go);
// the real rules against a real database are tests/harness's (admin_enrol_*_test.go, admin_session_*_test.go).

// same normalises an answer for comparison: its status and its body without the request id.
func same(a answer) string {
	return fmt.Sprintf("%d|%s", a.code, requestIDRe.ReplaceAllString(a.body, "REQ"))
}

func (e *adminEnv) factorCalls() int { return e.gt.count("POST /factors") }

// enrolled walks the whole first enrolment of the administrator: sign in, enter the code, enter the first TOTP code. It returns the bearer of the NEW aal2 token, the cookie and the session id.
func (e *adminEnv) enrolled() (bearer, refresh, session string) {
	e.t.Helper()
	code := e.side.issue(e.admin, 30*time.Minute)
	b, _, _ := e.signIn()
	if a := e.enroll(b, code); a.code != 200 {
		e.t.Fatalf("enrol = %d %s", a.code, a.body)
	}
	a := e.verify(b, factorID, totpCode)
	if a.code != 200 {
		e.t.Fatalf("verify = %d %s", a.code, a.body)
	}
	bearer = a.obj(e.t)["access_token"].(string)
	return bearer, cookieValue(e.t, a), sessionIDOf(bearer)
}

func TestMe_SaysWhichScreenTheShellShows(t *testing.T) {
	// a platform that cannot tell who holds a token says nobody is an administrator (it enrols nobody either)
	plain := newEnv(t)
	if a := plain.do(req{method: http.MethodGet, path: "/session/me", bearer: plain.gt.mintBearer(), noWalls: true}); a.code != 200 || a.body != `{"admin":false,"admin_mfa":"","admin_factor_id":"","aal":""}`+"\n" {
		t.Fatalf("no admin side: %d %q", a.code, a.body)
	}

	e := newAdminEnv(t, 5)
	b, _, _ := e.signIn()
	want := func(a answer, admin bool, mfa, factor, aal string) {
		t.Helper()
		o := a.obj(t)
		if a.code != 200 || o["admin"] != admin || o["admin_mfa"] != mfa || o["admin_factor_id"] != factor || o["aal"] != aal {
			t.Errorf("me = %d %s, want admin=%v admin_mfa=%q admin_factor_id=%q aal=%q", a.code, a.body, admin, mfa, factor, aal)
		}
	}
	want(e.me(b), true, "enrol", "", "aal1") // an administrator with no authenticator: the only thing is to enrol one
	e.admin.active = false
	want(e.me(b), false, "", "", "aal1") // not an active administrator: nothing of the admin area
	e.admin.active = true

	nb, rt, sid := e.enrolled()
	want(e.me(nb), true, "ok", factorID, "aal2")
	// a new sign-in is aal1 again, with a registered authenticator: a code is what is asked
	b2, _, sid2 := e.signIn()
	want(e.me(b2), true, "verify", factorID, "aal1")
	// aal2 at the login service is not enough: the platform must have the session's row
	e.side.mu.Lock()
	e.side.sessions[sid] = false
	e.side.mu.Unlock()
	want(e.me(nb), true, "verify", factorID, "aal2")
	if sid == sid2 || rt == "" {
		t.Fatalf("two sign-ins share a session: %q %q", sid, sid2)
	}

	// refusals: no bearer, a bearer the verifier refuses, keys that cannot be had
	if a := e.do(req{method: http.MethodGet, path: "/session/me", noWalls: true}); a.code != 401 || a.errCode() != "no_session" {
		t.Errorf("no bearer = %d %s", a.code, a.body)
	}
	e.verifier.mu.Lock()
	e.verifier.rejected[b] = true
	e.verifier.mu.Unlock()
	if a := e.me(b); a.code != 401 || a.errCode() != "no_session" {
		t.Errorf("a refused token = %d %s", a.code, a.body)
	}
	e.verifier.mu.Lock()
	e.verifier.down = true
	e.verifier.mu.Unlock()
	if a := e.me(b2); a.code != 503 || a.errCode() != "auth_unavailable" {
		t.Errorf("keys down = %d %s", a.code, a.body)
	}
	e.verifier.mu.Lock()
	e.verifier.down = false
	e.verifier.mu.Unlock()
	e.side.failStand = true
	if a := e.me(b2); a.code != 500 || a.errCode() != "internal_error" {
		t.Errorf("a database that cannot be asked = %d %s", a.code, a.body)
	}
	if a := e.do(req{path: "/session/me", noWalls: true}); a.code != 405 {
		t.Errorf("POST /session/me = %d, want the catch-all's 405", a.code)
	}
}

func TestEnroll_ANonAdministratorIsRefusedAndTheLoginServiceIsNotAsked(t *testing.T) {
	// no admin side at all: nobody is enrolled
	plain := newEnv(t)
	before := plain.gt.calls()
	if a := plain.do(req{path: "/session/mfa/enroll", body: `{"enrolment_code":"x"}`, bearer: plain.gt.mintBearer(), noWalls: true}); a.code != 403 || a.errCode() != "enrol_forbidden" {
		t.Fatalf("no admin side = %d %s", a.code, a.body)
	}
	if plain.gt.calls() != before {
		t.Error("the login service was asked to make a factor for a platform that cannot tell who the caller is")
	}

	e := newAdminEnv(t, 5)
	code := e.side.issue(e.admin, 30*time.Minute)
	b, _, _ := e.signIn()
	e.admin.active = false // a user who is not an administrator, even one who knows a code
	a := e.enroll(b, code)
	if a.code != 403 || a.errCode() != "enrol_forbidden" || len(a.setCookies()) != 0 {
		t.Fatalf("a user who is no administrator = %d %s", a.code, a.body)
	}
	// with no body at all it is the same: the refusal does not depend on the body
	if x := e.do(req{path: "/session/mfa/enroll", bearer: b, noWalls: true}); x.code != 403 || x.errCode() != "enrol_forbidden" {
		t.Errorf("no body = %d %s", x.code, x.body)
	}
	if e.factorCalls() != 0 || e.side.count("CheckCode") != 0 {
		t.Errorf("the login service was asked %d times and the code was checked %d times for a non-administrator", e.factorCalls(), e.side.count("CheckCode"))
	}
	// the control: the same code, the same session, as an administrator
	e.admin.active = true
	if a := e.enroll(b, code); a.code != 200 {
		t.Fatalf("control: an administrator with the code = %d %s", a.code, a.body)
	}
	// no bearer, a bearer the verifier refuses
	if a := e.do(req{path: "/session/mfa/enroll", body: `{"enrolment_code":"x"}`, noWalls: true}); a.code != 401 || a.errCode() != "no_session" {
		t.Errorf("no bearer = %d %s", a.code, a.body)
	}
	e.verifier.mu.Lock()
	e.verifier.rejected[b] = true
	e.verifier.mu.Unlock()
	if a := e.enroll(b, code); a.code != 401 || a.errCode() != "no_session" {
		t.Errorf("a refused token = %d %s", a.code, a.body)
	}
}

func TestEnroll_EveryWayACodeCanBeWrongIsTheSameAnswerAndTheLoginServiceIsNotAsked(t *testing.T) {
	e := newAdminEnv(t, 50)
	good := e.side.issue(e.admin, 30*time.Minute)
	// another administrator's real code: foreign
	other := e.side.addAdmin(otherUser, otherAdmin)
	foreign := e.side.issue(other, 30*time.Minute)
	b, _, _ := e.signIn()

	type try struct {
		name string
		do   func() answer
	}
	body := func(raw string) func() answer {
		return func() answer {
			return e.do(req{path: "/session/mfa/enroll", body: raw, bearer: b, noWalls: true})
		}
	}
	code := func(c string) func() answer { return func() answer { return e.enroll(b, c) } }
	tries := []try{
		{"no member at all", body(`{}`)},
		{"an empty code", code("")},
		{"not shaped like a code", code("hello there")},
		{"the right length of the wrong characters", code(strings.Repeat("z", 32))},
		{"a wrong code that is shaped right", code("0123-4567-89AB-CDEF-0123-4567-89AB-CDEF")},
		{"the code of another administrator", code(foreign)},
		{"a code too long to be one", code(strings.Repeat("a", 5000))},
	}
	var first string
	for i, tr := range tries {
		a := tr.do()
		if a.code != 403 || a.errCode() != "enrol_code_invalid" || len(a.setCookies()) != 0 {
			t.Errorf("%s = %d %s, want 403 enrol_code_invalid", tr.name, a.code, a.body)
		}
		if i == 0 {
			first = same(a)
		} else if same(a) != first {
			t.Errorf("%s: the answer differs from the first refusal:\n  %s\n  %s", tr.name, same(a), first)
		}
	}
	// the code states that change with time or use: used, replaced, expired: the same answer again
	e.admin.codeUsed = true
	if a := e.enroll(b, good); same(a) != first {
		t.Errorf("a used code: %s, want %s", same(a), first)
	}
	e.admin.codeUsed = false
	fresh := e.side.issue(e.admin, 30*time.Minute) // replaces `good`
	if a := e.enroll(b, good); same(a) != first {
		t.Errorf("a replaced code: %s, want %s", same(a), first)
	}
	e.clock.advance(31 * time.Minute)
	if a := e.enroll(b, fresh); same(a) != first {
		t.Errorf("an expired code: %s, want %s", same(a), first)
	}
	if e.factorCalls() != 0 {
		t.Fatalf("the login service was asked %d times to make a factor for a code that was refused", e.factorCalls())
	}
	// the control: a live right code gets through, so every refusal above was the code's
	live := e.side.issue(e.admin, 30*time.Minute)
	if a := e.enroll(b, live); a.code != 200 || e.factorCalls() != 1 {
		t.Fatalf("control: the live code = %d %s (factor calls %d)", a.code, a.body, e.factorCalls())
	}
	// the typed spelling does not matter: lower case, spaces for hyphens
	e2 := newAdminEnv(t, 50)
	c2 := e2.side.issue(e2.admin, 30*time.Minute)
	b2, _, _ := e2.signIn()
	if a := e2.enroll(b2, strings.ToLower(strings.ReplaceAll(c2, "-", " "))); a.code != 200 {
		t.Errorf("a code typed in lower case with spaces = %d %s", a.code, a.body)
	}
	// and nothing of any code is in the log
	for _, leak := range []string{good, fresh, live, foreign, strings.ReplaceAll(strings.ToLower(live), "-", "")} {
		if strings.Contains(e.logs.String(), leak) || strings.Contains(strings.ToLower(e.logs.String()), strings.ToLower(leak)) {
			t.Errorf("a code is in the log: %s", e.logs.String())
		}
	}
}

func TestEnroll_ARightCodeMakesTheFactorAndTheCodeIsUsedOnlyByTheFirstVerifiedCode(t *testing.T) {
	e := newAdminEnv(t, 5)
	code := e.side.issue(e.admin, 30*time.Minute)
	b, rt, sid := e.signIn()

	a := e.enroll(b, code)
	if a.code != 200 || len(a.setCookies()) != 0 {
		t.Fatalf("enrol = %d %s", a.code, a.body)
	}
	o := a.obj(t)
	if o["factor_id"] != factorID || o["secret"] != "SECRET-TOTP-XYZ" || !strings.HasPrefix(o["uri"].(string), "otpauth://") || !strings.HasPrefix(o["qr_svg"].(string), "<svg") {
		t.Errorf("body = %v", o)
	}
	ft := e.admin.factors[factorID]
	if ft == nil || ft.verified || e.admin.codeUsed {
		t.Fatalf("after enrolling: the factor is %+v and the code used = %v: the factor is recorded unverified and the code is NOT used yet", ft, e.admin.codeUsed)
	}
	if e.side.sessions[sid] {
		t.Error("enrolling gave the session a row")
	}
	if m := e.me(b).obj(t); m["admin_mfa"] != "enrol" {
		t.Errorf("after enrolling and before the first code the state is %v, want enrol", m)
	}
	// a wrong code first: refused, nothing used, nothing recorded
	if x := e.verify(b, factorID, "000000"); x.code != 400 || x.errCode() != "mfa_invalid_code" || e.admin.codeUsed || e.side.sessions[sid] {
		t.Fatalf("a wrong first code = %d %s (code used %v)", x.code, x.body, e.admin.codeUsed)
	}
	// the right one: aal2, a new cookie, the code used, the factor registered and the NEW token's session has its row
	v := e.verify(b, factorID, totpCode)
	if v.code != 200 || v.obj(t)["aal"] != "aal2" {
		t.Fatalf("the first right code = %d %s", v.code, v.body)
	}
	if c := cookieValue(t, v); c == "" || c == rt {
		t.Errorf("the cookie was not renewed: %q", c)
	}
	nb := v.obj(t)["access_token"].(string)
	nsid := sessionIDOf(nb)
	if nsid == "" || !e.side.sessions[nsid] || !e.admin.codeUsed || !e.admin.factors[factorID].verified {
		t.Fatalf("after the first verification: session %q live=%v, code used=%v, factor verified=%v", nsid, e.side.sessions[nsid], e.admin.codeUsed, e.admin.factors[factorID].verified)
	}
	if m := e.me(nb).obj(t); m["admin_mfa"] != "ok" || m["admin_factor_id"] != factorID {
		t.Errorf("after the first verification me = %v, want ok", m)
	}
	// a replay of the code: the administrator now has a registered factor, so the very same code is the one refusal, and no second factor is made
	b2, _, _ := e.signIn()
	rep := e.enroll(b2, code)
	if rep.code != 403 || rep.errCode() != "enrol_code_invalid" || e.factorCalls() != 1 {
		t.Fatalf("a replay of the code = %d %s (factor calls %d), want 403 enrol_code_invalid and no new factor", rep.code, rep.body, e.factorCalls())
	}
	// nothing of the factor or the code in the log
	for _, leak := range []string{"SECRET-TOTP-XYZ", "otpauth", "<svg", b, nb, code, totpCode} {
		if strings.Contains(e.logs.String(), leak) {
			t.Errorf("the log holds %q", leak)
		}
	}
	// the Bearer was passed to GoTrue unchanged
	var seen bool
	for _, r := range e.gt.requests() {
		if r.Path == "/factors" && r.Header.Get("Authorization") == "Bearer "+b {
			seen = true
		}
	}
	if !seen {
		t.Error("the login service was not asked with the caller's own bearer")
	}
}

func TestVerify_OnlyTheFactorThePlatformEnrolledCountsAndNothingElseOpensASession(t *testing.T) {
	e := newAdminEnv(t, 5)
	b, _, sid := e.signIn()

	// (1) an authenticator enrolled at the login service directly, with the password alone: the factor exists and is verified THERE, the platform never saw it
	e.gt.mu.Lock()
	e.gt.verified = true
	e.gt.mu.Unlock()
	a1 := e.verify(b, factorID, totpCode)
	if a1.code != 400 || a1.errCode() != "mfa_invalid_code" || len(a1.setCookies()) != 0 {
		t.Fatalf("a factor the platform never enrolled = %d %s, want the wrong-code answer", a1.code, a1.body)
	}
	if e.gt.count("POST /factors/"+factorID+"/verify") != 0 || e.gt.count("POST /factors/"+factorID+"/challenge") != 0 {
		t.Error("the login service was asked to check a code of a factor the platform does not know")
	}
	if len(e.side.sessions) != 0 || e.side.count("CompleteVerification") != 0 {
		t.Errorf("a session row was written for an unregistered factor: %v", e.side.sessions)
	}
	// (2) an id that is no factor of the administrator at all is told apart from (1) by nothing
	if a2 := e.verify(b, otherFactor, totpCode); same(a2) != same(a1) {
		t.Errorf("an unregistered factor and an unknown id are told apart:\n  %s\n  %s", same(a1), same(a2))
	}

	// (3) the control: the same login with the factor enrolled through the platform (a code) is let in, and only then
	code := e.side.issue(e.admin, 30*time.Minute)
	if x := e.enroll(b, code); x.code != 200 {
		t.Fatalf("enrol = %d %s", x.code, x.body)
	}
	v := e.verify(b, factorID, totpCode)
	if v.code != 200 || !e.side.sessions[sessionIDOf(v.obj(t)["access_token"].(string))] {
		t.Fatalf("control: the registered factor = %d %s", v.code, v.body)
	}
	if sid == "" {
		t.Fatal("the first session has no id")
	}
}

func TestVerify_ARegisteredAdministratorSignsInAgainWithACodeAndTheNewSessionGetsItsRow(t *testing.T) {
	e := newAdminEnv(t, 5)
	_, _, first := e.enrolled()
	// a second sign-in: aal1, no row; a code makes the row
	b, _, second := e.signIn()
	if e.side.sessions[second] {
		t.Fatal("a sign-in with a password alone has a row")
	}
	if x := e.verify(b, factorID, "000000"); x.code != 400 || e.side.sessions[second] {
		t.Fatalf("a wrong code = %d (row %v)", x.code, e.side.sessions[second])
	}
	v := e.verify(b, factorID, totpCode)
	if v.code != 200 || !e.side.sessions[second] || !e.side.sessions[first] {
		t.Fatalf("a registered administrator's code = %d %s (rows: first %v, second %v)", v.code, v.body, e.side.sessions[first], e.side.sessions[second])
	}
	// the enrolment code was used once and is not asked again
	if !e.admin.codeUsed || e.side.count("CompleteVerification") != 2 {
		t.Errorf("code used %v, completions %d", e.admin.codeUsed, e.side.count("CompleteVerification"))
	}
}

func TestVerify_ACodeThatExpiredBetweenEnrolAndFirstVerifyIsRefusedAndWritesNothing(t *testing.T) {
	e := newAdminEnv(t, 5)
	code := e.side.issue(e.admin, 30*time.Minute)
	b, _, sid := e.signIn()
	if a := e.enroll(b, code); a.code != 200 {
		t.Fatalf("enrol = %d %s", a.code, a.body)
	}
	e.clock.advance(31 * time.Minute)
	a := e.verify(b, factorID, totpCode)
	if a.code != 403 || a.errCode() != "enrol_code_invalid" {
		t.Fatalf("a first verification after the code ran out = %d %s, want 403 enrol_code_invalid", a.code, a.body)
	}
	if e.gt.count("POST /factors/"+factorID+"/verify") != 0 || e.side.sessions[sid] || e.admin.factors[factorID].verified || e.admin.codeUsed {
		t.Error("something was done for a code that was no longer live")
	}
}

// rejectAfter lets the first okCalls verifications through and refuses every later one (a token the platform cannot use, as a clock that disagrees would make).
type rejectAfter struct {
	inner   TokenVerifier
	mu      sync.Mutex
	calls   int
	okCalls int
}

func (r *rejectAfter) Verify(ctx context.Context, bearer string) (auth.Claims, error) {
	r.mu.Lock()
	r.calls++
	n := r.calls
	r.mu.Unlock()
	if n > r.okCalls {
		return auth.Claims{}, auth.ErrExpired
	}
	return r.inner.Verify(ctx, bearer)
}

func TestVerify_ANewTokenThePlatformCannotUseWritesNoRowAndKeepsTheUserSignedIn(t *testing.T) {
	e := newAdminEnv(t, 5)
	code := e.side.issue(e.admin, 30*time.Minute)
	b, _, _ := e.signIn()
	if a := e.enroll(b, code); a.code != 200 {
		t.Fatalf("enrol = %d %s", a.code, a.body)
	}
	e.svc.verifier = &rejectAfter{inner: e.verifier, okCalls: 1} // the caller's token verifies; the NEW one does not
	a := e.verify(b, factorID, totpCode)
	if a.code != 503 || a.errCode() != "auth_unavailable" {
		t.Fatalf("a token the platform cannot use = %d %s", a.code, a.body)
	}
	if e.side.count("CompleteVerification") != 0 || len(e.side.sessions) != 0 || e.admin.codeUsed {
		t.Error("a row was written for a token the platform could not verify")
	}
	if cookieValue(t, a) == "" {
		t.Error("the new refresh token was lost: the user would be signed out by a failed step after GoTrue accepted the code")
	}
}

func TestVerify_ANonAdministratorIsPassedThroughAndNoRowIsWritten(t *testing.T) {
	e := newAdminEnv(t, 5)
	e.admin.active = false
	b, _, _ := e.signIn()
	e.gt.mu.Lock()
	e.gt.verified = true
	e.gt.mu.Unlock()
	a := e.verify(b, factorID, totpCode)
	if a.code != 200 || a.obj(t)["aal"] != "aal2" {
		t.Fatalf("a customer's code = %d %s, want the unchanged pass-through", a.code, a.body)
	}
	if len(e.side.sessions) != 0 || e.side.count("CompleteVerification") != 0 {
		t.Errorf("a row was written for a customer: %v", e.side.sessions)
	}
}

// ---- the attempt limit ----------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestEnroll_AfterTheLimitEveryRequestIsTooManyAttemptsEvenWithTheRightCodeUntilTheWindowEnds(t *testing.T) {
	e := newAdminEnv(t, 3)
	code := e.side.issue(e.admin, 24*time.Hour)
	b, _, _ := e.signIn()
	for i := 0; i < 3; i++ {
		if a := e.enroll(b, "0123-4567-89AB-CDEF-0123-4567-89AB-CDEF"); a.code != 403 || a.errCode() != "enrol_code_invalid" {
			t.Fatalf("failure %d = %d %s", i+1, a.code, a.body)
		}
	}
	checks := e.side.count("CheckCode")
	// locked: a wrong code and the RIGHT code alike are `429 rate_limited` with a Retry-After, and the code is not even looked at
	for name, c := range map[string]string{"a wrong code": "0123-4567-89AB-CDEF-0123-4567-89AB-CDEF", "the right code": code} {
		a := e.enroll(b, c)
		if a.code != 429 || a.errCode() != "rate_limited" {
			t.Fatalf("%s while locked = %d %s, want 429 rate_limited", name, a.code, a.body)
		}
		if ra, err := strconv.Atoi(a.header.Get("Retry-After")); err != nil || ra < 1 || ra > 15*60+1 {
			t.Errorf("%s while locked: Retry-After = %q", name, a.header.Get("Retry-After"))
		}
	}
	if e.side.count("CheckCode") != checks || e.factorCalls() != 0 {
		t.Fatalf("a locked request looked at the code (%d checks, was %d) or asked the login service (%d)", e.side.count("CheckCode"), checks, e.factorCalls())
	}
	// the lock does not stretch with the attempts that meet it, and it ends with the window
	e.clock.advance(14 * time.Minute)
	if a := e.enroll(b, code); a.code != 429 {
		t.Fatalf("14 minutes in = %d, want still locked", a.code)
	}
	e.clock.advance(2 * time.Minute)
	if a := e.enroll(b, code); a.code != 200 {
		t.Fatalf("16 minutes in, the right code = %d %s, want 200", a.code, a.body)
	}
	// the log says someone was refused, with the administrator's id and no code
	if !strings.Contains(e.logs.String(), "locked_out") || !strings.Contains(e.logs.String(), adminID) || strings.Contains(e.logs.String(), code) {
		t.Errorf("the log of a lock-out: %s", e.logs.String())
	}
}

func TestEnroll_TheAddressAndTheAdministratorAreCountedTogether(t *testing.T) {
	var ip string
	e := newAdminEnv(t, 2, func(c *Config) { c.ClientIP = func(*http.Request) string { return ip } })
	code := e.side.issue(e.admin, 24*time.Hour)
	b, _, _ := e.signIn()
	ip = "198.51.100.7"
	for i := 0; i < 2; i++ {
		e.enroll(b, strings.Repeat("a", 32))
	}
	// the administrator is locked from every address
	ip = "198.51.100.8"
	if a := e.enroll(b, code); a.code != 429 {
		t.Fatalf("the locked administrator from another address = %d, want 429", a.code)
	}
	e.clock.advance(16 * time.Minute)
	ip = "198.51.100.7"
	if a := e.enroll(b, code); a.code != 200 {
		t.Fatalf("after the window = %d %s", a.code, a.body)
	}
}

func TestAttempts_Limiter(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	a := newAttempts(3, AttemptWindow, clock.Now)
	if ok, _ := a.allow("admin:1", "ip:x"); !ok {
		t.Fatal("a key nobody failed for is locked")
	}
	a.fail("admin:1", "ip:x")
	a.fail("admin:1", "ip:x")
	if ok, _ := a.allow("admin:1", "ip:x"); !ok {
		t.Fatal("locked after two of three failures")
	}
	clock.advance(10 * time.Minute)
	a.fail("admin:1", "ip:x") // the third, inside the window of the first
	ok, wait := a.allow("admin:1")
	if ok || wait != AttemptWindow {
		t.Fatalf("after three failures: allowed=%v wait=%v, want locked for the whole window", ok, wait)
	}
	// the keys are independent: another administrator from the same address is locked by the address, and by nothing else
	if ok, _ := a.allow("admin:2", "ip:y"); !ok {
		t.Error("an unrelated administrator and address are locked")
	}
	if ok, _ := a.allow("admin:2", "ip:x"); ok {
		t.Error("the locked address let another administrator through")
	}
	// failures older than the window do not count
	b := newAttempts(3, AttemptWindow, clock.Now)
	b.fail("k")
	b.fail("k")
	clock.advance(16 * time.Minute)
	b.fail("k")
	if ok, _ := b.allow("k"); !ok {
		t.Error("two failures from 16 minutes ago and one now locked the key")
	}
	// a reset forgets the key
	b.fail("k")
	b.fail("k")
	if ok, _ := b.allow("k"); ok {
		t.Fatal("the control: three failures inside the window did not lock")
	}
	b.reset("k")
	if ok, _ := b.allow("k"); !ok {
		t.Error("a reset key is still locked")
	}
	a.reset("admin:1")
	if ok, _ := a.allow("admin:1"); !ok {
		t.Error("admin:1 is locked after its reset")
	}
	// a lock that has ended lets the key start again
	clock.advance(16 * time.Minute)
	if ok, _ := a.allow("ip:x"); !ok {
		t.Error("a lock that ended still refuses")
	}
}

func TestAttempts_TheTableHasAHardCapAndKeepsWhatIsLocked(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	a := newAttempts(2, AttemptWindow, clock.Now)
	a.fail("locked")
	a.fail("locked") // locked
	for i := 0; i < maxKeys+500; i++ {
		a.fail("k" + strconv.Itoa(i))
		clock.advance(time.Millisecond)
	}
	a.mu.Lock()
	n := len(a.keys)
	a.mu.Unlock()
	if n > maxKeys {
		t.Fatalf("the table holds %d keys, the cap is %d", n, maxKeys)
	}
	if ok, _ := a.allow("locked"); ok {
		t.Error("a locked key was dropped to make room")
	}
}

func TestDefaultClientIP_IsTheConnectionsOwnAndAnIPv6AddressIsItsSlash64(t *testing.T) {
	for remote, want := range map[string]string{
		"198.51.100.7:51234":        "198.51.100.7",
		"[2001:db8:1:2:3:4:5:6]:99": "2001:db8:1:2::/64",
		"[::ffff:198.51.100.9]:5":   "198.51.100.9",
		"garbage":                   "unknown",
	} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.RemoteAddr = remote
		if got := defaultClientIP(r); got != want {
			t.Errorf("%s = %q, want %q", remote, got, want)
		}
	}
}

// ---- the sign-out ---------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestLogout_RevokesTheAdministratorsRowBeforeGoTrueEndsTheSession(t *testing.T) {
	e := newAdminEnv(t, 5)
	nb, rt, sid := e.enrolled()
	if !e.side.sessions[sid] {
		t.Fatal("precondition: the session has no row")
	}
	out := e.do(req{path: "/session/logout", cookie: rt})
	if out.code != 204 || out.body != "" {
		t.Fatalf("logout = %d %q", out.code, out.body)
	}
	if e.side.sessions[sid] {
		t.Fatal("the row is still live after the sign-out")
	}
	ev := e.trail.list()
	row, gt := -1, -1
	for i, x := range ev {
		if x == "row:revoked" && row < 0 {
			row = i
		}
		if x == "gotrue:logout" {
			gt = i
		}
	}
	if row < 0 || gt < 0 || row > gt {
		t.Fatalf("the order of the sign-out is %v: the row must be revoked before GoTrue ends the session", ev)
	}
	// the token that was issued before the sign-out names a session whose row is gone
	if st, _ := e.side.Standing(context.Background(), userID, sessionIDOf(nb)); st.SessionLive {
		t.Error("the old token's session is still live for the platform")
	}
	if len(out.setCookies()) != 1 || cookieValue(t, out) != "" {
		t.Errorf("the cookie was not cleared: %v", out.setCookies())
	}
}

func TestLogout_ABearerNamesTheSessionSoTheRowGoesEvenWhenGoTrueCannotBeAsked(t *testing.T) {
	e := newAdminEnv(t, 5)
	nb, _, sid := e.enrolled()
	e.gt.setForce("POST /token", 500, errJSON(500, "unexpected_failure")) // the refresh inside the logout fails: GoTrue is down
	out := e.do(req{path: "/session/logout", cookie: "rt-whatever", bearer: nb})
	if out.code != 204 {
		t.Fatalf("logout = %d %s", out.code, out.body)
	}
	if e.side.sessions[sid] {
		t.Fatal("the row is live after a sign-out that carried the session's own token")
	}
	// no cookie at all, only the token: the row goes, GoTrue is not asked
	e2 := newAdminEnv(t, 5)
	nb2, _, sid2 := e2.enrolled()
	before := e2.gt.calls()
	if out := e2.do(req{path: "/session/logout", bearer: nb2}); out.code != 204 || e2.side.sessions[sid2] || e2.gt.calls() != before {
		t.Fatalf("a sign-out with only the token: %d, row live %v, GoTrue calls %d", out.code, e2.side.sessions[sid2], e2.gt.calls()-before)
	}
}

func TestLogout_ARowThatCannotBeRevokedIsNotASignOut(t *testing.T) {
	e := newAdminEnv(t, 5)
	_, rt, sid := e.enrolled()
	e.side.failRevoke = true
	out := e.do(req{path: "/session/logout", cookie: rt})
	if out.code != 503 || out.errCode() != "auth_unavailable" {
		t.Fatalf("logout with the database down = %d %s, want 503 auth_unavailable", out.code, out.body)
	}
	for _, x := range e.trail.list() {
		if x == "gotrue:logout" {
			t.Fatal("GoTrue was asked to end the session although the platform's row could not be revoked")
		}
	}
	if !e.side.sessions[sid] {
		t.Fatal("the control: the row was revoked although the revocation failed")
	}
	newRT := cookieValue(t, out)
	if newRT == "" || newRT == rt {
		t.Fatalf("the cookie after a failed sign-out = %q, want the rotated token (the old one is spent) so that the retry finds the session", newRT)
	}
	// the retry, with the database back
	e.side.failRevoke = false
	again := e.do(req{path: "/session/logout", cookie: newRT})
	if again.code != 204 || e.side.sessions[sid] {
		t.Fatalf("the retry = %d (row live %v)", again.code, e.side.sessions[sid])
	}
}

func TestRefresh_KeepsTheSameSessionSoTheSameRowStillCounts(t *testing.T) {
	e := newAdminEnv(t, 5)
	_, rt, sid := e.enrolled()
	a := e.do(req{path: "/session/refresh", cookie: rt})
	if a.code != 200 {
		t.Fatalf("refresh = %d %s", a.code, a.body)
	}
	nb := a.obj(t)["access_token"].(string)
	if sessionIDOf(nb) != sid {
		t.Fatalf("a refresh changed the session: %q -> %q", sid, sessionIDOf(nb))
	}
	if m := e.me(nb).obj(t); m["admin_mfa"] != "ok" {
		t.Errorf("after a refresh me = %v, want ok", m)
	}
}

func TestSessionIDOf_ReadsOnlyACanonicalUUIDOfThePayload(t *testing.T) {
	good := jwt(map[string]any{"session_id": "5e55e550-0000-4000-8000-000000000001"})
	if got := sessionIDOf(good); got != "5e55e550-0000-4000-8000-000000000001" {
		t.Errorf("the id = %q", got)
	}
	for name, tok := range map[string]string{
		"no claim":            jwt(map[string]any{"sub": "x"}),
		"not a uuid":          jwt(map[string]any{"session_id": "abc"}),
		"upper case":          jwt(map[string]any{"session_id": "5E55E550-0000-4000-8000-000000000001"}),
		"a number":            jwt(map[string]any{"session_id": 5}),
		"two segments":        "a.b",
		"not base64":          "a.!!!.c",
		"empty":               "",
		"a path in the claim": jwt(map[string]any{"session_id": "../../etc"}),
	} {
		if got := sessionIDOf(tok); got != "" {
			t.Errorf("%s: read %q", name, got)
		}
	}
}

func TestNew_TheAdminSideComesWhole(t *testing.T) {
	e := newEnv(t)
	base := Config{Auth: e.svc.auth, MaxAge: 30 * 24 * time.Hour}
	whole := base
	whole.Verifier, whole.Admins, whole.AdminSessionTTL, whole.EnrolAttempts = &fakeVerifier{}, newFakeAdminSide(time.Now, nil), 12*time.Hour, 5
	if _, err := New(whole); err != nil {
		t.Fatalf("control: %v", err)
	}
	for name, mutate := range map[string]func(*Config){
		"a verifier and no admin side":     func(c *Config) { c.Admins = nil },
		"an admin side and no verifier":    func(c *Config) { c.Verifier = nil },
		"no session lifetime":              func(c *Config) { c.AdminSessionTTL = 0 },
		"a session lifetime under an hour": func(c *Config) { c.AdminSessionTTL = 59 * time.Minute },
		"a session lifetime over a week":   func(c *Config) { c.AdminSessionTTL = 169 * time.Hour },
		"no attempt limit":                 func(c *Config) { c.EnrolAttempts = 0 },
		"an attempt limit over 100":        func(c *Config) { c.EnrolAttempts = 101 },
	} {
		c := whole
		mutate(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// none at all is a valid platform: it enrols nobody
	if _, err := New(base); err != nil {
		t.Errorf("a service with no admin side: %v", err)
	}
}

func TestEnrolmentCodes_NeverReachALogOrAnAnswerOtherThanTheirOwn(t *testing.T) {
	e := newAdminEnv(t, 5)
	code := e.side.issue(e.admin, 30*time.Minute)
	canonical, _ := enrolcode.Normalize(code)
	b, rt, _ := e.signIn()
	answers := []answer{e.enroll(b, code), e.enroll(b, "wrong"), e.verify(b, factorID, totpCode), e.me(b), e.do(req{path: "/session/logout", cookie: rt})}
	for _, a := range answers {
		if strings.Contains(a.body, code) || strings.Contains(a.body, canonical) {
			t.Errorf("an answer echoes the code: %s", a.body)
		}
	}
	for _, leak := range []string{code, canonical, strings.ToLower(code), enrolcode.Hash(canonical)} {
		if strings.Contains(e.logs.String(), leak) {
			t.Errorf("the log holds a code or its hash: %s", e.logs.String())
		}
	}
}
