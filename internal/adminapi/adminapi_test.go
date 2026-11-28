package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/tenant"
)

const (
	adminLogin   = "11111111-1111-4111-8111-111111111111"
	plainLogin   = "22222222-2222-4222-8222-222222222222"
	disabledUser = "33333333-3333-4333-8333-333333333333"
	unknownLogin = "44444444-4444-4444-8444-444444444444"
)

// fakeResolver knows four logins: an administrator, a plain user, a user that was an administrator and is disabled, and (by omission) an unknown one.
type fakeResolver struct{}

func (fakeResolver) ByAuthUser(_ context.Context, id string) (tenant.Tenant, error) {
	switch id {
	case adminLogin, plainLogin, disabledUser:
		return tenant.Tenant{UserID: id, AuthUserID: id, Active: true}, nil
	}
	return tenant.Tenant{}, tenant.ErrUnknownLogin
}

type fakeAdmins struct{ calls int }

func (f *fakeAdmins) Authenticate(_ context.Context, id string) (admin.Admin, error) {
	f.calls++
	if id == adminLogin {
		return admin.Admin{ID: id, DisplayName: "Ada"}, nil
	}
	return admin.Admin{}, admin.ErrNotAdmin
}

type rig struct {
	t      *testing.T
	m      *authtest.Minter
	api    *API
	admins *fakeAdmins
	mux    *http.ServeMux
}

func newRig(t *testing.T) *rig {
	t.Helper()
	m := authtest.NewHS256(t)
	adm := &fakeAdmins{}
	a, err := New(Deps{Verifier: m.Verifier(t), Resolver: fakeResolver{}, Admins: adm, Store: &admin.Store{}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	return &rig{t: t, m: m, api: a, admins: adm, mux: mux}
}

func (r *rig) do(method, path, bearer string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(""))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

func code(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Error.Code
}

// concretePath fills the {placeholders} of a route pattern with a value.
func concretePath(p string) string {
	for {
		i := strings.IndexByte(p, '{')
		if i < 0 {
			return p
		}
		j := strings.IndexByte(p[i:], '}')
		p = p[:i] + "x" + p[i+j+1:]
	}
}

// TestAuth_EveryRouteRefusesEveryCallerThatIsNotAnAdministratorWithASecondFactor is the sweep over the whole route table (the table, not a sample): no token, a forged token, a plain user at both
// assurance levels, a disabled administrator and an unknown login get nothing from any route, and an administrator on aal1 is told to use the second factor. The control is the administrator at
// aal2, who is not refused by the middleware (the handler answers; with no store behind it, anything but 401/403 proves the handler was reached).
func TestAuth_EveryRouteRefusesEveryCallerThatIsNotAnAdministratorWithASecondFactor(t *testing.T) {
	r := newRig(t)
	if len(allRoutes()) == 0 {
		t.Fatal("found 0 routes: the instrument matched nothing")
	}
	aal1 := func(sub string) string { return r.m.Mint(r.m.Good(sub).With("aal", "aal1")) }
	aal2 := func(sub string) string { return r.m.Mint(r.m.Good(sub).With("aal", "aal2")) }
	noAAL := func(sub string) string { return r.m.Token(sub) }
	forged := r.m.Forged(r.m.Good(adminLogin).With("aal", "aal2"))

	cases := []struct {
		name   string
		bearer string
		status int
		code   string
	}{
		{"no token", "", 401, "unauthenticated"},
		{"a forged token", forged, 401, "unauthenticated"},
		{"an unknown login at aal2", aal2(unknownLogin), 401, "unauthenticated"},
		{"a plain user at aal1", aal1(plainLogin), 403, "forbidden"},
		{"a plain user at aal2", aal2(plainLogin), 403, "forbidden"},
		{"a disabled administrator at aal2", aal2(disabledUser), 403, "forbidden"},
		{"an administrator at aal1", aal1(adminLogin), 403, "mfa_required"},
		{"an administrator whose token has no aal claim", noAAL(adminLogin), 403, "mfa_required"},
	}
	for _, rt := range allRoutes() {
		for _, c := range cases {
			rec := r.do(rt.method, concretePath(rt.pattern), c.bearer)
			if rec.Code != c.status || code(t, rec) != c.code {
				t.Errorf("%s %s as %s: got %d %q, want %d %q", rt.method, rt.pattern, c.name, rec.Code, code(t, rec), c.status, c.code)
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s: no Cache-Control: no-store", rt.method, rt.pattern)
			}
		}
	}
	// the control: the administrator at aal2 passes the middleware on /v1/admin/me
	rec := r.do(http.MethodGet, "/v1/admin/me", aal2(adminLogin))
	if rec.Code != http.StatusOK {
		t.Fatalf("control: GET /v1/admin/me as the administrator at aal2 = %d %s", rec.Code, rec.Body.String())
	}
	var me struct {
		Admin struct{ ID, DisplayName string } `json:"admin"`
		AAL   string                           `json:"aal"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	if me.AAL != "aal2" || me.Admin.ID != adminLogin {
		t.Fatalf("control: unexpected /v1/admin/me body %s", rec.Body.String())
	}
}

func TestAuth_ANonAdminLearnsNothingAboutMFA(t *testing.T) {
	r := newRig(t)
	a := r.do(http.MethodGet, "/v1/admin/me", r.m.Mint(r.m.Good(plainLogin).With("aal", "aal1")))
	b := r.do(http.MethodGet, "/v1/admin/me", r.m.Mint(r.m.Good(plainLogin).With("aal", "aal2")))
	if a.Code != b.Code || code(t, a) != code(t, b) {
		t.Fatalf("a plain user must get the same answer at both assurance levels: %d %q against %d %q", a.Code, code(t, a), b.Code, code(t, b))
	}
}

func TestClassify_KnownErrors(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"not admin":    {admin.ErrNotAdmin, codeForbidden},
		"reason":       {admin.ErrReasonRequired, codeReasonRequired},
		"audit":        {admin.ErrAuditUnavailable, codeAuditUnavailable},
		"validation":   {admin.Invalid("amount", "too_small"), codeValidationFailed},
		"not found":    {admin.ErrNotFound, codeNotFound},
		"conflict":     {admin.ErrConflict, codeConflict},
		"keys down":    {auth.ErrKeysUnavailable, codeAuthUnavailable},
		"unknown":      {errors.New("boom with secret=hunter2"), codeInternal},
		"wrapped miss": {errors.Join(errors.New("x"), admin.ErrNotFound), codeNotFound},
	} {
		if got := classify(c.err).Code; got != c.want {
			t.Errorf("%s: classify = %q, want %q", name, got, c.want)
		}
	}
	for code := range codeStatus {
		if messages[code] == "" {
			t.Errorf("code %s has no message", code)
		}
	}
	for code := range messages {
		if codeStatus[code] == 0 {
			t.Errorf("code %s has no status", code)
		}
	}
}
