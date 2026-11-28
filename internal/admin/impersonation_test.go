package admin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// What can be proved without a database: the refusals that are decided BEFORE the store asks it, and the mapping of the table's own refusals. A zero Store has no pool, so a call that reaches the database
// panics, which is how these tests know a refusal came first; the control (reached) shows the instrument can see a call that does reach it. The behaviour against a real Postgres (the window by the database's
// clock, the exactly-one end row, the triggers) is tests/harness/admin_impersonation_*_test.go, which the runner runs.

const (
	impAdmin = "ad000000-0000-4000-8000-00000000000a"
	impUser  = "a1a1a1a1-0000-4000-8000-000000000001"
)

// reached reports whether f touches the (absent) pool.
func reached(f func()) (touched bool) {
	defer func() {
		if recover() != nil {
			touched = true
		}
	}()
	f()
	return false
}

func TestImpersonation_RefusalsAreDecidedBeforeTheDatabaseIsAsked(t *testing.T) {
	s := &Store{}
	ctx := context.Background()
	for name, c := range map[string]struct {
		call func() error
		want func(error) bool
		desc string
	}{
		"a reason that is too short": {
			call: func() error { _, err := s.StartImpersonation(ctx, impAdmin, impUser, "ab", time.Minute); return err },
			want: func(err error) bool { return errors.Is(err, ErrReasonRequired) }, desc: "ErrReasonRequired",
		},
		"a blank reason": {
			call: func() error {
				_, err := s.StartImpersonation(ctx, impAdmin, impUser, "   \t ", time.Minute)
				return err
			},
			want: func(err error) bool { return errors.Is(err, ErrReasonRequired) }, desc: "ErrReasonRequired",
		},
		"a reason that is too long": {
			call: func() error {
				_, err := s.StartImpersonation(ctx, impAdmin, impUser, strings.Repeat("x", MaxReason+1), time.Minute)
				return err
			},
			want: func(err error) bool { return errors.Is(err, ErrReasonRequired) }, desc: "ErrReasonRequired",
		},
		"a user id that is not a uuid": {
			call: func() error {
				_, err := s.StartImpersonation(ctx, impAdmin, "not-a-uuid", "looking at a support ticket", time.Minute)
				return err
			},
			want: func(err error) bool {
				var ve *ValidationError
				return errors.As(err, &ve) && ve.Field == "user_id" && ve.Why == "malformed"
			}, desc: "a validation error on user_id",
		},
		"a window of zero": {
			call: func() error {
				_, err := s.StartImpersonation(ctx, impAdmin, impUser, "looking at a support ticket", 0)
				return err
			},
			want: func(err error) bool { return err != nil && !errors.Is(err, ErrNotAdmin) }, desc: "an error",
		},
		"a window past the table's own bound": {
			call: func() error {
				_, err := s.StartImpersonation(ctx, impAdmin, impUser, "looking at a support ticket", MaxImpersonationTTL+time.Second)
				return err
			},
			want: func(err error) bool { return err != nil }, desc: "an error",
		},
		"ending an id that is not a uuid": {
			call: func() error { return s.EndImpersonation(ctx, impAdmin, "nope") },
			want: func(err error) bool { return errors.Is(err, ErrNotFound) }, desc: "ErrNotFound",
		},
	} {
		var err error
		if reached(func() { err = c.call() }) {
			t.Errorf("%s: the store asked the database before refusing", name)
			continue
		}
		if !c.want(err) {
			t.Errorf("%s: got %v, want %s", name, err, c.desc)
		}
	}
	// a header that is not a uuid is refused without a database, and is not an error (the middleware answers it as an invalid header)
	for _, bad := range []string{"", "x", "../../etc/passwd", impUser + "0", strings.Repeat("a", 100)} {
		var (
			id  string
			ok  bool
			err error
		)
		if reached(func() { id, ok, err = s.ResolveImpersonation(ctx, impAdmin, bad) }) {
			t.Errorf("a header of %q reached the database", bad)
			continue
		}
		if id != "" || ok || err != nil {
			t.Errorf("a header of %q resolved to (%q, %v, %v)", bad, id, ok, err)
		}
	}
	// the control: a call whose input is fine does reach the database (here it panics on the absent pool), so the checks above would have seen it
	if !reached(func() { _, _, _ = s.ResolveImpersonation(ctx, impAdmin, impUser) }) {
		t.Fatal("control: a well-formed header did not reach the database, so the instrument cannot see a call that does")
	}
	if !reached(func() {
		_, _ = s.StartImpersonation(ctx, impAdmin, impUser, "looking at a support ticket", time.Minute)
	}) {
		t.Fatal("control: a valid start did not reach the database")
	}
}

func TestImpersonation_TheTablesRefusalsMapToTheStoresErrorsByConstraintName(t *testing.T) {
	pg := func(code, constraint string) error {
		return &pgconn.PgError{Code: code, ConstraintName: constraint, Message: "secret text that must not travel"}
	}
	for name, c := range map[string]struct {
		err  error
		want func(error) bool
	}{
		"the one open per admin": {pg("23505", impConOneOpen), func(e error) bool { return errors.Is(e, ErrImpersonationActive) }},
		"an admin as the target": {pg("23514", impConTargetIsAdmin), func(e error) bool {
			var ve *ValidationError
			return errors.As(e, &ve) && ve.Field == "user_id" && ve.Why == "is_an_administrator"
		}},
		"an inactive target":     {pg("23514", impConTargetInactive), func(e error) bool { return errors.Is(e, ErrNotFound) }},
		"a disabled admin":       {pg("23514", impConAdminDisabled), func(e error) bool { return errors.Is(e, ErrNotAdmin) }},
		"an unknown target user": {pg("23503", impConUserFK), func(e error) bool { return errors.Is(e, ErrNotFound) }},
	} {
		got := impersonationErr(c.err)
		if got == nil || !c.want(got) {
			t.Errorf("%s: mapped to %v", name, got)
		}
		if got != nil && strings.Contains(got.Error(), "secret text") {
			t.Errorf("%s: the database's message travelled: %v", name, got)
		}
	}
	// the controls: the same constraint name under another SQLSTATE, another constraint, and a non-database error are not mapped
	for name, e := range map[string]error{
		"the right name, the wrong state":      pg("23503", impConOneOpen),
		"another constraint":                   pg("23514", "some_other_check"),
		"an error that is not the database's":  errors.New("boom"),
		"the one open under a check-violation": pg("23514", impConOneOpen),
	} {
		if got := impersonationErr(e); got != nil {
			t.Errorf("%s: was mapped to %v, want nil (the caller then treats it as an internal error)", name, got)
		}
	}
}

// The audit row of a look at content under a window (AuditImpersonatedView): what is decided before the database is asked, and that the statement's interval is the window the package names.
func TestAuditImpersonatedView_AHoleInTheRowIsRefusedBeforeTheDatabaseAndTheStatementHoldsTheWindow(t *testing.T) {
	s := &Store{}
	ctx := context.Background()
	good := ImpersonatedView{ImpersonationID: "1c1c1c1c-0000-4000-8000-000000000001", Route: "/v1/jobs/{id}/results", TargetType: "job", TargetID: "0b000000-0000-4000-8000-000000000001", TargetUserID: impUser}
	mutate := map[string]func(v ImpersonatedView) ImpersonatedView{
		"no route":                      func(v ImpersonatedView) ImpersonatedView { v.Route = ""; return v },
		"no target type":                func(v ImpersonatedView) ImpersonatedView { v.TargetType = ""; return v },
		"no target id":                  func(v ImpersonatedView) ImpersonatedView { v.TargetID = ""; return v },
		"a window id that is no uuid":   func(v ImpersonatedView) ImpersonatedView { v.ImpersonationID = "nope"; return v },
		"a viewed user that is no uuid": func(v ImpersonatedView) ImpersonatedView { v.TargetUserID = "x@example.test"; return v },
	}
	for name, m := range mutate {
		var err error
		if reached(func() { err = s.AuditImpersonatedView(ctx, impAdmin, m(good)) }) {
			t.Errorf("%s: the database was asked", name)
			continue
		}
		if !errors.Is(err, ErrAuditUnavailable) {
			t.Errorf("%s: %v, want ErrAuditUnavailable", name, err)
		}
	}
	var err error
	if reached(func() { err = s.AuditImpersonatedView(ctx, "not-a-uuid", good) }) || !errors.Is(err, ErrAuditUnavailable) {
		t.Errorf("an administrator id that is no uuid: %v", err)
	}
	// the control: a whole row does reach the database (here the absent pool)
	if !reached(func() { _ = s.AuditImpersonatedView(ctx, impAdmin, good) }) {
		t.Fatal("control: a whole row did not reach the database, so the checks above could not have seen it")
	}
	if ActionImpersonatedView != "content.impersonated_view" || ImpersonatedViewWindow != 5*time.Minute {
		t.Errorf("the action is %q and the window %s", ActionImpersonatedView, ImpersonatedViewWindow)
	}
	// the row is a content view of the one action with a fixed reason, ids and the route and nothing else in its details, written once per five minutes
	row := impViewAudit(good)
	if row.Type != EntryContentView || row.Action != ActionImpersonatedView || row.Reason != "impersonated view" || row.OnceWithin != ImpersonatedViewWindow {
		t.Errorf("the row is %+v", row)
	}
	if len(row.Details) != 2 || row.Details["impersonation_id"] != good.ImpersonationID || row.Details["route"] != good.Route {
		t.Errorf("the details are %v, want exactly the window and the route", row.Details)
	}
	if row.TargetType != "job" || row.TargetID != good.TargetID || row.TargetUserID != impUser {
		t.Errorf("the target is %s %s of %s", row.TargetType, row.TargetID, row.TargetUserID)
	}
	// it goes through THE statement of the package, in a TRANSACTION, after the timeout and the advisory lock of its identity, with the window in seconds as the statement's last parameter
	tx := &capturedTx{}
	if err := s.writeAudit(ctx, tx, impAdmin, row); err != nil {
		t.Fatal(err)
	}
	if len(tx.sqls) != 3 || tx.sqls[0] != sqlAuditOnceWait || tx.sqls[1] != sqlAuditOnceLock || tx.sqls[2] != sqlWriteAudit {
		t.Fatalf("a row written once ran %d statement(s), want the lock timeout, the lock and the insert in that order", len(tx.sqls))
	}
	if args := tx.args[2]; len(args) != 9 || args[8] != 300.0 {
		t.Errorf("the insert ran with %d argument(s), the last %v; want nine and 300 seconds", len(args), args[len(args)-1])
	}
	if want := ImpersonatedViewIdentity(impAdmin, good); len(tx.args[1]) != 1 || tx.args[1][0] != want {
		t.Errorf("the lock was asked for %v, want the look's identity %q", tx.args[1], want)
	}
	// the identity is that of the look: the same look gives the same text, any change of window, route, target or administrator another
	same := ImpersonatedViewIdentity(impAdmin, good)
	if again := ImpersonatedViewIdentity(impAdmin, good); again != same {
		t.Error("the identity of one look is not stable")
	}
	for name, v := range map[string]ImpersonatedView{
		"another window": func() ImpersonatedView {
			v := good
			v.ImpersonationID = "1c1c1c1c-0000-4000-8000-000000000002"
			return v
		}(),
		"another route":  func() ImpersonatedView { v := good; v.Route = "/v1/jobs/{id}/results.csv"; return v }(),
		"another target": func() ImpersonatedView { v := good; v.TargetID = "0b000000-0000-4000-8000-000000000002"; return v }(),
	} {
		if ImpersonatedViewIdentity(impAdmin, v) == same {
			t.Errorf("%s has the identity of the first look: the two would share a lock and a row", name)
		}
	}
	if ImpersonatedViewIdentity("ad000000-0000-4000-8000-00000000000b", good) == same {
		t.Error("another administrator has the identity of the first: the two would share a lock and a row")
	}
	// the pool cannot take the lock for a statement that ends at once: a row written once is refused on anything but a transaction, before any statement
	pool := &capturedExec{}
	if err := s.writeAudit(ctx, pool, impAdmin, row); !errors.Is(err, ErrAuditUnavailable) || pool.sql != "" {
		t.Errorf("a row written once on a bare connection: %v, statement run: %v", err, pool.sql != "")
	}
	// an ordinary row is one statement with 0 seconds, and no lock: it is never deduplicated and never waits
	plain := &capturedExec{}
	if err := s.writeAudit(ctx, plain, impAdmin, Audit{Action: "m3.enable", TargetType: "user", TargetID: impUser, TargetUserID: impUser, Reason: "a reason"}); err != nil || plain.args[8] != 0.0 || plain.sql != sqlWriteAudit {
		t.Errorf("an ordinary row sent %v (%v), want one statement of 0 seconds: it is never deduplicated", plain.args[8], err)
	}
	// a row that is written once but names no user cannot be told from the rest: refused before any statement
	none := &capturedTx{}
	if err := s.writeAudit(ctx, none, impAdmin, Audit{Action: "x", TargetType: "x", TargetID: "x", Reason: "x", OnceWithin: time.Minute}); !errors.Is(err, ErrAuditUnavailable) || len(none.sqls) != 0 {
		t.Errorf("a deduplicated row with no user: %v, statements run: %d", err, len(none.sqls))
	}
	// a lock that cannot be had (the wait ran out, the database is down) is a row that is not on record: ErrAuditUnavailable, and the insert is NOT run
	stuck := &capturedTx{failOn: sqlAuditOnceLock}
	if err := s.writeAudit(ctx, stuck, impAdmin, row); !errors.Is(err, ErrAuditUnavailable) || len(stuck.sqls) != 2 {
		t.Errorf("a lock that could not be had: %v after %d statement(s), want ErrAuditUnavailable after the timeout and the lock", err, len(stuck.sqls))
	}
	// the key is in the platform's band, away from its constant keys, whatever the hash is (the SQL is the database's: tests/harness checks the number it gives)
	if !strings.Contains(OnceLockKeySQL, "7400000000::bigint + (hashtextextended($1::text, 0) & 67108863)") || 7_400_000_000+67_108_863 > 7_999_999_999 {
		t.Errorf("the key expression %q is not in the platform's band", OnceLockKeySQL)
	}
	if lo, hi := int64(7_400_000_000), int64(7_400_000_000+67_108_863); lo <= 7_100_000_001 && 7_100_000_001 <= hi || lo <= 7_200_000_002 && 7_200_000_002 <= hi {
		t.Error("the key range holds a constant key of the platform (the migrator's or the loop leader's)")
	}
	for _, want := range []string{"WHERE $9::double precision <= 0 OR NOT EXISTS", "a.target_user_id = $6::uuid", "a.details = $8::jsonb", "a.created_at > now() - make_interval(secs => $9::double precision)"} {
		if !strings.Contains(sqlWriteAudit, want) {
			t.Errorf("the statement does not hold %q", want)
		}
	}
}

// capturedExec records the one statement and its arguments.
type capturedExec struct {
	sql  string
	args []any
}

func (c *capturedExec) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.sql, c.args = sql, args
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

// capturedTx is a transaction that records the statements it is given, in order, with their arguments; failOn makes the statement of that text fail. Only Exec is implemented: the rest of pgx.Tx is the embedded
// nil interface, which a call of it would turn into a panic (the code under test calls nothing else).
type capturedTx struct {
	pgx.Tx
	sqls   []string
	args   [][]any
	failOn string
}

func (c *capturedTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.sqls = append(c.sqls, sql)
	c.args = append(c.args, args)
	if c.failOn != "" && sql == c.failOn {
		return pgconn.CommandTag{}, errors.New("lock wait timeout")
	}
	return pgconn.NewCommandTag("OK"), nil
}
