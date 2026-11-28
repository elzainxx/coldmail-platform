//go:build harness

package harness

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/jobs"
)

// Phase 7 C6, the content views (decision 11), the security-critical half. Real Postgres, the real stores. The properties:
//
//	TheAuditRowIsFirst...      for each of the three views: the audit row is the first statement that can touch content (the statements the pool ran are recorded, and none before the insert names a content
//	                           table or column); when the database REFUSES the audit row (a trigger a superuser made) the answer is ErrAuditUnavailable, NO content byte is in the returned value, no statement
//	                           ran after the failed insert but the rollback, and no audit row exists. The control: the same calls without the trigger return the content and write exactly one row.
//	EveryContentMethod...      exactly one content_view row per call, a page of items is one row, a metadata read writes none, the row names the admin, the job, the owner and the fixed reason, and its details
//	                           hold no address, no template and no message
//	AfterTheWindow...          a cleared job answers open:false with no content and is audited all the same; the outcomes stay readable; a message cleared page by page, or after the mark, is never returned
//	WhatIsNotThere...          an unknown job, an ordinal with no message and a job with no template: not found (no row) or open:false (one row), as decided

// amoViewCalls are the three content views over one job, each as a function of the store under test.
func amoViewCalls(e *amoEnv, st *admin.Store, job string) []struct {
	name   string
	action string
	call   func() (any, error)
} {
	ctx := testCtx(e.t)
	return []struct {
		name   string
		action string
		call   func() (any, error)
	}{
		{"JobItems", "content.items", func() (any, error) { return st.JobItems(ctx, mnyAdminA, job, "", 50) }},
		{"JobContent", "content.template", func() (any, error) { return st.JobContent(ctx, mnyAdminA, job) }},
		{"JobMessage", "content.message", func() (any, error) { return st.JobMessage(ctx, mnyAdminA, job, 1) }},
	}
}

func amoIndexOf(stmts []string, f func(string) bool) int {
	for i, s := range stmts {
		if f(s) {
			return i
		}
	}
	return -1
}

func TestAdminContent_TheAuditRowIsTheFirstStatementThatCanTouchContentAndWhenItFailsNoContentIsReadOrReturned(t *testing.T) {
	e := newAmoEnv(t)
	A := mnyUserA
	rows := []jobs.RowIn{
		{Email: "ada@leak.example", Fields: map[string]string{"first_name": "Ada"}},
		{Email: "bob@leak.example", Fields: map[string]string{"first_name": "Bob"}},
		{Email: "cy@leak.example", Fields: map[string]string{"first_name": "Cy"}},
	}
	j := e.sendJob(A, rows)
	tr := &amoTracer{}
	st := e.tracedStore(tr)
	isAudit := func(s string) bool { return strings.Contains(strings.ToLower(s), "insert into platform.admin_audit") }
	isAdminCheck := func(s string) bool { return strings.Contains(strings.ToLower(s), "from platform.admins") }

	for _, v := range amoViewCalls(e, st, j.ID) {
		t.Run(v.name, func(t *testing.T) {
			e := e.at(t)
			// ---- the control: the audit row is allowed, the content comes back, one row was written ----
			n := e.auditCount()
			tr.reset()
			got, err := v.call()
			if err != nil {
				t.Fatalf("control: %v", err)
			}
			dump := amoDump(got)
			if !strings.Contains(dump, "leak.example") && amoMarkerIn(dump) == "" {
				t.Fatalf("control: the returned value holds none of the content the property is about (%s): a test that cannot see content proves nothing", dump)
			}
			stmts := tr.all()
			ia, ic := amoIndexOf(stmts, isAudit), amoIndexOf(stmts, isAdminCheck)
			if ia < 0 || ic < 0 || ic > ia {
				t.Fatalf("control: the statements run were %q: want the administrator's check, then the audit insert", stmts)
			}
			if between := stmts[ic+1 : ia]; len(between) != 1 || !strings.Contains(strings.ToLower(between[0]), "select user_id::text from platform.jobs") {
				t.Fatalf("control: between the administrator's check and the audit insert there ran %q, want only the owner lookup (a job's owner is metadata)", between)
			}
			for i, s := range stmts[:ia+1] {
				if amoReadsContent(s) {
					t.Errorf("control: statement %d, before the audit insert, reads content: %q", i, s)
				}
			}
			reads := 0
			for _, s := range stmts[ia+1:] {
				if amoReadsContent(s) {
					reads++
				}
			}
			if reads == 0 {
				t.Errorf("control: no statement after the audit insert reads content (%q): the instrument cannot see a read", stmts[ia+1:])
			}
			if e.auditCount() != n+1 {
				t.Fatalf("control: the audit log grew by %d, want exactly 1", e.auditCount()-n)
			}
			a := e.requireOneAudit("control", v.action, j.ID)
			if a.EntryType != "content_view" || a.Admin != mnyAdminA || a.TargetType != "job" || a.TargetUser != A || a.Reason != "monitoring view" {
				t.Errorf("control: the audit row is %+v", a)
			}

			// ---- the property: the database refuses the audit row ----
			e.refuseAudits()
			defer e.allowAudits()
			n = e.auditCount()
			tr.reset()
			got, err = v.call()
			if !errors.Is(err, admin.ErrAuditUnavailable) {
				t.Fatalf("with the audit refused the call returned %v, want ErrAuditUnavailable", err)
			}
			if dump := amoDump(got); strings.Contains(dump, "leak.example") || amoMarkerIn(dump) != "" || !isZero(got) {
				t.Errorf("with the audit refused the call RETURNED CONTENT: %s", dump)
			}
			stmts = tr.all()
			ia = amoIndexOf(stmts, isAudit)
			if ia < 0 {
				t.Fatalf("the audit insert never ran: %q", stmts)
			}
			for i, s := range stmts[:ia+1] {
				if amoReadsContent(s) {
					t.Errorf("statement %d, before the refused audit insert, reads content: %q", i, s)
				}
			}
			for _, s := range stmts[ia+1:] {
				if !strings.EqualFold(strings.TrimSpace(s), "rollback") {
					t.Errorf("a statement ran after the refused audit insert: %q (only the rollback may)", s)
				}
			}
			if e.auditCount() != n {
				t.Errorf("a refused audit row exists all the same (%d -> %d)", n, e.auditCount())
			}
		})
	}
}

// isZero says whether a value of one of the answers is its zero value (nothing was returned).
func isZero(v any) bool { return reflect.ValueOf(v).IsZero() }

func TestAdminContent_EveryContentMethodWritesExactlyOneContentViewRowAndAMetadataReadWritesNone(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	A := mnyUserA
	rows := append(jbsAddrs(117, "c"), jobs.RowIn{Email: "not-an-address"}, jobs.RowIn{Email: ""}, jobs.RowIn{Email: "C00001@EXAMPLE.TEST"})
	j := e.sendJob(A, rows)
	base := e.auditCount()

	// metadata: no row
	if _, _, err := e.admins.ListJobs(ctx, mnyAdminA, admin.JobFilter{}, "", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := e.admins.GetJob(ctx, mnyAdminA, j.ID); err != nil {
		t.Fatal(err)
	}
	if e.auditCount() != base {
		t.Fatalf("the monitoring wrote %d audit row(s): a job's metadata is not content", e.auditCount()-base)
	}

	// the items: 120 rows in pages of 50 are THREE audit rows, one per page, each naming the page asked for
	var got []string
	cursor := ""
	for page := 1; ; page++ {
		before := e.auditCount()
		p, err := e.admins.JobItems(ctx, mnyAdminA, j.ID, cursor, 50)
		if err != nil {
			t.Fatalf("JobItems page %d: %v", page, err)
		}
		if e.auditCount() != before+1 {
			t.Fatalf("page %d wrote %d audit rows, want exactly 1", page, e.auditCount()-before)
		}
		for _, it := range p.Items {
			got = append(got, fmt.Sprintf("%d|%s|%s", it.Ordinal, it.Email, it.Outcome))
		}
		if p.NextCursor == "" {
			if page != 3 || len(p.Items) != 20 {
				t.Fatalf("the last page is page %d with %d items, want page 3 with 20", page, len(p.Items))
			}
			break
		}
		if len(p.Items) != 50 {
			t.Fatalf("a page of %d items has a next cursor", len(p.Items))
		}
		cursor = p.NextCursor
		if page > 5 {
			t.Fatal("the walk does not end")
		}
	}
	want := e.rows(`SELECT w.ordinal, COALESCE(r.email, w.email_norm, w.email_raw), COALESCE(r.module_state, w.state) FROM platform.job_rows w
		LEFT JOIN platform.job_results r ON r.job_id = w.job_id AND r.item_ref = w.id WHERE w.job_id = $1 ORDER BY w.ordinal`, j.ID)
	if !reflect.DeepEqual(got, want) || len(got) != 120 {
		t.Fatalf("the walk of the items returned %d items that differ from what the database holds (first difference below)\n  got  %v\n  want %v", len(got), got[:min(len(got), 3)], want[:min(len(want), 3)])
	}
	if !strings.HasPrefix(got[117], "118|not-an-address|malformed") || !strings.HasPrefix(got[119], "120|c00001@example.test|duplicate") || !strings.HasSuffix(got[0], "|pending") {
		t.Errorf("the outcomes: %q %q %q", got[0], got[117], got[119])
	}
	items := e.auditRows("action = 'content.items' AND target_id = $1", j.ID)
	if len(items) != 3 {
		t.Fatalf("%d content.items rows, want 3 (one per page)", len(items))
	}
	for i, after := range []int{0, 50, 100} {
		if !e.boolQ(fmt.Sprintf(`SELECT details = '{"job_id": "%s", "after_ordinal": %d, "limit": 50}'::jsonb FROM platform.admin_audit WHERE id = %d`, j.ID, after, items[i].ID)) {
			t.Errorf("the details of page %d are %s, want the job, the cursor's ordinal %d and the limit", i+1, items[i].Details, after)
		}
	}

	// the template, and one message
	if _, err := e.admins.JobContent(ctx, mnyAdminA, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.admins.JobMessage(ctx, mnyAdminA, j.ID, 3); err != nil {
		t.Fatal(err)
	}
	tpl := e.requireOneAudit("the template", "content.template", j.ID)
	msg := e.requireOneAudit("the message", "content.message", j.ID)
	if !e.boolQ(`SELECT details = '{"job_id": "`+j.ID+`"}'::jsonb FROM platform.admin_audit WHERE id = `+fmt.Sprint(tpl.ID)) ||
		!e.boolQ(`SELECT details = '{"job_id": "`+j.ID+`", "ordinal": 3}'::jsonb FROM platform.admin_audit WHERE id = `+fmt.Sprint(msg.ID)) {
		t.Errorf("the details: template %s, message %s", tpl.Details, msg.Details)
	}
	if n := e.auditCount() - base; n != 5 {
		t.Fatalf("the five content views wrote %d rows, want 5", n)
	}
	// every one is a content view of the job's owner by the administrator, for the fixed reason, and holds no address, template or message
	for _, a := range e.auditRows("entry_type = 'content_view'") {
		if a.Admin != mnyAdminA || a.TargetType != "job" || a.TargetID != j.ID || a.TargetUser != A || a.Reason != "monitoring view" || !strings.HasPrefix(a.Action, "content.") {
			t.Errorf("a content view row: %+v", a)
		}
		if strings.Contains(a.Details, "@") || strings.Contains(a.Details, "example") || amoMarkerIn(a.Details) != "" || strings.Contains(a.Reason, "@") {
			t.Errorf("the row holds content: %+v", a)
		}
	}
	if e.int("SELECT count(*) FROM platform.admin_audit WHERE entry_type <> 'content_view'") != 0 {
		t.Error("a view wrote a row that is not a content view")
	}
}

// ageEnd makes an ended job old by the database's clock (no role may write finished_at: the lifecycle guard is off for the one statement, as the retention tests do).
func (e *amoEnv) ageEnd(job string, by time.Duration) {
	e.t.Helper()
	e.exec("ALTER TABLE platform.jobs DISABLE TRIGGER jobs_transition_guard")
	tag := e.exec("UPDATE platform.jobs SET finished_at = now() - make_interval(secs => $2::float8) WHERE id = $1::uuid AND status IN ('succeeded', 'failed', 'cancelled', 'expired')", job, by.Seconds())
	e.exec("ALTER TABLE platform.jobs ENABLE TRIGGER jobs_transition_guard")
	if tag.RowsAffected() != 1 {
		e.t.Fatalf("could not age the end of job %s: %d rows (it has not ended)", job, tag.RowsAffected())
	}
}

func TestAdminContent_AfterTheWindowTheContentIsGoneTheViewIsStillAuditedAndTheOutcomesStay(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	A := mnyUserA
	rows := []jobs.RowIn{
		{Email: "ada@leak.example", Fields: map[string]string{"first_name": "Ada"}},
		{Email: "bob@leak.example", Fields: map[string]string{"first_name": "Bob", "city": "Oslo"}},
		{Email: "cy@leak.example", Fields: map[string]string{"first_name": "Cy"}},
	}
	j := e.sendJob(A, rows)

	// ---- inside the window ----
	c, err := e.admins.JobContent(ctx, mnyAdminA, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Open || !c.HasTemplate || c.Template == nil || *c.Template != (admin.TemplateView{Subject: "AMO-SUBJECT-7c1d", HTML: "<p>AMO-HTML-7c1d</p>", Text: "AMO-TEXT-7c1d"}) ||
		!reflect.DeepEqual(c.MergeFields, []string{"city", "first_name"}) || c.FinishedAt != nil || c.ClearedAt != nil {
		t.Fatalf("the template inside the window: %+v", c)
	}
	m, err := e.admins.JobMessage(ctx, mnyAdminA, j.ID, 2)
	if err != nil || !m.Open || m.Subject != "AMO-SUBJECT-7c1d" || m.HTML != "<p>AMO-HTML-7c1d</p>" || m.Text != "AMO-TEXT-7c1d" {
		t.Fatalf("the message inside the window: %+v %v", m, err)
	}

	// ---- the job ends, becomes old, and the retention clears it ----
	jobEnd(t, e.admin, j.ID)
	e.ageEnd(j.ID, 2*time.Hour)
	res, err := e.jobs.ClearRetainedContent(ctx, time.Hour, 0, 0)
	if err != nil || res.Cleared != 1 {
		t.Fatalf("ClearRetainedContent: %+v %v", res, err)
	}
	n := e.auditCount()

	c, err = e.admins.JobContent(ctx, mnyAdminA, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Open || c.Template != nil || !c.HasTemplate || c.ClearedAt == nil || c.FinishedAt == nil || !reflect.DeepEqual(c.MergeFields, []string{"city", "first_name"}) {
		t.Errorf("the template after the window: %+v (open false, no template, the merge field names kept)", c)
	}
	m, err = e.admins.JobMessage(ctx, mnyAdminA, j.ID, 2)
	if err != nil || m.Open || m.Subject != "" || m.HTML != "" || m.Text != "" {
		t.Errorf("the message after the window: %+v %v, want open false and nothing else", m, err)
	}
	// the outcomes are kept for ever, and the view of them is audited like any
	page, err := e.admins.JobItems(ctx, mnyAdminA, j.ID, "", 50)
	if err != nil || len(page.Items) != 3 || page.Items[1].Email != "bob@leak.example" {
		t.Errorf("the items after the window: %+v %v", page, err)
	}
	if got := e.auditCount() - n; got != 3 {
		t.Errorf("the three views after the window wrote %d audit rows, want 3 (an out-of-window view is audited: the administrator asked to look)", got)
	}
	for _, a := range []string{"content.template", "content.message", "content.items"} {
		if rows := e.auditRows("action = $1 AND target_id = $2", a, j.ID); len(rows) < 1 || (a != "content.items" && len(rows) != 2) {
			t.Errorf("%s rows for the job: %d", a, len(rows))
		}
	}

	// the strict path: the job is marked cleared, and an item that holds real content again is STILL not returned (the three texts are not even selected)
	e.exec("UPDATE public.job_items SET rendered_subject = 'AMO-SUBJECT-7c1d', rendered_body = 'AMO-HTML-7c1d', rendered_text = 'AMO-TEXT-7c1d' WHERE campaign_id = $1", j.ID)
	m, err = e.admins.JobMessage(ctx, mnyAdminA, j.ID, 1)
	if err != nil || m.Open || amoMarkerIn(amoDump(m)) != "" {
		t.Errorf("a cleared job returned a message that held content again: %+v %v", m, err)
	}

	// ---- a job cleared page by page whose mark has not been set yet: the placeholders are not a message ----
	j2 := e.sendJob(mnyUserB, rows)
	e.exec(`UPDATE public.job_items SET rendered_subject = '[removed]', rendered_body = '[removed]', rendered_text = NULL, unsubscribe_url = NULL
		WHERE id = (SELECT id FROM platform.job_rows WHERE job_id = $1 AND ordinal = 1)`, j2.ID)
	m, err = e.admins.JobMessage(ctx, mnyAdminA, j2.ID, 1)
	if err != nil || m.Open || amoMarkerIn(amoDump(m)) != "" {
		t.Errorf("a message already cleared, in a job not yet marked: %+v %v", m, err)
	}
	// the controls: the next message of the same job is real, and a real message with no plain-text part is still a message
	m, err = e.admins.JobMessage(ctx, mnyAdminA, j2.ID, 2)
	if err != nil || !m.Open || m.Subject != "AMO-SUBJECT-7c1d" {
		t.Errorf("control: a message of the job not yet cleared: %+v %v", m, err)
	}
	e.exec(`UPDATE public.job_items SET rendered_text = NULL WHERE id = (SELECT id FROM platform.job_rows WHERE job_id = $1 AND ordinal = 3)`, j2.ID)
	m, err = e.admins.JobMessage(ctx, mnyAdminA, j2.ID, 3)
	if err != nil || !m.Open || m.Text != "" || m.HTML != "<p>AMO-HTML-7c1d</p>" {
		t.Errorf("control: a message with no plain-text part: %+v %v", m, err)
	}
}

func TestAdminContent_WhatIsNotThereIsNotFoundWithoutARowAndATemplatelessJobIsClosedWithOne(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	A, B := mnyUserA, mnyUserB
	rows := append(jbsAddrs(3, "n"), jobs.RowIn{Email: "not-an-address"})
	j := e.sendJob(A, rows)
	v := e.create(B, "m1", 2) // a verify job: it has rows and no template, and no message was ever rendered for it
	n := e.auditCount()

	notFound := []struct {
		name string
		call func() error
	}{
		{"an unknown job's items", func() error { _, err := e.admins.JobItems(ctx, mnyAdminA, mnyNobody, "", 10); return err }},
		{"an unknown job's template", func() error { _, err := e.admins.JobContent(ctx, mnyAdminA, mnyNobody); return err }},
		{"an unknown job's message", func() error { _, err := e.admins.JobMessage(ctx, mnyAdminA, mnyNobody, 1); return err }},
		{"a malformed job id", func() error {
			_, err := e.admins.JobContent(ctx, mnyAdminA, "'; DROP TABLE platform.admin_audit; --")
			return err
		}},
		{"ordinal 0", func() error { _, err := e.admins.JobMessage(ctx, mnyAdminA, j.ID, 0); return err }},
		{"a negative ordinal", func() error { _, err := e.admins.JobMessage(ctx, mnyAdminA, j.ID, -4); return err }},
		{"an ordinal past the list (the audit row was written first and is rolled back with the rest)", func() error { _, err := e.admins.JobMessage(ctx, mnyAdminA, j.ID, 99); return err }},
		{"a malformed row, which never had a message", func() error { _, err := e.admins.JobMessage(ctx, mnyAdminA, j.ID, 4); return err }},
		{"a message of a verify job", func() error { _, err := e.admins.JobMessage(ctx, mnyAdminA, v.ID, 1); return err }},
	}
	for _, c := range notFound {
		if err := c.call(); !errors.Is(err, admin.ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", c.name, err)
		}
	}
	if e.auditCount() != n {
		t.Fatalf("a view that showed nothing left %d audit row(s)", e.auditCount()-n)
	}
	// the arguments that are not arguments are validation errors, and write nothing either
	for name, call := range map[string]func() error{
		"a cursor that is not one":    func() error { _, err := e.admins.JobItems(ctx, mnyAdminA, j.ID, "***", 10); return err },
		"a cursor of the wrong shape": func() error { _, err := e.admins.JobItems(ctx, mnyAdminA, j.ID, "bm90LW9yZGluYWw", 10); return err },
		"a limit of 0 over the cap":   func() error { _, err := e.admins.JobItems(ctx, mnyAdminA, j.ID, "", 201); return err },
	} {
		var ve *admin.ValidationError
		if err := call(); !errors.As(err, &ve) {
			t.Errorf("%s: %v, want a ValidationError", name, err)
		}
	}
	if e.auditCount() != n {
		t.Fatal("a refused argument wrote an audit row")
	}

	// the controls: the same job's real views are served, and a verify job's template view is open:false with its own row
	if _, err := e.admins.JobMessage(ctx, mnyAdminA, j.ID, 1); err != nil {
		t.Errorf("control: %v", err)
	}
	c, err := e.admins.JobContent(ctx, mnyAdminA, v.ID)
	if err != nil || c.Open || c.HasTemplate || c.Template != nil || len(c.MergeFields) != 0 {
		t.Errorf("a verify job's template view: %+v %v, want closed, with no template", c, err)
	}
	page, err := e.admins.JobItems(ctx, mnyAdminA, v.ID, "", 10)
	if err != nil || len(page.Items) != 2 {
		t.Errorf("a verify job's items: %+v %v", page, err)
	}
	if got := e.auditCount() - n; got != 3 {
		t.Errorf("the three views that did show something wrote %d rows, want 3", got)
	}
}
