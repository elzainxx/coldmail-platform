package tenant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Resolver.IsAdmin (Phase 7, GET /v1/me's is_admin): whether the platform user has an active row in platform.admins. The fakes are the file's own (tenant_test.go).

func boolRow(v bool) pgx.Row {
	return rowFunc(func(dest ...any) error {
		if len(dest) != 1 {
			return fmt.Errorf("the read scans %d columns, the query returns 1", len(dest))
		}
		*(dest[0].(*bool)) = v
		return nil
	})
}

func TestIsAdmin_ReadsOnlyTheActiveAdminRowOfThePrincipalAndAnswersBothWays(t *testing.T) {
	for _, want := range []bool{true, false} { // the two answers: a test that can only say yes (or only no) is not a test
		db := &fakeDB{answer: func(int, string, []any) pgx.Row { return boolRow(want) }}
		got, err := resolverOver(t, db, "").IsAdmin(context.Background(), userA)
		if err != nil || got != want {
			t.Fatalf("IsAdmin with the database saying %v = %v, %v", want, got, err)
		}
		if len(db.calls) != 1 {
			t.Fatalf("the database was asked %d times, want once", len(db.calls))
		}
		q := strings.ToLower(db.calls[0].sql)
		if !strings.Contains(q, "platform.admins") || !strings.Contains(q, "disabled_at is null") || !strings.Contains(q, "id = $1") {
			t.Fatalf("the query is %q: it must read the active row of platform.admins by the user's id", db.calls[0].sql)
		}
		if strings.Contains(q, "public.users") || strings.Contains(q, "insert") || strings.Contains(q, "update") || strings.Contains(q, "delete") {
			t.Fatalf("the query is %q: it must read nothing else and write nothing", db.calls[0].sql)
		}
		if len(db.calls[0].args) != 1 || db.calls[0].args[0] != userA {
			t.Fatalf("the query's arguments are %v, want the user's id alone", db.calls[0].args)
		}
	}
}

func TestIsAdmin_RefusesWhatItCannotAnswerAndNeverSaysYesWithAnError(t *testing.T) {
	boom := errors.New("connection refused")
	for _, c := range []struct {
		name   string
		id     string
		answer func(int, string, []any) pgx.Row
		want   error
		asked  int
	}{
		{"not a uuid", "not-a-uuid", nil, ErrBadID, 0},
		{"the upper-case spelling", strings.ToUpper(userA), nil, ErrBadID, 0},
		{"a database failure", userA, func(int, string, []any) pgx.Row { return errRow(boom) }, nil, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := &fakeDB{answer: c.answer}
			if c.answer == nil {
				db = forbiddenDB(t)
			}
			got, err := resolverOver(t, db, "").IsAdmin(context.Background(), c.id)
			if err == nil || got {
				t.Fatalf("IsAdmin = %v, %v; want an error and false", got, err)
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Fatalf("error = %v, want %v", err, c.want)
			}
			if len(db.calls) != c.asked {
				t.Fatalf("the database was asked %d times, want %d", len(db.calls), c.asked)
			}
		})
	}
	// the system user is no administrator, and the database is not asked
	if got, err := resolverOver(t, forbiddenDB(t), "").IsAdmin(context.Background(), SystemUserID); got || err != nil {
		t.Fatalf("the system user: %v, %v; want false and no error", got, err)
	}
	// the twin of all of them: the same id with a good row is answered
	db := &fakeDB{answer: func(int, string, []any) pgx.Row { return boolRow(true) }}
	if got, err := resolverOver(t, db, "").IsAdmin(context.Background(), userA); err != nil || !got {
		t.Fatalf("control failed: %v, %v", got, err)
	}
	if _, err := (&Resolver{}).IsAdmin(context.Background(), userA); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("a resolver with no database: %v", err)
	}
	var nilResolver *Resolver
	if _, err := nilResolver.IsAdmin(context.Background(), userA); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("a nil resolver: %v", err)
	}
}
