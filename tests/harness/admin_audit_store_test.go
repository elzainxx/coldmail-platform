//go:build harness

package harness

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/admin"
)

// The audit log of the admin store against a real PostgreSQL, as platform_app: the search (every filter alone and together, the joins to the admin and to the user, newest first, keyset paging), the export (its own
// row is committed first, then the log is read a page at a time, nothing is streamed when the row cannot be written, an admin disabled mid-way is cut off at the next page) and the proof that no role the platform
// uses can change or delete a row.

// auditFixture writes a mixture of actions by two administrators about two users, and a content view, and returns the users.
func (e *aduEnv) auditFixture() (U, V string) {
	e.t.Helper()
	ctx := testCtx(e.t)
	U, V = e.user("audit-u@x.example.test"), e.user("audit-v@x.example.test")
	must := func(err error) {
		e.t.Helper()
		if err != nil {
			e.t.Fatal(err)
		}
	}
	_, err := e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: U, Module: "m1", Amount: 100, Reason: "fixture grant to U"})
	must(err)
	_, err = e.st.SetUserActive(ctx, mnyAdminA, V, false, "fixture disable of V")
	must(err)
	_, err = e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_own", 2, "fixture price")
	must(err)
	_, err = e.st.GrantCredits(ctx, mnyAdminB, admin.CreditReq{UserID: V, Module: "m2", Amount: 50, Reason: "fixture grant to V"})
	must(err)
	_, err = e.st.AdjustCredits(ctx, mnyAdminB, admin.CreditReq{UserID: U, Module: "m1", Amount: 30, Reason: "fixture adjustment of U"})
	must(err)
	until := time.Now().Add(48 * time.Hour)
	_, err = e.st.EnableM3(ctx, mnyAdminB, U, &until, "fixture module 3 for U")
	must(err)
	e.exec(`INSERT INTO platform.admin_audit (admin_id, entry_type, action, target_type, target_id, target_user_id, reason, details)
		VALUES ($1, 'content_view', 'content.items', 'job', 'fixture-job', $2, 'monitoring view', '{"limit": 50}')`, mnyAdminB, U)
	return U, V
}

func TestAdminAudit_SearchFiltersJoinsAndPagesTheLog(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	U, V := e.auditFixture()
	nameOf := map[string]string{mnyAdminA: "Money Admin A", mnyAdminB: "Money Admin B"}
	emailOf := map[string]string{U: "audit-u@x.example.test", V: "audit-v@x.example.test"}

	dbIDs := func(where string, args ...any) []int64 {
		t.Helper()
		rows, err := e.admin.Query(ctx, "SELECT id FROM platform.admin_audit WHERE "+where+" ORDER BY id DESC", args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			out = append(out, id)
		}
		return out
	}
	search := func(f admin.AuditFilter, limit int) []admin.AuditEntry {
		t.Helper()
		var out []admin.AuditEntry
		cursor := ""
		for n := 0; n < 50; n++ {
			es, next, err := e.st.SearchAudit(ctx, mnyAdminA, f, cursor, limit)
			if err != nil {
				t.Fatalf("SearchAudit(%+v, %d): %v", f, limit, err)
			}
			out = append(out, es...)
			if next == "" {
				return out
			}
			if len(es) != limit {
				t.Fatalf("a page of %d rows has a next cursor (limit %d)", len(es), limit)
			}
			cursor = next
		}
		t.Fatal("the walk does not end")
		return nil
	}
	ids := func(es []admin.AuditEntry) []int64 {
		var out []int64
		for _, x := range es {
			out = append(out, x.ID)
		}
		return out
	}

	all := search(admin.AuditFilter{}, 200)
	if want := dbIDs("true"); len(all) != 7 || !reflect.DeepEqual(ids(all), want) { // 6 actions (the adjustment's is the trigger's) and one content view
		t.Fatalf("the unfiltered log is %v, want the %d rows %v, newest first", ids(all), len(want), want)
	}
	// the joins: the admin's name on every row, the user's address on every row about a user, null on the one about none
	for _, x := range all {
		if x.Admin.DisplayName != nameOf[x.Admin.ID] || x.Admin.DisplayName == "" {
			t.Errorf("row %d names the admin %+v", x.ID, x.Admin)
		}
		if x.Action == "unit_cost.update" {
			if x.TargetUser != nil {
				t.Errorf("a row about no user has a target_user %+v", x.TargetUser)
			}
		} else if x.TargetUser == nil || x.TargetUser.Email != emailOf[x.TargetUser.ID] || emailOf[x.TargetUser.ID] == "" {
			t.Errorf("row %d (%s) names the user %+v", x.ID, x.Action, x.TargetUser)
		}
		var d map[string]any
		if err := json.Unmarshal(x.Details, &d); err != nil {
			t.Errorf("row %d: the details are not a JSON object: %s", x.ID, x.Details)
		}
		if x.Reason == "" || x.CreatedAt.IsZero() || x.TargetType == "" || x.TargetID == "" {
			t.Errorf("row %d is %+v", x.ID, x)
		}
	}

	// every filter alone and together, each equal to what the database says
	for name, c := range map[string]struct {
		f     admin.AuditFilter
		where string
		args  []any
	}{
		"an admin":                    {admin.AuditFilter{AdminID: mnyAdminA}, "admin_id = $1", []any{mnyAdminA}},
		"the other admin":             {admin.AuditFilter{AdminID: mnyAdminB}, "admin_id = $1", []any{mnyAdminB}},
		"an admin in capitals":        {admin.AuditFilter{AdminID: strings.ToUpper(mnyAdminA)}, "admin_id = $1", []any{mnyAdminA}},
		"a user":                      {admin.AuditFilter{UserID: U}, "target_user_id = $1", []any{U}},
		"the other user":              {admin.AuditFilter{UserID: V}, "target_user_id = $1", []any{V}},
		"an action":                   {admin.AuditFilter{Action: "credits.grant"}, "action = $1", []any{"credits.grant"}},
		"an action nobody took":       {admin.AuditFilter{Action: "no.such_action"}, "action = $1", []any{"no.such_action"}},
		"the adjustment's action":     {admin.AuditFilter{Action: "ledger.adjustment"}, "action = $1", []any{"ledger.adjustment"}},
		"content views":               {admin.AuditFilter{EntryType: "content_view"}, "entry_type = $1", []any{"content_view"}},
		"actions":                     {admin.AuditFilter{EntryType: "action"}, "entry_type = $1", []any{"action"}},
		"admin and user":              {admin.AuditFilter{AdminID: mnyAdminB, UserID: U}, "admin_id = $1 AND target_user_id = $2", []any{mnyAdminB, U}},
		"admin, user and action":      {admin.AuditFilter{AdminID: mnyAdminB, UserID: U, Action: "m3.enable"}, "admin_id = $1 AND target_user_id = $2 AND action = $3", []any{mnyAdminB, U, "m3.enable"}},
		"a combination that is empty": {admin.AuditFilter{AdminID: mnyAdminA, EntryType: "content_view"}, "admin_id = $1 AND entry_type = $2", []any{mnyAdminA, "content_view"}},
	} {
		got, want := ids(search(c.f, 200)), dbIDs(c.where, c.args...)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("filter %s: got %v, want %v", name, got, want)
		}
	}
	// the filters are not no-ops (a filter that returned everything would pass the equalities above only if the database agreed): the single-admin and single-user lists are proper subsets
	if a, b, u := len(search(admin.AuditFilter{AdminID: mnyAdminA}, 200)), len(search(admin.AuditFilter{AdminID: mnyAdminB}, 200)), len(search(admin.AuditFilter{UserID: U}, 200)); a == 0 || b == 0 || a >= len(all) || b >= len(all) || u == 0 || u >= len(all) {
		t.Fatalf("the fixture's filters are not selective: admin A %d, admin B %d, user U %d of %d", a, b, u, len(all))
	}
	for _, x := range search(admin.AuditFilter{UserID: U}, 200) { // the cross-user pair: a user's rows are about that user
		if x.TargetUser == nil || x.TargetUser.ID != U {
			t.Errorf("a row about another user is in the rows about U: %+v", x)
		}
	}

	// the window: from is inclusive, to is exclusive, by the rows' own instants
	for _, x := range all {
		if n := e.int("SELECT count(*) FROM platform.admin_audit WHERE created_at = $1", x.CreatedAt); n != 1 {
			t.Fatalf("fixture: %d rows share the instant of row %d, so a window cannot be told apart", n, x.ID)
		}
	}
	mid, oldest, newest := all[3], all[len(all)-1], all[0]
	from, to := mid.CreatedAt, newest.CreatedAt
	got := search(admin.AuditFilter{From: &from, To: &to}, 200)
	if want := dbIDs("created_at >= $1 AND created_at < $2", from, to); !reflect.DeepEqual(ids(got), want) || len(got) == 0 {
		t.Errorf("the window from %v to %v: got %v, want %v", from, to, ids(got), want)
	}
	if has := aduContainsID(ids(got), mid.ID); !has {
		t.Errorf("from is inclusive: the row at exactly from (%d) is missing", mid.ID)
	}
	if has := aduContainsID(ids(got), newest.ID); has {
		t.Errorf("to is exclusive: the row at exactly to (%d) is in the window", newest.ID)
	}
	if got := search(admin.AuditFilter{From: &from}, 200); len(got) != 4 { // mid and the three after it
		t.Errorf("from alone found %d rows, want 4", len(got))
	}
	if got := search(admin.AuditFilter{To: &oldest.CreatedAt}, 200); len(got) != 0 {
		t.Errorf("a window that ends at the oldest row found %d rows", len(got))
	}
	// a window of the whole log, from before it to after it
	before, after := oldest.CreatedAt.Add(-time.Hour), newest.CreatedAt.Add(time.Hour)
	if got := search(admin.AuditFilter{From: &before, To: &after}, 200); len(got) != len(all) {
		t.Errorf("the whole-log window found %d of %d rows", len(got), len(all))
	}

	// paging: every limit walks the same list
	for _, limit := range []int{1, 2, 3, 7} {
		if got := ids(search(admin.AuditFilter{}, limit)); !reflect.DeepEqual(got, ids(all)) {
			t.Errorf("limit %d walked %v, want %v", limit, got, ids(all))
		}
	}
	// the admin's name survives the admin's disabling (the history names them for ever)
	e.disableAdmin(mnyAdminB)
	for _, x := range search(admin.AuditFilter{AdminID: mnyAdminB}, 200) {
		if x.Admin.DisplayName != "Money Admin B" {
			t.Errorf("a disabled admin's row names %+v", x.Admin)
		}
	}

	// what is refused
	worldBefore := e.world()
	for name, f := range map[string]admin.AuditFilter{
		"an admin id that is no uuid": {AdminID: "ann"},
		"a user id that is no uuid":   {UserID: "1 OR 1=1"},
		"an action with SQL in it":    {Action: "x' OR '1'='1"},
		"an unknown entry type":       {EntryType: "everything"},
		"a window that ends first":    {From: &to, To: &from},
	} {
		_, _, err := e.st.SearchAudit(ctx, mnyAdminA, f, "", 10)
		var ve *admin.ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%s: err = %v, want a ValidationError", name, err)
		}
	}
	for _, cur := range []string{"!!!", base64.RawURLEncoding.EncodeToString([]byte("x")), base64.RawURLEncoding.EncodeToString([]byte("0")), base64.RawURLEncoding.EncodeToString([]byte("1|2"))} {
		_, _, err := e.st.SearchAudit(ctx, mnyAdminA, admin.AuditFilter{}, cur, 10)
		e.requireInvalid("the cursor "+cur, err, "cursor", worldBefore)
	}
	_, _, err := e.st.SearchAudit(ctx, mnyAdminA, admin.AuditFilter{}, "", 0)
	e.requireInvalid("a limit of 0", err, "limit", worldBefore)
	// a search is a read: it writes nothing (the log did not grow)
	if e.world() != worldBefore {
		t.Fatal("searching the audit log changed the world")
	}
}

func aduContainsID(ids []int64, id int64) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func TestAdminAudit_ExportRecordsItselfFirstAndStreamsEveryMatchingRowAPageAtATime(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	e.auditFixture()
	// 1200 rows of one action: more than two pages of the export
	e.exec(`INSERT INTO platform.admin_audit (admin_id, entry_type, action, target_type, target_id, reason)
		SELECT $1, 'action', 'test.bulk', 'bulk', g::text, 'bulk row ' || g::text FROM generate_series(1, 1200) g`, mnyAdminA)
	wantBulk := e.rows("SELECT id::text FROM platform.admin_audit WHERE action = 'test.bulk' ORDER BY id DESC")
	if len(wantBulk) != 1200 {
		t.Fatalf("fixture: %d bulk rows", len(wantBulk))
	}
	openTx := func() int64 {
		return e.int(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND usename = 'platform_app' AND state LIKE 'idle in transaction%'`)
	}

	exportRows := func() int64 { return e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'audit.export'") }
	var (
		got       []string
		firstSeen = true
		inFirst   string
		openInFn  int64
	)
	if exportRows() != 0 {
		t.Fatal("fixture: an export row exists already")
	}
	err := e.st.ExportAudit(ctx, mnyAdminA, admin.AuditFilter{Action: "test.bulk"}, func(x admin.AuditEntry) error {
		if firstSeen { // the export's own row is ALREADY committed when the first row is produced, and no transaction is open while a row is handed on
			firstSeen = false
			inFirst = e.str(`SELECT count(*)::text || '|' || min(admin_id::text) || '|' || min(reason) || '|' || min(target_type) || '|' || min(target_id) || '|' || min(details::text) FROM platform.admin_audit WHERE action = 'audit.export'`)
			openInFn = openTx()
		}
		got = append(got, fmt.Sprint(x.ID))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "1|" + mnyAdminA + "|audit export|audit_log|export|" + `{"action": "test.bulk"}`; inFirst != want {
		t.Errorf("when the first row was produced the export row was %q, want %q (written and committed first, naming the admin and the filter)", inFirst, want)
	}
	if openInFn != 0 {
		t.Errorf("%d transaction(s) were open on the platform's pool while a row was handed to the client", openInFn)
	}
	if !reflect.DeepEqual(got, wantBulk) {
		t.Fatalf("the export streamed %d rows (first %v), want the 1200 bulk rows newest first with none skipped or repeated across the pages", len(got), aduFirstN(got, 3))
	}
	if exportRows() != 1 {
		t.Fatalf("%d export rows after one export, want 1", exportRows())
	}

	// an export with no filter contains the log INCLUDING its own row and the one of the export before it
	var actions []string
	if err := e.st.ExportAudit(ctx, mnyAdminB, admin.AuditFilter{}, func(x admin.AuditEntry) error {
		if x.Action == "audit.export" {
			actions = append(actions, x.Admin.DisplayName)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(actions)
	if !reflect.DeepEqual(actions, []string{"Money Admin A", "Money Admin B"}) {
		t.Errorf("the second export holds the export rows of %v, want the first export's (admin A) and its own (admin B)", actions)
	}
	if exportRows() != 2 {
		t.Fatalf("%d export rows after two exports, want 2", exportRows())
	}

	// the export stops when the one it writes to goes away, with that error, and the call it was making was the last
	stop := errors.New("the client went away")
	calls := 0
	if err := e.st.ExportAudit(ctx, mnyAdminA, admin.AuditFilter{Action: "test.bulk"}, func(admin.AuditEntry) error {
		calls++
		if calls == 3 {
			return stop
		}
		return nil
	}); !errors.Is(err, stop) || calls != 3 {
		t.Fatalf("an export whose reader failed at row 3: err %v after %d rows", err, calls)
	}
	if exportRows() != 3 {
		t.Errorf("a stopped export is still an export: %d rows, want 3", exportRows())
	}

	// an administrator disabled WHILE the export runs is cut off at the next page: one page (500 rows) was already read, no more is handed over
	delivered := 0
	err = e.st.ExportAudit(ctx, mnyAdminB, admin.AuditFilter{Action: "test.bulk"}, func(admin.AuditEntry) error {
		if delivered == 0 {
			e.disableAdmin(mnyAdminB)
		}
		delivered++
		return nil
	})
	if !errors.Is(err, admin.ErrNotAdmin) || delivered != 500 {
		t.Fatalf("an export that outlived its administrator: err %v after %d rows, want ErrNotAdmin after exactly one page of 500", err, delivered)
	}

	// what is refused writes no export row and streams nothing
	before := e.world()
	called := 0
	count := func(admin.AuditEntry) error { called++; return nil }
	err = e.st.ExportAudit(ctx, mnyAdminB, admin.AuditFilter{}, count) // B is disabled now
	e.requireRefused("an export by a disabled administrator", err, admin.ErrNotAdmin, before)
	err = e.st.ExportAudit(ctx, mnyUserA, admin.AuditFilter{}, count)
	e.requireRefused("an export by a plain user", err, admin.ErrNotAdmin, before)
	err = e.st.ExportAudit(ctx, mnyAdminA, admin.AuditFilter{Action: "not an action"}, count)
	e.requireInvalid("an export with a filter that is wrong", err, "action", before)
	err = e.st.ExportAudit(ctx, mnyAdminA, admin.AuditFilter{AdminID: "x"}, count)
	e.requireInvalid("an export for an admin that is no uuid", err, "admin_id", before)
	if called != 0 {
		t.Fatalf("%d rows were streamed by exports that must stream nothing", called)
	}
	// the control: the same filter, valid, is exported and recorded
	if err := e.st.ExportAudit(ctx, mnyAdminA, admin.AuditFilter{Action: "audit.export"}, count); err != nil || called == 0 {
		t.Fatalf("control: %v after %d rows", err, called)
	}
}

func aduFirstN(s []string, n int) []string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

// TestAdminAudit_NoRoleThePlatformUsesCanChangeOrDeleteARow: as platform_app (the service's identity) an UPDATE, a DELETE and a TRUNCATE of the log are refused by privilege, and as the superuser, which no privilege
// stops, they are refused by the triggers; the control is that an INSERT is allowed (the log grows) and that the refusals are not a broken table.
func TestAdminAudit_NoRoleThePlatformUsesCanChangeOrDeleteARow(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	if _, err := e.pool.Exec(ctx, `INSERT INTO platform.admin_audit (admin_id, entry_type, action, target_type, target_id, reason) VALUES ($1, 'action', 'test.insert', 'x', 'x', 'the control')`, mnyAdminA); err != nil {
		t.Fatalf("control: platform_app cannot insert into the audit log: %v", err)
	}
	for name, stmt := range map[string]string{
		"an update":  "UPDATE platform.admin_audit SET reason = 'erased'",
		"a delete":   "DELETE FROM platform.admin_audit",
		"a truncate": "TRUNCATE platform.admin_audit",
	} {
		_, err := e.pool.Exec(ctx, stmt)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "42501" {
			t.Errorf("%s as platform_app = %v, want SQLSTATE 42501 (insufficient privilege)", name, err)
		}
		_, err = e.admin.Exec(ctx, stmt)
		if !errors.As(err, &pe) || pe.Code != "23001" {
			t.Errorf("%s as the superuser = %v, want SQLSTATE 23001 (the append-only trigger)", name, err)
		}
	}
	if n := e.int("SELECT count(*) FROM platform.admin_audit WHERE reason = 'the control'"); n != 1 {
		t.Fatalf("the control row is %d times in the log after the refusals, want 1", n)
	}
}
