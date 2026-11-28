//go:build harness

package harness

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Phase 7 C8 (module 1 part): the admin console shows module 1's nodes READ-ONLY, through a second install function, platform.m1_nodes() (db/install/postmodule1.sql, Docs/install.md step 3b), because module 1 has no
// operator API. THESE tests are the half only a database can prove, on the pinned supabase image as the real roles, against module 1's real tables: what the function is (owner, SECURITY DEFINER, STABLE, the pinned
// path, exactly one SELECT over exactly three tables, exactly the documented columns), who may execute it, what it returns for seeded rows (and what it never returns), that an empty table gives an empty answer, that the
// answer stops at 500, and that calling it writes nothing.
//
// THE NAME. Every test is TestM1LiveNodes_*: they need module 1 migrated and the install step run, so the db-tests workflow (which has no module 1) skips them by the prefix TestM1Live (tests/harness/run-db-tests.sh) and
// the full harness runs and counts them; newAdminNodesEnv FAILS, never skips, where module 1 or the function is not there (the same rule as TestM1LiveProvision_*). The Go half (the store and the HTTP layer) is proven in
// db-tests as TestAdmin_M1Nodes_* (admin_m1nodes_store_test.go) against a stand-in function with the SAME result columns, which TestM1LiveNodes_TheFunctionIsStableReadOnlyAndHasExactlyTheDocumentedColumns pins.
//
// Nothing here commits: every seed lives in a transaction that is rolled back when the test ends (the function is called inside that transaction, as platform_app, through SET LOCAL ROLE, so it sees the seeds). The
// real-login test (admin_m1nodes_live_test.go) is the one that commits, and cleans up.

const m1nFn = "platform.m1_nodes()"

// m1nFnReg is the function as a catalog lookup, written into statements (a constant, never a parameter).
const m1nFnReg = "'" + m1nFn + "'::regprocedure"

// m1nColumns is the function's result exactly as the catalog prints it (name type, in order). The stand-in of the db-tests store tests is built from the same constant, and the live test below compares the real
// function with it, so the stand-in cannot drift from the function it stands for.
const m1nColumns = "node_id text, label text, status text, enabled boolean, port25_open boolean, created_at timestamp with time zone, registered_at timestamp with time zone, promoted boolean, " +
	"last_audit_at timestamp with time zone, last_audit_green boolean, last_audit_failed text[], warmup_window_start timestamp with time zone, warmup_count integer, warmup_cap integer, " +
	"warmup_updated_at timestamp with time zone, warmup_current boolean"

// m1nTables are the only tables the function may read.
var m1nTables = []string{"node_audits", "node_warmup", "nodes"}

type adminNodesEnv struct {
	t   *testing.T
	ctx context.Context
}

// newAdminNodesEnv FAILS (never skips) when the live database has no module 1 nodes table or no function: these tests need the full harness, where run.sh migrated module 1 and ran db/install/postmodule1.sql.
func newAdminNodesEnv(t *testing.T) *adminNodesEnv {
	t.Helper()
	requireLiveMigrated(t)
	e := &adminNodesEnv{t: t, ctx: testCtx(t)}
	var present, installed bool
	if err := liveAdmin(t).QueryRow(e.ctx, "SELECT to_regclass('verify.nodes') IS NOT NULL AND to_regclass('verify.node_audits') IS NOT NULL AND to_regclass('verify.node_warmup') IS NOT NULL, to_regprocedure($1) IS NOT NULL", m1nFn).Scan(&present, &installed); err != nil {
		t.Fatalf("cannot ask the live database whether module 1 and the function are there: %v", err)
	}
	if !present {
		t.Fatalf("module 1's verify.nodes, verify.node_audits or verify.node_warmup does not exist in the live database: this test needs the full harness, where module 1 is migrated (the db-tests run skips TestM1Live*)")
	}
	if !installed {
		t.Fatalf("%s does not exist in the live database: db/install/postmodule1.sql was not run after module 1's migrations (tests/harness/run.sh stage 4 runs it; Docs/install.md step 3b)", m1nFn)
	}
	return e
}

// rw is a read-write transaction on a superuser connection to the live database; it is rolled back when the test ends and nothing run in it is ever committed.
func (e *adminNodesEnv) rw() pgx.Tx { return shapeRWTx(e.t, liveAdmin(e.t)) }

// exec runs statements in the transaction, failing the test on the first error.
func (e *adminNodesEnv) exec(tx pgx.Tx, what string, sql ...string) {
	e.t.Helper()
	for _, s := range sql {
		if _, err := tx.Exec(e.ctx, s); err != nil {
			e.t.Fatalf("%s: %v\n  sql: %s", what, err, mnyOneLine(s))
		}
	}
}

// ---- who may execute it ----

// m1nAclProblems says who can execute the function, in sentences; none means exactly the owner and platform_app hold EXECUTE, nobody holds it with grant option, and no other role of the image, directly or through a
// membership, can call it.
func m1nAclProblems(ctx context.Context, q m1pQ) ([]string, error) {
	var v []string
	acl, err := m1pStrings(ctx, q, `SELECT (CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE pg_get_userbyid(a.grantee) END) || ':' || a.privilege_type || ':' || a.is_grantable::text
		FROM pg_proc p CROSS JOIN LATERAL aclexplode(COALESCE(p.proacl, acldefault('f', p.proowner))) a WHERE p.oid = `+m1nFnReg+` ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	if got, want := strings.Join(acl, ", "), "platform_app:EXECUTE:false, verify_admin:EXECUTE:false"; got != want {
		v = append(v, fmt.Sprintf("the privileges on %s are [%s], want exactly [%s] (the owner and platform_app, nobody WITH GRANT OPTION)", m1nFn, got, want))
	}
	for _, role := range []string{"platform_app", "verify_app", "anon", "authenticated", "service_role", "platform_admin", "platform_owner"} {
		var exists, can bool
		if err := q.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_roles WHERE rolname = $1::name), COALESCE((SELECT has_function_privilege(r.oid, p.oid, 'EXECUTE') FROM pg_roles r, pg_proc p WHERE r.rolname = $1::name AND p.oid = "+m1nFnReg+"), false)", role).Scan(&exists, &can); err != nil {
			return nil, err
		}
		switch {
		case !exists:
			v = append(v, fmt.Sprintf("role %s does not exist: this is not the Supabase image the install is written for, and the check could not look at it", role))
		case role == "platform_app" && !can:
			v = append(v, "platform_app cannot execute "+m1nFn+": the console could not show module 1's nodes")
		case role != "platform_app" && can:
			v = append(v, fmt.Sprintf("role %s can execute %s, and only platform_app may", role, m1nFn))
		}
	}
	return v, nil
}

// TestM1LiveNodes_ExecuteIsHeldByPlatformAppAndNobodyElse: the catalog says the function's privileges are exactly the owner's and platform_app's, with no grant option, and has_function_privilege says that PUBLIC
// (through anon, authenticated, service_role and verify_app, every role the image's default privileges could have reached) and the platform's own other roles cannot call it. The paired controls: the instrument says
// TRUE for platform_app, and each breakage below (made in a rolled-back transaction as the superuser) is reported by name, so the checker can say no.
func TestM1LiveNodes_ExecuteIsHeldByPlatformAppAndNobodyElse(t *testing.T) {
	e := newAdminNodesEnv(t)
	live := liveAdmin(t)
	v, err := m1nAclProblems(e.ctx, live)
	if err != nil {
		t.Fatalf("the checker could not run: %v", err)
	}
	if len(v) != 0 {
		t.Fatalf("the function's privileges are wrong:\n  %s", strings.Join(v, "\n  "))
	}
	var can bool
	if err := live.QueryRow(e.ctx, "SELECT has_function_privilege('platform_app'::name, "+m1nFnReg+", 'EXECUTE')").Scan(&can); err != nil || !can {
		t.Fatalf("control: has_function_privilege says platform_app cannot execute the function (%v, err %v): the instrument cannot say yes", can, err)
	}
	for _, c := range []struct{ what, grant, want string }{
		{"a grant to PUBLIC", "GRANT EXECUTE ON FUNCTION " + m1nFn + " TO PUBLIC", "PUBLIC:EXECUTE"},
		{"a grant to anon", "GRANT EXECUTE ON FUNCTION " + m1nFn + " TO anon", "role anon can execute"},
		{"a grant to authenticated", "GRANT EXECUTE ON FUNCTION " + m1nFn + " TO authenticated", "role authenticated can execute"},
		{"a grant to service_role", "GRANT EXECUTE ON FUNCTION " + m1nFn + " TO service_role", "role service_role can execute"},
		{"a grant to verify_app", "GRANT EXECUTE ON FUNCTION " + m1nFn + " TO verify_app", "role verify_app can execute"},
		{"a grant to platform_admin", "GRANT EXECUTE ON FUNCTION " + m1nFn + " TO platform_admin", "role platform_admin can execute"},
		{"platform_app's grant WITH GRANT OPTION", "GRANT EXECUTE ON FUNCTION " + m1nFn + " TO platform_app WITH GRANT OPTION", "platform_app:EXECUTE:true"},
		{"platform_app's grant taken away", "REVOKE EXECUTE ON FUNCTION " + m1nFn + " FROM platform_app", "platform_app cannot execute"},
	} {
		tx := e.rw()
		e.exec(tx, c.what, c.grant)
		got, err := m1nAclProblems(e.ctx, tx)
		_ = tx.Rollback(e.ctx)
		if err != nil {
			t.Fatalf("%s: the checker could not run: %v", c.what, err)
		}
		if !strings.Contains(strings.Join(got, "\n"), c.want) {
			t.Errorf("%s: the checker reported %v, want a problem containing %q: it cannot fail", c.what, got, c.want)
		}
	}
	if v, err := m1nAclProblems(e.ctx, live); err != nil || len(v) != 0 {
		t.Fatalf("after the rolled-back breakages the function's privileges read %v (err %v): a breakage was not rolled back", v, err)
	}
}

// ---- what it is ----

var (
	m1nWriteWords  = regexp.MustCompile(`(?i)\b(insert|update|delete|truncate|merge|copy|grant|revoke|alter|drop|create|execute|lock|set)\b`)
	m1nSecretWords = regexp.MustCompile(`(?i)base_url|current_host_ip|token|secret|password`)
	m1nVerifyRef   = regexp.MustCompile(`(?i)\bverify\.([a-z_]+)`)
)

// m1nShapeProblems says whether the function is what db/install/postmodule1.sql builds, in sentences: schema platform, one function of that name, owner verify_admin (not a superuser, not BYPASSRLS), SECURITY DEFINER,
// STABLE, search_path pinned to pg_catalog, pg_temp, a table result with exactly the documented columns, a body that names no word of writing and no secret-bearing column and reads exactly three tables of module 1,
// and the schema's privileges (platform_app USAGE and no CREATE, verify_admin neither).
func m1nShapeProblems(ctx context.Context, q m1pQ) ([]string, error) {
	var v []string
	var n int
	if err := q.QueryRow(ctx, "SELECT count(*) FROM pg_proc WHERE pronamespace = 'platform'::regnamespace AND proname = 'm1_nodes'").Scan(&n); err != nil {
		return nil, err
	}
	if n != 1 {
		v = append(v, fmt.Sprintf("schema platform holds %d functions named m1_nodes, want exactly 1 (an overload would be a second, unreviewed door)", n))
	}
	var owner, ret, volatile, src, cols string
	var secdef, retset, super, bypass bool
	var cfg []string
	if err := q.QueryRow(ctx, `SELECT pg_get_userbyid(p.proowner), p.prorettype::regtype::text, p.proretset, p.provolatile::text, p.prosecdef, COALESCE(p.proconfig, ARRAY[]::text[]), p.prosrc,
		COALESCE((SELECT string_agg(u.n || ' ' || format_type(u.t, NULL), ', ' ORDER BY u.ord) FROM unnest(p.proargnames, p.proallargtypes) WITH ORDINALITY AS u(n, t, ord)), ''),
		(SELECT rolsuper FROM pg_roles WHERE oid = p.proowner), (SELECT rolbypassrls FROM pg_roles WHERE oid = p.proowner)
		FROM pg_proc p WHERE p.oid = `+m1nFnReg).Scan(&owner, &ret, &retset, &volatile, &secdef, &cfg, &src, &cols, &super, &bypass); err != nil {
		return nil, err
	}
	if owner != "verify_admin" {
		v = append(v, fmt.Sprintf("the function is owned by %s, want verify_admin (the role that holds module 1's table privileges, and no other)", owner))
	}
	if super || bypass {
		v = append(v, fmt.Sprintf("the function's owner is a superuser (%v) or BYPASSRLS (%v): a SECURITY DEFINER function would run with far more than one SELECT", super, bypass))
	}
	if !secdef {
		v = append(v, "the function is not SECURITY DEFINER: platform_app has no right on module 1's tables, so it would fail for the service (and, if it ever worked, run with the caller's rights)")
	}
	if !m1pContains(cfg, "search_path=pg_catalog, pg_temp") {
		v = append(v, fmt.Sprintf("the function does not pin search_path = pg_catalog, pg_temp (proconfig %v): a SECURITY DEFINER function without it can be hijacked by an object the caller shadows", cfg))
	}
	if volatile != "s" {
		v = append(v, fmt.Sprintf("the function is not STABLE (provolatile %q): STABLE is what makes the engine itself refuse any write inside it, which is the read-only guarantee", volatile))
	}
	if ret != "record" || !retset {
		v = append(v, fmt.Sprintf("the function returns %s (set: %v), want a table (setof record)", ret, retset))
	}
	if cols != m1nColumns {
		v = append(v, fmt.Sprintf("the function's result columns are [%s], want exactly [%s]: a new column is a decision (Docs/admin-api.md, Docs/install.md), never an accident", cols, m1nColumns))
	}
	if w := m1nWriteWords.FindAllString(src, -1); len(w) > 0 {
		v = append(v, fmt.Sprintf("the function body mentions %v: it is one SELECT and nothing else", w))
	}
	if w := m1nSecretWords.FindAllString(src, -1); len(w) > 0 {
		v = append(v, fmt.Sprintf("the function body names %v: no address, token or audit text may leave it", w))
	}
	seen := map[string]bool{}
	for _, m := range m1nVerifyRef.FindAllStringSubmatch(src, -1) {
		seen[strings.ToLower(m[1])] = true
	}
	var got []string
	for t := range seen {
		got = append(got, t)
	}
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(m1nTables, ",") {
		v = append(v, fmt.Sprintf("the function reads verify tables %v, want exactly %v", got, m1nTables))
	}
	for _, r := range []struct {
		role, priv string
		want       bool
	}{
		{"platform_app", "USAGE", true}, {"platform_app", "CREATE", false}, {"verify_admin", "USAGE", false}, {"verify_admin", "CREATE", false},
	} {
		var got bool
		if err := q.QueryRow(ctx, "SELECT has_schema_privilege($1::name, 'platform'::text, $2::text)", r.role, r.priv).Scan(&got); err != nil {
			return nil, err
		}
		if got != r.want {
			v = append(v, fmt.Sprintf("%s holds %s on schema platform = %v, want %v (the install grants verify_admin both for the length of its transaction and takes them back)", r.role, r.priv, got, r.want))
		}
	}
	return v, nil
}

// TestM1LiveNodes_TheFunctionIsStableReadOnlyAndHasExactlyTheDocumentedColumns: the catalog says it is owned by verify_admin (not a superuser), SECURITY DEFINER, STABLE, with search_path pinned, in schema platform, a
// table with exactly the documented columns (the stand-in of the db-tests store tests is built from the same list), one SELECT over exactly node_audits, node_warmup and nodes; that platform_app can use schema platform
// and not create in it, and that verify_admin holds neither right on it after the install. Each breakage below, made in a rolled-back transaction, is reported by name: a SECURITY INVOKER function, a reset path, a
// VOLATILE declaration (the read-only guarantee), another owner, a superuser owner, an overload, a body that deletes, a body that reads another table, a body that names base_url, and a result with an extra column.
func TestM1LiveNodes_TheFunctionIsStableReadOnlyAndHasExactlyTheDocumentedColumns(t *testing.T) {
	e := newAdminNodesEnv(t)
	live := liveAdmin(t)
	v, err := m1nShapeProblems(e.ctx, live)
	if err != nil {
		t.Fatalf("the checker could not run: %v", err)
	}
	if len(v) != 0 {
		t.Fatalf("the function is not what the install builds:\n  %s", strings.Join(v, "\n  "))
	}
	var res string
	if err := live.QueryRow(e.ctx, "SELECT pg_get_function_result("+m1nFnReg+")").Scan(&res); err != nil || !strings.HasPrefix(res, "TABLE(") {
		t.Fatalf("pg_get_function_result = %q (err %v), want a TABLE(...)", res, err)
	}
	header := " LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$ BEGIN "
	replace := func(body string) string {
		return "CREATE OR REPLACE FUNCTION " + m1nFn + " RETURNS " + res + header + body + " RETURN; END $f$"
	}
	for _, c := range []struct{ what, sql, want string }{
		{"SECURITY INVOKER", "ALTER FUNCTION " + m1nFn + " SECURITY INVOKER", "not SECURITY DEFINER"},
		{"the pinned path reset", "ALTER FUNCTION " + m1nFn + " RESET search_path", "does not pin search_path"},
		{"another search_path", "ALTER FUNCTION " + m1nFn + " SET search_path = public", "does not pin search_path"},
		{"VOLATILE", "ALTER FUNCTION " + m1nFn + " VOLATILE", "is not STABLE"},
		{"IMMUTABLE", "ALTER FUNCTION " + m1nFn + " IMMUTABLE", "is not STABLE"},
		{"owned by platform_owner", "ALTER FUNCTION " + m1nFn + " OWNER TO platform_owner", "is owned by platform_owner"},
		{"owned by a superuser", "ALTER FUNCTION " + m1nFn + " OWNER TO supabase_admin", "owner is a superuser"},
		{"a second overload", "CREATE FUNCTION platform.m1_nodes(p int) RETURNS int LANGUAGE sql AS $$ SELECT 1 $$", "2 functions named m1_nodes"},
		{"verify_admin keeps CREATE on schema platform", "GRANT CREATE ON SCHEMA platform TO verify_admin", "verify_admin holds CREATE on schema platform"},
		{"verify_admin keeps USAGE on schema platform", "GRANT USAGE ON SCHEMA platform TO verify_admin", "verify_admin holds USAGE on schema platform"},
		{"platform_app may create in schema platform", "GRANT CREATE ON SCHEMA platform TO platform_app", "platform_app holds CREATE on schema platform"},
		{"a body that deletes", replace("DELETE FROM verify.node_warmup WHERE false;"), "body mentions"},
		{"a body that reads another table of module 1", replace("PERFORM 1 FROM verify.api_callers;"), "reads verify tables"},
		{"a body that names base_url", replace("PERFORM n.base_url FROM verify.nodes n;"), "body names"},
		{"a result with an extra column", "DROP FUNCTION " + m1nFn + "; CREATE FUNCTION platform.m1_nodes() RETURNS TABLE (node_id text, base_url text) LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $f$ SELECT n.id, n.status FROM verify.nodes n $f$", "result columns"},
	} {
		tx := e.rw()
		e.exec(tx, c.what, c.sql)
		got, err := m1nShapeProblems(e.ctx, tx)
		_ = tx.Rollback(e.ctx)
		if err != nil {
			t.Fatalf("%s: the checker could not run: %v", c.what, err)
		}
		if !strings.Contains(strings.Join(got, "\n"), c.want) {
			t.Errorf("%s: the checker reported %v, want a problem containing %q: it cannot fail", c.what, got, c.want)
		}
	}
	if v, err := m1nShapeProblems(e.ctx, live); err != nil || len(v) != 0 {
		t.Fatalf("after the rolled-back breakages the function reads %v (err %v): a breakage was not rolled back", v, err)
	}
}

// TestM1LiveNodes_AStableFunctionCannotWriteTheEngineRefusesIt is the mechanism behind the read-only guarantee, shown on a function of the test's own: a STABLE function whose body is an INSERT is refused by the
// engine when it is called (SQLSTATE 0A000, "not allowed in a non-volatile function"), so the declaration the previous test pins is a wall and not a label. The paired control is the same function declared
// VOLATILE, which writes its row: the refusal is the declaration's doing.
func TestM1LiveNodes_AStableFunctionCannotWriteTheEngineRefusesIt(t *testing.T) {
	e := newAdminNodesEnv(t)
	mk := func(volatility string) pgx.Tx {
		tx := e.rw()
		e.exec(tx, "the probe", "CREATE TEMP TABLE m1n_probe (x int)",
			"CREATE FUNCTION pg_temp.m1n_probe_fn() RETURNS void LANGUAGE sql "+volatility+" AS $$ INSERT INTO pg_temp.m1n_probe VALUES (1) $$")
		return tx
	}
	stable := mk("STABLE")
	_, err := stable.Exec(e.ctx, "SELECT pg_temp.m1n_probe_fn()")
	_ = stable.Rollback(e.ctx)
	if sqlState(err) != "0A000" {
		t.Fatalf("a STABLE function that inserts: %v (SQLSTATE %q), want the engine's refusal 0A000", err, sqlState(err))
	}
	volatile := mk("VOLATILE")
	defer func() { _ = volatile.Rollback(e.ctx) }()
	if _, err := volatile.Exec(e.ctx, "SELECT pg_temp.m1n_probe_fn()"); err != nil {
		t.Fatalf("control: the same function declared VOLATILE: %v", err)
	}
	var n int
	if err := volatile.QueryRow(e.ctx, "SELECT count(*) FROM pg_temp.m1n_probe").Scan(&n); err != nil || n != 1 {
		t.Fatalf("control: the VOLATILE function wrote %d row(s) (err %v), want 1", n, err)
	}
}

// ---- what it returns ----

// adminNodeRow is one row of the function as the test reads it (its own scan, not the platform's).
type adminNodeRow struct {
	ID             string
	Label          *string
	Status         string
	Enabled        bool
	Port25         *bool
	Created        time.Time
	Registered     *time.Time
	Promoted       bool
	AuditAt        *time.Time
	AuditGreen     *bool
	Failed         []string
	WhStart        *time.Time
	WhCount, WhCap *int32
	WhUpdated      *time.Time
	WhCurrent      *bool
	FailedNull     bool // last_audit_failed IS NULL: pgx scans NULL and an empty array alike (a nil slice), so the statement asks
}

const m1nSelect = `SELECT node_id, label, status, enabled, port25_open, created_at, registered_at, promoted, last_audit_at, last_audit_green, last_audit_failed,
	warmup_window_start, warmup_count, warmup_cap, warmup_updated_at, warmup_current, last_audit_failed IS NULL FROM platform.m1_nodes()`

// asApp runs the function as platform_app inside the transaction (SET LOCAL ROLE, proven to have switched) and returns every row, in the function's own order.
func (e *adminNodesEnv) asApp(tx pgx.Tx, where string) []adminNodeRow {
	e.t.Helper()
	e.exec(tx, "switch to platform_app", "SET LOCAL ROLE platform_app")
	defer e.exec(tx, "switch back", "RESET ROLE")
	var who string
	if err := tx.QueryRow(e.ctx, "SELECT current_user").Scan(&who); err != nil || who != "platform_app" {
		e.t.Fatalf("current_user = %q (err %v), want platform_app: the role switch did not happen, so the call below would prove nothing", who, err)
	}
	rows, err := tx.Query(e.ctx, m1nSelect+" "+where)
	if err != nil {
		e.t.Fatalf("platform.m1_nodes() as platform_app: %v", err)
	}
	defer rows.Close()
	var out []adminNodeRow
	for rows.Next() {
		var r adminNodeRow
		if err := rows.Scan(&r.ID, &r.Label, &r.Status, &r.Enabled, &r.Port25, &r.Created, &r.Registered, &r.Promoted, &r.AuditAt, &r.AuditGreen, &r.Failed,
			&r.WhStart, &r.WhCount, &r.WhCap, &r.WhUpdated, &r.WhCurrent, &r.FailedNull); err != nil {
			e.t.Fatalf("scan: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatalf("platform.m1_nodes() as platform_app: %v", err)
	}
	return out
}

// seed writes five nodes of module 1's real tables, as the superuser, in the transaction. Their base URLs and warnings carry strings that must never come back. The audits are inserted so that the NEWEST by audit
// time is the last inserted for some nodes and the FIRST for another (so the function cannot be picking "the last row written"), and every created_at is the same instant (one transaction), so only audited_at
// can order them.
func (e *adminNodesEnv) seed(tx pgx.Tx) {
	e.t.Helper()
	today := "(date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')"
	e.exec(tx, "seed the nodes", `INSERT INTO verify.nodes (id, label, base_url, enabled, status, port25_open, registered_at, promoted_by_audit_id) VALUES
		('p7n-e-oldwarmup',   'Echo',  'https://echo-user:echo-secret@p7n-e.example.test:9443/x?token=echo-token', true,  'active',       true,  now() - interval '48 hours', gen_random_uuid()),
		('p7n-c-provisioning', NULL,   'https://p7n-c.example.test:9443',                                          true,  'provisioning', NULL,  NULL,                        NULL),
		('p7n-a-active',      'Alpha', 'https://alpha-user:alpha-secret@p7n-a.example.test:9443/x?token=alpha-token', true, 'active',       true,  now() - interval '2 hours',  gen_random_uuid()),
		('p7n-d-recovering',  'Delta', 'https://p7n-d.example.test:9443',                                          false, 'recovering',   false, now() - interval '24 hours', NULL),
		('p7n-b-quarantined', 'Bravo', 'https://p7n-b.example.test:9443',                                          true,  'quarantined',  false, now() - interval '72 hours', NULL)`)
	e.exec(tx, "seed the audits", `INSERT INTO verify.node_audits (id, node_id, audited_at, audit_status, warnings, current_host_ip) VALUES
		(gen_random_uuid(), 'p7n-a-active',      now() - interval '3 hours',    'red',   '{"ptr": "PTR of mail.corp.example does not match"}', '198.51.100.7'),
		(gen_random_uuid(), 'p7n-a-active',      now() - interval '1 hour',     'green', '{}',                                                 '198.51.100.7'),
		(gen_random_uuid(), 'p7n-b-quarantined', now() - interval '5 hours',    'green', '{}',                                                 '198.51.100.8'),
		(gen_random_uuid(), 'p7n-b-quarantined', now() - interval '30 minutes', 'red',   '{"ptr": "p-text", "dns": "d-text", "weird_key": "w-text", "resolver": "r-text"}', '198.51.100.8'),
		(gen_random_uuid(), 'p7n-d-recovering',  now() - interval '10 minutes', 'green', '{}',                                                 NULL),
		(gen_random_uuid(), 'p7n-d-recovering',  now() - interval '48 hours',   'red',   '{"dns": "old"}',                                      NULL)`)
	e.exec(tx, "seed the warm-up windows", `INSERT INTO verify.node_warmup (node_id, window_start, count, cap) VALUES
		('p7n-d-recovering', `+today+` - interval '24 hours', 40, 40),
		('p7n-d-recovering', `+today+`,                        7, 20),
		('p7n-e-oldwarmup',  `+today+` - interval '24 hours',  5, 10)`)
}

// m1nP prints what a nullable column holds, or NULL.
func m1nP[T any](p *T) string {
	if p == nil {
		return "NULL"
	}
	return fmt.Sprint(*p)
}

func (r adminNodeRow) text() string {
	return fmt.Sprintf("%s|%s|%s|%v|%s|%v|%s|%v|%s|%s|%v(null %v)|%s|%s|%s|%s|%s", r.ID, m1nP(r.Label), r.Status, r.Enabled, m1nP(r.Port25), r.Created, m1nP(r.Registered), r.Promoted,
		m1nP(r.AuditAt), m1nP(r.AuditGreen), r.Failed, r.FailedNull, m1nP(r.WhStart), m1nP(r.WhCount), m1nP(r.WhCap), m1nP(r.WhUpdated), m1nP(r.WhCurrent))
}

// TestM1LiveNodes_TheViewShowsEachNodeWithItsLatestAuditAndNewestWindowAndNothingSecret: against module 1's real tables, as platform_app, five seeded nodes come back in node-id order, each with the status it was
// given, its flags, the LATEST audit by audit time (not the last row written; a green one after a red one, a red one after a green one, and a green one inserted before an older red), the failed checks as the closed
// words (an unknown key as "other", never its text), the NEWEST warm-up window with whether it is today's, and NULLs for what module 1 never recorded. No node's base URL, credential, token, host IP or audit text
// appears anywhere in the rows. The paired controls: the same strings ARE in the tables (the filter could have caught a leak), and a node with nothing recorded shows nothing.
func TestM1LiveNodes_TheViewShowsEachNodeWithItsLatestAuditAndNewestWindowAndNothingSecret(t *testing.T) {
	e := newAdminNodesEnv(t)
	tx := e.rw()
	e.seed(tx)

	// the control: the secrets really are in the tables, so a leak would be visible
	var urls, texts, ips int
	if err := tx.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM verify.nodes WHERE base_url LIKE '%alpha-secret%' OR base_url LIKE '%echo-token%'),
		(SELECT count(*) FROM verify.node_audits WHERE warnings::text LIKE '%mail.corp.example%' OR warnings::text LIKE '%w-text%'),
		(SELECT count(*) FROM verify.node_audits WHERE current_host_ip IS NOT NULL AND host(current_host_ip) LIKE '198.51.100.%')`).Scan(&urls, &texts, &ips); err != nil || urls != 2 || texts != 2 || ips < 4 {
		t.Fatalf("control: the seeded secrets are in the tables %d/%d/%d times (err %v), want 2/2/4+: the leak check below could not fail", urls, texts, ips, err)
	}

	all := e.asApp(tx, "")
	mine := map[string]adminNodeRow{}
	var order []string
	var ids []string
	for _, r := range all {
		ids = append(ids, r.ID)
		if strings.HasPrefix(r.ID, "p7n-") {
			mine[r.ID] = r
			order = append(order, r.ID)
		}
	}
	if !sort.StringsAreSorted(ids) {
		t.Fatalf("the nodes are not ordered by node id (bytewise): %v", ids)
	}
	if want := []string{"p7n-a-active", "p7n-b-quarantined", "p7n-c-provisioning", "p7n-d-recovering", "p7n-e-oldwarmup"}; strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("the seeded nodes came back as %v, want %v", order, want)
	}

	a := mine["p7n-a-active"]
	if a.Status != "active" || a.Label == nil || *a.Label != "Alpha" || !a.Enabled || a.Port25 == nil || !*a.Port25 || !a.Promoted || a.Registered == nil {
		t.Errorf("node a = %s", a.text())
	}
	if a.AuditAt == nil || a.AuditGreen == nil || !*a.AuditGreen || a.FailedNull || len(a.Failed) != 0 {
		t.Errorf("node a's latest audit must be the GREEN one (newest by audit time, though a red one was written first) with an empty, non-null failed list: %s", a.text())
	}
	if a.WhStart != nil || a.WhCount != nil || a.WhCap != nil || a.WhUpdated != nil || a.WhCurrent != nil {
		t.Errorf("node a has no warm-up window, the view must say NULL: %s", a.text())
	}

	b := mine["p7n-b-quarantined"]
	if b.Status != "quarantined" || !b.Enabled || b.Port25 == nil || *b.Port25 || b.Promoted {
		t.Errorf("node b = %s", b.text())
	}
	if b.AuditGreen == nil || *b.AuditGreen || strings.Join(b.Failed, ",") != "dns,other,ptr,resolver" {
		t.Errorf("node b's latest audit must be the RED one with the closed words [dns other ptr resolver] (weird_key as other): %s", b.text())
	}

	c := mine["p7n-c-provisioning"]
	if c.Status != "provisioning" || c.Label != nil || c.Port25 != nil || c.Registered != nil || c.Promoted || c.AuditAt != nil || c.AuditGreen != nil || !c.FailedNull || c.WhStart != nil {
		t.Errorf("node c has nothing recorded, the view must say NULL for all of it: %s", c.text())
	}

	d := mine["p7n-d-recovering"]
	if d.Status != "recovering" || d.Enabled || d.AuditGreen == nil || !*d.AuditGreen || d.FailedNull || len(d.Failed) != 0 {
		t.Errorf("node d's latest audit must be the green one written FIRST (newer by audit time than the red one written after it): %s", d.text())
	}
	if d.WhCount == nil || *d.WhCount != 7 || d.WhCap == nil || *d.WhCap != 20 || d.WhCurrent == nil || !*d.WhCurrent {
		t.Errorf("node d's newest window is today's (7 of 20): %s", d.text())
	}

	ee := mine["p7n-e-oldwarmup"]
	if ee.WhCount == nil || *ee.WhCount != 5 || ee.WhCap == nil || *ee.WhCap != 10 || ee.WhCurrent == nil || *ee.WhCurrent {
		t.Errorf("node e has only yesterday's window (5 of 10), which is not current: %s", ee.text())
	}

	var blob []string
	for _, r := range mine {
		blob = append(blob, r.text())
	}
	joined := strings.Join(blob, "\n")
	for _, secret := range []string{"alpha-secret", "alpha-user", "alpha-token", "echo-secret", "echo-user", "echo-token", "example.test", "https://", "198.51.100", "corp.example", "w-text", "weird_key", "p-text", "d-text", "r-text"} {
		if strings.Contains(joined, secret) {
			t.Errorf("the rows contain %q: a base URL, a credential, a host IP or an audit's text leaked", secret)
		}
	}
}

// TestM1LiveNodes_AnEmptyTableGivesAnEmptyResultAndTheAnswerStopsAt500: with module 1's node table emptied (inside the rolled-back transaction) the function returns no rows; one node returns one row; 501 nodes return
// exactly 500, the first 500 by node id, so the one with the greatest id is the one left out. The paired controls are the counts on both sides of each step (0, 1, 500), which show the instrument moving.
func TestM1LiveNodes_AnEmptyTableGivesAnEmptyResultAndTheAnswerStopsAt500(t *testing.T) {
	e := newAdminNodesEnv(t)
	tx := e.rw()
	e.exec(tx, "empty module 1's node tables", "DELETE FROM verify.node_warmup", "DELETE FROM verify.node_audits", "DELETE FROM verify.nodes")
	if rows := e.asApp(tx, ""); len(rows) != 0 {
		t.Fatalf("with no node in module 1 the function returned %d row(s), want 0", len(rows))
	}
	e.exec(tx, "one node", "INSERT INTO verify.nodes (id, base_url, status) VALUES ('p7c-only', 'https://p7c-only.example.test', 'active')")
	if rows := e.asApp(tx, ""); len(rows) != 1 || rows[0].ID != "p7c-only" || rows[0].AuditAt != nil || rows[0].WhStart != nil {
		t.Fatalf("with one node and no audit or window: %d row(s) %v, want that node alone, with NULLs", len(rows), rows)
	}
	e.exec(tx, "501 nodes", "DELETE FROM verify.nodes",
		"INSERT INTO verify.nodes (id, base_url, status) SELECT 'p7c-' || lpad(i::text, 4, '0'), 'https://p7c-' || i || '.example.test', 'active' FROM generate_series(0, 500) AS i")
	rows := e.asApp(tx, "")
	if len(rows) != 500 {
		t.Fatalf("with 501 nodes the function returned %d rows, want exactly 500", len(rows))
	}
	if rows[0].ID != "p7c-0000" || rows[499].ID != "p7c-0499" {
		t.Fatalf("the 500 rows run from %s to %s, want p7c-0000 to p7c-0499 (the first 500 by node id)", rows[0].ID, rows[499].ID)
	}
	e.exec(tx, "500 nodes", "DELETE FROM verify.nodes WHERE id = 'p7c-0500'")
	if rows := e.asApp(tx, ""); len(rows) != 500 {
		t.Fatalf("control: with exactly 500 nodes the function returned %d rows, want 500", len(rows))
	}
}

// TestM1LiveNodes_CallingTheFunctionWritesNothing: a read-write transaction that does nothing but switch to platform_app and call the function (seeded rows included) has been assigned no transaction id, which a
// transaction that wrote anything would have; the seeded rows read back unchanged after the call. The paired control: a write of the test's own in a transaction of the same kind DOES assign one, so the
// instrument can see a write.
func TestM1LiveNodes_CallingTheFunctionWritesNothing(t *testing.T) {
	e := newAdminNodesEnv(t)
	digest := func(tx pgx.Tx) string {
		var d string
		if err := tx.QueryRow(e.ctx, `SELECT md5((SELECT COALESCE(string_agg(n::text, '|' ORDER BY n.id), '') FROM verify.nodes n)
			|| (SELECT COALESCE(string_agg(a::text, '|' ORDER BY a.id), '') FROM verify.node_audits a)
			|| (SELECT COALESCE(string_agg(w::text, '|' ORDER BY w.node_id, w.window_start), '') FROM verify.node_warmup w))`).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	assigned := func(tx pgx.Tx) bool {
		var none bool
		if err := tx.QueryRow(e.ctx, "SELECT pg_current_xact_id_if_assigned() IS NULL").Scan(&none); err != nil {
			t.Fatalf("pg_current_xact_id_if_assigned: %v", err)
		}
		return !none
	}

	tx := e.rw()
	if assigned(tx) {
		t.Fatal("a fresh transaction already has a transaction id: the instrument cannot tell")
	}
	for i := 0; i < 3; i++ {
		e.asApp(tx, "")
	}
	if assigned(tx) {
		t.Fatal("calling platform.m1_nodes() as platform_app assigned a transaction id: the function wrote something")
	}

	// the same on seeded rows: the data is the same before and after the calls
	tx2 := e.rw()
	e.seed(tx2)
	before := digest(tx2)
	if n := len(e.asApp(tx2, "WHERE node_id LIKE 'p7n-%'")); n != 5 {
		t.Fatalf("the seeded nodes read back as %d, want 5", n)
	}
	if after := digest(tx2); after != before {
		t.Fatalf("module 1's node tables changed by the call: digest %s -> %s", before, after)
	}

	// tx2 holds its five nodes UNCOMMITTED: the digest control below seeds the same ids again, and its INSERT would wait for tx2 for ever (the first full run on this head waited 180 s): end tx2 first
	if err := tx2.Rollback(e.ctx); err != nil {
		t.Fatalf("rolling back the transaction that read the seeded nodes: %v", err)
	}

	// the control: a write is seen
	tx3 := e.rw()
	e.exec(tx3, "a write of the test's own", "CREATE TEMP TABLE m1n_write (x int)", "INSERT INTO m1n_write VALUES (1)")
	if !assigned(tx3) {
		t.Fatal("control: a transaction that wrote a row was not assigned a transaction id: the instrument cannot see a write")
	}
	// and the digest moves when a row does
	tx4 := e.rw()
	d0 := digest(tx4)
	e.seed(tx4)
	if digest(tx4) == d0 {
		t.Fatal("control: the digest did not change when five nodes were added: it cannot see a change")
	}
}
