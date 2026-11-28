package admin

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/money"
)

// What can be proved about the job monitoring, the content views and acting for a user without a database: the cursors, the filters, the mapping of the job store's refusals. The behaviour against a real
// Postgres (the audit row first, the move and its release of credits, the counts) is tests/harness/admin_monitor_*_test.go and admin_content_*_test.go, which the runner runs. Every name here starts with
// `jv` so that it cannot clash with the tests of the other slices.

const (
	jvJob   = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	jvOther = "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"
)

func jvIsField(err error, field string) bool {
	var ve *ValidationError
	return errors.As(err, &ve) && ve.Field == field && errors.Is(err, ErrInvalid)
}

func TestJobCursor_RoundTripsAndEverythingElseIsAMalformedCursor(t *testing.T) {
	at := time.Date(2026, 11, 28, 10, 30, 15, 123456000, time.UTC)
	tok := encodeJobCursor(at, jvJob)
	gotAt, gotID, err := decodeJobCursor(tok)
	if err != nil || !gotAt.Equal(at) || gotID != jvJob {
		t.Fatalf("the round trip: %v %v %q", err, gotAt, gotID)
	}
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, bad := range map[string]string{
		"not base64":         "***",
		"standard base64":    base64.StdEncoding.EncodeToString([]byte(`{"t":"2026-11-28T10:30:15Z","id":"`+jvJob+`"}`)) + "==",
		"not json":           enc("hello"),
		"an unknown member":  enc(`{"t":"2026-11-28T10:30:15Z","id":"` + jvJob + `","x":1}`),
		"two documents":      enc(`{"t":"2026-11-28T10:30:15Z","id":"` + jvJob + `"}{}`),
		"a time that is not": enc(`{"t":"yesterday","id":"` + jvJob + `"}`),
		"an id that is not":  enc(`{"t":"2026-11-28T10:30:15Z","id":"nope"}`),
		"an upper-case id":   enc(`{"t":"2026-11-28T10:30:15Z","id":"` + strings.ToUpper(jvJob) + `"}`),
		"empty":              "",
	} {
		if _, _, err := decodeJobCursor(bad); !jvIsField(err, "cursor") {
			t.Errorf("%s: %v, want a ValidationError for the cursor", name, err)
		}
	}
}

func TestOrdinalCursor_RoundTripsAndOnlyTheCanonicalFormIsAccepted(t *testing.T) {
	if n, err := decodeOrdinalCursor(""); err != nil || n != 0 {
		t.Fatalf("no cursor is the start: %d %v", n, err)
	}
	for _, n := range []int{1, 50, 2147483647} {
		if got, err := decodeOrdinalCursor(encodeOrdinalCursor(n)); err != nil || got != n {
			t.Errorf("round trip of %d: %d %v", n, got, err)
		}
	}
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, bad := range map[string]string{
		"not base64":      "***",
		"no prefix":       enc("50"),
		"another prefix":  enc("x50"),
		"zero":            enc("o0"),
		"negative":        enc("o-3"),
		"a leading zero":  enc("o050"),
		"a plus sign":     enc("o+50"),
		"past the column": enc("o2147483648"),
		"a word":          enc("oabc"),
		"padded":          encodeOrdinalCursor(7) + "==",
		"just the prefix": enc("o"),
	} {
		if _, err := decodeOrdinalCursor(bad); !jvIsField(err, "cursor") {
			t.Errorf("%s: %v, want a ValidationError for the cursor", name, err)
		}
	}
}

func TestJobFilter_CheckRefusesWhatIsNotAFilterAndNormalisesTheFragment(t *testing.T) {
	for name, c := range map[string]struct {
		f     JobFilter
		field string
	}{
		"a user id that is no uuid":    {JobFilter{UserID: "x"}, "user_id"},
		"an upper-case user id":        {JobFilter{UserID: strings.ToUpper(jvJob)}, "user_id"},
		"an unknown module":            {JobFilter{Module: "m9"}, "module"},
		"a module in capitals":         {JobFilter{Module: "M1"}, "module"},
		"an unknown status":            {JobFilter{Status: "banana"}, "status"},
		"a status in capitals":         {JobFilter{Status: "RUNNING"}, "status"},
		"a long fragment":              {JobFilter{Q: strings.Repeat("a", maxJobQuery+1)}, "q"},
		"a fragment with a NUL":        {JobFilter{Q: "a\x00"}, "q"},
		"a fragment that is not UTF-8": {JobFilter{Q: "a\xff"}, "q"},
	} {
		if _, _, err := c.f.check(); !jvIsField(err, c.field) {
			t.Errorf("%s: %v, want a ValidationError for %q", name, err, c.field)
		}
	}
	q, st, err := JobFilter{Q: "  Ada@Example.TEST  ", Status: "active"}.check()
	if err != nil || q != "ada@example.test" || strings.Join(st, ",") != strings.Join(jobs.ActiveListStatuses(), ",") || len(st) != 4 {
		t.Errorf("a clean filter: %q %v %v", q, st, err)
	}
	for _, s := range []string{"draft", "previewed", "confirmed", "scheduled", "running", "paused", "cancelling", "completing", "succeeded", "failed", "cancelled", "expired"} {
		if _, got, err := (JobFilter{Status: s}).check(); err != nil || len(got) != 1 || got[0] != s {
			t.Errorf("status %q: %v %v", s, got, err)
		}
	}
	if _, st, err := (JobFilter{}).check(); err != nil || st != nil {
		t.Errorf("the empty filter keeps every job: %v %v", st, err)
	}
	if _, _, err := (JobFilter{UserID: jvJob, Module: "m3", Q: strings.Repeat("a", maxJobQuery)}).check(); err != nil {
		t.Errorf("the largest clean filter: %v", err)
	}
}

func TestJobPageSize_AndTheCanonicalUUID(t *testing.T) {
	for in, want := range map[int]int{0: JobPageDefault, 1: 1, 50: 50, 200: 200} {
		if got, err := jobPageSize(in); err != nil || got != want {
			t.Errorf("jobPageSize(%d) = %d %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []int{-1, 201, 1 << 30} {
		if _, err := jobPageSize(in); !jvIsField(err, "limit") {
			t.Errorf("jobPageSize(%d): %v, want a ValidationError for limit", in, err)
		}
	}
	for s, ok := range map[string]bool{
		jvJob: true, "00000000-0000-0000-0000-000000000000": true,
		strings.ToUpper(jvJob): false, jvJob[:35]: false, jvJob + "0": false, "": false, strings.Replace(jvJob, "-", "_", 1): false, "zzzzzzzz-1111-4111-8111-aaaaaaaaaaaa": false,
		"{" + jvJob + "}": false, "aaaaaaaa1111411181118aaaaaaaaaaaaaaa": false,
	} {
		if got := isCanonicalUUID(s); got != ok {
			t.Errorf("isCanonicalUUID(%q) = %v, want %v", s, got, ok)
		}
	}
	if jobKind("m1") != "verify" || jobKind("m2") != "send" || jobKind("m3") != "send" {
		t.Error("the kinds of job: m1 verifies, m2 and m3 send")
	}
}

func TestMoveError_TheJobStoresRefusalsBecomeThisPackagesAndNothingElseDoes(t *testing.T) {
	notAllowed := fmt.Errorf("jobs.admin cancel: %w", &jobs.NotAllowedError{Reason: "job_transition_illegal"})
	var mr *MoveRefusedError
	got := moveError(notAllowed)
	if !errors.As(got, &mr) || mr.Why != "job_transition_illegal" || !errors.Is(got, ErrConflict) || errors.Is(got, ErrNotFound) {
		t.Errorf("a refused move: %v", got)
	}
	if got := moveError(fmt.Errorf("jobs.admin cancel: %w", jobs.ErrNotFound)); !errors.Is(got, ErrNotFound) {
		t.Errorf("an unknown job: %v", got)
	}
	if got := moveError(fmt.Errorf("x: %w", &money.LockTimeoutError{Wait: time.Second})); !errors.As(got, &mr) || mr.Why != "busy" {
		t.Errorf("a lock that was not let go: %v", got)
	}
	if got := moveError(fmt.Errorf("x: %w", &jobs.BadRequestError{Reason: "limit 5 for 3 rows of ada@example.test"})); !jvIsField(got, "job") || strings.Contains(got.Error(), "ada@") {
		t.Errorf("a bad request of the job store: %v (it must name a field and quote nothing)", got)
	}
	if got := moveError(&pgconn.PgError{Code: "23514", ConstraintName: "admin_is_active", Message: "platform.job_events.acting_admin_id names admin x"}); !errors.Is(got, ErrNotAdmin) || strings.Contains(got.Error(), "acting_admin_id") {
		t.Errorf("an administrator disabled mid-call: %v", got)
	}
	// anything else is not this package's to word: it passes through unchanged (the API logs it and answers 500)
	other := errors.New("connection reset by peer")
	if got := moveError(other); got != other {
		t.Errorf("an unknown error was changed: %v", got)
	}
	if got := moveError(&pgconn.PgError{Code: "23514", ConstraintName: "some_other_check"}); errors.Is(got, ErrNotAdmin) {
		t.Error("another check's refusal was taken for a disabled administrator")
	}
}

func TestMoveRefusedError_IsAConflictWithAClosedWord(t *testing.T) {
	e := &MoveRefusedError{Why: "not_paused"}
	if !errors.Is(e, ErrConflict) || errors.Is(e, ErrNotAdmin) || errors.Is(e, ErrAuditUnavailable) || !strings.Contains(e.Error(), "not_paused") {
		t.Errorf("%v", e)
	}
}

func TestNewActing_RefusesAMissingPiece(t *testing.T) {
	if _, err := NewActing(nil, nil); err == nil {
		t.Error("NewActing(nil, nil) built an Acting")
	}
	if _, err := NewActing(&Store{}, nil); err == nil {
		t.Error("NewActing with no job store built an Acting")
	}
	if a, err := NewActing(&Store{}, jvMover{}); err != nil || a == nil {
		t.Errorf("NewActing with both: %v", err)
	}
}

// jvMover is a JobMover that does nothing: enough to build an Acting.
type jvMover struct{ JobMover }
