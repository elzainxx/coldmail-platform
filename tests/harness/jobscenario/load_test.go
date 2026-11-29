//go:build harness

package main

import (
	"strings"
	"testing"
)

// THE PURE HALF OF THE LOAD COMMANDS (load_lib.go, load.go): no database and no network, run by the `go` workflow with the other tests of this program (go test -tags harness ./tests/harness/jobscenario). Each
// check is given a consistent fixture, which it must pass, and a corrupted copy, which it must fail naming the cause: a check that cannot go red proves nothing.

const loadUserA = "aaaaaaaa-1111-4111-8111-111111111111"
const loadUserB = "bbbbbbbb-2222-4222-8222-222222222222"

func TestLoadSinkComparison_ControlSeesEveryCorruption(t *testing.T) {
	if p := loadSinkCorruptionIsDetected(); len(p) != 0 {
		t.Fatalf("the sink comparison's own control failed: %s", strings.Join(p, "; "))
	}
}

func TestLoadSinkComparison_NamesTheCause(t *testing.T) {
	facts := func() (loadSendFacts, map[string]int, map[string]sinkRcpt) {
		f := loadSendFacts{Sent: map[string]bool{"a@x.test": true, "b@x.test": true}, Pending: map[string]bool{"a@x.test": true, "b@x.test": true, "c@x.test": true}}
		return f, map[string]int{"a@x.test": 1, "b@x.test": 1}, map[string]sinkRcpt{"a@x.test": {Accepted: 1}, "b@x.test": {Accepted: 1}}
	}
	f, m, r := facts()
	if p := loadCompareSink(f, m, r); len(p) != 0 {
		t.Fatalf("the consistent fixture was judged inconsistent: %v", p)
	}
	for name, tc := range map[string]struct {
		corrupt func(*loadSendFacts, map[string]int, map[string]sinkRcpt)
		want    string
	}{
		"a message lost":     {func(_ *loadSendFacts, m map[string]int, _ map[string]sinkRcpt) { delete(m, "b@x.test") }, "never received"},
		"a duplicate":        {func(_ *loadSendFacts, m map[string]int, _ map[string]sinkRcpt) { m["a@x.test"] = 2 }, "more than once"},
		"a pending row sent": {func(_ *loadSendFacts, m map[string]int, _ map[string]sinkRcpt) { m["c@x.test"] = 1 }, "did not record as sent"},
		"a foreign address":  {func(_ *loadSendFacts, m map[string]int, _ map[string]sinkRcpt) { m["z@y.test"] = 1 }, "no pending row"},
		"a RCPT twice":       {func(_ *loadSendFacts, _ map[string]int, r map[string]sinkRcpt) { r["a@x.test"] = sinkRcpt{Accepted: 2} }, "RCPT TO"},
		"a RCPT refused": {func(_ *loadSendFacts, _ map[string]int, r map[string]sinkRcpt) {
			r["b@x.test"] = sinkRcpt{Accepted: 1, Rejected: 1}
		}, "RCPT TO"},
		"an unsent row": {func(f *loadSendFacts, _ map[string]int, _ map[string]sinkRcpt) { f.NotSent = 3 }, "ended in no `sent` result"},
	} {
		f, m, r := facts()
		tc.corrupt(&f, m, r)
		p := strings.Join(loadCompareSink(f, m, r), " | ")
		if !strings.Contains(p, tc.want) {
			t.Errorf("%s: the comparison said %q, want it to name %q", name, p, tc.want)
		}
	}
	// an empty job is not a pass
	if p := loadCompareSink(loadSendFacts{}, nil, nil); len(p) == 0 {
		t.Errorf("a job with no sent recipient was judged consistent: the comparison holds of an empty set")
	}
}

func TestLoadFairness_BoundFromTheRun(t *testing.T) {
	if p := loadFairControlIsDetected(); len(p) != 0 {
		t.Fatalf("the fairness check's own control failed: %s", strings.Join(p, "; "))
	}
	// the bound is the time the whole module backlog takes at the measured rate, plus the slack
	if got := loadFairBound(1000, 100, 60); got != 70 {
		t.Errorf("the bound of 1000 rows at 100 rows/s with a slack of 60 s is %.1f, want 70", got)
	}
	if got := loadFairBound(1000, 0, 60); got != 60 {
		t.Errorf("with no rate the bound is %.1f, want the slack alone (60): a missing rate is judged separately", got)
	}
	// a job inside its bound passes, one past it is told by name
	rows := []loadFairRow{{Label: "v01", Backlog: 500, Rate: 50, Observed: 15, Bound: loadFairBound(500, 50, 30)}, {Label: "v02", Backlog: 500, Rate: 50, Observed: 400, Bound: loadFairBound(500, 50, 30)}}
	p := loadFairProblems(rows)
	if len(p) != 1 || !strings.HasPrefix(p[0], "v02 took 400 s") {
		t.Errorf("the problems were %v, want exactly one, naming v02", p)
	}
}

func TestLoadSplitJobs(t *testing.T) {
	a, b := "aaaaaaaa-1111-4111-8111-111111111111", "bbbbbbbb-2222-4222-8222-222222222222"
	labels, ids, err := loadSplitJobs("vbig=" + a + ",s01=" + b)
	if err != nil || len(labels) != 2 || labels[1] != "s01" || ids[0] != a {
		t.Fatalf("a good list was read as %v %v %v", labels, ids, err)
	}
	for name, spec := range map[string]string{"empty": "", "no label": "=" + a, "not an id": "x=not-an-id", "twice": "x=" + a + ",x=" + b, "no equals": a} {
		if _, _, err := loadSplitJobs(spec); err == nil {
			t.Errorf("%s: the list %q was accepted", name, spec)
		}
	}
	_, _, urls, err := loadSplitSinkJobs("sbig=" + a + "@http://load-sink-big:8025,s01=" + b + "@http://smtp-ctl:8025/")
	if err != nil || urls[0] != "http://load-sink-big:8025" || urls[1] != "http://smtp-ctl:8025" {
		t.Fatalf("a good sink list was read as %v %v", urls, err)
	}
	if _, _, _, err := loadSplitSinkJobs("sbig=" + a); err == nil {
		t.Errorf("a job with no sink was accepted")
	}
}

func TestLoadOwnsAddress(t *testing.T) {
	for name, tc := range map[string]struct {
		user, addr string
		want       bool
	}{
		"a verification address":           {loadUserA, "lv-aaaaaaaa-000001@d1.example.test", true},
		"a send address":                   {loadUserA, "sj-aaaaaaaa-000001@example.test", true},
		"a malformed line with the mark":   {loadUserA, "@lv-aaaaaaaa-no-local-part-000.example.test", true},
		"a repeat in upper case":           {loadUserA, "LV-AAAAAAAA-000003@D2.EXAMPLE.TEST", true},
		"another user's address":           {loadUserA, "lv-bbbbbbbb-000001@d1.example.test", false},
		"another user's send address":      {loadUserA, "sj-bbbbbbbb-000001@example.test", false},
		"an address with no prefix at all": {loadUserB, "someone@example.test", false},
	} {
		if got := loadOwnsAddress(tc.user, tc.addr); got != tc.want {
			t.Errorf("%s: loadOwnsAddress(%s, %s) = %t, want %t", name, tc.user, tc.addr, got, tc.want)
		}
	}
}

func TestLoadReserveProblems(t *testing.T) {
	good := jobMoney{Reserves: 1, Releases: 1, ReleasedCredits: 400, Reserved: 1000, Charged: 600, Released: 400, UnitCostSum: 600}
	if p := loadReserveProblems(good); len(p) != 0 {
		t.Fatalf("a closed reserve was judged open: %v", p)
	}
	for name, corrupt := range map[string]func(*jobMoney){
		"no reserve":        func(f *jobMoney) { f.Reserves = 0 },
		"a remainder":       func(f *jobMoney) { f.Released = 300 },
		"a charge not made": func(f *jobMoney) { f.UnitCostSum = 599 },
	} {
		f := good
		corrupt(&f)
		if p := loadReserveProblems(f); len(p) == 0 {
			t.Errorf("%s: the reserve was judged closed", name)
		}
	}
	if p := loadUserMoneyProblems(userMoney{Reserved: 0, Available: 900, Granted: 1500, Charges: 600}); len(p) != 0 {
		t.Errorf("a closed balance was judged open: %v", p)
	}
	for name, m := range map[string]userMoney{"still reserved": {Reserved: 5, Available: 895, Granted: 1500, Charges: 600}, "credits lost": {Available: 899, Granted: 1500, Charges: 600}} {
		if p := loadUserMoneyProblems(m); len(p) == 0 {
			t.Errorf("%s: the balance was judged closed", name)
		}
	}
}

func TestLoadPropertyNamesAreUnique(t *testing.T) {
	seen := map[string]bool{}
	n := 0
	for _, list := range [][]string{loadBookOKs, loadSinkOKs, loadCancelOKs, loadFairOKs} {
		for _, name := range list {
			n++
			if name == "" || seen[name] {
				t.Errorf("the property name %q is empty or listed twice", name)
			}
			seen[name] = true
		}
	}
	if n < 20 {
		t.Errorf("the load commands name %d properties, fewer than the 20 the stage requires (the instrument matched too little)", n)
	}
	if loadExpectedStatus("cancel") != "cancelled" || loadExpectedStatus("vbig") != "succeeded" {
		t.Errorf("the expected status of the cancelled job and of the others is wrong")
	}
}
