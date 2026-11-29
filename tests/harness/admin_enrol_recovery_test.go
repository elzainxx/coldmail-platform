//go:build harness

package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/enrolcode"
)

// Phase 8, A2: the operator's recovery of an administrator who cannot enrol (the code was lost or ended, or the ONLY administrator lost the authenticator and so nobody can issue a code). Docs/install.md, "The first
// administrator", gives the operator a few statements to run as the owner of the tables. This test READS them out of the document (the block that starts at `SET ROLE platform_owner;` and ends at `COMMIT;`),
// fills in the two placeholders and runs them against a real database, so a document that says a statement the database refuses, or that stops doing what it says, is red.

// aenRecoverySQL is the document's block, with the indentation of the list taken off.
func aenRecoverySQL(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(requireEnv(t, envRepoRoot), "Docs", "install.md"))
	if err != nil {
		t.Fatalf("cannot read Docs/install.md (a test that cannot run must fail): %v", err)
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var out []string
	in := false
	for _, l := range lines {
		s := strings.TrimSpace(l)
		if !in && s == "SET ROLE platform_owner;" {
			in = true
		}
		if in {
			out = append(out, s)
			if s == "COMMIT;" {
				return strings.Join(out, "\n")
			}
		}
	}
	t.Fatal("Docs/install.md has no block that starts at `SET ROLE platform_owner;` and ends at `COMMIT;`: the operator's recovery is missing from the document")
	return ""
}

func TestAdminEnrol_TheOperatorsRecoveryInTheInstallDocumentWorks(t *testing.T) {
	template := aenRecoverySQL(t)
	for _, want := range []string{"<id>", "<the 32 characters>", "admin_enrolment_codes", "admin_factors", "admin_sessions", "sha256(", "BEGIN;"} {
		if !strings.Contains(template, want) {
			t.Fatalf("the document's recovery block does not say %q:\n%s", want, template)
		}
	}
	e := newAenEnv(t)
	ctx := testCtx(t)
	t.Cleanup(func() { _, _ = e.admin.Exec(ctx, "RESET ROLE") })

	run := func(adminID string) string {
		t.Helper()
		display, _, err := enrolcode.New()
		if err != nil {
			t.Fatal(err)
		}
		canonical, _ := enrolcode.Normalize(display) // 32 lower-case hexadecimal characters, as `openssl rand -hex 16` makes them
		sql := strings.NewReplacer("<id>", adminID, "<the 32 characters>", canonical).Replace(template)
		if strings.Contains(sql, "<") {
			t.Fatalf("a placeholder is left in the statements:\n%s", sql)
		}
		if _, err := e.admin.Exec(ctx, sql); err != nil { // no arguments: one simple query, so the BEGIN and COMMIT of the block are the transaction
			t.Fatalf("the document's statements failed: %v\n%s", err, sql)
		}
		if _, err := e.admin.Exec(ctx, "RESET ROLE"); err != nil {
			t.Fatal(err)
		}
		return canonical
	}

	// (1) the only administrator lost the authenticator: registered factor, live sessions, a used code
	lost := e.make("lost-everything")
	e.enrol(lost, aenSessA)
	if _, err := e.enr.CompleteVerification(ctx, lost.ID, e.str("SELECT factor_id::text FROM platform.admin_factors WHERE admin_id = $1", lost.ID), aenSessB, time.Hour); err != nil {
		t.Fatal(err)
	}
	if e.registered(lost.ID) != 1 || e.liveSessions(lost.ID) != 2 || e.liveCodes(lost.ID) != 0 {
		t.Fatalf("precondition: %d registered, %d live sessions, %d live codes; want 1, 2, 0", e.registered(lost.ID), e.liveSessions(lost.ID), e.liveCodes(lost.ID))
	}
	code := run(lost.ID)
	if e.registered(lost.ID) != 0 || e.liveSessions(lost.ID) != 0 || e.liveCodes(lost.ID) != 1 {
		t.Fatalf("after the recovery: %d registered, %d live sessions, %d live codes; want 0, 0, 1", e.registered(lost.ID), e.liveSessions(lost.ID), e.liveCodes(lost.ID))
	}
	var life time.Duration
	var issuedByNull bool
	if err := e.admin.QueryRow(ctx, "SELECT expires_at - created_at, issued_by IS NULL FROM platform.admin_enrolment_codes WHERE admin_id = $1 AND used_at IS NULL AND superseded_at IS NULL", lost.ID).Scan(&life, &issuedByNull); err != nil || life != 30*time.Minute || !issuedByNull {
		t.Fatalf("the new code lives %v (issued by nobody: %v, %v); want 30 minutes", life, issuedByNull, err)
	}
	if _, err := e.enr.CheckCode(ctx, lost.ID, code); err != nil {
		t.Fatalf("the operator's code does not work: %v", err)
	}
	if _, err := e.enr.CheckCode(ctx, lost.ID, lost.Code); !aenIsTheOneRefusal(err) {
		t.Fatalf("the old, used code after the recovery = %v, want the one refusal", err)
	}
	if st, _ := e.enr.Standing(ctx, lost.ID, aenSessA); st.FactorID != "" || st.SessionLive {
		t.Fatalf("after the recovery Standing = %+v, want no factor and no live session", st)
	}
	// the administrator enrols again with it, as anyone would
	again := lost
	again.Code = code
	e.enrol(again, aenSessC)
	if e.registered(lost.ID) != 1 || e.liveSessions(lost.ID) != 1 {
		t.Fatalf("after enrolling with the operator's code: %d registered, %d live sessions; want 1 and 1", e.registered(lost.ID), e.liveSessions(lost.ID))
	}

	// (2) the code was lost before it was used: the live one is replaced, and the old one is dead
	fresh := e.make("lost-the-code")
	code2 := run(fresh.ID)
	if e.liveCodes(fresh.ID) != 1 {
		t.Fatalf("%d live codes after the recovery, want exactly 1 (the live code of an administrator is one)", e.liveCodes(fresh.ID))
	}
	if _, err := e.enr.CheckCode(ctx, fresh.ID, fresh.Code); !aenIsTheOneRefusal(err) {
		t.Fatalf("the lost code after the recovery = %v, want the one refusal", err)
	}
	if _, err := e.enr.CheckCode(ctx, fresh.ID, code2); err != nil {
		t.Fatalf("the operator's code does not work: %v", err)
	}
	// and what the operator did is an operator's act on the database: it leaves no audit row of the platform's (the document says so)
	if !strings.Contains(readInstallDoc(t), "leaves no audit row") {
		t.Fatal("the document does not say that the recovery leaves no audit row of the platform's")
	}
}

func readInstallDoc(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(requireEnv(t, envRepoRoot), "Docs", "install.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
