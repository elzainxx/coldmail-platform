package session

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth"
	"github.com/coldmail-platform/platform/internal/enrolcode"
)

// The fakes of the platform's side of an administrator's second factor, for the unit tests of the session routes (Phase 8, A2 and A3): a token verifier that reads the unsigned test tokens of the fake GoTrue, and
// an in-memory model of admin.Enrolment that follows its rules (the uniform refusal of a code, the code consumed at the first verification, one registered factor, a session row written only by a verification,
// the row revoked by a sign-out). The database half of the same rules is proved by tests/harness against the real tables; what this file models is exactly what the handlers are held to.

const (
	adminID     = "ad000000-0000-4000-8000-0000000000a1"
	otherAdmin  = "ad000000-0000-4000-8000-0000000000b2"
	otherUser   = "0b000000-0000-4000-8000-0000000000b2"
	otherFactor = "0b000000-0000-4000-8000-0000000000f2"
)

// fakeVerifier is internal/auth for tokens the fake GoTrue mints (header.payload.signature with a made-up signature): it reads the payload, and refuses what is not one.
type fakeVerifier struct {
	mu       sync.Mutex
	down     bool            // the keys cannot be had
	rejected map[string]bool // tokens it refuses (expired, forged)
}

func (v *fakeVerifier) Verify(_ context.Context, bearer string) (auth.Claims, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.down {
		return auth.Claims{}, &auth.KeysUnavailableError{}
	}
	if v.rejected[bearer] {
		return auth.Claims{}, auth.ErrExpired
	}
	parts := strings.Split(bearer, ".")
	if len(parts) != 3 {
		return auth.Claims{}, auth.ErrMalformed
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return auth.Claims{}, auth.ErrMalformed
	}
	var p struct {
		Sub       string `json:"sub"`
		SessionID string `json:"session_id"`
		AAL       string `json:"aal"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Sub == "" {
		return auth.Claims{}, auth.ErrMalformed
	}
	return auth.Claims{Subject: p.Sub, SessionID: p.SessionID, AAL: p.AAL}, nil
}

type fFactor struct {
	codeID   string
	verified bool
	removed  bool
}

type fAdmin struct {
	id             string
	active         bool
	codeID         string
	codeHash       string
	codeUsed       bool
	codeSuperseded bool
	codeExpires    time.Time
	factors        map[string]*fFactor
}

// fakeAdminSide models admin.Enrolment.
type fakeAdminSide struct {
	mu         sync.Mutex
	now        func() time.Time
	byAuth     map[string]*fAdmin
	sessions   map[string]bool // session id -> a live row
	trail      *trail
	failRevoke bool           // the database cannot be asked to revoke
	failStand  bool           // the database cannot be asked for the standing
	calls      map[string]int // how many times each method was called
	seq        int
}

func newFakeAdminSide(now func() time.Time, tr *trail) *fakeAdminSide {
	return &fakeAdminSide{now: now, byAuth: map[string]*fAdmin{}, sessions: map[string]bool{}, trail: tr, calls: map[string]int{}}
}

// addAdmin makes the login an active administrator with no authenticator.
func (f *fakeAdminSide) addAdmin(authUser, id string) *fAdmin {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := &fAdmin{id: id, active: true, factors: map[string]*fFactor{}}
	f.byAuth[authUser] = a
	return a
}

// issue gives the administrator a new live code (the old one is superseded) and returns what a person is shown, valid for the given time.
func (f *fakeAdminSide) issue(a *fAdmin, valid time.Duration) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	display, hash, err := enrolcode.New()
	if err != nil {
		panic(err)
	}
	f.seq++
	a.codeID = "c0de0000-0000-4000-8000-" + strings.Repeat("0", 11) + string(rune('0'+f.seq%10))
	a.codeHash, a.codeUsed, a.codeSuperseded, a.codeExpires = hash, false, false, f.now().Add(valid)
	return display
}

func (f *fakeAdminSide) liveCode(a *fAdmin) bool {
	return a.codeHash != "" && !a.codeUsed && !a.codeSuperseded && f.now().Before(a.codeExpires)
}

func (a *fAdmin) registered() string {
	for id, ft := range a.factors {
		if ft.verified && !ft.removed {
			return id
		}
	}
	return ""
}

func (f *fakeAdminSide) byID(id string) *fAdmin {
	for _, a := range f.byAuth {
		if a.id == id {
			return a
		}
	}
	return nil
}

func (f *fakeAdminSide) Standing(_ context.Context, authUserID, sessionID string) (admin.Standing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["Standing"]++
	if f.failStand {
		return admin.Standing{}, errors.New("database down")
	}
	a := f.byAuth[authUserID]
	if a == nil || !a.active {
		return admin.Standing{}, nil
	}
	return admin.Standing{AdminID: a.id, DisplayName: "Ada", FactorID: a.registered(), SessionLive: f.sessions[sessionID]}, nil
}

func (f *fakeAdminSide) CheckCode(_ context.Context, adminID, code string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["CheckCode"]++
	a := f.byID(adminID)
	if a == nil || !a.active {
		return "", admin.ErrNotAdmin
	}
	canonical, shaped := enrolcode.Normalize(code)
	presented := enrolcode.Hash(canonical)
	stored, live := enrolcode.Absent, false
	if f.liveCode(a) {
		stored, live = a.codeHash, true
	}
	match := enrolcode.Equal(presented, stored)
	if !(match && shaped && live && a.registered() == "") {
		return "", admin.ErrEnrolCodeInvalid
	}
	return a.codeID, nil
}

func (f *fakeAdminSide) RegisterFactor(_ context.Context, adminID, codeID, factorID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["RegisterFactor"]++
	a := f.byID(adminID)
	if a == nil || !a.active {
		return admin.ErrNotAdmin
	}
	if !f.liveCode(a) || a.codeID != codeID || a.registered() != "" {
		return admin.ErrEnrolCodeInvalid
	}
	a.factors[strings.ToLower(factorID)] = &fFactor{codeID: codeID}
	return nil
}

func (f *fakeAdminSide) FactorState(_ context.Context, adminID, factorID string) (admin.FactorState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["FactorState"]++
	a := f.byID(adminID)
	if a == nil {
		return admin.FactorState{}, nil
	}
	ft := a.factors[strings.ToLower(factorID)]
	if ft == nil || ft.removed {
		return admin.FactorState{}, nil
	}
	return admin.FactorState{Registered: true, Verified: ft.verified, CodeLive: f.liveCode(a) && a.codeID == ft.codeID}, nil
}

func (f *fakeAdminSide) CompleteVerification(_ context.Context, adminID, factorID, sessionID string, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["CompleteVerification"]++
	a := f.byID(adminID)
	if a == nil || !a.active {
		return false, admin.ErrNotAdmin
	}
	ft := a.factors[strings.ToLower(factorID)]
	if ft == nil || ft.removed {
		return false, admin.ErrFactorUnknown
	}
	first := false
	if !ft.verified {
		if !f.liveCode(a) || a.codeID != ft.codeID {
			return false, admin.ErrEnrolCodeInvalid
		}
		a.codeUsed, ft.verified, first = true, true, true
	}
	f.sessions[sessionID] = true
	return first, nil
}

func (f *fakeAdminSide) RevokeSession(_ context.Context, sessionID string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["RevokeSession"]++
	if f.failRevoke {
		return 0, errors.New("database down")
	}
	f.trail.add("row:revoked")
	if f.sessions[sessionID] {
		f.sessions[sessionID] = false
		return 1, nil
	}
	return 0, nil
}

func (f *fakeAdminSide) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

// fakeClock is a clock a test moves.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// adminEnv is the env of the session tests with the platform's admin side in it: the user of the fake GoTrue (userID) is an active administrator of the fake side, with no authenticator yet.
type adminEnv struct {
	*env
	side     *fakeAdminSide
	verifier *fakeVerifier
	clock    *fakeClock
	trail    *trail
	admin    *fAdmin
	attempts int
}

func newAdminEnv(t *testing.T, attempts int, mutate ...func(*Config)) *adminEnv {
	t.Helper()
	clock := &fakeClock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	tr := &trail{}
	side := newFakeAdminSide(clock.Now, tr)
	ver := &fakeVerifier{rejected: map[string]bool{}}
	ae := &adminEnv{side: side, verifier: ver, clock: clock, trail: tr, attempts: attempts}
	ms := append([]func(*Config){func(c *Config) {
		c.Verifier, c.Admins, c.AdminSessionTTL, c.EnrolAttempts, c.Now = ver, side, 12*time.Hour, attempts, clock.Now
	}}, mutate...)
	ae.env = newEnv(t, ms...)
	ae.env.gt.trail = tr
	ae.admin = side.addAdmin(userID, adminID)
	return ae
}

// signIn signs the user in with the password and returns the answer's access token, the refresh token of the cookie and the session id.
func (e *adminEnv) signIn() (bearer, refresh, session string) {
	e.t.Helper()
	_, rt := e.login()
	sess, ok := e.gt.sessionOfRefresh(rt)
	if !ok {
		e.t.Fatal("no session behind the cookie")
	}
	bearer = e.gt.accessOf(sess.latest)
	return bearer, rt, sessionIDOf(bearer)
}

func jsonBody(kv ...string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func (e *adminEnv) enroll(bearer, code string) answer {
	e.t.Helper()
	return e.do(req{path: "/session/mfa/enroll", body: jsonBody("enrolment_code", code), bearer: bearer, noWalls: true})
}

func (e *adminEnv) verify(bearer, factor, code string) answer {
	e.t.Helper()
	return e.do(req{path: "/session/mfa/verify", body: jsonBody("factor_id", factor, "code", code), bearer: bearer, noWalls: true})
}

func (e *adminEnv) me(bearer string) answer {
	e.t.Helper()
	return e.do(req{method: http.MethodGet, path: "/session/me", bearer: bearer, noWalls: true})
}
