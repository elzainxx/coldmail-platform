package jobengine_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/coldmail-platform/platform/internal/jobengine"
	"github.com/coldmail-platform/platform/internal/jobs"
)

// Phase 8 chunk A1: a walk of module 1's results listing that was cut off (the step's time ran out, the store failed) is resumed at the page that was not recorded, and the engine's rule that a job is
// believed complete only when the listing it read equals the module's own totals still compares the WHOLE listing. Against the stateful stand-in of module 1 (modules_rig_test.go), whose listing
// pages are 1,000 rows and whose cursor is the ordinal, as the module's is.

// resultCursors are the `cursor` of every request for the listing the stand-in received, in order ("" for the first page).
func resultCursors(rig *m1Rig) []string {
	var out []string
	for _, r := range rig.stub.Requests() {
		if strings.HasSuffix(r.Path, "/results") {
			out = append(out, r.Query.Get("cursor"))
		}
	}
	return out
}

// cutAfter is a callback that records `n` pages and then fails, as a step whose time ran out does.
func cutAfter(n int, into map[string]jobs.ResultItem, boom error) func([]jobs.ResultItem) error {
	pages := 0
	return func(items []jobs.ResultItem) error {
		if pages >= n {
			return boom
		}
		pages++
		for _, it := range items {
			into[it.ItemRef] = it
		}
		return nil
	}
}

func submittedJob(t *testing.T, mod jobengine.Module, n int) (jobs.EngineJob, []jobs.EngineRow) {
	t.Helper()
	rows := jobenginetestRows(n)
	j := jobOf(jobs.ModuleVerify, n)
	res, err := mod.Submit(ctxT(t), j, rows)
	if err != nil {
		t.Fatal(err)
	}
	j.ModuleRef = res.ModuleRef
	return j, rows
}

func TestM1Walk_ACutOffWalkIsResumedAtTheNextPage_AndTheWholeListingIsStillWhatIsCounted(t *testing.T) {
	rig, _, mod := m1Module(t)
	const n = 3500
	j, rows := submittedJob(t, mod, n)
	rig.settleAll(jobenginetestFinals())
	got := map[string]jobs.ResultItem{}
	boom := errors.New("the step's time ran out")
	// the first walk records two pages (2,000 rows) and is cut off on the third
	_, err := mod.Observe(ctxT(t), j, cutAfter(2, got, boom))
	if err != boom { //nolint:errorlint // identity is the property
		t.Fatalf("the cut walk answered %v, want the callback's own error", err)
	}
	if len(got) != 2000 {
		t.Fatalf("the cut walk recorded %d row(s), want the two pages it was given", len(got))
	}
	// the second walk begins where the first was cut off: at the page that was NOT recorded (the third), and reads that and the fourth
	before := len(resultCursors(rig))
	obs, err := mod.Observe(ctxT(t), j, collect(got))
	if err != nil {
		t.Fatal(err)
	}
	cursors := resultCursors(rig)[before:]
	if len(cursors) != 2 || cursors[0] == "" {
		t.Fatalf("the second walk asked for the pages with the cursors %q: want two requests, the first with the cursor of the third page (not page 0)", cursors)
	}
	if len(got) != n || !obs.Complete || obs.Total != n || obs.Terminal != n {
		t.Fatalf("after the second walk %d item(s) are recorded and the observation is %+v: want all %d and complete (the rows of the first walk counted in the listing's total)", len(got), obs, n)
	}
	for i, r := range rows {
		if _, ok := got[r.ID]; !ok {
			t.Fatalf("row %d was never handed over", i)
		}
	}
	// the memory is used ONCE: a third walk starts at page 0 again
	before = len(resultCursors(rig))
	if _, err := mod.Observe(ctxT(t), j, collect(map[string]jobs.ResultItem{})); err != nil {
		t.Fatal(err)
	}
	if c := resultCursors(rig)[before:]; len(c) != 4 || c[0] != "" {
		t.Errorf("the third walk used cursors %q, want four pages from page 0", c)
	}
}

func TestM1Walk_WithNoCutOffEveryWalkStartsAtPageZero_AndAFailedFirstPageRemembersNothing(t *testing.T) {
	rig, _, mod := m1Module(t)
	j, _ := submittedJob(t, mod, 2500)
	rig.settleAll(jobenginetestFinals())
	for i := 0; i < 2; i++ {
		before := len(resultCursors(rig))
		if _, err := mod.Observe(ctxT(t), j, collect(map[string]jobs.ResultItem{})); err != nil {
			t.Fatal(err)
		}
		if c := resultCursors(rig)[before:]; len(c) != 3 || c[0] != "" {
			t.Fatalf("walk %d used the cursors %q, want three pages from page 0", i+1, c)
		}
	}
	// a walk whose callback fails on its FIRST page recorded nothing, so there is nothing to resume: the next walk is from page 0 (the control of the test above)
	if _, err := mod.Observe(ctxT(t), j, cutAfter(0, map[string]jobs.ResultItem{}, errors.New("no"))); err == nil {
		t.Fatal("the callback's failure was swallowed")
	}
	before := len(resultCursors(rig))
	if _, err := mod.Observe(ctxT(t), j, collect(map[string]jobs.ResultItem{})); err != nil {
		t.Fatal(err)
	}
	if c := resultCursors(rig)[before:]; len(c) != 3 || c[0] != "" {
		t.Errorf("after a walk that recorded nothing the next used the cursors %q, want page 0", c)
	}
}

// A row that settles BELOW the cursor after the first walk passed it is not in the resumed walk. The module says the job is complete and the listing the engine has read is one short: it is NEVER believed
// (ErrWait, the rows read stay handed over), and because the memory was used up, the next walk starts at page 0 and finds the row.
func TestM1Walk_ARowThatSettledBelowTheCursorIsNotBelievedComplete_TheNextWalkFindsIt(t *testing.T) {
	rig, reg, mod := m1Module(t)
	const n = 2500
	j, rows := submittedJob(t, mod, n)
	late := rows[5]
	for i, r := range rows {
		if r.ID != late.ID {
			rig.settle(r.ID, jobenginetestFinals()[i%4])
		}
	}
	got := map[string]jobs.ResultItem{}
	boom := errors.New("cut")
	if _, err := mod.Observe(ctxT(t), j, cutAfter(1, got, boom)); err != boom { //nolint:errorlint // identity is the property
		t.Fatalf("the cut walk answered %v", err)
	}
	rig.settle(late.ID, jobenginetestFinals()[0]) // the row below the cursor settles; the job is now complete
	_, err := mod.Observe(ctxT(t), j, collect(got))
	expectWait(t, "a resumed walk that is one row short", err, "contradicts the totals")
	if _, ok := got[late.ID]; ok {
		t.Fatal("the late row was found by a walk that began after it")
	}
	if reg.UnexpectedAnswers() < 1 {
		t.Error("the contradiction was not counted")
	}
	obs, err := mod.Observe(ctxT(t), j, collect(got))
	if err != nil || !obs.Complete || len(got) != n {
		t.Fatalf("the next walk: %d item(s), %+v, %v; want all %d and complete", len(got), obs, err, n)
	}
	if _, ok := got[late.ID]; !ok {
		t.Error("the walk from page 0 did not find the row that settled late")
	}
}

// The paired control of the test above: WITHOUT the memory (a walk never cut off) the same late settlement is found by the first walk. And the module that lists one row too few is not believed with the memory
// either, because the total is the whole listing's.
func TestM1Walk_AListingThatIsShortIsNotBelievedComplete_WithTheMemoryOrWithout(t *testing.T) {
	rig, _, mod := m1Module(t)
	const n = 2500
	j, _ := submittedJob(t, mod, n)
	rig.settleAll(jobenginetestFinals())
	rig.brokenListing.Store(true) // the listing drops its last row
	got := map[string]jobs.ResultItem{}
	_, err := mod.Observe(ctxT(t), j, collect(got))
	expectWait(t, "a short listing from page 0", err, "contradicts the totals")
	boom := errors.New("cut")
	if _, err := mod.Observe(ctxT(t), j, cutAfter(1, map[string]jobs.ResultItem{}, boom)); err != boom { //nolint:errorlint // identity is the property
		t.Fatalf("answered %v", err)
	}
	_, err = mod.Observe(ctxT(t), j, collect(map[string]jobs.ResultItem{}))
	expectWait(t, "a short listing resumed after a cut", err, "contradicts the totals")
	rig.brokenListing.Store(false)
	if obs, err := mod.Observe(ctxT(t), j, collect(map[string]jobs.ResultItem{})); err != nil || !obs.Complete {
		t.Errorf("the honest listing: %+v, %v", obs, err)
	}
}
