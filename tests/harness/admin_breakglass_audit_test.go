//go:build harness

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/coldmail-platform/platform/internal/admin"
)

// THE BREAK-GLASS AUDIT WRITER AGAINST A REAL POSTGRES (Phase 7, chunk C9): admin.Store.AuditBreakGlass as platform_app, on a migrated scratch database. These run in the db-tests workflow (no module needed).
// The rows are read back by a SUPERUSER connection, which is how a test sees what the store wrote and not what it says it wrote. Every refusal has a control beside it: the same call with the cause removed
// writes its row.

const (
	bghAccount = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	bghReason  = "customer lost the password of the mailbox"
)

// bghRows reads the break-glass rows of the scratch database, oldest first, one JSON text each (the whole row, so a test can search all of it).
func bghRows(t *testing.T, e *mnyEnv) []string {
	t.Helper()
	return e.rows(`SELECT row_to_json(a)::text FROM platform.admin_audit a WHERE action = 'm3.break_glass.reveal' ORDER BY id`)
}

type bghRow struct {
	AdminID      string         `json:"admin_id"`
	EntryType    string         `json:"entry_type"`
	Action       string         `json:"action"`
	TargetType   string         `json:"target_type"`
	TargetID     string         `json:"target_id"`
	TargetUserID string         `json:"target_user_id"`
	Reason       string         `json:"reason"`
	Details      map[string]any `json:"details"`
}

func bghParse(t *testing.T, row string) bghRow {
	t.Helper()
	var r bghRow
	if err := json.Unmarshal([]byte(row), &r); err != nil {
		t.Fatalf("the audit row is not JSON: %v: %s", err, row)
	}
	return r
}

// TestAdmin_BreakGlass_TheThreeKindsOfRowAreWrittenAsPlatformAppWithIdsAndOneWordOnly: requested, revealed and failed rows, each exactly as documented, written through the pool of real platform_app logins.
func TestAdmin_BreakGlass_TheThreeKindsOfRowAreWrittenAsPlatformAppWithIdsAndOneWordOnly(t *testing.T) {
	e := newMnyEnv(t)
	var cu, su string
	if err := e.pool.QueryRow(testCtx(t), "SELECT current_user, session_user").Scan(&cu, &su); err != nil || cu != "platform_app" || su != "platform_app" {
		t.Fatalf("the store's pool is %q/%q (%v), want platform_app: the rows must be written with the service's own privileges", cu, su, err)
	}
	store := admin.New(e.pool)
	rows := []struct {
		e       admin.BreakGlassAudit
		outcome string
		failure any
	}{
		{admin.BreakGlassAudit{AccountID: bghAccount, OwnerUserID: mnyUserA, Reason: bghReason, Outcome: admin.BreakGlassRequested}, "requested", nil},
		{admin.BreakGlassAudit{AccountID: bghAccount, OwnerUserID: mnyUserA, Reason: "  " + bghReason + "  ", Outcome: admin.BreakGlassRevealed}, "revealed", nil},
		{admin.BreakGlassAudit{AccountID: bghAccount, OwnerUserID: mnyUserA, Reason: bghReason, Outcome: admin.BreakGlassFailed, Failure: "unsupported"}, "failed", "unsupported"},
	}
	for _, r := range rows {
		if err := store.AuditBreakGlass(testCtx(t), mnyAdminA, r.e); err != nil {
			t.Fatalf("AuditBreakGlass(%s): %v", r.outcome, err)
		}
	}
	got := bghRows(t, e)
	if len(got) != 3 {
		t.Fatalf("%d rows, want 3: %v", len(got), got)
	}
	for i, r := range rows {
		row := bghParse(t, got[i])
		want := map[string]any{"account_id": bghAccount, "outcome": r.outcome}
		if r.failure != nil {
			want["failure"] = r.failure
		}
		if row.AdminID != mnyAdminA || row.EntryType != "action" || row.Action != "m3.break_glass.reveal" || row.TargetType != "m3_account" || row.TargetID != bghAccount ||
			row.TargetUserID != mnyUserA || row.Reason != bghReason {
			t.Errorf("row %d = %+v", i, row)
		}
		if len(row.Details) != len(want) {
			t.Errorf("row %d details %v, want exactly %v", i, row.Details, want)
		}
		for k, v := range want {
			if row.Details[k] != v {
				t.Errorf("row %d details %v, want %v", i, row.Details, want)
			}
		}
	}
	// the database says the same, from its own side
	if n := e.int(`SELECT count(*) FROM platform.admin_audit WHERE action = 'm3.break_glass.reveal' AND entry_type = 'action' AND admin_id = $1 AND target_user_id = $2`, mnyAdminA, mnyUserA); n != 3 {
		t.Errorf("%d rows are the admin's, about the owner, as actions: want 3", n)
	}
}

// TestAdmin_BreakGlass_ADisabledAdminIsRefusedAndNothingIsWritten: the store checks the admin row inside its own transaction, so a disabled admin gets admin.ErrNotAdmin and no row; the paired control is the other,
// active administrator, whose row is written. The second case is the disabling BETWEEN the first and the second row: the second is refused (the secret would be dropped by the Service) and only the first stands.
func TestAdmin_BreakGlass_ADisabledAdminIsRefusedAndNothingIsWritten(t *testing.T) {
	e := newMnyEnv(t)
	store := admin.New(e.pool)
	in := admin.BreakGlassAudit{AccountID: bghAccount, OwnerUserID: mnyUserA, Reason: bghReason, Outcome: admin.BreakGlassRequested}
	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", mnyAdminA)
	if err := store.AuditBreakGlass(testCtx(t), mnyAdminA, in); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a disabled administrator: got %v, want admin.ErrNotAdmin", err)
	}
	if n := len(bghRows(t, e)); n != 0 {
		t.Fatalf("%d rows were written for a disabled administrator", n)
	}
	if err := store.AuditBreakGlass(testCtx(t), "0f0f0f0f-0000-4000-8000-000000000000", in); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a user who is no administrator: got %v, want admin.ErrNotAdmin", err)
	}
	// the control: the other administrator is served
	if err := store.AuditBreakGlass(testCtx(t), mnyAdminB, in); err != nil {
		t.Fatalf("control: an active administrator was refused: %v", err)
	}
	if n := len(bghRows(t, e)); n != 1 {
		t.Fatalf("control: %d rows, want 1", n)
	}
	// disabled between the rows
	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", mnyAdminB)
	second := in
	second.Outcome = admin.BreakGlassRevealed
	if err := store.AuditBreakGlass(testCtx(t), mnyAdminB, second); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("the second row of an administrator disabled in between: got %v, want admin.ErrNotAdmin", err)
	}
	if n := len(bghRows(t, e)); n != 1 {
		t.Fatalf("%d rows after the refused second row, want the first alone", n)
	}
}

// TestAdmin_BreakGlass_ARowThatCannotBeWrittenIsAuditUnavailableAndWritesNothing: the database refuses the insert (the grant is taken away; the owner is no user), the store says ErrAuditUnavailable and nothing is
// left behind; the control is the same call once the cause is gone.
func TestAdmin_BreakGlass_ARowThatCannotBeWrittenIsAuditUnavailableAndWritesNothing(t *testing.T) {
	e := newMnyEnv(t)
	store := admin.New(e.pool)
	in := admin.BreakGlassAudit{AccountID: bghAccount, OwnerUserID: mnyUserA, Reason: bghReason, Outcome: admin.BreakGlassRequested}

	// an owner that is no user: the row's foreign key refuses it
	unknownOwner := in
	unknownOwner.OwnerUserID = mnyNobody
	if err := store.AuditBreakGlass(testCtx(t), mnyAdminA, unknownOwner); !errors.Is(err, admin.ErrAuditUnavailable) || errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("an owner that is no user: got %v, want admin.ErrAuditUnavailable", err)
	}
	// the privilege taken away
	e.exec("REVOKE INSERT ON platform.admin_audit FROM platform_app")
	if err := store.AuditBreakGlass(testCtx(t), mnyAdminA, in); !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("with no INSERT privilege: got %v, want admin.ErrAuditUnavailable", err)
	}
	if n := len(bghRows(t, e)); n != 0 {
		t.Fatalf("%d rows exist after the refusals", n)
	}
	// the control: the privilege and a real owner, and the same call writes its row
	e.exec("GRANT INSERT ON platform.admin_audit TO platform_app")
	if err := store.AuditBreakGlass(testCtx(t), mnyAdminA, in); err != nil {
		t.Fatalf("control: %v", err)
	}
	if n := len(bghRows(t, e)); n != 1 {
		t.Fatalf("control: %d rows, want 1", n)
	}
	// a pool that was closed: the same answer
	closed := admin.New(mnyPool(t, e.s.DSN))
	closed.Pool().Close()
	if err := closed.AuditBreakGlass(testCtx(t), mnyAdminA, in); !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("a closed pool: got %v, want admin.ErrAuditUnavailable", err)
	}
}

// TestAdmin_BreakGlass_TheStoreRefusesWhatIsWrongBeforeTheDatabaseAndTheDatabaseKeepsNoRow: a blank reason, a malformed id and an outcome nobody defined write nothing.
func TestAdmin_BreakGlass_TheStoreRefusesWhatIsWrongBeforeTheDatabaseAndTheDatabaseKeepsNoRow(t *testing.T) {
	e := newMnyEnv(t)
	store := admin.New(e.pool)
	good := admin.BreakGlassAudit{AccountID: bghAccount, OwnerUserID: mnyUserA, Reason: bghReason, Outcome: admin.BreakGlassRequested}
	for name, mut := range map[string]func(*admin.BreakGlassAudit){
		"a blank reason":      func(a *admin.BreakGlassAudit) { a.Reason = "   " },
		"a reason of 2":       func(a *admin.BreakGlassAudit) { a.Reason = "ab" },
		"a reason of 501":     func(a *admin.BreakGlassAudit) { a.Reason = strings.Repeat("x", 501) },
		"a malformed account": func(a *admin.BreakGlassAudit) { a.AccountID = "x" },
		"a malformed owner":   func(a *admin.BreakGlassAudit) { a.OwnerUserID = "x" },
		"an unknown outcome":  func(a *admin.BreakGlassAudit) { a.Outcome = "shown" },
		"a failure that is a sentence": func(a *admin.BreakGlassAudit) {
			a.Outcome, a.Failure = admin.BreakGlassFailed, "smtp.example.test refused the login"
		},
	} {
		in := good
		mut(&in)
		if err := store.AuditBreakGlass(testCtx(t), mnyAdminA, in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if n := len(bghRows(t, e)); n != 0 {
		t.Fatalf("%d rows exist after the refusals", n)
	}
	if err := store.AuditBreakGlass(context.Background(), mnyAdminA, good); err != nil || len(bghRows(t, e)) != 1 {
		t.Fatalf("control: %v with %d rows", err, len(bghRows(t, e)))
	}
}
