//go:build harness

package harness

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coldmail-platform/platform/internal/admin"
)

// Phase 7 C8 (module 1 part), the Go half against a real Postgres: admin.Store.M1Nodes runs, as a real platform_app login, inside the store's own transaction, AFTER the check that the caller is an active
// administrator, and reads platform.m1_nodes(); a database where step 3b was never run (no such function) answers the closed ErrM1NodesUnavailable and nothing else does.
//
// THESE TESTS RUN IN db-tests (their names are TestAdmin_*, not TestM1Live*): the db-tests Postgres has the platform's schema and no module 1, so the function under test is a STAND-IN made by the test, with
// exactly the real function's result columns (the constant m1nColumns, which TestM1LiveNodes_TheFunctionIsStableReadOnlyAndHasExactlyTheDocumentedColumns compares with the real function in the full harness, so the
// stand-in cannot drift). What the stand-in is NOT: module 1. The real function, over module 1's real tables, is TestM1LiveNodes_* (admin_m1nodes_install_test.go). What is real here: the migrated platform
// schema, the platform_app login, the admin tables and the store's transaction.

const (
	m1sAdmin    = "ad000000-0000-4000-8000-0000000000b1"
	m1sPlain    = "a1a1a1a1-0000-4000-8000-0000000000b2"
	m1sDisabled = "ad000000-0000-4000-8000-0000000000b3"
	m1sNobody   = "0f0f0f0f-0000-4000-8000-0000000000b4"
)

type m1sEnv struct {
	t     *testing.T
	ctx   context.Context
	su    *pgx.Conn     // a superuser connection to the scratch database: seeding, the stand-in
	pool  *pgxpool.Pool // real platform_app logins, what the store runs on
	store *admin.Store
}

// newM1sEnv migrates a scratch database with the real binary, opens the store over a platform_app pool and seeds an active administrator, a plain user and a disabled administrator.
func newM1sEnv(t *testing.T) *m1sEnv {
	t.Helper()
	s, su := migratedScratch(t)
	e := &m1sEnv{t: t, ctx: testCtx(t), su: su}
	e.pool = mnyPool(t, s.DSN)
	e.store = admin.New(e.pool)
	for _, u := range []struct{ id, email string }{
		{m1sAdmin, "m1s-admin@example.test"}, {m1sPlain, "m1s-plain@example.test"}, {m1sDisabled, "m1s-disabled@example.test"},
	} {
		e.exec("INSERT INTO auth.users (id, email) VALUES ($1, $2)", u.id, u.email)
		e.exec("INSERT INTO public.users (id, auth_user_id, email) VALUES ($1, $1, $2)", u.id, u.email)
	}
	e.exec("INSERT INTO platform.admins (id, display_name) VALUES ($1, 'M1 Admin'), ($2, 'M1 Disabled')", m1sAdmin, m1sDisabled)
	e.exec(adminSessionSQL(m1sAdmin, m1sDisabled))
	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", m1sDisabled)
	return e
}

func (e *m1sEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.su.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("%v\n  sql: %s", err, mnyOneLine(sql))
	}
}

// standIn is the function with the real one's name, signature and result columns, answering three fixed nodes (one with everything, one quarantined with a red audit and nothing else, one provisioning with
// nothing recorded), granted exactly as the install grants the real one (nobody but platform_app).
func (e *m1sEnv) standIn() {
	e.t.Helper()
	e.exec(`CREATE OR REPLACE FUNCTION platform.m1_nodes() RETURNS TABLE (` + m1nColumns + `) LANGUAGE sql STABLE AS $f$
		SELECT * FROM (VALUES
		  ('node-a'::text, 'Alpha'::text, 'active'::text, true, true, '2026-01-02 03:04:05+00'::timestamptz, '2026-01-02 03:04:00+00'::timestamptz, true,
		   '2026-01-03 00:00:00+00'::timestamptz, true, ARRAY[]::text[], '2026-01-03 00:00:00+00'::timestamptz, 7, 20, '2026-01-03 01:00:00+00'::timestamptz, true),
		  ('node-b', NULL, 'quarantined', true, false, '2026-01-02 03:04:05+00', NULL, false,
		   '2026-01-03 00:10:00+00', false, ARRAY['dns', 'ptr'], NULL, NULL, NULL, NULL, NULL),
		  ('node-c', NULL, 'provisioning', true, NULL, '2026-01-02 03:04:05+00', NULL, false,
		   NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL)
		) AS v $f$`)
	e.exec("REVOKE ALL ON FUNCTION platform.m1_nodes() FROM PUBLIC")
	e.exec("GRANT EXECUTE ON FUNCTION platform.m1_nodes() TO platform_app")
}

// failing replaces the stand-in with one that fails with an error that is neither "does not exist" nor a privilege refusal.
func (e *m1sEnv) failing() {
	e.t.Helper()
	var res string
	if err := e.su.QueryRow(e.ctx, "SELECT pg_get_function_result('platform.m1_nodes()'::regprocedure)").Scan(&res); err != nil {
		e.t.Fatal(err)
	}
	e.exec("CREATE OR REPLACE FUNCTION platform.m1_nodes() RETURNS " + res + " LANGUAGE plpgsql STABLE AS $f$ BEGIN RAISE EXCEPTION 'm1 stand-in failure secret=hunter2' USING ERRCODE = 'XX000'; END $f$")
}

func m1sDay(d int, hh, mm int) time.Time { return time.Date(2026, 1, d, hh, mm, 0, 0, time.UTC) }

// TestAdmin_M1Nodes_ReadsTheFunctionsRowsThroughTheStoreAsPlatformAppAfterTheAdminCheck: as a real platform_app login, the store returns the function's three nodes with every field in its place (times in UTC, the
// empty failed list as an empty list and not null, the nulls as nulls), and the admin check comes FIRST: a plain user, an id no table holds and a DISABLED administrator get ErrNotAdmin and nothing else, even
// when the function would fail (the second half replaces it with one that always fails: the active administrator then gets a real error, which is neither ErrNotAdmin nor "not installed", while the others still
// get ErrNotAdmin). The paired control is the active administrator's success in the first half.
func TestAdmin_M1Nodes_ReadsTheFunctionsRowsThroughTheStoreAsPlatformAppAfterTheAdminCheck(t *testing.T) {
	e := newM1sEnv(t)
	e.standIn()

	nodes, err := e.store.M1Nodes(e.ctx, m1sAdmin)
	if err != nil {
		t.Fatalf("M1Nodes as the active administrator: %v", err)
	}
	if len(nodes) != 3 || nodes[0].ID != "node-a" || nodes[1].ID != "node-b" || nodes[2].ID != "node-c" {
		t.Fatalf("nodes = %+v, want node-a, node-b, node-c in the function's order", nodes)
	}
	a, b, c := nodes[0], nodes[1], nodes[2]
	if a.Label == nil || *a.Label != "Alpha" || a.Status != "active" || !a.Enabled || a.Port25Open == nil || !*a.Port25Open || !a.Promoted ||
		a.RegisteredAt == nil || !a.RegisteredAt.Equal(m1sDay(2, 3, 4)) || a.RegisteredAt.Location() != time.UTC || !a.CreatedAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("node a = %+v", a)
	}
	if au := a.LastAudit; au == nil || !au.OK || !au.At.Equal(m1sDay(3, 0, 0)) || au.FailedChecks == nil || len(au.FailedChecks) != 0 {
		t.Errorf("node a's audit = %+v, want green at 2026-01-03T00:00Z with an empty (not null) failed list", au)
	}
	if w := a.Warmup; w == nil || w.Used != 7 || w.Cap != 20 || !w.Current || !w.WindowStart.Equal(m1sDay(3, 0, 0)) || !w.UpdatedAt.Equal(m1sDay(3, 1, 0)) {
		t.Errorf("node a's warm-up = %+v", w)
	}
	if b.Label != nil || b.Status != "quarantined" || b.Port25Open == nil || *b.Port25Open || b.Promoted || b.RegisteredAt != nil || b.Warmup != nil {
		t.Errorf("node b = %+v", b)
	}
	if au := b.LastAudit; au == nil || au.OK || strings.Join(au.FailedChecks, ",") != "dns,ptr" {
		t.Errorf("node b's audit = %+v, want red with [dns ptr]", au)
	}
	if c.Status != "provisioning" || c.Port25Open != nil || c.LastAudit != nil || c.Warmup != nil {
		t.Errorf("node c has nothing recorded and must show nulls: %+v", c)
	}

	refused := func(when string) {
		for name, id := range map[string]string{"a plain user": m1sPlain, "an id no table holds": m1sNobody, "a disabled administrator": m1sDisabled} {
			got, err := e.store.M1Nodes(e.ctx, id)
			if !errors.Is(err, admin.ErrNotAdmin) || got != nil {
				t.Errorf("%s, %s: M1Nodes = %v, %v; want ErrNotAdmin and no nodes", when, name, got, err)
			}
		}
	}
	refused("function works")

	e.failing()
	refused("function fails")
	if got, err := e.store.M1Nodes(e.ctx, m1sAdmin); err == nil || got != nil || errors.Is(err, admin.ErrNotAdmin) || errors.Is(err, admin.ErrM1NodesUnavailable) {
		t.Fatalf("the active administrator over a failing function: %v, %v; want a real error that is neither ErrNotAdmin nor ErrM1NodesUnavailable", got, err)
	}
}

// TestAdmin_M1Nodes_WithoutStepThreeBTheViewIsUnavailableAndOnlyThen: on a database where db/install/postmodule1.sql was never run (the function does not exist) the active administrator gets
// ErrM1NodesUnavailable, a non-administrator still gets ErrNotAdmin (the check comes first), and a store whose database cannot be reached gets a real error that is NEITHER (a lost database must not read as "not
// configured"). The paired control: the same call once the function exists returns the nodes.
func TestAdmin_M1Nodes_WithoutStepThreeBTheViewIsUnavailableAndOnlyThen(t *testing.T) {
	e := newM1sEnv(t)
	var exists bool
	if err := e.su.QueryRow(e.ctx, "SELECT to_regprocedure('platform.m1_nodes()') IS NOT NULL").Scan(&exists); err != nil || exists {
		t.Fatalf("precondition: platform.m1_nodes() exists in a freshly migrated scratch database (%v, err %v): the platform's migrations must not create it, only the install step", exists, err)
	}
	got, err := e.store.M1Nodes(e.ctx, m1sAdmin)
	if !errors.Is(err, admin.ErrM1NodesUnavailable) || got != nil {
		t.Fatalf("M1Nodes without the function = %v, %v; want ErrM1NodesUnavailable", got, err)
	}
	if strings.Contains(err.Error(), "m1_nodes") || strings.Contains(err.Error(), "42883") {
		t.Errorf("the sentinel carries the database's text: %q", err)
	}
	for name, id := range map[string]string{"a plain user": m1sPlain, "a disabled administrator": m1sDisabled} {
		if _, err := e.store.M1Nodes(e.ctx, id); !errors.Is(err, admin.ErrNotAdmin) {
			t.Errorf("%s without the function: %v, want ErrNotAdmin (the admin check comes before the statement)", name, err)
		}
	}
	dead := admin.New(mnyDeadPool(t))
	if _, err := dead.M1Nodes(e.ctx, m1sAdmin); err == nil || errors.Is(err, admin.ErrM1NodesUnavailable) || errors.Is(err, admin.ErrNotAdmin) {
		t.Errorf("an unreachable database: %v; want a real error, neither 'not installed' nor 'not an administrator'", err)
	}
	// the control: the function appears and the same call works
	e.standIn()
	nodes, err := e.store.M1Nodes(e.ctx, m1sAdmin)
	if err != nil || len(nodes) != 3 {
		t.Fatalf("control: the same call once the function exists = %d nodes, %v; want 3", len(nodes), err)
	}
	// a privilege refusal on the function is a fault, not "not installed": take the grant away
	e.exec("REVOKE EXECUTE ON FUNCTION platform.m1_nodes() FROM platform_app")
	if _, err := e.store.M1Nodes(e.ctx, m1sAdmin); err == nil || errors.Is(err, admin.ErrM1NodesUnavailable) {
		t.Errorf("platform_app without EXECUTE: %v; want a real error (SQLSTATE 42501 is a fault, never the 'not configured' answer)", err)
	}
	if _, perr := e.pool.Exec(e.ctx, "SELECT * FROM platform.m1_nodes()"); sqlState(perr) != "42501" {
		t.Errorf("control: the raw call without EXECUTE has SQLSTATE %q (%v), want 42501", sqlState(perr), perr)
	}
}
