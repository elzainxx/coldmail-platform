//go:build harness

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/adminapi"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// Phase 8, chunk A3: EVERY admin call needs a LIVE session of the platform's own, checked in the store's transaction with the administrator check. This file holds that two ways, each over a real database:
//
//  1. the STORE: every exported method of Store and Acting (read from the source, so a method added later is in the table or the test fails) is refused with ErrNoSession, and writes NOTHING, for an
//     administrator whose session is not live in each of the five ways it can fail to be (none at all, revoked, expired, another administrator's, one the platform never saw), and works with a live one;
//  2. the ROUTES: every /v1/admin/* route the router registers (read from adminapi.Routes(), not from a list) is refused at the door for an aal1 token, an aal2 token with no session row, with a revoked
//     one, an expired one, another administrator's one, for a switched-off administrator and for a customer, and none of them writes an audit row or changes any state.
//
// Each has its paired control (the live session works) and the sweep says how much it did not check.

// aenBadSessions are the five ways a session can fail to be live, as the context of an ACTIVE administrator (mnyAdminA), made once.
type aenBadSession struct {
	name    string
	session string // "" is no session at all
}

const (
	aenSessRevoked = "5e55e550-0000-4000-8000-0000000000d1"
	aenSessExpired = "5e55e550-0000-4000-8000-0000000000d2"
	aenSessOther   = "5e55e550-0000-4000-8000-0000000000d3" // a live row, but for administrator B only
	aenSessUnknown = "5e55e550-0000-4000-8000-0000000000d4" // no row at all
)

// aenSeedBadSessions writes the rows the five cases need, as the superuser with the triggers off (a real row needs the enrolment flow, which these tests are not about).
func aenSeedBadSessions(t *testing.T, e *mnyEnv) []aenBadSession {
	t.Helper()
	e.exec(fmt.Sprintf(`BEGIN; SET LOCAL session_replication_role = replica;
		INSERT INTO platform.admin_sessions (session_id, admin_id, created_at, verified_at, expires_at, revoked_at) VALUES
		  ('%s'::uuid, '%s'::uuid, now() - interval '2 hours', now() - interval '2 hours', now() + interval '10 hours', now() - interval '1 hour'),
		  ('%s'::uuid, '%s'::uuid, now() - interval '3 hours', now() - interval '2 hours', now() - interval '1 hour', NULL),
		  ('%s'::uuid, '%s'::uuid, now() - interval '1 hour', now() - interval '1 hour', now() + interval '10 hours', NULL);
		COMMIT;`, aenSessRevoked, mnyAdminA, aenSessExpired, mnyAdminA, aenSessOther, mnyAdminB))
	// the control that the fixtures are what they say: the platform's own judgement of each, as the one statement the store asks
	for _, c := range []struct {
		admin, session string
		live           bool
	}{
		{mnyAdminA, adminTestSession, true}, {mnyAdminA, aenSessRevoked, false}, {mnyAdminA, aenSessExpired, false},
		{mnyAdminA, aenSessOther, false}, {mnyAdminB, aenSessOther, true}, {mnyAdminA, aenSessUnknown, false},
	} {
		var live bool
		if err := e.admin.QueryRow(testCtx(t), `SELECT EXISTS (SELECT 1 FROM platform.admin_sessions WHERE session_id = $1::uuid AND admin_id = $2::uuid AND revoked_at IS NULL AND expires_at > now())`, c.session, c.admin).Scan(&live); err != nil || live != c.live {
			t.Fatalf("fixture: session %s of %s is live = %v (%v), want %v", c.session, c.admin, live, err, c.live)
		}
	}
	return []aenBadSession{{"no session at all", ""}, {"a revoked session", aenSessRevoked}, {"an expired session", aenSessExpired}, {"another administrator's session", aenSessOther}, {"a session the platform never saw", aenSessUnknown}}
}

// aenCtxOf is the context of a call with the session ("" carries none, not even the harness's).
func aenCtxOf(t *testing.T, session string) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	if session == "" {
		return ctx
	}
	return admin.WithSession(ctx, session)
}

type aenInviter struct{ calls int }

func (f *aenInviter) Invite(context.Context, string, string) (string, error) {
	f.calls++
	return "", errors.New("the login service must not be asked")
}

// aenStoreMethods reads the exported methods of Store and Acting from the source of internal/admin.
func aenStoreMethods(t *testing.T) []string {
	t.Helper()
	dir := filepath.Join(requireEnv(t, envRepoRoot), "internal", "admin")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("cannot read %s (a test that cannot run must fail): %v", dir, err)
	}
	var out []string
	for _, ent := range entries {
		n := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, n), nil, 0)
		if err != nil {
			t.Fatalf("cannot parse %s: %v", n, err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 || !fn.Name.IsExported() {
				continue
			}
			if star, ok := fn.Recv.List[0].Type.(*ast.StarExpr); ok {
				if id, ok := star.X.(*ast.Ident); ok && (id.Name == "Store" || id.Name == "Acting") {
					out = append(out, id.Name+"."+fn.Name.Name)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// aenExempt are the methods that are not in the table of the sweep, each with where it IS proved: the guard itself, the three questions asked of the store by the middlewares and sweeps, and the accessors.
var aenExempt = map[string]string{
	"Store.Tx":                   "the guard: proved below, with a function that must not run",
	"Store.Authenticate":         "the middleware's question: proved below",
	"Store.ResolveImpersonation": "the user API's question: proved below",
	"Store.WriteAuditIn":         "writes in the transaction its caller opened with Tx: every method above reaches it only through Tx",
	"Store.CloseExpired":         "the periodic sweep acts for no administrator",
	"Store.Pool":                 "an accessor",
	"Store.Fail":                 "an accessor",
	"Store.Enrolment":            "an accessor: the enrolment half is proved in admin_enrol_store_test.go",
}

func TestAdminSession_EveryMethodOfTheStoreRefusesACallerWhoseSessionIsNotLiveAndWritesNothing(t *testing.T) {
	e := newAmoEnv(t)
	st, act := e.admins, e.acting
	inv := &aenInviter{}
	bad := aenSeedBadSessions(t, e.mnyEnv)
	const someJob = "99999999-9999-4999-8999-999999999999"
	moduleCalled, exported := 0, 0

	type method struct {
		name string
		call func(ctx context.Context, who string) error
	}
	methods := []method{
		{"Store.ListAdmins", func(ctx context.Context, who string) error { _, err := st.ListAdmins(ctx, who); return err }},
		{"Store.CreateAdmin", func(ctx context.Context, who string) error {
			_, err := st.CreateAdmin(ctx, who, admin.CreateAdminReq{UserID: mnyUserC, Reason: "the sweep makes an administrator"}, 30*time.Minute)
			return err
		}},
		{"Store.IssueEnrolmentCode", func(ctx context.Context, who string) error {
			_, err := st.IssueEnrolmentCode(ctx, who, mnyAdminB, "the sweep issues a code", 30*time.Minute)
			return err
		}},
		{"Store.DeactivateAdmin", func(ctx context.Context, who string) error {
			_, err := st.DeactivateAdmin(ctx, who, mnyAdminB, "the sweep switches an administrator off")
			return err
		}},
		{"Store.ListJobs", func(ctx context.Context, who string) error {
			_, _, err := st.ListJobs(ctx, who, admin.JobFilter{}, "", 10)
			return err
		}},
		{"Store.GetJob", func(ctx context.Context, who string) error { _, err := st.GetJob(ctx, who, someJob); return err }},
		{"Store.JobItems", func(ctx context.Context, who string) error {
			_, err := st.JobItems(ctx, who, someJob, "", 10)
			return err
		}},
		{"Store.JobContent", func(ctx context.Context, who string) error { _, err := st.JobContent(ctx, who, someJob); return err }},
		{"Store.JobMessage", func(ctx context.Context, who string) error { _, err := st.JobMessage(ctx, who, someJob, 1); return err }},
		{"Store.GrantCredits", func(ctx context.Context, who string) error {
			_, err := st.GrantCredits(ctx, who, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 5, Reason: "the sweep grants"})
			return err
		}},
		{"Store.AdjustCredits", func(ctx context.Context, who string) error {
			_, err := st.AdjustCredits(ctx, who, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 1, Reason: "the sweep adjusts"})
			return err
		}},
		{"Store.Ledger", func(ctx context.Context, who string) error {
			_, _, err := st.Ledger(ctx, who, mnyUserA, "", "", 10)
			return err
		}},
		{"Store.EnableM3", func(ctx context.Context, who string) error {
			_, err := st.EnableM3(ctx, who, mnyUserA, nil, "the sweep enables module 3")
			return err
		}},
		{"Store.DisableM3", func(ctx context.Context, who string) error {
			_, err := st.DisableM3(ctx, who, mnyUserA, "the sweep disables module 3")
			return err
		}},
		{"Store.M3Sync", func(ctx context.Context, who string) error {
			_, _, err := st.M3Sync(ctx, who, false, "", 10)
			return err
		}},
		{"Store.StartImpersonation", func(ctx context.Context, who string) error {
			_, err := st.StartImpersonation(ctx, who, mnyUserB, "the sweep starts a view as a user", 10*time.Minute)
			return err
		}},
		{"Store.EndImpersonation", func(ctx context.Context, who string) error { return st.EndImpersonation(ctx, who, someJob) }},
		{"Store.CurrentImpersonation", func(ctx context.Context, who string) error { _, err := st.CurrentImpersonation(ctx, who); return err }},
		{"Store.AuditImpersonatedView", func(ctx context.Context, who string) error {
			return st.AuditImpersonatedView(ctx, who, admin.ImpersonatedView{ImpersonationID: someJob, Route: "/v1/jobs/{id}", TargetType: "job", TargetID: someJob, TargetUserID: mnyUserA})
		}},
		{"Store.M1Nodes", func(ctx context.Context, who string) error { _, err := st.M1Nodes(ctx, who); return err }},
		{"Store.WriteRow", func(ctx context.Context, who string) error {
			return st.WriteRow(ctx, who, admin.Audit{Action: "sweep.probe", TargetType: "sweep", TargetID: "x", Reason: "the sweep writes a row"})
		}},
		{"Store.RunModuleCall", func(ctx context.Context, who string) error {
			_, err := st.RunModuleCall(ctx, who, admin.ModuleCall{Module: "m2", Action: admin.ModuleAccountAction("quarantine"), Subject: "acct-1", Reason: "the sweep calls a module"},
				func(context.Context) (admin.ModuleDone, error) { moduleCalled++; return admin.ModuleDone{}, nil })
			return err
		}},
		{"Store.Switches", func(ctx context.Context, who string) error {
			_, err := st.Switches(ctx, who)
			return err
		}},
		{"Store.SetSwitch", func(ctx context.Context, who string) error {
			_, err := st.SetSwitch(ctx, who, "kill_m1", true, "the sweep throws a switch")
			return err
		}},
		{"Store.WriteIntent", func(ctx context.Context, who string) error {
			_, err := st.WriteIntent(ctx, who, admin.Audit{Action: "sweep.probe", TargetType: "sweep", TargetID: "x", Reason: "the sweep writes a request row"}, "sweepnonce")
			return err
		}},
		{"Store.RunM1Call", func(ctx context.Context, who string) error {
			_, err := st.RunM1Call(ctx, who, admin.M1Call{Action: admin.M1Actions()[0], Subject: "node-1", Reason: "the sweep calls module 1"},
				func(context.Context, string) (admin.M1Done, error) { moduleCalled++; return admin.M1Done{}, nil })
			return err
		}},
		{"Store.StuckJobs", func(ctx context.Context, who string) error {
			_, _, err := st.StuckJobs(ctx, who, 30*time.Minute, "", 10)
			return err
		}},
		{"Store.UnitCosts", func(ctx context.Context, who string) error { _, err := st.UnitCosts(ctx, who); return err }},
		{"Store.UpdateUnitCost", func(ctx context.Context, who string) error {
			_, err := st.UpdateUnitCost(ctx, who, "m1_cache", e.int("SELECT cost FROM platform.unit_costs WHERE unit = 'm1_cache'")+1, "the sweep changes a price")
			return err
		}},
		{"Store.UnitCostHistory", func(ctx context.Context, who string) error {
			_, err := st.UnitCostHistory(ctx, who, "m1_cache")
			return err
		}},
		{"Store.ListUsers", func(ctx context.Context, who string) error {
			_, _, err := st.ListUsers(ctx, who, "", "", 10)
			return err
		}},
		{"Store.GetUser", func(ctx context.Context, who string) error { _, err := st.GetUser(ctx, who, mnyUserA); return err }},
		{"Store.InviteUser", func(ctx context.Context, who string) error {
			_, err := st.InviteUser(ctx, who, admin.InviteReq{Email: "sweep-invite@example.test", Reason: "the sweep invites"}, inv)
			return err
		}},
		{"Store.SetUserActive", func(ctx context.Context, who string) error {
			_, err := st.SetUserActive(ctx, who, mnyUserC, true, "the sweep switches a user on")
			return err
		}},
		{"Store.SearchAudit", func(ctx context.Context, who string) error {
			_, _, err := st.SearchAudit(ctx, who, admin.AuditFilter{}, "", 10)
			return err
		}},
		{"Store.ExportAudit", func(ctx context.Context, who string) error {
			return st.ExportAudit(ctx, who, admin.AuditFilter{}, func(admin.AuditEntry) error { exported++; return nil })
		}},
		{"Store.AuditBreakGlass", func(ctx context.Context, who string) error {
			return st.AuditBreakGlass(ctx, who, admin.BreakGlassAudit{AccountID: someJob, OwnerUserID: mnyUserA, Reason: "the sweep audits a reveal", Outcome: admin.BreakGlassRequested})
		}},
		{"Store.AuditAlertTest", func(ctx context.Context, who string) error {
			return st.AuditAlertTest(ctx, who, "the sweep audits a test alert", "test:00000000000000000000000000000000", "log_only")
		}},
		{"Acting.Cancel", func(ctx context.Context, who string) error {
			_, err := act.Cancel(ctx, who, someJob, "the sweep cancels a job")
			return err
		}},
		{"Acting.Pause", func(ctx context.Context, who string) error {
			_, err := act.Pause(ctx, who, someJob, "the sweep pauses a job")
			return err
		}},
		{"Acting.Resume", func(ctx context.Context, who string) error {
			_, err := act.Resume(ctx, who, someJob, "the sweep resumes a job")
			return err
		}},
	}

	// THE TABLE IS COMPLETE: every exported method of Store and Acting that is not exempt has a row, and every row is a method of the source
	var inTable []string
	for _, m := range methods {
		inTable = append(inTable, m.name)
	}
	sort.Strings(inTable)
	var inSource []string
	for _, m := range aenStoreMethods(t) {
		if _, ex := aenExempt[m]; !ex {
			inSource = append(inSource, m)
		}
	}
	if len(inSource) < 30 {
		t.Fatalf("found %d exported methods in internal/admin: the instrument matched too little", len(inSource))
	}
	if strings.Join(inSource, ",") != strings.Join(inTable, ",") {
		t.Fatalf("the sweep table and the source of internal/admin disagree:\n  source %v\n  table  %v\nevery exported method of Store and Acting needs a row (or a reasoned entry in aenExempt)", inSource, inTable)
	}

	// THE REFUSALS: for each way a session can fail, every method answers ErrNoSession and nothing is written
	before := e.writes() + "/" + aenWorld(e.mnyEnv)
	for _, b := range bad {
		for _, m := range methods {
			ctx := aenCtxOf(t, b.session)
			if err := m.call(ctx, mnyAdminA); !errors.Is(err, admin.ErrNoSession) {
				t.Errorf("%s with %s: err = %v, want ErrNoSession", m.name, b.name, err)
			}
		}
	}
	if after := e.writes() + "/" + aenWorld(e.mnyEnv); after != before {
		t.Fatalf("a refused call wrote something: %s -> %s", before, after)
	}
	if moduleCalled != 0 || exported != 0 || inv.calls != 0 {
		t.Fatalf("a refused call went on: a module was called %d times, %d audit rows were exported, the login service was asked %d times", moduleCalled, exported, inv.calls)
	}
	// the order of refusals: an administrator who is not one is ErrNotAdmin whatever the session says
	for _, m := range methods {
		if err := m.call(aenCtxOf(t, adminTestSession), mnyUserA); !errors.Is(err, admin.ErrNotAdmin) {
			t.Errorf("%s as a customer with a live session of the harness: err = %v, want ErrNotAdmin", m.name, err)
		}
	}

	// THE EXEMPT ONES that decide about a session themselves
	for _, b := range bad {
		if _, err := st.Authenticate(aenCtxOf(t, b.session), mnyAdminA); !errors.Is(err, admin.ErrNoSession) {
			t.Errorf("Authenticate with %s = %v, want ErrNoSession", b.name, err)
		}
		ran := false
		if err := st.Tx(aenCtxOf(t, b.session), mnyAdminA, func(pgx.Tx, admin.Admin) error { ran = true; return nil }); !errors.Is(err, admin.ErrNoSession) || ran {
			t.Errorf("Tx with %s = %v (the function ran: %v), want ErrNoSession and no run", b.name, err, ran)
		}
	}
	// ResolveImpersonation (the user API's question): a window of A, then the same question with each session
	im, err := st.StartImpersonation(testCtx(t), mnyAdminA, mnyUserB, "the sweep opens a window to ask about", 10*time.Minute)
	if err != nil {
		t.Fatalf("StartImpersonation (the control): %v", err)
	}
	for _, b := range bad {
		if _, ok, err := st.ResolveImpersonation(aenCtxOf(t, b.session), mnyAdminA, im.ID); err != nil || ok {
			t.Errorf("ResolveImpersonation with %s = ok %v, %v; want a refusal", b.name, ok, err)
		}
	}
	if target, ok, err := st.ResolveImpersonation(testCtx(t), mnyAdminA, im.ID); err != nil || !ok || target != mnyUserB {
		t.Errorf("control: ResolveImpersonation with the live session = %q, %v, %v; want %s", target, ok, err, mnyUserB)
	}
	if _, err := st.Authenticate(testCtx(t), mnyAdminA); err != nil {
		t.Errorf("control: Authenticate with the live session = %v", err)
	}

	// THE CONTROL: with the live session no method is refused for the session or the administrator (some answer for other reasons: an unknown job, a module that is not installed)
	for _, m := range methods {
		if err := m.call(testCtx(t), mnyAdminA); errors.Is(err, admin.ErrNoSession) || errors.Is(err, admin.ErrNotAdmin) {
			t.Errorf("control: %s with the live session = %v", m.name, err)
		}
	}
	// and it says how much it did not check
	t.Logf("NOT CHECKED: %d methods are in the table and the exempt ones are %d (%v); the arguments are valid but trivial, so a method whose session check came after a failing validation would show here only if the validation passes; the SQL of each method is proved by its own tests", len(methods), len(aenExempt), aenKeys(aenExempt))
}

func aenKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- the routes ------------------------------------------------------------------------------------------------------------------------------------------------------------------------

type aenAPI struct {
	*amoEnv
	srv  *httptest.Server
	mint *authtest.Minter
}

func newAenAPI(t *testing.T) *aenAPI {
	t.Helper()
	e := newAmoEnv(t)
	mint := authtest.NewHS256(t)
	res, err := tenant.NewResolver(e.pool, "")
	if err != nil {
		t.Fatalf("tenant.NewResolver: %v", err)
	}
	a, err := adminapi.New(adminapi.Deps{Verifier: mint.Verifier(t), Resolver: res, Admins: e.admins, Store: e.admins, JobMover: e.jobs})
	if err != nil {
		t.Fatalf("adminapi.New: %v", err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(httpapi.Deps{Pinger: e.pool, ReadyTimeout: 5 * time.Second, Mount: a.Mount}))
	t.Cleanup(srv.Close)
	return &aenAPI{amoEnv: e, srv: srv, mint: mint}
}

// call sends one request with a token ("" sends none) and returns the status and the error code of the envelope ("" when the body is no envelope).
func (a *aenAPI) call(token, method, path string) (int, string) {
	a.t.Helper()
	q, err := http.NewRequest(method, a.srv.URL+path, nil)
	if err != nil {
		a.t.Fatal(err)
	}
	if token != "" {
		q.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(q)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		a.t.Fatalf("%s %s: reading the answer: %v", method, path, err)
	}
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &env)
	return resp.StatusCode, env.Error.Code
}

func aenConcrete(p string) string {
	for {
		i := strings.IndexByte(p, '{')
		if i < 0 {
			return p
		}
		j := strings.IndexByte(p[i:], '}')
		p = p[:i] + "x" + p[i+j+1:]
	}
}

func TestAdminSession_NoAdminRouteOpensForATokenThePlatformDoesNotHonourAndNothingIsWritten(t *testing.T) {
	a := newAenAPI(t)
	bad := aenSeedBadSessions(t, a.mnyEnv)
	// a switched-off administrator with the harness's live session, and a customer
	gone := a.admin2("gone")
	a.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", gone)

	tok := func(sub, aal, session string) string {
		c := a.mint.Good(sub).With("aal", aal)
		if session != "" {
			c = c.With("session_id", session)
		}
		return a.mint.Mint(c)
	}
	type caze struct {
		name, token string
		status      int
		code        string
	}
	cases := []caze{
		{"an administrator at aal1 with a live session", tok(mnyAdminA, "aal1", adminTestSession), 403, "mfa_required"},
		{"a token with no aal claim", a.mint.Mint(a.mint.Good(mnyAdminA).With("session_id", adminTestSession)), 403, "mfa_required"},
		{"a switched-off administrator at aal2 with a live session", tok(gone, "aal2", adminTestSession), 403, "forbidden"},
		{"a customer at aal2", tok(mnyUserA, "aal2", adminTestSession), 403, "forbidden"},
		{"a forged token", a.mint.Forged(a.mint.Good(mnyAdminA).With("aal", "aal2", "session_id", adminTestSession)), 401, "unauthenticated"},
	}
	for _, b := range bad {
		cases = append(cases, caze{"an administrator at aal2 with " + b.name, tok(mnyAdminA, "aal2", b.session), 403, "mfa_required"})
	}

	routes := adminapi.Routes()
	if len(routes) < 45 {
		t.Fatalf("the router registers %d routes: the instrument matched too little", len(routes))
	}
	before := a.writes() + "/" + aenWorld(a.mnyEnv)
	for _, r := range routes {
		method, pattern, _ := strings.Cut(r, " ")
		path := aenConcrete(pattern)
		for _, c := range cases {
			if status, code := a.call(c.token, method, path); status != c.status || code != c.code {
				t.Errorf("%s as %s: %d %q, want %d %q", r, c.name, status, code, c.status, c.code)
			}
		}
	}
	if after := a.writes() + "/" + aenWorld(a.mnyEnv); after != before {
		t.Fatalf("a refused request wrote something (an audit row, a state): %s -> %s", before, after)
	}
	if n := a.auditCount(); n != a.int("SELECT count(*) FROM platform.admin_audit") {
		t.Fatalf("inconsistent audit count %d", n)
	}

	// THE CONTROL: the administrator's own live aal2 token is let through by the door on every route (a handler may answer 400, 404, 415 or 503 for other reasons: never the door's three refusals)
	live := tok(mnyAdminA, "aal2", adminTestSession)
	doors := map[string]bool{"unauthenticated": true, "forbidden": true, "mfa_required": true}
	for _, r := range routes {
		method, pattern, _ := strings.Cut(r, " ")
		if status, code := a.call(live, method, aenConcrete(pattern)); doors[code] {
			t.Errorf("control: %s as the administrator with a live session: %d %q: the door refused it", r, status, code)
		}
	}
	t.Logf("NOT CHECKED: %d routes x %d refusals were driven with no body and a path of `x` for every placeholder, so the handlers were never reached by a refused request; what a handler does with a live session is each slice's own test", len(routes), len(cases))
}

// admin2 seeds one more administrator the harness's session counts for (a user, an admin row and the session row) and returns the id.
func (e *amoEnv) admin2(label string) string {
	e.t.Helper()
	id := e.str("SELECT gen_random_uuid()::text")
	mail := "aen-" + label + "-" + id + "@example.test"
	e.exec("INSERT INTO auth.users (id, email) VALUES ($1, $2)", id, mail)
	e.exec("INSERT INTO public.users (id, auth_user_id, email) VALUES ($1, $1, $2)", id, mail)
	e.exec("INSERT INTO platform.admins (id, display_name) VALUES ($1, $2)", id, "Sweep "+label)
	e.exec(adminSessionSQL(id))
	return id
}

// TestAdminSession_AnAdministratorTokenUsedAfterSignOutIsRefusedAtOnce: exit criterion 3 as the platform does it. The administrator's token works; the sign-out revokes the row (the application's own call,
// Enrolment.RevokeSession); the same token is refused on the next request, on a read and on a write, with no waiting for the token to expire. The control is the same token a moment before; a second
// administrator's token in the same moment is unaffected, and so is the first administrator's OTHER session.
func TestAdminSession_AnAdministratorTokenUsedAfterSignOutIsRefusedAtOnce(t *testing.T) {
	a := newAenAPI(t)
	a.exec(adminSessionSQLFor(aenSessA, "6 days", mnyAdminA)) // administrator A signed in twice: the harness's session and another
	a.exec(adminSessionSQLFor(aenSessB, "6 days", mnyAdminB)) // and administrator B has a session of their own
	tok := func(sub, session string) string {
		return a.mint.Mint(a.mint.Good(sub).With("aal", "aal2", "session_id", session))
	}
	for name, tk := range map[string]string{"A's session": tok(mnyAdminA, adminTestSession), "A's other session": tok(mnyAdminA, aenSessA), "B's session": tok(mnyAdminB, aenSessB)} {
		if status, code := a.call(tk, "GET", "/v1/admin/me"); status != 200 {
			t.Fatalf("control: %s before the sign-out = %d %q", name, status, code)
		}
	}
	// the sign-out of the harness's session, as the session service does it (the harness gives its administrators one id, so the revocation reaches A's and B's rows of THAT id; in production an id is one administrator's)
	if n, err := a.admins.Enrolment().RevokeSession(testCtx(t), adminTestSession); err != nil || n < 1 {
		t.Fatalf("RevokeSession = %d, %v; want at least the row of administrator A", n, err)
	}
	for _, c := range []struct{ method, path string }{{"GET", "/v1/admin/me"}, {"GET", "/v1/admin/users"}, {"GET", "/v1/admin/audit"}, {"POST", "/v1/admin/users/x/disable"}, {"POST", "/v1/admin/admins"}} {
		if status, code := a.call(tok(mnyAdminA, adminTestSession), c.method, c.path); status != 403 || code != "mfa_required" {
			t.Errorf("%s %s with the signed-out token = %d %q, want 403 mfa_required at once", c.method, c.path, status, code)
		}
	}
	// the other sessions are untouched: the same administrator's other sign-in, and another administrator's
	for name, tk := range map[string]string{"A's other session": tok(mnyAdminA, aenSessA), "B's own session": tok(mnyAdminB, aenSessB)} {
		if status, code := a.call(tk, "GET", "/v1/admin/me"); status != 200 {
			t.Errorf("%s after the sign-out of the first = %d %q, want it unaffected", name, status, code)
		}
	}
	// a revoked row stays revoked: asking again changes nothing, and a second sign-out is a no-op
	if n, err := a.admins.Enrolment().RevokeSession(testCtx(t), adminTestSession); err != nil || n != 0 {
		t.Errorf("a second RevokeSession = %d, %v; want 0 rows", n, err)
	}
}
