//go:build harness

package harness

import (
	"bytes"
	"encoding/csv"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/adminapi"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// The admin API of the slice over the whole stack in one process: the real handlers over the real admin store, as platform_app, behind the real authentication middleware (a token verified by the real verifier,
// the login resolved by the real resolver, the admin row read from the database, the assurance level of the token). The unit tests of internal/adminapi prove the HTTP behaviour against a fake store; what only
// a database can prove is proved here: that what the handlers decode is what the store takes and what the store returns is what the handlers send.

type aduHTTP struct {
	*aduEnv
	srv  *httptest.Server
	mint *authtest.Minter
	inv  *aduInviter
}

func newAduHTTP(t *testing.T) *aduHTTP {
	t.Helper()
	e := newAduEnv(t)
	mint := authtest.NewHS256(t)
	res, err := tenant.NewResolver(e.pool, "")
	if err != nil {
		t.Fatalf("tenant.NewResolver: %v", err)
	}
	inv := e.inviter()
	a, err := adminapi.New(adminapi.Deps{Verifier: mint.Verifier(t), Resolver: res, Admins: e.st, Store: e.st, Inviter: inv, InviteRedirectURL: "https://app.example.test/welcome"})
	if err != nil {
		t.Fatalf("adminapi.New: %v", err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(httpapi.Deps{Pinger: e.pool, ReadyTimeout: 5 * time.Second, Mount: a.Mount}))
	t.Cleanup(srv.Close)
	return &aduHTTP{aduEnv: e, srv: srv, mint: mint, inv: inv}
}

// call sends one request as the user at the assurance level ("" sends no token).
func (h *aduHTTP) call(user, aal, method, path, body string) japResp {
	h.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	q, err := http.NewRequest(method, h.srv.URL+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	if user != "" {
		q.Header.Set("Authorization", "Bearer "+h.mint.Mint(h.mint.Good(user).With("aal", aal, "session_id", adminTestSession)))
	}
	if body != "" {
		q.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(q)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatalf("%s %s: reading the answer: %v", method, path, err)
	}
	return japResp{resp.StatusCode, resp.Header, b}
}

// asAdmin is call as administrator A at the second factor.
func (h *aduHTTP) asAdmin(method, path, body string) japResp {
	h.t.Helper()
	return h.call(mnyAdminA, "aal2", method, path, body)
}

func aduList(t *testing.T, m map[string]any, key string) []any {
	t.Helper()
	v, ok := m[key].([]any)
	if !ok {
		t.Fatalf("%q is not a list: %v", key, m[key])
	}
	return v
}

func TestAdminUsersHTTP_TheWholeSliceOverTheWire(t *testing.T) {
	h := newAduHTTP(t)
	U := h.user("wire@x.example.test")

	// WHO MAY CALL: the middleware, then the store; a plain user, an administrator without the second factor and a disabled administrator get nothing
	h.call(mnyUserA, "aal2", "GET", "/v1/admin/users", "").refused(t, 403, "forbidden")
	h.call(mnyAdminA, "aal1", "GET", "/v1/admin/users", "").refused(t, 403, "mfa_required")
	h.call("", "", "GET", "/v1/admin/users", "").refused(t, 401, "unauthenticated")
	if list := h.asAdmin("GET", "/v1/admin/users?q=wire@x", "").obj(t, 200); len(aduList(t, list, "users")) != 1 || list["next_cursor"] != "" { // the control
		t.Fatalf("control: the list as the administrator = %v", list)
	}

	// credits: a grant over the wire, its replay, the ledger, the audit row
	mark := h.auditMark()
	g := h.asAdmin("POST", "/v1/admin/users/"+U+"/credits/grant", `{"module":"m1","amount":250,"reason":"http grant","idempotency_key":"http-1"}`).obj(t, 200)
	entry := g["entry"].(map[string]any)
	if g["balance"].(map[string]any)["available"] != float64(250) || entry["kind"] != "grant" || entry["available_delta"] != float64(250) || entry["acting_admin"].(map[string]any)["display_name"] != "Money Admin A" {
		t.Fatalf("the grant answered %v", g)
	}
	again := h.asAdmin("POST", "/v1/admin/users/"+U+"/credits/grant", `{"module":"m1","amount":250,"reason":"http grant","idempotency_key":"http-1"}`).obj(t, 200)
	if again["entry"].(map[string]any)["id"] != entry["id"] {
		t.Fatalf("a replay over the wire answered %v, want the first entry", again)
	}
	if rows := h.auditAfter(mark); len(rows) != 1 || rows[0].Action != "credits.grant" {
		t.Fatalf("a grant and its replay wrote the audit rows %+v, want one credits.grant", rows)
	}
	h.asAdmin("POST", "/v1/admin/users/"+U+"/credits/grant", `{"module":"m1","amount":251,"reason":"http grant","idempotency_key":"http-1"}`).refused(t, 409, "conflict")
	if d := h.asAdmin("POST", "/v1/admin/users/"+U+"/credits/adjust", `{"module":"m1","amount":300,"reason":"too much"}`).refused(t, 409, "conflict"); d["reason"] != "insufficient_credits" || d["available"] != float64(250) || d["needed"] != float64(300) || d["shortfall"] != float64(50) {
		t.Fatalf("an adjustment of more than the balance: details %v", d)
	}
	h.asAdmin("POST", "/v1/admin/users/"+U+"/credits/grant", `{"module":"m3","amount":1,"reason":"module three"}`).refused(t, 400, "validation_failed")
	h.asAdmin("POST", "/v1/admin/users/"+U+"/credits/grant", `{"module":"m1","amount":1.5,"reason":"a fraction"}`).refused(t, 400, "bad_request")
	h.asAdmin("POST", "/v1/admin/users/"+U+"/credits/grant", `{"module":"m1","amount":1,"reason":"x"}`).refused(t, 400, "reason_required")
	adj := h.asAdmin("POST", "/v1/admin/users/"+U+"/credits/adjust", `{"module":"m1","amount":50,"reason":"clawback over the wire"}`).obj(t, 200)
	if adj["balance"].(map[string]any)["available"] != float64(200) || adj["entry"].(map[string]any)["kind"] != "adjustment" {
		t.Fatalf("the adjustment answered %v", adj)
	}
	ledger := h.asAdmin("GET", "/v1/admin/users/"+U+"/ledger?module=m1&limit=1", "").obj(t, 200)
	if es := aduList(t, ledger, "entries"); len(es) != 1 || es[0].(map[string]any)["kind"] != "adjustment" || ledger["next_cursor"] == "" {
		t.Fatalf("the first ledger page is %v", ledger)
	}
	page2 := h.asAdmin("GET", "/v1/admin/users/"+U+"/ledger?module=m1&limit=1&cursor="+ledger["next_cursor"].(string), "").obj(t, 200)
	if es := aduList(t, page2, "entries"); len(es) != 1 || es[0].(map[string]any)["kind"] != "grant" || page2["next_cursor"] != "" {
		t.Fatalf("the second ledger page is %v", page2)
	}
	h.asAdmin("GET", "/v1/admin/users/"+U+"/ledger?cursor=garbage", "").refused(t, 400, "validation_failed")
	h.asAdmin("GET", "/v1/admin/users/not-a-uuid/ledger", "").refused(t, 404, "not_found")

	// users: detail, disable and enable, the invitation
	d := h.asAdmin("GET", "/v1/admin/users/"+U, "").obj(t, 200)
	if u := d["user"].(map[string]any); u["id"] != U || u["is_active"] != true || u["balances"].(map[string]any)["m1"].(map[string]any)["available"] != float64(200) {
		t.Fatalf("the detail is %v", d)
	}
	if v := h.asAdmin("POST", "/v1/admin/users/"+U+"/disable", `{"reason":"abuse report 4411"}`).obj(t, 200); v["user"].(map[string]any)["is_active"] != false {
		t.Fatalf("the disabling answered %v", v)
	}
	h.asAdmin("POST", "/v1/admin/users/"+U+"/disable", `{"reason":"abuse report 4411"}`).refused(t, 409, "conflict")
	h.asAdmin("POST", "/v1/admin/users/"+mnyAdminA+"/disable", `{"reason":"locking myself out"}`).refused(t, 409, "conflict")
	if v := h.asAdmin("POST", "/v1/admin/users/"+U+"/enable", `{"reason":"appeal granted"}`).obj(t, 200); v["user"].(map[string]any)["is_active"] != true {
		t.Fatalf("the enabling answered %v", v)
	}
	inv := h.asAdmin("POST", "/v1/admin/users", `{"email":"Invited.Over.Wire@Example.Test","reason":"new customer"}`).obj(t, 201)
	invited := inv["user"].(map[string]any)
	if invited["email"] != "invited.over.wire@example.test" || invited["id"] != h.inv.id || invited["is_active"] != true {
		t.Fatalf("the invitation answered %v", inv)
	}
	if c := h.inv.seen(); len(c) != 1 || c[0].Redirect != "https://app.example.test/welcome" || c[0].Email != "invited.over.wire@example.test" {
		t.Fatalf("the login service was asked %+v", c)
	}
	h.asAdmin("POST", "/v1/admin/users", `{"email":"invited.over.wire@example.test","reason":"new customer"}`).refused(t, 409, "already_exists")
	h.asAdmin("POST", "/v1/admin/users", `{"email":"not an address","reason":"new customer"}`).refused(t, 400, "validation_failed")

	// module 3: enable with an end date, the sync list, disable; a past date and a date too far are refused
	until := time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
	m3 := h.asAdmin("POST", "/v1/admin/users/"+U+"/m3/enable", `{"until":"`+until+`","reason":"contract signed"}`).obj(t, 200)["m3"].(map[string]any)
	if m3["enabled"] != true || m3["wanted"] != "active" || m3["observed"] != "unknown" || m3["converged"] != false || m3["until"] == nil {
		t.Fatalf("the module 3 enabling answered %v", m3)
	}
	for _, c := range []struct{ body, why string }{
		{`{"until":"2020-01-01T00:00:00Z","reason":"in the past"}`, "not_in_the_future"},
		{`{"until":"` + time.Now().Add(400*24*time.Hour).UTC().Format(time.RFC3339) + `","reason":"too far"}`, "too_far"},
	} {
		if d := h.asAdmin("POST", "/v1/admin/users/"+U+"/m3/enable", c.body).refused(t, 400, "validation_failed"); d["field"] != "until" || d["why"] != c.why {
			t.Errorf("a bad end date answered the details %v, want until / %s", d, c.why)
		}
	}
	sync := h.asAdmin("GET", "/v1/admin/m3/sync?only=diverged", "").obj(t, 200)
	if us := aduList(t, sync, "users"); len(us) != 1 || us[0].(map[string]any)["id"] != U || us[0].(map[string]any)["converged"] != false {
		t.Fatalf("the diverged list is %v", sync)
	}
	h.asAdmin("GET", "/v1/admin/m3/sync?only=bogus", "").refused(t, 400, "validation_failed")
	if m3 := h.asAdmin("POST", "/v1/admin/users/"+U+"/m3/disable", `{"reason":"contract ended"}`).obj(t, 200)["m3"].(map[string]any); m3["enabled"] != false || m3["wanted"] != "suspended" {
		t.Fatalf("the module 3 disabling answered %v", m3)
	}
	h.asAdmin("POST", "/v1/admin/users/"+U+"/m3/disable", `{"reason":"contract ended again"}`).refused(t, 409, "conflict")

	// unit costs: the vendor above one, an edit, the history
	if d := h.asAdmin("PUT", "/v1/admin/unit-costs/m1_vendor", `{"cost":1,"reason":"cheaper vendor"}`).refused(t, 400, "validation_failed"); d["field"] != "cost" {
		t.Fatalf("the vendor at 1 answered the details %v", d)
	}
	h.asAdmin("PUT", "/v1/admin/unit-costs/m9_nothing", `{"cost":3,"reason":"no such unit"}`).refused(t, 404, "not_found")
	if u := h.asAdmin("PUT", "/v1/admin/unit-costs/m1_own", `{"cost":3,"reason":"price review"}`).obj(t, 200)["unit"].(map[string]any); u["cost"] != float64(3) || u["changed_by"].(map[string]any)["display_name"] != "Money Admin A" {
		t.Fatalf("the edit answered %v", u)
	}
	hist := aduList(t, h.asAdmin("GET", "/v1/admin/unit-costs/m1_own/history", "").obj(t, 200), "history")
	if len(hist) != 2 || hist[0].(map[string]any)["new_cost"] != float64(3) || hist[1].(map[string]any)["old_cost"] != nil {
		t.Fatalf("the history is %v", hist)
	}
	if units := aduList(t, h.asAdmin("GET", "/v1/admin/unit-costs", "").obj(t, 200), "units"); len(units) != 5 {
		t.Fatalf("%d units", len(units))
	}

	// the audit log over the wire: the JSON page, then the CSV (which records itself)
	au := h.asAdmin("GET", "/v1/admin/audit?action=credits.grant&user_id="+U, "").obj(t, 200)
	es := aduList(t, au, "entries")
	if len(es) != 1 {
		t.Fatalf("the credits.grant rows of U are %v", au)
	}
	if x := es[0].(map[string]any); x["admin"].(map[string]any)["display_name"] != "Money Admin A" || x["target_user"].(map[string]any)["email"] != "wire@x.example.test" || x["reason"] != "http grant" || x["entry_type"] != "action" {
		t.Fatalf("the audit entry is %v", x)
	}
	h.asAdmin("GET", "/v1/admin/audit?from=yesterday", "").refused(t, 400, "validation_failed")
	exportsBefore := h.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'audit.export'")
	resp := h.asAdmin("GET", "/v1/admin/audit.csv?user_id="+U, "")
	if resp.Status != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/csv") || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("the CSV answered %d %v", resp.Status, resp.Header)
	}
	rows, err := csv.NewReader(bytes.NewReader(resp.Body)).ReadAll()
	if err != nil {
		t.Fatalf("the CSV does not parse: %v", err)
	}
	if strings.Join(rows[0], ",") != "id,created_at,admin,entry_type,action,target_type,target_id,target_user,reason,details" {
		t.Fatalf("the CSV header is %v", rows[0])
	}
	var sawGrant bool
	for _, r := range rows[1:] {
		if r[7] != "wire@x.example.test" {
			t.Errorf("a row of an export filtered to U is about %q", r[7])
		}
		if r[4] == "credits.grant" && r[8] == "http grant" && r[2] == "Money Admin A" {
			sawGrant = true
		}
	}
	if !sawGrant || len(rows) < 6 {
		t.Fatalf("the CSV (%d rows) does not hold the grant", len(rows))
	}
	if got := h.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'audit.export'"); got != exportsBefore+1 {
		t.Fatalf("%d export rows after one export (were %d)", got, exportsBefore)
	}
	if d := aduDetails(t, h.str("SELECT details::text FROM platform.admin_audit WHERE action = 'audit.export' ORDER BY id DESC LIMIT 1")); d["user_id"] != U {
		t.Errorf("the export row's details are %v, want the filter", d)
	}

	// no route writes the audit log
	before := h.world()
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		for _, p := range []string{"/v1/admin/audit", "/v1/admin/audit.csv", "/v1/admin/audit/1"} {
			if r := h.asAdmin(m, p, `{"reason":"erase it"}`); r.Status != 404 && r.Status != 405 {
				t.Errorf("%s %s = %d, want 404 or 405", m, p, r.Status)
			}
		}
	}
	if h.world() != before {
		t.Fatal("a request to the audit log's paths changed the world")
	}

	// an administrator disabled a moment ago is refused at once, whatever their token still says
	h.disableAdmin(mnyAdminB)
	h.call(mnyAdminB, "aal2", "GET", "/v1/admin/users", "").refused(t, 403, "forbidden")
	h.call(mnyAdminB, "aal2", "POST", "/v1/admin/users/"+U+"/credits/grant", `{"module":"m1","amount":1,"reason":"after disabling"}`).refused(t, 403, "forbidden")
}
