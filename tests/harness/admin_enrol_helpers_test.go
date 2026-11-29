//go:build harness

package harness

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/enrolcode"
)

// Helpers of the tests of the administrators' enrolment and sessions (Phase 8, A2 and A3: admin_enrol_*_test.go, admin_session_*_test.go). Every name starts with `aen` so that it cannot clash with the helpers of the
// other files of this package.
//
// The shape: the users fixtures (newAduEnv: a migrated scratch database of its own, a SUPERUSER connection that only seeds and observes, the admin store over a pool of REAL logins as platform_app) with the
// enrolment half of the store (admin.Enrolment). Administrators made by CreateAdmin are the REAL thing (a real code, no session row until a real verification); administrator A of the money fixtures (mnyAdminA)
// is the one who acts, with the harness's session (adminTestSession).

type aenEnv struct {
	*aduEnv
	enr *admin.Enrolment
	seq *atomic.Int64
}

func newAenEnv(t *testing.T) *aenEnv {
	t.Helper()
	e := &aenEnv{aduEnv: newAduEnv(t), seq: new(atomic.Int64)}
	e.enr = e.st.Enrolment()
	return e
}

// at returns the same environment reporting to t (a subtest must fail ITS OWN T).
func (e *aenEnv) at(t *testing.T) *aenEnv {
	return &aenEnv{aduEnv: e.aduEnv.at(t), enr: e.enr, seq: e.seq}
}

// the sessions the tests give their tokens (every one a canonical uuid)
const (
	aenSessA = "5e55e550-0000-4000-8000-0000000000c1"
	aenSessB = "5e55e550-0000-4000-8000-0000000000c2"
	aenSessC = "5e55e550-0000-4000-8000-0000000000c3"
)

// ctxIn is the test's context with the session of a token.
func aenCtx(t *testing.T, session string) context.Context {
	t.Helper()
	return admin.WithSession(testCtx(t), session)
}

// newUUID is a fresh uuid made by the database.
func (e *aenEnv) newUUID() string {
	e.t.Helper()
	return e.str("SELECT gen_random_uuid()::text")
}

// made is an administrator the way an administrator makes one: through CreateAdmin, as administrator A with the harness's session.
type aenMade struct {
	ID      string
	Email   string
	Code    string // what the answer showed, once
	Expires string
}

func (e *aenEnv) make(label string) aenMade {
	e.t.Helper()
	email := fmt.Sprintf("aen-%s-%d@x.example.test", label, e.seq.Add(1))
	user := e.user(email)
	res, err := e.st.CreateAdmin(testCtx(e.t), mnyAdminA, admin.CreateAdminReq{UserID: user, DisplayName: "Enrol " + label, Reason: "an enrolment test: a new colleague"}, 30*time.Minute)
	if err != nil {
		e.t.Fatalf("CreateAdmin(%s): %v", label, err)
	}
	return aenMade{ID: user, Email: email, Code: res.Code.Code, Expires: res.Code.ExpiresAt.String()}
}

// enrol walks an administrator through the first enrolment as the session routes do it: the code is checked, the factor recorded and verified, the session given its row. It returns the factor.
func (e *aenEnv) enrol(a aenMade, session string) string {
	e.t.Helper()
	ctx := testCtx(e.t)
	codeID, err := e.enr.CheckCode(ctx, a.ID, a.Code)
	if err != nil {
		e.t.Fatalf("CheckCode(%s): %v", a.ID, err)
	}
	factor := e.newUUID()
	if err := e.enr.RegisterFactor(ctx, a.ID, codeID, factor); err != nil {
		e.t.Fatalf("RegisterFactor(%s): %v", a.ID, err)
	}
	if first, err := e.enr.CompleteVerification(ctx, a.ID, factor, session, 12*time.Hour); err != nil || !first {
		e.t.Fatalf("CompleteVerification(%s) = %v, %v; want the first verification of the factor", a.ID, first, err)
	}
	return factor
}

// ageCode makes the live code of an administrator expire an hour ago, as only the owner can: the guard trigger that refuses a change of the window is switched off for the one statement.
func (e *aenEnv) ageCode(adminID string) {
	e.t.Helper()
	ctx := testCtx(e.t)
	tx, err := e.admin.Begin(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, sql := range []string{
		"ALTER TABLE platform.admin_enrolment_codes DISABLE TRIGGER admin_enrolment_codes_guard_update",
		fmt.Sprintf("UPDATE platform.admin_enrolment_codes SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 hour' WHERE admin_id = '%s' AND used_at IS NULL AND superseded_at IS NULL", adminID),
		"ALTER TABLE platform.admin_enrolment_codes ENABLE TRIGGER admin_enrolment_codes_guard_update",
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			e.t.Fatalf("%s: %v", sql, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		e.t.Fatal(err)
	}
}

// ageSession makes a session's row run out an hour ago (verified two hours ago), the same way.
func (e *aenEnv) ageSession(adminID, session string) {
	e.t.Helper()
	ctx := testCtx(e.t)
	tx, err := e.admin.Begin(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, sql := range []string{
		"ALTER TABLE platform.admin_sessions DISABLE TRIGGER admin_sessions_guard_update",
		fmt.Sprintf("UPDATE platform.admin_sessions SET created_at = now() - interval '3 hours', verified_at = now() - interval '2 hours', expires_at = now() - interval '1 hour' WHERE admin_id = '%s' AND session_id = '%s'", adminID, session),
		"ALTER TABLE platform.admin_sessions ENABLE TRIGGER admin_sessions_guard_update",
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			e.t.Fatalf("%s: %v", sql, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		e.t.Fatal(err)
	}
}

// revokeSession revokes a row the way the platform does (the application's own statement, as the superuser: nothing here is about the privilege).
func (e *aenEnv) revokeSession(adminID, session string) {
	e.t.Helper()
	if n := e.exec("UPDATE platform.admin_sessions SET revoked_at = now() WHERE admin_id = $1 AND session_id = $2 AND revoked_at IS NULL", adminID, session).RowsAffected(); n != 1 {
		e.t.Fatalf("fixture: %d session rows were revoked for %s/%s, want 1", n, adminID, session)
	}
}

// liveCodes counts an administrator's live codes (unused, not replaced; the end is not looked at).
func (e *aenEnv) liveCodes(adminID string) int64 {
	return e.int("SELECT count(*) FROM platform.admin_enrolment_codes WHERE admin_id = $1 AND used_at IS NULL AND superseded_at IS NULL", adminID)
}

// registered counts an administrator's registered factors (verified, not removed).
func (e *aenEnv) registered(adminID string) int64 {
	return e.int("SELECT count(*) FROM platform.admin_factors WHERE admin_id = $1 AND verified_at IS NOT NULL AND removed_at IS NULL", adminID)
}

// liveSessions counts an administrator's live sessions as the platform judges them.
func (e *aenEnv) liveSessions(adminID string) int64 {
	return e.int("SELECT count(*) FROM platform.admin_sessions WHERE admin_id = $1 AND revoked_at IS NULL AND expires_at > now()", adminID)
}

// enrolWorld is a fingerprint of everything the management actions could change: the administrators, their codes, factors and sessions, and the audit log. Two equal fingerprints mean nothing was written.
func (e *aenEnv) enrolWorld() string { return aenWorld(e.mnyEnv) }

// aenWorld is enrolWorld for any of the money fixtures.
func aenWorld(e *mnyEnv) string {
	e.t.Helper()
	return e.str(`SELECT concat_ws('/',
		(SELECT count(*) FROM platform.admin_audit)::text,
		COALESCE((SELECT md5(string_agg(id::text || ':' || COALESCE(disabled_at::text, '-') || ':' || display_name, ',' ORDER BY id)) FROM platform.admins), '-'),
		COALESCE((SELECT md5(string_agg(id::text || ':' || code_hash || ':' || COALESCE(used_at::text, '-') || ':' || COALESCE(superseded_at::text, '-'), ',' ORDER BY id)) FROM platform.admin_enrolment_codes), '-'),
		COALESCE((SELECT md5(string_agg(factor_id::text || ':' || COALESCE(verified_at::text, '-') || ':' || COALESCE(removed_at::text, '-'), ',' ORDER BY factor_id)) FROM platform.admin_factors), '-'),
		COALESCE((SELECT md5(string_agg(session_id::text || ':' || admin_id::text || ':' || COALESCE(revoked_at::text, '-') || ':' || expires_at::text || ':' || verified_at::text, ',' ORDER BY session_id, admin_id)) FROM platform.admin_sessions), '-'))`)
}

// same checks that an error is exactly the one refusal of every wrong code (the sentinel itself, not a wrapped or detailed one).
func aenIsTheOneRefusal(err error) bool { return err == admin.ErrEnrolCodeInvalid }

// aenForms are the spellings of a code that must be nowhere in the database or the audit log: what a person is shown, the canonical form and its upper-case.
func aenForms(code string) []string {
	canonical, _ := enrolcode.Normalize(code)
	return []string{code, canonical, strings.ToUpper(canonical), strings.ToLower(code)}
}
