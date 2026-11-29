package securityreview

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// THE FINDINGS TABLE (Docs/security-review.md, section 3). A finding is a row `| SR-nn | severity | where | what | status |`, and the rules of the review are held here:
//
//   - the severities are the five words, the ids are SR-01, SR-02, ... without a gap;
//   - FIXED rows name the test(s) that prove the fix, and every named test EXISTS (a test name that matches no `func TestName(` of the repository is a fix nobody can run);
//   - ACCEPTED rows say why and whose it is (`Owner:`);
//   - a critical or high finding is FIXED, never accepted; a MEDIUM may be accepted only when it is an OWNER ACTION (a setting of a service the platform does not run), and says so.

var (
	findingRow = regexp.MustCompile(`^\| (SR-\d+) \|`)
	testName   = regexp.MustCompile(`\bTest[A-Za-z0-9_]+`)
	severities = map[string]bool{"critical": true, "high": true, "medium": true, "low": true, "info": true}
)

type finding struct{ ID, Severity, Where, What, Status string }

func parseFindings(md string) (rows []finding, problems []string) {
	for _, l := range strings.Split(md, "\n") {
		if !findingRow.MatchString(l) {
			continue
		}
		c := splitCells(l)
		if len(c) != 5 {
			problems = append(problems, fmt.Sprintf("the row %q has %d cells, want 5", l, len(c)))
			continue
		}
		rows = append(rows, finding{c[0], strings.ToLower(c[1]), c[2], c[3], c[4]})
	}
	return rows, problems
}

// judge says what is wrong with the rows. tests is the set of test function names of the repository.
func judge(rows []finding, tests map[string]bool) []string {
	var out []string
	for i, r := range rows {
		if want := fmt.Sprintf("SR-%02d", i+1); r.ID != want {
			out = append(out, fmt.Sprintf("row %d is %s, want %s (ids run without a gap, in order)", i+1, r.ID, want))
		}
		if !severities[r.Severity] {
			out = append(out, r.ID+": the severity "+r.Severity+" is not critical, high, medium, low or info")
		}
		if len(r.Where) < 3 || len(r.What) < 20 {
			out = append(out, r.ID+": where or what is too short to be a finding")
		}
		switch {
		case strings.HasPrefix(r.Status, "FIXED:"):
			names := testName.FindAllString(r.Status, -1)
			if len(names) == 0 {
				out = append(out, r.ID+": FIXED names no test")
			}
			for _, n := range names {
				if !tests[n] {
					out = append(out, r.ID+": FIXED names the test "+n+", which does not exist in the repository")
				}
			}
		case strings.HasPrefix(r.Status, "ACCEPTED:"):
			if !strings.Contains(r.Status, "Owner:") || len(strings.TrimSpace(strings.TrimPrefix(r.Status, "ACCEPTED:"))) < 40 {
				out = append(out, r.ID+": ACCEPTED gives no reason or no `Owner:`")
			}
			switch r.Severity {
			case "critical", "high":
				out = append(out, r.ID+": a "+r.Severity+" finding cannot be accepted, it must be fixed")
			case "medium":
				if !strings.Contains(r.Status, "OWNER ACTION") {
					out = append(out, r.ID+": a medium finding is accepted only as an OWNER ACTION (a setting of a service the platform does not run), and the status does not say so")
				}
			}
		default:
			out = append(out, r.ID+": the status begins with neither FIXED: nor ACCEPTED:")
		}
	}
	return out
}

// repositoryTests collects the name of every test function of every _test.go file under internal/, cmd/ and tests/.
func repositoryTests(t *testing.T) map[string]bool {
	t.Helper()
	root := repoRoot(t)
	fn := regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]+)\(`)
	tests := map[string]bool{}
	for _, d := range []string{"internal", "cmd", "tests"} {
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
			if !strings.HasSuffix(p, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, m := range fn.FindAllStringSubmatch(string(b), -1) {
				tests[m[1]] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(tests) < 1000 {
		t.Fatalf("found %d tests: the instrument matched too little", len(tests))
	}
	return tests
}

func TestFindings_EveryRowIsWellFormedEveryFixNamesATestThatExistsAndEveryAcceptanceHasItsReason(t *testing.T) {
	md := readReview(t)
	rows, problems := parseFindings(md)
	if len(rows) < 25 {
		t.Fatalf("the review has %d findings: the instrument matched too little", len(rows))
	}
	problems = append(problems, judge(rows, repositoryTests(t))...)
	if len(problems) != 0 {
		sort.Strings(problems)
		t.Fatalf("the findings table is not what the review promises:\n  %s", strings.Join(problems, "\n  "))
	}
	counts := map[string]int{}
	fixed := 0
	for _, r := range rows {
		counts[r.Severity]++
		if strings.HasPrefix(r.Status, "FIXED:") {
			fixed++
		}
	}
	t.Logf("%d findings (%d critical, %d high, %d medium, %d low, %d info): %d fixed, %d accepted", len(rows), counts["critical"], counts["high"], counts["medium"], counts["low"], counts["info"], fixed, len(rows)-fixed)
}

func TestFindings_TheSectionOfWhatTheReviewDidNotCoverIsThereAndIsNotEmpty(t *testing.T) {
	md := readReview(t)
	i := strings.Index(md, "## 7. What this review did NOT cover")
	if i < 0 {
		t.Fatal("the review has no section `## 7. What this review did NOT cover`: an audit that does not say what it left out claims everything")
	}
	items := 0
	for _, l := range strings.Split(md[i:], "\n")[1:] {
		if strings.HasPrefix(l, "## ") {
			break
		}
		if strings.HasPrefix(strings.TrimSpace(l), "- ") {
			items++
		}
	}
	if items < 8 {
		t.Fatalf("the section lists %d things the review did not cover, want at least 8", items)
	}
}

// THE CONTROLS: a table with each kind of defect is reported for that defect.
func TestFindings_TheJudgeIsRedOnEveryKindOfBadRow(t *testing.T) {
	tests := map[string]bool{"TestReal": true}
	good := []finding{
		{"SR-01", "high", "internal/x", "a thing that was wrong in a way that matters", "FIXED: TestReal"},
		{"SR-02", "low", "internal/y", "another thing that was wrong, but little", "ACCEPTED: the reason is written here at some length so that it is a reason. Owner: the maintainer"},
		{"SR-03", "medium", "a setting of GoTrue", "something about a service we do not run, at length", "ACCEPTED: nothing in this repository can change it. OWNER ACTION. Owner: the owner"},
	}
	if got := judge(good, tests); len(got) != 0 {
		t.Fatalf("the control table is not clean: %v", got)
	}
	bad := map[string]struct {
		mut  func([]finding)
		want string
	}{
		"a gap in the ids":              {func(r []finding) { r[1].ID = "SR-04" }, "want SR-02"},
		"a severity that is not one":    {func(r []finding) { r[0].Severity = "urgent" }, "is not critical, high, medium, low or info"},
		"FIXED with no test":            {func(r []finding) { r[0].Status = "FIXED: yes, it is done" }, "FIXED names no test"},
		"FIXED with a test that is not": {func(r []finding) { r[0].Status = "FIXED: TestNotThere" }, "which does not exist"},
		"ACCEPTED with no owner": {func(r []finding) {
			r[1].Status = "ACCEPTED: the reason is written here at some length so that it is a reason."
		}, "no reason or no `Owner:`"},
		"ACCEPTED with a thin reason": {func(r []finding) { r[1].Status = "ACCEPTED: later. Owner: me" }, "no reason or no `Owner:`"},
		"a high finding that is accepted": {func(r []finding) {
			r[0].Status = "ACCEPTED: the reason is written here at some length so that it is a reason. Owner: me"
		}, "a high finding cannot be accepted"},
		"a medium accepted not as an owner": {func(r []finding) {
			r[2].Status = "ACCEPTED: the reason is written here at some length so that it is a reason. Owner: me"
		}, "only as an OWNER ACTION"},
		"a status that is neither": {func(r []finding) { r[1].Status = "OPEN" }, "neither FIXED: nor ACCEPTED:"},
	}
	for name, c := range bad {
		rows := append([]finding(nil), good...)
		c.mut(rows)
		found := false
		for _, g := range judge(rows, tests) {
			found = found || strings.Contains(g, c.want)
		}
		if !found {
			t.Errorf("%s: the judge reported %v, want it to say %q", name, judge(rows, tests), c.want)
		}
	}
}

// EVERY TEST THE REVIEW NAMES EXISTS, wherever it names one (the findings table is held above; this is the rest of the document: the sections that say which test holds a claim).
func TestReview_EveryTestNamedAnywhereInTheDocumentExists(t *testing.T) {
	md := readReview(t)
	tests := repositoryTests(t)
	names := testName.FindAllString(md, -1)
	if len(names) < 60 {
		t.Fatalf("the review names %d tests: the instrument matched too little", len(names))
	}
	missing := map[string]bool{}
	for _, n := range names {
		if !tests[n] {
			missing[n] = true
		}
	}
	if len(missing) != 0 {
		var list []string
		for n := range missing {
			list = append(list, n)
		}
		sort.Strings(list)
		t.Fatalf("the review names tests that do not exist: %s", strings.Join(list, ", "))
	}
	// the control: a name that is not a test is found missing
	if tests["TestThatDoesNotExistAnywhere"] {
		t.Fatal("control failed: an invented test name exists")
	}
}
