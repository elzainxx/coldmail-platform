package admin

// The parts of the users, credits, module 3, unit cost and audit slice that need no database: the search escape, the cursors, the words of a module 3 state, the translation of the stores' refusals, the audit
// query's text and the scan that keeps the audit log's single writer single. What the statements DO is proved against a real PostgreSQL by tests/harness/admin_users_*_test.go.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/entitlements"
	"github.com/coldmail-platform/platform/internal/money"
)

// usersLikeMatches is PostgreSQL's LIKE with ESCAPE '\' over text, written out: % is any run, _ is any one character, a backslash makes the next character literal. It is the oracle of the escape tests (the
// real thing runs in the harness): a function that escapes wrongly is caught by this, and this one is caught by its own controls.
func usersLikeMatches(pattern, s string) bool {
	p, t := []rune(pattern), []rune(s)
	var match func(i, j int) bool
	match = func(i, j int) bool {
		if i == len(p) {
			return j == len(t)
		}
		switch p[i] {
		case '%':
			for k := j; k <= len(t); k++ {
				if match(i+1, k) {
					return true
				}
			}
			return false
		case '_':
			return j < len(t) && match(i+1, j+1)
		case '\\':
			if i+1 < len(p) {
				return j < len(t) && t[j] == p[i+1] && match(i+2, j+1)
			}
			return false
		}
		return j < len(t) && t[j] == p[i] && match(i+1, j+1)
	}
	return match(0, 0)
}

func TestLikeEscape_AMetaCharacterOfTheSearchIsALiteral(t *testing.T) {
	// the oracle itself: unescaped, the meta characters are wild (so a test that passes below is not passing because nothing is wild)
	for _, c := range []struct {
		pattern, text string
		want          bool
	}{
		{"%a_b%", "xaxby", true},
		{"%50%%", "50abc", true},
		{`%a\_b%`, "xaxby", false},
		{`%a\_b%`, "xa_by", true},
	} {
		if got := usersLikeMatches(c.pattern, c.text); got != c.want {
			t.Fatalf("the oracle says %q ~ %q is %v, want %v", c.pattern, c.text, got, c.want)
		}
	}
	for _, c := range []struct {
		q       string
		matches []string // addresses the search must find
		misses  []string // addresses a wild meta character would have found, and the literal one must not
	}{
		{"a_b", []string{"xa_by@example.test"}, []string{"xaxby@example.test", "a-b@example.test"}},
		{"50%", []string{"50%@example.test"}, []string{"50abc@example.test", "5@example.test"}},
		{`back\slash`, []string{`back\slash@example.test`}, []string{"backslash@example.test", "back/slash@example.test"}},
		{"%", []string{"a%b@example.test"}, []string{"ab@example.test"}},
		{"_", []string{"a_b@example.test"}, []string{"ab@example.test"}},
		{`\`, []string{`a\b@example.test`}, []string{"ab@example.test"}},
		{`\%`, []string{`a\%b@example.test`}, []string{"a%b@example.test", `a\xb@example.test`}},
		{"ann", []string{"Ann@example.test", "joann@example.test"}, nil}, // an ordinary term is a substring, in any case (ILIKE: the case-folding is the database's, the oracle is told lower case)
	} {
		pattern := "%" + likeEscape(c.q) + "%"
		for _, m := range c.matches {
			if !usersLikeMatches(strings.ToLower(pattern), strings.ToLower(m)) {
				t.Errorf("q=%q: the pattern %q does not match %q", c.q, pattern, m)
			}
		}
		for _, m := range c.misses {
			if usersLikeMatches(pattern, m) {
				t.Errorf("q=%q: the pattern %q matches %q: a meta character was not escaped", c.q, pattern, m)
			}
		}
	}
	if got := likeEscape(`a%b_c\d`); got != `a\%b\_c\\d` {
		t.Errorf("likeEscape = %q", got)
	}
	if got := likeEscape("naïve-ünï"); got != "naïve-ünï" {
		t.Errorf("a multi-byte character was changed: %q", got)
	}
}

func TestKeysetToken_ARoundTripWorksAndAForgedCursorIsRefusedNeverPanics(t *testing.T) {
	tok := keysetToken("1700000000123456", "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa")
	parts, ok := parseKeysetToken(tok, 2)
	if !ok || len(parts) != 2 || parts[0] != "1700000000123456" || parts[1] != "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa" {
		t.Fatalf("round trip = %v, %v", parts, ok)
	}
	if parts, ok := parseKeysetToken("", 2); !ok || parts != nil {
		t.Fatalf("no cursor = %v, %v; want nil, true", parts, ok)
	}
	for name, bad := range map[string]string{
		"not base64":        "!!!not base64!!!",
		"padding":           tok + "==",
		"wrong part count":  keysetToken("only-one"),
		"three parts":       keysetToken("a", "b", "c"),
		"a huge cursor":     strings.Repeat("A", 100000),
		"not utf-8":         "_-8", // 0xff 0xbc
		"standard alphabet": strings.NewReplacer("-", "+", "_", "/").Replace(keysetToken("\xfb\xff", "x")),
	} {
		if _, ok := parseKeysetToken(bad, 2); ok {
			t.Errorf("%s: a forged cursor was accepted", name)
		}
	}
}

func TestUserKey_CanonicalisesAndRefusesTheSystemUserAndWhatIsNoUUID(t *testing.T) {
	const id = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	if got, ok := userKey(strings.ToUpper(id)); !ok || got != id {
		t.Fatalf("an upper-case id = %q, %v", got, ok)
	}
	for _, bad := range []string{"", "x", id + "0", id[:35], "00000000-0000-0000-0000-000000000000", strings.ReplaceAll(id, "-", ""), "{" + id + "}", id + "\n", "aaaaaaaa-1111-4111-8111-aaaaaaaaaaag"} {
		if got, ok := userKey(bad); ok {
			t.Errorf("userKey(%q) = %q, true", bad, got)
		}
	}
	// a uuid that is no user is still a uuid for the filters of the audit log (the system user's id may be searched for)
	if _, ok := uuidKey("00000000-0000-0000-0000-000000000000"); !ok {
		t.Error("uuidKey refused the all-zero uuid")
	}
}

func TestM3Words_NeverReportAStateModule3WasNotSeenIn(t *testing.T) {
	one := int64(3)
	two := int64(2)
	for _, c := range []struct {
		name             string
		st               entitlements.SyncState
		wanted, observed string
		converged        bool
	}{
		{"never delivered", entitlements.SyncState{}, "none", "unknown", false},
		{"wanted active, seen active at the version", entitlements.SyncState{Exists: true, WantVersion: 3, ConvergedVersion: 3, Observed: "active", ObservedVersion: &one}, "active", "active", true},
		{"wanted suspended, seen suspended at the version", entitlements.SyncState{Exists: true, WantSuspended: true, WantVersion: 3, ConvergedVersion: 3, Observed: "suspended", ObservedVersion: &one}, "suspended", "suspended", true},
		{"wanted suspended, still seen active", entitlements.SyncState{Exists: true, WantSuspended: true, WantVersion: 3, ConvergedVersion: 2, Observed: "active", ObservedVersion: &two}, "suspended", "active", false},
		{"seen at an older version", entitlements.SyncState{Exists: true, WantVersion: 3, ConvergedVersion: 3, Observed: "active", ObservedVersion: &two}, "active", "active", false},
		{"never observed", entitlements.SyncState{Exists: true, WantVersion: 1, Observed: "unknown"}, "active", "unknown", false},
		{"an observation with a word the platform does not know", entitlements.SyncState{Exists: true, WantVersion: 3, ConvergedVersion: 3, Observed: "frozen", ObservedVersion: &one}, "active", "unknown", false},
	} {
		w, o, conv := m3Words(c.st)
		if w != c.wanted || o != c.observed || conv != c.converged {
			t.Errorf("%s: wanted %q observed %q converged %v; want %q %q %v", c.name, w, o, conv, c.wanted, c.observed, c.converged)
		}
		if conv != c.st.Converged() {
			t.Errorf("%s: converged %v disagrees with entitlements.SyncState.Converged() %v", c.name, conv, c.st.Converged())
		}
	}
}

func TestMoneyFailure_TranslatesWhatItHasAWordForAndPassesTheRestThroughUntouched(t *testing.T) {
	short := money.ErrInsufficientCredits{Available: 1, Needed: 5, Shortfall: 4}
	wrapped := func(e error) error { return fmt.Errorf("money.adjust: %w", e) }
	for name, c := range map[string]struct {
		in   error
		is   error
		same bool // passes through as the very same error
	}{
		"a disabled admin":          {wrapped(money.ErrAdminDisabled), ErrNotAdmin, false},
		"an unknown admin":          {wrapped(money.ErrAdminUnknown), ErrNotAdmin, false},
		"an unknown user":           {wrapped(money.ErrUserNotFound), ErrNotFound, false},
		"module three":              {wrapped(money.ErrNotMetered), ErrInvalid, false},
		"a bad field":               {wrapped(&money.InvalidError{Field: "key", Reason: `must not start with "reserve:" for hunter2`}), ErrInvalid, false},
		"too few credits":           {wrapped(short), nil, true},
		"a lock that timed out":     {wrapped(&money.LockTimeoutError{User: "u", Module: "m1"}), nil, true},
		"a key reused":              {wrapped(money.ErrIdempotencyMismatch), nil, true},
		"an unknown database error": {errors.New("boom"), nil, true},
	} {
		got := moneyFailure(c.in)
		switch {
		case c.same && got != c.in:
			t.Errorf("%s: %v was changed into %v", name, c.in, got)
		case c.is != nil && !errors.Is(got, c.is):
			t.Errorf("%s: %v, want it to be %v", name, got, c.is)
		}
		if strings.Contains(got.Error(), "hunter2") {
			t.Errorf("%s: the value of the request is in %q", name, got)
		}
	}
	var ve *ValidationError
	if !errors.As(moneyFailure(&money.InvalidError{Field: "key", Reason: "secret value"}), &ve) || ve.Field != "key" || ve.Why != "invalid" {
		t.Errorf("a bad field must become a ValidationError that names the field and a fixed word: %v", ve)
	}
	// an adjustment's audit row is written by a trigger of the ledger insert: when THAT fails the honest answer is the audit refusal, and a failure that merely resembles it is not
	trigger := &pgconn.PgError{Code: "P0001", Message: "forced", Where: "PL/pgSQL function zz_fail() line 3 at RAISE\nSQL statement \"INSERT INTO platform.admin_audit ...\"\nPL/pgSQL function platform.ledger_audit_adjustment() line 3 at SQL statement"}
	if got := moneyFailure(wrapped(trigger)); !errors.Is(got, ErrAuditUnavailable) {
		t.Errorf("a refusal inside ledger_audit_adjustment = %v, want ErrAuditUnavailable", got)
	}
	other := &pgconn.PgError{Code: "P0001", Message: "forced", Where: "PL/pgSQL function platform.ledger_apply_to_balance() line 3 at SQL statement"}
	if got := moneyFailure(wrapped(other)); errors.Is(got, ErrAuditUnavailable) {
		t.Errorf("a refusal in another trigger was reported as an audit failure: %v", got)
	}
}

func TestEntitlementFailure_TranslatesWhatItHasAWordForAndPassesTheRestThroughUntouched(t *testing.T) {
	wrapped := func(e error) error { return fmt.Errorf("entitlements: enable: %w", e) }
	for name, c := range map[string]struct {
		in error
		is error
	}{
		"a disabled admin": {wrapped(fmt.Errorf("%w: x", entitlements.ErrAdminDisabled)), ErrNotAdmin},
		"an unknown admin": {wrapped(entitlements.ErrUnknownAdmin), ErrNotAdmin},
		"an unknown user":  {wrapped(entitlements.ErrUnknownUser), ErrNotFound},
		"the system user":  {wrapped(entitlements.ErrSystemUser), ErrNotFound},
		"a past date":      {wrapped(entitlements.ErrUntilNotFuture), ErrInvalid},
		"a long reason":    {wrapped(entitlements.ErrReasonTooLong), ErrInvalid},
		"another refusal":  {wrapped(entitlements.ErrInvalid), ErrInvalid},
	} {
		if got := entitlementFailure(c.in); !errors.Is(got, c.is) {
			t.Errorf("%s: %v, want it to be %v", name, got, c.is)
		}
	}
	mismatch := wrapped(entitlements.ErrIdempotencyMismatch)
	if got := entitlementFailure(mismatch); got != mismatch {
		t.Errorf("an error this package has no word for was changed: %v", got)
	}
	if got := lockFailure(&pgconn.PgError{Code: "55P03"}); !errors.Is(got, ErrConflict) {
		t.Errorf("a lock timeout = %v, want ErrConflict", got)
	}
	plain := errors.New("x")
	if lockFailure(plain) != plain {
		t.Error("an error that is no lock timeout was changed")
	}
}

func TestAuditFilter_IsJudgedBeforeTheDatabaseAndRecordsOnlyWhatWasAsked(t *testing.T) {
	const id = "AAAAAAAA-1111-4111-8111-AAAAAAAAAAAA"
	from, to := time.Date(2026, 11, 1, 0, 0, 0, 0, time.FixedZone("x", 3600)), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f, err := AuditFilter{AdminID: id, UserID: id, Action: "credits.grant", EntryType: "action", From: &from, To: &to}.clean()
	if err != nil {
		t.Fatal(err)
	}
	if f.AdminID != strings.ToLower(id) || f.UserID != strings.ToLower(id) || f.From.Location() != time.UTC {
		t.Errorf("the filter was not made canonical: %+v", f)
	}
	d := f.details()
	if len(d) != 6 || d["admin_id"] != strings.ToLower(id) || d["action"] != "credits.grant" || d["entry_type"] != "action" || d["from"] != "2026-10-31T23:00:00Z" {
		t.Errorf("details = %v", d)
	}
	if empty := (AuditFilter{}).details(); len(empty) != 0 {
		t.Errorf("an empty filter recorded %v", empty)
	}
	for name, bad := range map[string]AuditFilter{
		"an admin that is no uuid": {AdminID: "ann"},
		"a user that is no uuid":   {UserID: "1"},
		"an action with a space":   {Action: "credits grant"},
		"an action with SQL":       {Action: "x'; DROP TABLE platform.admin_audit; --"},
		"an unknown entry type":    {EntryType: "all"},
		"an empty window":          {From: &to, To: &from},
		"a window of nothing":      {From: &to, To: &to},
	} {
		_, err := bad.clean()
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%s: %v, want a ValidationError", name, err)
		}
	}
	if _, err := (AuditFilter{}).clean(); err != nil {
		t.Errorf("the empty filter is refused: %v", err)
	}
}

func TestAuditQuery_BindsEveryValueAndAddsOnlyWhatWasAsked(t *testing.T) {
	q, args := auditQuery(AuditFilter{}, 0, 51)
	if strings.Contains(q, " WHERE ") || len(args) != 1 || args[0] != 51 || !strings.HasSuffix(q, "ORDER BY au.id DESC LIMIT $1") {
		t.Fatalf("an empty filter built %q with %v", q, args)
	}
	from, to := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	const evil = "x'; DROP TABLE y; --"
	q, args = auditQuery(AuditFilter{AdminID: "a-id", UserID: "u-id", Action: evil, EntryType: "action", From: &from, To: &to}, 77, 11)
	if len(args) != 8 {
		t.Fatalf("%d arguments, want 7 conditions and the limit: %v", len(args), args)
	}
	for i := 1; i <= 8; i++ {
		if !strings.Contains(q, fmt.Sprintf("$%d", i)) {
			t.Errorf("the query has no $%d: %s", i, q)
		}
	}
	if strings.Contains(q, "DROP") || strings.Contains(q, evil) || strings.Contains(q, "a-id") || strings.Contains(q, "?") {
		t.Errorf("a value was put into the text of the query: %s", q)
	}
	if !strings.Contains(q, "au.id < $7::bigint") || !strings.HasSuffix(q, "LIMIT $8") || args[6] != int64(77) || args[7] != 11 {
		t.Errorf("the keyset and the limit are wrong: %s / %v", q, args)
	}
	if !strings.Contains(q, "platform.listable_users") || strings.Contains(strings.ToLower(q), "public.users") {
		t.Errorf("the target user must be read through the sanctioned view: %s", q)
	}
}

func TestInviterIsNil_SeesATypedNilAsNone(t *testing.T) {
	var typed *usersTestInviter
	if !inviterIsNil(nil) || !inviterIsNil(typed) {
		t.Fatal("no inviter, and a nil pointer in the interface, are both none")
	}
	if inviterIsNil(&usersTestInviter{}) {
		t.Fatal("a real inviter was taken for none")
	}
}

type usersTestInviter struct{}

func (*usersTestInviter) Invite(_ context.Context, _, _ string) (string, error) { return "", nil }

// ---- the audit log has ONE writer ----

var (
	auditInsert  = regexp.MustCompile(`(?i)insert\s+into\s+platform\.admin_audit\b`)
	auditChange  = regexp.MustCompile(`(?i)(update|delete\s+from|truncate(\s+table)?)\s+(only\s+)?platform\.admin_audit\b`)
	auditChanger = regexp.MustCompile(`(?i)(alter|drop|disable\s+trigger)\s+[^;"]*admin_audit`)
)

// TestAuditLog_OnlyWriteAuditInWritesTheTableAndNothingChangesOrDeletesARow scans this package's source (every non-test file, whoever added it): exactly one statement inserts into the audit log, and it is in
// admin.go's WriteAuditIn; nothing updates, deletes from, truncates or alters it. The control is the scan's own canary: the patterns find a statement of each kind in a sample, and a sample of reads is clean.
func TestAuditLog_OnlyWriteAuditInWritesTheTableAndNothingChangesOrDeletesARow(t *testing.T) {
	for _, c := range []struct {
		re   *regexp.Regexp
		text string
		want bool
	}{
		{auditInsert, "INSERT INTO platform.admin_audit (admin_id) VALUES", true},
		{auditInsert, "SELECT 1 FROM platform.admin_audit", false},
		{auditChange, "UPDATE platform.admin_audit SET reason = 'x'", true},
		{auditChange, "DELETE FROM platform.admin_audit WHERE id = 1", true},
		{auditChange, "truncate table platform.admin_audit", true},
		{auditChange, "SELECT au.id FROM platform.admin_audit au JOIN platform.admins ad", false},
		{auditChanger, "ALTER TABLE platform.admin_audit DISABLE TRIGGER admin_audit_append_only", true},
		{auditChanger, "SELECT * FROM platform.admin_audit", false},
	} {
		if got := c.re.MatchString(c.text); got != c.want {
			t.Fatalf("the scan's canary: %v on %q is %v, want %v", c.re, c.text, got, c.want)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("found %d source files (%v): the instrument matched nothing", len(files), err)
	}
	inserts := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		if n := len(auditInsert.FindAllString(src, -1)); n > 0 {
			inserts[f] = n
		}
		if m := auditChange.FindString(src); m != "" {
			t.Errorf("%s holds a statement that changes the audit log: %q", f, m)
		}
		if m := auditChanger.FindString(src); m != "" {
			t.Errorf("%s holds a statement that alters the audit log: %q", f, m)
		}
	}
	if len(inserts) != 1 || inserts["admin.go"] != 1 {
		t.Fatalf("the statements that insert into the audit log are %v, want exactly one, in admin.go (WriteAuditIn is the only writer)", inserts)
	}
}
