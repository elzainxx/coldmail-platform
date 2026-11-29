package adminapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/ratelimit"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// The rate limits of the admin API (auth.go: Deps.Limits; Phase 8, chunk B4): a bucket per administrator after the second factor and the live session were checked, and a bucket per client address for every
// request that authentication refused.

const secondAdmin = "55555555-5555-4555-8555-555555555555"

// twoAdmins knows two administrators with the live session, and every other login is no administrator.
type twoAdmins struct{}

func (twoAdmins) Authenticate(ctx context.Context, id string) (admin.Admin, error) {
	if id != adminLogin && id != secondAdmin {
		return admin.Admin{}, admin.ErrNotAdmin
	}
	if admin.SessionFrom(ctx) != liveSession {
		return admin.Admin{}, admin.ErrNoSession
	}
	return admin.Admin{ID: id, DisplayName: "Ada"}, nil
}

type twoResolver struct{}

func (twoResolver) ByAuthUser(_ context.Context, id string) (tenant.Tenant, error) {
	switch id {
	case adminLogin, secondAdmin, plainLogin:
		return tenant.Tenant{UserID: id, AuthUserID: id, Active: true}, nil
	}
	return tenant.Tenant{}, tenant.ErrUnknownLogin
}

type fixedClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fixedClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fixedClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type limRig struct {
	t    *testing.T
	m    *authtest.Minter
	set  *ratelimit.Set
	mux  *http.ServeMux
	clk  *fixedClock
	hits int
}

func newLimRig(t *testing.T, mut ...func(*ratelimit.SetConfig)) *limRig {
	t.Helper()
	m := authtest.NewHS256(t)
	clk := &fixedClock{t: time.Unix(1_800_000_000, 0)}
	c := ratelimit.SetConfig{Enabled: true, LoginPerMinuteIP: 1000, LoginPerMinuteAccount: 1000, RefreshPerMinuteIP: 1000, SessionPerMinuteIP: 1000, APIPerMinuteUser: 1000, APIAnonPerMinuteIP: 1000,
		AdminPerMinute: 1000, UnsubscribePerMinuteIP: 1000, MaxKeys: 1000, Now: clk.now}
	for _, f := range mut {
		f(&c)
	}
	set, err := ratelimit.NewSet(c)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Deps{Verifier: m.Verifier(t), Resolver: twoResolver{}, Admins: twoAdmins{}, Store: &admin.Store{}, Limits: set.AdminGate()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	return &limRig{t: t, m: m, set: set, mux: mux, clk: clk}
}

func (r *limRig) aal2(sub string) string {
	return r.m.Mint(r.m.Good(sub).With("aal", "aal2", "session_id", liveSession))
}

func (r *limRig) do(method, path, bearer, remote string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(""))
	req.RemoteAddr = remote
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

func TestLimits_AnAdministratorIsHeldToTheirOwnBucketAtNPlusOneAndAnotherAdministratorIsNot(t *testing.T) {
	r := newLimRig(t, func(c *ratelimit.SetConfig) { c.AdminPerMinute = 3 })
	tokA, tokB := r.aal2(adminLogin), r.aal2(secondAdmin)
	for i := 1; i <= 3; i++ { // the control: N requests pass
		if rec := r.do(http.MethodGet, "/v1/admin/me", tokA, "192.0.2.1:1"); rec.Code != http.StatusOK {
			t.Fatalf("request %d of 3 = %d %s", i, rec.Code, rec.Body.String())
		}
	}
	rec := r.do(http.MethodGet, "/v1/admin/me", tokA, "192.0.2.1:1")
	if rec.Code != 429 || code(t, rec) != "rate_limited" {
		t.Fatalf("the 4th request = %d %s, want 429 rate_limited", rec.Code, rec.Body.String())
	}
	if ra, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || ra != 20 {
		t.Fatalf("Retry-After = %q, want 20", rec.Header().Get("Retry-After"))
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("WWW-Authenticate") != "" || strings.Contains(rec.Body.String(), adminLogin) {
		t.Errorf("the 429: %v %s", rec.Header(), rec.Body.String())
	}
	// the other administrator, from the SAME address, is untouched
	if rec := r.do(http.MethodGet, "/v1/admin/me", tokB, "192.0.2.1:1"); rec.Code != http.StatusOK {
		t.Fatalf("another administrator was limited: %d", rec.Code)
	}
	// and the same administrator from another address is limited all the same (the bucket is theirs, not the address's)
	if rec := r.do(http.MethodGet, "/v1/admin/me", tokA, "192.0.2.9:1"); rec.Code != 429 {
		t.Fatalf("the limited administrator from another address = %d, want 429", rec.Code)
	}
	r.clk.advance(21 * time.Second)
	if rec := r.do(http.MethodGet, "/v1/admin/me", tokA, "192.0.2.1:1"); rec.Code != http.StatusOK {
		t.Fatalf("after the wait = %d", rec.Code)
	}
}

func TestLimits_EveryAdminRouteIsBehindTheAdministratorLimit(t *testing.T) {
	// the whole route table: an administrator whose allowance is spent is answered 429 by every route, before any handler (which here has no store behind it and would fail if it ran)
	r := newLimRig(t, func(c *ratelimit.SetConfig) { c.AdminPerMinute = 1 })
	if len(allRoutes()) == 0 {
		t.Fatal("found 0 routes: the instrument matched nothing")
	}
	tok := r.aal2(adminLogin)
	if rec := r.set.Allow(ratelimit.ClassAdmin, adminLogin); !rec.Allowed { // the allowance, spent
		t.Fatal("the control: the first token was refused")
	}
	for _, rt := range allRoutes() {
		rec := r.do(rt.method, concretePath(rt.pattern), tok, "192.0.2.1:1")
		if rec.Code != 429 || code(t, rec) != "rate_limited" {
			t.Errorf("%s %s with the allowance spent = %d %s, want 429", rt.method, rt.pattern, rec.Code, rec.Body.String())
		}
	}
	// the control: a fresh administrator is not limited on the route that has a handler without a store
	if rec := r.do(http.MethodGet, "/v1/admin/me", r.aal2(secondAdmin), "192.0.2.1:1"); rec.Code != http.StatusOK {
		t.Fatalf("control: GET /v1/admin/me as a fresh administrator = %d", rec.Code)
	}
}

func TestLimits_EveryKindOfRefusalIsCountedPerAddressAndTheOneOverTheLimitIsA429(t *testing.T) {
	r := newLimRig(t, func(c *ratelimit.SetConfig) { c.APIAnonPerMinuteIP = 6 })
	aal1 := r.m.Mint(r.m.Good(adminLogin).With("aal", "aal1", "session_id", liveSession))
	refusals := []struct {
		name   string
		bearer string
		status int
		code   string
	}{
		{"no token", "", 401, "unauthenticated"},
		{"a forged token", r.m.Forged(r.m.Good(adminLogin).With("aal", "aal2", "session_id", liveSession)), 401, "unauthenticated"},
		{"an unknown login", r.aal2(unknownLogin), 401, "unauthenticated"},
		{"a user who is no administrator", r.aal2(plainLogin), 403, "forbidden"},
		{"an administrator at aal1", aal1, 403, "mfa_required"},
		{"a session the platform never saw", r.m.Mint(r.m.Good(adminLogin).With("aal", "aal2", "session_id", "5e55e550-0000-4000-8000-0000000000ff")), 403, "mfa_required"},
	}
	for _, c := range refusals { // the control: six refusals are what they always were
		rec := r.do(http.MethodGet, "/v1/admin/me", c.bearer, "198.51.100.5:1")
		if rec.Code != c.status || code(t, rec) != c.code {
			t.Fatalf("%s = %d %s, want %d %s", c.name, rec.Code, rec.Body.String(), c.status, c.code)
		}
	}
	// the 7th, of whatever kind, is the 429 instead of its own answer
	for _, c := range refusals {
		rec := r.do(http.MethodGet, "/v1/admin/me", c.bearer, "198.51.100.5:1")
		if rec.Code != 429 || code(t, rec) != "rate_limited" || rec.Header().Get("WWW-Authenticate") != "" {
			t.Errorf("%s over the limit = %d %s (WWW-Authenticate %q), want 429", c.name, rec.Code, rec.Body.String(), rec.Header().Get("WWW-Authenticate"))
		}
	}
	// the administrator at that address is not held up by the address's refusals, and another address is untouched
	if rec := r.do(http.MethodGet, "/v1/admin/me", r.aal2(adminLogin), "198.51.100.5:1"); rec.Code != http.StatusOK {
		t.Fatalf("the administrator from the limited address = %d", rec.Code)
	}
	if rec := r.do(http.MethodGet, "/v1/admin/me", "", "198.51.100.6:1"); rec.Code != 401 {
		t.Fatalf("another address = %d, want a plain 401", rec.Code)
	}
}

func TestLimits_ANilGateLimitsNothing(t *testing.T) {
	r := newRig(t) // the rig of the other tests: no limiter
	tok := r.m.Mint(r.m.Good(adminLogin).With("aal", "aal2", "session_id", liveSession))
	for i := 0; i < 200; i++ {
		if rec := r.do(http.MethodGet, "/v1/admin/me", tok); rec.Code != http.StatusOK {
			t.Fatalf("request %d = %d with no limiter", i+1, rec.Code)
		}
		if rec := r.do(http.MethodGet, "/v1/admin/me", ""); rec.Code != 401 {
			t.Fatalf("a refusal %d = %d with no limiter", i+1, rec.Code)
		}
	}
}
