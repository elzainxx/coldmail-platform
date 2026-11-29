package ratelimit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/clientip"
	"github.com/coldmail-platform/platform/internal/metrics"
)

func smallConfig(clk *fakeClock, mut ...func(*SetConfig)) SetConfig {
	c := SetConfig{
		Enabled: true, LoginPerMinuteIP: 3, LoginPerMinuteAccount: 2, RefreshPerMinuteIP: 4, SessionPerMinuteIP: 5, APIPerMinuteUser: 6, APIAnonPerMinuteIP: 3, AdminPerMinute: 4, UnsubscribePerMinuteIP: 3,
		MaxKeys: 1000, Now: clk.now,
	}
	for _, m := range mut {
		m(&c)
	}
	return c
}

func newSet(t *testing.T, clk *fakeClock, mut ...func(*SetConfig)) *Set {
	t.Helper()
	s, err := NewSet(smallConfig(clk, mut...))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func request(remote string, xff ...string) *http.Request {
	r := httptest.NewRequest("POST", "/x", nil)
	r.RemoteAddr = remote
	for _, v := range xff {
		r.Header.Add("X-Forwarded-For", v)
	}
	return r
}

func TestClasses_AreTheClosedListAndTheCounterTableHasARowForEach(t *testing.T) {
	if len(classes) != numClasses {
		t.Fatalf("%d classes, the counter table has %d rows", len(classes), numClasses)
	}
	seen := map[Class]bool{}
	for _, c := range Classes() {
		if seen[c] || !regexp.MustCompile(`^[a-z_]+$`).MatchString(string(c)) {
			t.Errorf("class %q is repeated or is not a plain word", c)
		}
		seen[c] = true
	}
	if len(decisions) != 4 {
		t.Fatalf("%d decisions", len(decisions))
	}
	// every (allowed, shared) combination maps to its own row
	idx := map[int]bool{}
	for _, d := range []Decision{{Allowed: true}, {}, {Allowed: true, Shared: true}, {Shared: true}} {
		idx[decisionIndex(d)] = true
	}
	if len(idx) != 4 {
		t.Fatalf("the four decisions map to %d rows", len(idx))
	}
}

func TestNewSet_RefusesARateThatCannotWorkNamingTheClassAndAnEnabledFalseBuildsNothing(t *testing.T) {
	clk := newClock()
	if _, err := NewSet(smallConfig(clk, func(c *SetConfig) { c.AdminPerMinute = 0 })); err == nil || !strings.Contains(err.Error(), string(ClassAdmin)) {
		t.Fatalf("a zero admin rate: %v", err)
	}
	off := newSet(t, clk, func(c *SetConfig) { c.Enabled = false; c.LoginPerMinuteIP = 0 }) // a disabled set needs no rates
	if off.Enabled() || off.Limiter(ClassLoginIP) != nil {
		t.Fatal("a disabled set has limiters")
	}
	for i := 0; i < 1000; i++ {
		if d := off.Allow(ClassLoginIP, "k"); !d.Allowed {
			t.Fatalf("a disabled set refused request %d", i)
		}
	}
	for _, st := range off.Stats() {
		for d, n := range st.Decisions {
			if n != 0 {
				t.Errorf("a disabled set counted %s/%s = %d", st.Class, d, n)
			}
		}
	}
	// the control: the same configuration, enabled, does refuse
	on := newSet(t, clk)
	n := 0
	for i := 0; i < 10; i++ {
		if on.Allow(ClassLoginIP, "k").Allowed {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("an enabled set let %d of 10 through, want its rate 3", n)
	}
	var nilSet *Set
	if !nilSet.Allow(ClassLoginIP, "k").Allowed || nilSet.Enabled() {
		t.Fatal("a nil set limits")
	}
}

func TestAccountKey_IsTheSameForOneNameAndNeverTheName(t *testing.T) {
	clk := newClock()
	s := newSet(t, clk)
	a := s.AccountKey("Alice@Example.test")
	if a != s.AccountKey("  alice@example.test ") || a != s.AccountKey("ALICE@EXAMPLE.TEST") {
		t.Fatal("two spellings of one name are two accounts")
	}
	if a == s.AccountKey("bob@example.test") {
		t.Fatal("two names share a key")
	}
	if strings.Contains(a, "alice") || len(a) != 32 || !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(a) {
		t.Fatalf("the key %q is not a 128-bit hash", a)
	}
	// a second process (a second set) has its own key, so a memory dump of one cannot be matched against another's
	if newSet(t, clk).AccountKey("alice@example.test") == a {
		t.Fatal("two sets hash with the same key")
	}
}

func TestReject_IsTheEnvelopeWithAFixedMessageARetryAfterAndNoDetail(t *testing.T) {
	r := request("192.0.2.1:1")
	w := httptest.NewRecorder()
	Reject(w, r, Decision{RetryAfter: 2500 * time.Millisecond})
	res := w.Result()
	if res.StatusCode != 429 {
		t.Fatalf("status %d", res.StatusCode)
	}
	if got := res.Header.Get("Retry-After"); got != "3" {
		t.Fatalf("Retry-After %q, want 3 (2.5 seconds rounded up)", got)
	}
	if res.Header.Get("Cache-Control") != "no-store" || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("headers %v", res.Header)
	}
	var env struct {
		Error map[string]any `json:"error"`
	}
	body := w.Body.Bytes()
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatal(err)
	}
	if env.Error["code"] != "rate_limited" || env.Error["message"] != Message {
		t.Fatalf("envelope %v", env.Error)
	}
	if _, has := env.Error["details"]; has {
		t.Fatal("the 429 carries details")
	}
	for k := range env.Error {
		if k != "code" && k != "message" && k != "request_id" {
			t.Errorf("unexpected member %q", k)
		}
	}
	for d, want := range map[string]int{"0": 1, "1ns": 1, "999ms": 1, "1s": 1, "1001ms": 2, "59s": 59, "2h": 3600} {
		dur, _ := time.ParseDuration(d)
		if got := RetryAfterSeconds(dur); got != want {
			t.Errorf("RetryAfterSeconds(%s) = %d, want %d", d, got, want)
		}
	}
	if !bytes.Contains(body, []byte("rate_limited")) {
		t.Fatal("control: the body does not even name the code")
	}
}

func TestSetMetrics_EveryClassAndDecisionHasASeriesAndNothingElseIs(t *testing.T) {
	clk := newClock()
	s := newSet(t, clk, func(c *SetConfig) { c.MaxKeys = 1 })
	for i := 0; i < 5; i++ {
		s.Allow(ClassLoginIP, "a") // 3 allowed, 2 limited
	}
	s.Allow(ClassLoginIP, "b") // no room: the overflow bucket decides
	reg := metrics.NewRegistry()
	s.Register(reg)
	var out bytes.Buffer
	if err := reg.Write(&out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	series := regexp.MustCompile(`(?m)^coldmail_ratelimit_decisions_total\{class="([a-z_]+)",decision="([a-z_]+)"\} (\d+)$`).FindAllStringSubmatch(text, -1)
	if len(series) != len(classes)*len(decisions) {
		t.Fatalf("%d decision series, want %d", len(series), len(classes)*len(decisions))
	}
	got := map[string]string{}
	for _, m := range series {
		got[m[1]+"/"+m[2]] = m[3]
	}
	for k, want := range map[string]string{"login_ip/allowed": "3", "login_ip/limited": "2", "login_ip/shared_allowed": "1", "login_ip/shared_limited": "0", "admin/allowed": "0"} {
		if got[k] != want {
			t.Errorf("%s = %q, want %s", k, got[k], want)
		}
	}
	if n := len(regexp.MustCompile(`(?m)^coldmail_ratelimit_keys\{class="[a-z_]+"\} \d+$`).FindAllString(text, -1)); n != len(classes) {
		t.Errorf("%d key gauges, want %d", n, len(classes))
	}
	if !strings.Contains(text, `coldmail_ratelimit_keys{class="login_ip"} 1`) {
		t.Errorf("the key gauge of login_ip is not 1 (the bound):\n%s", text)
	}
	// a label value is never anything but a class or a decision: no key, no address, no account
	if strings.Contains(text, "\"a\"") || strings.Contains(text, "192.0.2") {
		t.Fatal("a key reached a label")
	}
}

func TestGate_APIUsersAreIndependentAndRefusedRequestsCountPerClientAddress(t *testing.T) {
	clk := newClock()
	s := newSet(t, clk)
	g := s.APIGate()
	do := func(user string) int {
		w := httptest.NewRecorder()
		if g.Authenticated(w, request("192.0.2.1:1"), user) {
			return 200
		}
		return w.Code
	}
	for i := 0; i < 6; i++ { // the control: 6 pass (the dial)
		if c := do("user-a"); c != 200 {
			t.Fatalf("request %d of 6 = %d", i+1, c)
		}
	}
	if c := do("user-a"); c != 429 {
		t.Fatalf("the 7th request = %d, want 429", c)
	}
	if c := do("user-b"); c != 200 { // another user, the same address: independent
		t.Fatalf("another user was limited by the first: %d", c)
	}
	if !g.Authenticated(httptest.NewRecorder(), request("192.0.2.1:1"), "") {
		t.Fatal("a request with no user id was given a bucket and limited")
	}
	// refusals: 3 an address a minute pass as 401s, the 4th is a 429 INSTEAD of the 401
	refuse := func(remote string) bool { w := httptest.NewRecorder(); return g.Refused(w, request(remote)) }
	for i := 0; i < 3; i++ {
		if !refuse("198.51.100.5:1") {
			t.Fatalf("refusal %d of 3 was turned into a 429", i+1)
		}
	}
	w := httptest.NewRecorder()
	if g.Refused(w, request("198.51.100.5:2")) || w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("the 4th refusal of an address: %d", w.Code)
	}
	if !refuse("198.51.100.6:1") {
		t.Fatal("another address was limited")
	}
	// and the signed-in users of the limited address are untouched (their requests are not refusals)
	if c := do("user-c"); c != 200 {
		t.Fatalf("a signed-in user was limited by refusals: %d", c)
	}
	// the admin gate has its own classes: its limit (4) is not the API's (6)
	ag := s.AdminGate()
	n := 0
	for i := 0; i < 10; i++ {
		if ag.Authenticated(httptest.NewRecorder(), request("192.0.2.1:1"), "admin-1") {
			n++
		}
	}
	if n != 4 {
		t.Fatalf("an administrator got %d requests, want 4", n)
	}
}

func TestClientKey_AForgedForwardedForFromAnUntrustedPeerDoesNotChangeTheBucketAndATrustedProxyGivesEachClientItsOwn(t *testing.T) {
	clk := newClock()
	trusted := clientip.New([]netip.Prefix{netip.MustParsePrefix("10.1.0.0/16")})
	s := newSet(t, clk, func(c *SetConfig) { c.Client = trusted })

	// an attacker connects straight to the service and sends a different forged address with every request, trying to get a fresh bucket each time
	passed := 0
	for i := 0; i < 20; i++ {
		w := httptest.NewRecorder()
		r := request("203.0.113.7:4000", fmt.Sprintf("198.51.100.%d", i+1))
		if s.Gate(ClassLoginIP, w, r, s.ClientKey(r)) {
			passed++
		}
	}
	if passed != 3 {
		t.Fatalf("a forged X-Forwarded-For bought %d requests, want the 3 of its one bucket", passed)
	}

	// the control: the same sequence from the trusted proxy, with a different real client each time, is 20 buckets
	passed = 0
	for i := 0; i < 20; i++ {
		w := httptest.NewRecorder()
		r := request("10.1.0.5:4000", fmt.Sprintf("198.51.100.%d", i+1))
		if s.Gate(ClassLoginIP, w, r, s.ClientKey(r)) {
			passed++
		}
	}
	if passed != 20 {
		t.Fatalf("a trusted proxy's 20 clients got %d requests, want one each (the header is believed from the proxy)", passed)
	}

	// and the proxy's own address is not a bucket anybody shares: one client behind it cannot use up another's (the first client has made 1 request above; 2 more are its bucket of 3)
	for i := 0; i < 2; i++ {
		r := request("10.1.0.5:4000", "198.51.100.1")
		if !s.Gate(ClassLoginIP, httptest.NewRecorder(), r, s.ClientKey(r)) {
			t.Fatalf("the first client's request %d of 3 was limited", i+2)
		}
	}
	w := httptest.NewRecorder()
	r := request("10.1.0.5:4000", "198.51.100.1")
	if s.Gate(ClassLoginIP, w, r, s.ClientKey(r)) {
		t.Fatal("the first client's 4th request in a minute passed")
	}
	if w.Code != 429 {
		t.Fatalf("answered %d", w.Code)
	}
	r2 := request("10.1.0.5:4000", "198.51.100.200")
	if !s.Gate(ClassLoginIP, httptest.NewRecorder(), r2, s.ClientKey(r2)) {
		t.Fatal("a new client behind the proxy was limited by the first")
	}
}

func TestCountedLimiter_IsTheUnsubscribeEndpointsViewAndCounts(t *testing.T) {
	clk := newClock()
	s := newSet(t, clk)
	l := s.Limiter(ClassUnsubscribe)
	if l == nil {
		t.Fatal("no limiter for the unsubscribe class")
	}
	for i := 0; i < 3; i++ {
		if !l.Allow("k").Allowed {
			t.Fatal("limited early")
		}
	}
	d := l.Allow("k")
	if d.Allowed || RetryAfterSeconds(d.RetryAfter) != 20 {
		t.Fatalf("4th: %+v (3 a minute is one token every 20 seconds)", d)
	}
	for _, st := range s.Stats() {
		if st.Class == ClassUnsubscribe && (st.Decisions[DecisionAllowed] != 3 || st.Decisions[DecisionLimited] != 1) {
			t.Fatalf("counted %v", st.Decisions)
		}
	}
}
