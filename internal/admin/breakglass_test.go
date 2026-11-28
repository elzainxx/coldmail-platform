package admin

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The break-glass audit writer's refusals that are decided BEFORE the database (so they need none), and the shape of what it can write. The rows themselves, as platform_app against a real Postgres, are
// proved by tests/harness/admin_breakglass_audit_test.go (TestAdmin_BreakGlass_*), which runs in the db-tests workflow.

const (
	bgAdmin = "11111111-1111-4111-8111-111111111111"
	bgAcct  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	bgOwner = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

func bgGood() BreakGlassAudit {
	return BreakGlassAudit{AccountID: bgAcct, OwnerUserID: bgOwner, Reason: "customer lost the password", Outcome: BreakGlassRequested}
}

// bgDeadStore is a store over a pool whose database is not there (nothing listens on port 1): a call that gets as far as the database fails with a connection error; a call decided before it never connects.
func bgDeadStore(t *testing.T) *Store {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), "postgres://platform_app:pw@127.0.0.1:1/nowhere?sslmode=disable&connect_timeout=2")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return New(pool)
}

func TestAuditBreakGlass_RefusesWhatIsWrongBeforeAnyDatabaseCall(t *testing.T) {
	// A zero Store has no pool: a call that reached the database would panic, so a refusal here was decided before it.
	s := &Store{}
	cases := []struct {
		name   string
		mutate func(e *BreakGlassAudit)
		is     error
		field  string
	}{
		{"a blank reason", func(e *BreakGlassAudit) { e.Reason = "  " }, ErrReasonRequired, ""},
		{"a two-character reason", func(e *BreakGlassAudit) { e.Reason = "ab" }, ErrReasonRequired, ""},
		{"an account id that is not a uuid", func(e *BreakGlassAudit) { e.AccountID = "x" }, ErrInvalid, "account_id"},
		{"an owner that is not a uuid", func(e *BreakGlassAudit) { e.OwnerUserID = "" }, ErrInvalid, "owner_user_id"},
		{"an outcome the list does not have", func(e *BreakGlassAudit) { e.Outcome = "shown" }, ErrInvalid, "outcome"},
		{"no outcome", func(e *BreakGlassAudit) { e.Outcome = "" }, ErrInvalid, "outcome"},
		{"a failed row with no failure word", func(e *BreakGlassAudit) { e.Outcome, e.Failure = BreakGlassFailed, "" }, ErrInvalid, "failure"},
		{"a failure word that is text", func(e *BreakGlassAudit) {
			e.Outcome, e.Failure = BreakGlassFailed, "the host smtp.example.test refused"
		}, ErrInvalid, "failure"},
		{"a failure word with an upper-case letter", func(e *BreakGlassAudit) { e.Outcome, e.Failure = BreakGlassFailed, "Timeout" }, ErrInvalid, "failure"},
		{"a failure word of 33 characters", func(e *BreakGlassAudit) { e.Outcome, e.Failure = BreakGlassFailed, strings.Repeat("a", 33) }, ErrInvalid, "failure"},
		{"a failure on a row that did not fail", func(e *BreakGlassAudit) { e.Failure = "timeout" }, ErrInvalid, "failure"},
	}
	for _, c := range cases {
		e := bgGood()
		c.mutate(&e)
		err := s.AuditBreakGlass(context.Background(), bgAdmin, e)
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

// The control of the test above: input that is right goes on to the database (here a dead one) and a database that cannot be reached is ErrAuditUnavailable: not a 500 for the API, not a success.
func TestAuditBreakGlass_ADatabaseThatCannotBeReachedIsAuditUnavailable(t *testing.T) {
	s := bgDeadStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, e := range []BreakGlassAudit{
		bgGood(),
		{AccountID: bgAcct, OwnerUserID: bgOwner, Reason: "customer lost the password", Outcome: BreakGlassRevealed},
		{AccountID: bgAcct, OwnerUserID: bgOwner, Reason: "customer lost the password", Outcome: BreakGlassFailed, Failure: "unsupported"},
	} {
		err := s.AuditBreakGlass(ctx, bgAdmin, e)
		if !errors.Is(err, ErrAuditUnavailable) || errors.Is(err, ErrNotAdmin) {
			t.Errorf("outcome %s: got %v, want ErrAuditUnavailable", e.Outcome, err)
		}
		if err != nil && strings.Contains(err.Error(), "pw@") {
			t.Errorf("the error carries the connection string: %v", err)
		}
	}
}

// The row can hold ids, the administrator's reason, one outcome and one failure word, and nothing else: the method's argument has no field for a secret, a username, a host or a module's text, so no
// caller can put one in. A field added to it fails this test, and the person who adds it has to say here why it is not one of those.
func TestBreakGlassAudit_HasNoFieldThatCouldHoldACredential(t *testing.T) {
	var names []string
	typ := reflect.TypeOf(BreakGlassAudit{})
	for i := 0; i < typ.NumField(); i++ {
		names = append(names, typ.Field(i).Name)
		if typ.Field(i).Type.Kind() != reflect.String {
			t.Errorf("field %s is not a string", typ.Field(i).Name)
		}
	}
	sort.Strings(names)
	want := []string{"AccountID", "Failure", "Outcome", "OwnerUserID", "Reason"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("BreakGlassAudit has the fields %v, want %v", names, want)
	}
}

func TestBreakGlass_TheActionAndTheTargetAreTheDocumentedOnes(t *testing.T) {
	if BreakGlassAction != "m3.break_glass.reveal" || BreakGlassTargetType != "m3_account" {
		t.Fatalf("action %q target %q, the spec lists m3.break_glass.reveal on an m3_account", BreakGlassAction, BreakGlassTargetType)
	}
	if BreakGlassRequested != "requested" || BreakGlassRevealed != "revealed" || BreakGlassFailed != "failed" {
		t.Fatal("the outcome words changed: the screens, the e2e suite and Docs/admin-api.md read them")
	}
}
