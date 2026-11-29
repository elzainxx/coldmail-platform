package session

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/clientip"
	"github.com/coldmail-platform/platform/internal/ratelimit"
)

// The rate limits of the session routes (limits.go; Phase 8, chunk B4). Every test has its paired control: what bites at N+1 passes at N, a limit that holds for one key does not for the next, and the
// same sequence with the limiter switched off is never refused.

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newClock() *testClock { return &testClock{t: time.Unix(1_800_000_000, 0)} }

// limited builds a set in which only the named rates are small (everything else is 1000 a minute, so a test sees the one limit it is about).
func limited(t *testing.T, clk *testClock, mut ...func(*ratelimit.SetConfig)) *ratelimit.Set {
	t.Helper()
	c := ratelimit.SetConfig{Enabled: true, LoginPerMinuteIP: 1000, LoginPerMinuteAccount: 1000, RefreshPerMinuteIP: 1000, SessionPerMinuteIP: 1000, APIPerMinuteUser: 1000, APIAnonPerMinuteIP: 1000,
		AdminPerMinute: 1000, UnsubscribePerMinuteIP: 1000, MaxKeys: 1000, Now: clk.now}
	for _, m := range mut {
		m(&c)
	}
	s, err := ratelimit.NewSet(c)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// from sends a request as if it came from a connection with the given remote address.
func (e *env) from(remote string, q req, xff ...string) answer {
	e.t.Helper()
	r := e.build(q)
	r.RemoteAddr = remote
	for _, v := range xff {
		r.Header.Add("X-Forwarded-For", v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, r)
	return answer{code: rec.Code, header: rec.Header(), body: rec.Body.String()}
}

func wrongLogin(email string) req {
	return req{path: "/session/login", body: `{"email":"` + email + `","password":"wrong-password-XYZ"}`, noWalls: true}
}

func rightLogin() req {
	return req{path: "/session/login", body: `{"email":"` + userEmail + `","password":"` + userPassword + `"}`, noWalls: true}
}

// the shape of a 429 with the request id and the wait taken out: what must be the same whoever and whatever was asked
func shape429(a answer) string {
	return strconv.Itoa(a.code) + " " + requestIDRe.ReplaceAllString(a.body, "REQ") + " " + a.header.Get("Cache-Control") + " " + a.header.Get("Content-Type")
}

func TestLimits_LoginBitesAtNPlusOnePerAddressAndGoTrueIsNotAskedOnce(t *testing.T) {
	clk := newClock()
	e := newEnv(t, func(c *Config) { c.Limits = limited(t, clk, func(s *ratelimit.SetConfig) { s.LoginPerMinuteIP = 3 }) })
	for i := 0; i < 3; i++ { // the control: N wrong passwords from one address, each for another account (so the account bucket is not what is tested), all reach GoTrue
		a := e.from("198.51.100.5:4000", wrongLogin("guess"+strconv.Itoa(i)+"@example.test"))
		if a.code != 401 || a.errCode() != "invalid_credentials" {
			t.Fatalf("attempt %d of 3 = %d %s, want 401", i+1, a.code, a.body)
		}
	}
	before := e.gt.count("POST /token?password")
	a := e.from("198.51.100.5:4001", wrongLogin("guess9@example.test"))
	if a.code != 429 || a.errCode() != "rate_limited" {
		t.Fatalf("the 4th attempt of a limit of 3 = %d %s, want 429 rate_limited", a.code, a.body)
	}
	if got := e.gt.count("POST /token?password"); got != before {
		t.Fatalf("a limited attempt reached GoTrue (%d calls before, %d after)", before, got)
	}
	ra, err := strconv.Atoi(a.header.Get("Retry-After"))
	if err != nil || ra != 20 { // 3 a minute: one token every 20 seconds
		t.Fatalf("Retry-After = %q, want 20", a.header.Get("Retry-After"))
	}
	// even the RIGHT password is refused while limited (the limit comes before the check, so it cannot be used to find a password)
	if r := e.from("198.51.100.5:4002", rightLogin()); r.code != 429 {
		t.Fatalf("the right password while limited = %d, want 429", r.code)
	}
	// another address has its own bucket
	if r := e.from("198.51.100.6:4000", wrongLogin("guess0@example.test")); r.code != 401 {
		t.Fatalf("another address was limited too: %d", r.code)
	}
	// the wait is real: 19 seconds later still refused, 21 seconds later one more attempt
	clk.advance(19 * time.Second)
	if r := e.from("198.51.100.5:4003", wrongLogin("guess1@example.test")); r.code != 429 {
		t.Fatalf("19 seconds later = %d, want still 429", r.code)
	}
	clk.advance(2 * time.Second)
	if r := e.from("198.51.100.5:4004", wrongLogin("guess2@example.test")); r.code != 401 {
		t.Fatalf("21 seconds later = %d, want one attempt back", r.code)
	}
	// the control of the whole test: with no limiter the same sequence is never refused
	free := newEnv(t)
	for i := 0; i < 20; i++ {
		if r := free.from("198.51.100.5:4000", wrongLogin("guess"+strconv.Itoa(i)+"@example.test")); r.code != 401 {
			t.Fatalf("with no limiter attempt %d = %d", i+1, r.code)
		}
	}
}

func TestLimits_LoginPerAccountBitesAtNPlusOneFromAnyAddressAndLocksNoOtherAccount(t *testing.T) {
	clk := newClock()
	e := newEnv(t, func(c *Config) {
		c.Limits = limited(t, clk, func(s *ratelimit.SetConfig) { s.LoginPerMinuteAccount = 2 })
	})
	// the same account from three different addresses: two guesses pass (the control), the third is refused whoever sends it
	for i, remote := range []string{"203.0.113.1:1", "203.0.113.2:1"} {
		if a := e.from(remote, wrongLogin(userEmail)); a.code != 401 {
			t.Fatalf("guess %d at the account = %d", i+1, a.code)
		}
	}
	if a := e.from("203.0.113.3:1", wrongLogin(userEmail)); a.code != 429 {
		t.Fatalf("the 3rd guess at one account from a third address = %d, want 429", a.code)
	}
	// the account name is judged however it is spelled
	if a := e.from("203.0.113.4:1", wrongLogin("  "+strings.ToUpper(userEmail))); a.code != 429 {
		t.Fatalf("another spelling of the account = %d, want 429 (one account, one bucket)", a.code)
	}
	// ... and the OTHER accounts of the same address are not locked (the address has its own, large, allowance)
	for _, remote := range []string{"203.0.113.1:1", "203.0.113.3:1"} {
		if a := e.from(remote, wrongLogin("somebody-else@example.test")); a.code != 401 {
			t.Fatalf("another account from %s = %d: one account's lock-out spread", remote, a.code)
		}
	}
	// the right password for the locked account is refused too: the limit is before the check
	if a := e.from("203.0.113.9:1", rightLogin()); a.code != 429 {
		t.Fatalf("the right password at a locked account = %d, want 429", a.code)
	}
	clk.advance(31 * time.Second) // 2 a minute: one token every 30 seconds
	if a := e.from("203.0.113.9:1", rightLogin()); a.code != 200 {
		t.Fatalf("after the wait the right password = %d %s", a.code, a.body)
	}
}

func TestLimits_TheAccountLimitDoesNotRevealWhetherTheAccountExists(t *testing.T) {
	clk := newClock()
	e := newEnv(t, func(c *Config) {
		c.Limits = limited(t, clk, func(s *ratelimit.SetConfig) { s.LoginPerMinuteAccount = 2 })
	})
	shapes := map[string][]string{}
	for name, email := range map[string]string{"an account that exists": userEmail, "an account that does not": "nobody-at-all@example.test"} {
		for i := 0; i < 2; i++ {
			a := e.from("203.0.113.1"+strconv.Itoa(i)+":1", wrongLogin(email))
			shapes[name] = append(shapes[name], shape429(a))
		}
		a := e.from("203.0.113.20:1", wrongLogin(email))
		if a.code != 429 {
			t.Fatalf("%s: the 3rd attempt = %d, want 429", name, a.code)
		}
		shapes[name] = append(shapes[name], shape429(a))
		// the wait is the bucket's, the same for both
		if a.header.Get("Retry-After") != "30" {
			t.Errorf("%s: Retry-After = %q, want 30", name, a.header.Get("Retry-After"))
		}
	}
	a, b := shapes["an account that exists"], shapes["an account that does not"]
	for i := range a {
		if a[i] != b[i] {
			t.Errorf("answer %d differs between an account that exists and one that does not:\n  exists:      %s\n  does not:    %s", i+1, a[i], b[i])
		}
	}
	if !strings.Contains(a[2], "rate_limited") || strings.Contains(a[2], userEmail) {
		t.Errorf("the 429 is %s", a[2])
	}
}

func TestLimits_SuccessAndAnOutageGiveTheTokensBackSoOnlyGuessesAreCounted(t *testing.T) {
	clk := newClock()
	e := newEnv(t, func(c *Config) {
		c.Limits = limited(t, clk, func(s *ratelimit.SetConfig) { s.LoginPerMinuteIP = 2; s.LoginPerMinuteAccount = 2 })
	})
	// a person who signs in again and again from one address is never limited (each success gives its tokens back)
	for i := 0; i < 8; i++ {
		if a := e.from("198.51.100.5:1", rightLogin()); a.code != 200 {
			t.Fatalf("sign-in %d = %d %s", i+1, a.code, a.body)
		}
	}
	// an outage at the sign-in service is not a guess either
	e.gt.setForce("POST /token", 503, errJSON(503, "unavailable"))
	for i := 0; i < 8; i++ {
		if a := e.from("198.51.100.5:1", wrongLogin("x@example.test")); a.code == 429 {
			t.Fatalf("attempt %d during an outage was limited", i+1)
		}
	}
	e.gt.clearForce()
	// the control: wrong passwords are counted
	n := 0
	for i := 0; i < 5; i++ {
		if a := e.from("198.51.100.6:1", wrongLogin("y"+strconv.Itoa(i)+"@example.test")); a.code == 401 {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d wrong passwords passed the limit of 2", n)
	}
}

func TestLimits_AForgedForwardedForFromAnUntrustedPeerChoosesNoBucketAndATrustedProxyGivesEachClientItsOwn(t *testing.T) {
	clk := newClock()
	trusted := clientip.New([]netip.Prefix{netip.MustParsePrefix("10.1.0.0/16")})
	e := newEnv(t, func(c *Config) {
		c.Limits = limited(t, clk, func(s *ratelimit.SetConfig) { s.LoginPerMinuteIP = 3; s.Client = trusted })
	})
	// an attacker straight at the service rotates a forged client address in X-Forwarded-For: still ONE bucket, its own
	passed := 0
	for i := 0; i < 15; i++ {
		a := e.from("203.0.113.7:4000", wrongLogin("g"+strconv.Itoa(i)+"@example.test"), "198.51.100."+strconv.Itoa(10+i))
		if a.code == 401 {
			passed++
		}
	}
	if passed != 3 {
		t.Fatalf("a forged X-Forwarded-For bought %d guesses, want the 3 of its own bucket", passed)
	}
	// the control: the proxy the platform trusts, with a different real client each time, gets a bucket for each
	passed = 0
	for i := 0; i < 15; i++ {
		a := e.from("10.1.0.5:4000", wrongLogin("h"+strconv.Itoa(i)+"@example.test"), "198.51.100."+strconv.Itoa(10+i))
		if a.code == 401 {
			passed++
		}
	}
	if passed != 15 {
		t.Fatalf("15 clients behind the trusted proxy got %d guesses, want 15 (a bucket each)", passed)
	}
	// and one client behind that proxy cannot use up the allowance of the next
	for i := 0; i < 3; i++ {
		e.from("10.1.0.5:4000", wrongLogin("k"+strconv.Itoa(i)+"@example.test"), "198.51.100.200")
	}
	if a := e.from("10.1.0.5:4000", wrongLogin("k9@example.test"), "198.51.100.200"); a.code != 429 {
		t.Fatalf("a client's 4th guess behind the proxy = %d", a.code)
	}
	if a := e.from("10.1.0.5:4000", wrongLogin("k9@example.test"), "198.51.100.201"); a.code != 401 {
		t.Fatalf("the next client was limited by the previous one: %d", a.code)
	}
	// the enrolment attempt limit counts the same address (Config.ClientIP defaults to the limiter's)
	if got := e.svc.clientIP(httpRequest("10.1.0.5:1", "198.51.100.77")); got != "198.51.100.77" {
		t.Errorf("the session's own client address behind the proxy is %q", got)
	}
	if got := e.svc.clientIP(httpRequest("203.0.113.7:1", "198.51.100.77")); got != "203.0.113.7" {
		t.Errorf("the session's own client address with a forged header is %q", got)
	}
}

func httpRequest(remote, xff string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = remote
	r.Header.Set("X-Forwarded-For", xff)
	return r
}

func TestLimits_RefreshIsLimitedPerAddressAfterTheCSRFWallsSoAPageOfAnotherSiteSpendsNothing(t *testing.T) {
	clk := newClock()
	e := newEnv(t, func(c *Config) { c.Limits = limited(t, clk, func(s *ratelimit.SetConfig) { s.RefreshPerMinuteIP = 3 }) })
	// forty cross-site posts at the victim's browser: every one is refused by the walls and none of them spends the victim's allowance
	for i := 0; i < 40; i++ {
		if a := e.from("198.51.100.5:1", req{path: "/session/refresh", noWalls: true}); a.code != 403 || a.errCode() != "csrf_refused" {
			t.Fatalf("a request without the walls = %d %s, want 403 csrf_refused", a.code, a.body)
		}
	}
	// the user's own refreshes still have all three tokens (the control), and the 4th is the limit
	for i := 0; i < 3; i++ {
		if a := e.from("198.51.100.5:1", req{path: "/session/refresh"}); a.code != 401 || a.errCode() != "no_session" {
			t.Fatalf("refresh %d of 3 = %d %s", i+1, a.code, a.body)
		}
	}
	a := e.from("198.51.100.5:1", req{path: "/session/refresh"})
	if a.code != 429 || a.errCode() != "rate_limited" || a.header.Get("Retry-After") != "20" {
		t.Fatalf("the 4th refresh = %d %s (Retry-After %q)", a.code, a.body, a.header.Get("Retry-After"))
	}
	if len(a.setCookies()) != 0 {
		t.Errorf("a limited refresh touched the cookie: %v", a.setCookies())
	}
	if a := e.from("198.51.100.6:1", req{path: "/session/refresh"}); a.code != 401 {
		t.Fatalf("another address = %d", a.code)
	}
}

func TestLimits_ForgotIsLimitedPerAddressAndPerAccountAndAnswersAlikeForAnyName(t *testing.T) {
	clk := newClock()
	e := newEnv(t, func(c *Config) {
		c.Limits = limited(t, clk, func(s *ratelimit.SetConfig) { s.SessionPerMinuteIP = 4; s.LoginPerMinuteAccount = 2 })
	})
	forgot := func(remote, email string) answer {
		return e.from(remote, req{path: "/session/forgot", body: `{"email":"` + email + `"}`, noWalls: true})
	}
	// per account: two recovery mails for one name pass (a name that exists and one that does not alike), the third is refused whoever asks
	for _, email := range []string{userEmail, "nobody@example.test"} {
		for i, remote := range []string{"203.0.113.1:1", "203.0.113.2:1"} {
			if a := forgot(remote, email); a.code != 202 {
				t.Fatalf("%s: request %d = %d", email, i+1, a.code)
			}
		}
		if a := forgot("203.0.113.3:1", email); a.code != 429 || a.errCode() != "rate_limited" {
			t.Fatalf("%s: the 3rd request = %d %s, want 429", email, a.code, a.body)
		}
	}
	calls := e.gt.count("POST /recover")
	if calls != 4 {
		t.Fatalf("GoTrue was asked for %d recovery mails, want the 4 that passed", calls)
	}
	// a failed sign-in run does not spend the recovery allowance (its own bucket)
	for i := 0; i < 2; i++ {
		e.from("203.0.113.40:1", wrongLogin("third@example.test"))
	}
	if a := forgot("203.0.113.40:1", "third@example.test"); a.code != 202 {
		t.Fatalf("a recovery mail after two failed sign-ins = %d", a.code)
	}
	// per address: 4 a minute across any names
	for i := 0; i < 4; i++ {
		forgot("203.0.113.50:1", "n"+strconv.Itoa(i)+"@example.test")
	}
	if a := forgot("203.0.113.50:1", "n9@example.test"); a.code != 429 {
		t.Fatalf("the 5th request of an address = %d, want 429", a.code)
	}
}

func TestLimits_ASecondFactorCodeIsLimitedPerVerifiedUserWhateverAddressItComesFrom(t *testing.T) {
	clk := newClock()
	e := newAdminEnv(t, 5, func(c *Config) {
		c.Limits = limited(t, clk, func(s *ratelimit.SetConfig) { s.LoginPerMinuteAccount = 3 })
	})
	code := e.side.issue(e.admin, 30*time.Minute)
	b, _, _ := e.signIn()
	if a := e.enroll(b, code); a.code != 200 {
		t.Fatalf("enrol = %d %s", a.code, a.body)
	}
	verifyFrom := func(remote, c string) answer {
		return e.from(remote, req{path: "/session/mfa/verify", body: jsonBody("factor_id", factorID, "code", c), bearer: b, noWalls: true})
	}
	// three wrong codes from three different addresses are refused as wrong (the control), the 4th is the limit even with the RIGHT code
	for i, remote := range []string{"203.0.113.1:1", "203.0.113.2:1", "203.0.113.3:1"} {
		if a := verifyFrom(remote, "00000"+strconv.Itoa(i)); a.code != 400 || a.errCode() != "mfa_invalid_code" {
			t.Fatalf("wrong code %d = %d %s", i+1, a.code, a.body)
		}
	}
	a := verifyFrom("203.0.113.4:1", totpCode)
	if a.code != 429 || a.errCode() != "rate_limited" {
		t.Fatalf("the 4th code for one user (the right one) = %d %s, want 429", a.code, a.body)
	}
	if e.gt.count("POST /factors/"+factorID+"/verify") != 3 {
		t.Fatalf("GoTrue saw %d verifications, want the 3 that were not limited", e.gt.count("POST /factors/"+factorID+"/verify"))
	}
	clk.advance(21 * time.Second) // 3 a minute: one token every 20 seconds
	if a := verifyFrom("203.0.113.4:1", totpCode); a.code != 200 || a.obj(t)["aal"] != "aal2" {
		t.Fatalf("after the wait the right code = %d %s", a.code, a.body)
	}
}

func TestLimits_TheOtherSessionRoutesShareTheAddressAllowanceAndASwitchedOffLimiterRefusesNothing(t *testing.T) {
	clk := newClock()
	e := newEnv(t, func(c *Config) { c.Limits = limited(t, clk, func(s *ratelimit.SetConfig) { s.SessionPerMinuteIP = 3 }) })
	bearer := e.gt.mintBearer()
	me := req{method: http.MethodGet, path: "/session/me", bearer: bearer, noWalls: true}
	for i := 0; i < 3; i++ {
		if a := e.from("198.51.100.5:1", me); a.code != 200 {
			t.Fatalf("/session/me %d of 3 = %d %s", i+1, a.code, a.body)
		}
	}
	for _, q := range []req{
		me,
		{path: "/session/password", body: `{"password":"a-new-password"}`, bearer: bearer, noWalls: true},
		{path: "/session/mfa/enroll", body: `{"enrolment_code":"x"}`, bearer: bearer, noWalls: true},
		{path: "/session/logout"},
	} {
		if a := e.from("198.51.100.5:1", q); a.code != 429 {
			t.Errorf("%s over the allowance = %d, want 429", q.path, a.code)
		}
	}
	// a request that is not one of these (no Bearer) costs nothing and is told so, limited address or not
	if a := e.from("198.51.100.5:1", req{method: http.MethodGet, path: "/session/me", noWalls: true}); a.code != 401 {
		t.Errorf("a request without a Bearer from the limited address = %d, want the 401 (it never took a token)", a.code)
	}
	// a switched-off limiter (the dial false) and a nil one refuse nothing
	off := newEnv(t, func(c *Config) {
		c.Limits = limited(t, clk, func(s *ratelimit.SetConfig) { s.Enabled = false; s.SessionPerMinuteIP = 0 })
	})
	ob := off.gt.mintBearer()
	for i := 0; i < 30; i++ {
		if a := off.from("198.51.100.5:1", req{method: http.MethodGet, path: "/session/me", bearer: ob, noWalls: true}); a.code != 200 {
			t.Fatalf("with the limiter off request %d = %d", i+1, a.code)
		}
	}
}
