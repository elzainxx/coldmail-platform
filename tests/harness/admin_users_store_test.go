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
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/money"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// The users half of the admin store against a real PostgreSQL, as platform_app (admin_users_helpers_test.go): the list and its search, keyset paging, the detail, the invitation, and switching a user off and on.
// Every refusal is paired with a control that is answered, and every refusal is proved to have left the world as it was.

func TestAdminUsers_SearchTreatsPercentUnderscoreAndBackslashAsLiteralsAndIgnoresCase(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	const dom = "@srch.example.test"
	for _, a := range []string{"a_b" + dom, "axb" + dom, "50%" + dom, "50x" + dom, `back\slash` + dom, "backxslash" + dom, "plain.name" + dom} {
		e.user(a)
	}
	find := func(q string) []string {
		t.Helper()
		users, next, err := e.st.ListUsers(ctx, mnyAdminA, q, "", 200)
		if err != nil || next != "" {
			t.Fatalf("ListUsers(%q) = %d users, next %q, %v", q, len(users), next, err)
		}
		var out []string
		for _, u := range users {
			out = append(out, u.Email)
		}
		sort.Strings(out)
		return out
	}
	for _, c := range []struct {
		q    string
		want []string
	}{
		{"a_b", []string{"a_b" + dom}},
		{"50%", []string{"50%" + dom}},
		{`back\s`, []string{`back\slash` + dom}},
		{"%", []string{"50%" + dom}},
		{"_", []string{"a_b" + dom}},
		{`\`, []string{`back\slash` + dom}},
		{"PLAIN.NAME", []string{"plain.name" + dom}},
		{"  a_b  ", []string{"a_b" + dom}},
		{"srch.example", []string{"50%" + dom, "50x" + dom, "a_b" + dom, "axb" + dom, `back\slash` + dom, "backxslash" + dom, "plain.name" + dom}},
		{"e0000000-0000", nil},    // a user's id is not searched, only the address
		{"platform.invalid", nil}, // the system user is never listed
	} {
		got := find(c.q)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("search %q found %v, want %v", c.q, got, c.want)
		}
		// THE CONTROL, for each term that holds a meta character: the same term as a raw, unescaped pattern is WILD, so the escape is what keeps it literal
		if raw := strings.TrimSpace(c.q); strings.ContainsAny(raw, `%_\`) {
			wild := e.int("SELECT count(*) FROM platform.listable_users WHERE email ILIKE $1", "%"+raw+"%")
			if wild == int64(len(c.want)) {
				t.Errorf("control: the unescaped pattern for %q matches %d address(es), the same as the escaped search: the term is not wild, so this case proves nothing", c.q, wild)
			}
		}
	}
	// a search term that cannot be one is a validation error, not a database error
	before := e.world()
	for name, q := range map[string]string{"too long": strings.Repeat("a", 255), "a NUL": "a\x00b", "not UTF-8": "a\xffb"} {
		_, _, err := e.st.ListUsers(ctx, mnyAdminA, q, "", 10)
		e.requireInvalid("search that is "+name, err, "q", before)
	}
}

func TestAdminUsers_KeysetPagingNeitherSkipsNorRepeatsAcrossTiesInTheSortKey(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 23; i++ {
		id := e.user(fmt.Sprintf("page-%02d@page.example.test", i))
		e.setCreated(id, base.Add(time.Duration(i%3)*time.Hour)) // three instants, many users on each: the tie-break is what keeps the pages whole
	}
	if ties := e.int("SELECT count(*) - count(DISTINCT created_at) FROM platform.listable_users"); ties < 10 {
		t.Fatalf("control: the fixture has only %d tied rows, so a keyset on created_at alone would not be caught", ties)
	}
	want := e.rows("SELECT id::text FROM platform.listable_users ORDER BY created_at DESC, id DESC")
	if len(want) < 28 {
		t.Fatalf("the fixture holds %d listed users, at least 28 (23 and the five of the money fixtures)", len(want))
	}
	for _, limit := range []int{1, 4, 7, 28, 200} {
		var got []string
		cursor, pages := "", 0
		for {
			users, next, err := e.st.ListUsers(ctx, mnyAdminA, "", cursor, limit)
			if err != nil {
				t.Fatalf("limit %d, page %d: %v", limit, pages+1, err)
			}
			if len(users) == 0 || len(users) > limit {
				t.Fatalf("limit %d, page %d: %d users", limit, pages+1, len(users))
			}
			for _, u := range users {
				got = append(got, u.ID)
			}
			pages++
			if next == "" {
				break
			}
			if len(users) != limit {
				t.Fatalf("limit %d: a page of %d users has a next cursor", limit, len(users))
			}
			if pages > 40 {
				t.Fatalf("limit %d: the walk does not end", limit)
			}
			cursor = next
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("limit %d: the walk returned %d users, not the %d of the list in order (a user was skipped or repeated)\n got  %v\n want %v", limit, len(got), len(want), got, want)
		}
		if wantPages := (len(want) + limit - 1) / limit; pages != wantPages {
			t.Errorf("limit %d: %d pages, want %d (a list that divides exactly must not end with an empty page)", limit, pages, wantPages)
		}
	}
	// a forged cursor is a validation error, never a 500; one that points past the end is an empty page
	before := e.world()
	for name, c := range map[string]string{
		"garbage":                    "!!!",
		"a time that is no number":   base64.RawURLEncoding.EncodeToString([]byte("x|" + want[0])),
		"an id that is no uuid":      base64.RawURLEncoding.EncodeToString([]byte("1700000000000000|nope")),
		"an id with a letter past f": base64.RawURLEncoding.EncodeToString([]byte("1700000000000000|zzzz")),
		"three parts":                base64.RawURLEncoding.EncodeToString([]byte("1|2|3")),
		"one part":                   base64.RawURLEncoding.EncodeToString([]byte("1")),
	} {
		_, _, err := e.st.ListUsers(ctx, mnyAdminA, "", c, 10)
		e.requireInvalid("cursor "+name, err, "cursor", before)
	}
	past := base64.RawURLEncoding.EncodeToString([]byte("1|00000000-0000-4000-8000-000000000001"))
	if users, next, err := e.st.ListUsers(ctx, mnyAdminA, "", past, 10); err != nil || len(users) != 0 || next != "" {
		t.Fatalf("a cursor past the end = %d users, %q, %v; want an empty page", len(users), next, err)
	}
	for _, limit := range []int{0, -1, 201} {
		_, _, err := e.st.ListUsers(ctx, mnyAdminA, "", "", limit)
		e.requireInvalid(fmt.Sprintf("limit %d", limit), err, "limit", before)
	}
}

func TestAdminUsers_ListAndDetailCarryBalancesModule3ActiveJobsAndTheAdminFlag(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	U, V := e.user("fields@x.example.test"), e.user("other@x.example.test")

	if _, err := e.st.GrantCredits(ctx, mnyAdminA, admin.CreditReq{UserID: U, Module: "m1", Amount: 100, Reason: "setup grant"}); err != nil {
		t.Fatal(err)
	}
	e.fund(U, "m2", 40)
	jobM2 := e.newJob(U, "m2")
	if _, err := e.store.Reserve(ctx, money.ReserveReq{JobID: jobM2, Units: 10}); err != nil {
		t.Fatal(err)
	}
	jobM1 := e.newJob(U, "m1")
	draft := e.newJob(U, "m1") // a second job of module 1: a draft holds no slot
	e.setStatus(jobM2, "running")
	e.setStatus(jobM1, "running")
	otherJob := e.newJob(V, "m1")
	e.setStatus(otherJob, "running")

	until := time.Now().Add(48 * time.Hour)
	if _, err := e.st.EnableM3(ctx, mnyAdminA, U, &until, "contract signed"); err != nil {
		t.Fatal(err)
	}
	list := func(q string) []admin.User {
		t.Helper()
		users, _, err := e.st.ListUsers(ctx, mnyAdminA, q, "", 50)
		if err != nil {
			t.Fatal(err)
		}
		return users
	}

	us := list("fields@x.example")
	if len(us) != 1 {
		t.Fatalf("found %d users, want 1", len(us))
	}
	u := us[0]
	if u.ID != U || u.Email != "fields@x.example.test" || !u.IsActive || u.IsAdmin || u.CreatedAt.IsZero() {
		t.Fatalf("the user is %+v", u)
	}
	if u.Balances.M1 != (admin.CreditBalance{Available: 100}) || u.Balances.M2 != (admin.CreditBalance{Available: 30, Reserved: 10}) {
		t.Errorf("balances = %+v, want m1 100/0 and m2 30/10", u.Balances)
	}
	if u.ActiveJobs != 2 {
		t.Errorf("active_jobs = %d, want 2 (a running job of each module; the draft and the other user's job do not count)", u.ActiveJobs)
	}
	if !u.M3.Enabled || u.M3.Until == nil || u.M3.Until.Sub(until).Abs() > time.Minute || u.M3.State != "unknown" {
		t.Errorf("m3 = %+v, want enabled until %v and state unknown (module 3 has not been seen yet)", u.M3, until)
	}
	// module 3 is seen in the wanted state: the state follows the observation and nothing else
	e.exec(`UPDATE platform.m3_sync SET observed = 'active', observed_version = want_version, converged_version = want_version WHERE user_id = $1`, U)
	if got := list("fields@x.example")[0].M3.State; got != "active" {
		t.Errorf("m3.state = %q after module 3 was seen active", got)
	}

	// the detail is the same user, with the delivery state and the ten most recent jobs, metadata only
	d, err := e.st.GetUser(ctx, mnyAdminA, U)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d.User, list("fields@x.example")[0]) {
		t.Errorf("the detail's user differs from the list's:\n %+v\n %+v", d.User, list("fields@x.example")[0])
	}
	if d.M3.Wanted != "active" || d.M3.Observed != "active" || !d.M3.Converged || !d.M3.Enabled {
		t.Errorf("detail m3 = %+v, want wanted active, observed active, converged", d.M3)
	}
	if len(d.RecentJobs) != 3 || d.RecentJobs[0].ID != draft || d.RecentJobs[1].ID != jobM1 || d.RecentJobs[2].ID != jobM2 ||
		d.RecentJobs[0].Status != "draft" || d.RecentJobs[1].Status != "running" || d.RecentJobs[0].Module != "m1" || d.RecentJobs[2].Module != "m2" || d.RecentJobs[0].CreatedAt.IsZero() {
		t.Errorf("recent jobs = %+v, want the user's three jobs newest first and none of the other user's", d.RecentJobs)
	}
	for _, j := range d.RecentJobs {
		if j.ID == otherJob {
			t.Errorf("another user's job is in this user's detail")
		}
	}
	for i := 0; i < 9; i++ {
		e.newJob(U, "m1")
	}
	d, err = e.st.GetUser(ctx, mnyAdminA, U)
	if err != nil || len(d.RecentJobs) != 10 {
		t.Fatalf("with 12 jobs the detail lists %d (%v), want the 10 most recent", len(d.RecentJobs), err)
	}
	if d.RecentJobs[9].ID == jobM2 || d.RecentJobs[9].ID == jobM1 {
		t.Errorf("the two oldest jobs are in the ten most recent")
	}

	// the administrator flag follows the admins table, and an administrator that was disabled is no longer one
	adm := e.newAdmin("Fields Admin")
	if got := list("fields-admin@admin")[0]; !got.IsAdmin {
		t.Errorf("an active administrator is listed with is_admin %v", got.IsAdmin)
	}
	e.disableAdmin(adm)
	if got := list("fields-admin@admin")[0]; got.IsAdmin {
		t.Errorf("a disabled administrator is listed with is_admin true")
	}

	// a user nobody lists is not found: the system user, an unknown id and what is no id
	before := e.world()
	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "0f0f0f0f-0000-4000-8000-000000000000", "not-a-uuid", "", U + "0"} {
		_, err := e.st.GetUser(ctx, mnyAdminA, id)
		e.requireRefused(fmt.Sprintf("GetUser(%q)", id), err, admin.ErrNotFound, before)
	}
	if _, err := e.st.GetUser(ctx, mnyAdminA, strings.ToUpper(U)); err != nil { // the control: an upper-case spelling is the same user
		t.Errorf("an upper-case id: %v", err)
	}
}

func TestAdminUsers_InviteWritesTheUserRowWithTheLoginIdAndOneAuditRowAndCallsTheLoginServiceWithNoTransactionOpen(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	inv := e.inviter()
	openTx := func() int64 {
		return e.int(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND usename = 'platform_app' AND state LIKE 'idle in transaction%'`)
	}
	// the instrument: an open transaction on the pool IS seen by the query the fake inviter makes
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	if n := openTx(); n < 1 {
		t.Fatalf("control: an open transaction on the pool is not seen (%d): the test of 'no transaction open' would prove nothing", n)
	}
	_ = tx.Rollback(ctx)

	mark := e.auditMark()
	u, err := e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: "  New.Person@Example.TEST ", Reason: "  new customer from the sales call ", RedirectURL: "https://app.example.test/welcome"}, inv)
	if err != nil {
		t.Fatal(err)
	}
	if inv.id == "" || u.ID != inv.id || u.Email != "new.person@example.test" || !u.IsActive || u.IsAdmin || u.ActiveJobs != 0 {
		t.Fatalf("the invited user is %+v (the login is %q)", u, inv.id)
	}
	var id, authID, email string
	var active bool
	if err := e.admin.QueryRow(ctx, "SELECT id::text, auth_user_id::text, email, is_active FROM public.users WHERE id = $1", inv.id).Scan(&id, &authID, &email, &active); err != nil {
		t.Fatalf("the platform user row was not written: %v", err)
	}
	if id != inv.id || authID != inv.id || email != "new.person@example.test" || !active {
		t.Errorf("the row is id %s auth_user_id %s email %s active %v, want the login's id as both and the normalised address", id, authID, email, active)
	}
	calls := inv.seen()
	if len(calls) != 1 || calls[0].Email != "new.person@example.test" || calls[0].Redirect != "https://app.example.test/welcome" {
		t.Fatalf("the login service was asked %+v, want ONE call with the normalised address and the redirect", calls)
	}
	if calls[0].OpenTransactions != 0 {
		t.Errorf("%d transaction(s) were open on the platform's pool while the login service was called: a call to another service must hold none", calls[0].OpenTransactions)
	}
	row := e.onlyAudit("the invitation", mark)
	e.wantAudit(row, mnyAdminA, "user.invite", "user", u.ID, u.ID, "new customer from the sales call")
	if strings.Contains(strings.ToLower(row.Details), "example") || strings.Contains(strings.ToLower(row.Details), "person") {
		t.Errorf("the audit details hold the address: %s", row.Details)
	}
	// the invited user can sign in the moment they set a password: the platform resolves their login
	res, err := tenant.NewResolver(e.pool, "")
	if err != nil {
		t.Fatal(err)
	}
	if tn, err := res.ByAuthUser(ctx, inv.id); err != nil || tn.UserID != inv.id || !tn.Active {
		t.Fatalf("the invited login resolves to %+v, %v", tn, err)
	}

	// REFUSALS: nothing is written, and the login service is not asked unless the refusal is its own
	before, calls0 := e.world(), len(inv.seen())
	for name, addr := range map[string]string{"empty": "", "no at": "not an address", "one label": "a@b", "two at signs": "x@y@z.example.test", "a local part over 64 bytes": strings.Repeat("a", 65) + "@example.test"} {
		_, err := e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: addr, Reason: "new customer"}, inv)
		e.requireInvalid("an address that is "+name, err, "email", before)
	}
	for name, addr := range map[string]string{"an existing address": "money-a@example.test", "the same in capitals": "MONEY-A@Example.Test", "a new one's own": "new.person@example.test"} {
		_, err := e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: addr, Reason: "new customer"}, inv)
		e.requireRefused("inviting "+name, err, admin.ErrAlreadyExists, before)
	}
	_, err = e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: "fresh@example.test", Reason: "ab"}, inv)
	e.requireRefused("an invitation with no reason", err, admin.ErrReasonRequired, before)
	if len(inv.seen()) != calls0 {
		t.Fatalf("the login service was called %d more time(s) for requests that are refused before it", len(inv.seen())-calls0)
	}

	// the login service's own answers
	for name, c := range map[string]struct {
		err  error
		want error
	}{
		"already registered": {admin.ErrAlreadyExists, admin.ErrAlreadyExists},
		"unavailable":        {admin.ErrInviteUnavailable, admin.ErrInviteUnavailable},
		"an unknown failure": {errors.New("boom: secret service key sk_live_123"), admin.ErrInviteUnavailable},
		"a rejected address": {fmt.Errorf("%w: weird", admin.ErrInvalid), admin.ErrInvalid},
	} {
		f := e.inviter()
		f.err = c.err
		_, err := e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: "svc@example.test", Reason: "new customer"}, f)
		e.requireRefused("the login service answering "+name, err, c.want, before)
		if strings.Contains(err.Error(), "sk_live") || strings.Contains(err.Error(), "boom") {
			t.Errorf("%s: the service's text is in the error: %v", name, err)
		}
		if len(f.seen()) != 1 {
			t.Errorf("%s: the service was called %d times", name, len(f.seen()))
		}
	}
	var typedNil *aduInviter
	for name, in := range map[string]admin.Inviter{"none": nil, "a nil pointer": typedNil} {
		_, err := e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: "svc@example.test", Reason: "new customer"}, in)
		e.requireRefused("an invitation with "+name+" configured", err, admin.ErrInviteUnavailable, before)
	}

	// who may: a disabled administrator and a plain user are refused BEFORE the login service is asked
	gone := e.newAdmin("Gone Admin")
	e.disableAdmin(gone)
	before = e.world()
	for name, who := range map[string]string{"a disabled administrator": gone, "a plain user": mnyUserA, "an unknown id": mnyNobody} {
		f := e.inviter()
		_, err := e.st.InviteUser(ctx, who, admin.InviteReq{Email: "late@example.test", Reason: "new customer"}, f)
		e.requireRefused("an invitation by "+name, err, admin.ErrNotAdmin, before)
		if len(f.seen()) != 0 {
			t.Errorf("%s: the login service was asked to invite for a caller that is no administrator", name)
		}
	}
}

func TestAdminUsers_AnInvitationThatWasSentButCannotBeSavedSaysSoAndLeavesNoRowAndMakesNoSilentSuccess(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)

	// (1) the login service answers the id of a user that already has a row, under another address: an ON CONFLICT DO NOTHING would call this a success
	f := e.inviter()
	f.fixed = mnyUserA
	before := e.world()
	_, err := e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: "someone.else@example.test", Reason: "new customer"}, f)
	var inc *admin.InviteIncompleteError
	if !errors.As(err, &inc) || inc.AuthUserID != mnyUserA {
		t.Fatalf("a conflicting row: err = %v, want an InviteIncompleteError naming the login %s", err, mnyUserA)
	}
	if after := e.world(); after != before {
		t.Fatalf("the failed invitation left something behind: %s -> %s", before, after)
	}
	if got := e.str("SELECT email FROM public.users WHERE id = $1", mnyUserA); got != "money-a@example.test" {
		t.Fatalf("the existing user's address became %q", got)
	}

	// (2) the audit row cannot be written: the platform user row is not created either (one transaction), and the error says the login exists
	restore := e.failAuditInserts()
	g := e.inviter()
	before = e.world()
	_, err = e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: "orphan@example.test", Reason: "new customer"}, g)
	if !errors.As(err, &inc) || inc.AuthUserID != g.id || g.id == "" || !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("an audit row that cannot be written: err = %v (login %q), want an InviteIncompleteError for the login that WAS created, wrapping the audit refusal", err, g.id)
	}
	if after := e.world(); after != before {
		t.Fatalf("the invitation whose audit row failed left something behind: %s -> %s", before, after)
	}
	if n := e.int("SELECT count(*) FROM auth.users WHERE id = $1", g.id); n != 1 {
		t.Fatalf("control: the orphaned login does not exist (%d): the error would be a lie", n)
	}
	if n := e.int("SELECT count(*) FROM public.users WHERE id = $1", g.id); n != 0 {
		t.Fatalf("a platform user row exists for the login whose audit row failed")
	}
	// the control: without the fault the same flow succeeds
	restore()
	h := e.inviter()
	if u, err := e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: "orphan2@example.test", Reason: "new customer"}, h); err != nil || u.ID != h.id {
		t.Fatalf("control: the invitation without the fault = %+v, %v", u, err)
	}
	// and a retry of the orphan's address is what the login service says it is: already registered (the operator repairs the row; nothing here pretends otherwise)
	r := e.inviter()
	r.err = admin.ErrAlreadyExists
	if _, err := e.st.InviteUser(ctx, mnyAdminA, admin.InviteReq{Email: "orphan@example.test", Reason: "new customer"}, r); !errors.Is(err, admin.ErrAlreadyExists) {
		t.Fatalf("the retry = %v, want already exists", err)
	}
}

func TestAdminUsers_DisableAndEnableChangeTheUserAtOnceWithOneAuditRowEachAndRefuseWhatMustBeRefused(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	U := e.user("switch@x.example.test")
	res, err := tenant.NewResolver(e.pool, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := res.ByAuthUser(ctx, U); err != nil { // the control: the login resolves while the user is active
		t.Fatal(err)
	}

	mark := e.auditMark()
	u, err := e.st.SetUserActive(ctx, mnyAdminA, U, false, "  abuse report 4411 ")
	if err != nil || u.IsActive || u.ID != U {
		t.Fatalf("disable = %+v, %v", u, err)
	}
	if e.str("SELECT is_active::text FROM public.users WHERE id = $1", U) != "false" {
		t.Fatal("the row still says active")
	}
	if _, err := res.ByAuthUser(ctx, U); !errors.Is(err, tenant.ErrInactive) {
		t.Fatalf("after the disabling the login resolves with %v, want ErrInactive: the effect must be at once", err)
	}
	e.wantAudit(e.onlyAudit("the disabling", mark), mnyAdminA, "user.disable", "user", U, U, "abuse report 4411")

	// a user already in that state: nothing to do, nothing written
	before := e.world()
	_, err = e.st.SetUserActive(ctx, mnyAdminA, U, false, "abuse report again")
	e.requireRefused("disabling a disabled user", err, admin.ErrConflict, before)

	mark = e.auditMark()
	u, err = e.st.SetUserActive(ctx, mnyAdminB, U, true, "appeal granted")
	if err != nil || !u.IsActive {
		t.Fatalf("enable = %+v, %v", u, err)
	}
	if _, err := res.ByAuthUser(ctx, U); err != nil {
		t.Fatalf("after the enabling the login resolves with %v", err)
	}
	e.wantAudit(e.onlyAudit("the enabling", mark), mnyAdminB, "user.enable", "user", U, U, "appeal granted")
	before = e.world()
	_, err = e.st.SetUserActive(ctx, mnyAdminA, U, true, "enabled twice")
	e.requireRefused("enabling an active user", err, admin.ErrConflict, before)

	// what must be refused: yourself, the system user (which is DISABLED by design and must never be switched on), an unknown id, a bad reason, a disabled administrator, a plain user
	_, err = e.st.SetUserActive(ctx, mnyAdminA, mnyAdminA, false, "locking myself out")
	e.requireRefused("an administrator disabling themselves", err, admin.ErrConflict, before)
	for _, id := range []string{"00000000-0000-0000-0000-000000000000", mnyNobody, "not-a-uuid"} {
		_, err = e.st.SetUserActive(ctx, mnyAdminA, id, true, "switch it on")
		e.requireRefused(fmt.Sprintf("enabling %q", id), err, admin.ErrNotFound, before)
	}
	_, err = e.st.SetUserActive(ctx, mnyAdminA, U, false, "no")
	e.requireRefused("a reason that is too short", err, admin.ErrReasonRequired, before)
	_, err = e.st.SetUserActive(ctx, mnyAdminA, U, false, strings.Repeat("r", 501))
	e.requireRefused("a reason that is too long", err, admin.ErrReasonRequired, before)
	gone := e.newAdmin("Gone Admin")
	e.disableAdmin(gone)
	before = e.world()
	for name, who := range map[string]string{"a disabled administrator": gone, "a plain user": mnyUserB} {
		_, err = e.st.SetUserActive(ctx, who, U, false, "should not happen")
		e.requireRefused("switching a user off as "+name, err, admin.ErrNotAdmin, before)
	}
	// the control of the self rule: the same administrator may disable ANOTHER user, and may enable themselves (a no-op that is a conflict, never a lock-out)
	if _, err := e.st.SetUserActive(ctx, mnyAdminA, U, false, "disabling another user"); err != nil {
		t.Fatalf("control: an administrator disabling another user: %v", err)
	}
}
