//go:build harness

package harness

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/coldmail-platform/platform/internal/admin"
)

// THE TEST ALERT'S AUDIT ROW AGAINST A REAL POSTGRES (Phase 8, chunk A4): admin.Store.AuditAlertTest as platform_app, on a migrated scratch database. These run in the db-tests workflow (no module needed). The rows
// are read back by a SUPERUSER connection, which is how a test sees what the store wrote and not what it says it wrote. Every refusal has a control beside it: the same call with the cause removed writes its row.

const altKey = "test:0123456789abcdef0123456789abcdef"

type altRow struct {
	AdminID      string         `json:"admin_id"`
	EntryType    string         `json:"entry_type"`
	Action       string         `json:"action"`
	TargetType   string         `json:"target_type"`
	TargetID     string         `json:"target_id"`
	TargetUserID *string        `json:"target_user_id"`
	Reason       string         `json:"reason"`
	Details      map[string]any `json:"details"`
}

func altRows(t *testing.T, e *mnyEnv) []altRow {
	t.Helper()
	var out []altRow
	for _, raw := range e.rows(`SELECT row_to_json(a)::text FROM platform.admin_audit a WHERE action = 'alert.test' ORDER BY id`) {
		var r altRow
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatalf("the audit row is not JSON: %v: %s", err, raw)
		}
		out = append(out, r)
	}
	return out
}

// TestAdmin_AlertTest_TheRowIsWrittenAsPlatformAppWithTheKeyAndTheDeliveryOnly: with a reason and without, for both deliveries, the row is exactly the documented one and names no user.
func TestAdmin_AlertTest_TheRowIsWrittenAsPlatformAppWithTheKeyAndTheDeliveryOnly(t *testing.T) {
	e := newMnyEnv(t)
	var cu, su string
	if err := e.pool.QueryRow(testCtx(t), "SELECT current_user, session_user").Scan(&cu, &su); err != nil || cu != "platform_app" || su != "platform_app" {
		t.Fatalf("the store's pool is %q/%q (%v), want platform_app", cu, su, err)
	}
	store := admin.New(e.pool)
	cases := []struct{ reason, wantReason, delivery string }{
		{"checking the receiver after the change", "checking the receiver after the change", "webhook"},
		{"  padded reason  ", "padded reason", "webhook"},
		{"", "alert test", "log_only"},
		{"   ", "alert test", "webhook"},
	}
	for i, c := range cases {
		if err := store.AuditAlertTest(testCtx(t), mnyAdminA, c.reason, altKey, c.delivery); err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	rows := altRows(t, e)
	if len(rows) != len(cases) {
		t.Fatalf("%d rows, want %d", len(rows), len(cases))
	}
	for i, c := range cases {
		r := rows[i]
		if r.AdminID != mnyAdminA || r.EntryType != "action" || r.Action != "alert.test" || r.TargetType != "alert" || r.TargetID != altKey || r.TargetUserID != nil || r.Reason != c.wantReason {
			t.Errorf("row %d = %+v", i, r)
		}
		if len(r.Details) != 2 || r.Details["key"] != altKey || r.Details["delivery"] != c.delivery {
			t.Errorf("row %d details %v, want exactly key and delivery", i, r.Details)
		}
	}
}

// TestAdmin_AlertTest_ADisabledAdminAndABadInputWriteNothing: the store checks the admin row inside its own transaction, so a disabled admin gets admin.ErrNotAdmin and no row; a refused input (a short reason, a key
// that is not a test key, a delivery nobody defined) is refused before the database. The control is the other, active administrator, whose row is written.
func TestAdmin_AlertTest_ADisabledAdminAndABadInputWriteNothing(t *testing.T) {
	e := newMnyEnv(t)
	store := admin.New(e.pool)
	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", mnyAdminA)
	if err := store.AuditAlertTest(testCtx(t), mnyAdminA, "", altKey, "webhook"); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a disabled administrator: got %v, want admin.ErrNotAdmin", err)
	}
	if err := store.AuditAlertTest(testCtx(t), "0f0f0f0f-0000-4000-8000-000000000000", "", altKey, "webhook"); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a user who is no administrator: got %v, want admin.ErrNotAdmin", err)
	}
	for name, call := range map[string]func() error{
		"a two-character reason": func() error { return store.AuditAlertTest(testCtx(t), mnyAdminB, "ab", altKey, "webhook") },
		"a key of another kind":  func() error { return store.AuditAlertTest(testCtx(t), mnyAdminB, "", "job_stale:1", "webhook") },
		"a delivery nobody has":  func() error { return store.AuditAlertTest(testCtx(t), mnyAdminB, "", altKey, "email") },
	} {
		if err := call(); err == nil || errors.Is(err, admin.ErrAuditUnavailable) {
			t.Errorf("%s: got %v, want a refusal decided before the database", name, err)
		}
	}
	if n := len(altRows(t, e)); n != 0 {
		t.Fatalf("%d rows were written by calls that must write none", n)
	}
	// the control: the other administrator is served
	if err := store.AuditAlertTest(testCtx(t), mnyAdminB, "", altKey, "webhook"); err != nil {
		t.Fatalf("control: an active administrator was refused: %v", err)
	}
	if rows := altRows(t, e); len(rows) != 1 || rows[0].AdminID != mnyAdminB {
		t.Fatalf("control: rows = %+v", rows)
	}
}

// TestAdmin_AlertTest_ARowThatCannotBeWrittenIsAuditUnavailableAndTheCallerSendsNothing: the privilege taken away, a closed pool; the control is the same call once the cause is gone.
func TestAdmin_AlertTest_ARowThatCannotBeWrittenIsAuditUnavailableAndTheCallerSendsNothing(t *testing.T) {
	e := newMnyEnv(t)
	store := admin.New(e.pool)
	e.exec("REVOKE INSERT ON platform.admin_audit FROM platform_app")
	if err := store.AuditAlertTest(testCtx(t), mnyAdminA, "", altKey, "webhook"); !errors.Is(err, admin.ErrAuditUnavailable) || errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("with no INSERT privilege: got %v, want admin.ErrAuditUnavailable", err)
	}
	if n := len(altRows(t, e)); n != 0 {
		t.Fatalf("%d rows exist after the refusal", n)
	}
	e.exec("GRANT INSERT ON platform.admin_audit TO platform_app")
	if err := store.AuditAlertTest(testCtx(t), mnyAdminA, "", altKey, "webhook"); err != nil {
		t.Fatalf("control: %v", err)
	}
	if n := len(altRows(t, e)); n != 1 {
		t.Fatalf("control: %d rows, want 1", n)
	}
	closed := admin.New(mnyPool(t, e.s.DSN))
	closed.Pool().Close()
	if err := closed.AuditAlertTest(testCtx(t), mnyAdminA, "", altKey, "webhook"); !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("a closed pool: got %v, want admin.ErrAuditUnavailable", err)
	}
}
