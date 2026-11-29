package switches

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// THE POLICY (plan.go) AS A TABLE: every row is what the platform does about one module from the state of the switches and what its dial says. Each decision that matters has a row that differs from it in
// exactly the one thing that matters (the paired control), so a policy that ignores that thing fails here.

func TestDecide_TheWholePolicy(t *testing.T) {
	serving := func(src string) Observation { return Observation{Value: ServingValue, Source: src} }
	for _, c := range []struct {
		name    string
		module  string
		engaged bool
		prior   *Prior
		obs     Observation
		want    Decision
	}{
		// engaged
		{"m2 serving: record what it holds, push the halt", M2, true, nil, serving(SourceNone),
			Decision{Desired: HaltValue, Push: HaltValue, RecordPrior: &Prior{Value: "serving", Source: "none"}}},
		{"m1 serving from its environment: the prior says env", M1, true, nil, serving(SourceEnv),
			Decision{Desired: HaltValue, Push: HaltValue, RecordPrior: &Prior{Value: "serving", Source: "env"}}},
		{"m1 serving as an operator's override: the prior says override", M1, true, nil, serving(SourceOverride),
			Decision{Desired: HaltValue, Push: HaltValue, RecordPrior: &Prior{Value: "serving", Source: "override"}}},
		{"a prior already held is never overwritten (a second switch, a second pass, a restart)", M2, true, &Prior{Value: "serving", Source: "none"}, serving(SourceNone),
			Decision{Desired: HaltValue, Push: HaltValue}},
		{"a dial an operator moved back by hand while engaged is pushed again, with the old prior kept", M3, true, &Prior{Value: "serving", Source: "none"}, serving(SourceNone),
			Decision{Desired: HaltValue, Push: HaltValue}},
		{"already accept_and_defer: converged, nothing to do", M2, true, nil, Observation{Value: "accept_and_defer", Source: SourceNone},
			Decision{Desired: HaltValue, Converged: true}},
		{"a stricter rung of modules 2 and 3 is the operator's and is never loosened (stopped)", M2, true, nil, Observation{Value: "stopped", Source: SourceNone},
			Decision{Desired: HaltValue, Converged: true}},
		{"a stricter rung of modules 2 and 3 (refuse_new)", M3, true, nil, Observation{Value: "refuse_new", Source: SourceNone},
			Decision{Desired: HaltValue, Converged: true}},
		{"a stricter rung of module 1 (reject)", M1, true, nil, Observation{Value: "reject", Source: SourceOverride},
			Decision{Desired: HaltValue, Converged: true}},
		{"a word the dial does not have halts nothing the platform can trust: pushed, and the prior says serving", M2, true, nil, Observation{Value: "stoped", Source: SourceNone},
			Decision{Desired: HaltValue, Push: HaltValue, RecordPrior: &Prior{Value: "serving", Source: "none"}}},
		{"a source the platform does not know is recorded as none", M1, true, nil, Observation{Value: "serving", Source: "mystery"},
			Decision{Desired: HaltValue, Push: HaltValue, RecordPrior: &Prior{Value: "serving", Source: "none"}}},
		// "reject" is module 1's word: for module 2 it is not on the ladder and halts nothing the platform can trust
		{"module 1's reject means nothing to module 2", M2, true, nil, Observation{Value: "reject", Source: SourceNone},
			Decision{Desired: HaltValue, Push: HaltValue, RecordPrior: &Prior{Value: "serving", Source: "none"}}},
		// not engaged
		{"nothing engaged and no prior: nothing is asked", M2, false, nil, serving(SourceNone), Decision{Converged: true}},
		{"nothing engaged, no prior, a dial an operator set to accept_and_defer by hand: left alone", M2, false, nil, Observation{Value: "accept_and_defer", Source: SourceNone}, Decision{Converged: true}},
		{"released: the prior is put back (a stored value)", M2, false, &Prior{Value: "serving", Source: "none"}, Observation{Value: "accept_and_defer", Source: SourceNone},
			Decision{Desired: "serving", Push: "serving", ForgetAfter: true}},
		{"released: module 1's environment value is back by clearing the override", M1, false, &Prior{Value: "serving", Source: "env"}, Observation{Value: "accept_and_defer", Source: SourceOverride},
			Decision{Desired: "serving", Clear: true, ForgetAfter: true}},
		{"released: module 1's prior was an override: it is set again", M1, false, &Prior{Value: "serving", Source: "override"}, Observation{Value: "accept_and_defer", Source: SourceOverride},
			Decision{Desired: "serving", Push: "serving", ForgetAfter: true}},
		{"released, but somebody has put it back by hand: nothing to do, forget the prior", M2, false, &Prior{Value: "serving", Source: "none"}, serving(SourceNone),
			Decision{Converged: true, ForgetPrior: true}},
		{"released, but an operator made it stricter by hand: left as it is", M2, false, &Prior{Value: "serving", Source: "none"}, Observation{Value: "stopped", Source: SourceNone},
			Decision{Converged: true, ForgetPrior: true}},
	} {
		got := Decide(c.module, c.engaged, c.prior, c.obs)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n  got  %+v (prior %+v)\n  want %+v (prior %+v)", c.name, got, got.RecordPrior, c.want, c.want.RecordPrior)
		}
	}
}

// THE CONTROL OF THE TABLE: the table compares whole decisions, so a policy that pushes where it should not, or keeps what it should forget, is a different value and is reported. This proves the comparison can fail.
func TestDecide_TheComparisonOfTheTableCanFail(t *testing.T) {
	right := Decide(M2, true, nil, Observation{Value: "stopped", Source: SourceNone})
	wrong := right
	wrong.Push = HaltValue // the policy of a platform that loosens a stricter rung
	if reflect.DeepEqual(right, wrong) {
		t.Fatal("two different decisions compare equal: the table could not see a policy that pushes over the operator's stricter rung")
	}
	if !right.Converged || right.Push != "" || right.RecordPrior != nil {
		t.Errorf("a stricter rung was not left alone: %+v", right)
	}
}

func TestSeverity_TheLaddersOfTheModules(t *testing.T) {
	for _, c := range []struct {
		module, value string
		want          int
	}{
		{M1, "serving", 0}, {M1, "accept_and_defer", 1}, {M1, "reject", 2}, {M1, "refuse_new", -1}, {M1, "stopped", -1},
		{M2, "serving", 0}, {M2, "accept_and_defer", 1}, {M2, "refuse_new", 2}, {M2, "stopped", 3}, {M2, "reject", -1},
		{M3, "serving", 0}, {M3, "accept_and_defer", 1}, {M3, "refuse_new", 2}, {M3, "stopped", 3}, {M3, "reject", -1}, {M3, "", -1},
	} {
		if got := Severity(c.module, c.value); got != c.want {
			t.Errorf("Severity(%s, %q) = %d, want %d", c.module, c.value, got, c.want)
		}
	}
	if DialKey(M1) != "frontdoor_mode" || DialKey(M2) != "dispatch_mode" || DialKey(M3) != "dispatch_mode" {
		t.Errorf("the dials are %s, %s, %s: module 1's is frontdoor_mode and modules 2 and 3's dispatch_mode (their operator documents)", DialKey(M1), DialKey(M2), DialKey(M3))
	}
}

func TestRestored_IsTheLoopsOwnJudgementOfAReadBack(t *testing.T) {
	for _, c := range []struct {
		prior Prior
		obs   Observation
		want  bool
	}{
		{Prior{"serving", SourceNone}, Observation{Value: "serving"}, true},
		{Prior{"serving", SourceNone}, Observation{Value: "accept_and_defer"}, false},
		{Prior{"serving", SourceEnv}, Observation{Value: "serving", Source: SourceEnv}, true},
		{Prior{"serving", SourceEnv}, Observation{Value: "serving", Source: SourceOverride}, false}, // the override is still there, whatever it says
		{Prior{"serving", SourceOverride}, Observation{Value: "serving", Source: SourceOverride}, true},
	} {
		if got := Restored(c.prior, c.obs); got != c.want {
			t.Errorf("Restored(%+v, %+v) = %v, want %v", c.prior, c.obs, got, c.want)
		}
	}
}

// THE DATABASE'S VOCABULARY IS THE CODE'S: the CHECK of platform.switches.prior (platform_0025) names the words of each module's dial, and Severity holds the same words. A rung added to one and not the other
// would make a prior the table refuses (so the platform could not record what it is about to overwrite) or a halt the platform does not recognise.
func TestSeverity_MatchesTheVocabularyOfTheMigrationsCheck(t *testing.T) {
	b, err := os.ReadFile("../../db/migrations/platform_0025_switches.up.sql")
	if err != nil {
		t.Fatalf("cannot read the migration (a test that cannot run must fail): %v", err)
	}
	sql := string(b)
	words := func(re string) []string {
		m := regexp.MustCompile(re).FindStringSubmatch(sql)
		if m == nil {
			t.Fatalf("the migration has no match for %s: the instrument matched nothing", re)
		}
		var out []string
		for _, w := range strings.Split(m[1], ",") {
			out = append(out, strings.Trim(strings.TrimSpace(w), "'"))
		}
		sort.Strings(out)
		return out
	}
	for _, c := range []struct {
		module string
		re     string
	}{
		{M1, `name = 'kill_m1' AND prior ->> 'value' IN \(([^)]*)\)`},
		{M2, `name IN \('kill_m2', 'kill_m3'\) AND prior ->> 'value' IN \(([^)]*)\)`},
	} {
		want := append([]string(nil), severities(c.module)...)
		sort.Strings(want)
		if got := words(c.re); !reflect.DeepEqual(got, want) {
			t.Errorf("module %s: the migration's CHECK allows %v, the code's ladder is %v", c.module, got, want)
		}
	}
	// the sources
	if got := words(`prior ->> 'source' IN \(([^)]*)\)`); !reflect.DeepEqual(got, []string{SourceEnv, SourceNone, SourceOverride}) {
		t.Errorf("the migration allows the sources %v, the code has env, none and override", got)
	}
}
