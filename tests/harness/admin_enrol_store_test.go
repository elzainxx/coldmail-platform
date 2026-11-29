//go:build harness

package harness

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/enrolcode"
)

// Phase 8, chunk A2: an administrator enrols their authenticator only with a one-time code, and the code is used only by the first VERIFIED code of the factor it authorised. These tests run the real rules against
// a real database (the migration's tables and triggers, the store over real platform_app logins): what the session routes do is proved by their unit tests with fakes that follow these rules, and what the
// database refuses on its own is proved by the lifecycle and role tests. Every test has its paired control.

// TestAdminEnrol_TheCodeIsUsedOnlyByTheFirstVerifiedFactorAndEveryReplayIsRefused: the whole flow. An administrator makes one (the answer shows the code ONCE, the database keeps its hash, issued by the administrator,
// 30 minutes, with the audit row in the same transaction); the new administrator's code is checked, the factor is recorded and the code is STILL UNUSED; the first verification uses the code, registers the factor and
// gives the session its row, in one transaction (the two timestamps are the same instant); from then on the code, the same code, a second factor and a replay are refused with the one refusal, and the administrator can
// act with the session and with no other.
func TestAdminEnrol_TheCodeIsUsedOnlyByTheFirstVerifiedFactorAndEveryReplayIsRefused(t *testing.T) {
	e := newAenEnv(t)
	ctx := testCtx(t)
	mark := e.auditMark()
	b := e.make("flow")
	canonical, ok := enrolcode.Normalize(b.Code)
	if !ok {
		t.Fatalf("the answer's code %q is not a code", b.Code)
	}

	// what was written: the hash (not the code), by administrator A, for 30 minutes, unused; and ONE audit row, written in the same transaction, which holds the code nowhere
	var hash string
	var issuedBy string
	var life time.Duration
	var unused bool
	if err := e.admin.QueryRow(ctx, `SELECT code_hash, issued_by::text, expires_at - created_at, used_at IS NULL AND superseded_at IS NULL FROM platform.admin_enrolment_codes WHERE admin_id = $1`, b.ID).Scan(&hash, &issuedBy, &life, &unused); err != nil {
		t.Fatalf("the new administrator has no code row: %v", err)
	}
	if hash != enrolcode.Hash(canonical) || issuedBy != mnyAdminA || life != 30*time.Minute || !unused {
		t.Fatalf("the code row is (hash ok %v, issued by %s, life %v, unused %v), want (true, %s, 30m0s, true)", hash == enrolcode.Hash(canonical), issuedBy, life, unused, mnyAdminA)
	}
	row := e.onlyAudit("making an administrator", mark)
	e.wantAudit(row, mnyAdminA, "admin.create", "admin", b.ID, b.ID, "an enrolment test: a new colleague")
	for _, form := range aenForms(b.Code) {
		if strings.Contains(row.Details, form) || strings.Contains(row.Reason, form) {
			t.Fatalf("the audit row holds the code (%q): %+v", form, row)
		}
	}
	if strings.Contains(row.Details, hash) {
		t.Fatalf("the audit row holds the code's hash: %s", row.Details)
	}

	st, err := e.enr.Standing(ctx, b.ID, aenSessA)
	if err != nil || st.AdminID != b.ID || st.FactorID != "" || st.SessionLive {
		t.Fatalf("before the enrolment Standing = %+v, %v; want an administrator with no factor and no session", st, err)
	}

	// the code is checked, not used; the factor is recorded, not verified
	codeID, err := e.enr.CheckCode(ctx, b.ID, b.Code)
	if err != nil {
		t.Fatalf("CheckCode: %v", err)
	}
	if _, err := e.enr.CheckCode(ctx, b.ID, strings.ToLower(strings.ReplaceAll(b.Code, "-", " "))); err != nil {
		t.Fatalf("the code typed in lower case with spaces: %v", err)
	}
	factor := e.newUUID()
	if err := e.enr.RegisterFactor(ctx, b.ID, codeID, factor); err != nil {
		t.Fatalf("RegisterFactor: %v", err)
	}
	if e.int("SELECT count(*) FROM platform.admin_enrolment_codes WHERE admin_id = $1 AND used_at IS NOT NULL", b.ID) != 0 {
		t.Fatal("ENROLLING USED THE CODE: it is used by the first verified factor, not by the enrolment")
	}
	fs, err := e.enr.FactorState(ctx, b.ID, factor)
	if err != nil || !fs.Registered || fs.Verified || !fs.CodeLive {
		t.Fatalf("FactorState after the enrolment = %+v, %v; want registered, not verified, code live", fs, err)
	}
	if st, _ := e.enr.Standing(ctx, b.ID, aenSessA); st.FactorID != "" {
		t.Fatalf("an unverified factor is the administrator's registered factor: %+v", st)
	}
	// the administrator cannot act yet, with any session
	if _, err := e.st.UnitCosts(aenCtx(t, aenSessA), b.ID); !errors.Is(err, admin.ErrNoSession) {
		t.Fatalf("before the first verification the administrator's call = %v, want ErrNoSession", err)
	}

	// the first verification: the code is used, the factor is verified, the session has its row, all at one instant
	first, err := e.enr.CompleteVerification(ctx, b.ID, factor, aenSessA, 12*time.Hour)
	if err != nil || !first {
		t.Fatalf("CompleteVerification = %v, %v; want the first verification", first, err)
	}
	var sameInstant bool
	if err := e.admin.QueryRow(ctx, `SELECT c.used_at = f.verified_at AND c.used_at IS NOT NULL FROM platform.admin_enrolment_codes c JOIN platform.admin_factors f ON f.code_id = c.id WHERE f.factor_id = $1`, factor).Scan(&sameInstant); err != nil || !sameInstant {
		t.Fatalf("the code was used and the factor verified at the same instant: %v (%v)", sameInstant, err)
	}
	if n := e.liveSessions(b.ID); n != 1 {
		t.Fatalf("%d live sessions after the first verification, want 1", n)
	}
	if st, _ := e.enr.Standing(ctx, b.ID, aenSessA); st.FactorID != factor || !st.SessionLive {
		t.Fatalf("after the first verification Standing = %+v, want the factor registered and the session live", st)
	}
	// the administrator acts with that session and with no other (the paired control of the refusal)
	if _, err := e.st.UnitCosts(aenCtx(t, aenSessA), b.ID); err != nil {
		t.Fatalf("the administrator's call with the verified session: %v", err)
	}
	if _, err := e.st.UnitCosts(aenCtx(t, aenSessB), b.ID); !errors.Is(err, admin.ErrNoSession) {
		t.Fatalf("the administrator's call with a session the platform never saw = %v, want ErrNoSession", err)
	}

	// every replay: the code, the same code with the factor already registered, a second factor with the used code
	if _, err := e.enr.CheckCode(ctx, b.ID, b.Code); !aenIsTheOneRefusal(err) {
		t.Fatalf("the used code again = %v, want the one refusal", err)
	}
	if err := e.enr.RegisterFactor(ctx, b.ID, codeID, e.newUUID()); !aenIsTheOneRefusal(err) {
		t.Fatalf("a second factor with the used code = %v, want the one refusal", err)
	}
	// a second sign-in later: the same factor, a new session, not the first verification (the code is not asked for again)
	first, err = e.enr.CompleteVerification(ctx, b.ID, factor, aenSessB, 12*time.Hour)
	if err != nil || first {
		t.Fatalf("a later verification of the registered factor = %v, %v; want not the first", first, err)
	}
	if n := e.liveSessions(b.ID); n != 2 {
		t.Fatalf("%d live sessions after a second sign-in, want 2", n)
	}
	if _, err := e.enr.CompleteVerification(ctx, b.ID, e.newUUID(), aenSessC, time.Hour); !errors.Is(err, admin.ErrFactorUnknown) {
		t.Fatalf("a factor the platform never enrolled = %v, want ErrFactorUnknown", err)
	}
	if e.liveSessions(b.ID) != 2 {
		t.Fatal("a session row was written for a factor the platform never enrolled")
	}
}

// TestAdminEnrol_EveryWayACodeIsWrongIsTheSameErrorValue: a missing, malformed, wrong, ANOTHER ADMINISTRATOR'S, used, replaced and expired code, and a live code of an administrator who already has a registered factor,
// are one error value (the sentinel itself, with no detail). The control: the live code of a fresh administrator passes.
func TestAdminEnrol_EveryWayACodeIsWrongIsTheSameErrorValue(t *testing.T) {
	e := newAenEnv(t)
	ctx := testCtx(t)
	good := e.make("good")
	other := e.make("other") // its code is real: it is the foreign one
	used := e.make("used")
	replaced := e.make("replaced")
	expired := e.make("expired")
	registered := e.make("registered")

	e.exec("UPDATE platform.admin_enrolment_codes SET used_at = now() WHERE admin_id = $1", used.ID) // used, with no factor made
	if _, err := e.st.IssueEnrolmentCode(ctx, mnyAdminA, replaced.ID, "replacing the code of the test", 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	e.ageCode(expired.ID)
	e.enrol(registered, aenSessA)
	// a live code for the registered administrator, issued by the superuser as the operator does it (the table allows it; only a registered factor makes it useless)
	display, hash, err := enrolcode.New()
	if err != nil {
		t.Fatal(err)
	}
	e.exec("INSERT INTO platform.admin_enrolment_codes (admin_id, code_hash, expires_at) VALUES ($1, $2, now() + interval '30 minutes')", registered.ID, hash)

	tries := []struct {
		name, admin, code string
	}{
		{"an empty code", good.ID, ""},
		{"not shaped like a code", good.ID, "hello there"},
		{"a wrong code that is shaped right", good.ID, "0123-4567-89AB-CDEF-0123-4567-89AB-CDEF"},
		{"too long to be a code", good.ID, strings.Repeat("a", 5000)},
		{"another administrator's real code", good.ID, other.Code},
		{"a used code", used.ID, used.Code},
		{"a replaced code", replaced.ID, replaced.Code},
		{"an expired code", expired.ID, expired.Code},
		{"a live code of an administrator who already has a registered factor", registered.ID, display},
	}
	for _, c := range tries {
		_, err := e.enr.CheckCode(ctx, c.admin, c.code)
		if !aenIsTheOneRefusal(err) {
			t.Errorf("%s: err = %#v, want the one refusal (admin.ErrEnrolCodeInvalid itself)", c.name, err)
		}
	}
	// the control: each of those administrators' own live code passes, so the refusals above were the code's
	if _, err := e.enr.CheckCode(ctx, good.ID, good.Code); err != nil {
		t.Fatalf("control: the right code of a fresh administrator = %v", err)
	}
	if _, err := e.enr.CheckCode(ctx, other.ID, other.Code); err != nil {
		t.Fatalf("control: the other administrator's own code = %v", err)
	}
	// an administrator who is gone altogether is not a code error
	if _, err := e.enr.CheckCode(ctx, mnyUserA, good.Code); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a login that is no administrator = %v, want ErrNotAdmin", err)
	}
}

// TestAdminEnrol_TheCodeIsNowhereInTheDatabaseOrTheAuditLogButItsHash: after making and using a code, no table and no audit row holds the code in any spelling; the hash is in the one column that is meant to
// hold it (the control that the search can find a value that is there).
func TestAdminEnrol_TheCodeIsNowhereInTheDatabaseOrTheAuditLogButItsHash(t *testing.T) {
	e := newAenEnv(t)
	b := e.make("secret")
	e.enrol(b, aenSessA)
	if _, err := e.st.IssueEnrolmentCode(testCtx(t), mnyAdminA, b.ID, "issuing and looking for the code afterwards", 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	canonical, _ := enrolcode.Normalize(b.Code)
	for _, form := range aenForms(b.Code) {
		for _, tbl := range []string{"platform.admin_enrolment_codes", "platform.admin_factors", "platform.admin_sessions", "platform.admins", "platform.admin_audit"} {
			if n := e.int("SELECT count(*) FROM "+tbl+" t WHERE t::text ILIKE '%' || $1 || '%'", form); n != 0 {
				t.Fatalf("%s holds the code (%q) in %d row(s)", tbl, form, n)
			}
		}
	}
	// the control: the instrument finds the hash, which IS there
	if n := e.int("SELECT count(*) FROM platform.admin_enrolment_codes t WHERE t::text LIKE '%' || $1 || '%'", enrolcode.Hash(canonical)); n != 1 {
		t.Fatalf("the instrument found the code's hash in %d rows, want 1 (it cannot find what is there)", n)
	}
	// and the hash is not in the audit log either
	if n := e.int("SELECT count(*) FROM platform.admin_audit t WHERE t::text LIKE '%' || $1 || '%'", enrolcode.Hash(canonical)); n != 0 {
		t.Fatalf("the audit log holds the code's hash in %d rows", n)
	}
}

// TestAdminEnrol_ReissuingRemovesTheFactorAndRevokesTheSessionsAndOneLiveCodeRemains: an administrator who lost their authenticator gets a new code from another administrator. The registered factor is removed, every
// session is revoked at once (their token is refused by the store), the old code is not live, exactly ONE live code remains, the audit row says what was removed, and the administrator can enrol again with the
// new code and not with the old one. An administrator never issues their own code; one who is switched off, or unknown, is refused.
func TestAdminEnrol_ReissuingRemovesTheFactorAndRevokesTheSessionsAndOneLiveCodeRemains(t *testing.T) {
	e := newAenEnv(t)
	ctx := testCtx(t)
	b := e.make("lost")
	factor := e.enrol(b, aenSessA)
	if _, err := e.enr.CompleteVerification(ctx, b.ID, factor, aenSessB, time.Hour); err != nil { // a second sign-in
		t.Fatal(err)
	}
	if _, err := e.st.UnitCosts(aenCtx(t, aenSessA), b.ID); err != nil {
		t.Fatalf("control: the administrator acts before the reissue: %v", err)
	}
	if e.registered(b.ID) != 1 || e.liveSessions(b.ID) != 2 {
		t.Fatalf("precondition: %d registered factors and %d live sessions, want 1 and 2", e.registered(b.ID), e.liveSessions(b.ID))
	}

	mark := e.auditMark()
	res, err := e.st.IssueEnrolmentCode(ctx, mnyAdminA, b.ID, "lost the phone with the authenticator", 30*time.Minute)
	if err != nil {
		t.Fatalf("IssueEnrolmentCode: %v", err)
	}
	if res.FactorsRemoved != 1 || res.SessionsRevoked != 2 || res.Admin.HasFactor || res.Admin.Sessions != 0 || !res.Admin.Pending {
		t.Fatalf("the answer is %+v, want 1 factor removed, 2 sessions revoked, no factor, no session, a code pending", res)
	}
	if e.registered(b.ID) != 0 || e.liveSessions(b.ID) != 0 || e.liveCodes(b.ID) != 1 {
		t.Fatalf("after the reissue: %d registered factors, %d live sessions, %d live codes; want 0, 0, 1", e.registered(b.ID), e.liveSessions(b.ID), e.liveCodes(b.ID))
	}
	row := e.onlyAudit("reissuing a code", mark)
	e.wantAudit(row, mnyAdminA, "admin.enrolment_code.issue", "admin", b.ID, b.ID, "lost the phone with the authenticator")
	if !strings.Contains(row.Details, `"factors_removed": 1`) || !strings.Contains(row.Details, `"sessions_revoked": 2`) {
		t.Fatalf("the audit details %s do not say what was removed", row.Details)
	}
	for _, form := range append(aenForms(res.Code.Code), aenForms(b.Code)...) {
		if strings.Contains(row.Details, form) {
			t.Fatalf("the audit row holds a code (%q)", form)
		}
	}
	// the token of the signed-in administrator is refused AT ONCE (both sessions), the old code is dead, the new one works
	for _, s := range []string{aenSessA, aenSessB} {
		if _, err := e.st.UnitCosts(aenCtx(t, s), b.ID); !errors.Is(err, admin.ErrNoSession) {
			t.Errorf("session %s after the reissue = %v, want ErrNoSession", s, err)
		}
	}
	if _, err := e.enr.CheckCode(ctx, b.ID, b.Code); !aenIsTheOneRefusal(err) {
		t.Fatalf("the old code after the reissue = %v, want the one refusal", err)
	}
	e.enrolAgain(b, res.Code.Code, aenSessC)

	// an administrator never issues their own code, a switched-off administrator gets none, an unknown one gets none; nothing is written
	gone := e.make("gone")
	if _, err := e.st.DeactivateAdmin(ctx, mnyAdminA, gone.ID, "the test switches this administrator off"); err != nil {
		t.Fatal(err)
	}
	before := e.enrolWorld()
	for name, c := range map[string]struct {
		target string
		reason string
	}{"own code": {mnyAdminA, "own_code"}, "not active": {gone.ID, "not_active"}} {
		_, err := e.st.IssueEnrolmentCode(ctx, mnyAdminA, c.target, "a reissue that must be refused", 30*time.Minute)
		var ce *admin.ConflictError
		if !errors.Is(err, admin.ErrConflict) || !errors.As(err, &ce) || ce.Reason != c.reason {
			t.Errorf("%s: err = %v, want a conflict with the reason %s", name, err, c.reason)
		}
	}
	if _, err := e.st.IssueEnrolmentCode(ctx, mnyAdminA, mnyUserC, "a reissue for a customer", 30*time.Minute); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("a customer = %v, want ErrNotFound", err)
	}
	if e.enrolWorld() != before {
		t.Fatal("a refused reissue left something behind")
	}
}

// enrolAgain is the enrolment of an administrator whose code was reissued: the code is checked, the factor recorded and verified, the session given its row (the code is the new one's text).
func (e *aenEnv) enrolAgain(a aenMade, code, session string) {
	e.t.Helper()
	a.Code = code
	if factor := e.enrol(a, session); factor == "" {
		e.t.Fatal("no factor")
	}
	if e.registered(a.ID) != 1 || e.liveSessions(a.ID) != 1 {
		e.t.Fatalf("after enrolling again: %d registered factors and %d live sessions, want 1 and 1", e.registered(a.ID), e.liveSessions(a.ID))
	}
}

// TestAdminEnrol_EveryManagementActionWritesItsAuditRowInTheSameTransaction: with every audit insert refused by the database, making an administrator, issuing a code and switching one off each fail with the audit
// refusal and the world (administrators, codes, factors, sessions, the audit log) is exactly as before; the control is the same calls without the fault, each of which changes the world and writes ONE row.
func TestAdminEnrol_EveryManagementActionWritesItsAuditRowInTheSameTransaction(t *testing.T) {
	e := newAenEnv(t)
	ctx := testCtx(t)
	target := e.make("target")
	e.enrol(target, aenSessA)
	user := e.user("atomic@x.example.test")
	victim := e.make("victim")

	actions := []struct {
		name string
		do   func() error
	}{
		{"CreateAdmin", func() error {
			_, err := e.st.CreateAdmin(ctx, mnyAdminA, admin.CreateAdminReq{UserID: user, Reason: "an action whose audit row is refused"}, 30*time.Minute)
			return err
		}},
		{"IssueEnrolmentCode", func() error {
			_, err := e.st.IssueEnrolmentCode(ctx, mnyAdminA, target.ID, "an action whose audit row is refused", 30*time.Minute)
			return err
		}},
		{"DeactivateAdmin", func() error {
			_, err := e.st.DeactivateAdmin(ctx, mnyAdminA, victim.ID, "an action whose audit row is refused")
			return err
		}},
	}
	restore := e.failAuditInserts()
	for _, a := range actions {
		before := e.enrolWorld()
		if err := a.do(); !errors.Is(err, admin.ErrAuditUnavailable) {
			t.Errorf("%s with no audit row possible: err = %v, want ErrAuditUnavailable", a.name, err)
		}
		if after := e.enrolWorld(); after != before {
			t.Errorf("%s was refused for want of its audit row but left something behind: %s -> %s", a.name, before, after)
		}
	}
	restore()
	for _, a := range actions {
		before, mark := e.enrolWorld(), e.auditMark()
		if err := a.do(); err != nil {
			t.Fatalf("control: %s without the fault: %v", a.name, err)
		}
		if e.enrolWorld() == before {
			t.Errorf("control: %s succeeded and changed nothing: the test above would pass for an action that does nothing", a.name)
		}
		if n := len(e.auditAfter(mark)); n != 1 {
			t.Errorf("control: %s wrote %d audit rows, want exactly 1", a.name, n)
		}
	}
}

// TestAdminEnrol_DeactivatingRefusesAtOnceAndReactivatingStartsFromNothing: a switched-off administrator is refused by the admin check (ErrNotAdmin, before the session is looked at) and their sessions are
// revoked; no administrator switches themselves off (the store says so, and the database's function says so to anyone who calls it); the break-glass role cannot call the writers; making the same user an administrator
// again reactivates them with no factor, no session and a NEW code; making an active administrator one is ErrAlreadyExists. Every action has its audit row.
func TestAdminEnrol_DeactivatingRefusesAtOnceAndReactivatingStartsFromNothing(t *testing.T) {
	e := newAenEnv(t)
	ctx := testCtx(t)
	b := e.make("leaver")
	e.enrol(b, aenSessA)
	if _, err := e.st.UnitCosts(aenCtx(t, aenSessA), b.ID); err != nil {
		t.Fatalf("control: %v", err)
	}

	mark := e.auditMark()
	res, err := e.st.DeactivateAdmin(ctx, mnyAdminA, b.ID, "left the company")
	if err != nil || res.Admin.Active || res.SessionsRevoked != 1 {
		t.Fatalf("DeactivateAdmin = %+v, %v; want inactive and one session revoked", res, err)
	}
	e.wantAudit(e.onlyAudit("deactivating", mark), mnyAdminA, "admin.deactivate", "admin", b.ID, b.ID, "left the company")
	if _, err := e.st.UnitCosts(aenCtx(t, aenSessA), b.ID); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a switched-off administrator's call = %v, want ErrNotAdmin", err)
	}
	if st, _ := e.enr.Standing(ctx, b.ID, aenSessA); st.AdminID != "" {
		t.Fatalf("Standing of a switched-off administrator = %+v, want none", st)
	}
	if e.liveSessions(b.ID) != 0 {
		t.Fatal("a switched-off administrator still has a live session")
	}

	// refusals: twice, oneself, an unknown id (nothing is written)
	before := e.enrolWorld()
	var ce *admin.ConflictError
	if _, err := e.st.DeactivateAdmin(ctx, mnyAdminA, b.ID, "again, which must be refused"); !errors.As(err, &ce) || ce.Reason != "already_inactive" {
		t.Errorf("twice = %v, want a conflict (already_inactive)", err)
	}
	if _, err := e.st.DeactivateAdmin(ctx, mnyAdminA, mnyAdminA, "oneself, which must be refused"); !errors.As(err, &ce) || ce.Reason != "own_account" {
		t.Errorf("oneself = %v, want a conflict (own_account)", err)
	}
	if _, err := e.st.DeactivateAdmin(ctx, mnyAdminA, e.newUUID(), "an unknown id, which must be refused"); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("an unknown id = %v, want ErrNotFound", err)
	}
	if e.enrolWorld() != before {
		t.Fatal("a refused deactivation left something behind")
	}
	// the database's own function says the same to anyone who calls it: the platform's login (platform_app) and the break-glass role (which may not call it at all)
	if _, err := e.pool.Exec(ctx, "SELECT platform.admin_deactivate($1::uuid, $1::uuid)", mnyAdminA); err == nil || !strings.Contains(err.Error(), "admin_deactivate_not_oneself") && !strings.Contains(err.Error(), "does not switch themselves off") {
		t.Errorf("platform.admin_deactivate(a, a) as platform_app = %v, want the refusal of switching oneself off", err)
	}
	tx := rolesBegin(t, ctx, e.admin)
	rolesSwitch(t, ctx, tx, "platform_admin")
	if err := rolesTry(t, ctx, tx, "SELECT platform.admin_grant('"+mnyAdminA+"'::uuid, '"+mnyUserC+"'::uuid, 'x')"); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("platform.admin_grant as platform_admin = %v, want permission denied", err)
	}
	if err := rolesTry(t, ctx, tx, "SELECT platform.admin_deactivate('"+mnyAdminA+"'::uuid, '"+mnyAdminB+"'::uuid)"); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("platform.admin_deactivate as platform_admin = %v, want permission denied", err)
	}
	if err := tx.Rollback(ctx); err != nil { // the connection is the test's superuser one: leave the role switch behind, or the next setup statement runs as platform_admin
		t.Fatalf("rolling back the role switch: %v", err)
	}
	// platform_app can still do nothing to the table itself (the functions are the only way)
	if _, err := e.pool.Exec(ctx, "UPDATE platform.admins SET disabled_at = now() WHERE id = $1", mnyAdminB); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("a direct UPDATE of platform.admins as platform_app = %v, want permission denied", err)
	}

	// reactivating: the same user made an administrator again: no factor, no session, a new code; an active one is already one
	mark = e.auditMark()
	re, err := e.st.CreateAdmin(ctx, mnyAdminA, admin.CreateAdminReq{UserID: b.ID, Reason: "back from leave"}, 30*time.Minute)
	if err != nil || !re.Reactivated || !re.Admin.Active || re.Admin.HasFactor || re.Admin.Sessions != 0 || !re.Admin.Pending {
		t.Fatalf("CreateAdmin of a switched-off administrator = %+v, %v; want a reactivation with nothing left of before", re, err)
	}
	row := e.onlyAudit("reactivating", mark)
	if !strings.Contains(row.Details, `"reactivated": true`) {
		t.Fatalf("the audit row %s does not say it was a reactivation", row.Details)
	}
	if e.registered(b.ID) != 0 || e.liveCodes(b.ID) != 1 {
		t.Fatalf("after the reactivation: %d registered factors, %d live codes; want 0 and 1", e.registered(b.ID), e.liveCodes(b.ID))
	}
	if _, err := e.st.CreateAdmin(ctx, mnyAdminA, admin.CreateAdminReq{UserID: b.ID, Reason: "again, which must be refused"}, 30*time.Minute); !errors.Is(err, admin.ErrAlreadyExists) {
		t.Errorf("making an active administrator one = %v, want ErrAlreadyExists", err)
	}
	if _, err := e.st.CreateAdmin(ctx, mnyAdminA, admin.CreateAdminReq{UserID: e.newUUID(), Reason: "a user nobody has"}, 30*time.Minute); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("a user nobody has = %v, want ErrNotFound", err)
	}
	inactive := e.user("inactive-candidate@x.example.test")
	e.exec("UPDATE public.users SET is_active = false WHERE id = $1", inactive)
	if _, err := e.st.CreateAdmin(ctx, mnyAdminA, admin.CreateAdminReq{UserID: inactive, Reason: "an inactive user"}, 30*time.Minute); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("an inactive user = %v, want ErrNotFound", err)
	}
	if _, err := e.st.CreateAdmin(ctx, mnyAdminA, admin.CreateAdminReq{UserID: "00000000-0000-0000-0000-000000000000", Reason: "the system user"}, 30*time.Minute); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("the system user = %v, want ErrNotFound", err)
	}
	if _, err := e.st.CreateAdmin(ctx, mnyAdminA, admin.CreateAdminReq{UserID: e.user("x@x.example.test"), DisplayName: "bad\nname", Reason: "a name with a line break"}, 30*time.Minute); err == nil {
		t.Error("a display name with a line break was accepted")
	}
}

// TestAdminEnrol_TwoVerificationsOfTwoFactorsOfOneCodeRegisterExactlyOneAndTheOtherIsRefused: an administrator who enrolled twice with the same code (a lost QR code) has two unverified factors. Both verifications
// reach the code's row at once; the test holds that row, proves from pg_stat_activity that both backends are blocked on it, and lets go: exactly one wins (the code is used once, one factor is registered, one session
// has a row) and the other gets the one refusal and writes nothing. The control: each factor alone, on another administrator, verifies.
func TestAdminEnrol_TwoVerificationsOfTwoFactorsOfOneCodeRegisterExactlyOneAndTheOtherIsRefused(t *testing.T) {
	e := newAenEnv(t)
	ctx := testCtx(t)
	b := e.make("race")
	codeID, err := e.enr.CheckCode(ctx, b.ID, b.Code)
	if err != nil {
		t.Fatal(err)
	}
	f1, f2 := e.newUUID(), e.newUUID()
	for _, f := range []string{f1, f2} {
		if err := e.enr.RegisterFactor(ctx, b.ID, codeID, f); err != nil {
			t.Fatalf("RegisterFactor(%s): %v", f, err)
		}
	}
	holder := dial(t, e.s.DSN, nil)
	if _, err := holder.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, "SELECT 1 FROM platform.admin_enrolment_codes WHERE id = $1 FOR UPDATE", codeID); err != nil {
		t.Fatalf("the test cannot lock the code's row: %v", err)
	}
	released := false
	release := func(commit bool) {
		if released {
			return
		}
		released = true
		sql := "ROLLBACK"
		if commit {
			sql = "COMMIT"
		}
		if _, err := holder.Exec(ctx, sql); err != nil {
			t.Fatalf("the test cannot end its transaction: %v", err)
		}
	}
	t.Cleanup(func() { release(false) })

	type outcome struct {
		first bool
		err   error
	}
	done := make(chan outcome, 2)
	for i, f := range []string{f1, f2} {
		f, session := f, []string{aenSessA, aenSessB}[i]
		go func() {
			first, err := e.enr.CompleteVerification(ctx, b.ID, f, session, time.Hour)
			done <- outcome{first, err}
		}()
	}
	ws, blocked := e.waitUntil(20*time.Second, func(ws []mnyWait) bool {
		pids := map[int32]bool{}
		for _, w := range ws {
			if w.Event == "transactionid" || w.Event == "tuple" {
				pids[w.PID] = true
			}
		}
		return len(pids) >= 2
	})
	early := len(done)
	release(true)
	var got []outcome
	for i := 0; i < 2; i++ {
		select {
		case o := <-done:
			got = append(got, o)
		case <-time.After(60 * time.Second):
			t.Fatal("a verification did not return within 60s after the lock was released")
		}
	}
	if !blocked || early != 0 {
		t.Fatalf("NOT CONTENDED: the two verifications were not both held on the code's row (blocked: %v, returned meanwhile: %d; %s)", blocked, early, mnyDescribe(ws))
	}
	wins, refusals := 0, 0
	for _, o := range got {
		switch {
		case o.err == nil && o.first:
			wins++
		case aenIsTheOneRefusal(o.err):
			refusals++
		default:
			t.Errorf("an outcome of the race is (%v, %v), want a win or the one refusal", o.first, o.err)
		}
	}
	if wins != 1 || refusals != 1 {
		t.Fatalf("%d wins and %d refusals, want exactly one of each", wins, refusals)
	}
	if e.registered(b.ID) != 1 || e.liveSessions(b.ID) != 1 || e.int("SELECT count(*) FROM platform.admin_enrolment_codes WHERE id = $1 AND used_at IS NOT NULL", codeID) != 1 {
		t.Fatalf("after the race: %d registered factors, %d live sessions; want 1 and 1, and the code used once", e.registered(b.ID), e.liveSessions(b.ID))
	}
	// the control: without the contention each factor, on its own administrator, verifies
	for _, label := range []string{"solo-one", "solo-two"} {
		a := e.make(label)
		e.enrol(a, aenSessA)
	}
}
