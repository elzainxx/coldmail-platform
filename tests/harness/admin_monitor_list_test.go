//go:build harness

package harness

import (
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/jobs"
)

// Phase 7 C6, the monitoring half: every user's jobs, live and filterable, one job's metadata and history. Real Postgres, the real stores. The properties:
//
//	ListIsEveryUsersJobs...      the page is the keyset (created_at, id) newest first, walked to the end it holds every job exactly once, even when several jobs share one created_at; every filter narrows
//	                             to exactly what the database says matches; the address filter takes a fragment literally (% and _ are no wildcards); a metadata read writes NO audit row
//	AFilterThatIsNotOne...       every malformed argument is a ValidationError naming the field, before anything is read
//	TheCountsAreBounded...       a job of 10,001 results is listed with its count stopped at the cap and said so, and read exactly in the detail
//	GetJob...                    the results by outcome agree with the database, and the events name the administrator behind an admin move

func amoIDs(js []admin.JobSummary) []string {
	out := make([]string, len(js))
	for i, j := range js {
		out[i] = j.ID
	}
	sort.Strings(out)
	return out
}

func amoSorted(ids ...string) []string {
	out := append([]string(nil), ids...)
	sort.Strings(out)
	return out
}

func TestAdminMonitor_ListIsEveryUsersJobsPagedByTheKeysetAndNarrowedByEveryFilter(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	A, B, C := mnyUserA, mnyUserB, mnyUserC
	jA, _ := e.confirmed(A, "m2", 3)
	jB, _ := e.confirmed(B, "m1", 4)
	jC, _ := e.confirmed(C, "m3", 2)
	dA := e.create(A, "m1", 2)              // a draft of A on module 1
	pB, _ := e.previewed(B, "m2", 2)        // a previewed job of B on module 2
	jobWalkTo(t, e.admin, jB.ID, "running") // B's verification is running

	// THE KEYSET, with ties: three jobs share one created_at, so the order between them is the id's. (No role may write created_at; the triggers are off for the one statement.)
	e.exec("ALTER TABLE platform.jobs DISABLE TRIGGER USER")
	e.exec("UPDATE platform.jobs SET created_at = '2026-01-01T00:00:00Z' WHERE id IN ($1, $2, $3)", jA.ID, jB.ID, jC.ID)
	e.exec("ALTER TABLE platform.jobs ENABLE TRIGGER USER")
	want := e.rows("SELECT id::text FROM platform.jobs ORDER BY created_at DESC, id DESC")
	if len(want) != 5 {
		t.Fatalf("the fixture holds %d jobs, want 5", len(want))
	}
	before := e.auditCount()

	for _, size := range []int{1, 2, 5, 200} {
		var got []string
		cursor, pages := "", 0
		for {
			page, next, err := e.admins.ListJobs(ctx, mnyAdminA, admin.JobFilter{}, cursor, size)
			if err != nil {
				t.Fatalf("ListJobs(limit %d): %v", size, err)
			}
			pages++
			if len(page) > size {
				t.Fatalf("a page of %d jobs for limit %d", len(page), size)
			}
			for _, j := range page {
				got = append(got, j.ID)
			}
			if next == "" {
				break
			}
			if len(page) != size {
				t.Fatalf("a short page (%d of %d) has a next cursor: the walk would skip jobs", len(page), size)
			}
			cursor = next
			if pages > 10 {
				t.Fatalf("the walk at limit %d does not end", size)
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("limit %d: the walk returned\n  %v\nwant (created_at, id descending)\n  %v", size, got, want)
		}
	}

	// every field of a row, from the database and from the frozen preview
	all, _, err := e.admins.ListJobs(ctx, mnyAdminA, admin.JobFilter{}, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]admin.JobSummary{}
	for _, j := range all {
		byID[j.ID] = j
	}
	if j := byID[jA.ID]; j.UserID != A || j.UserEmail != "money-a@example.test" || j.Module != "m2" || j.Kind != "send" || j.Status != "confirmed" || j.Counts.Rows != 3 || j.Counts.Units != 3 ||
		j.Counts.Results != 0 || j.Counts.ResultsCapped || j.ConfirmedAt == nil || j.FinishedAt != nil || j.StartedAt != nil || j.PausedFrom != "" {
		t.Errorf("job A: %+v", j)
	}
	if j := byID[jB.ID]; j.Module != "m1" || j.Kind != "verify" || j.Status != "running" || j.StartedAt == nil || j.Counts.Rows != 4 {
		t.Errorf("job B: %+v", j)
	}
	if j := byID[dA.ID]; j.Status != "draft" || j.Counts.Rows != 0 || j.Counts.Units != 0 || j.ConfirmedAt != nil {
		t.Errorf("the draft has no preview yet: %+v", j)
	}
	if j := byID[jC.ID]; j.Module != "m3" || j.Kind != "send" || j.UserEmail != "money-c@example.test" {
		t.Errorf("job C: %+v", j)
	}

	// every filter is exactly what the database says matches (the control of each: the unfiltered list holds more)
	for name, c := range map[string]struct {
		f    admin.JobFilter
		want []string
	}{
		"a user":                   {admin.JobFilter{UserID: A}, amoSorted(jA.ID, dA.ID)},
		"a module":                 {admin.JobFilter{Module: "m1"}, amoSorted(jB.ID, dA.ID)},
		"a status":                 {admin.JobFilter{Status: "confirmed"}, amoSorted(jA.ID, jC.ID)},
		"another status":           {admin.JobFilter{Status: "draft"}, amoSorted(dA.ID)},
		"a third status":           {admin.JobFilter{Status: "previewed"}, amoSorted(pB.ID)},
		"the active ones":          {admin.JobFilter{Status: "active"}, amoSorted(jB.ID)},
		"an address fragment":      {admin.JobFilter{Q: "money-a"}, amoSorted(jA.ID, dA.ID)},
		"the fragment in capitals": {admin.JobFilter{Q: "  MONEY-A  "}, amoSorted(jA.ID, dA.ID)},
		"a fragment of the domain": {admin.JobFilter{Q: "@example.test"}, amoSorted(jA.ID, jB.ID, jC.ID, dA.ID, pB.ID)},
		"a percent sign":           {admin.JobFilter{Q: "%"}, nil},
		"an underscore":            {admin.JobFilter{Q: "money_a"}, nil}, // the address has a hyphen there: _ is no wildcard
		"two filters":              {admin.JobFilter{UserID: B, Module: "m2"}, amoSorted(pB.ID)},
		"two that exclude":         {admin.JobFilter{UserID: A, Module: "m3"}, nil},
	} {
		got, _, err := e.admins.ListJobs(ctx, mnyAdminA, c.f, "", 200)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if g := amoIDs(got); !reflect.DeepEqual(g, c.want) && !(len(g) == 0 && len(c.want) == 0) {
			t.Errorf("%s: got %v, want %v", name, g, c.want)
		}
	}
	if got, _, _ := e.admins.ListJobs(ctx, mnyAdminA, admin.JobFilter{}, "", 200); len(got) != 5 {
		t.Errorf("the control: the unfiltered list holds %d jobs, want 5", len(got))
	}

	// a metadata read writes no audit row
	if after := e.auditCount(); after != before {
		t.Fatalf("the monitoring list wrote %d audit row(s): a job's metadata is not content", after-before)
	}
}

func TestAdminMonitor_AFilterThatIsNotOneIsAValidationErrorNamingTheFieldBeforeAnythingIsRead(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	badCursor := base64.RawURLEncoding.EncodeToString([]byte(`{"t":"yesterday","id":"nope"}`))
	for name, c := range map[string]struct {
		f      admin.JobFilter
		cursor string
		limit  int
		field  string
	}{
		"a user id that is no uuid":   {admin.JobFilter{UserID: "not-a-uuid"}, "", 0, "user_id"},
		"an upper-case user id":       {admin.JobFilter{UserID: strings.ToUpper(mnyUserA)}, "", 0, "user_id"},
		"an unknown module":           {admin.JobFilter{Module: "m9"}, "", 0, "module"},
		"an unknown status":           {admin.JobFilter{Status: "banana"}, "", 0, "status"},
		"a fragment that is too long": {admin.JobFilter{Q: strings.Repeat("a", 255)}, "", 0, "q"},
		"a fragment with a NUL":       {admin.JobFilter{Q: "a\x00b"}, "", 0, "q"},
		"a cursor that is not base64": {admin.JobFilter{}, "***", 0, "cursor"},
		"a cursor of nothing real":    {admin.JobFilter{}, badCursor, 0, "cursor"},
		"a limit of 201":              {admin.JobFilter{}, "", 201, "limit"},
		"a negative limit":            {admin.JobFilter{}, "", -1, "limit"},
	} {
		_, _, err := e.admins.ListJobs(ctx, mnyAdminA, c.f, c.cursor, c.limit)
		var ve *admin.ValidationError
		if !errors.As(err, &ve) || ve.Field != c.field {
			t.Errorf("%s: got %v, want a ValidationError for %q", name, err, c.field)
		}
	}
	// the control: the same call with nothing wrong in it is served
	if _, _, err := e.admins.ListJobs(ctx, mnyAdminA, admin.JobFilter{Module: "m1", Status: "active", Q: "a"}, "", 200); err != nil {
		t.Errorf("the control: %v", err)
	}
}

func TestAdminMonitor_GetJobCountsTheResultsByOutcomeAndNamesTheAdministratorBehindAMove(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	A := mnyUserA
	e.fund(A, "m2", 100)
	in := append(jbsAddrs(5, "g"), jobs.RowIn{Email: "not-an-address"}, jobs.RowIn{Email: ""}, jobs.RowIn{Email: "G00001@EXAMPLE.TEST"})
	j := e.createRows(A, "m2", in)
	e.confirm(A, j.ID, e.preview(A, j.ID).Fingerprint)

	oracle := func() map[string]int64 { // the database's own count of the job's results by outcome word
		out := map[string]int64{}
		for _, r := range e.rows("SELECT module_state, count(*) FROM platform.job_results WHERE job_id = $1 GROUP BY module_state", j.ID) {
			var st string
			var n int64
			if _, err := fmt.Sscanf(strings.Replace(r, "|", " ", 1), "%s %d", &st, &n); err != nil {
				t.Fatalf("cannot read %q: %v", r, err)
			}
			out[st] = n
		}
		return out
	}
	d, err := e.admins.GetJob(ctx, mnyAdminA, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := oracle(); len(want) == 0 || !reflect.DeepEqual(d.Counts.ByState, want) || d.Counts.Results != 3 || d.Counts.Charged != 0 || d.Counts.ResultsCapped {
		t.Fatalf("before the cancel: by state %v results %d charged %d capped %v, the database says %v", d.Counts.ByState, d.Counts.Results, d.Counts.Charged, d.Counts.ResultsCapped, want)
	}
	if d.Counts.Rows != 8 || d.Counts.Units != 5 || d.Status != "confirmed" || d.UserEmail != "money-a@example.test" {
		t.Errorf("the job: %+v", d.JobSummary)
	}
	if len(d.Events) < 2 || d.EventsTruncated || d.Events[0].Kind != "created" {
		t.Fatalf("the history of a confirmed job: %+v", d.Events)
	}
	for _, ev := range d.Events {
		if ev.ActingAdminID != "" || ev.ActingAdminName != "" {
			t.Errorf("an event of the owner's names an administrator: %+v", ev)
		}
	}

	// an administrator cancels: five more results (the platform's own `cancelled`), and the event names the administrator
	if _, err := e.acting.Cancel(ctx, mnyAdminB, j.ID, "monitoring test"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	d, err = e.admins.GetJob(ctx, mnyAdminA, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := oracle(); !reflect.DeepEqual(d.Counts.ByState, want) || d.Counts.ByState["cancelled"] != 5 || d.Counts.Results != 8 || d.Status != "cancelled" || d.FinishedAt == nil {
		t.Errorf("after the cancel: by state %v results %d status %s (the database says %v)", d.Counts.ByState, d.Counts.Results, d.Status, want)
	}
	last := d.Events[len(d.Events)-1]
	if last.Kind != "transition" || last.FromStatus != "confirmed" || last.ToStatus != "cancelled" || last.ActorKind != "admin" || last.ActingAdminID != mnyAdminB || last.ActingAdminName != "Money Admin B" {
		t.Errorf("the last event: %+v, want the admin's cancel naming Money Admin B", last)
	}
	if strings.Contains(last.Reason, "monitoring test") {
		t.Errorf("the administrator's reason is in the job's own history, which the customer reads: %q", last.Reason)
	}
	// the control: the same detail of a job that does not exist, of a malformed id, and of another job
	if _, err := e.admins.GetJob(ctx, mnyAdminA, mnyNobody); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("an unknown job: %v", err)
	}
	if _, err := e.admins.GetJob(ctx, mnyAdminA, "'; DROP TABLE platform.jobs; --"); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("a malformed id: %v", err)
	}
}

func TestAdminMonitor_TheCountsAreBoundedAndSayWhenTheyStoppedAtTheCap(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	A := mnyUserA
	n := admin.ListResultsCap + 1
	e.fund(A, "m1", int64(n)+10)
	j := e.createRows(A, "m1", jbsAddrs(n, "b"))
	e.confirm(A, j.ID, e.preview(A, j.ID).Fingerprint)
	small := e.create(mnyUserB, "m1", 2)
	// a cancel writes one result per row: the job now holds more results than the list counts
	if _, err := e.acting.Cancel(ctx, mnyAdminA, j.ID, "a large job for the bounded counts"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if got := e.int("SELECT count(*) FROM platform.job_results WHERE job_id = $1", j.ID); got != int64(n) {
		t.Fatalf("the fixture holds %d results, want %d", got, n)
	}
	page, _, err := e.admins.ListJobs(ctx, mnyAdminA, admin.JobFilter{UserID: A}, "", 10)
	if err != nil || len(page) != 1 {
		t.Fatalf("ListJobs: %v %d", err, len(page))
	}
	if c := page[0].Counts; c.Results != admin.ListResultsCap || !c.ResultsCapped || c.Rows != int64(n) || c.ByState != nil {
		t.Errorf("the list counts %+v, want the count stopped at the cap (%d), said so, rows %d and no breakdown", c, admin.ListResultsCap, n)
	}
	// the control: a job under the cap is counted exactly and says it was not capped
	other, _, err := e.admins.ListJobs(ctx, mnyAdminA, admin.JobFilter{UserID: mnyUserB}, "", 10)
	if err != nil || len(other) != 1 || other[0].ID != small.ID || other[0].Counts.Results != 0 || other[0].Counts.ResultsCapped {
		t.Errorf("a small job: %+v %v", other, err)
	}
	// the detail reads it exactly (the detail's cap is the default longest list)
	d, err := e.admins.GetJob(ctx, mnyAdminA, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Counts.Results != int64(n) || d.Counts.ResultsCapped || d.Counts.ByState["cancelled"] != int64(n) {
		t.Errorf("the detail counts %+v, want all %d results exactly, by outcome", d.Counts, n)
	}
}
