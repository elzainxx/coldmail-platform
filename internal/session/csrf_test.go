package session

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The three walls of the cookie routes, each tested ALONE: the request below satisfies all three, and each case breaks exactly one. A refusal is 403 csrf_refused, writes no Set-Cookie (the cookie is
// not touched) and never reaches GoTrue; the same request with the wall restored is served (the control that makes the table mean something).

func TestCSRF_EachWallRefusesAloneAndAnyOneIsEnough(t *testing.T) {
	for _, route := range []string{"/session/refresh", "/session/logout"} {
		t.Run(route, func(t *testing.T) {
			e := newEnv(t)
			_, rt := e.login()
			wantOK := 200
			if route == "/session/logout" {
				wantOK = 204
			}
			cases := []struct {
				wall    string // which wall it breaks
				name    string
				headers map[string][]string
			}{
				{"origin", "another site", map[string][]string{"Origin": {"https://evil.example"}}},
				{"origin", "a host that only starts like ours", map[string][]string{"Origin": {"https://app.example.test.evil.example"}}},
				{"origin", "a host that ends like ours", map[string][]string{"Origin": {"https://evilapp.example.test"}}},
				{"origin", "our host over http", map[string][]string{"Origin": {"http://app.example.test"}}},
				{"origin", "our host on another port", map[string][]string{"Origin": {"https://app.example.test:8443"}}},
				{"origin", "the opaque origin", map[string][]string{"Origin": {"null"}}},
				{"origin", "an empty origin", map[string][]string{"Origin": {""}}},
				{"origin", "an origin with a path", map[string][]string{"Origin": {"https://app.example.test/"}}},
				{"origin", "an origin with credentials", map[string][]string{"Origin": {"https://user@app.example.test"}}},
				{"origin", "two origins", map[string][]string{"Origin": {"https://app.example.test", "https://app.example.test"}}},
				{"origin", "a scheme that is not a web one", map[string][]string{"Origin": {"chrome-extension://abcdef"}}},
				{"sec_fetch_site", "cross-site", map[string][]string{"Sec-Fetch-Site": {"cross-site"}}},
				{"sec_fetch_site", "same-site (a sibling host)", map[string][]string{"Sec-Fetch-Site": {"same-site"}}},
				{"sec_fetch_site", "a word nobody defined", map[string][]string{"Sec-Fetch-Site": {"definitely-us"}}},
				{"sec_fetch_site", "an empty value", map[string][]string{"Sec-Fetch-Site": {""}}},
				{"sec_fetch_site", "two values", map[string][]string{"Sec-Fetch-Site": {"same-origin", "same-origin"}}},
				{"sec_fetch_site", "the right word in the wrong case", map[string][]string{"Sec-Fetch-Site": {"Same-Origin"}}},
				{"header", "missing", map[string][]string{CSRFHeader: nil}},
				{"header", "zero", map[string][]string{CSRFHeader: {"0"}}},
				{"header", "true", map[string][]string{CSRFHeader: {"true"}}},
				{"header", "the right value with a trailing space", map[string][]string{CSRFHeader: {"1 "}}},
				{"header", "empty", map[string][]string{CSRFHeader: {""}}},
				{"header", "twice", map[string][]string{CSRFHeader: {"1", "1"}}},
			}
			for _, c := range cases {
				// the control FIRST, fresh every time (a refusal must not spend the token, and a success does): the same request with nothing broken is served
				tok := rt
				if route == "/session/refresh" {
					r := e.do(req{path: route, cookie: rt})
					if r.code != wantOK {
						t.Fatalf("control before %q: %d %s", c.name, r.code, r.body)
					}
					tok = cookieValue(t, r)
					rt = tok
				}
				before := e.gt.calls()
				a := e.do(req{path: route, cookie: tok, headers: c.headers})
				if a.code != 403 || a.errCode() != "csrf_refused" {
					t.Errorf("[%s] %s = %d %s, want 403 csrf_refused", c.wall, c.name, a.code, a.body)
				}
				if len(a.setCookies()) != 0 {
					t.Errorf("[%s] %s touched the cookie: %v", c.wall, c.name, a.setCookies())
				}
				if e.gt.calls() != before {
					t.Errorf("[%s] %s reached GoTrue", c.wall, c.name)
				}
			}
			// the refusals did not spend or end the session: the same cookie, with all three walls, is served
			if got := e.do(req{path: route, cookie: rt}).code; got != wantOK {
				t.Errorf("after the refusals the cookie is not good any more: %d", got)
			}
		})
	}
}

func TestCSRF_WhatEachWallLetsThroughAloneTheControls(t *testing.T) {
	e := newEnv(t)
	_, rt := e.login()
	cur := rt
	try := func(name string, headers map[string][]string, noWalls bool) {
		t.Helper()
		q := req{path: "/session/refresh", cookie: cur, headers: headers, noWalls: noWalls}
		a := e.do(q)
		if a.code != 200 {
			t.Errorf("%s = %d %s, want it served", name, a.code, a.body)
			return
		}
		cur = cookieValue(t, a)
	}
	// Origin and Sec-Fetch-Site are optional (older browsers send neither, a same-origin request may send no Origin); the custom header is not
	try("no Origin", map[string][]string{"Origin": nil}, false)
	try("no Sec-Fetch-Site", map[string][]string{"Sec-Fetch-Site": nil}, false)
	try("Sec-Fetch-Site: none (a typed address or a bookmark)", map[string][]string{"Sec-Fetch-Site": {"none"}}, false)
	try("an Origin that spells the same origin in other letters", map[string][]string{"Origin": {"HTTPS://APP.EXAMPLE.TEST"}}, false)
	try("an Origin with the default port written out", map[string][]string{"Origin": {"https://app.example.test:443"}}, false)
	try("neither Origin nor Sec-Fetch-Site, with the custom header", map[string][]string{"Origin": nil, "Sec-Fetch-Site": nil}, false)
	// and the one that is never optional
	a := e.do(req{path: "/session/refresh", cookie: cur, noWalls: true}) // no Origin, no Sec-Fetch-Site, no custom header: the browser's own same-site request before the header existed
	if a.code != 403 {
		t.Errorf("a request with no wall at all = %d, want 403", a.code)
	}
}

func TestCSRF_TheOriginIsThePublicBaseURLsWhenItIsSetAndTheRequestsOwnWhenItIsNot(t *testing.T) {
	// set: the Origin must be that origin even though the request came in on another Host (a proxy in front)
	e := newEnv(t)
	_, rt := e.login()
	a := e.do(req{path: "/session/refresh", cookie: rt, host: "10.0.0.7:8080"})
	if a.code != 200 {
		t.Fatalf("behind a proxy, with the public address set: %d %s", a.code, a.body)
	}
	if b := e.do(req{path: "/session/refresh", cookie: cookieValue(t, a), host: "10.0.0.7:8080", headers: map[string][]string{"Origin": {"http://10.0.0.7:8080"}}}); b.code != 403 {
		t.Errorf("the request's own origin with the public address set = %d, want 403 (the dial decides)", b.code)
	}

	// not set: the request's own scheme and host. Plain http here, so the origin is http://host; over TLS it is https://host
	own := newEnv(t, func(c *Config) { c.PublicBaseURL = "" })
	_, rt2 := own.login()
	c := own.do(req{path: "/session/refresh", cookie: rt2, headers: map[string][]string{"Origin": {"http://" + publicHost}}})
	if c.code != 200 {
		t.Fatalf("own origin over http = %d %s", c.code, c.body)
	}
	if d := own.do(req{path: "/session/refresh", cookie: cookieValue(t, c)}); d.code != 403 { // the default request of the helper says Origin https://app.example.test: not the request's own (http)
		t.Errorf("an https Origin on a plain http request, with no public address = %d, want 403", d.code)
	}
	if d := own.do(req{path: "/session/refresh", cookie: cookieValue(t, c), host: "other.example.test", headers: map[string][]string{"Origin": {"http://" + publicHost}}}); d.code != 403 {
		t.Errorf("another host's origin = %d, want 403", d.code)
	}
	// over TLS the request's own origin is https://host
	r := httptest.NewRequest("POST", "https://"+publicHost+"/session/refresh", nil)
	r.TLS = &tls.ConnectionState{}
	if got := own.svc.originOf(r); got != "https://"+publicHost {
		t.Errorf("originOf a TLS request = %q", got)
	}
	r2 := httptest.NewRequest("POST", "http://"+publicHost+"/session/refresh", nil)
	if got := own.svc.originOf(r2); got != "http://"+publicHost {
		t.Errorf("originOf a plain request = %q", got)
	}
	// the public address may carry a path (the unsubscribe links use it): only its origin counts
	pathy := newEnv(t, func(c *Config) { c.PublicBaseURL = "https://app.example.test/mail/" })
	if got := pathy.svc.originOf(r2); got != "https://app.example.test" {
		t.Errorf("origin of a base address with a path = %q", got)
	}
}

func TestCSRF_OnlyTheTwoCookieRoutesHaveTheWallsAndNoOtherRouteTakesTheCookie(t *testing.T) {
	if got := strings.Join(CookieRoutes(), ","); got != "POST /session/refresh,POST /session/logout" {
		t.Fatalf("the cookie routes are %s", got)
	}
	e := newEnv(t)
	cross := map[string][]string{"Origin": {"https://evil.example"}, "Sec-Fetch-Site": {"cross-site"}}
	// the same cross-site request is refused on a cookie route and served on a route that is not one (it carries its credentials in the body or a Bearer)
	_, rt := e.login()
	if a := e.do(req{path: "/session/refresh", cookie: rt, headers: cross}); a.code != 403 {
		t.Fatalf("control: a cross-site refresh = %d", a.code)
	}
	if a := e.do(req{path: "/session/login", body: `{"email":"` + userEmail + `","password":"` + userPassword + `"}`, headers: cross, noWalls: true}); a.code != 200 {
		t.Errorf("login with a cross-site Origin = %d: it is not a cookie route and has no wall", a.code)
	}
	if a := e.do(req{path: "/session/password", body: `{"password":"another-password-XYZ"}`, bearer: e.gt.mintBearer(), headers: cross, noWalls: true}); a.code != 204 {
		t.Errorf("password with a cross-site Origin = %d: a Bearer route has no CSRF wall", a.code)
	}
	// and none of them reads the cookie: with a good cookie and no Bearer, each is no_session and GoTrue is not asked
	for _, route := range []string{"/session/password", "/session/mfa/enroll", "/session/mfa/verify"} {
		before := e.gt.calls()
		body := map[string]string{"/session/password": `{"password":"another-password-XYZ"}`, "/session/mfa/verify": `{"factor_id":"` + factorID + `","code":"123456"}`}[route]
		a := e.do(req{path: route, body: body, cookie: rt})
		if a.code != 401 || a.errCode() != "no_session" || e.gt.calls() != before {
			t.Errorf("%s with the cookie and no Bearer = %d %s (%d GoTrue calls): the cookie must never stand in for the Bearer", route, a.code, a.body, e.gt.calls()-before)
		}
	}
}

func TestCSRF_NoPreflightIsEverAnsweredAndAWrongVerbIsTheCatchAlls405(t *testing.T) {
	e := newEnv(t)
	for _, route := range Routes() {
		method, path, _ := strings.Cut(route, " ")
		allow, other := "POST", http.MethodGet // the verb that is not the route's
		if method == http.MethodGet {
			allow, other = "GET, HEAD", http.MethodPost // a GET route is a HEAD route too
		}
		// a CORS preflight: the catch-all's 405, with no Access-Control header (a browser then never sends the real request cross-site)
		r := e.build(req{method: http.MethodOptions, path: path, noWalls: true})
		r.Header.Set("Origin", "https://evil.example")
		r.Header.Set("Access-Control-Request-Method", method)
		r.Header.Set("Access-Control-Request-Headers", "x-platform-csrf")
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, r)
		if rec.Code != 405 || rec.Header().Get("Allow") != allow {
			t.Errorf("OPTIONS %s = %d, Allow %q; want 405 and Allow: %s", path, rec.Code, rec.Header().Get("Allow"), allow)
		}
		for k := range rec.Header() {
			if strings.HasPrefix(strings.ToLower(k), "access-control-") {
				t.Errorf("OPTIONS %s answered %s", path, k)
			}
		}
		// the other verb is the same refusal and carries nothing of a session
		g := httptest.NewRecorder()
		e.handler.ServeHTTP(g, e.build(req{method: other, path: path, noWalls: true}))
		if g.Code != 405 || len(g.Header().Values("Set-Cookie")) != 0 {
			t.Errorf("%s %s = %d", other, path, g.Code)
		}
		// the control: the route's own verb on the same path is a route (it is not the catch-all's 404 or 405)
		p := httptest.NewRecorder()
		e.handler.ServeHTTP(p, e.build(req{method: method, path: path, noWalls: true}))
		if p.Code == 404 || p.Code == 405 {
			t.Errorf("%s %s = %d: the route is not mounted", method, path, p.Code)
		}
	}
}
