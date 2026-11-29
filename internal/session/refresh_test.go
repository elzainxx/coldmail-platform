package session

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/gotrue"
)

func TestRefresh_RotatesTheCookieAndGivesANewAccessToken(t *testing.T) {
	e := newEnv(t)
	first, rt1 := e.login()
	a := e.do(req{path: "/session/refresh", cookie: rt1})
	if a.code != 200 {
		t.Fatalf("refresh = %d %s", a.code, a.body)
	}
	rt2 := cookieValue(t, a)
	if rt2 == "" || rt2 == rt1 {
		t.Fatalf("the cookie was not rotated: %q -> %q", rt1, rt2)
	}
	if p := cookieProblems(a.setCookies()[0], 30*24*3600); len(p) != 0 { // renewed at every rotation, with the same attributes
		t.Errorf("the rotated cookie: %v", p)
	}
	if a.obj(t)["access_token"] == first.obj(t)["access_token"] || a.obj(t)["aal"] != "aal1" {
		t.Errorf("the answer = %s", a.body)
	}
	if strings.Contains(a.body, rt1) || strings.Contains(a.body, rt2) {
		t.Error("a refresh token is in the body")
	}
	// the new cookie works, and the old one does not (a token is good once)
	if b := e.do(req{path: "/session/refresh", cookie: rt2}); b.code != 200 {
		t.Errorf("the rotated token = %d %s", b.code, b.body)
	}
	if c := e.do(req{path: "/session/refresh", cookie: rt1}); c.code != 401 || c.errCode() != "no_session" {
		t.Errorf("the spent token = %d %s", c.code, c.body)
	}
}

func TestRefresh_NoCookieAndARefusedCookieAreNoSessionAndClearIt(t *testing.T) {
	e := newEnv(t)
	for name, c := range map[string]string{"no cookie": "", "a cookie GoTrue does not know": "rt-unknown-XYZ", "a value that cannot be a token": "a b"} {
		before := e.gt.calls()
		var q req
		if name == "a value that cannot be a token" {
			q = req{path: "/session/refresh", headers: map[string][]string{"Cookie": {CookieName + "=a b;c"}}}
		} else {
			q = req{path: "/session/refresh", cookie: c}
		}
		a := e.do(q)
		if a.code != 401 || a.errCode() != "no_session" {
			t.Errorf("%s = %d %s, want 401 no_session", name, a.code, a.body)
		}
		if len(a.setCookies()) != 1 || cookieProblems(a.setCookies()[0], 0) != nil || cookieValue(t, a) != "" {
			t.Errorf("%s: Set-Cookie = %v, want the clearing cookie", name, a.setCookies())
		}
		if name != "a cookie GoTrue does not know" && e.gt.calls() != before {
			t.Errorf("%s reached GoTrue", name)
		}
	}
}

func TestRefresh_AGoTrueThatCannotBeAskedLeavesTheCookieAlone(t *testing.T) {
	e := newEnv(t)
	_, rt := e.login()
	for name, f := range map[string]forced{
		"rate limited":   {429, errJSON(429, "over_request_rate_limit")},
		"GoTrue failing": {500, errJSON(500, "unexpected_failure")},
		"nonsense":       {200, "<html>" + canary},
	} {
		e.gt.setForce("POST /token", f.status, f.body)
		a := e.do(req{path: "/session/refresh", cookie: rt})
		if a.code == 401 || a.code < 429 || len(a.setCookies()) != 0 {
			t.Errorf("%s = %d %s %v: the cookie must be left alone (the session may be fine) and the answer must not be no_session", name, a.code, a.body, a.setCookies())
		}
	}
	// the control: once GoTrue answers again, the very same cookie still works (it was never cleared or spent)
	e.gt.clearForce()
	if a := e.do(req{path: "/session/refresh", cookie: rt}); a.code != 200 {
		t.Fatalf("control: %d %s", a.code, a.body)
	}
}

// ---- the single flight -----------------------------------------------------------------------------------------------------------------------------------------------------------------

// TestRefresh_TwoRefreshesOfOneCookieAtOnceMakeOneGoTrueCallAndBothGetTheAnswer proves the contention: the fake holds the first refresh INSIDE GoTrue until the second request has joined the flight
// (the service counts it), so the second one cannot have got there first or after.
func TestRefresh_TwoRefreshesOfOneCookieAtOnceMakeOneGoTrueCallAndBothGetTheAnswer(t *testing.T) {
	e := newEnv(t)
	_, rt := e.login()
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	e.gt.onRefresh = func(string) {
		entered <- struct{}{}
		<-release
	}
	res := make(chan answer, 2)
	go func() { res <- e.do(req{path: "/session/refresh", cookie: rt}) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first refresh never reached GoTrue")
	}
	go func() { res <- e.do(req{path: "/session/refresh", cookie: rt}) }()
	deadline := time.Now().Add(5 * time.Second)
	for e.svc.flight.joins() < 1 {
		if time.Now().After(deadline) {
			close(release)
			t.Fatalf("the second request never joined the first one's call (GoTrue was asked %d times): the single flight is not there", e.gt.count("POST /token?refresh_token"))
		}
		time.Sleep(2 * time.Millisecond)
	}
	close(release)
	a, b := <-res, <-res
	if a.code != 200 || b.code != 200 {
		t.Fatalf("answers %d %s / %d %s: both must succeed (a second GoTrue call with a spent token would have ended the session)", a.code, a.body, b.code, b.body)
	}
	if n := e.gt.count("POST /token?refresh_token"); n != 1 {
		t.Fatalf("GoTrue was asked %d times, want ONE", n)
	}
	if cookieValue(t, a) == "" || cookieValue(t, a) != cookieValue(t, b) || a.obj(t)["access_token"] != b.obj(t)["access_token"] {
		t.Errorf("the two answers differ: %v / %v", a.setCookies(), b.setCookies())
	}
	// the session is alive: the cookie both received works
	if c := e.do(req{path: "/session/refresh", cookie: cookieValue(t, a)}); c.code != 200 {
		t.Errorf("the shared new cookie = %d %s", c.code, c.body)
	}
	if e.svc.flight.pending() != 0 {
		t.Error("a finished call is still in the table")
	}
}

// TestRefresh_TheControlOfTheSingleFlightTwoDifferentCookiesMakeTwoCalls: the count of one above is the flight's doing, not the fake's.
func TestRefresh_TheControlOfTheSingleFlightTwoDifferentCookiesMakeTwoCalls(t *testing.T) {
	e := newEnv(t)
	_, rtA := e.login()
	_, rtB := e.login() // another session
	var mu sync.Mutex
	arrived := 0
	gate := make(chan struct{})
	e.gt.onRefresh = func(string) {
		mu.Lock()
		arrived++
		n := arrived
		mu.Unlock()
		if n == 2 {
			close(gate)
		}
		select {
		case <-gate:
		case <-time.After(5 * time.Second):
		}
	}
	res := make(chan answer, 2)
	for _, rt := range []string{rtA, rtB} {
		go func() { res <- e.do(req{path: "/session/refresh", cookie: rt}) }()
	}
	a, b := <-res, <-res
	if a.code != 200 || b.code != 200 || e.gt.count("POST /token?refresh_token") != 2 || e.svc.flight.joins() != 0 {
		t.Fatalf("two cookies: %d / %d, %d GoTrue calls, %d joins; want 200, 200, 2, 0", a.code, b.code, e.gt.count("POST /token?refresh_token"), e.svc.flight.joins())
	}
	if cookieValue(t, a) == cookieValue(t, b) {
		t.Error("two sessions got the same cookie")
	}
}

func TestFlight_ErrorsAreSharedAWaiterCanLeaveAndAFinishedCallIsForgotten(t *testing.T) {
	var f flight
	ctx := t.Context()

	// an error is shared by every waiter, and the table is empty afterwards
	enter, release := make(chan struct{}), make(chan struct{})
	calls := 0
	fn := func() (gotrue.TokenSet, error) {
		calls++
		close(enter)
		<-release
		return gotrue.TokenSet{}, gotrue.ErrSessionExpired
	}
	type out struct {
		err    error
		shared bool
	}
	res := make(chan out, 3)
	go func() { _, sh, err := f.do(ctx, "tok", fn); res <- out{err, sh} }()
	<-enter
	for range 2 {
		go func() {
			_, sh, err := f.do(ctx, "tok", func() (gotrue.TokenSet, error) { t.Error("a waiter ran the call"); return gotrue.TokenSet{}, nil })
			res <- out{err, sh}
		}()
	}
	for f.joins() < 2 {
		time.Sleep(time.Millisecond)
	}
	close(release)
	shared := 0
	for range 3 {
		o := <-res
		if !errors.Is(o.err, gotrue.ErrSessionExpired) {
			t.Errorf("a caller got %v, want the shared error", o.err)
		}
		if o.shared {
			shared++
		}
	}
	if calls != 1 || shared != 2 || f.pending() != 0 {
		t.Fatalf("calls %d, shared %d, pending %d; want 1, 2, 0", calls, shared, f.pending())
	}

	// a later call with the same token is a new call (the entry was forgotten), and another token never waits for this one
	again := 0
	if _, sh, _ := f.do(ctx, "tok", func() (gotrue.TokenSet, error) { again++; return gotrue.TokenSet{}, nil }); sh || again != 1 {
		t.Errorf("a later call was shared (%v) or not run (%d)", sh, again)
	}

	// a waiter whose context ends leaves with its own error and does not disturb the call
	enter2, release2 := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, _, err := f.do(ctx, "slow", func() (gotrue.TokenSet, error) {
			close(enter2)
			<-release2
			return gotrue.TokenSet{AccessToken: "ok"}, nil
		})
		done <- err
	}()
	<-enter2
	wctx, cancel := context.WithCancel(ctx)
	waiter := make(chan error, 1)
	go func() { _, _, err := f.do(wctx, "slow", nil); waiter <- err }()
	for f.joins() < 3 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-waiter; !errors.Is(err, context.Canceled) {
		t.Errorf("a waiter that left = %v, want its own context error", err)
	}
	close(release2)
	if err := <-done; err != nil {
		t.Errorf("the call itself = %v after a waiter left", err)
	}

	// a call that panics does not leave its waiters hanging, and the entry goes
	enter3, release3 := make(chan struct{}), make(chan struct{})
	waited := make(chan error, 1)
	go func() {
		defer func() { _ = recover() }()
		_, _, _ = f.do(ctx, "boom", func() (gotrue.TokenSet, error) { close(enter3); <-release3; panic("boom") })
	}()
	<-enter3
	go func() { _, _, err := f.do(ctx, "boom", nil); waited <- err }()
	for f.joins() < 4 {
		time.Sleep(time.Millisecond)
	}
	close(release3)
	select {
	case err := <-waited:
		if !errors.Is(err, gotrue.ErrUnavailable) {
			t.Errorf("a waiter of a call that panicked got %v, want ErrUnavailable", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a waiter of a call that panicked is still waiting")
	}
	deadline := time.Now().Add(2 * time.Second)
	for f.pending() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.pending() != 0 {
		t.Error("the entry of a call that panicked is still in the table")
	}
	// the key is a hash: the token itself is nowhere in the table
	if k := keyOf("tok"); strings.Contains(k, "tok") || len(k) != 64 {
		t.Errorf("key = %q", k)
	}
}

// ---- logout ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestLogout_RevokesTheSessionAtGoTrueClearsTheCookieAndTheOldTokensAreRefused(t *testing.T) {
	e := newEnv(t)
	_, rt1 := e.login()
	// the control: a refresh works while the session lives, and the newest token it gave is good
	a := e.do(req{path: "/session/refresh", cookie: rt1})
	rt2 := cookieValue(t, a)
	if a.code != 200 || rt2 == "" {
		t.Fatalf("control refresh = %d", a.code)
	}

	out := e.do(req{path: "/session/logout", cookie: rt2})
	if out.code != 204 || out.body != "" {
		t.Fatalf("logout = %d %q, want 204 and no body", out.code, out.body)
	}
	if len(out.setCookies()) != 1 || cookieProblems(out.setCookies()[0], 0) != nil || cookieValue(t, out) != "" {
		t.Errorf("Set-Cookie = %v, want the clearing cookie", out.setCookies())
	}
	// at GoTrue: a refresh (to hold an access token of the session), then the revocation with THAT token as the bearer
	reqs := e.gt.requests()
	last := reqs[len(reqs)-2:]
	if last[0].Path != "/token" || last[0].Query != "grant_type=refresh_token" || last[1].Path != "/logout" || last[1].Query != "scope=local" {
		t.Fatalf("the last two GoTrue calls = %+v, want the refresh and then POST /logout?scope=local", last)
	}
	if !strings.HasPrefix(last[1].Header.Get("Authorization"), "Bearer ") {
		t.Error("the logout carried no bearer")
	}
	sess, _ := e.gt.sessionOfRefresh(rt2)
	if !sess.revoked {
		t.Fatal("the session is not revoked at GoTrue")
	}
	// the replay: every refresh token the session ever had is refused now, including the newest one (which the browser never saw) and the one the logout itself rotated to
	for name, tok := range map[string]string{"the first": rt1, "the one the cookie held": rt2, "the newest of the session": sess.latest} {
		r := e.do(req{path: "/session/refresh", cookie: tok})
		if r.code != 401 || r.errCode() != "no_session" || len(r.setCookies()) != 1 || cookieValue(t, r) != "" {
			t.Errorf("replaying %s = %d %s %v, want 401 no_session and the clearing cookie", name, r.code, r.body, r.setCookies())
		}
	}
	// the access token of the session is dead as well
	if e.do(req{path: "/session/password", body: `{"password":"another-password-XYZ"}`, bearer: e.gt.accessOf(sess.latest)}).code != 401 {
		t.Error("the access token of a logged-out session still works")
	}
}

func TestLogout_WhateverHappensTheUserIsSignedOutHere(t *testing.T) {
	// no cookie: the cookie is cleared, 204, and GoTrue is not asked
	e := newEnv(t)
	a := e.do(req{path: "/session/logout"})
	if a.code != 204 || len(a.setCookies()) != 1 || cookieProblems(a.setCookies()[0], 0) != nil || e.gt.calls() != 0 {
		t.Errorf("no cookie: %d %v, %d GoTrue calls", a.code, a.setCookies(), e.gt.calls())
	}
	// a cookie GoTrue refuses: the same, and not logged as a failure (the session is already over)
	b := e.do(req{path: "/session/logout", cookie: "rt-unknown-XYZ"})
	if b.code != 204 || len(b.setCookies()) != 1 || strings.Contains(e.logs.String(), "could not be revoked") {
		t.Errorf("a refused cookie: %d %v; log: %s", b.code, b.setCookies(), e.logs.String())
	}

	// GoTrue unreachable (the refresh step): 204, cleared, and the failure is logged without a token
	for name, setup := range map[string]func(*env, string){
		"unreachable":               func(e *env, _ string) { e.gt.srv.Close() },
		"failing on the refresh":    func(e *env, _ string) { e.gt.setForce("POST /token", 500, errJSON(500, "unexpected_failure")) },
		"failing on the revocation": func(e *env, _ string) { e.gt.setForce("POST /logout", 500, errJSON(500, "unexpected_failure")) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			_, rt := e.login()
			setup(e, rt)
			out := e.do(req{path: "/session/logout", cookie: rt})
			if out.code != 204 || len(out.setCookies()) != 1 || cookieProblems(out.setCookies()[0], 0) != nil {
				t.Fatalf("logout = %d %v, want 204 and the clearing cookie", out.code, out.setCookies())
			}
			logs := e.logs.String()
			if !strings.Contains(logs, "could not be revoked at the sign-in service") {
				t.Errorf("the failure was not logged: %s", logs)
			}
			if strings.Contains(logs, rt) || strings.Contains(logs, "access_token") || strings.Contains(logs, canary) {
				t.Errorf("the line carries a token or GoTrue's words: %s", logs)
			}
		})
	}
}

func TestLogout_ABodyThatIsTooLargeIsRefusedAndTheCookieIsLeftAlone(t *testing.T) {
	e := newEnv(t)
	_, rt := e.login()
	a := e.do(req{path: "/session/logout", cookie: rt, body: strings.Repeat("x", 70<<10), ctype: "text/plain"})
	if a.code != 400 || len(a.setCookies()) != 0 {
		t.Errorf("an oversize body = %d %v", a.code, a.setCookies())
	}
}

// TestRefresh_TheFirstCallerLeavingDoesNotFailTheOthers: the rotation runs on a context the request's cancellation cannot end. The first request's browser goes away while GoTrue is still
// working; the second request, which joined that call, still gets the answer, and GoTrue was asked once.
func TestRefresh_TheFirstCallerLeavingDoesNotFailTheOthers(t *testing.T) {
	e := newEnv(t)
	_, rt := e.login()
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	e.gt.onRefresh = func(string) {
		entered <- struct{}{}
		<-release
	}
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, e.build(req{path: "/session/refresh", cookie: rt}).WithContext(ctx))
		first <- rec
	}()
	<-entered
	second := make(chan answer, 1)
	go func() { second <- e.do(req{path: "/session/refresh", cookie: rt}) }()
	for e.svc.flight.joins() < 1 {
		time.Sleep(time.Millisecond)
	}
	cancel() // the first browser goes away
	time.Sleep(20 * time.Millisecond)
	close(release)
	b := <-second
	<-first
	if b.code != 200 || e.gt.count("POST /token?refresh_token") != 1 {
		t.Fatalf("the second request = %d %s after %d GoTrue calls, want 200 and one call", b.code, b.body, e.gt.count("POST /token?refresh_token"))
	}
}
