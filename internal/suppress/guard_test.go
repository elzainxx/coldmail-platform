package suppress

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/actor/guardcheck"
)

// THE STORE-LAYER GUARD OF READ-ONLY IMPERSONATION (Phase 7, decision 12) for the suppression list: every exported function and method that writes platform.suppressions begins with
// `if err := actor.RequireWritable(ctx); err != nil { return ..., err }`. The table classes the Store (what the HTTP API is given) AND the package functions under it (Add, Remove, AddMany, ImportCSV: the ones that
// hold the statements, which the public unsubscribe endpoint also calls, with a background context that carries no actor, so it is unaffected). The behaviour is held in two ways here (an AST check of the
// first statement, and a call of each write with a read-only context over a database that counts its statements) and once more against a real Postgres (tests/harness, which counts rows).
var guardTable = map[string]guardcheck.Class{
	"Store.Add":    guardcheck.Write,
	"Store.Remove": guardcheck.Write,
	"Store.Import": guardcheck.Write,
	"Store.List":   guardcheck.Read,
	"Add":          guardcheck.Write,
	"Remove":       guardcheck.Write,
	"AddMany":      guardcheck.Write,
	"ImportCSV":    guardcheck.Write,
	"Filter":       guardcheck.Read,
	"List":         guardcheck.Read,
	"Get":          guardcheck.Read,
}

func TestGuard_EveryExportedContextMethodOfTheSuppressionStoreIsClassifiedAndEveryWriteBeginsWithTheGuard(t *testing.T) {
	ms, err := guardcheck.Scan(".", []string{"Store"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) < 10 {
		t.Fatalf("the scan found only %d methods taking a context: the instrument matched (almost) nothing", len(ms))
	}
	for _, p := range guardcheck.Check(ms, guardTable) {
		t.Error(p)
	}
	if n := len(guardcheck.Writes(guardTable)); n != 7 {
		t.Errorf("the table classes %d writes, want seven (three methods of the store and the four functions under them)", n)
	}
}

// countingDB is a database that records every statement and answers as a database with nothing in it.
type countingDB struct{ stmts atomic.Int64 }

func (c *countingDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	c.stmts.Add(1)
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}
func (c *countingDB) QueryRow(context.Context, string, ...any) pgx.Row {
	c.stmts.Add(1)
	return noRow{}
}
func (c *countingDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	c.stmts.Add(1)
	return nil, errors.New("countingDB: no rows")
}

type noRow struct{}

func (noRow) Scan(...any) error { return pgx.ErrNoRows }

const (
	guardUser  = "a1a1a1a1-0000-4000-8000-000000000001"
	guardEmail = "someone@example.com"
)

var writeCalls = map[string]func(ctx context.Context, db *countingDB) error{
	"Store.Add": func(ctx context.Context, db *countingDB) error {
		s, _ := NewStore(db)
		_, _, err := s.Add(ctx, guardUser, guardEmail)
		return err
	},
	"Store.Remove": func(ctx context.Context, db *countingDB) error {
		s, _ := NewStore(db)
		_, err := s.Remove(ctx, guardUser, guardEmail)
		return err
	},
	"Store.Import": func(ctx context.Context, db *countingDB) error {
		s, _ := NewStore(db)
		_, err := s.Import(ctx, guardUser, strings.NewReader("email\nsomeone@example.com\n"), 10)
		return err
	},
	"Add": func(ctx context.Context, db *countingDB) error {
		_, err := Add(ctx, db, guardUser, guardEmail, SourceManual)
		return err
	},
	"Remove": func(ctx context.Context, db *countingDB) error {
		_, err := Remove(ctx, db, guardUser, guardEmail)
		return err
	},
	"AddMany": func(ctx context.Context, db *countingDB) error {
		_, err := AddMany(ctx, db, guardUser, []string{guardEmail}, SourceImport)
		return err
	},
	"ImportCSV": func(ctx context.Context, db *countingDB) error {
		_, err := ImportCSV(ctx, db, guardUser, strings.NewReader("email\nsomeone@example.com\n"), 10)
		return err
	},
}

func TestGuard_EveryWriteRefusesAReadOnlyContextAndSendsTheDatabaseNothing(t *testing.T) {
	ro := actor.With(context.Background(), actor.Info{ReadOnly: true, ImpersonationID: "i", AdminID: "a"})
	writes := guardcheck.Writes(guardTable)
	for _, name := range writes {
		if writeCalls[name] == nil {
			t.Fatalf("no driver for the write %s: add one to writeCalls", name)
		}
	}
	if len(writeCalls) != len(writes) {
		t.Fatalf("%d drivers for %d writes", len(writeCalls), len(writes))
	}
	for _, name := range writes {
		var db countingDB
		if err := writeCalls[name](ro, &db); !errors.Is(err, actor.ErrReadOnly) {
			t.Errorf("%s with a read-only context returned %v, want actor.ErrReadOnly", name, err)
		}
		if n := db.stmts.Load(); n != 0 {
			t.Errorf("%s with a read-only context sent the database %d statement(s), want none", name, n)
		}
		// the control: the same call with a writable context does reach the database, so the count above can be nonzero
		var live countingDB
		err := writeCalls[name](context.Background(), &live)
		if errors.Is(err, actor.ErrReadOnly) || live.stmts.Load() == 0 {
			t.Errorf("control: %s with a writable context returned %v after %d statement(s): it must reach the database", name, err, live.stmts.Load())
		}
	}
}

func TestGuard_TheReadsServeAReadOnlyContext(t *testing.T) {
	ro := actor.With(context.Background(), actor.Info{ReadOnly: true})
	var db countingDB
	s, _ := NewStore(&db)
	_, _, err := s.List(ro, guardUser, "", "", 10)
	if errors.Is(err, actor.ErrReadOnly) || db.stmts.Load() == 0 {
		t.Fatalf("List in a read-only context returned %v after %d statement(s): a view as a user must be able to read the list", err, db.stmts.Load())
	}
}
