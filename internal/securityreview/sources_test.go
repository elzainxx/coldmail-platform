package securityreview

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TWO WALLS THAT ARE PROPERTIES OF THE SOURCE (Docs/security-review.md, sections 2.5 and 2.9): nothing writes a CSV except through internal/csvsafe (the formula-injection wall), and no outbound HTTP client
// follows a redirect (the one wall between a configured address and anything else it might point to: SSRF). Both are read off the non-test Go of internal/ and cmd/, each with its list of reasoned
// exceptions and its control.

// goFiles returns every non-test .go file under the roots, slash-separated from the repository root, with its text.
func goFiles(t *testing.T, root string, dirs ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, d := range dirs {
		err := filepath.WalkDir(filepath.Join(root, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				if e.Name() == "node_modules" || e.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			out[filepath.ToSlash(rel)] = string(b)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(out) < 250 {
		t.Fatalf("read %d Go files: the instrument matched too little", len(out))
	}
	return out
}

var (
	csvWriterUse = regexp.MustCompile(`\bcsv\.NewWriter\(`)
	csvSafeUse   = regexp.MustCompile(`\bcsvsafe\.NewWriter\(`)
)

func TestCSV_NothingWritesACSVExceptThroughTheFormulaSafeWriter(t *testing.T) {
	files := goFiles(t, repoRoot(t), "internal", "cmd")
	var raw, safe []string
	for name, src := range files {
		if csvWriterUse.MatchString(src) && !strings.HasPrefix(name, "internal/csvsafe/") {
			raw = append(raw, name)
		}
		if csvSafeUse.MatchString(src) {
			safe = append(safe, name)
		}
	}
	sort.Strings(raw)
	sort.Strings(safe)
	if len(raw) != 0 {
		t.Errorf("these files write a CSV with encoding/csv directly, so a cell that starts with = + - @ is a formula in a spreadsheet: %v (use internal/csvsafe)", raw)
	}
	// the floor: the two exports that exist (a job's results.csv and the audit log's audit.csv) are written through it; an instrument that found fewer has lost its subject
	if len(safe) < 2 {
		t.Errorf("only %d files use csvsafe.NewWriter (%v): the exports are not where the review says", len(safe), safe)
	}
	// the control: the patterns see what they are for
	if !csvWriterUse.MatchString("w := csv.NewWriter(out)") || !csvSafeUse.MatchString("w := csvsafe.NewWriter(out)") || csvWriterUse.MatchString("w := csvsafe.NewWriter(out)") {
		t.Fatal("the control failed: the patterns do not tell the two writers apart")
	}
	t.Logf("NOT CHECKED: a CSV built by hand with strings.Join or fmt (none exists: the exports are the two files %v); the look-alike characters of a formula trigger (csvsafe's own tests print that)", safe)
}

// clientFacts reads one Go source: whether it builds an http.Client, whether it names CheckRedirect (in a literal or by assignment), and whether it uses the package-level client or helpers.
func clientFacts(src string) (builds, refuses, usesDefault bool, err error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		return false, false, false, err
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CompositeLit:
			if sel, ok := v.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Client" {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "http" {
					builds = true
				}
			}
		case *ast.KeyValueExpr:
			if id, ok := v.Key.(*ast.Ident); ok && id.Name == "CheckRedirect" {
				refuses = true
			}
		case *ast.SelectorExpr:
			if v.Sel.Name == "CheckRedirect" {
				refuses = true
			}
			if id, ok := v.X.(*ast.Ident); ok && id.Name == "http" {
				switch v.Sel.Name {
				case "DefaultClient", "Get", "Post", "PostForm", "Head":
					usesDefault = true
				}
			}
		}
		return true
	})
	return builds, refuses, usesDefault, nil
}

// redirectExceptions are the files that build an http.Client without naming CheckRedirect, with the reason: the client is handed to internal/modclient, which copies it and REPLACES its CheckRedirect
// (modclient/client.go), and the test helper builds its client for modclient too.
var redirectExceptions = map[string]string{
	"internal/adapters/m1/adapter.go":                      "the client is passed to internal/modclient, which copies it and replaces CheckRedirect so that no redirect is followed",
	"internal/adapters/sendapi/sendapitest/sendapitest.go": "a test helper that builds a client for internal/modclient.New, which replaces CheckRedirect (linked by no binary)",
}

func TestSSRF_EveryOutboundClientRefusesRedirectsAndNoCodeUsesTheDefaultClient(t *testing.T) {
	files := goFiles(t, repoRoot(t), "internal", "cmd")
	var problems []string
	clients := 0
	for name, src := range files {
		builds, refuses, usesDefault, err := clientFacts(src)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if usesDefault {
			problems = append(problems, name+" uses http.DefaultClient or a package-level http.Get/Post: it follows redirects and has no timeout")
		}
		if !builds {
			continue
		}
		clients++
		if refuses {
			continue
		}
		if _, ok := redirectExceptions[name]; !ok {
			problems = append(problems, name+" builds an http.Client and names no CheckRedirect: a 3xx from a configured address would be followed")
		}
	}
	for name := range redirectExceptions {
		src, ok := files[name]
		builds, refuses := false, false
		if ok {
			builds, refuses, _, _ = clientFacts(src)
		}
		if !ok || !builds || refuses {
			problems = append(problems, name+" is an exception that is no longer one: remove the entry")
		}
	}
	if clients < 6 {
		problems = append(problems, "only "+strconv.Itoa(clients)+" files build an http.Client: the instrument matched too little")
	}
	sort.Strings(problems)
	if len(problems) != 0 {
		t.Fatalf("outbound HTTP clients:\n  %s", strings.Join(problems, "\n  "))
	}
	t.Logf("%d files build an http.Client, every one refuses redirects (or hands the client to modclient, which does). NOT CHECKED: that each address is an operator's (they are: JWKS, GoTrue, the three modules, the alert webhook are dials; no URL a user sends is fetched, which this review checked by reading every NewRequest)", clients)
}

// THE CONTROLS: a client with no CheckRedirect, a package-level Get, a mention in a comment and a client that does refuse.
func TestSSRF_TheDetectorSeesAClientThatFollowsRedirectsAndAPackageLevelGet(t *testing.T) {
	for _, c := range []struct {
		name                         string
		src                          string
		builds, refuses, usesDefault bool
	}{
		{"a client that follows redirects", "package p\nimport \"net/http\"\nvar c = &http.Client{}", true, false, false},
		{"a client that refuses them", "package p\nimport \"net/http\"\nvar c = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}", true, true, false},
		{"a client whose field is assigned", "package p\nimport \"net/http\"\nfunc f() { c := http.Client{}; c.CheckRedirect = nil }", true, true, false},
		{"a package-level Get", "package p\nimport \"net/http\"\nfunc f(u string) { _, _ = http.Get(u) }", false, false, true},
		{"the default client", "package p\nimport \"net/http\"\nvar c = http.DefaultClient", false, false, true},
		{"a comment that names it", "package p\n// never http.DefaultClient and never http.Get(u)\nvar x = 1", false, false, false},
	} {
		b, r, d, err := clientFacts(c.src)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if b != c.builds || r != c.refuses || d != c.usesDefault {
			t.Errorf("%s: builds=%v refuses=%v default=%v, want %v %v %v", c.name, b, r, d, c.builds, c.refuses, c.usesDefault)
		}
	}
}
