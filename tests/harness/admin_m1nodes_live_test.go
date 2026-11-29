//go:build harness

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/modops"
)

// Phase 7 C8 (module 1 part), the two proofs that need a COMMITTED row and a real login: the store reads module 1's real nodes through the install function as a platform_app login, and platform_app
// cannot read or write module 1's node tables itself (the function is what gives it the power). Like every TestM1LiveNodes_* test they run in the full harness (module 1 migrated, step 3b run) and FAIL, never
// skip, without it.
//
// THE SEED THE BROWSER SUITE USES. m1nSeedNode and m1nSeedQuarantined below are the exact statement blocks an end-to-end run needs, as the superuser, to show an active node (a green audit, today's warm-up window) and a quarantined
// one (a red audit that names the failed check) in the console. These tests run it, so that it is proven to be valid against module 1's real schema, and remove what they made (nodes, audits and windows; the
// logins and the administrator row are left, like every live user of this package: the database is the run's own).

// m1nStmt is one statement of a seed block: $1 is the node id and, when url is set, $2 is the node's base URL (a statement with a parameter it does not use is refused by the server, and a prepared statement is one
// command, so a block is a list).
type m1nStmt struct {
	sql string
	url bool
}

var m1nSeedNode = []m1nStmt{
	{`INSERT INTO verify.nodes (id, label, base_url, enabled, status, port25_open, registered_at)
	  VALUES ($1, 'E2E node', $2, true, 'active', true, now())`, true},
	{`INSERT INTO verify.node_audits (id, node_id, audited_at, audit_status, warnings)
	  VALUES (gen_random_uuid(), $1, now(), 'green', '{}'::jsonb)`, false},
	{`INSERT INTO verify.node_warmup (node_id, window_start, count, cap)
	  VALUES ($1, date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', 3, 10)`, false},
}

var m1nSeedQuarantined = []m1nStmt{
	{`INSERT INTO verify.nodes (id, label, base_url, enabled, status, port25_open, registered_at)
	  VALUES ($1, 'E2E quarantined node', $2, true, 'quarantined', false, now())`, true},
	{`INSERT INTO verify.node_audits (id, node_id, audited_at, audit_status, warnings)
	  VALUES (gen_random_uuid(), $1, now(), 'red', '{"ptr": "PTR record does not match"}'::jsonb)`, false},
}

type m1lEnv struct {
	*adminNodesEnv
	su    *pgx.Conn
	pool  *pgxpool.Pool
	store *admin.Store
	nodes []string
}

func newM1lEnv(t *testing.T) *m1lEnv {
	t.Helper()
	e := &m1lEnv{adminNodesEnv: newAdminNodesEnv(t)}
	adminCS := requireEnv(t, envAdminURL)
	e.su = dial(t, adminCS, nil) // WRITABLE superuser: seeds and removes the committed rows
	e.pool = mnyPool(t, adminCS) // real platform_app logins, proven not to be a superuser
	e.store = admin.New(e.pool)
	t.Cleanup(e.cleanup)
	return e
}

// cleanup removes every node, audit and window the test made. It runs before the connections close (t.Cleanup is last in, first out).
func (e *m1lEnv) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, table := range []string{"verify.node_warmup", "verify.node_audits"} {
		if _, err := e.su.Exec(ctx, "DELETE FROM "+table+" WHERE node_id = ANY($1::text[])", e.nodes); err != nil {
			e.t.Errorf("cleanup: could not remove the test's rows of %s: %v", table, err)
		}
	}
	if _, err := e.su.Exec(ctx, "DELETE FROM verify.nodes WHERE id = ANY($1::text[])", e.nodes); err != nil {
		e.t.Errorf("cleanup: could not remove the test's nodes: %v", err)
	}
}

func (e *m1lEnv) seedNode(block []m1nStmt, id string) {
	e.t.Helper()
	e.nodes = append(e.nodes, id)
	url := "https://user:" + "hunter2" + "@" + id + ".example.test:8443/x?token=abc"
	for _, st := range block {
		args := []any{id}
		if st.url {
			args = append(args, url)
		}
		if _, err := e.su.Exec(e.ctx, st.sql, args...); err != nil {
			e.t.Fatalf("the seed block for %s: %v (sql: %s)", id, err, mnyOneLine(st.sql))
		}
	}
}

// newUser is a real login and an active platform user that is no administrator.
func (e *m1lEnv) newUser() string {
	e.t.Helper()
	var id string
	if err := e.su.QueryRow(e.ctx, "SELECT gen_random_uuid()::text").Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	email := "m1l-" + id + "@example.test"
	tenSeedLogin(e.t, e.su, id, email)
	tenSeedUser(e.t, e.su, id, email, true)
	return id
}

func (e *m1lEnv) newAdmin() string {
	e.t.Helper()
	id := e.newUser()
	if _, err := e.su.Exec(e.ctx, "INSERT INTO platform.admins (id, display_name) VALUES ($1, 'M1 live admin')", id); err != nil {
		e.t.Fatalf("seed the administrator: %v", err)
	}
	if _, err := e.su.Exec(e.ctx, adminSessionSQL(id)); err != nil {
		e.t.Fatalf("seed the administrator's session: %v", err)
	}
	return id
}

// TestM1LiveNodes_TheStoreReadsModuleOnesRealNodesAsAPlatformAppLoginAfterTheAdminCheck: with two committed nodes in module 1's real tables (the block the browser suite uses), the store, over real platform_app
// logins, returns both with their status, their latest audit and (for the active one) today's window; the answer carries no address, credential or token (the seeded base URLs hold all three), a plain user gets
// ErrNotAdmin, and an administrator disabled afterwards gets it too. The paired controls: the nodes are in the superuser's own view of the tables before the call, the quarantined one comes back quarantined and
// red and the active one active and green (the rows are distinguishable), and the active administrator succeeds before it is disabled.
func TestM1LiveNodes_TheStoreReadsModuleOnesRealNodesAsAPlatformAppLoginAfterTheAdminCheck(t *testing.T) {
	e := newM1lEnv(t)
	suffix := randomHex(t, 4)
	idA, idB := "p7live-active-"+suffix, "p7live-quarantined-"+suffix
	e.seedNode(m1nSeedNode, idA)
	e.seedNode(m1nSeedQuarantined, idB)
	var urls int
	if err := e.su.QueryRow(e.ctx, "SELECT count(*) FROM verify.nodes WHERE id = ANY($1::text[]) AND base_url LIKE '%hunter2%'", e.nodes).Scan(&urls); err != nil || urls != 2 {
		t.Fatalf("control: the seeded base URLs with a credential are in the table %d times (err %v), want 2: the leak check below could not fail", urls, err)
	}

	adm := e.newAdmin()
	nodes, err := e.store.M1Nodes(e.ctx, adm)
	if err != nil {
		t.Fatalf("M1Nodes as an active administrator: %v", err)
	}
	by := map[string]admin.M1Node{}
	for _, n := range nodes {
		by[n.ID] = n
	}
	a, okA := by[idA]
	b, okB := by[idB]
	if !okA || !okB {
		t.Fatalf("the committed nodes are not in the answer (active %v, quarantined %v) among %d nodes", okA, okB, len(nodes))
	}
	if a.Status != "active" || a.Label == nil || *a.Label != "E2E node" || !a.Enabled || a.Port25Open == nil || !*a.Port25Open || a.RegisteredAt == nil {
		t.Errorf("the active node = %+v", a)
	}
	if au := a.LastAudit; au == nil || !au.OK || len(au.FailedChecks) != 0 {
		t.Errorf("the active node's audit = %+v, want green", au)
	}
	if w := a.Warmup; w == nil || w.Used != 3 || w.Cap != 10 || !w.Current {
		t.Errorf("the active node's window = %+v, want 3 of 10, today's", w)
	}
	if b.Status != "quarantined" || b.Warmup != nil {
		t.Errorf("the quarantined node = %+v", b)
	}
	if au := b.LastAudit; au == nil || au.OK || strings.Join(au.FailedChecks, ",") != "ptr" {
		t.Errorf("the quarantined node's audit = %+v, want red with [ptr]", au)
	}
	raw, _ := json.Marshal(nodes)
	for _, secret := range []string{"hunter2", "token=abc", "example.test", "https://", "PTR record does not match", "base_url"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the serialised answer contains %q: an address, a credential, a token or an audit's text leaked", secret)
		}
	}
	if len(modops.M1Note) == 0 || !strings.Contains(modops.M1Note, "database view") || strings.Contains(modops.M1Note, "no operator API") {
		t.Errorf("the module 1 note is %q", modops.M1Note)
	}

	second := e.newAdmin() // an administrator that is disabled afterwards: the same store call must then refuse it
	if _, err := e.store.M1Nodes(e.ctx, second); err != nil {
		t.Fatalf("control: the second administrator before it is disabled: %v", err)
	}
	if _, err := e.su.Exec(e.ctx, "UPDATE platform.admins SET disabled_at = now() WHERE id = $1", second); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.M1Nodes(e.ctx, second); !errors.Is(err, admin.ErrNotAdmin) {
		t.Errorf("a disabled administrator: %v, want ErrNotAdmin", err)
	}
	plain := e.newUser() // a real, active platform user that is no administrator
	if _, err := e.store.M1Nodes(e.ctx, plain); !errors.Is(err, admin.ErrNotAdmin) {
		t.Errorf("a plain user: %v, want ErrNotAdmin", err)
	}
	var nobody string
	if err := e.su.QueryRow(e.ctx, "SELECT gen_random_uuid()::text").Scan(&nobody); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.M1Nodes(e.ctx, nobody); !errors.Is(err, admin.ErrNotAdmin) {
		t.Errorf("an id that is no administrator: %v, want ErrNotAdmin", err)
	}
}

// TestM1LiveNodes_PlatformAppCannotReadOrWriteModuleOnesNodeTablesItselfAndTheFunctionIsWhatGivesThePower: as a real platform_app login every read and write of module 1's node tables, and a switch to module 1's
// roles, is refused by privilege (42501), while the function answers, and answers as many rows as the superuser counts (at most 500). The paired control: the same statements are valid for the superuser (run
// in a rolled-back transaction), so the refusals are the privileges' and not a typo's.
func TestM1LiveNodes_PlatformAppCannotReadOrWriteModuleOnesNodeTablesItselfAndTheFunctionIsWhatGivesThePower(t *testing.T) {
	e := newM1lEnv(t)
	id := "p7live-priv-" + randomHex(t, 4)
	e.seedNode(m1nSeedNode, id)
	stmts := []struct{ what, sql string }{
		{"SELECT nodes", "SELECT count(*) FROM verify.nodes"},
		{"SELECT base_url", "SELECT base_url FROM verify.nodes"},
		{"SELECT node_audits", "SELECT count(*) FROM verify.node_audits"},
		{"SELECT node_warmup", "SELECT count(*) FROM verify.node_warmup"},
		{"UPDATE nodes", "UPDATE verify.nodes SET status = 'active' WHERE id = '" + id + "'"},
		{"DELETE nodes", "DELETE FROM verify.nodes WHERE id = '" + id + "'"},
		{"INSERT node_audits", "INSERT INTO verify.node_audits (id, node_id, audited_at, audit_status, warnings) VALUES (gen_random_uuid(), '" + id + "', now(), 'green', '{}')"},
		{"UPDATE node_warmup", "UPDATE verify.node_warmup SET count = 0 WHERE node_id = '" + id + "'"},
		{"TRUNCATE node_warmup", "TRUNCATE verify.node_warmup"},
		{"SET ROLE verify_admin", "SET ROLE verify_admin"},
		{"SET ROLE verify_owner", "SET ROLE verify_owner"},
	}
	// the control: every statement is valid, a superuser's run of it works (rolled back)
	tx := shapeRWTx(t, liveAdmin(t))
	for _, s := range stmts {
		if s.what == "TRUNCATE node_warmup" {
			continue // valid for a superuser, but not worth an exclusive lock on a table of the running module, even for a rolled-back transaction; the refusal below is by privilege
		}
		if _, err := tx.Exec(e.ctx, s.sql); err != nil {
			t.Fatalf("control: %s as the superuser: %v; the statement is not valid, so the refusal below proves nothing", s.what, err)
		}
	}
	_ = tx.Rollback(e.ctx)

	for _, s := range stmts {
		_, err := e.pool.Exec(e.ctx, s.sql)
		if sqlState(err) != "42501" {
			t.Errorf("platform_app: %s = %v (SQLSTATE %q); want a refusal by privilege (42501)", s.what, err, sqlState(err))
		}
	}
	var viaFunction, direct int64
	if err := e.pool.QueryRow(e.ctx, "SELECT count(*) FROM platform.m1_nodes()").Scan(&viaFunction); err != nil {
		t.Fatalf("control: the function as platform_app: %v", err)
	}
	if err := e.su.QueryRow(e.ctx, "SELECT LEAST(count(*), 500) FROM verify.nodes").Scan(&direct); err != nil {
		t.Fatal(err)
	}
	if viaFunction != direct || viaFunction < 1 {
		t.Fatalf("the function answers %d rows, the superuser counts %d (capped at 500) and the test's own node is among them: the function is not showing module 1's node table", viaFunction, direct)
	}
}
