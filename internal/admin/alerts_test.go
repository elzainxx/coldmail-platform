package admin

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// The audit writer of the test alert: what it refuses BEFORE the database (so it needs none) and how it answers a database that is not there. The rows themselves, as platform_app against a real Postgres, are
// proved by tests/harness/admin_alerts_audit_test.go, which runs in the db-tests workflow.

const (
	alAdmin = "11111111-1111-4111-8111-111111111111"
	alKey   = "test:0123456789abcdef0123456789abcdef"
)

func TestAuditAlertTest_RefusesWhatIsWrongBeforeAnyDatabaseCall(t *testing.T) {
	// A zero Store has no pool: a call that reached the database would panic, so a refusal here was decided before it.
	s := &Store{}
	cases := []struct {
		name                         string
		reason, key, delivery, field string
		is                           error
	}{
		{"a reason of two characters", "ab", alKey, "webhook", "", ErrReasonRequired},
		{"a reason of 501 characters", strings.Repeat("x", 501), alKey, "webhook", "", ErrReasonRequired},
		{"a reason that is not text", "bad\x00reason", alKey, "webhook", "", ErrReasonRequired},
		{"an empty key", "", "", "webhook", "key", ErrInvalid},
		{"a key that is not a test key", "", "job_stale:1", "webhook", "key", ErrInvalid},
		{"a key with upper-case hexadecimal", "", "test:0123456789ABCDEF0123456789ABCDEF", "webhook", "key", ErrInvalid},
		{"a key one character short", "", alKey[:len(alKey)-1], "webhook", "key", ErrInvalid},
		{"a key one character long", "", alKey + "0", "webhook", "key", ErrInvalid},
		{"a key with a newline", "", alKey + "\n", "webhook", "key", ErrInvalid},
		{"a delivery nobody defined", "", alKey, "email", "delivery", ErrInvalid},
		{"no delivery", "", alKey, "", "delivery", ErrInvalid},
	}
	for _, c := range cases {
		err := s.AuditAlertTest(context.Background(), alAdmin, c.reason, c.key, c.delivery)
		if !errors.Is(err, c.is) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.is)
			continue
		}
		if c.field != "" {
			var ve *ValidationError
			if !errors.As(err, &ve) || ve.Field != c.field {
				t.Errorf("%s: got %v, want a validation error naming %q", c.name, err, c.field)
			}
		}
	}
}

// The control of the test above: input that is right goes on to the database (here a dead one), and a database that cannot be reached is ErrAuditUnavailable (the caller sends nothing). A blank reason is right
// (the fixed text stands in), and so are both deliveries.
func TestAuditAlertTest_ADatabaseThatCannotBeReachedIsAuditUnavailable(t *testing.T) {
	s := bgDeadStore(t)
	for _, c := range []struct{ reason, delivery string }{
		{"", "webhook"}, {"  ", "log_only"}, {"checking the receiver after the change", "webhook"}, {"abc", "log_only"}, {strings.Repeat("é", 500), "webhook"},
	} {
		err := s.AuditAlertTest(context.Background(), alAdmin, c.reason, alKey, c.delivery)
		if !errors.Is(err, ErrAuditUnavailable) || errors.Is(err, ErrNotAdmin) || errors.Is(err, ErrInvalid) || errors.Is(err, ErrReasonRequired) {
			t.Errorf("reason %q, delivery %s: got %v, want ErrAuditUnavailable (the input is right, the database is not there)", abbreviate(c.reason), c.delivery, err)
		}
	}
}

func abbreviate(s string) string {
	if len(s) > 20 {
		return s[:20] + "..."
	}
	return s
}

func TestActionAlertTest_IsTheWordTheDocumentsUse(t *testing.T) {
	if ActionAlertTest != "alert.test" {
		t.Errorf("ActionAlertTest = %q: Docs/alerts.md, Docs/admin-api.md and the console's audit list say alert.test", ActionAlertTest)
	}
}
