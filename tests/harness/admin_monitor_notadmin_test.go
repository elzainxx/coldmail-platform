//go:build harness

package harness

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// Phase 7 C6: a disabled administrator, and a login that is no administrator at all, get ErrNotAdmin from EVERY method of the monitoring, content and acting halves of the admin store (decision 8: the
// admin row is judged inside the transaction of each call), and nothing is written or read for them. The table below is explicit, and a second test fails when a method is added to those files without
// a row in it, or a row names a method that is not there (a table that can drift is not a gate). The control of every row: the active administrator's call of the same method works.

// amoAdminMethods are the exported methods of the three files, by receiver ("Store" or "Acting"), read from the SOURCE.
func amoAdminMethods(t *testing.T) []string {
	t.Helper()
	root := requireEnv(t, envRepoRoot)
	var out []string
	for _, f := range []string{"monitor.go", "content.go", "acting.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, "internal", "admin", f), nil, 0)
		if err != nil {
			t.Fatalf("cannot parse internal/admin/%s (a test that cannot run must fail): %v", f, err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 || !fn.Name.IsExported() {
				continue
			}
			star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			if id, ok := star.X.(*ast.Ident); ok && (id.Name == "Store" || id.Name == "Acting") {
				out = append(out, id.Name+"."+fn.Name.Name)
			}
		}
	}
	sort.Strings(out)
	return out
}

func TestAdminStore_EveryMethodRefusesADisabledAdminAndALoginThatIsNoAdministrator(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	disabled, plain := e.disabledAdmin(), e.plainUser()

	send := e.sendJob(mnyUserA, jbsAddrs(2, "d")) // for the views
	jc, _ := e.confirmed(mnyUserB, "m2", 2)       // for a cancel
	e.fund(mnyUserC, "m2", 100)                   // for a pause: a scheduled job
	js, ps := e.previewed(mnyUserC, "m2", 2)
	start := time.Now().Add(2 * time.Hour)
	if _, err := e.tryConfirm(mnyUserC, js.ID, ps.Fingerprint, e.key(), &start); err != nil {
		t.Fatal(err)
	}
	owner := e.newUser() // for a resume: a job paused before its start
	e.fund(owner, "m2", 100)
	jp, pp := e.previewed(owner, "m2", 2)
	if _, err := e.tryConfirm(owner, jp.ID, pp.Fingerprint, e.key(), &start); err != nil {
		t.Fatal(err)
	}
	if _, err := e.jobs.Pause(ctx, owner, jp.ID); err != nil {
		t.Fatal(err)
	}

	callCtx := ctx // the context the table's calls carry: the harness's session, or (below) one of the sessions that is not live
	table := map[string]func(adminID string) error{
		"Store.ListJobs": func(a string) error {
			_, _, err := e.admins.ListJobs(callCtx, a, admin.JobFilter{}, "", 10)
			return err
		},
		"Store.GetJob":     func(a string) error { _, err := e.admins.GetJob(callCtx, a, send.ID); return err },
		"Store.JobItems":   func(a string) error { _, err := e.admins.JobItems(callCtx, a, send.ID, "", 10); return err },
		"Store.JobContent": func(a string) error { _, err := e.admins.JobContent(callCtx, a, send.ID); return err },
		"Store.JobMessage": func(a string) error { _, err := e.admins.JobMessage(callCtx, a, send.ID, 1); return err },
		"Acting.Cancel": func(a string) error {
			_, err := e.acting.Cancel(callCtx, a, jc.ID, "the reason of the test")
			return err
		},
		"Acting.Pause": func(a string) error {
			_, err := e.acting.Pause(callCtx, a, js.ID, "the reason of the test")
			return err
		},
		"Acting.Resume": func(a string) error {
			_, err := e.acting.Resume(callCtx, a, jp.ID, "the reason of the test")
			return err
		},
	}

	// THE TABLE IS COMPLETE: every exported method of the three files has a row, and every row is a method of them (and of the type it names)
	found := amoAdminMethods(t)
	if len(found) < 8 {
		t.Fatalf("found %d exported methods in internal/admin/{monitor,content,acting}.go: the instrument matched nothing", len(found))
	}
	var rows []string
	for k := range table {
		rows = append(rows, k)
	}
	sort.Strings(rows)
	if !reflect.DeepEqual(found, rows) {
		t.Fatalf("the table of this test and the methods of the source disagree:\n  source %v\n  table  %v\nevery exported method of the monitoring, content and acting files needs a row (and a refusal of a disabled admin)", found, rows)
	}
	for _, k := range found {
		recv, name, _ := strings.Cut(k, ".")
		typ := reflect.TypeOf(e.admins)
		if recv == "Acting" {
			typ = reflect.TypeOf(e.acting)
		}
		if _, ok := typ.MethodByName(name); !ok {
			t.Errorf("%s is not a method of %v", k, typ)
		}
	}

	// THE REFUSAL, for every method, for a disabled administrator, for a customer's login and for an id nobody has: nothing is written
	before, nAudit := e.writes(), e.auditCount()
	for _, who := range []struct{ name, id string }{{"a disabled administrator", disabled}, {"a customer", plain}, {"a customer who is also a job owner", mnyUserA}, {"an unknown login", mnyNobody}} {
		for _, k := range rows {
			err := table[k](who.id)
			if !errors.Is(err, admin.ErrNotAdmin) {
				t.Errorf("%s: %s returned %v, want ErrNotAdmin", who.name, k, err)
			}
		}
	}
	e.requireWrites("every call of a login that is no administrator", before)
	if e.auditCount() != nAudit {
		t.Fatalf("a login that is no administrator wrote %d audit row(s)", e.auditCount()-nAudit)
	}
	for _, j := range []struct{ id, status string }{{jc.ID, "confirmed"}, {js.ID, "scheduled"}, {jp.ID, "paused"}} {
		if got := e.jobStatus(j.id); got != j.status {
			t.Errorf("a refused administrator moved job %s to %s (it was %s)", j.id, got, j.status)
		}
	}

	// THE SESSION (Phase 8, A3): an ACTIVE administrator whose session is not live (none, revoked, expired, another administrator's, one the platform never saw) is refused by every method with ErrNoSession, and
	// nothing is written. (admin_session_sweep_test.go does the same for every method of the store.)
	for _, b := range aenSeedBadSessions(t, e.mnyEnv) {
		callCtx = aenCtxOf(t, b.session)
		for _, k := range rows {
			if err := table[k](mnyAdminA); !errors.Is(err, admin.ErrNoSession) {
				t.Errorf("%s with %s: err = %v, want ErrNoSession", k, b.name, err)
			}
		}
	}
	callCtx = ctx
	e.requireWrites("every call with a session that is not live", before)
	if e.auditCount() != nAudit {
		t.Fatalf("a call with a session that is not live wrote %d audit row(s)", e.auditCount()-nAudit)
	}

	// THE CONTROL: the active administrator's call of every one of the same methods works (so the refusals above are the administrator check's and not a bad fixture's)
	for _, k := range rows {
		if err := table[k](mnyAdminA); err != nil {
			t.Errorf("control: %s as the active administrator: %v", k, err)
		}
	}
	for _, j := range []struct{ id, status string }{{jc.ID, "cancelled"}, {js.ID, "paused"}, {jp.ID, "scheduled"}} {
		if got := e.jobStatus(j.id); got != j.status {
			t.Errorf("control: job %s is %s, want %s after the active administrator's move", j.id, got, j.status)
		}
	}
	if got := e.auditCount() - nAudit; got != 6 { // three views and three moves
		t.Errorf("control: the six calls that audit wrote %d rows, want 6", got)
	}
}
