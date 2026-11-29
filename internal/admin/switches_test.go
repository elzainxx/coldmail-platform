package admin

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/switches"
)

// THE ADMIN STORE'S SWITCH METHODS (switches.go) that need no database: what is refused before a transaction is begun, and how the database's refusals of platform.switch_set are worded. The transaction itself
// (the switch, its history row and its audit row, together or not at all; a broken audit write leaving the switch as it was) is the harness's (tests/harness/switches_store_test.go).

const swAdmin = "11111111-1111-4111-8111-111111111111"

func TestSetSwitch_RefusesBeforeAnyTransactionWhatCannotBeRight(t *testing.T) {
	s := &Store{} // no pool: a transaction would be a nil dereference, which is the proof that none is begun
	ctx := context.Background()
	long := strings.Repeat("x", MaxReason+1)
	for _, c := range []struct {
		name    string
		ctx     context.Context
		sw      string
		reason  string
		wantErr error
	}{
		{"an unknown switch", ctx, "everything", "a reason that is long enough", ErrNotFound},
		{"a switch with the wrong case", ctx, "Panic", "a reason that is long enough", ErrNotFound},
		{"a kill switch of a module that does not exist", ctx, "kill_m4", "a reason that is long enough", ErrNotFound},
		{"an empty name", ctx, "", "a reason that is long enough", ErrNotFound},
		{"no reason", ctx, switches.Panic, "", ErrReasonRequired},
		{"a reason of white space", ctx, switches.Panic, "     ", ErrReasonRequired},
		{"a reason of two characters", ctx, switches.KillM1, "no", ErrReasonRequired},
		{"a reason that is too long", ctx, switches.KillM2, long, ErrReasonRequired},
		{"a read-only view (an administrator looking as a user)", actor.With(ctx, actor.Info{ReadOnly: true}), switches.Panic, "a reason that is long enough", actor.ErrReadOnly},
	} {
		for _, engaged := range []bool{true, false} {
			_, err := s.SetSwitch(c.ctx, swAdmin, c.sw, engaged, c.reason)
			if !errors.Is(err, c.wantErr) {
				t.Errorf("%s (engaged=%v): %v, want %v", c.name, engaged, err, c.wantErr)
			}
		}
	}
}

func TestMapSwitchPG_IsTheClosedWordsOfTheFunctionsRefusals(t *testing.T) {
	s := &Store{}
	pg := func(code, constraint string) error {
		return &pgconn.PgError{Code: code, ConstraintName: constraint, Message: "a database sentence with a row in it"}
	}
	for _, c := range []struct {
		name   string
		err    error
		want   error
		reason string // the closed word of a conflict
	}{
		{"the actor is not an active administrator", pg("23514", "admin_is_active"), ErrNotAdmin, ""},
		{"engaging an engaged switch", pg("23514", "switch_already_engaged"), ErrConflict, "already_engaged"},
		{"releasing a switch that is off", pg("23514", "switch_not_engaged"), ErrConflict, "not_engaged"},
		{"no such switch", pg("P0002", ""), ErrNotFound, ""},
	} {
		err := s.mapSwitchPG(c.err)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
			continue
		}
		var ce *ConflictError
		if c.reason != "" && (!errors.As(err, &ce) || ce.Reason != c.reason) {
			t.Errorf("%s: %v, want the conflict word %q", c.name, err, c.reason)
		}
		if strings.Contains(err.Error(), "database sentence") {
			t.Errorf("%s: the database's text reached the error: %v", c.name, err)
		}
	}
	// anything else is not one of the three words: it is the scrubbed database error, never ErrConflict or ErrNotAdmin
	other := s.mapSwitchPG(pg("23505", "something_else"))
	if errors.Is(other, ErrConflict) || errors.Is(other, ErrNotAdmin) || errors.Is(other, ErrNotFound) {
		t.Errorf("an unknown refusal was worded as a known one: %v", other)
	}
	if plain := s.mapSwitchPG(errors.New("connection reset")); plain == nil {
		t.Error("a plain error vanished")
	}
}

func TestSwitchActions_AreTheWordsTheDocumentsAndTheConsoleUse(t *testing.T) {
	if ActionSwitchEngage != "switch.engage" || ActionSwitchRelease != "switch.release" {
		t.Errorf("%q %q: Docs/admin-api.md, Docs/alerts.md and the console's audit list say switch.engage and switch.release", ActionSwitchEngage, ActionSwitchRelease)
	}
}
