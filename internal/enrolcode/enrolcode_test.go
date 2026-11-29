package enrolcode

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var displayRe = regexp.MustCompile(`^[0-9A-F]{4}(-[0-9A-F]{4}){7}$`)

func TestNew_IsAHundredAndTwentyEightBitCodeShownOnceAndKeptOnlyAsItsHash(t *testing.T) {
	seen := map[string]bool{}
	hashes := map[string]bool{}
	for i := 0; i < 500; i++ {
		display, hash, err := New()
		if err != nil {
			t.Fatal(err)
		}
		if !displayRe.MatchString(display) {
			t.Fatalf("the code %q is not eight groups of four upper-case hexadecimal characters", display)
		}
		canonical, ok := Normalize(display)
		if !ok || len(canonical) != 32 || canonical != strings.ToLower(strings.ReplaceAll(display, "-", "")) {
			t.Fatalf("Normalize(%q) = %q, %v", display, canonical, ok)
		}
		if hash != Hash(canonical) || len(hash) != 64 || strings.Contains(hash, "-") {
			t.Fatalf("the hash of %q is %q", display, hash)
		}
		if strings.Contains(hash, canonical) || strings.Contains(strings.ToLower(hash), strings.ToLower(strings.ReplaceAll(display, "-", ""))) {
			t.Fatal("the hash holds the code")
		}
		if seen[display] || hashes[hash] {
			t.Fatalf("a code or a hash came twice in 500 draws: %q", display)
		}
		seen[display], hashes[hash] = true, true
	}
	// the control: the check that every code differs would pass for a generator that returned one value if the draws were fewer than two; and a constant hash is told apart from a real one
	if len(seen) != 500 || Hash("00000000000000000000000000000000") == Hash("00000000000000000000000000000001") {
		t.Fatal("the control failed")
	}
}

func TestNormalize_AcceptsWhatAPersonTypesAndNothingElse(t *testing.T) {
	const canonical = "0123456789abcdef0123456789abcdef"
	good := []string{
		canonical,
		"0123-4567-89AB-CDEF-0123-4567-89AB-CDEF",
		"0123 4567 89ab cdef 0123 4567 89ab cdef",
		"  0123-4567-89ab-cdef-0123-4567-89ab-cdef ",
		"0123456789ABCDEF0123456789ABCDEF",
	}
	for _, g := range good {
		got, ok := Normalize(g)
		if !ok || got != canonical {
			t.Errorf("Normalize(%q) = %q, %v; want %q", g, got, ok, canonical)
		}
	}
	bad := map[string]string{
		"empty":           "",
		"31 characters":   canonical[:31],
		"33 characters":   canonical + "0",
		"not hexadecimal": "0123456789abcdef0123456789abcdeg",
		"a newline":       "0123456789abcdef\n0123456789abcdef",
		"a tab":           "0123456789abcdef\t0123456789abcdef",
		"a NUL":           "0123456789abcdef0123456789abcde\x00",
		"unicode digits":  "٠١٢٣٤٥٦٧٨٩abcdef0123456789abcdef",
		"far too long":    strings.Repeat("0", 5000),
		"only hyphens":    strings.Repeat("-", 40),
	}
	for name, b := range bad {
		if got, ok := Normalize(b); ok || got != "" {
			t.Errorf("%s: Normalize accepted %q as %q", name, b, got)
		}
	}
}

func TestEqual_IsExactComparisonOfTwoHashes(t *testing.T) {
	a, b := Hash("0123456789abcdef0123456789abcdef"), Hash("0123456789abcdef0123456789abcdee")
	if !Equal(a, a) {
		t.Error("a hash is not equal to itself")
	}
	if Equal(a, b) || Equal(a, a[:63]) || Equal(a, "") || Equal("", "x") {
		t.Error("different hashes compared equal")
	}
	if !Equal("", "") {
		t.Error("two empty strings must compare as the same bytes (the callers never pass one)")
	}
	if len(Absent) != 64 || Equal(Absent, a) {
		t.Error("Absent is not a hash-shaped value that no code has")
	}
}

// importsOf lists the import paths of a Go source text.
func importsOf(t *testing.T, name, src string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, i := range f.Imports {
		out = append(out, strings.Trim(i.Path.Value, `"`))
	}
	return out
}

// TestPackage_ImportsNothingOfThePlatform: the migrator links this package and it must stay a leaf (standard library only), so that the command that prints a code needs no part of the service.
func TestPackage_ImportsNothingOfThePlatform(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("found %d Go files (%v): the instrument matched nothing", len(files), err)
	}
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range importsOf(t, f, string(b)) {
			if strings.Contains(imp, ".") { // a path with a dot is not the standard library
				t.Errorf("%s imports %s: this package is standard library only", f, imp)
			}
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no non-test file was checked")
	}
	// the control: an import of a platform package is seen
	if got := importsOf(t, "x.go", "package x\nimport \"github.com/coldmail-platform/platform/internal/admin\"\n"); len(got) != 1 || !strings.Contains(got[0], ".") {
		t.Fatalf("control: the instrument did not see %v", got)
	}
}
