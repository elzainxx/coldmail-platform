package guardcheck

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The paired controls of the instrument: a fixture with a write method that lacks the guard is reported for exactly that method, every near-miss of the guard is reported as not guarded, and the table
// check fails for an unclassified method, a stale entry, a class that is none of the four and a read that begins with the write guard.

const fixture = `package fixture

import (
	"context"

	"github.com/coldmail-platform/platform/internal/actor"
)

type Store struct{}
type Other struct{}

func (s *Store) Guarded(ctx context.Context, n int) (int, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return 0, err
	}
	return n, nil
}

func (s *Store) Unguarded(ctx context.Context) error { return nil }

func (s *Store) Reader(ctx context.Context) error { return nil }

func (s *Store) Late(ctx context.Context) error {
	n := 1
	_ = n
	if err := actor.RequireWritable(ctx); err != nil {
		return err
	}
	return nil
}

func (s *Store) Background(ctx context.Context) error {
	if err := actor.RequireWritable(context.Background()); err != nil {
		return err
	}
	return nil
}

func (s *Store) Ignored(ctx context.Context) error {
	if err := actor.RequireWritable(ctx); err != nil {
		println("read only")
	}
	return nil
}

func (s *Store) Swallowed(ctx context.Context) error {
	if err := actor.RequireWritable(ctx); err != nil {
		return nil
	}
	return nil
}

func (s *Store) WithElse(ctx context.Context) error {
	if err := actor.RequireWritable(ctx); err != nil {
		return err
	} else {
		return nil
	}
}

func (s *Store) Inverted(ctx context.Context) error {
	if err := actor.RequireWritable(ctx); err == nil {
		return err
	}
	return nil
}

func (s *Store) Other(ctx context.Context) error {
	if err := other.RequireWritable(ctx); err != nil {
		return err
	}
	return nil
}

func (s Store) ValueReceiver(ctx context.Context) error { return nil }

func (s *Store) NoContext(n int) error { return nil }

func (s *Store) unexported(ctx context.Context) error { return nil }

func (o *Other) Method(ctx context.Context) error { return nil }

func Free(ctx context.Context) error {
	if err := actor.RequireWritable(ctx); err != nil {
		return err
	}
	return nil
}

func FreeUnguarded(ctx context.Context, n int) error { return nil }
`

func keys(ms []Method) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Key)
	}
	return out
}

func TestScan_ListsExactlyTheExportedContextMethodsOfTheNamedReceivers(t *testing.T) {
	ms, err := ScanSource("fixture.go", fixture, []string{"Store"}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Store.Background", "Store.Guarded", "Store.Ignored", "Store.Inverted", "Store.Late", "Store.Other", "Store.Reader", "Store.Swallowed", "Store.Unguarded", "Store.ValueReceiver", "Store.WithElse"}
	got := keys(ms)
	sortStrings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scanned %v, want %v (not: NoContext, unexported, Other.Method, the free functions)", got, want)
	}
	// with funcs on, the two exported top-level functions that take a context are listed too, and nothing else changes
	ms, _ = ScanSource("fixture.go", fixture, []string{"Store"}, true)
	got = keys(ms)
	sortStrings(got)
	wantFuncs := append([]string{"Free", "FreeUnguarded"}, want...)
	sortStrings(wantFuncs)
	if !reflect.DeepEqual(got, wantFuncs) {
		t.Fatalf("with funcs on, scanned %v, want %v", got, wantFuncs)
	}
}

func sortStrings(s []string) {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}

func TestGuardFirst_OnlyTheExactFormCounts(t *testing.T) {
	ms, err := ScanSource("fixture.go", fixture, []string{"Store"}, true)
	if err != nil {
		t.Fatal(err)
	}
	guarded := map[string]bool{}
	for _, m := range ms {
		guarded[m.Key] = m.Guarded
	}
	for _, k := range []string{"Store.Guarded", "Free"} {
		if !guarded[k] {
			t.Errorf("%s has the guard as its first statement and was read as unguarded", k)
		}
	}
	for _, k := range []string{
		"Store.Unguarded", "Store.Reader", "Store.ValueReceiver", "FreeUnguarded",
		"Store.Late",       // the guard is there, but not first
		"Store.Background", // the guard asks about a context that is not the method's own
		"Store.Ignored",    // the error is not returned
		"Store.Swallowed",  // another error (nil) is returned
		"Store.WithElse",   // an else branch
		"Store.Inverted",   // the condition is err == nil
		"Store.Other",      // another package's RequireWritable
	} {
		if g, ok := guarded[k]; !ok || g {
			t.Errorf("%s was read as guarded (found=%v) but is not the exact form", k, ok)
		}
	}
}

func TestCheck_AWriteWithoutTheGuardIsReportedForExactlyThatMethod(t *testing.T) {
	const small = `package f
import ("context"; "github.com/coldmail-platform/platform/internal/actor")
type Store struct{}
func (s *Store) Save(ctx context.Context) error { if err := actor.RequireWritable(ctx); err != nil { return err }; return nil }
func (s *Store) Delete(ctx context.Context) error { return nil }
func (s *Store) Get(ctx context.Context) error { return nil }
`
	ms, err := ScanSource("f.go", small, []string{"Store"}, false)
	if err != nil {
		t.Fatal(err)
	}
	table := map[string]Class{"Store.Save": Write, "Store.Delete": Write, "Store.Get": Read}
	problems := Check(ms, table)
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "Store.Delete is a write and does not begin with") {
		t.Fatalf("problems = %v, want exactly Store.Delete", problems)
	}
	// the control: the same fixture with the method fixed (or classed read) is clean
	if p := Check(ms, map[string]Class{"Store.Save": Write, "Store.Delete": Read, "Store.Get": Read}); len(p) != 0 {
		t.Fatalf("a delete classed read was reported: %v", p)
	}
}

func TestCheck_TheTableMustMatchTheCode(t *testing.T) {
	ms := []Method{{Key: "Store.A", File: "a.go", Guarded: true}, {Key: "Store.B", File: "b.go"}, {Key: "Store.C", File: "c.go", Guarded: true}}
	for name, c := range map[string]struct {
		table map[string]Class
		want  string
	}{
		"an unclassified method":            {map[string]Class{"Store.A": Write, "Store.B": Read}, "Store.C (c.go) is not classified"},
		"a stale entry":                     {map[string]Class{"Store.A": Write, "Store.B": Read, "Store.C": Write, "Store.Gone": Read}, "Store.Gone is in the table but no such method"},
		"a class that is none of the four":  {map[string]Class{"Store.A": Write, "Store.B": "maybe", "Store.C": Write}, `Store.B is classed "maybe"`},
		"a read that begins with the guard": {map[string]Class{"Store.A": Write, "Store.B": Read, "Store.C": Read}, "Store.C is classed read but begins with the write guard"},
		"an engine method with the guard":   {map[string]Class{"Store.A": Write, "Store.B": Read, "Store.C": Engine}, "Store.C is classed engine but begins with the write guard"},
	} {
		got := Check(ms, c.table)
		if len(got) != 1 || !strings.Contains(got[0], c.want) {
			t.Errorf("%s: problems = %v, want exactly %q", name, got, c.want)
		}
	}
	// the controls: a table that agrees is clean (admin is not constrained either way), and a scan that found nothing is itself a problem
	if p := Check(ms, map[string]Class{"Store.A": Write, "Store.B": Admin, "Store.C": Admin}); len(p) != 0 {
		t.Errorf("an agreeing table was reported: %v", p)
	}
	if p := Check(nil, map[string]Class{"Store.A": Write}); len(p) != 1 || !strings.Contains(p[0], "matched nothing") {
		t.Errorf("an empty scan was reported as %v", p)
	}
	if w := Writes(map[string]Class{"X.b": Write, "X.a": Write, "X.c": Read}); !reflect.DeepEqual(w, []string{"X.a", "X.b"}) {
		t.Errorf("Writes = %v", w)
	}
}

func TestScan_ReadsTheNonTestFilesOfADirectory(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "package p\nimport \"context\"\ntype Store struct{}\nfunc (s *Store) One(ctx context.Context) error { return nil }\n")
	write("a_test.go", "package p\nimport \"context\"\nfunc (s *Store) FromATest(ctx context.Context) error { return nil }\n")
	write("notes.txt", "func (s *Store) NotGo(ctx context.Context)")
	ms, err := Scan(dir, []string{"Store"}, false)
	if err != nil || len(ms) != 1 || ms[0].Key != "Store.One" {
		t.Fatalf("Scan = %v, %v; want only Store.One (a test file and a text file are not source)", ms, err)
	}
	if _, err := Scan(filepath.Join(dir, "missing"), []string{"Store"}, false); err == nil {
		t.Fatal("a directory that is not there was not an error: a test that cannot run must fail")
	}
}

func TestGuardcheck_IsLinkedByNoBinary(t *testing.T) {
	const self = "github.com/coldmail-platform/platform/internal/actor/guardcheck"
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	list := func(pkg string) string {
		out, err := exec.CommandContext(ctx, "go", "list", "-deps", pkg).Output()
		if err != nil {
			t.Fatalf("go list -deps %s: %v", pkg, err)
		}
		return strings.ReplaceAll(string(out), "\r", "")
	}
	svc := list("github.com/coldmail-platform/platform/cmd/platform")
	if strings.Count(svc, "\n") < 100 || !strings.Contains(svc, "github.com/coldmail-platform/platform/internal/actor\n") {
		t.Fatalf("`go list -deps cmd/platform` listed too little (%d lines) or not internal/actor: the instrument matched nothing", strings.Count(svc, "\n"))
	}
	if strings.Contains(svc, self+"\n") {
		t.Fatalf("the service links %s: test support is in the production binary", self)
	}
	// the control: the instrument DOES see the package where it is a dependency (its own)
	if !strings.Contains(list(self), self+"\n") {
		t.Fatalf("`go list -deps %s` does not list the package itself", self)
	}
}
