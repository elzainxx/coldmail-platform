package api

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/ratelimit"
)

// The rate limits of the job API (auth.go: Deps.Limits; Phase 8, chunk B4). The rig of the API is used as it is and the limiter is put in the API afterwards (the field is read at every request), so the
// whole of the other tests runs with none, which is the control of these.

type limitClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *limitClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *limitClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func withLimits(t *testing.T, r *rig, clk *limitClock, mut ...func(*ratelimit.SetConfig)) *ratelimit.Set {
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
	r.api.limits = s.APIGate()
	return s
}

func TestLimits_AUserIsHeldToTheirOwnBucketAtNPlusOneAndAnotherUserIsNot(t *testing.T) {
	r := newRig(t)
	clk := &limitClock{t: t0}
	withLimits(t, r, clk, func(c *ratelimit.SetConfig) { c.APIPerMinuteUser = 5 })
	for i := 1; i <= 5; i++ { // the control: N requests pass
		resp, body := r.get(loginA, "/v1/jobs")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d of 5 = %d %s", i, resp.StatusCode, body)
		}
	}
	r.store.reset()
	resp, body := r.get(loginA, "/v1/jobs")
	env := r.wantError(resp, body, http.StatusTooManyRequests, "rate_limited")
	if env.RequestID == "" {
		t.Error("the 429 has no request id")
	}
	if ra, err := strconv.Atoi(resp.Header.Get("Retry-After")); err != nil || ra != 12 { // 5 a minute: one token every 12 seconds
		t.Fatalf("Retry-After = %q, want 12", resp.Header.Get("Retry-After"))
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("WWW-Authenticate") != "" {
		t.Errorf("the 429 carries Cache-Control %q and WWW-Authenticate %q", resp.Header.Get("Cache-Control"), resp.Header.Get("WWW-Authenticate"))
	}
	if n := len(r.store.seen()); n != 0 {
		t.Fatalf("a limited request reached the store %d times", n)
	}
	if strings.Contains(string(body), userA) || strings.Contains(string(body), loginA) {
		t.Errorf("the 429 names the user: %s", body)
	}
	// another user has a bucket of their own, from the same address
	if resp, _ := r.get(loginB, "/v1/jobs"); resp.StatusCode != http.StatusOK {
		t.Fatalf("another user was limited by the first: %d", resp.StatusCode)
	}
	// the wait is real
	clk.advance(11 * time.Second)
	if resp, _ := r.get(loginA, "/v1/jobs"); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("11 seconds later = %d, want still 429", resp.StatusCode)
	}
	clk.advance(2 * time.Second)
	if resp, _ := r.get(loginA, "/v1/jobs"); resp.StatusCode != http.StatusOK {
		t.Fatalf("13 seconds later = %d, want a token back", resp.StatusCode)
	}
}

func TestLimits_EveryRouteIsBehindTheUserLimit(t *testing.T) {
	// the whole route table, not a sample: a user whose allowance is spent gets the 429 from every route and no store is touched (so removing the gate from the middleware fails here)
	r := newRig(t)
	clk := &limitClock{t: t0}
	set := withLimits(t, r, clk, func(c *ratelimit.SetConfig) { c.APIPerMinuteUser = 1 })
	if len(routes) == 0 {
		t.Fatal("found 0 routes: the instrument matched nothing")
	}
	// the control: with a token left, a route is reached (a GET of the list)
	if resp, _ := r.get(loginA, "/v1/jobs"); resp.StatusCode != http.StatusOK {
		t.Fatalf("the control: the first request = %d", resp.StatusCode)
	}
	_ = set
	for _, rt := range routes {
		r.store.reset()
		resp, body := r.do(req{method: rt.method, path: concretePath(rt.pattern), token: r.token(loginA)})
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Errorf("%s %s with the allowance spent = %d %s, want 429", rt.method, rt.pattern, resp.StatusCode, body)
		}
		if n := len(r.store.seen()); n != 0 {
			t.Errorf("%s %s: the store was called %d time(s) after the 429", rt.method, rt.pattern, n)
		}
	}
}

func TestLimits_RefusedRequestsAreCountedPerAddressAndTheOneOverTheLimitIsA429InsteadOfTheRefusal(t *testing.T) {
	r := newRig(t)
	clk := &limitClock{t: t0}
	withLimits(t, r, clk, func(c *ratelimit.SetConfig) { c.APIAnonPerMinuteIP = 4 })
	refusals := []req{
		{method: http.MethodGet, path: "/v1/jobs"},                                                         // no token
		{method: http.MethodGet, path: "/v1/jobs", token: "not-a-token"},                                   // a token that is not one
		{method: http.MethodGet, path: "/v1/jobs", token: r.token("0c0c0c0c-0000-4000-8000-00000000dead")}, // a login the platform does not know
		{method: http.MethodPost, path: "/v1/jobs/" + jobIDA + "/cancel"},                                  // another route
	}
	for i, q := range refusals { // the control: four refusals are the 401 they always were
		resp, body := r.do(q)
		r.wantError(resp, body, http.StatusUnauthorized, "unauthenticated")
		if resp.Header.Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("refusal %d: WWW-Authenticate = %q", i+1, resp.Header.Get("WWW-Authenticate"))
		}
	}
	resp, body := r.do(req{method: http.MethodGet, path: "/v1/jobs"})
	r.wantError(resp, body, http.StatusTooManyRequests, "rate_limited")
	if resp.Header.Get("Retry-After") == "" || resp.Header.Get("WWW-Authenticate") != "" {
		t.Errorf("the 5th refusal: Retry-After %q, WWW-Authenticate %q", resp.Header.Get("Retry-After"), resp.Header.Get("WWW-Authenticate"))
	}
	// a signed-in user at the same address is NOT limited by the address's refusals: only refused requests count
	for i := 0; i < 20; i++ {
		if resp, _ := r.get(loginA, "/v1/jobs"); resp.StatusCode != http.StatusOK {
			t.Fatalf("a signed-in user's request %d from the limited address = %d", i+1, resp.StatusCode)
		}
	}
	// after the wait the address may be refused again (15 seconds per token at 4 a minute)
	clk.advance(16 * time.Second)
	resp, body = r.do(req{method: http.MethodGet, path: "/v1/jobs"})
	r.wantError(resp, body, http.StatusUnauthorized, "unauthenticated")
}

func TestLimits_ANilGateLimitsNothing(t *testing.T) {
	r := newRig(t) // no limiter: the rig as every other test uses it
	for i := 0; i < 300; i++ {
		if resp, _ := r.get(loginA, "/v1/jobs"); resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d = %d with no limiter", i+1, resp.StatusCode)
		}
	}
	for i := 0; i < 50; i++ {
		resp, body := r.do(req{method: http.MethodGet, path: "/v1/jobs"})
		r.wantError(resp, body, http.StatusUnauthorized, "unauthenticated")
	}
}
