//go:build harness

package harness

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/coldmail-platform/platform/internal/admin"
)

// THE SWEEP OF THE SLICE: every exported method of the admin store that this slice adds is refused, with ErrNotAdmin and with the world untouched, for an administrator that was disabled, for a plain user, for an
// id nobody has and for the system user; and the same call is answered for an active administrator (the control, which is also what proves each call is a call that WORKS). A table lists every method, a test
// reads the SOURCE of the slice and fails when an exported method is missing from the table, so a method added later cannot escape the sweep.

// aduMethod is one store method with a call that succeeds for an active administrator in the state the control walks the world through.
type aduMethod struct {
	name string
	call func(ctx context.Context, who string) error
}

// aduSliceFiles are the source files of the slice (internal/admin), relative to the repository root.
var aduSliceFiles = []string{"users.go", "credits.go", "entitlements.go", "unitcosts.go", "auditlog.go"}

// aduSourceMethods are the exported methods of *Store that the slice's source files declare.
func aduSourceMethods(t *testing.T) []string {
	t.Helper()
	root := requireEnv(t, envRepoRoot)
	var out []string
	for _, f := range aduSliceFiles {
		path := filepath.Join(root, "internal", "admin", f)
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatalf("cannot parse %s (a test that cannot run must fail): %v", path, err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 || !fn.Name.IsExported() {
				continue
			}
			if star, ok := fn.Recv.List[0].Type.(*ast.StarExpr); ok {
				if id, ok := star.X.(*ast.Ident); ok && id.Name == "Store" {
					out = append(out, fn.Name.Name)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// aduMissing is what the table lacks of the source, and what the table names that the source does not declare.
func aduMissing(table, source []string) (missing, extra []string) {
	in := func(list []string, s string) bool {
		for _, x := range list {
			if x == s {
				return true
			}
		}
		return false
	}
	for _, s := range source {
		if !in(table, s) {
			missing = append(missing, s)
		}
	}
	for _, s := range table {
		if !in(source, s) {
			extra = append(extra, s)
		}
	}
	return missing, extra
}

func TestAdminSweep_EveryMethodOfTheSliceRefusesACallerThatIsNoActiveAdministratorAndEveryMethodIsInTheTable(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	U := e.user("sweep@x.example.test")
	inv := e.inviter()
	invites := 0
	exported := 0

	methods := []aduMethod{
		{"ListUsers", func(ctx context.Context, who string) error {
			_, _, err := e.st.ListUsers(ctx, who, "", "", 10)
			return err
		}},
		{"GetUser", func(ctx context.Context, who string) error { _, err := e.st.GetUser(ctx, who, U); return err }},
		{"InviteUser", func(ctx context.Context, who string) error {
			invites++
			_, err := e.st.InviteUser(ctx, who, admin.InviteReq{Email: fmt.Sprintf("sweep-invite-%d@example.test", invites), Reason: "sweep invitation"}, inv)
			return err
		}},
		{"SetUserActive", func(ctx context.Context, who string) error {
			_, err := e.st.SetUserActive(ctx, who, U, false, "sweep disable")
			return err
		}},
		{"SetUserActive", func(ctx context.Context, who string) error {
			_, err := e.st.SetUserActive(ctx, who, U, true, "sweep enable")
			return err
		}},
		{"GrantCredits", func(ctx context.Context, who string) error {
			_, err := e.st.GrantCredits(ctx, who, admin.CreditReq{UserID: U, Module: "m1", Amount: 10, Reason: "sweep grant"})
			return err
		}},
		{"AdjustCredits", func(ctx context.Context, who string) error {
			_, err := e.st.AdjustCredits(ctx, who, admin.CreditReq{UserID: U, Module: "m1", Amount: 5, Reason: "sweep adjustment"})
			return err
		}},
		{"Ledger", func(ctx context.Context, who string) error {
			_, _, err := e.st.Ledger(ctx, who, U, "", "", 10)
			return err
		}},
		{"EnableM3", func(ctx context.Context, who string) error {
			_, err := e.st.EnableM3(ctx, who, U, nil, "sweep enable m3")
			return err
		}},
		{"DisableM3", func(ctx context.Context, who string) error {
			_, err := e.st.DisableM3(ctx, who, U, "sweep disable m3")
			return err
		}},
		{"M3Sync", func(ctx context.Context, who string) error {
			_, _, err := e.st.M3Sync(ctx, who, false, "", 10)
			return err
		}},
		{"UnitCosts", func(ctx context.Context, who string) error { _, err := e.st.UnitCosts(ctx, who); return err }},
		{"UpdateUnitCost", func(ctx context.Context, who string) error {
			_, err := e.st.UpdateUnitCost(ctx, who, "m1_cache", e.cost("m1_cache")+1, "sweep price")
			return err
		}},
		{"UnitCostHistory", func(ctx context.Context, who string) error {
			_, err := e.st.UnitCostHistory(ctx, who, "m1_cache")
			return err
		}},
		{"SearchAudit", func(ctx context.Context, who string) error {
			_, _, err := e.st.SearchAudit(ctx, who, admin.AuditFilter{}, "", 10)
			return err
		}},
		{"ExportAudit", func(ctx context.Context, who string) error {
			return e.st.ExportAudit(ctx, who, admin.AuditFilter{}, func(admin.AuditEntry) error { exported++; return nil })
		}},
	}

	// THE TABLE IS COMPLETE: it names every exported method of the slice's source and nothing else, and every name is a real method of the store
	var names []string
	for _, m := range methods {
		names = append(names, m.name)
	}
	names = aduDedupe(names)
	sort.Strings(names)
	source := aduSourceMethods(t)
	if len(source) < 14 {
		t.Fatalf("found %d exported methods in the slice's source (%v): the instrument matched too little", len(source), source)
	}
	if missing, extra := aduMissing(names, source); len(missing) != 0 || len(extra) != 0 {
		t.Fatalf("the sweep table and the source of the slice disagree: methods of the source that the table lacks %v, names in the table that the source does not declare %v: add the method to the table (and to the sweep of who may call it)", missing, extra)
	}
	// the control of that check: a table missing one method is reported
	if missing, _ := aduMissing(names[1:], source); len(missing) != 1 || missing[0] != names[0] {
		t.Fatalf("control: a table without %s was reported as missing %v", names[0], missing)
	}
	st := reflect.TypeOf(e.st)
	for _, n := range names {
		if _, ok := st.MethodByName(n); !ok {
			t.Errorf("the table names %s, which is no method of *admin.Store", n)
		}
	}

	// THE CONTROL: for an active administrator every call is answered (the order of the table walks the state so that each is a call that works)
	for _, m := range methods {
		if err := m.call(ctx, mnyAdminA); err != nil {
			t.Fatalf("control: %s for an active administrator = %v", m.name, err)
		}
	}
	if invites != 1 || len(inv.seen()) != 1 || exported < 1 {
		t.Fatalf("control: the invitation was asked %d times and the export streamed %d rows", len(inv.seen()), exported)
	}

	// THE REFUSALS
	gone := e.newAdmin("Gone Admin")
	e.disableAdmin(gone)
	for who, id := range map[string]string{
		"a disabled administrator": gone,
		"a plain user":             mnyUserB,
		"an id nobody has":         mnyNobody,
		"the system user":          "00000000-0000-0000-0000-000000000000",
	} {
		before, calls, rows := e.world(), len(inv.seen()), exported
		for _, m := range methods {
			err := m.call(ctx, id)
			if !errors.Is(err, admin.ErrNotAdmin) {
				t.Errorf("%s as %s: err = %v, want ErrNotAdmin", m.name, who, err)
			}
		}
		if after := e.world(); after != before {
			t.Errorf("as %s the sweep changed the world: %s -> %s", who, before, after)
		}
		if len(inv.seen()) != calls {
			t.Errorf("as %s the login service was asked to invite", who)
		}
		if exported != rows {
			t.Errorf("as %s the export streamed %d rows", who, exported-rows)
		}
	}

	// THE SESSION (Phase 8, A3): an ACTIVE administrator whose session is not live (none, revoked, expired, another administrator's, one the platform never saw) is refused by every method of the slice with
	// ErrNoSession, and nothing is written, asked of the login service or streamed. (admin_session_sweep_test.go does the same for every method of the store.)
	for _, b := range aenSeedBadSessions(t, e.mnyEnv) {
		before, calls, rows := e.world(), len(inv.seen()), exported
		for _, m := range methods {
			if err := m.call(aenCtxOf(t, b.session), mnyAdminA); !errors.Is(err, admin.ErrNoSession) {
				t.Errorf("%s with %s: err = %v, want ErrNoSession", m.name, b.name, err)
			}
		}
		if after := e.world(); after != before {
			t.Errorf("with %s the sweep changed the world: %s -> %s", b.name, before, after)
		}
		if len(inv.seen()) != calls || exported != rows {
			t.Errorf("with %s the login service was asked or the export streamed", b.name)
		}
	}
}

func aduDedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// TestAdminSweep_AnActionWhoseAuditRowCannotBeWrittenIsNotDone: the database is made to refuse every audit insert (a trigger the superuser creates), and each action of the slice is run: it fails with the audit
// refusal and the ledger, the balances, the entitlements, the unit costs and the users are exactly as before. The control is the same calls without the fault: each succeeds and changes the world.
func TestAdminSweep_AnActionWhoseAuditRowCannotBeWrittenIsNotDone(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	U, V := e.user("atomic-a@x.example.test"), e.user("atomic-b@x.example.test")
	if _, err := e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: U, Module: "m1", Amount: 100, Reason: "setup"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.EnableM3(ctx, mnyAdminA, V, nil, "setup"); err != nil {
		t.Fatal(err)
	}
	inv := e.inviter()
	rows := 0
	n := 0
	type action struct {
		name string
		do   func() error
	}
	actions := []action{
		{"SetUserActive", func() error { _, err := e.st.SetUserActive(ctx, mnyAdminA, U, false, "audit fault"); return err }},
		{"GrantCredits", func() error {
			_, err := e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: U, Module: "m1", Amount: 10, Reason: "audit fault"})
			return err
		}},
		{"AdjustCredits", func() error {
			_, err := e.st.AdjustCredits(ctx, mnyAdminA, admin.CreditReq{UserID: U, Module: "m1", Amount: 5, Reason: "audit fault"})
			return err
		}},
		{"EnableM3", func() error { _, err := e.st.EnableM3(ctx, mnyAdminA, U, nil, "audit fault"); return err }},
		{"DisableM3", func() error { _, err := e.st.DisableM3(ctx, mnyAdminA, V, "audit fault"); return err }},
		{"UpdateUnitCost", func() error {
			_, err := e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_own", e.cost("m1_own")+1, "audit fault")
			return err
		}},
		{"InviteUser", func() error {
			n++
			_, err := e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: fmt.Sprintf("atomic-invite-%d@example.test", n), Reason: "audit fault"}, inv)
			return err
		}},
		{"ExportAudit", func() error {
			return e.st.ExportAudit(ctx, mnyAdminA, admin.AuditFilter{}, func(admin.AuditEntry) error { rows++; return nil })
		}},
	}

	restore := e.failAuditInserts()
	for _, a := range actions {
		before := e.world()
		err := a.do()
		if !errors.Is(err, admin.ErrAuditUnavailable) {
			t.Errorf("%s with no audit row possible: err = %v, want ErrAuditUnavailable", a.name, err)
		}
		if a.name == "InviteUser" {
			var inc *admin.InviteIncompleteError
			if !errors.As(err, &inc) {
				t.Errorf("InviteUser: %v, want an InviteIncompleteError (the login was created)", err)
			}
		}
		if after := e.world(); after != before {
			t.Errorf("%s was refused for want of its audit row but left something behind: %s -> %s", a.name, before, after)
		}
	}
	if rows != 0 {
		t.Fatalf("the export streamed %d rows although its own audit row could not be written", rows)
	}
	restore()

	// the control: without the fault each action is done, and the world is different afterwards
	for _, a := range actions {
		before := e.world()
		if err := a.do(); err != nil {
			t.Fatalf("control: %s without the fault: %v", a.name, err)
		}
		if e.world() == before {
			t.Errorf("control: %s succeeded and changed nothing: the test above would pass for an action that does nothing", a.name)
		}
	}
	if rows == 0 {
		t.Fatal("control: the export without the fault streamed no rows")
	}
}
