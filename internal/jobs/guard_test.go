package jobs

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/actor/guardcheck"
)

// THE STORE-LAYER GUARD OF READ-ONLY IMPERSONATION (Phase 7, decision 12): every exported method of the job store that writes begins with `if err := actor.RequireWritable(ctx); err != nil { return ..., err }`.
// This file holds the store to that rule in two ways: the classification (an AST check of every exported method whose first parameter is a context.Context, against the table below) and the behaviour
// (every write method, called with a read-only context on a store that has NO database, returns actor.ErrReadOnly without touching it; the same call with a writable context does touch it).
//
// THE TABLE. read: returns what is stored and writes nothing. write: a user-facing writer (a request of a user, so a request under an administrator's read-only view must be refused). engine: the job
// engine's own methods (internal/jobengine), which run with a background context and never carry an actor: they are NOT guarded, and a test says none of them is. admin: the administrator's moves (admin_moves.go),
// which run as the actor `admin` inside the admin store's transaction and are judged by its rules. A new exported method with a context fails TestGuard_EveryExportedContextMethod... until somebody classes it here.
var guardTable = map[string]guardcheck.Class{
	// the user's writes
	"Store.CreateDraft":       guardcheck.Write,
	"Store.Preview":           guardcheck.Write, // it writes the preview and the fingerprint
	"Store.Confirm":           guardcheck.Write,
	"Store.DiscardDraft":      guardcheck.Write,
	"Store.Reopen":            guardcheck.Write,
	"Store.Cancel":            guardcheck.Write,
	"Store.CancelBeforeStart": guardcheck.Write, // Cancel under its older name
	"Store.Pause":             guardcheck.Write,
	"Store.PauseScheduled":    guardcheck.Write, // Pause under its older name
	"Store.Resume":            guardcheck.Write,
	"Store.ResumeScheduled":   guardcheck.Write, // Resume under its older name

	// the user's reads
	"Store.Get":        guardcheck.Read,
	"Store.List":       guardcheck.Read,
	"Store.Events":     guardcheck.Read,
	"Store.Results":    guardcheck.Read,
	"Store.EachResult": guardcheck.Read,
	"EachResultOf":     guardcheck.Read,
	"Store.ItemOwner":  guardcheck.Read, // the public unsubscribe endpoint's lookup of an item's owner

	// the engine (internal/jobengine): background context, no actor
	"Store.EngineWork":            guardcheck.Engine,
	"Store.EngineJobByID":         guardcheck.Engine,
	"Store.PendingRows":           guardcheck.Engine,
	"Store.EnsureModuleItems":     guardcheck.Engine,
	"Store.EnsureJobItems":        guardcheck.Engine,
	"Store.MarkSubmitted":         guardcheck.Engine,
	"Store.Start":                 guardcheck.Engine,
	"Store.RecordResults":         guardcheck.Engine,
	"Store.Complete":              guardcheck.Engine,
	"Store.Finish":                guardcheck.Engine,
	"Store.Expire":                guardcheck.Engine,
	"Store.FailJob":               guardcheck.Engine,
	"Store.CancelUnsubmitted":     guardcheck.Engine,
	"Store.Release":               guardcheck.Engine,
	"Store.NoteProgress":          guardcheck.Engine,
	"Store.NotePoll":              guardcheck.Engine,
	"Store.AlertStale":            guardcheck.Engine,
	"Store.NoteModuleHold":        guardcheck.Engine,
	"Store.Flag":                  guardcheck.Engine,
	"Store.CancelOverLimitPaused": guardcheck.Engine, // the engine's housekeeping: cancels the jobs paused past the limit
	"Store.ClearRetainedContent":  guardcheck.Engine, // the engine's housekeeping: clears the content kept past the retention

	// the administrator's moves (admin_moves.go): acting for a user is its own action, not an impersonation
	"Store.AdminCancelIn": guardcheck.Admin,
	"Store.AdminPauseIn":  guardcheck.Admin,
	"Store.AdminResumeIn": guardcheck.Admin,
}

func TestGuard_EveryExportedContextMethodOfTheJobStoreIsClassifiedAndEveryWriteBeginsWithTheGuard(t *testing.T) {
	ms, err := guardcheck.Scan(".", []string{"Store"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) < 40 { // the floor: the store has more than forty such methods; a scan that found a handful matched the wrong thing
		t.Fatalf("the scan found only %d methods taking a context: the instrument matched (almost) nothing", len(ms))
	}
	if problems := guardcheck.Check(ms, guardTable); len(problems) != 0 {
		for _, p := range problems {
			t.Error(p)
		}
	}
	// the writes are the ones the brief names, and no engine method is among them
	writes := guardcheck.Writes(guardTable)
	if len(writes) != 11 {
		t.Errorf("the table classes %d methods as writes (%v), want the eleven user-facing writers", len(writes), writes)
	}
}

// writeCalls drives every write method with the given context on a store that has no database. The argument values are well formed (a real-looking user and job id, a valid request), so that a method that did
// NOT stop at the guard would go on to use the pool, which a Store{} does not have: it panics, and the control below sees the panic.
var writeCalls = map[string]func(ctx context.Context, s *Store) error{
	"Store.CreateDraft": func(ctx context.Context, s *Store) error {
		_, err := s.CreateDraft(ctx, guardUser, CreateReq{Module: "m1", Rows: []RowIn{{Email: "a@example.test"}}})
		return err
	},
	"Store.Preview": func(ctx context.Context, s *Store) error { _, err := s.Preview(ctx, guardUser, guardJob); return err },
	"Store.Confirm": func(ctx context.Context, s *Store) error {
		_, err := s.Confirm(ctx, guardUser, ConfirmReq{JobID: guardJob, Fingerprint: strings.Repeat("a", 64), Key: "k"})
		return err
	},
	"Store.DiscardDraft": func(ctx context.Context, s *Store) error {
		_, err := s.DiscardDraft(ctx, guardUser, guardJob)
		return err
	},
	"Store.Reopen": func(ctx context.Context, s *Store) error { _, err := s.Reopen(ctx, guardUser, guardJob); return err },
	"Store.Cancel": func(ctx context.Context, s *Store) error { _, err := s.Cancel(ctx, guardUser, guardJob); return err },
	"Store.CancelBeforeStart": func(ctx context.Context, s *Store) error {
		_, err := s.CancelBeforeStart(ctx, guardUser, guardJob)
		return err
	},
	"Store.Pause": func(ctx context.Context, s *Store) error { _, err := s.Pause(ctx, guardUser, guardJob); return err },
	"Store.PauseScheduled": func(ctx context.Context, s *Store) error {
		_, err := s.PauseScheduled(ctx, guardUser, guardJob)
		return err
	},
	"Store.Resume": func(ctx context.Context, s *Store) error { _, err := s.Resume(ctx, guardUser, guardJob); return err },
	"Store.ResumeScheduled": func(ctx context.Context, s *Store) error {
		_, err := s.ResumeScheduled(ctx, guardUser, guardJob)
		return err
	},
}

const (
	guardUser = "a1a1a1a1-0000-4000-8000-000000000001"
	guardJob  = "0b000000-0000-4000-8000-000000000001"
)

// touches runs f and reports whether it used the absent database (it panics on the nil pool) and what it returned otherwise.
func touches(f func() error) (usedDatabase bool, err error) {
	defer func() {
		if recover() != nil {
			usedDatabase = true
		}
	}()
	return false, f()
}

func TestGuard_EveryWriteMethodRefusesAReadOnlyContextBeforeItTouchesTheDatabase(t *testing.T) {
	ro := actor.With(context.Background(), actor.Info{ReadOnly: true, ImpersonationID: "i", AdminID: "a"})
	writes := guardcheck.Writes(guardTable)
	var missing []string
	for _, name := range writes {
		if writeCalls[name] == nil {
			missing = append(missing, name)
		}
	}
	if len(missing) != 0 {
		t.Fatalf("no driver for the write method(s) %v: add one to writeCalls", missing)
	}
	for _, name := range writes {
		call := writeCalls[name]
		used, err := touches(func() error { return call(ro, &Store{}) })
		if used || !errors.Is(err, actor.ErrReadOnly) {
			t.Errorf("%s with a read-only context: used the database = %v, error = %v; want actor.ErrReadOnly and no database", name, used, err)
		}
		// the control: the same call with a writable context goes on past the guard (here it reaches the absent database or another refusal), so the check above can see a method that does
		used, err = touches(func() error { return call(context.Background(), &Store{}) })
		if !used && errors.Is(err, actor.ErrReadOnly) {
			t.Errorf("control: %s with a writable context was refused as read-only", name)
		}
		if !used && err == nil {
			t.Errorf("control: %s with a writable context did nothing at all, so a refusal proves nothing", name)
		}
	}
	// the drivers name no method that is not a write (a stale driver would hide a rename)
	var extra []string
	for name := range writeCalls {
		if guardTable[name] != guardcheck.Write {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	if len(extra) != 0 {
		t.Errorf("drivers for methods that are not classed write: %v", extra)
	}
}

func TestGuard_TheReadsAreNotRefusedInAReadOnlyContext(t *testing.T) {
	// a read-only view must still read: Get and List reach the (absent) database under a read-only context, they are not stopped at a guard
	ro := actor.With(context.Background(), actor.Info{ReadOnly: true})
	for name, call := range map[string]func() error{
		"Store.Get":  func() error { _, err := (&Store{}).Get(ro, guardUser, guardJob); return err },
		"Store.List": func() error { _, _, err := (&Store{}).List(ro, guardUser, ListOpts{}); return err },
	} {
		used, err := touches(call)
		if !used && errors.Is(err, actor.ErrReadOnly) {
			t.Errorf("%s was refused in a read-only context: a view as a user could not read", name)
		}
		if !used && err == nil {
			t.Errorf("%s did nothing at all", name)
		}
	}
}
