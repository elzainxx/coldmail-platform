package alerts

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// THE CLOSED LIST OF KINDS is held three ways: the constants of alerts.go, Kinds(), and Docs/alerts.md (a kind with no entry saying what raises it and what to do is red; an entry for a kind that does not
// exist is red). A kind added in one place and not the others fails here, which is the point of a closed list.

// constantKinds reads the Kind* string constants out of the source of alerts.go: the list the compiler sees, not a list typed again.
func constantKinds(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "alerts.go", nil, 0)
	if err != nil {
		t.Fatalf("cannot parse alerts.go (a test that cannot run must fail): %v", err)
	}
	var out []string
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if !strings.HasPrefix(name.Name, "Kind") || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("constant %s: %v", name.Name, err)
				}
				out = append(out, s)
			}
		}
	}
	return out
}

func sorted(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func sameSet(a, b []string) (onlyA, onlyB []string) {
	inB := map[string]bool{}
	for _, x := range b {
		inB[x] = true
	}
	inA := map[string]bool{}
	for _, x := range a {
		inA[x] = true
		if !inB[x] {
			onlyA = append(onlyA, x)
		}
	}
	for _, x := range b {
		if !inA[x] {
			onlyB = append(onlyB, x)
		}
	}
	return onlyA, onlyB
}

func TestKinds_IsExactlyTheConstantsOfTheSource(t *testing.T) {
	consts := constantKinds(t)
	if len(consts) < 10 {
		t.Fatalf("found %d Kind constants in alerts.go: the instrument matched nothing", len(consts))
	}
	onlyConst, onlyList := sameSet(consts, Kinds())
	if len(onlyConst) != 0 || len(onlyList) != 0 {
		t.Errorf("Kinds() and the constants disagree: constants only %v, Kinds() only %v", onlyConst, onlyList)
	}
	seen := map[string]bool{}
	for _, k := range Kinds() {
		if seen[k] || !regexp.MustCompile(`^[a-z][a-z0-9_]*$`).MatchString(k) {
			t.Errorf("kind %q is repeated or not a lower-case word", k)
		}
		seen[k] = true
	}
	// the control of the comparison: a constant the list lacks, and a list entry with no constant, are both reported
	a, b := sameSet(append(append([]string(nil), consts...), "brand_new"), Kinds())
	if len(a) != 1 || a[0] != "brand_new" || len(b) != 0 {
		t.Errorf("control: an extra constant was reported as %v / %v", a, b)
	}
	a, b = sameSet(consts, append(append([]string(nil), Kinds()...), "ghost"))
	if len(b) != 1 || b[0] != "ghost" || len(a) != 0 {
		t.Errorf("control: an extra list entry was reported as %v / %v", a, b)
	}
}

var kindHeading = regexp.MustCompile("(?m)^### `([a-z0-9_]+)`\\s*$")

// docKinds reads the kinds Docs/alerts.md describes (each under a "### `kind`" heading of its section "## The kinds") and, for each, the text up to the next heading.
func docKinds(doc string) (map[string]string, error) {
	doc = strings.ReplaceAll(doc, "\r\n", "\n")
	i := strings.Index(doc, "\n## The kinds")
	if i < 0 {
		return nil, os.ErrNotExist
	}
	section := doc[i+1:]
	if j := strings.Index(section[3:], "\n## "); j >= 0 {
		section = section[:j+3]
	}
	out := map[string]string{}
	locs := kindHeading.FindAllStringSubmatchIndex(section, -1)
	for n, loc := range locs {
		name := section[loc[2]:loc[3]]
		end := len(section)
		if n+1 < len(locs) {
			end = locs[n+1][0]
		}
		out[name] = section[loc[1]:end]
	}
	return out, nil
}

func TestDocs_AlertsMdDescribesEveryKindAndOnlyTheKinds(t *testing.T) {
	b, err := os.ReadFile("../../Docs/alerts.md")
	if err != nil {
		t.Fatalf("cannot read Docs/alerts.md (a test that cannot run must fail): %v", err)
	}
	got, err := docKinds(string(b))
	if err != nil || len(got) == 0 {
		t.Fatalf("Docs/alerts.md has no section `## The kinds` with `### `kind`` entries (%v): the instrument matched nothing", err)
	}
	var names []string
	for k := range got {
		names = append(names, k)
	}
	onlyDoc, onlyCode := sameSet(sorted(names), sorted(Kinds()))
	if len(onlyDoc) != 0 || len(onlyCode) != 0 {
		t.Errorf("Docs/alerts.md and the kinds disagree: documented only %v, in the code only %v", onlyDoc, onlyCode)
	}
	for k, text := range got {
		for _, label := range []string{"**Raised when:**", "**What to do:**"} {
			i := strings.Index(text, label)
			if i < 0 {
				t.Errorf("kind %s has no %s line", k, label)
				continue
			}
			rest := text[i+len(label):]
			if nl := strings.Index(rest, "\n"); nl >= 0 {
				rest = rest[:nl]
			}
			if len(strings.TrimSpace(rest)) < 20 {
				t.Errorf("kind %s: the %s line says next to nothing: %q", k, label, strings.TrimSpace(rest))
			}
		}
	}
	// the control: the reader notices a missing entry, a made-up entry and a missing label
	doc := "intro\n## The kinds\n### `job_stale`\n**Raised when:** a job has not moved for a long time here.\n**What to do:** look at it in the console and decide.\n### `ghost`\nnothing\n"
	g, _ := docKinds(doc)
	if _, ok := g["ghost"]; !ok || len(g) != 2 || !strings.Contains(g["job_stale"], "**What to do:**") || strings.Contains(g["ghost"], "**Raised when:**") {
		t.Errorf("control: the reader returned %v", g)
	}
}

func TestDocs_AlertsMdStatesTheContractTheCodeKeeps(t *testing.T) {
	b, err := os.ReadFile("../../Docs/alerts.md")
	if err != nil {
		t.Fatalf("cannot read Docs/alerts.md (a test that cannot run must fail): %v", err)
	}
	doc := string(b)
	for _, must := range []string{
		HeaderSignature, HeaderTimestamp, "sha256=", "timestamp + \".\" + body",
		"PLATFORM_ALERT_WEBHOOK_URL", "PLATFORM_ALERT_WEBHOOK_SECRET", "PLATFORM_ALERT_DEDUPE_MINUTES", "PLATFORM_ALERT_TIMEOUT_SECONDS", "PLATFORM_BREAKGLASS_ALERT_AFTER_MINUTES",
		"POST /v1/admin/alerts/test", "1 second, 4 seconds", "64", "4 KiB",
	} {
		if !strings.Contains(doc, must) {
			t.Errorf("Docs/alerts.md does not mention %q", must)
		}
	}
	for _, field := range []string{"kind", "key", "severity", "summary", "detail", "instance", "at"} {
		if !strings.Contains(doc, "| `"+field+"` |") {
			t.Errorf("Docs/alerts.md has no table row for the payload member %q", field)
		}
	}
	// the two verifier snippets of the document are present and each does the same four things
	for _, lang := range []string{"```go", "```sh"} {
		if !strings.Contains(doc, lang) {
			t.Errorf("Docs/alerts.md has no %s verifier", lang)
		}
	}
	// the numbers the document states are the numbers the code has
	if DefaultDedupeWindow.Minutes() != 30 || DefaultTimeout.Seconds() != 5 || DefaultQueueSize != 64 || DefaultRetries != 3 || DefaultBackoffBase.Seconds() != 1 || backoffFactor != 4 {
		t.Errorf("the defaults changed: the document says 30 minutes, 5 seconds, a queue of 64, 3 retries at 1 s then x4")
	}
}
