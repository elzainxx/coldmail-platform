package usersettings

import (
	"context"
	"errors"
	"testing"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/actor/guardcheck"
)

// THE STORE-LAYER GUARD OF READ-ONLY IMPERSONATION (Phase 7, decision 12) for the user settings: Set, the one writer, begins with `if err := actor.RequireWritable(ctx); err != nil { return ..., err }`. Get and
// VendorOptOutOf read (a view as a user shows the settings, and a job created reads the opt-out inside its own transaction). The behaviour against a real database (nothing changes) is tests/harness.
var guardTable = map[string]guardcheck.Class{
	"Store.Get":      guardcheck.Read,
	"Store.Set":      guardcheck.Write,
	"VendorOptOutOf": guardcheck.Read,
}

func TestGuard_EveryExportedContextMethodOfTheSettingsStoreIsClassifiedAndEveryWriteBeginsWithTheGuard(t *testing.T) {
	ms, err := guardcheck.Scan(".", []string{"Store"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 3 {
		t.Fatalf("the scan found %d methods taking a context, want three (Get, Set, VendorOptOutOf): the instrument matched the wrong thing", len(ms))
	}
	for _, p := range guardcheck.Check(ms, guardTable) {
		t.Error(p)
	}
}

func TestGuard_SetRefusesAReadOnlyContextBeforeAnythingElse(t *testing.T) {
	ro := actor.With(context.Background(), actor.Info{ReadOnly: true, ImpersonationID: "i", AdminID: "a"})
	// a store with no pool: a call that gets past the guard says ErrNoDB, so a refusal that is ErrReadOnly came first; and not even a bad user id (which Set would refuse next) is told instead
	for _, user := range []string{"a1a1a1a1-0000-4000-8000-000000000001", "not-a-uuid", ""} {
		if _, err := (&Store{}).Set(ro, user, true); !errors.Is(err, actor.ErrReadOnly) {
			t.Errorf("Set(read-only, %q) = %v, want actor.ErrReadOnly", user, err)
		}
	}
	// the control: with a writable context the same call goes on and meets the next refusal (no database)
	if _, err := (&Store{}).Set(context.Background(), "a1a1a1a1-0000-4000-8000-000000000001", true); !errors.Is(err, ErrNoDB) {
		t.Errorf("control: Set(writable) = %v, want ErrNoDB (the guard let it through)", err)
	}
	// and the read is not refused in a read-only context: Get on a store with no pool says ErrNoDB, not ErrReadOnly
	if _, err := (&Store{}).Get(ro, "a1a1a1a1-0000-4000-8000-000000000001"); errors.Is(err, actor.ErrReadOnly) || !errors.Is(err, ErrNoDB) {
		t.Errorf("Get(read-only) = %v, want ErrNoDB (a view as a user reads the settings)", err)
	}
}
