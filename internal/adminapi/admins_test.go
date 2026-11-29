package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
)

// The HTTP half of the administrator-management routes (Phase 8, A2): the shapes, the reason, the id in the path, the mapping of every refusal, and that an enrolment code is in the ONE answer that made it and
// nowhere else (not in a log line, not in a list, not in an error). The rules and the audit row are the store's; the harness proves them against a real database.

const (
	amTarget = "66666666-6666-4666-8666-666666666666"
	amCode   = "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-0000-1111"
)

type amFake struct {
	mu      sync.Mutex
	calls   []string
	adminID string
	session string
	req     admin.CreateAdminReq
	target  string
	reason  string
	ttl     time.Duration
	err     error
	list    []admin.AdminEntry
}

func (f *amFake) note(ctx context.Context, name, adminID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	f.adminID, f.session = adminID, admin.SessionFrom(ctx)
	return f.err
}

func (f *amFake) entry() admin.AdminEntry {
	return admin.AdminEntry{ID: amTarget, DisplayName: "Bea", Email: "bea@example.test", Active: true, CreatedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
}

func (f *amFake) ListAdmins(ctx context.Context, adminID string) ([]admin.AdminEntry, error) {
	if err := f.note(ctx, "list", adminID); err != nil {
		return nil, err
	}
	return f.list, nil
}

func (f *amFake) CreateAdmin(ctx context.Context, adminID string, req admin.CreateAdminReq, ttl time.Duration) (admin.CreateAdminResult, error) {
	if err := f.note(ctx, "create", adminID); err != nil {
		return admin.CreateAdminResult{}, err
	}
	f.req, f.ttl = req, ttl
	if _, err := admin.CleanReason(req.Reason); err != nil {
		return admin.CreateAdminResult{}, err
	}
	return admin.CreateAdminResult{Admin: f.entry(), Code: admin.IssuedCode{Code: amCode, ExpiresAt: time.Date(2026, 11, 29, 12, 30, 0, 0, time.UTC)}}, nil
}

func (f *amFake) IssueEnrolmentCode(ctx context.Context, adminID, targetID, reason string, ttl time.Duration) (admin.IssueResult, error) {
	if err := f.note(ctx, "issue", adminID); err != nil {
		return admin.IssueResult{}, err
	}
	f.target, f.reason, f.ttl = targetID, reason, ttl
	if _, err := admin.CleanReason(reason); err != nil {
		return admin.IssueResult{}, err
	}
	return admin.IssueResult{Admin: f.entry(), Code: admin.IssuedCode{Code: amCode, ExpiresAt: time.Date(2026, 11, 29, 12, 30, 0, 0, time.UTC)}, FactorsRemoved: 1, SessionsRevoked: 2}, nil
}

func (f *amFake) DeactivateAdmin(ctx context.Context, adminID, targetID, reason string) (admin.DeactivateResult, error) {
	if err := f.note(ctx, "deactivate", adminID); err != nil {
		return admin.DeactivateResult{}, err
	}
	f.target, f.reason = targetID, reason
	if _, err := admin.CleanReason(reason); err != nil {
		return admin.DeactivateResult{}, err
	}
	e := f.entry()
	e.Active = false
	return admin.DeactivateResult{Admin: e, SessionsRevoked: 3}, nil
}

type amRig struct {
	t    *testing.T
	m    *authtest.Minter
	mux  *http.ServeMux
	fake *amFake
	logs *bytes.Buffer
}

func newAmRig(t *testing.T, mutate ...func(*Deps)) *amRig {
	t.Helper()
	m := authtest.NewHS256(t)
	f := &amFake{}
	logs := &bytes.Buffer{}
	d := Deps{Verifier: m.Verifier(t), Resolver: fakeResolver{}, Admins: &fakeAdmins{}, Store: &admin.Store{}, AdminMgmt: f, Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	for _, mu := range mutate {
		mu(&d)
	}
	a, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	return &amRig{t: t, m: m, mux: mux, fake: f, logs: logs}
}

func (r *amRig) send(method, path, body string) *httptest.ResponseRecorder {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+r.m.Mint(r.m.Good(adminLogin).With("aal", "aal2", "session_id", liveSession)))
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

func TestAdmins_ListIsTheStoresListWithNoCodeAndEmptyIsAnArray(t *testing.T) {
	r := newAmRig(t)
	rec := r.send(http.MethodGet, "/v1/admin/admins", "")
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"admins":[]}` {
		t.Fatalf("an empty list = %d %q, want 200 {\"admins\":[]}", rec.Code, rec.Body.String())
	}
	r.fake.list = []admin.AdminEntry{{ID: amTarget, DisplayName: "Bea", Email: "bea@example.test", Active: true, HasFactor: true, Pending: false, Sessions: 2, CreatedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}}
	rec = r.send(http.MethodGet, "/v1/admin/admins", "")
	var got struct {
		Admins []map[string]any `json:"admins"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Admins) != 1 {
		t.Fatalf("the list = %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	for _, k := range []string{"id", "display_name", "email", "active", "has_factor", "enrolment_pending", "sessions", "created_at", "disabled_at"} {
		if _, ok := got.Admins[0][k]; !ok {
			t.Errorf("the entry has no %q: %v", k, got.Admins[0])
		}
	}
	for k := range got.Admins[0] {
		if strings.Contains(k, "code") && k != "enrolment_pending" || strings.Contains(k, "hash") {
			t.Errorf("the entry carries %q: a list never carries a code or a hash", k)
		}
	}
	if r.fake.adminID != adminLogin || r.fake.session != liveSession {
		t.Errorf("the store was called as admin %q with the session %q, want the token's (%q, %q)", r.fake.adminID, r.fake.session, adminLogin, liveSession)
	}
}

func TestAdmins_CreateGivesTheCodeOnceInItsOwnAnswerAndLogsNoneOfIt(t *testing.T) {
	r := newAmRig(t)
	rec := r.send(http.MethodPost, "/v1/admin/admins", `{"user_id":"`+amTarget+`","display_name":"Bea","reason":"new hire in support"}`)
	if rec.Code != 201 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("create = %d (Cache-Control %q) %s, want 201 and no-store", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
	}
	var out struct {
		Admin       map[string]any `json:"admin"`
		Reactivated bool           `json:"reactivated"`
		Enrolment   struct {
			Code      string `json:"code"`
			ExpiresAt string `json:"expires_at"`
		} `json:"enrolment"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Enrolment.Code != amCode || out.Enrolment.ExpiresAt != "2026-11-29T12:30:00Z" || out.Admin["id"] != amTarget || out.Reactivated {
		t.Fatalf("the answer = %s", rec.Body.String())
	}
	if r.fake.req.UserID != amTarget || r.fake.req.DisplayName != "Bea" || r.fake.req.Reason != "new hire in support" || r.fake.ttl != DefaultEnrolCodeTTL {
		t.Fatalf("the store was given %+v with a code life of %v", r.fake.req, r.fake.ttl)
	}
	// the code is in that one body and in nothing else: not a log line, and not the list that follows
	if strings.Contains(r.logs.String(), amCode) || strings.Contains(r.logs.String(), strings.ReplaceAll(amCode, "-", "")) {
		t.Fatalf("the code reached the log:\n%s", r.logs.String())
	}
	if list := r.send(http.MethodGet, "/v1/admin/admins", ""); strings.Contains(list.Body.String(), amCode) {
		t.Fatalf("the list carries the code: %s", list.Body.String())
	}
	// the control: the instrument sees a code when it is there (the answer above), so the empty log is a fact and not a blind spot
	if !strings.Contains(rec.Body.String(), amCode) {
		t.Fatal("control: the answer does not hold the code")
	}
}

func TestAdmins_TheCodeLifeIsTheDialAndAReasonIsRequired(t *testing.T) {
	r := newAmRig(t, func(d *Deps) { d.EnrolCodeTTL = 45 * time.Minute })
	if rec := r.send(http.MethodPost, "/v1/admin/admins", `{"user_id":"`+amTarget+`","reason":"a good reason"}`); rec.Code != 201 || r.fake.ttl != 45*time.Minute {
		t.Fatalf("create = %d, code life %v, want 201 and the dial's 45 minutes", rec.Code, r.fake.ttl)
	}
	for _, path := range []string{"/v1/admin/admins", "/v1/admin/admins/" + amTarget + "/enrolment-code", "/v1/admin/admins/" + amTarget + "/deactivate"} {
		body := `{"reason":"x"}`
		if path == "/v1/admin/admins" {
			body = `{"user_id":"` + amTarget + `","reason":"x"}`
		}
		rec := r.send(http.MethodPost, path, body)
		if rec.Code != 400 || code(t, rec) != "reason_required" {
			t.Errorf("POST %s with a reason of one character = %d %q, want 400 reason_required", path, rec.Code, code(t, rec))
		}
		if strings.Contains(rec.Body.String(), amCode) {
			t.Errorf("POST %s: an error carries the code", path)
		}
	}
}

func TestAdmins_IssueAndDeactivateTakeTheIdFromThePathAndTheAdministratorFromTheToken(t *testing.T) {
	r := newAmRig(t)
	rec := r.send(http.MethodPost, "/v1/admin/admins/"+strings.ToUpper(amTarget)+"/enrolment-code", `{"reason":"lost the phone"}`)
	var issue struct {
		Admin     map[string]any `json:"admin"`
		Enrolment struct{ Code string }
		Removed   int `json:"factors_removed"`
		Revoked   int `json:"sessions_revoked"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &issue); err != nil || rec.Code != 200 || issue.Enrolment.Code != amCode || issue.Removed != 1 || issue.Revoked != 2 {
		t.Fatalf("issue = %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	if r.fake.target != amTarget || r.fake.reason != "lost the phone" || r.fake.adminID != adminLogin {
		t.Fatalf("the store was asked for target %q reason %q as %q", r.fake.target, r.fake.reason, r.fake.adminID)
	}
	rec = r.send(http.MethodPost, "/v1/admin/admins/"+amTarget+"/deactivate", `{"reason":"left the company"}`)
	var deact struct {
		Admin   map[string]any `json:"admin"`
		Revoked int            `json:"sessions_revoked"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &deact); err != nil || rec.Code != 200 || deact.Revoked != 3 || deact.Admin["active"] != false {
		t.Fatalf("deactivate = %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	if strings.Contains(rec.Body.String(), amCode) {
		t.Fatalf("a deactivation answer carries a code: %s", rec.Body.String())
	}
	// an id that is not a uuid is an id nobody has, and nothing reaches the store
	before := len(r.fake.calls)
	for _, path := range []string{"/v1/admin/admins/not-an-id/enrolment-code", "/v1/admin/admins/not-an-id/deactivate", "/v1/admin/admins/00000000-0000-0000/deactivate"} {
		if rec := r.send(http.MethodPost, path, `{"reason":"a good reason"}`); rec.Code != 404 || code(t, rec) != "not_found" {
			t.Errorf("POST %s = %d %q, want 404 not_found", path, rec.Code, code(t, rec))
		}
	}
	if len(r.fake.calls) != before {
		t.Errorf("the store was called for an id that is not a uuid: %v", r.fake.calls[before:])
	}
}

func TestAdmins_BodiesAreStrict(t *testing.T) {
	r := newAmRig(t)
	for name, c := range map[string]struct {
		path, body, ctype string
		status            int
		code              string
	}{
		"an unknown member":      {"/v1/admin/admins", `{"user_id":"` + amTarget + `","reason":"a good reason","is_admin":true}`, "application/json", 400, "bad_request"},
		"not JSON":               {"/v1/admin/admins", `user_id=1`, "application/x-www-form-urlencoded", 415, "unsupported_media_type"},
		"two objects":            {"/v1/admin/admins", `{"reason":"a good reason"}{}`, "application/json", 400, "bad_request"},
		"an issue with a member": {"/v1/admin/admins/" + amTarget + "/enrolment-code", `{"reason":"a good reason","code":"x"}`, "application/json", 400, "bad_request"},
	} {
		req := httptest.NewRequest(http.MethodPost, c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", c.ctype)
		req.Header.Set("Authorization", "Bearer "+r.m.Mint(r.m.Good(adminLogin).With("aal", "aal2", "session_id", liveSession)))
		rec := httptest.NewRecorder()
		r.mux.ServeHTTP(rec, req)
		if rec.Code != c.status || code(t, rec) != c.code {
			t.Errorf("%s = %d %q, want %d %q", name, rec.Code, code(t, rec), c.status, c.code)
		}
	}
	if len(r.fake.calls) != 0 {
		t.Errorf("a refused body reached the store: %v", r.fake.calls)
	}
}

func TestAdmins_EveryRefusalOfTheStoreIsOneCodeWithNoCodeInIt(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
		reason string
	}{
		{"not found", admin.ErrNotFound, 404, "not_found", ""},
		{"already an administrator", admin.ErrAlreadyExists, 409, "already_exists", ""},
		{"own code", &admin.ConflictError{Reason: "own_code"}, 409, "conflict", "own_code"},
		{"own account", &admin.ConflictError{Reason: "own_account"}, 409, "conflict", "own_account"},
		{"not active", &admin.ConflictError{Reason: "not_active"}, 409, "conflict", "not_active"},
		{"already inactive", &admin.ConflictError{Reason: "already_inactive"}, 409, "conflict", "already_inactive"},
		{"busy", &admin.ConflictError{Reason: "busy"}, 409, "conflict", "busy"},
		{"a plain conflict", admin.ErrConflict, 409, "conflict", ""},
		{"the audit row could not be written", admin.ErrAuditUnavailable, 503, "audit_unavailable", ""},
		{"no longer an administrator", admin.ErrNotAdmin, 403, "forbidden", ""},
		{"the session was revoked in between", admin.ErrNoSession, 403, "mfa_required", ""},
		{"a bad display name", admin.Invalid("display_name", "invalid"), 400, "validation_failed", ""},
		{"anything else", errors.New("boom " + amCode), 500, "internal_error", ""},
	}
	for _, c := range cases {
		for _, route := range []struct{ method, path, body string }{
			{"POST", "/v1/admin/admins", `{"user_id":"` + amTarget + `","reason":"a good reason"}`},
			{"POST", "/v1/admin/admins/" + amTarget + "/enrolment-code", `{"reason":"a good reason"}`},
			{"POST", "/v1/admin/admins/" + amTarget + "/deactivate", `{"reason":"a good reason"}`},
			{"GET", "/v1/admin/admins", ""},
		} {
			r := newAmRig(t)
			r.fake.err = c.err
			rec := r.send(route.method, route.path, route.body)
			if rec.Code != c.status || code(t, rec) != c.code {
				t.Errorf("%s on %s %s = %d %q, want %d %q", c.name, route.method, route.path, rec.Code, code(t, rec), c.status, c.code)
			}
			if c.reason != "" {
				var e struct {
					Error struct {
						Details map[string]any `json:"details"`
					} `json:"error"`
				}
				_ = json.Unmarshal(rec.Body.Bytes(), &e)
				if e.Error.Details["reason"] != c.reason {
					t.Errorf("%s: details = %v, want the word %q", c.name, e.Error.Details, c.reason)
				}
			}
			if strings.Contains(rec.Body.String(), amCode) {
				t.Errorf("%s: the error body carries the text of the error", c.name)
			}
		}
	}
}

// the four routes are listed in the one table the sweeps walk: a route left out of allRoutes would escape the authentication sweeps
func TestAdmins_TheFourRoutesAreInTheRouteTable(t *testing.T) {
	want := []string{"GET /v1/admin/admins", "POST /v1/admin/admins", "POST /v1/admin/admins/{id}/enrolment-code", "POST /v1/admin/admins/{id}/deactivate"}
	have := map[string]bool{}
	for _, r := range Routes() {
		have[r] = true
	}
	for _, w := range want {
		if !have[w] {
			t.Errorf("%s is not in the route table", w)
		}
	}
	if have["GET /v1/admin/admins/{id}"] {
		t.Error("a route nobody specified is mounted")
	}
}
