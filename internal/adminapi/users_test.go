package adminapi

// The HTTP half of the users, credits, module 3, unit cost and audit slice, proved with a FAKE store (UserAdmin): the shapes of the answers (the contract of Docs/phase-7-spec.md: field names are what the web app
// reads), the validation the handlers own (a path id, a body, a limit, a date), the reason (the raw text reaches the store and the store's refusal is the 400), paging, the mapping of every refusal the stores can
// make, and the CSV. What the stores DO (the transaction, the audit row, the ledger, the lock) is proved against a real database by tests/harness/admin_users_*_test.go; here nothing is a database.
//
// The fake is faithful where the contract is: it judges a reason with admin.CleanReason, as the store does, so "a reason is required" is proved through the handler and not assumed.

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/money"
)

const (
	uaUser1 = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	uaUser2 = "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"
)

var uaT0 = time.Date(2026, 11, 28, 10, 0, 0, 123456000, time.UTC)

// uaCall is one call a handler made to the store.
type uaCall struct {
	Method string
	Args   []any
}

// fakeUA is the store of the slice as the handlers see it: every call recorded with its arguments, an error to answer per method, and canned data.
type fakeUA struct {
	mu    sync.Mutex
	calls []uaCall
	errs  map[string]error // by method name; a method with an error answers it and nothing else

	next    string // the next_cursor every page answers
	entries []admin.AuditEntry
	// exportBefore runs inside ExportAudit before any row (a hook for the "fails before the first byte" case)
	exportErr error
	// exportMid makes ExportAudit fail after n rows
	exportMidFail int
}

func newFakeUA() *fakeUA { return &fakeUA{errs: map[string]error{}} }

func (f *fakeUA) rec(m string, args ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, uaCall{m, args})
	return f.errs[m]
}

func (f *fakeUA) seen() []uaCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uaCall(nil), f.calls...)
}

func (f *fakeUA) last() uaCall {
	c := f.seen()
	if len(c) == 0 {
		return uaCall{}
	}
	return c[len(c)-1]
}

func uaUser() admin.User {
	until := uaT0.Add(48 * time.Hour)
	return admin.User{ID: uaUser1, Email: "ann@example.test", IsActive: true, IsAdmin: false, CreatedAt: uaT0,
		Balances: admin.UserBalances{M1: admin.CreditBalance{Available: 100, Reserved: 5}, M2: admin.CreditBalance{Available: 7, Reserved: 0}},
		M3:       admin.M3Summary{Enabled: true, Until: &until, State: "active"}, ActiveJobs: 2}
}

func uaM3() admin.M3Detail {
	until := uaT0.Add(48 * time.Hour)
	return admin.M3Detail{Enabled: true, Until: &until, Wanted: "active", Observed: "suspended", Converged: false}
}

func uaLedger() admin.LedgerEntry {
	return admin.LedgerEntry{ID: 41, Module: "m1", Kind: "grant", AvailableDelta: 500, ReservedDelta: 0, ActingAdmin: &admin.NamedAdmin{ID: adminLogin, DisplayName: "Ada"}, Reason: "welcome", CreatedAt: uaT0}
}

func uaUnit() admin.UnitCost {
	return admin.UnitCost{Unit: "m1_own", Module: "m1", Description: "own", Cost: 1, UpdatedAt: uaT0, ChangedBy: &admin.NamedAdmin{ID: adminLogin, DisplayName: "Ada"}}
}

func uaAudit(id int64, reason string) admin.AuditEntry {
	return admin.AuditEntry{ID: id, Admin: admin.NamedAdmin{ID: adminLogin, DisplayName: "Ada"}, EntryType: "action", Action: "credits.grant", TargetType: "ledger", TargetID: "41",
		TargetUser: &admin.TargetUser{ID: uaUser1, Email: "ann@example.test"}, Reason: reason, Details: json.RawMessage(`{"credits_added":500,"module_id":"m1"}`), CreatedAt: uaT0}
}

func (f *fakeUA) ListUsers(_ context.Context, adminID, q, cursor string, limit int) ([]admin.User, string, error) {
	if err := f.rec("ListUsers", adminID, q, cursor, limit); err != nil {
		return nil, "", err
	}
	return []admin.User{uaUser()}, f.next, nil
}

func (f *fakeUA) GetUser(_ context.Context, adminID, userID string) (admin.UserDetail, error) {
	if err := f.rec("GetUser", adminID, userID); err != nil {
		return admin.UserDetail{}, err
	}
	return admin.UserDetail{User: uaUser(), M3: uaM3(), RecentJobs: nil}, nil
}

func (f *fakeUA) InviteUser(_ context.Context, adminID string, req admin.InviteReq, inv admin.Inviter) (admin.User, error) {
	if err := f.rec("InviteUser", adminID, req, inv != nil); err != nil {
		return admin.User{}, err
	}
	if _, err := admin.CleanReason(req.Reason); err != nil {
		return admin.User{}, err
	}
	return uaUser(), nil
}

func (f *fakeUA) SetUserActive(_ context.Context, adminID, userID string, active bool, reason string) (admin.User, error) {
	if err := f.rec("SetUserActive", adminID, userID, active, reason); err != nil {
		return admin.User{}, err
	}
	if _, err := admin.CleanReason(reason); err != nil {
		return admin.User{}, err
	}
	u := uaUser()
	u.IsActive = active
	return u, nil
}

func (f *fakeUA) credit(m string, adminID string, req admin.CreditReq) (admin.CreditResult, error) {
	if err := f.rec(m, adminID, req); err != nil {
		return admin.CreditResult{}, err
	}
	if _, err := admin.CleanReason(req.Reason); err != nil {
		return admin.CreditResult{}, err
	}
	return admin.CreditResult{Entry: uaLedger(), Balance: admin.CreditBalance{Available: 500, Reserved: 0}}, nil
}

func (f *fakeUA) GrantCredits(_ context.Context, adminID string, req admin.CreditReq) (admin.CreditResult, error) {
	return f.credit("GrantCredits", adminID, req)
}

func (f *fakeUA) AdjustCredits(_ context.Context, adminID string, req admin.CreditReq) (admin.CreditResult, error) {
	return f.credit("AdjustCredits", adminID, req)
}

func (f *fakeUA) Ledger(_ context.Context, adminID, userID, module, cursor string, limit int) ([]admin.LedgerEntry, string, error) {
	if err := f.rec("Ledger", adminID, userID, module, cursor, limit); err != nil {
		return nil, "", err
	}
	return []admin.LedgerEntry{uaLedger()}, f.next, nil
}

func (f *fakeUA) EnableM3(_ context.Context, adminID, userID string, until *time.Time, reason string) (admin.M3Detail, error) {
	if err := f.rec("EnableM3", adminID, userID, until, reason); err != nil {
		return admin.M3Detail{}, err
	}
	if _, err := admin.CleanReason(reason); err != nil {
		return admin.M3Detail{}, err
	}
	return uaM3(), nil
}

func (f *fakeUA) DisableM3(_ context.Context, adminID, userID, reason string) (admin.M3Detail, error) {
	if err := f.rec("DisableM3", adminID, userID, reason); err != nil {
		return admin.M3Detail{}, err
	}
	if _, err := admin.CleanReason(reason); err != nil {
		return admin.M3Detail{}, err
	}
	d := uaM3()
	d.Enabled, d.Until, d.Wanted = false, nil, "suspended"
	return d, nil
}

func (f *fakeUA) M3Sync(_ context.Context, adminID string, only bool, cursor string, limit int) ([]admin.M3SyncRow, string, error) {
	if err := f.rec("M3Sync", adminID, only, cursor, limit); err != nil {
		return nil, "", err
	}
	until := uaT0.Add(time.Hour)
	return []admin.M3SyncRow{{ID: uaUser1, Email: "ann@example.test", Enabled: true, Until: &until, Wanted: "active", Observed: "suspended", Converged: false}}, f.next, nil
}

func (f *fakeUA) UnitCosts(_ context.Context, adminID string) ([]admin.UnitCost, error) {
	if err := f.rec("UnitCosts", adminID); err != nil {
		return nil, err
	}
	seed := admin.UnitCost{Unit: "m2_accepted", Module: "m2", Description: "accepted", Cost: 1, UpdatedAt: uaT0}
	return []admin.UnitCost{uaUnit(), seed}, nil
}

func (f *fakeUA) UpdateUnitCost(_ context.Context, adminID, unit string, cost int64, reason string) (admin.UnitCost, error) {
	if err := f.rec("UpdateUnitCost", adminID, unit, cost, reason); err != nil {
		return admin.UnitCost{}, err
	}
	if _, err := admin.CleanReason(reason); err != nil {
		return admin.UnitCost{}, err
	}
	u := uaUnit()
	u.Cost = cost
	return u, nil
}

func (f *fakeUA) UnitCostHistory(_ context.Context, adminID, unit string) ([]admin.UnitCostChange, error) {
	if err := f.rec("UnitCostHistory", adminID, unit); err != nil {
		return nil, err
	}
	old := int64(1)
	return []admin.UnitCostChange{
		{OldCost: &old, NewCost: 3, ChangedBy: &admin.NamedAdmin{ID: adminLogin, DisplayName: "Ada"}, Reason: "price review", ChangedAt: uaT0},
		{OldCost: nil, NewCost: 1, ChangedBy: nil, Reason: "seeded", ChangedAt: uaT0.Add(-time.Hour)},
	}, nil
}

func (f *fakeUA) SearchAudit(_ context.Context, adminID string, flt admin.AuditFilter, cursor string, limit int) ([]admin.AuditEntry, string, error) {
	if err := f.rec("SearchAudit", adminID, flt, cursor, limit); err != nil {
		return nil, "", err
	}
	return f.entries, f.next, nil
}

func (f *fakeUA) ExportAudit(_ context.Context, adminID string, flt admin.AuditFilter, fn func(admin.AuditEntry) error) error {
	if err := f.rec("ExportAudit", adminID, flt); err != nil {
		return err
	}
	if f.exportErr != nil {
		return f.exportErr
	}
	for i, e := range f.entries {
		if f.exportMidFail > 0 && i == f.exportMidFail {
			return errors.New("the database went away")
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return nil
}

var _ UserAdmin = (*fakeUA)(nil)

// ---- the rig ----

type uaFakeInviter struct{}

func (uaFakeInviter) Invite(context.Context, string, string) (string, error) { return uaUser1, nil }

// newUARig is the adminapi rig of adminapi_test.go with the fake store of this slice behind the handlers.
func newUARig(t *testing.T, f *fakeUA) *rig {
	t.Helper()
	m := authtest.NewHS256(t)
	adm := &fakeAdmins{}
	a, err := New(Deps{Verifier: m.Verifier(t), Resolver: fakeResolver{}, Admins: adm, Store: &admin.Store{}, UserAdmin: f, Inviter: uaFakeInviter{}, InviteRedirectURL: "https://app.example.test/welcome"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	return &rig{t: t, m: m, api: a, admins: adm, mux: mux}
}

func (r *rig) adminToken() string {
	return r.m.Mint(r.m.Good(adminLogin).With("aal", "aal2", "session_id", liveSession))
}

// uaSend sends a request as the administrator at aal2; a non-empty body is application/json.
func (r *rig) uaSend(method, path, body string) *httptest.ResponseRecorder {
	r.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+r.adminToken())
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

func uaObj(t *testing.T, rec *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("the answer is not a JSON object: %v: %s", err, rec.Body.String())
	}
	return m
}

func uaKeys(m map[string]any) []string {
	var k []string
	for key := range m {
		k = append(k, key)
	}
	sort.Strings(k)
	return k
}

// uaWantKeys fails unless the object has EXACTLY these members: the shape is the contract, an extra member is a change the web app was not told about.
func uaWantKeys(t *testing.T, what string, m map[string]any, want ...string) {
	t.Helper()
	sort.Strings(want)
	if got := uaKeys(m); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s has the members %v, want exactly %v", what, got, want)
	}
}

func uaSub(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("%q is not an object: %v", key, m[key])
	}
	return v
}

func uaList(t *testing.T, m map[string]any, key string) []any {
	t.Helper()
	v, ok := m[key].([]any)
	if !ok {
		t.Fatalf("%q is not a list: %v", key, m[key])
	}
	return v
}

func uaErr(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) map[string]any {
	t.Helper()
	if rec.Code != status || uaCodeOf(t, rec) != code {
		t.Fatalf("got %d %q, want %d %q: %s", rec.Code, uaCodeOf(t, rec), status, code, rec.Body.String())
	}
	var b struct {
		Error struct {
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	return b.Error.Details
}

func uaCodeOf(t *testing.T, rec *httptest.ResponseRecorder) string { return code(t, rec) }

// ---- shapes: field names are the contract ----

func TestUsers_TheShapesAreExactlyTheContractOfTheSpec(t *testing.T) {
	f := newFakeUA()
	f.next = "NEXT"
	r := newUARig(t, f)

	userKeys := []string{"id", "email", "is_active", "is_admin", "created_at", "balances", "m3", "active_jobs"}
	checkUser := func(u map[string]any) {
		t.Helper()
		uaWantKeys(t, "user", u, userKeys...)
		bal := uaSub(t, u, "balances")
		uaWantKeys(t, "balances", bal, "m1", "m2")
		uaWantKeys(t, "balances.m1", uaSub(t, bal, "m1"), "available", "reserved")
		uaWantKeys(t, "balances.m2", uaSub(t, bal, "m2"), "available", "reserved")
		uaWantKeys(t, "user.m3", uaSub(t, u, "m3"), "enabled", "until", "state")
		if u["created_at"] != "2026-11-28T10:00:00.123456Z" {
			t.Errorf("created_at = %v, want RFC 3339 in UTC", u["created_at"])
		}
	}

	m := uaObj(t, r.uaSend("GET", "/v1/admin/users", ""), 200)
	uaWantKeys(t, "the list", m, "users", "next_cursor")
	if m["next_cursor"] != "NEXT" {
		t.Errorf("next_cursor = %v", m["next_cursor"])
	}
	checkUser(uaList(t, m, "users")[0].(map[string]any))

	m = uaObj(t, r.uaSend("GET", "/v1/admin/users/"+uaUser1, ""), 200)
	uaWantKeys(t, "the detail", m, "user", "m3", "recent_jobs")
	checkUser(uaSub(t, m, "user"))
	uaWantKeys(t, "detail.m3", uaSub(t, m, "m3"), "enabled", "until", "wanted", "observed", "converged")
	if jobs := uaList(t, m, "recent_jobs"); len(jobs) != 0 { // a nil list from the store is [] on the wire, never null
		t.Errorf("recent_jobs = %v", jobs)
	}

	m = uaObj(t, r.uaSend("POST", "/v1/admin/users", `{"email":"ann@example.test","reason":"new customer"}`), 201)
	uaWantKeys(t, "the invite answer", m, "user")
	checkUser(uaSub(t, m, "user"))

	for _, p := range []string{"disable", "enable"} {
		m = uaObj(t, r.uaSend("POST", "/v1/admin/users/"+uaUser1+"/"+p, `{"reason":"support ticket"}`), 200)
		uaWantKeys(t, p+" answer", m, "user")
		checkUser(uaSub(t, m, "user"))
	}

	for _, p := range []string{"grant", "adjust"} {
		m = uaObj(t, r.uaSend("POST", "/v1/admin/users/"+uaUser1+"/credits/"+p, `{"module":"m1","amount":500,"reason":"welcome","idempotency_key":"k-1"}`), 200)
		uaWantKeys(t, p+" answer", m, "entry", "balance")
		uaWantKeys(t, p+" entry", uaSub(t, m, "entry"), "id", "module", "kind", "available_delta", "reserved_delta", "acting_admin", "reason", "created_at")
		uaWantKeys(t, "the acting admin", uaSub(t, uaSub(t, m, "entry"), "acting_admin"), "id", "display_name")
		uaWantKeys(t, p+" balance", uaSub(t, m, "balance"), "available", "reserved")
	}

	m = uaObj(t, r.uaSend("GET", "/v1/admin/users/"+uaUser1+"/ledger?module=m1", ""), 200)
	uaWantKeys(t, "the ledger", m, "entries", "next_cursor")
	uaWantKeys(t, "ledger entry", uaList(t, m, "entries")[0].(map[string]any), "id", "module", "kind", "available_delta", "reserved_delta", "acting_admin", "reason", "created_at")

	for _, p := range []string{"enable", "disable"} {
		body := `{"reason":"contract signed"}`
		if p == "enable" {
			body = `{"until":"2027-01-01T00:00:00Z","reason":"contract signed"}`
		}
		m = uaObj(t, r.uaSend("POST", "/v1/admin/users/"+uaUser1+"/m3/"+p, body), 200)
		uaWantKeys(t, "m3 "+p+" answer", m, "m3")
		uaWantKeys(t, "m3 "+p+" detail", uaSub(t, m, "m3"), "enabled", "until", "wanted", "observed", "converged")
	}

	m = uaObj(t, r.uaSend("GET", "/v1/admin/m3/sync?only=diverged", ""), 200)
	uaWantKeys(t, "the sync list", m, "users", "next_cursor")
	uaWantKeys(t, "sync row", uaList(t, m, "users")[0].(map[string]any), "id", "email", "enabled", "until", "wanted", "observed", "converged")

	m = uaObj(t, r.uaSend("GET", "/v1/admin/unit-costs", ""), 200)
	uaWantKeys(t, "the unit list", m, "units")
	units := uaList(t, m, "units")
	uaWantKeys(t, "unit", units[0].(map[string]any), "unit", "module", "description", "cost", "updated_at", "changed_by")
	if units[1].(map[string]any)["changed_by"] != nil { // a seeded unit has no editor: null, not an empty object
		t.Errorf("the seeded unit's changed_by = %v, want null", units[1].(map[string]any)["changed_by"])
	}

	m = uaObj(t, r.uaSend("PUT", "/v1/admin/unit-costs/m1_own", `{"cost":3,"reason":"price review"}`), 200)
	uaWantKeys(t, "the update answer", m, "unit")
	uaWantKeys(t, "updated unit", uaSub(t, m, "unit"), "unit", "module", "description", "cost", "updated_at", "changed_by")

	m = uaObj(t, r.uaSend("GET", "/v1/admin/unit-costs/m1_own/history", ""), 200)
	uaWantKeys(t, "the history", m, "history")
	h := uaList(t, m, "history")
	uaWantKeys(t, "history row", h[0].(map[string]any), "old_cost", "new_cost", "changed_by", "reason", "changed_at")
	if h[1].(map[string]any)["old_cost"] != nil || h[1].(map[string]any)["changed_by"] != nil {
		t.Errorf("the seed row has old_cost and changed_by null, got %v", h[1])
	}

	f.entries = []admin.AuditEntry{uaAudit(9, "welcome")}
	m = uaObj(t, r.uaSend("GET", "/v1/admin/audit", ""), 200)
	uaWantKeys(t, "the audit page", m, "entries", "next_cursor")
	e := uaList(t, m, "entries")[0].(map[string]any)
	uaWantKeys(t, "audit entry", e, "id", "admin", "entry_type", "action", "target_type", "target_id", "target_user", "reason", "details", "created_at")
	uaWantKeys(t, "audit admin", uaSub(t, e, "admin"), "id", "display_name")
	uaWantKeys(t, "audit target_user", uaSub(t, e, "target_user"), "id", "email")
	uaWantKeys(t, "audit details", uaSub(t, e, "details"), "credits_added", "module_id")

	// every answer is a JSON answer that is never cached
	for _, rec := range []*httptest.ResponseRecorder{r.uaSend("GET", "/v1/admin/users", ""), r.uaSend("GET", "/v1/admin/audit", "")} {
		if rec.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
			t.Errorf("headers: %v", rec.Header())
		}
	}
}

func TestUsers_AListThatIsEmptyIsAnEmptyListAndNeverNull(t *testing.T) {
	f := newFakeUA()
	f.entries = nil
	r := newUARig(t, f)
	m := uaObj(t, r.uaSend("GET", "/v1/admin/audit", ""), 200)
	if v, ok := m["entries"].([]any); !ok || len(v) != 0 {
		t.Fatalf("entries = %v, want []", m["entries"])
	}
	if m["next_cursor"] != "" {
		t.Errorf("next_cursor = %v, want the empty string at the end", m["next_cursor"])
	}
}

// ---- the path id, the body, the query ----

func TestUsers_APathIdThatIsNotAUUIDIs404AndNeverReachesTheStore_AUpperCaseOneIsTheSameUser(t *testing.T) {
	f := newFakeUA()
	r := newUARig(t, f)
	for _, p := range []string{"GET /v1/admin/users/not-a-uuid", "GET /v1/admin/users/" + uaUser1 + "0", "GET /v1/admin/users/..%2F..", "GET /v1/admin/users/00000000-0000-0000-0000-00000000000g",
		"POST /v1/admin/users/x/disable", "POST /v1/admin/users/x/credits/grant", "GET /v1/admin/users/x/ledger", "POST /v1/admin/users/x/m3/enable"} {
		method, path, _ := strings.Cut(p, " ")
		body := ""
		if method == "POST" {
			body = `{"reason":"abc","module":"m1","amount":1}`
		}
		uaErr(t, r.uaSend(method, path, body), 404, "not_found")
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("the store was called %d times for a path id that is no uuid: %v", n, f.seen())
	}
	// the control: the same routes with a real id reach the store, and an upper-case spelling is the same user (the store gets the lower-case one)
	uaObj(t, r.uaSend("GET", "/v1/admin/users/"+strings.ToUpper(uaUser1), ""), 200)
	if c := f.last(); c.Method != "GetUser" || c.Args[1] != uaUser1 {
		t.Fatalf("the store was asked %+v, want GetUser for the lower-case id", c)
	}
}

func TestUsers_ABodyThatIsNotOneKnownObjectIsRefusedBeforeTheStore(t *testing.T) {
	f := newFakeUA()
	r := newUARig(t, f)
	for name, c := range map[string]struct {
		method, path, body string
		status             int
		code               string
	}{
		"an unknown member":          {"POST", "/v1/admin/users/" + uaUser1 + "/disable", `{"reason":"abc","force":true}`, 400, "bad_request"},
		"not json":                   {"POST", "/v1/admin/users/" + uaUser1 + "/disable", `reason=abc`, 400, "bad_request"},
		"two objects":                {"POST", "/v1/admin/users/" + uaUser1 + "/disable", `{"reason":"abc"}{"reason":"abc"}`, 400, "bad_request"},
		"an array":                   {"POST", "/v1/admin/users/" + uaUser1 + "/disable", `["abc"]`, 400, "bad_request"},
		"a fractional amount":        {"POST", "/v1/admin/users/" + uaUser1 + "/credits/grant", `{"module":"m1","amount":1.5,"reason":"abc"}`, 400, "bad_request"},
		"an exponent amount":         {"POST", "/v1/admin/users/" + uaUser1 + "/credits/grant", `{"module":"m1","amount":1e3,"reason":"abc"}`, 400, "bad_request"},
		"a string amount":            {"POST", "/v1/admin/users/" + uaUser1 + "/credits/grant", `{"module":"m1","amount":"5","reason":"abc"}`, 400, "bad_request"},
		"a missing amount":           {"POST", "/v1/admin/users/" + uaUser1 + "/credits/grant", `{"module":"m1","reason":"abc"}`, 400, "validation_failed"},
		"a null amount":              {"POST", "/v1/admin/users/" + uaUser1 + "/credits/adjust", `{"module":"m1","amount":null,"reason":"abc"}`, 400, "validation_failed"},
		"a fractional cost":          {"PUT", "/v1/admin/unit-costs/m1_own", `{"cost":2.5,"reason":"abc"}`, 400, "bad_request"},
		"a missing cost":             {"PUT", "/v1/admin/unit-costs/m1_own", `{"reason":"abc"}`, 400, "validation_failed"},
		"an until that is no time":   {"POST", "/v1/admin/users/" + uaUser1 + "/m3/enable", `{"until":"next friday","reason":"abc"}`, 400, "validation_failed"},
		"an until of a date alone":   {"POST", "/v1/admin/users/" + uaUser1 + "/m3/enable", `{"until":"2027-01-01","reason":"abc"}`, 400, "validation_failed"},
		"a number for until":         {"POST", "/v1/admin/users/" + uaUser1 + "/m3/enable", `{"until":1798761600,"reason":"abc"}`, 400, "bad_request"},
		"an unknown only":            {"GET", "/v1/admin/m3/sync?only=all", ``, 400, "validation_failed"},
		"a limit of zero":            {"GET", "/v1/admin/users?limit=0", ``, 400, "validation_failed"},
		"a limit over 200":           {"GET", "/v1/admin/users?limit=201", ``, 400, "validation_failed"},
		"a limit that is no number":  {"GET", "/v1/admin/users/" + uaUser1 + "/ledger?limit=ten", ``, 400, "validation_failed"},
		"a from that is no time":     {"GET", "/v1/admin/audit?from=yesterday", ``, 400, "validation_failed"},
		"a to that is no time":       {"GET", "/v1/admin/audit.csv?to=2027-01-01", ``, 400, "validation_failed"},
		"the sync list's own limit":  {"GET", "/v1/admin/m3/sync?limit=-1", ``, 400, "validation_failed"},
		"the audit page's own limit": {"GET", "/v1/admin/audit?limit=0", ``, 400, "validation_failed"},
	} {
		rec := r.uaSend(c.method, c.path, c.body)
		if rec.Code != c.status || uaCodeOf(t, rec) != c.code {
			t.Errorf("%s: got %d %q, want %d %q (%s)", name, rec.Code, uaCodeOf(t, rec), c.status, c.code, rec.Body.String())
		}
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("the store was called %d times for requests the handlers refuse: %v", n, f.seen())
	}
	// a body that is not application/json
	req := httptest.NewRequest("POST", "/v1/admin/users/"+uaUser1+"/disable", strings.NewReader(`{"reason":"abc"}`))
	req.Header.Set("Authorization", "Bearer "+r.adminToken())
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	uaErr(t, rec, 415, "unsupported_media_type")
	// the controls: the good form of three of them reaches the store
	uaObj(t, r.uaSend("POST", "/v1/admin/users/"+uaUser1+"/credits/grant", `{"module":"m1","amount":1,"reason":"abc"}`), 200)
	uaObj(t, r.uaSend("PUT", "/v1/admin/unit-costs/m1_own", `{"cost":2,"reason":"abc"}`), 200)
	uaObj(t, r.uaSend("POST", "/v1/admin/users/"+uaUser1+"/m3/enable", `{"until":"2027-01-01T00:00:00Z","reason":"abc"}`), 200)
	if n := len(f.seen()); n != 3 {
		t.Fatalf("the controls made %d store calls, want 3", n)
	}
}

func TestUsers_TheReasonIsTheRawTextAndTheStoresRefusalIsTheAnswer(t *testing.T) {
	f := newFakeUA()
	r := newUARig(t, f)
	routes := []struct{ method, path, tmpl string }{
		{"POST", "/v1/admin/users", `{"email":"ann@example.test","reason":%s}`},
		{"POST", "/v1/admin/users/" + uaUser1 + "/disable", `{"reason":%s}`},
		{"POST", "/v1/admin/users/" + uaUser1 + "/enable", `{"reason":%s}`},
		{"POST", "/v1/admin/users/" + uaUser1 + "/credits/grant", `{"module":"m1","amount":5,"reason":%s}`},
		{"POST", "/v1/admin/users/" + uaUser1 + "/credits/adjust", `{"module":"m1","amount":5,"reason":%s}`},
		{"POST", "/v1/admin/users/" + uaUser1 + "/m3/enable", `{"reason":%s}`},
		{"POST", "/v1/admin/users/" + uaUser1 + "/m3/disable", `{"reason":%s}`},
		{"PUT", "/v1/admin/unit-costs/m1_own", `{"cost":2,"reason":%s}`},
	}
	for _, rt := range routes {
		for name, reason := range map[string]string{"too short": `"ab"`, "blank": `"      "`, "null": `null`, "a number": `7`} {
			body := fmt.Sprintf(rt.tmpl, reason)
			rec := r.uaSend(rt.method, rt.path, body)
			switch name {
			case "a number": // not a string: the body cannot be read
				uaErr(t, rec, 400, "bad_request")
			default:
				uaErr(t, rec, 400, "reason_required")
			}
		}
		// a body with no reason member at all is the same refusal
		body := strings.Replace(strings.Replace(rt.tmpl, `,"reason":%s`, "", 1), `{"reason":%s}`, `{}`, 1)
		uaErr(t, r.uaSend(rt.method, rt.path, body), 400, "reason_required")
		// the control: the good reason is passed on EXACTLY as written (the store trims and counts it; the handler does not touch it)
		const raw = "  support ticket 4411  "
		rec := r.uaSend(rt.method, rt.path, fmt.Sprintf(rt.tmpl, `"`+raw+`"`))
		if rec.Code != 200 && rec.Code != 201 {
			t.Fatalf("%s %s with a good reason = %d %s", rt.method, rt.path, rec.Code, rec.Body.String())
		}
		var got string
		switch c := f.last(); c.Method {
		case "InviteUser":
			got = c.Args[1].(admin.InviteReq).Reason
		case "GrantCredits", "AdjustCredits":
			got = c.Args[1].(admin.CreditReq).Reason
		case "SetUserActive":
			got = c.Args[3].(string)
		case "EnableM3":
			got = c.Args[3].(string)
		case "DisableM3":
			got = c.Args[2].(string)
		case "UpdateUnitCost":
			got = c.Args[3].(string)
		default:
			t.Fatalf("the last call was %+v", c)
		}
		if got != raw {
			t.Errorf("%s %s: the store was given the reason %q, want the raw text %q", rt.method, rt.path, got, raw)
		}
	}
}

// ---- paging ----

func TestUsers_PagingPassesTheCursorAndTheLimitToTheStoreAndTheNextCursorBack(t *testing.T) {
	f := newFakeUA()
	f.next = "c2"
	r := newUARig(t, f)
	for _, p := range []string{"/v1/admin/users", "/v1/admin/users/" + uaUser1 + "/ledger", "/v1/admin/m3/sync", "/v1/admin/audit"} {
		for _, c := range []struct {
			query string
			limit int
		}{{"", 50}, {"?limit=1", 1}, {"?limit=200", 200}} {
			uaObj(t, r.uaSend("GET", p+c.query, ""), 200)
			call := f.last()
			if got := call.Args[len(call.Args)-1]; got != c.limit {
				t.Errorf("%s%s: the limit given to the store was %v, want %d (default 50)", p, c.query, got, c.limit)
			}
		}
		sep := "?"
		m := uaObj(t, r.uaSend("GET", p+sep+"cursor=abc-DEF_1&limit=7", ""), 200)
		call := f.last()
		if call.Args[len(call.Args)-2] != "abc-DEF_1" || call.Args[len(call.Args)-1] != 7 {
			t.Errorf("%s: the store was asked %+v, want cursor abc-DEF_1 and limit 7", p, call)
		}
		if m["next_cursor"] != "c2" {
			t.Errorf("%s: next_cursor = %v, want the store's", p, m["next_cursor"])
		}
	}
	// the search term and the filters of the list and of the audit log reach the store
	uaObj(t, r.uaSend("GET", "/v1/admin/users?q=50%25_%5C", ""), 200)
	if c := f.last(); c.Args[1] != `50%_\` {
		t.Errorf("the search term was passed as %q, want it raw (the store escapes it)", c.Args[1])
	}
	uaObj(t, r.uaSend("GET", "/v1/admin/users/"+uaUser1+"/ledger?module=m2", ""), 200)
	if c := f.last(); c.Args[2] != "m2" {
		t.Errorf("the ledger module = %v", c.Args[2])
	}
	uaObj(t, r.uaSend("GET", "/v1/admin/audit?admin_id="+adminLogin+"&user_id="+uaUser1+"&action=credits.grant&entry_type=action&from=2026-11-01T00:00:00Z&to=2026-12-01T00:00:00%2B01:00", ""), 200)
	flt := f.last().Args[1].(admin.AuditFilter)
	if flt.AdminID != adminLogin || flt.UserID != uaUser1 || flt.Action != "credits.grant" || flt.EntryType != "action" || flt.From == nil || flt.To == nil || !flt.From.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) || !flt.To.Equal(time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC)) {
		t.Errorf("the filter reached the store as %+v", flt)
	}
}

func TestUsers_TheAdminIsTheAuthenticatedOneAndNeverAValueOfTheRequest(t *testing.T) {
	f := newFakeUA()
	r := newUARig(t, f)
	// a body or a query that names another admin changes nothing: the first argument of every call is the principal
	uaObj(t, r.uaSend("GET", "/v1/admin/users?admin_id="+plainLogin+"&adminId="+plainLogin, ""), 200)
	uaErr(t, r.uaSend("POST", "/v1/admin/users/"+uaUser1+"/disable", `{"reason":"abc","admin_id":"`+plainLogin+`"}`), 400, "bad_request")
	uaObj(t, r.uaSend("POST", "/v1/admin/users/"+uaUser1+"/disable", `{"reason":"abc"}`), 200)
	for _, c := range f.seen() {
		if c.Args[0] != adminLogin {
			t.Errorf("%s was called for admin %v, want the authenticated one", c.Method, c.Args[0])
		}
	}
	if len(f.seen()) != 2 {
		t.Fatalf("calls: %v", f.seen())
	}
}

// ---- the invitation ----

func TestUsers_TheInvitationGetsTheInviterAndTheRedirectAndAnswers201(t *testing.T) {
	f := newFakeUA()
	r := newUARig(t, f)
	uaObj(t, r.uaSend("POST", "/v1/admin/users", `{"email":"new@example.test","reason":"new customer"}`), 201)
	c := f.last()
	req := c.Args[1].(admin.InviteReq)
	if req.Email != "new@example.test" || req.RedirectURL != "https://app.example.test/welcome" || c.Args[2] != true {
		t.Fatalf("the store was asked %+v, want the address, the configured redirect and the inviter", c)
	}
	// a deployment with no inviter: the store is given none (and answers 503 invite_unavailable itself: its own tests prove it)
	a, err := New(Deps{Verifier: r.m.Verifier(t), Resolver: fakeResolver{}, Admins: &fakeAdmins{}, Store: &admin.Store{}, UserAdmin: f})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	rr := &rig{t: t, m: r.m, api: a, mux: mux}
	uaObj(t, rr.uaSend("POST", "/v1/admin/users", `{"email":"new@example.test","reason":"new customer"}`), 201)
	if c := f.last(); c.Args[2] != false {
		t.Fatalf("with no inviter configured the store was given one: %+v", c)
	}
}

// ---- the mapping of every refusal ----

func TestUsers_EveryRefusalOfTheStoresIsOneCodeAndNeverTheirText(t *testing.T) {
	const secret = "hunter2-ann@example.test-postgres://u:pw@db"
	cases := []struct {
		name    string
		err     error
		status  int
		code    string
		details map[string]any
	}{
		{"not an admin any more", admin.ErrNotAdmin, 403, "forbidden", nil},
		{"the reason", admin.ErrReasonRequired, 400, "reason_required", nil},
		{"a bad field", admin.Invalid("amount", "out_of_range"), 400, "validation_failed", map[string]any{"field": "amount", "why": "out_of_range"}},
		{"not found", admin.ErrNotFound, 404, "not_found", nil},
		{"a conflict", admin.ErrConflict, 409, "conflict", nil},
		{"already exists", admin.ErrAlreadyExists, 409, "already_exists", nil},
		{"invitations are off", admin.ErrInviteUnavailable, 503, "invite_unavailable", nil},
		{"the audit row", admin.ErrAuditUnavailable, 503, "audit_unavailable", nil},
		{"the invitation was sent and the row was not saved", &admin.InviteIncompleteError{AuthUserID: uaUser2, Cause: admin.ErrAuditUnavailable}, 503, "invite_unavailable", map[string]any{"reason": "login_created_account_not_saved"}},
		{"too few credits", fmt.Errorf("money.adjust: %w", money.ErrInsufficientCredits{Available: 3, Needed: 5, Shortfall: 2}), 409, "conflict", map[string]any{"reason": "insufficient_credits", "available": float64(3), "needed": float64(5), "shortfall": float64(2)}},
		{"a lock that timed out", fmt.Errorf("money.grant: %w", &money.LockTimeoutError{User: uaUser1, Module: "m1", Wait: time.Second}), 409, "conflict", map[string]any{"reason": "busy"}},
		{"a key used for another request", fmt.Errorf("money.grant: %w", money.ErrIdempotencyMismatch), 409, "conflict", map[string]any{"reason": "idempotency_key_reused"}},
		{"the money store's own conflict", fmt.Errorf("money.grant: %w", money.ErrConflict), 409, "conflict", nil},
		{"the money store's disabled admin", money.ErrAdminDisabled, 403, "forbidden", nil},
		{"the money store's unknown user", money.ErrUserNotFound, 404, "not_found", nil},
		{"a unit the money store does not price", fmt.Errorf("money.unit: %w", money.ErrUnknownUnit), 404, "not_found", nil},
		{"not a metered module", money.ErrNotMetered, 400, "validation_failed", map[string]any{"field": "module", "why": "not_metered"}},
		{"an anything else", errors.New("pq: " + secret), 500, "internal_error", nil},
	}
	for _, c := range cases {
		f := newFakeUA()
		f.errs["DisableM3"] = c.err
		r := newUARig(t, f)
		rec := r.uaSend("POST", "/v1/admin/users/"+uaUser1+"/m3/disable", `{"reason":"abc"}`)
		details := uaErr(t, rec, c.status, c.code)
		for k, v := range c.details {
			if details[k] != v {
				t.Errorf("%s: details[%q] = %v, want %v (all: %v)", c.name, k, details[k], v, details)
			}
		}
		body := rec.Body.String()
		for _, leak := range []string{"hunter2", "postgres://", "ann@example.test", uaUser2, "money.", "LockTimeout", "pq:"} {
			if strings.Contains(body, leak) {
				t.Errorf("%s: the answer carries %q: %s", c.name, leak, body)
			}
		}
	}
	// the control: the same route with no error is answered
	r := newUARig(t, newFakeUA())
	uaObj(t, r.uaSend("POST", "/v1/admin/users/"+uaUser1+"/m3/disable", `{"reason":"abc"}`), 200)
}

func TestUsers_AnInvitationThatWasSentButNotSavedIsLoggedWithTheLoginIdAndTheOperatorCanRepairIt(t *testing.T) {
	f := newFakeUA()
	f.errs["InviteUser"] = &admin.InviteIncompleteError{AuthUserID: uaUser2, Cause: admin.ErrAuditUnavailable}
	var logs strings.Builder
	m := authtest.NewHS256(t)
	a, err := New(Deps{Verifier: m.Verifier(t), Resolver: fakeResolver{}, Admins: &fakeAdmins{}, Store: &admin.Store{}, UserAdmin: f, Logger: uaSlogTo(&logs)})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	r := &rig{t: t, m: m, api: a, mux: mux}
	rec := r.uaSend("POST", "/v1/admin/users", `{"email":"orphan@example.test","reason":"new customer"}`)
	uaErr(t, rec, 503, "invite_unavailable")
	if !strings.Contains(logs.String(), uaUser2) || !strings.Contains(logs.String(), "orphaned") {
		t.Fatalf("the log does not name the login that was left without a platform user: %q", logs.String())
	}
	if strings.Contains(logs.String(), "orphan@example.test") || strings.Contains(rec.Body.String(), uaUser2) {
		t.Fatalf("the address reached the log, or the login id reached the client: %q / %s", logs.String(), rec.Body.String())
	}
}

// ---- the audit CSV ----

func TestAuditCSV_HasTheColumnsAttachmentHeaderAndNeutralisesFormulas(t *testing.T) {
	f := newFakeUA()
	f.entries = []admin.AuditEntry{uaAudit(9, "=HYPERLINK(\"http://evil.example\",\"x\")"), uaAudit(8, "@SUM(1+1), \"quoted\"\nsecond line"), uaAudit(7, "plain")}
	f.entries[2].TargetUser = nil
	r := newUARig(t, f)
	rec := r.uaSend("GET", "/v1/admin/audit.csv?action=credits.grant", "")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("Content-Type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "audit.csv") {
		t.Errorf("Content-Disposition = %q, want an attachment", cd)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	rows := uaParseCSV(t, rec.Body.String())
	wantHeader := []string{"id", "created_at", "admin", "entry_type", "action", "target_type", "target_id", "target_user", "reason", "details"}
	if !reflect.DeepEqual(rows[0], wantHeader) {
		t.Fatalf("the header is %v, want %v", rows[0], wantHeader)
	}
	if len(rows) != 4 {
		t.Fatalf("%d rows, want the header and 3", len(rows))
	}
	if rows[1][0] != "9" || rows[1][1] != "2026-11-28T10:00:00.123456Z" || rows[1][2] != "Ada" || rows[1][7] != "ann@example.test" {
		t.Errorf("row 1 = %v", rows[1])
	}
	// the reasons that start like a formula are text in a spreadsheet: one leading apostrophe (csvsafe), and the cell reads back exactly through csvsafe.Unescape's rule
	if !strings.HasPrefix(rows[1][8], "'=") || !strings.HasPrefix(rows[2][8], "'@") {
		t.Errorf("the reasons %q and %q were not neutralised", rows[1][8], rows[2][8])
	}
	if rows[3][8] != "plain" || rows[3][7] != "" { // a plain cell is untouched; a row about no user has an empty target_user
		t.Errorf("row 3 = %v", rows[3])
	}
	var d map[string]any
	if err := json.Unmarshal([]byte(rows[1][9]), &d); err != nil || d["module_id"] != "m1" {
		t.Errorf("the details column is not the JSON of the details: %q (%v)", rows[1][9], err)
	}
	if c := f.last(); c.Method != "ExportAudit" || c.Args[1].(admin.AuditFilter).Action != "credits.grant" {
		t.Errorf("the export was asked %+v", c)
	}
}

func TestAuditCSV_AnExportThatCannotBeRecordedStreamsNothing(t *testing.T) {
	for name, err := range map[string]error{"the audit row": admin.ErrAuditUnavailable, "a disabled admin": admin.ErrNotAdmin, "a bad filter": admin.Invalid("action", "invalid")} {
		f := newFakeUA()
		f.entries = []admin.AuditEntry{uaAudit(1, "r")}
		f.exportErr = err
		r := newUARig(t, f)
		rec := r.uaSend("GET", "/v1/admin/audit.csv", "")
		if rec.Code == 200 || rec.Header().Get("Content-Disposition") != "" || strings.Contains(rec.Body.String(), "id,created_at") {
			t.Errorf("%s: %d %q: nothing may be streamed when the export row cannot be written", name, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"code"`) {
			t.Errorf("%s: the answer is not the error envelope: %s", name, rec.Body.String())
		}
	}
	f := newFakeUA()
	f.exportErr = admin.ErrAuditUnavailable
	uaErr(t, newUARig(t, f).uaSend("GET", "/v1/admin/audit.csv", ""), 503, "audit_unavailable")
	// the control: with the row written the same request streams
	f = newFakeUA()
	f.entries = []admin.AuditEntry{uaAudit(1, "r")}
	if rec := newUARig(t, f).uaSend("GET", "/v1/admin/audit.csv", ""); rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "id,created_at") {
		t.Fatalf("control: %d %q", rec.Code, rec.Body.String())
	}
}

func TestAuditCSV_AnExportThatMatchesNothingIsTheHeaderAlone_AndOneThatBreaksMidwayEndsTheConnection(t *testing.T) {
	f := newFakeUA()
	rec := newUARig(t, f).uaSend("GET", "/v1/admin/audit.csv", "")
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "id,created_at,admin,entry_type,action,target_type,target_id,target_user,reason,details" {
		t.Fatalf("an empty export = %d %q, want the header alone", rec.Code, rec.Body.String())
	}
	// after the first byte an error cannot become an envelope: the handler aborts the connection so the file never looks complete
	f = newFakeUA()
	f.entries = []admin.AuditEntry{uaAudit(3, "a"), uaAudit(2, "b"), uaAudit(1, "c")}
	f.exportMidFail = 2
	r := newUARig(t, f)
	func() {
		defer func() {
			if v := recover(); v != http.ErrAbortHandler {
				t.Fatalf("a failed stream recovered %v, want http.ErrAbortHandler", v)
			}
		}()
		r.uaSend("GET", "/v1/admin/audit.csv", "")
		t.Fatal("a stream that broke after its first row ended normally")
	}()
}

// ---- there is no route that changes the audit log ----

func TestAuditLog_NoRouteOfTheAdminAPICanChangeIt(t *testing.T) {
	var audit []string
	for _, rt := range Routes() {
		if strings.Contains(rt, "audit") {
			audit = append(audit, rt)
		}
	}
	// the two reads of the platform's own log, and (Phase 8, A5) the one read of MODULE 1's own audit through its operator API: a GET, a different table in a different service
	want := []string{"GET /v1/admin/audit", "GET /v1/admin/audit.csv", "GET /v1/admin/modules/m1/audit"}
	sort.Strings(audit)
	if !reflect.DeepEqual(audit, want) {
		t.Fatalf("the routes that mention the audit log are %v, want exactly the three reads %v", audit, want)
	}
	// and no route of any group takes an audit row as its target: a path parameter named for it, or a method that writes
	for _, rt := range allRoutes() {
		if strings.Contains(strings.ToLower(rt.pattern), "audit") && rt.method != http.MethodGet {
			t.Errorf("%s %s writes where the audit log is", rt.method, rt.pattern)
		}
	}
	// driven: every way of writing to those paths is refused by the router, and the store is never called
	f := newFakeUA()
	r := newUARig(t, f)
	for _, p := range []string{"/v1/admin/audit", "/v1/admin/audit.csv", "/v1/admin/audit/1", "/v1/admin/audit/1/redact", "/v1/admin/audit.csv/1"} {
		for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			rec := r.uaSend(m, p, `{"reason":"erase it"}`)
			if rec.Code != 404 && rec.Code != 405 {
				t.Errorf("%s %s = %d, want 404 or 405", m, p, rec.Code)
			}
		}
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("the store was called %d times by requests that must write nothing: %v", n, f.seen())
	}
	// the control: the reads work
	f.entries = []admin.AuditEntry{uaAudit(1, "r")}
	uaObj(t, r.uaSend("GET", "/v1/admin/audit", ""), 200)
}

// ---- the sweep of this slice's routes ----

func TestUsersSlice_EveryRouteIsBehindTheAdminMiddlewareAndReachesTheStoreAsTheAdmin(t *testing.T) {
	f := newFakeUA()
	f.entries = []admin.AuditEntry{uaAudit(1, "r")}
	r := newUARig(t, f)
	mine := append(append([]route{}, usersRoutes...), auditRoutes...)
	if len(mine) != 16 {
		t.Fatalf("found %d routes of this slice, want 16 (the table of Docs/phase-7-spec.md: 14 of users, credits, module 3 and unit costs, 2 of the audit log)", len(mine))
	}
	for _, rt := range mine {
		path := strings.NewReplacer("{id}", uaUser1, "{unit}", "m1_own").Replace(rt.pattern)
		// no token and a plain user's token never reach the store
		before := len(f.seen())
		for _, tok := range []string{"", r.m.Mint(r.m.Good(plainLogin).With("aal", "aal2")), r.m.Mint(r.m.Good(adminLogin).With("aal", "aal1"))} {
			rec := r.do(rt.method, path, tok)
			if rec.Code != 401 && rec.Code != 403 {
				t.Errorf("%s %s with token %q... = %d", rt.method, rt.pattern, tok[:min(len(tok), 8)], rec.Code)
			}
		}
		if len(f.seen()) != before {
			t.Errorf("%s %s reached the store for a caller that is no administrator at the second factor", rt.method, rt.pattern)
		}
	}
	// the control, once per route: the administrator at aal2 reaches the store with their own id
	bodies := map[string]string{
		"POST /v1/admin/users":                     `{"email":"a@example.test","reason":"abc"}`,
		"POST /v1/admin/users/{id}/disable":        `{"reason":"abc"}`,
		"POST /v1/admin/users/{id}/enable":         `{"reason":"abc"}`,
		"POST /v1/admin/users/{id}/credits/grant":  `{"module":"m1","amount":1,"reason":"abc"}`,
		"POST /v1/admin/users/{id}/credits/adjust": `{"module":"m1","amount":1,"reason":"abc"}`,
		"POST /v1/admin/users/{id}/m3/enable":      `{"reason":"abc"}`,
		"POST /v1/admin/users/{id}/m3/disable":     `{"reason":"abc"}`,
		"PUT /v1/admin/unit-costs/{unit}":          `{"cost":2,"reason":"abc"}`,
	}
	for _, rt := range mine {
		path := strings.NewReplacer("{id}", uaUser1, "{unit}", "m1_own").Replace(rt.pattern)
		rec := r.uaSend(rt.method, path, bodies[rt.method+" "+rt.pattern])
		if rec.Code != 200 && rec.Code != 201 {
			t.Errorf("control: %s %s = %d %s", rt.method, rt.pattern, rec.Code, rec.Body.String())
		}
	}
	if n := len(f.seen()); n != len(mine) {
		t.Errorf("the controls made %d store calls, want %d (one per route)", n, len(mine))
	}
}

// uaParseCSV reads a CSV answer into rows (a parse error fails the test: the file must be well formed whatever the cells hold).
func uaParseCSV(t *testing.T, s string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(s)).ReadAll()
	if err != nil {
		t.Fatalf("the CSV does not parse: %v\n%s", err, s)
	}
	return rows
}

// uaSlogTo is a logger that writes its lines to w.
func uaSlogTo(w io.Writer) *slog.Logger { return slog.New(slog.NewTextHandler(w, nil)) }
