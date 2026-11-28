//go:build harness

package harness

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/money"
)

// Credits and the ledger of the admin store against a real PostgreSQL, as platform_app: a grant and an adjustment go through the money store INSIDE the admin transaction, so the (user, module) lock, the
// idempotency rules and the database's CHECKs are the money store's own, and the audit row commits or rolls back with the ledger row.

func aduDetails(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("the audit details are not a JSON object: %v: %s", err, raw)
	}
	return m
}

func TestAdminCredits_GrantWritesOneLedgerRowOneAuditRowAndTheBalance(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	mark := e.auditMark()
	res, err := e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 500, Reason: "  welcome gift  ", IdempotencyKey: "adu-grant-1"})
	if err != nil {
		t.Fatal(err)
	}
	en := res.Entry
	if en.Kind != "grant" || en.Module != "m1" || en.AvailableDelta != 500 || en.ReservedDelta != 0 || en.Reason != "welcome gift" || en.CreatedAt.IsZero() ||
		en.ActingAdmin == nil || *en.ActingAdmin != (admin.NamedAdmin{ID: mnyAdminA, DisplayName: "Money Admin A"}) {
		t.Fatalf("the entry is %+v", en)
	}
	if res.Balance != (admin.CreditBalance{Available: 500}) || res.Replayed {
		t.Fatalf("the answer is %+v, want a balance of 500/0 and no replay", res)
	}
	e.requireBal("after the grant", mnyUserA, "m1", 500, 0)
	if n := e.int("SELECT count(*) FROM platform.ledger WHERE id = $1 AND user_id = $2 AND module_id = 'm1' AND kind = 'grant' AND acting_admin_id = $3 AND idempotency_key = 'adu-grant-1'", en.ID, mnyUserA, mnyAdminA); n != 1 {
		t.Fatalf("the ledger holds %d such rows, want 1", n)
	}
	row := e.onlyAudit("the grant", mark)
	e.wantAudit(row, mnyAdminA, "credits.grant", "ledger", fmt.Sprint(en.ID), mnyUserA, "welcome gift")
	if d := aduDetails(t, row.Details); d["module_id"] != "m1" || d["credits_added"] != float64(500) || len(d) != 2 {
		t.Errorf("the audit details are %v, want the module and the credits and nothing else", d)
	}

	// THE SAME REQUEST AGAIN is a replay: the first entry, no second ledger row, no second audit row, the balance counted once
	mark = e.auditMark()
	again, err := e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 500, Reason: "welcome gift", IdempotencyKey: "adu-grant-1"})
	if err != nil || !again.Replayed || again.Entry.ID != en.ID {
		t.Fatalf("the replay = %+v, %v; want the first entry again", again, err)
	}
	if n := e.int("SELECT count(*) FROM platform.ledger WHERE user_id = $1 AND idempotency_key = 'adu-grant-1'", mnyUserA); n != 1 {
		t.Fatalf("%d ledger rows hold the key after a replay", n)
	}
	if rows := e.auditAfter(mark); len(rows) != 0 {
		t.Fatalf("the replay wrote audit rows %+v: one grant is one audit row", rows)
	}
	e.requireBal("after the replay", mnyUserA, "m1", 500, 0)

	// the same key for ANOTHER request is refused, by the money store's rule, and writes nothing
	before := e.world()
	_, err = e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 501, Reason: "welcome gift", IdempotencyKey: "adu-grant-1"})
	e.requireRefused("the same key for another amount", err, money.ErrIdempotencyMismatch, before)
	_, err = e.st.GrantCredits(ctx, mnyAdminB, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 500, Reason: "welcome gift", IdempotencyKey: "adu-grant-1"})
	e.requireRefused("the same key by another administrator", err, money.ErrIdempotencyMismatch, before)

	// with no key every call is a new request (and the control that the key is what made the replay)
	mark = e.auditMark()
	for i := 0; i < 2; i++ {
		if _, err := e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 5, Reason: "no key given"}); err != nil {
			t.Fatal(err)
		}
	}
	if rows := e.auditAfter(mark); len(rows) != 2 {
		t.Fatalf("two grants without a key wrote %d audit rows, want 2", len(rows))
	}
	e.requireBal("after two grants with no key", mnyUserA, "m1", 510, 0)
	// the same key for another (user, module) is another request
	if _, err := e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserB, Module: "m2", Amount: 500, Reason: "welcome gift", IdempotencyKey: "adu-grant-1"}); err != nil {
		t.Fatalf("the same key on another user and module: %v", err)
	}
	e.requireBal("the other user", mnyUserB, "m2", 500, 0)
}

func TestAdminCredits_ARequestThatIsNotAGrantIsRefusedAndLeavesTheWorldAsItWas(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	before := e.world()
	type req = admin.CreditReq
	good := func(mut func(*req)) req {
		r := req{UserID: mnyUserA, Module: "m1", Amount: 10, Reason: "a good reason"}
		mut(&r)
		return r
	}
	for name, c := range map[string]struct {
		r     req
		field string
	}{
		"module 3 holds no credits":            {good(func(r *req) { r.Module = "m3" }), "module"},
		"a module that does not exist":         {good(func(r *req) { r.Module = "m9" }), "module"},
		"no module":                            {good(func(r *req) { r.Module = "" }), "module"},
		"an amount of zero":                    {good(func(r *req) { r.Amount = 0 }), "amount"},
		"a negative amount":                    {good(func(r *req) { r.Amount = -5 }), "amount"},
		"an amount over the limit":             {good(func(r *req) { r.Amount = admin.MaxCreditAmount + 1 }), "amount"},
		"a key in the shape the store derives": {good(func(r *req) { r.IdempotencyKey = "reserve:abc" }), "key"},
	} {
		for _, grant := range []bool{true, false} {
			var err error
			if grant {
				_, err = e.st.GrantCredits(ctx, mnyAdminA, c.r)
			} else {
				_, err = e.st.AdjustCredits(ctx, mnyAdminA, c.r)
			}
			e.requireInvalid(fmt.Sprintf("%s (grant %v)", name, grant), err, c.field, before)
		}
	}
	// a reason of 500 characters that is more than 1000 bytes is refused with a word, not by a database error
	long := strings.Repeat("€", 400) // 400 characters (within 3 to 500), 1200 bytes
	_, err := e.st.GrantCredits(ctx, mnyAdminA, good(func(r *req) { r.Reason = long }))
	e.requireInvalid("a reason of 1200 bytes", err, "reason", before)
	for _, reason := range []string{"", "ab", "    ", strings.Repeat("r", 501), "a\x00bc"} {
		_, err = e.st.GrantCredits(ctx, mnyAdminA, good(func(r *req) { r.Reason = reason }))
		e.requireRefused(fmt.Sprintf("the reason %q", aduClip(reason)), err, admin.ErrReasonRequired, before)
	}
	for name, uid := range map[string]string{"an unknown user": mnyNobody, "the system user": "00000000-0000-0000-0000-000000000000", "no uuid": "ann"} {
		_, err = e.st.GrantCredits(ctx, mnyAdminA, good(func(r *req) { r.UserID = uid }))
		e.requireRefused("a grant to "+name, err, admin.ErrNotFound, before)
		_, err = e.st.AdjustCredits(ctx, mnyAdminA, good(func(r *req) { r.UserID = uid }))
		e.requireRefused("an adjustment of "+name, err, admin.ErrNotFound, before)
	}
	// THE CONTROLS at the edges: the smallest and the largest amount, and a reason of exactly 3 and of exactly 500 characters, are accepted
	for _, c := range []struct {
		amount int64
		reason string
	}{{1, "abc"}, {admin.MaxCreditAmount, strings.Repeat("r", 500)}} {
		if _, err := e.st.GrantCredits(ctx, mnyAdminA, good(func(r *req) { r.Amount, r.Reason = c.amount, c.reason })); err != nil {
			t.Fatalf("control: amount %d reason of %d characters: %v", c.amount, len(c.reason), err)
		}
	}
	e.requireBal("after the two controls", mnyUserA, "m1", 1+admin.MaxCreditAmount, 0)
}

func aduClip(s string) string {
	if len(s) > 12 {
		return s[:12] + "..."
	}
	return s
}

func TestAdminCredits_AdjustRemovesAvailableCreditsAndLeavesExactlyTheDatabasesOwnAuditRow(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	if _, err := e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 500, Reason: "setup"}); err != nil {
		t.Fatal(err)
	}
	mark := e.auditMark()
	res, err := e.st.AdjustCredits(ctx, mnyAdminB, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 200, Reason: "  clawback after the chargeback  ", IdempotencyKey: "adu-adjust-1"})
	if err != nil {
		t.Fatal(err)
	}
	en := res.Entry
	if en.Kind != "adjustment" || en.AvailableDelta != -200 || en.ReservedDelta != 0 || en.Reason != "clawback after the chargeback" || en.ActingAdmin == nil || en.ActingAdmin.DisplayName != "Money Admin B" {
		t.Fatalf("the entry is %+v", en)
	}
	if res.Balance != (admin.CreditBalance{Available: 300}) {
		t.Fatalf("the balance is %+v, want 300/0", res.Balance)
	}
	e.requireBal("after the adjustment", mnyUserA, "m1", 300, 0)
	// EXACTLY ONE audit row, and it is the trigger's: a second one from the API would be a duplicate record of one action
	row := e.onlyAudit("the adjustment", mark)
	e.wantAudit(row, mnyAdminB, "ledger.adjustment", "ledger", fmt.Sprint(en.ID), mnyUserA, "clawback after the chargeback")
	if d := aduDetails(t, row.Details); d["credits_removed"] != float64(200) || d["module_id"] != "m1" {
		t.Errorf("the trigger's details are %v", d)
	}
	if n := e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'credits.grant' AND target_id = $1", fmt.Sprint(en.ID)); n != 0 {
		t.Errorf("an adjustment was recorded as a grant")
	}

	// a replay of the adjustment: the first entry, nothing removed again, no audit row
	mark = e.auditMark()
	again, err := e.st.AdjustCredits(ctx, mnyAdminB, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 200, Reason: "clawback after the chargeback", IdempotencyKey: "adu-adjust-1"})
	if err != nil || !again.Replayed || again.Entry.ID != en.ID {
		t.Fatalf("the replay = %+v, %v", again, err)
	}
	if rows := e.auditAfter(mark); len(rows) != 0 {
		t.Fatalf("the replay wrote %+v", rows)
	}
	e.requireBal("after the replay", mnyUserA, "m1", 300, 0)

	// more than the user has: the money store's own refusal, with the numbers, and NOTHING changes (the control: the exact balance is accepted)
	before := e.world()
	_, err = e.st.AdjustCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 301, Reason: "too much"})
	var short money.ErrInsufficientCredits
	if !errors.As(err, &short) || short.Available != 300 || short.Needed != 301 || short.Shortfall != 1 {
		t.Fatalf("an adjustment of 301 from 300 = %v, want ErrInsufficientCredits{300, 301, 1}", err)
	}
	if after := e.world(); after != before {
		t.Fatalf("the refused adjustment left something behind: %s -> %s", before, after)
	}
	if _, err := e.st.AdjustCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 300, Reason: "the exact balance"}); err != nil {
		t.Fatalf("control: an adjustment of exactly the balance: %v", err)
	}
	e.requireBal("after the exact adjustment", mnyUserA, "m1", 0, 0)
	// credits that belong to a job (reserved) are never taken: a user with only reserved credits has nothing to remove
	e.fund(mnyUserC, "m2", 10)
	job := e.newJob(mnyUserC, "m2")
	if _, err := e.store.Reserve(ctx, money.ReserveReq{JobID: job, Units: 10}); err != nil {
		t.Fatal(err)
	}
	before = e.world()
	_, err = e.st.AdjustCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserC, Module: "m2", Amount: 1, Reason: "reserved credits are not mine"})
	if !errors.As(err, &short) || short.Available != 0 {
		t.Fatalf("an adjustment of reserved credits = %v, want ErrInsufficientCredits with 0 available", err)
	}
	if e.world() != before {
		t.Fatal("the refused adjustment of reserved credits left something behind")
	}
	e.requireBal("the reserved credits", mnyUserC, "m2", 0, 10)
}

// TestAdminCredits_GrantAndAdjustWaitBehindTheMoneyLockOfTheUserAndModule: the test takes the very advisory lock the money store takes, then starts a grant and an adjustment through the ADMIN store, and proves from
// pg_stat_activity that two platform_app backends wait on it and that neither call has returned; only then it lets go. A write that did not take the lock first (or took another) would not be blocked.
func TestAdminCredits_GrantAndAdjustWaitBehindTheMoneyLockOfTheUserAndModule(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	e.fund(mnyUserA, "m2", 100)
	holder := dial(t, e.s.DSN, nil)
	key := money.LockKey(mnyUserA, "m2")
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		t.Fatalf("the test cannot take the advisory lock %d: %v", key, err)
	}
	held := true
	unlock := func() {
		if !held {
			return
		}
		held = false
		var ok bool
		if err := holder.QueryRow(ctx, "SELECT pg_advisory_unlock($1)", key).Scan(&ok); err != nil || !ok {
			t.Fatalf("the test cannot release its advisory lock %d: %v, %v", key, ok, err)
		}
	}
	probe := dial(t, e.s.DSN, nil)
	var got bool
	if err := probe.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&got); err != nil || got {
		t.Fatalf("control: another session took advisory lock %d while the test holds it (%v, %v)", key, got, err)
	}
	done := make(chan error, 2)
	go func() {
		_, err := e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserA, Module: "m2", Amount: 5, Reason: "lock test grant"})
		done <- err
	}()
	go func() {
		_, err := e.st.AdjustCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserA, Module: "m2", Amount: 7, Reason: "lock test adjustment"})
		done <- err
	}()
	ws, blocked := e.waitUntil(20*time.Second, func(ws []mnyWait) bool {
		pids := map[int32]bool{}
		for _, w := range ws {
			if w.Event == "advisory" {
				pids[w.PID] = true
			}
		}
		return len(pids) >= 2
	})
	early := len(done)
	unlock()
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("a write that waited for the lock failed: %v", err)
			}
		case <-time.After(60 * time.Second):
			t.Fatal("a write did not return within 60s after the lock was released")
		}
	}
	if !blocked || early != 0 {
		t.Fatalf("NOT SERIALISED: the grant and the adjustment were not both held behind the (user, module) advisory lock %d while the test held it (both blocked: %v, calls that returned meanwhile: %d; %s)", key, blocked, early, mnyDescribe(ws))
	}
	e.requireBal("after both writes", mnyUserA, "m2", 98, 0)
}

func TestAdminLedger_ShowsOneUsersRowsWithTheActingAdminAndNeverAnotherUsers(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	grant := func(admID, user, module string, amount int64) admin.CreditResult {
		t.Helper()
		r, err := e.st.GrantCredits(ctx, admID, admin.CreditReq{UserID: user, Module: module, Amount: amount, Reason: "ledger fixture"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for i := int64(1); i <= 3; i++ {
		grant(mnyAdminA, mnyUserA, "m1", 100*i)
	}
	grant(mnyAdminB, mnyUserA, "m2", 70)
	for i := int64(1); i <= 2; i++ {
		grant(mnyAdminB, mnyUserB, "m1", 9*i)
	}
	grant(mnyAdminA, mnyUserB, "m2", 3)
	if _, err := e.st.AdjustCredits(ctx, mnyAdminA, admin.CreditReq{UserID: mnyUserA, Module: "m1", Amount: 50, Reason: "ledger fixture"}); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(24 * time.Hour)
	if _, err := e.st.EnableM3(ctx, mnyAdminA, mnyUserA, &until, "ledger fixture"); err != nil {
		t.Fatal(err)
	}
	job := e.newJob(mnyUserA, "m2") // a reserve is the user's own row: no acting admin
	if _, err := e.store.Reserve(ctx, money.ReserveReq{JobID: job, Units: 10}); err != nil {
		t.Fatal(err)
	}

	page := func(user, module, cursor string, limit int) ([]admin.LedgerEntry, string) {
		t.Helper()
		es, next, err := e.st.Ledger(ctx, mnyAdminA, user, module, cursor, limit)
		if err != nil {
			t.Fatalf("Ledger(%s, %q, %q, %d): %v", user, module, cursor, limit, err)
		}
		return es, next
	}
	ids := func(es []admin.LedgerEntry) []int64 {
		var out []int64
		for _, en := range es {
			out = append(out, en.ID)
		}
		return out
	}
	dbIDs := func(user, module string) []int64 {
		var out []int64
		rows, err := e.admin.Query(ctx, "SELECT id FROM platform.ledger WHERE user_id = $1 AND ($2 = '' OR module_id = $2) ORDER BY id DESC", user, module)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			out = append(out, id)
		}
		return out
	}

	allA, next := page(mnyUserA, "", "", 200)
	allB, _ := page(mnyUserB, "", "", 200)
	if next != "" || len(allA) != 7 || len(allB) != 3 { // A: 4 grants, an adjustment, the module 3 event, the reserve; B: 3 grants
		t.Fatalf("A has %d rows (next %q) and B %d, want 7 and 3", len(allA), next, len(allB))
	}
	if !reflect.DeepEqual(ids(allA), dbIDs(mnyUserA, "")) || !reflect.DeepEqual(ids(allB), dbIDs(mnyUserB, "")) {
		t.Fatalf("the ledgers are not the users' own rows, newest first:\n A %v want %v\n B %v want %v", ids(allA), dbIDs(mnyUserA, ""), ids(allB), dbIDs(mnyUserB, ""))
	}
	// THE CROSS-USER PAIR: neither page holds a row of the other, and both pages are not empty (so the disjointness is a finding, not an absence)
	seenA := map[int64]bool{}
	for _, id := range ids(allA) {
		seenA[id] = true
	}
	for _, id := range ids(allB) {
		if seenA[id] {
			t.Errorf("row %d is in both users' ledgers", id)
		}
	}
	// the shapes of the kinds
	byKind := map[string]admin.LedgerEntry{}
	for _, en := range allA {
		byKind[en.Kind] = en
	}
	if g := byKind["grant"]; g.ActingAdmin == nil || g.AvailableDelta <= 0 || g.Reason != "ledger fixture" {
		t.Errorf("a grant row is %+v", g)
	}
	if a := byKind["adjustment"]; a.AvailableDelta != -50 || a.ActingAdmin == nil || a.ActingAdmin.DisplayName != "Money Admin A" {
		t.Errorf("the adjustment row is %+v", a)
	}
	if r := byKind["reserve"]; r.ActingAdmin != nil || r.AvailableDelta != -10 || r.ReservedDelta != 10 || r.Module != "m2" || r.Reason != "" {
		t.Errorf("the reserve row is %+v: the user's own row names no administrator", r)
	}
	if m := byKind["m3_enable"]; m.Module != "m3" || m.AvailableDelta != 0 || m.ReservedDelta != 0 || m.ActingAdmin == nil || m.Reason != "ledger fixture" {
		t.Errorf("the module 3 row is %+v", m)
	}
	// the module filter
	for module, want := range map[string]int{"m1": 4, "m2": 2, "m3": 1} {
		es, _ := page(mnyUserA, module, "", 200)
		if len(es) != want || !reflect.DeepEqual(ids(es), dbIDs(mnyUserA, module)) {
			t.Errorf("module %s: %d rows %v, want %d", module, len(es), ids(es), want)
		}
		for _, en := range es {
			if en.Module != module {
				t.Errorf("module %s: a row of %s", module, en.Module)
			}
		}
	}
	// paging: every limit walks the same rows, newest first, without a skip or a repeat
	for _, limit := range []int{1, 3, 8} {
		var got []int64
		cursor := ""
		for n := 0; n < 20; n++ {
			es, next := page(mnyUserA, "", cursor, limit)
			got = append(got, ids(es)...)
			if next == "" {
				break
			}
			cursor = next
		}
		if !reflect.DeepEqual(got, ids(allA)) {
			t.Errorf("limit %d walked %v, want %v", limit, got, ids(allA))
		}
	}
	// the refusals
	before := e.world()
	for name, c := range map[string]struct{ user, module, cursor string }{
		"an unknown user": {mnyNobody, "", ""},
		"the system user": {"00000000-0000-0000-0000-000000000000", "", ""},
		"no uuid":         {"ann", "", ""},
	} {
		_, _, err := e.st.Ledger(ctx, mnyAdminA, c.user, c.module, c.cursor, 10)
		e.requireRefused("the ledger of "+name, err, admin.ErrNotFound, before)
	}
	_, _, err := e.st.Ledger(ctx, mnyAdminA, mnyUserA, "m9", "", 10)
	e.requireInvalid("an unknown module", err, "module", before)
	for _, cur := range []string{"!!!", base64.RawURLEncoding.EncodeToString([]byte("x")), base64.RawURLEncoding.EncodeToString([]byte("-4")), base64.RawURLEncoding.EncodeToString([]byte("1|2"))} {
		_, _, err = e.st.Ledger(ctx, mnyAdminA, mnyUserA, "", cur, 10)
		e.requireInvalid("the cursor "+cur, err, "cursor", before)
	}
	_, _, err = e.st.Ledger(ctx, mnyAdminA, mnyUserA, "", "", 0)
	e.requireInvalid("a limit of 0", err, "limit", before)
	if es, next, err := e.st.Ledger(ctx, mnyAdminA, mnyUserA, "", base64.RawURLEncoding.EncodeToString([]byte("1")), 10); err != nil || len(es) != 0 || next != "" { // a cursor below the first row: an empty page
		t.Fatalf("a cursor before the first row = %d rows, %q, %v", len(es), next, err)
	}
}
