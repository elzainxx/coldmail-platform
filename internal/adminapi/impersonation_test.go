package adminapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// The HTTP layer of read-only impersonation without a database: the mapping of the store's sentinel, the refusals that are decided before the store asks the database (a zero admin.Store has no pool, so a call
// that reaches it panics: that is how these tests know a refusal came first), the answer's shape and the dial's default. The store's behaviour against a real Postgres is
// tests/harness/admin_impersonation_*_test.go.

const impTargetUser = "a1a1a1a1-0000-4000-8000-000000000001"

// impDo sends a request as the administrator at aal2 and reports whether the store was reached (a panic of the absent pool is recovered here).
func (r *rig) impDo(method, path, body string) (rec *httptest.ResponseRecorder, reachedStore bool) {
	r.t.Helper()
	tok := r.m.Mint(r.m.Good(adminLogin).With("aal", "aal2", "session_id", liveSession))
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec = httptest.NewRecorder()
	func() {
		defer func() {
			if recover() != nil {
				reachedStore = true
			}
		}()
		r.mux.ServeHTTP(rec, req)
	}()
	return rec, reachedStore
}

func TestImpersonation_TheSentinelOfASecondStartIs409ImpersonationActive(t *testing.T) {
	m := classify(admin.ErrImpersonationActive)
	if m.Code != "impersonation_active" || codeStatus[m.Code] != http.StatusConflict {
		t.Fatalf("classify(ErrImpersonationActive) = %+v (status %d), want impersonation_active / 409", m, codeStatus[m.Code])
	}
	if got := classify(errors.Join(errors.New("tx"), admin.ErrImpersonationActive)); got.Code != codeImpersonating {
		t.Errorf("a wrapped sentinel is %q", got.Code)
	}
	// the control: an unrelated conflict is not this code
	if got := classify(admin.ErrConflict); got.Code == codeImpersonating {
		t.Errorf("ErrConflict was mapped to %q", got.Code)
	}
}

func TestImpersonation_RefusalsAreDecidedBeforeTheStoreAsksTheDatabase(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct {
		name         string
		method, path string
		body         string
		status       int
		code         string
	}{
		{"a reason that is too short", "POST", "/v1/admin/impersonations", `{"user_id":"` + impTargetUser + `","reason":"ab"}`, 400, "reason_required"},
		{"no reason at all", "POST", "/v1/admin/impersonations", `{"user_id":"` + impTargetUser + `"}`, 400, "reason_required"},
		{"a user id that is not a uuid", "POST", "/v1/admin/impersonations", `{"user_id":"nobody","reason":"a support ticket"}`, 400, "validation_failed"},
		{"a member the route does not take", "POST", "/v1/admin/impersonations", `{"user_id":"` + impTargetUser + `","reason":"a support ticket","minutes":600}`, 400, "bad_request"},
		{"a body that is not JSON", "POST", "/v1/admin/impersonations", `not json`, 400, "bad_request"},
		{"ending an id that is not a uuid", "POST", "/v1/admin/impersonations/not-a-uuid/end", "", 404, "not_found"},
	} {
		rec, reached := r.impDo(c.method, c.path, c.body)
		if reached {
			t.Errorf("%s: the store asked the database before refusing", c.name)
			continue
		}
		if rec.Code != c.status || code(t, rec) != c.code {
			t.Errorf("%s: %d %q, want %d %q (%s)", c.name, rec.Code, code(t, rec), c.status, c.code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: no Cache-Control: no-store", c.name)
		}
	}
	// the control: a valid start and a valid end do reach the store (here, the absent pool), so the checks above would have seen it
	if _, reached := r.impDo("POST", "/v1/admin/impersonations", `{"user_id":"`+impTargetUser+`","reason":"a support ticket"}`); !reached {
		t.Fatal("control: a valid start did not reach the store")
	}
	if _, reached := r.impDo("POST", "/v1/admin/impersonations/"+impTargetUser+"/end", ""); !reached {
		t.Fatal("control: a valid end did not reach the store")
	}
	if _, reached := r.impDo("GET", "/v1/admin/impersonations/current", ""); !reached {
		t.Fatal("control: the current route did not reach the store")
	}
}

func TestImpersonation_TheRoutesAreBehindTheAdministratorMiddleware(t *testing.T) {
	r := newRig(t)
	for _, rt := range impersonationRoutes {
		if !strings.HasPrefix(rt.pattern, "/v1/admin/impersonations") {
			t.Errorf("route %s %s is outside /v1/admin/impersonations", rt.method, rt.pattern)
		}
		// a plain user at aal2 is refused by the middleware before any handler
		rec := r.do(rt.method, concretePath(rt.pattern), r.m.Mint(r.m.Good(plainLogin).With("aal", "aal2")))
		if rec.Code != 403 || code(t, rec) != "forbidden" {
			t.Errorf("%s %s as a plain user: %d %q, want 403 forbidden", rt.method, rt.pattern, rec.Code, code(t, rec))
		}
	}
	if len(impersonationRoutes) != 3 {
		t.Fatalf("found %d impersonation routes, want 3", len(impersonationRoutes))
	}
}

func TestImpersonation_TheViewCarriesTheDatabasesExpiryAndNeverTheReason(t *testing.T) {
	exp := time.Date(2026, 11, 28, 12, 30, 0, 123456789, time.UTC)
	v := impersonationView(admin.Impersonation{ID: "i1", UserID: "u1", UserEmail: "a@example.test", ExpiresAt: exp.In(time.FixedZone("x", 3600)), Reason: "private reason text"})
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "private reason text") || strings.Contains(string(b), "reason") {
		t.Errorf("the view carries the reason: %s", b)
	}
	var back struct {
		ID   string `json:"id"`
		User struct {
			ID    string `json:"id"`
			Email string `json:"email"`
		} `json:"user"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(b, &back); err != nil || back.ID != "i1" || back.User.ID != "u1" || back.User.Email != "a@example.test" || back.ExpiresAt != "2026-11-28T12:30:00.123456789Z" {
		t.Errorf("the view is %s (%v)", b, err)
	}
	if len(v) != 3 {
		t.Errorf("the view has %d members, want id, user, expires_at", len(v))
	}
}

func TestImpersonation_TheWindowIsTheDialAndDefaultsToThirtyMinutes(t *testing.T) {
	if got := (&API{}).impersonationTTL(); got != 30*time.Minute {
		t.Errorf("no dial: %s, want 30m", got)
	}
	if got := (&API{deps: Deps{ImpersonationTTL: 7 * time.Minute}}).impersonationTTL(); got != 7*time.Minute {
		t.Errorf("a dial of 7 minutes: %s", got)
	}
}
