package session

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/gotrue"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/logging"
)

// A stateful fake GoTrue and a whole service around it, for the tests of the session routes. The fake models what the contract needs of GoTrue and nothing more: users with a password, sessions,
// refresh tokens that rotate (a token is good once; using a spent one ends the session, as GoTrue's reuse detection does), access tokens that name their session, a logout that revokes a session, and the
// factor routes. Every error answer carries the CANARY in its text: whatever the browser is told, the canary is nowhere in it. No real network and no real credential: every token is made up at run time.

const (
	canary = "CANARY-gotrue-words-XYZ789"

	testAnon    = "anon-anon-anon-anon"
	testService = "service-service-service"

	publicBase = "https://app.example.test"
	publicHost = "app.example.test"

	userEmail    = "someone@example.test"
	userPassword = "right-password-XYZ123"
	userID       = "0b000000-0000-4000-8000-0000000000a1"
	factorID     = "0b000000-0000-4000-8000-0000000000f1"
	challengeID  = "0b000000-0000-4000-8000-0000000000c1"
	totpCode     = "123456"
)

func jwt(claims map[string]any) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return enc(map[string]string{"alg": "HS256", "typ": "JWT"}) + "." + enc(claims) + "." + base64.RawURLEncoding.EncodeToString([]byte("not-a-signature"))
}

type seenReq struct {
	Method, Path, Query string
	Header              http.Header
	Body                string
}

type fsession struct {
	user    string
	aal     string
	revoked bool
	latest  string // the newest refresh token of the session
}

type frefresh struct {
	sid   string
	spent bool
}

type fakeGoTrue struct {
	srv *httptest.Server

	mu       sync.Mutex
	seq      int
	sessions map[string]*fsession
	tokens   map[string]*frefresh
	access   map[string]string // access token -> session id
	reqs     []seenReq
	counts   map[string]int
	verified bool // whether the user has a verified TOTP factor

	// force answers a route (the key is "METHOD /path") with a fixed reply instead of the model.
	force map[string]forced
	// onRefresh, when set, runs inside every refresh-token grant BEFORE it is judged (the test of the single flight blocks here).
	onRefresh func(token string)
	// trail, when set, is told about the effects that the order of a sign-out is about ("gotrue:logout" when GoTrue ends a session).
	trail *trail
}

type forced struct {
	status int
	body   string
}

func errJSON(status int, code string) string {
	b, _ := json.Marshal(map[string]any{"code": status, "error_code": code, "msg": canary + " " + code})
	return string(b)
}

func newFakeGoTrue(t *testing.T) *fakeGoTrue {
	t.Helper()
	f := &fakeGoTrue{sessions: map[string]*fsession{}, tokens: map[string]*frefresh{}, access: map[string]string{}, counts: map[string]int{}, force: map[string]forced{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGoTrue) nextLocked(prefix string) string {
	f.seq++
	return fmt.Sprintf("%s-%04d-XYZ", prefix, f.seq)
}

// issueLocked makes a new refresh token for the session (the older ones of it stay as they are) and a new access token that names the session, and answers the token set.
func (f *fakeGoTrue) issueLocked(sid string) string {
	s := f.sessions[sid]
	rt := f.nextLocked("rt")
	f.tokens[rt] = &frefresh{sid: sid}
	s.latest = rt
	at := jwt(map[string]any{"sub": s.user, "sid": sid, "session_id": sid, "aal": s.aal, "role": "authenticated", "n": f.seq})
	f.access[at] = sid
	factors := []map[string]any{}
	if f.verified {
		factors = append(factors, map[string]any{"id": factorID, "factor_type": "totp", "status": "verified", "friendly_name": "secret-friendly-name-XYZ"})
	}
	b, _ := json.Marshal(map[string]any{
		"access_token": at, "token_type": "bearer", "expires_in": 3600, "refresh_token": rt,
		"user": map[string]any{"id": s.user, "email": userEmail, "factors": factors},
	})
	return string(b)
}

func (f *fakeGoTrue) bearerSessionLocked(r *http.Request) (string, bool) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	sid, ok := f.access[tok]
	if !ok || f.sessions[sid].revoked {
		return "", false
	}
	return sid, true
}

func (f *fakeGoTrue) serve(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	route := r.Method + " " + r.URL.Path
	key := route
	if g := r.URL.Query().Get("grant_type"); g != "" {
		key += "?" + g
	}
	f.mu.Lock()
	f.reqs = append(f.reqs, seenReq{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: string(b)})
	f.counts[key]++
	fo, isForced := f.force[route]
	hook := f.onRefresh
	f.mu.Unlock()

	reply := func(status int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
	if isForced {
		reply(fo.status, fo.body)
		return
	}
	var in map[string]string
	_ = json.Unmarshal(b, &in)

	switch route {
	case "POST /token":
		switch r.URL.Query().Get("grant_type") {
		case "password":
			f.mu.Lock()
			defer f.mu.Unlock()
			if in["email"] != userEmail || in["password"] != userPassword {
				reply(400, errJSON(400, "invalid_credentials"))
				return
			}
			f.seq++
			sid := fmt.Sprintf("5e55e550-0000-4000-8000-%012d", f.seq)
			aal := "aal1"
			f.sessions[sid] = &fsession{user: userID, aal: aal}
			reply(200, f.issueLocked(sid))
		case "refresh_token":
			if hook != nil {
				hook(in["refresh_token"])
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			t, ok := f.tokens[in["refresh_token"]]
			switch {
			case !ok:
				reply(400, errJSON(400, "refresh_token_not_found"))
			case f.sessions[t.sid].revoked:
				reply(400, errJSON(400, "session_not_found"))
			case t.spent:
				f.sessions[t.sid].revoked = true // reuse detection: a spent token ends the whole session
				reply(400, errJSON(400, "refresh_token_already_used"))
			default:
				t.spent = true
				reply(200, f.issueLocked(t.sid))
			}
		default:
			reply(400, errJSON(400, "validation_failed"))
		}
	case "POST /logout":
		f.mu.Lock()
		defer f.mu.Unlock()
		sid, ok := f.bearerSessionLocked(r)
		if !ok {
			reply(401, errJSON(401, "bad_jwt"))
			return
		}
		f.sessions[sid].revoked = true
		f.trail.add("gotrue:logout")
		w.WriteHeader(204)
	case "POST /recover":
		reply(200, `{}`) // the same for an address with an account and one without
	case "PUT /user":
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.bearerSessionLocked(r); !ok {
			reply(401, errJSON(401, "bad_jwt"))
			return
		}
		if len(in["password"]) < 6 {
			reply(422, errJSON(422, "weak_password"))
			return
		}
		reply(200, `{"id":"`+userID+`"}`)
	case "POST /factors":
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.bearerSessionLocked(r); !ok {
			reply(401, errJSON(401, "bad_jwt"))
			return
		}
		reply(200, `{"id":"`+factorID+`","type":"totp","friendly_name":"x","totp":{"qr_code":"data:image/svg+xml;utf-8,<svg xmlns=\"http://www.w3.org/2000/svg\"><title>QR-XYZ</title></svg>","secret":"SECRET-TOTP-XYZ","uri":"otpauth://totp/Coldmail?secret=SECRET-TOTP-XYZ"}}`)
	case "POST /factors/" + factorID + "/challenge":
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.bearerSessionLocked(r); !ok {
			reply(401, errJSON(401, "bad_jwt"))
			return
		}
		reply(200, `{"id":"`+challengeID+`","type":"totp","expires_at":1}`)
	case "POST /factors/" + factorID + "/verify":
		f.mu.Lock()
		defer f.mu.Unlock()
		sid, ok := f.bearerSessionLocked(r)
		if !ok {
			reply(401, errJSON(401, "bad_jwt"))
			return
		}
		if in["challenge_id"] != challengeID || in["code"] != totpCode {
			reply(400, errJSON(400, "mfa_verification_failed"))
			return
		}
		f.sessions[sid].aal = "aal2"
		f.verified = true
		reply(200, f.issueLocked(sid))
	default:
		reply(404, errJSON(404, "not_found"))
	}
}

func (f *fakeGoTrue) setForce(route string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.force[route] = forced{status, body}
}

func (f *fakeGoTrue) clearForce() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.force = map[string]forced{}
}

// calls is how many requests the fake got in all, and how many of one kind ("POST /token?refresh_token").
func (f *fakeGoTrue) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func (f *fakeGoTrue) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counts[key]
}

func (f *fakeGoTrue) requests() []seenReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seenReq(nil), f.reqs...)
}

// session returns the state of the session an access token or a refresh token belongs to.
func (f *fakeGoTrue) sessionOfRefresh(rt string) (fsession, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tokens[rt]
	if !ok {
		return fsession{}, false
	}
	return *f.sessions[t.sid], true
}

func (f *fakeGoTrue) accessOf(sessionLatest string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tokens[sessionLatest]
	var best string
	for at, sid := range f.access {
		if sid == t.sid {
			best = at
		}
	}
	return best
}

// mintBearer gives a fresh access token of a live session (a user who signed in elsewhere), for the routes that take a Bearer.
func (f *fakeGoTrue) mintBearer() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	sid := fmt.Sprintf("5e55e550-0000-4000-8000-%012d", f.seq)
	f.sessions[sid] = &fsession{user: userID, aal: "aal1"}
	var out map[string]any
	_ = json.Unmarshal([]byte(f.issueLocked(sid)), &out)
	return out["access_token"].(string)
}

// ---- the service around it -------------------------------------------------------------------------------------------------------------------------------------------------------------

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type env struct {
	t       *testing.T
	gt      *fakeGoTrue
	svc     *Service
	handler http.Handler
	logs    *syncBuffer
}

// newEnv builds the fake, a real gotrue.Client over it, the service (public address and a 30-day cookie unless a test says otherwise) and the platform's real handler around its routes, so that the
// request id, the access log and the catch-all are the real ones.
func newEnv(t *testing.T, mutate ...func(*Config)) *env {
	t.Helper()
	gt := newFakeGoTrue(t)
	cli, err := gotrue.New(gotrue.Config{BaseURL: gt.srv.URL, AnonKey: testAnon, ServiceKey: config.Secret(testService)})
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	log, err := logging.New("debug", logs)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Auth: cli, Logger: log, PublicBaseURL: publicBase, MaxAge: 30 * 24 * time.Hour}
	for _, m := range mutate {
		m(&cfg)
	}
	svc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := httpapi.NewHandler(httpapi.Deps{Logger: log, Pinger: okPinger{}, ReadyTimeout: time.Second, Mount: svc.Mount})
	return &env{t: t, gt: gt, svc: svc, handler: h, logs: logs}
}

type okPinger struct{}

func (okPinger) Ping(context.Context) error { return nil }

// ---- a request and what it came to -----------------------------------------------------------------------------------------------------------------------------------------------------

type answer struct {
	code   int
	header http.Header
	body   string
}

// code is the machine code of an error envelope ("" when the body is not one).
func (a answer) errCode() string {
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal([]byte(a.body), &e)
	return e.Error.Code
}

// setCookies are the raw Set-Cookie headers.
func (a answer) setCookies() []string { return a.header.Values("Set-Cookie") }

// json decodes the body into a map.
func (a answer) obj(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(a.body), &m); err != nil {
		t.Fatalf("the body is not a JSON object: %q (%v)", a.body, err)
	}
	return m
}

// req describes one request. The defaults are those of a browser's same-origin POST of the app: the public host, JSON, and (for the cookie routes) the walls satisfied.
type req struct {
	method  string
	path    string
	body    string
	ctype   string // "" means application/json when there is a body
	cookie  string // the refresh token to send in the cookie
	bearer  string
	headers map[string][]string // set exactly (a key with a nil value deletes the default)
	noWalls bool                // do not add the walls' headers (Origin, Sec-Fetch-Site, X-Platform-Csrf)
	tls     bool
	host    string
}

func (e *env) build(q req) *http.Request {
	method := q.method
	if method == "" {
		method = http.MethodPost
	}
	host := q.host
	if host == "" {
		host = publicHost
	}
	var rd io.Reader
	if q.body != "" {
		rd = strings.NewReader(q.body)
	}
	r := httptest.NewRequest(method, "http://"+host+q.path, rd)
	if q.body != "" {
		ct := q.ctype
		if ct == "" {
			ct = "application/json"
		}
		r.Header.Set("Content-Type", ct)
	}
	if !q.noWalls {
		r.Header.Set("Origin", publicBase)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set(CSRFHeader, CSRFValue)
	}
	if q.cookie != "" {
		r.AddCookie(&http.Cookie{Name: CookieName, Value: q.cookie})
	}
	if q.bearer != "" {
		r.Header.Set("Authorization", "Bearer "+q.bearer)
	}
	for k, v := range q.headers {
		r.Header.Del(k)
		for _, x := range v {
			r.Header.Add(k, x)
		}
	}
	return r
}

// do sends a request through the platform's handler and checks the properties EVERY answer of the session routes has: no-store, and none of GoTrue's words (the canary) in the body or any header.
func (e *env) do(q req) answer {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, e.build(q))
	a := answer{code: rec.Code, header: rec.Header(), body: rec.Body.String()}
	if q.path != "" && !strings.HasPrefix(q.path, "/session/") {
		return a
	}
	if rec.Code != http.StatusMethodNotAllowed && a.header.Get("Cache-Control") != "no-store" {
		e.t.Errorf("%s %s answered %d with Cache-Control %q, want no-store", q.method, q.path, rec.Code, a.header.Get("Cache-Control"))
	}
	if strings.Contains(a.body, canary) || strings.Contains(fmt.Sprint(a.header), canary) {
		e.t.Errorf("%s %s: GoTrue's words reached the browser: %s %v", q.method, q.path, a.body, a.header)
	}
	return a
}

// login signs the user in and returns the answer and the refresh token of its cookie.
func (e *env) login() (answer, string) {
	e.t.Helper()
	a := e.do(req{path: "/session/login", body: `{"email":"` + userEmail + `","password":"` + userPassword + `"}`, noWalls: true})
	if a.code != 200 {
		e.t.Fatalf("login = %d %s", a.code, a.body)
	}
	return a, cookieValue(e.t, a)
}

// cookieValue is the value of the session cookie a response sets ("" when it sets none or clears it).
func cookieValue(t *testing.T, a answer) string {
	t.Helper()
	for _, raw := range a.setCookies() {
		if strings.HasPrefix(raw, CookieName+"=") {
			v := strings.TrimPrefix(raw, CookieName+"=")
			v, _, _ = strings.Cut(v, ";")
			return v
		}
	}
	return ""
}

var requestIDRe = regexp.MustCompile(`req_[0-9a-f]{32}`)

func newRecorder() *httptest.ResponseRecorder { return httptest.NewRecorder() }

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }

// trail is the order of the effects two fakes have, for the tests of what comes before what (a sign-out revokes the platform's row before GoTrue ends the session). A nil trail ignores everything.
type trail struct {
	mu     sync.Mutex
	events []string
}

func (t *trail) add(e string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.events = append(t.events, e)
}

func (t *trail) list() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.events...)
}
