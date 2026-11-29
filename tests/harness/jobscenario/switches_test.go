//go:build harness

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// THE SCENARIO PROGRAM'S OWN JUDGEMENT OF THE SWITCHES' ANSWER (switches.go), against the documents the REAL handler produces (testdata/*.json: internal/adminapi's
// TestSwitches_TheAnswerIsExactlyTheDocumentsOfTheHarnessStages makes the handler write exactly these). The first run of stage J9 on the runner got through the engage half and failed after the release: the wait
// wanted the platform to report `observed: serving` for a module that was no longer halted, and the platform leaves `observed` null for a module nothing concerns. Everything the stages read from the platform is
// judged here first, with a paired control for each way it can be wrong. These tests need no database and no Docker; the go workflow runs them (`go test -tags harness ./tests/harness/jobscenario`).

const (
	swAdminID   = "11111111-1111-4111-8111-111111111111"
	swSessionID = "22222222-2222-4222-8222-222222222222"
)

func goldenBody(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatalf("cannot read the golden answer %s (a test that cannot run must fail): %v", name, err)
	}
	return b
}

func goldenRows(t *testing.T, name string) (switchesBody, map[string]moduleRow) {
	t.Helper()
	var b switchesBody
	if err := json.Unmarshal(goldenBody(t, name), &b); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	rows := map[string]moduleRow{}
	for _, r := range b.Modules {
		rows[r.Module] = r
	}
	return b, rows
}

func TestSwitchWaitDone_JudgesTheModuleRowsOfTheRealDocuments(t *testing.T) {
	for _, c := range []struct {
		doc, module string
		halted      bool // what the wait wants
		want        bool
		why         string
	}{
		// idle: nothing is asked of any module, `observed` and `desired` are null, converged is true
		{"switches-idle", "m1", false, true, "a module nothing concerns is not halted, converged and has nothing asked: the released state (the failure of the first run)"},
		{"switches-idle", "m2", false, true, "the same for module 2"},
		{"switches-idle", "m3", false, true, "the same for module 3"},
		{"switches-idle", "m1", true, false, "a module that was never halted is not the halted state"},
		// halted: the platform has read the halting value back from every module
		{"switches-halted", "m1", true, true, "halted, converged, observed accept_and_defer"},
		{"switches-halted", "m2", true, true, "the same for module 2"},
		{"switches-halted", "m3", true, true, "the same for module 3"},
		{"switches-halted", "m1", false, false, "a halted module is not the released state"},
		// restoring: the switch is released and the platform has not finished putting the modules back
		{"switches-restoring", "m1", false, false, "the dial still says the halt (observed accept_and_defer, converged false, desired serving): not put back yet"},
		{"switches-restoring", "m2", false, false, "the dial says serving again but the platform still holds the value (desired serving): the restore is not finished until it is forgotten"},
		{"switches-restoring", "m3", false, true, "a module that held nothing is done"},
		{"switches-restoring", "m1", true, false, "a released module is not the halted state"},
	} {
		_, rows := goldenRows(t, c.doc)
		r, ok := rows[c.module]
		if !ok {
			t.Fatalf("%s has no module %s", c.doc, c.module)
		}
		if got := switchWaitDone(r, c.halted); got != c.want {
			t.Errorf("%s %s, wanting halted=%t: done=%v, want %v (%s)", c.doc, c.module, c.halted, got, c.want, c.why)
		}
	}
}

// THE CONTROL OF THE TABLE: a wait that compared the platform's answer the way the first run did (requiring `observed` to be `serving` after a release) is red on the idle document, and a wait that ignored
// `desired` is green on a document the table says is not done. Each is a different predicate and the same documents must tell it apart from the real one.
func TestSwitchWaitDone_TheDocumentsCanTellTheFirstRunsWaitFromTheRightOne(t *testing.T) {
	firstRun := func(r moduleRow) bool {
		return !r.Halted && r.Converged && r.Observed != nil && *r.Observed == "serving" && (r.Desired == nil || *r.Desired == "serving")
	}
	_, idle := goldenRows(t, "switches-idle")
	if firstRun(idle["m1"]) {
		t.Fatal("the first run's wait accepts the idle document: this control would not have caught the failure")
	}
	if !switchWaitDone(idle["m1"], false) {
		t.Fatal("the right wait does not accept the idle document")
	}
	_, restoring := goldenRows(t, "switches-restoring")
	ignoresDesired := func(r moduleRow) bool { return !r.Halted && r.Converged }
	if !ignoresDesired(restoring["m2"]) || switchWaitDone(restoring["m2"], false) {
		t.Error("a wait that ignores `desired` must be green on a restore that is not finished, and the right one must not be")
	}
	ignoresConverged := func(r moduleRow) bool { return !r.Halted && r.Desired == nil }
	if ignoresConverged(restoring["m1"]) {
		t.Error("control: module 1 is being restored and has a desired value: a wait on `desired` alone must not be green on it")
	}
}

func TestParseHalted_IsABooleanAndNothingElse(t *testing.T) {
	for in, want := range map[string]bool{"true": true, "false": false, "1": true, "0": false, "TRUE": true, "False": false, "t": true, "f": false} {
		if got, err := parseHalted(in); err != nil || got != want {
			t.Errorf("parseHalted(%q) = %v, %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "yes", "no", "2", "-1", "halted", " true", "on"} {
		if _, err := parseHalted(in); err == nil {
			t.Errorf("parseHalted(%q) was accepted: a value that is not a boolean must never read as 'not halted'", in)
		}
	}
}

func TestContract_AcceptsTheRealDocumentsAndRefusesTheOnesThatContradictThemselves(t *testing.T) {
	for _, name := range []string{"switches-idle", "switches-halted", "switches-restoring"} {
		b, _ := goldenRows(t, name)
		if p := b.contract(); len(p) != 0 {
			t.Errorf("%s: the contract reports %v", name, p)
		}
	}
	b, _ := goldenRows(t, "switches-halted")
	bad := b
	bad.Modules = append([]moduleRow(nil), b.Modules...)
	bad.Modules[0].Halted = false // the panic is engaged and module 1 says it is not halted
	if p := bad.contract(); len(p) == 0 || !strings.Contains(strings.Join(p, ";"), "module m1 says halted=false") {
		t.Errorf("a module that contradicts the switches was accepted: %v", p)
	}
	b, _ = goldenRows(t, "switches-halted")
	bad = b
	bad.Modules = append([]moduleRow(nil), b.Modules...)
	bad.Modules[1].Desired = nil
	if p := bad.contract(); len(p) == 0 {
		t.Error("a halted module with no desired value was accepted")
	}
}

// switchesServer answers GET /v1/admin/switches with the documents in order (the last repeats) and counts the calls; every other path is a 404.
func switchesServer(t *testing.T, docs ...string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	bodies := make([][]byte, len(docs))
	for i, d := range docs {
		bodies[i] = goldenBody(t, d)
	}
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/admin/switches" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.NotFound(w, r)
			return
		}
		i := int(n.Add(1)) - 1
		if i >= len(bodies) {
			i = len(bodies) - 1
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(bodies[i])
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func swEnv(t *testing.T) {
	t.Helper()
	t.Setenv("JOBS_JWT_SECRET", strings.Repeat("s", 48))
	t.Setenv("JOBS_JWT_ISSUER", "https://login.example.test/auth/v1")
}

func runSwitchWait(t *testing.T, srv *httptest.Server, module, halted, timeout string) (string, error) {
	t.Helper()
	swEnv(t)
	var out bytes.Buffer
	old := stdout
	stdout = &out
	defer func() { stdout = old }()
	err := cmdSwitchWait([]string{"--api", srv.URL, "--admin", swAdminID, "--session", swSessionID, "--module", module, "--halted", halted, "--timeout", timeout, "--poll-ms", "100"})
	return out.String(), err
}

// THE FAILURE OF THE FIRST RUN, END TO END through the command the stages call: the platform answers `halted:false, desired:null, observed:null, converged:true` and the wait for "not halted" must PASS at once;
// the same answer must FAIL the wait for "halted" with a message that prints the wanted value as a boolean (`wanted halted=true`), never as a number.
func TestCmdSwitchWait_AgainstTheDocumentsOfTheRealAPI(t *testing.T) {
	srv, calls := switchesServer(t, "switches-idle")
	for _, flag := range []string{"false", "0"} {
		out, err := runSwitchWait(t, srv, "m1", flag, "5")
		if err != nil || !strings.Contains(out, `"fact":"switch_waited"`) || !strings.Contains(out, `"halted":false`) {
			t.Errorf("--halted %s on the released state: %v, %q (it must pass and print halted as a boolean)", flag, err, out)
		}
	}
	if calls.Load() != 2 {
		t.Errorf("the released state needed %d reads, want one for each wait", calls.Load())
	}
	_, err := runSwitchWait(t, srv, "m2", "true", "1")
	if err == nil || !strings.Contains(err.Error(), "module m2 is halted=false, desired null, observed null, converged=true (wanted halted=true)") {
		t.Errorf("the wait for a halt on the released state: %v, want the failure to say `wanted halted=true`", err)
	}
	// THE CONTROL: the halted document passes the wait for a halt and fails the wait for a release
	hs, _ := switchesServer(t, "switches-halted")
	if out, err := runSwitchWait(t, hs, "m3", "true", "5"); err != nil || !strings.Contains(out, `"halted":true`) || !strings.Contains(out, `"observed":"accept_and_defer"`) {
		t.Errorf("--halted true on the halted state: %v, %q", err, out)
	}
	if _, err := runSwitchWait(t, hs, "m3", "false", "1"); err == nil || !strings.Contains(err.Error(), "(wanted halted=false)") {
		t.Errorf("--halted false on the halted state: %v", err)
	}
}

// A release is waited through its states: the restore pending, then done.
func TestCmdSwitchWait_WaitsThroughTheRestoreAndStopsWhenTheModuleIsPutBack(t *testing.T) {
	srv, calls := switchesServer(t, "switches-halted", "switches-restoring", "switches-restoring", "switches-idle")
	out, err := runSwitchWait(t, srv, "m1", "false", "10")
	if err != nil || !strings.Contains(out, `"fact":"switch_waited"`) {
		t.Fatalf("the wait through the restore: %v %q", err, out)
	}
	if calls.Load() != 4 {
		t.Errorf("the wait returned after %d reads, want 4: it must not accept the states before the platform has finished (halted, restoring, restoring)", calls.Load())
	}
}

func TestCmdSwitchWait_RefusesWhatItCannotJudge(t *testing.T) {
	srv, calls := switchesServer(t, "switches-idle")
	swEnv(t)
	for name, args := range map[string][]string{
		"no --halted":     {"--module", "m1"},
		"--halted yes":    {"--module", "m1", "--halted", "yes"},
		"--halted 2":      {"--module", "m1", "--halted", "2"},
		"no module":       {"--halted", "true"},
		"a fourth module": {"--module", "m4", "--halted", "true"},
	} {
		full := append([]string{"--api", srv.URL, "--admin", swAdminID, "--session", swSessionID, "--timeout", "1"}, args...)
		err := cmdSwitchWait(full)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if f, ok := err.(*failure); !ok || f.code != exitUsage {
			t.Errorf("%s: %v, want a usage error", name, err)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("a usage error read the platform %d time(s)", calls.Load())
	}
}

func TestSnapshot_FlattensANullAsADashAndABooleanAsZeroOrOne(t *testing.T) {
	b, _ := goldenRows(t, "switches-idle")
	s := b.snapshot()
	for k, want := range map[string]string{"panic": "0", "m1_halted": "0", "m1_desired": "-", "m1_observed": "-", "m1_converged": "1"} {
		if got, ok := s.get(k); !ok || got != want {
			t.Errorf("%s = %q (%v), want %q (the conditions of the stages are written on these)", k, got, ok, want)
		}
	}
}
