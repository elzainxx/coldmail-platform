//go:build harness && m1node

package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/adminapi"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/modops"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// THE CONSOLE'S MODULE 1 OPERATOR ROUTES AGAINST THE REAL NODE STACK (Phase 8, chunk A5; stage M1N-4, tests TestM1Node_Operator*). Module 1 is the REAL control plane `m1n` built from the pinned commit, started with
// TM_OPERATOR_KEY_HASHES = the SHA-256 of a per-run operator key (run.sh mints it, mode 600, masked) and wired to the REAL verifier node and the fixtures; the platform side is the real admin API over the real admin
// store (a platform_app login on the live database) and the real module 1 operator client, holding that key (PLATFORM_M1_OPERATOR_KEY = HARNESS_M1_OPERATOR_KEY). Each test makes the console do something and
// proves it from module 1's own side, never from the console's answer alone:
//
//   - what module 1 DID: a verification the router would have sent to the node is, after a drain, a quarantine, a cap or a stale audit, NOT sent (no node in the verdict, no RCPT in the SMTP fixture's session
//     log, `smtp_skipped_reason` says why), and is sent again after the move is undone: every proof has its control, the same verification made before, which the node served;
//   - what module 1 RECORDED: its own audit row (verify.operator_audit, read as the superuser) carries the administrator's id and name, the reason, the Idempotency-Key the platform derived from its request row
//     (which the platform's outcome row records too) and the first 8 characters of the hash of the key the platform holds; its id is the `operation_id` of the platform's outcome row;
//   - what the platform RECORDED: the request row and the outcome row in platform.admin_audit, the first before the module was asked;
//   - the CONTROLS without the key: module 1 refuses a request with no key, a wrong key and a caller's key (and refuses the operator key on a caller route), a platform that holds no key answers 503
//     module_unconfigured, and in every case nothing changed and nothing was written.
//
// NOT proved here (the report says so): a re-audit that SUCCEEDS (this stack's control plane runs its health watcher for one pass at start and has no loop, so module 1 answers 503 to a re-audit: the test
// proves that answer, and the other branch if a loop is ever configured), a second node, a node quarantined by module 1's own health checks, and the browser (the console's own suite).

const m1oEnvVar = "HARNESS_M1_OPERATOR_KEY"

type m1oEnv struct {
	*m1nEnv
	su      *pgx.Conn
	pool    *pgxpool.Pool
	store   *admin.Store
	mods    *modops.Admin
	adminID string
	name    string
	opKey   string
	mint    *authtest.Minter
	srv     *httptest.Server // the console of a platform that holds the key
	bare    *httptest.Server // the console of a platform that holds none
	seen    bytes.Buffer     // every answer of the console, for the scan for secrets
}

func newM1oEnv(t *testing.T) *m1oEnv {
	t.Helper()
	env := newM1nEnv(t)
	adminURL := requireEnv(t, envAdminURL)
	e := &m1oEnv{m1nEnv: env, opKey: strings.TrimSpace(requireEnv(t, m1oEnvVar)), name: "M1 Operator Admin"}
	e.su = dial(t, adminURL, nil)
	e.pool = mnyPool(t, adminURL)
	e.store = admin.New(e.pool)
	if err := e.su.QueryRow(e.ctx, "SELECT gen_random_uuid()::text").Scan(&e.adminID); err != nil {
		t.Fatal(err)
	}
	email := "m1op-" + e.adminID + "@example.test"
	tenSeedLogin(t, e.su, e.adminID, email)
	tenSeedUser(t, e.su, e.adminID, email, true)
	if _, err := e.su.Exec(e.ctx, "INSERT INTO platform.admins (id, display_name) VALUES ($1, $2)", e.adminID, e.name); err != nil {
		t.Fatalf("seed the administrator: %v", err)
	}
	if _, err := e.su.Exec(e.ctx, adminSessionSQL(e.adminID)); err != nil {
		t.Fatalf("seed the administrator's session: %v", err)
	}
	opts := modclient.Options{Timeout: 30 * time.Second, Retries: 2, Backoff: 200 * time.Millisecond}
	var err error
	if e.mods, err = modops.New(modops.Settings{M1URL: env.base, M1OperatorKey: config.Secret(e.opKey), Options: opts, SummaryTTL: -1, Logger: slog.New(slog.NewTextHandler(m1oLog{t}, &slog.HandlerOptions{Level: slog.LevelDebug}))}); err != nil {
		t.Fatalf("modops.New: %v", err) // never carries the URL or the key
	}
	t.Cleanup(e.mods.Close)
	bare, err := modops.New(modops.Settings{M1URL: env.base, Options: opts, SummaryTTL: -1})
	if err != nil {
		t.Fatalf("modops.New (no key): %v", err)
	}
	t.Cleanup(bare.Close)
	e.mint = authtest.NewHS256(t)
	res, err := tenant.NewResolver(e.pool, "")
	if err != nil {
		t.Fatalf("tenant.NewResolver: %v", err)
	}
	serve := func(m *modops.Admin) *httptest.Server {
		a, err := adminapi.New(adminapi.Deps{Verifier: e.mint.Verifier(t), Resolver: res, Admins: e.store, Store: e.store, Modules: m})
		if err != nil {
			t.Fatalf("adminapi.New: %v", err)
		}
		s := httptest.NewServer(httpapi.NewHandler(httpapi.Deps{Pinger: e.pool, ReadyTimeout: 5 * time.Second, Mount: a.Mount}))
		t.Cleanup(s.Close)
		return s
	}
	e.srv, e.bare = serve(e.mods), serve(bare)
	e.restoreAtEnd()
	return e
}

// restoreAtEnd puts module 1 back as the other tests of the stack expect it, whatever happens in the test: undrained, not held, no cap of its own, the dials the tests touch with no override.
func (e *m1oEnv) restoreAtEnd() {
	e.t.Cleanup(func() {
		ops, err := e.mods.M1()
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		who := modops.M1Actor{Name: e.name, ID: e.adminID}
		key := func(what string) string { return fmt.Sprintf("plat-restore-%s-%d", what, time.Now().UnixNano()) }
		_, _ = ops.NodeAction(ctx, e.nodeID, "undrain", who, "the harness puts the node back", key("undrain"))
		_, _ = ops.NodeAction(ctx, e.nodeID, "unquarantine", who, "the harness puts the node back", key("unquarantine"))
		_, _ = ops.SetWarmupCap(ctx, e.nodeID, nil, who, "the harness puts the node back", key("cap"))
		for _, k := range []string{"audit_max_age_seconds", "queue_drain_batch_size", "canary_warmup_cap"} {
			_, _ = ops.ClearConfig(ctx, k, who, "the harness puts the dial back", key(k))
		}
	})
}

// ---- the console and module 1, called ------------------------------------------------------------------------------------------------------------------------------------------

func (e *m1oEnv) token() string {
	return e.mint.Mint(e.mint.Good(e.adminID).With("aal", "aal2", "session_id", adminTestSession))
}

func (e *m1oEnv) doConsole(srv *httptest.Server, method, path string, body any) (int, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(e.ctx, method, srv.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+e.token())
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 90 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, strings.SplitN(path, "?", 2)[0], err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	e.seen.Write(raw)
	return resp.StatusCode, raw
}

// console calls the console of the platform that holds the key; out, when given, receives the JSON of a 200.
func (e *m1oEnv) console(method, path string, body any, out any) (int, []byte) {
	e.t.Helper()
	st, raw := e.doConsole(e.srv, method, path, body)
	if out != nil && st == 200 {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: not the documented JSON: %v", method, strings.SplitN(path, "?", 2)[0], err)
		}
	}
	return st, raw
}

// direct calls module 1's operator API itself, with the bearer given (the controls and the read back).
func (e *m1oEnv) direct(method, path, bearer string, body any) (int, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(e.ctx, method, e.base+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.hc.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, strings.SplitN(path, "?", 2)[0], err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, raw
}

type m1oMove struct {
	Node      modops.M1Node      `json:"node"`
	Operation modops.M1Operation `json:"operation"`
}

func (e *m1oEnv) nodePath() string { return "/v1/admin/modules/m1/nodes/" + e.nodeID }

// move makes one move of the node through the console and requires it to succeed.
func (e *m1oEnv) move(verb, reason string) m1oMove {
	e.t.Helper()
	var m m1oMove
	if st, raw := e.console(http.MethodPost, e.nodePath()+"/"+verb, map[string]string{"reason": reason}, &m); st != 200 {
		e.t.Fatalf("%s: HTTP %d: %s", verb, st, raw)
	}
	if m.Operation.Action != "node."+verb || m.Operation.Outcome != "applied" || m.Operation.ID == nil || m.Node.ID != e.nodeID {
		e.t.Fatalf("%s: the operation is %+v for the node %q", verb, m.Operation, m.Node.ID)
	}
	return m
}

// refused makes a move through the console and requires module 1 to have refused it with the status and the platform's code.
func (e *m1oEnv) refused(verb, reason string, status int, code string) map[string]any {
	e.t.Helper()
	st, raw := e.console(http.MethodPost, e.nodePath()+"/"+verb, map[string]string{"reason": reason}, nil)
	var env struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &env)
	if st != status || env.Error.Code != code {
		e.t.Fatalf("%s: HTTP %d %s, want %d %s", verb, st, raw, status, code)
	}
	return env.Error.Details
}

func (e *m1oEnv) node() modops.M1Node {
	e.t.Helper()
	var out struct {
		Node modops.M1Node `json:"node"`
	}
	if st, raw := e.console(http.MethodGet, e.nodePath(), nil, &out); st != 200 {
		e.t.Fatalf("GET the node: HTTP %d: %s", st, raw)
	}
	return out.Node
}

// ---- what module 1 did: a verification, routed or not -----------------------------------------------------------------------------------------------------------------------------

type m1oProbe struct {
	addr    string
	verdict m1nSyncVerdict
	rcpts   int // the RCPT commands the SMTP fixture saw for this address
}

// probe makes ONE synchronous verification of an address nobody used, and reads what the SMTP fixture saw of it.
func (e *m1oEnv) probe(label string) m1oProbe {
	e.t.Helper()
	addr := fmt.Sprintf("op-%s-%s@valid.fixture.test", label, randomHex(e.t, 5))
	since := e.fx.seq()
	v := e.syncVerify(addr)
	n := 0
	for _, s := range e.fx.sessions(since, "valid.fixture.test") {
		if strings.EqualFold(s.Rcpt, addr) {
			n++
		}
	}
	return m1oProbe{addr: addr, verdict: v, rcpts: n}
}

// served: the node's own verdict (its id in the answer) AND the RCPT in the fixture's log, which only the node can have made.
func (e *m1oEnv) wantServed(p m1oProbe, what string) {
	e.t.Helper()
	id := ""
	if p.verdict.Meta.NodeID != nil {
		id = *p.verdict.Meta.NodeID
	}
	if id != e.nodeID || p.rcpts < 1 {
		e.t.Fatalf("%s: the verification was NOT served by the node: node in the verdict %q, %d RCPT in the fixture's log, status %q, signals %v; want %q and at least one RCPT", what, id, p.rcpts, p.verdict.Status, p.verdict.Signals, e.nodeID)
	}
}

// notServed: no node in the verdict, no RCPT, and module 1 says why in its own vocabulary.
func (e *m1oEnv) wantNotServed(p m1oProbe, what, reason string) {
	e.t.Helper()
	if p.verdict.Meta.NodeID != nil || p.rcpts != 0 || fmt.Sprint(p.verdict.Signals["smtp_skipped_reason"]) != reason {
		e.t.Fatalf("%s: the verification was routed or not explained: node in the verdict %v, %d RCPT in the fixture's log, smtp_skipped_reason %v; want no node, no RCPT and %q", what, p.verdict.Meta.NodeID, p.rcpts, p.verdict.Signals["smtp_skipped_reason"], reason)
	}
}

// ---- what module 1 and the platform recorded --------------------------------------------------------------------------------------------------------------------------------------------

type m1oPlatformRow struct {
	ID                                        int64
	Outcome, OperationID, Key, Intent, Reason string
	ModuleReason                              string
}

// platformRows are the newest n rows of the administrator's audit for an action and a target, oldest first.
func (e *m1oEnv) platformRows(action, target string, n int) []m1oPlatformRow {
	e.t.Helper()
	rows, err := e.su.Query(e.ctx, `SELECT id, COALESCE(details->>'outcome', ''), COALESCE(details->>'operation_id', ''), COALESCE(details->>'idempotency_key', ''), COALESCE(details->>'intent', ''), reason, COALESCE(details->>'module_reason', '')
		FROM platform.admin_audit WHERE admin_id = $1 AND action = $2 AND target_id = $3 ORDER BY id DESC LIMIT $4`, e.adminID, action, "m1/"+target, n)
	if err != nil {
		e.t.Fatalf("reading the platform's audit: %v", err)
	}
	defer rows.Close()
	var out []m1oPlatformRow
	for rows.Next() {
		var r m1oPlatformRow
		if err := rows.Scan(&r.ID, &r.Outcome, &r.OperationID, &r.Key, &r.Intent, &r.Reason, &r.ModuleReason); err != nil {
			e.t.Fatal(err)
		}
		out = append([]m1oPlatformRow{r}, out...)
	}
	return out
}

func (e *m1oEnv) platformCount(action, target string) int {
	e.t.Helper()
	var n int
	if err := e.su.QueryRow(e.ctx, `SELECT count(*) FROM platform.admin_audit WHERE admin_id = $1 AND action = $2 AND target_id = $3`, e.adminID, action, "m1/"+target).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *m1oEnv) moduleAuditCount() int {
	e.t.Helper()
	var n int
	if err := e.su.QueryRow(e.ctx, `SELECT count(*) FROM verify.operator_audit`).Scan(&n); err != nil {
		e.t.Fatalf("reading module 1's operator audit: %v", err)
	}
	return n
}

// wantJoined proves, for ONE applied operation, that the two records are one: the platform wrote a request row and then an outcome row `done` whose operation_id is the id of module 1's own audit row, that row
// names the administrator, the reason and the target, carries the Idempotency-Key the platform's rows record (plat-<id of the request row>-<its nonce>), and the first 8 characters of the hash of the key the
// platform holds; and module 1's audit, read through the console, lists it.
func (e *m1oEnv) wantJoined(platformAction, moduleAction, target, reason string, op modops.M1Operation) {
	e.t.Helper()
	rows := e.platformRows(platformAction, target, 2)
	if len(rows) != 2 || rows[0].Outcome != "requested" || rows[1].Outcome != "done" {
		e.t.Fatalf("%s on %s: the platform's rows are %+v, want the request row and then the outcome row `done`", platformAction, target, rows)
	}
	req, done := rows[0], rows[1]
	if op.ID == nil || done.OperationID != *op.ID || req.Reason != reason || done.Reason != reason {
		e.t.Fatalf("%s on %s: the outcome row names the operation %q and the reason %q; module 1's answer says %v", platformAction, target, done.OperationID, done.Reason, op.ID)
	}
	if want := fmt.Sprintf("plat-%d-%s", req.ID, req.Intent); req.Intent == "" || done.Key != want {
		e.t.Fatalf("%s on %s: the outcome row records the key %q, want %q (the request row's id and nonce)", platformAction, target, done.Key, want)
	}
	var action, tgt, by, byID, rsn, idem, keyID string
	if err := e.su.QueryRow(e.ctx, `SELECT action, target, requested_by, requested_by_id::text, reason, COALESCE(idempotency_key, ''), operator_key_id FROM verify.operator_audit WHERE id = $1::uuid`, *op.ID).
		Scan(&action, &tgt, &by, &byID, &rsn, &idem, &keyID); err != nil {
		e.t.Fatalf("%s on %s: module 1 has no audit row %s: %v", platformAction, target, *op.ID, err)
	}
	sum := sha256.Sum256([]byte(e.opKey))
	if action != moduleAction || tgt != target || by != e.name || byID != e.adminID || rsn != reason || idem != done.Key || keyID != hex.EncodeToString(sum[:])[:8] {
		e.t.Fatalf("%s on %s: module 1's audit row is action %q target %q by %q (%q) reason %q key %q key id %q; want %q %q %q (%q) %q %q and the first 8 characters of the hash of the platform's key",
			platformAction, target, action, tgt, by, byID, rsn, idem, keyID, moduleAction, target, e.name, e.adminID, reason, done.Key)
	}
	var page modops.M1AuditPage
	if st, raw := e.console(http.MethodGet, "/v1/admin/modules/m1/audit?target="+target+"&limit=50", nil, &page); st != 200 {
		e.t.Fatalf("GET the audit: HTTP %d: %s", st, raw)
	}
	found := false
	for _, a := range page.Items {
		found = found || a.ID == *op.ID
	}
	if !found {
		e.t.Fatalf("%s on %s: module 1's audit, read through the console, does not list the operation %s", platformAction, target, *op.ID)
	}
}

// wantUnchangedRow proves a refused repeat left the platform's outcome row `unchanged` and module 1's audit with no new row.
func (e *m1oEnv) wantUnchangedRow(platformAction, target string, moduleRowsBefore int) {
	e.t.Helper()
	rows := e.platformRows(platformAction, target, 2)
	if len(rows) != 2 || rows[0].Outcome != "requested" || rows[1].Outcome != "unchanged" || rows[1].ModuleReason != "already_in_state" {
		e.t.Fatalf("%s on %s: the rows of a repeat are %+v, want the request and then `unchanged` with the reason already_in_state", platformAction, target, rows)
	}
	if n := e.moduleAuditCount(); n != moduleRowsBefore {
		e.t.Fatalf("%s on %s: module 1's audit has %d rows after a refused repeat, %d before", platformAction, target, n, moduleRowsBefore)
	}
}

// scan counts the places a needle is in: the platform's audit, module 1's audit (every column that holds text or a document) and everything the console has answered in this test.
func (e *m1oEnv) scan(needle string) (platform, module, answers int) {
	e.t.Helper()
	if err := e.su.QueryRow(e.ctx, `SELECT count(*) FROM platform.admin_audit WHERE strpos(concat_ws(' ', action, target_type, target_id, reason, details::text), $1) > 0`, needle).Scan(&platform); err != nil {
		e.t.Fatal(err)
	}
	if err := e.su.QueryRow(e.ctx, `SELECT count(*) FROM verify.operator_audit WHERE strpos(concat_ws(' ', action, target, requested_by, requested_by_id::text, reason, request_id::text, COALESCE(idempotency_key, ''), operator_key_id, "before"::text, "after"::text, response::text), $1) > 0`, needle).Scan(&module); err != nil {
		e.t.Fatal(err)
	}
	return platform, module, strings.Count(e.seen.String(), needle)
}

// noSecretAnywhere: the operator key and its hash are in no row of either audit and in no answer of the console.
func (e *m1oEnv) noSecretAnywhere() {
	e.t.Helper()
	sum := sha256.Sum256([]byte(e.opKey))
	for name, needle := range map[string]string{"the operator key": e.opKey, "its hash": hex.EncodeToString(sum[:])} {
		if p, m, a := e.scan(needle); p+m+a != 0 {
			e.t.Fatalf("%s is in %d row(s) of the platform's audit, %d of module 1's audit and %d answer(s) of the console", name, p, m, a)
		}
	}
}

// ---- the tests --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// TestM1Node_OperatorDrainStopsRoutingAndUndrainRestoresIt: a drain through the console makes module 1's router refuse the real node: a verification made after it has no node in its verdict, no RCPT in the SMTP
// fixture and `smtp_skipped_reason` no_eligible_node; an undrain gives the node back. The control is the same verification before the drain, which the node served. Both records join on the operation id, a
// repeat is `already_in_state` and leaves module 1's audit as it was.
func TestM1Node_OperatorDrainStopsRoutingAndUndrainRestoresIt(t *testing.T) {
	e := newM1oEnv(t)
	reason := "drain the node to prove it is not routed " + randomHex(t, 3)
	e.wantServed(e.probe("before-drain"), "before the drain (the control)")

	d := e.move("drain", reason)
	if !d.Node.Drained || d.Node.State != "drained" || d.Node.Eligibility.Eligible || d.Node.Eligibility.BlockedBy == nil || *d.Node.Eligibility.BlockedBy != "drained" {
		t.Fatalf("the node after the drain: %+v", d.Node)
	}
	e.wantJoined("module.m1.node.drain", "node.drain", e.nodeID, reason, d.Operation)
	if n := e.node(); !n.Drained {
		t.Fatalf("a read of the node after the drain says it is not drained: %+v", n)
	}
	e.wantNotServed(e.probe("while-drained"), "while the node is drained", "no_eligible_node")

	before := e.moduleAuditCount()
	details := e.refused("drain", reason, http.StatusConflict, "already_in_state")
	if details["field"] != "drained" || details["why"] != "conflict" {
		t.Errorf("a repeat of the drain: details %v, want field drained, why conflict", details)
	}
	e.wantUnchangedRow("module.m1.node.drain", e.nodeID, before)

	u := e.move("undrain", reason)
	if u.Node.Drained || u.Node.State != "active" || !u.Node.Eligibility.Eligible {
		t.Fatalf("the node after the undrain: %+v", u.Node)
	}
	e.wantJoined("module.m1.node.undrain", "node.undrain", e.nodeID, reason, u.Operation)
	e.wantServed(e.probe("after-undrain"), "after the undrain")
	e.noSecretAnywhere()
}

// TestM1Node_OperatorQuarantineHoldsTheNodeOutAndUnquarantineLiftsIt: an operator quarantine is a hold beside the node's lifecycle (its status stays active), and while it stands the router refuses the node; lifting it
// gives the node back; lifting a hold that is not there is already_in_state.
func TestM1Node_OperatorQuarantineHoldsTheNodeOutAndUnquarantineLiftsIt(t *testing.T) {
	e := newM1oEnv(t)
	reason := "hold the node out to prove it is not routed " + randomHex(t, 3)
	e.wantServed(e.probe("before-quarantine"), "before the quarantine (the control)")

	q := e.move("quarantine", reason)
	if !q.Node.Quarantine.Active || q.Node.Quarantine.Source == nil || *q.Node.Quarantine.Source != "operator" || q.Node.State != "quarantined" || q.Node.Status == nil || *q.Node.Status != "active" ||
		q.Node.Eligibility.BlockedBy == nil || *q.Node.Eligibility.BlockedBy != "operator_quarantine" {
		t.Fatalf("the node after the quarantine: %+v", q.Node)
	}
	if q.Node.Quarantine.By == nil || *q.Node.Quarantine.By != e.name || q.Node.Quarantine.Reason == nil || *q.Node.Quarantine.Reason != reason {
		t.Errorf("the hold does not say who set it and why: %+v", q.Node.Quarantine)
	}
	e.wantJoined("module.m1.node.quarantine", "node.quarantine", e.nodeID, reason, q.Operation)
	e.wantNotServed(e.probe("while-held"), "while the node is held", "no_eligible_node")

	u := e.move("unquarantine", reason)
	if u.Node.Quarantine.Active || u.Node.State != "active" {
		t.Fatalf("the node after the unquarantine: %+v", u.Node)
	}
	e.wantJoined("module.m1.node.unquarantine", "node.unquarantine", e.nodeID, reason, u.Operation)
	e.wantServed(e.probe("after-unquarantine"), "after the unquarantine")

	before := e.moduleAuditCount()
	if d := e.refused("unquarantine", reason, http.StatusConflict, "already_in_state"); d["why"] != "conflict" {
		t.Errorf("a second unquarantine: details %v", d)
	}
	e.wantUnchangedRow("module.m1.node.unquarantine", e.nodeID, before)
	e.noSecretAnywhere()
}

// TestM1Node_OperatorWarmupCapIsHonouredByTheNode: a cap of its own set through the console is what module 1's router then enforces on the node (the global dial is 0, warm-up off in this profile): the verifications
// up to the cap are served, the next one is not (`smtp_skipped_reason` warmup_cap, no RCPT), and removing the cap gives the node back. The control is the two verifications before any cap.
func TestM1Node_OperatorWarmupCapIsHonouredByTheNode(t *testing.T) {
	e := newM1oEnv(t)
	e.wantServed(e.probe("uncapped-1"), "before the cap, the first (the control)")
	e.wantServed(e.probe("uncapped-2"), "before the cap, the second (the control)")
	n0 := e.node()
	if n0.Warmup.CapOverride != nil || n0.Warmup.Ceiling < 1 {
		t.Fatalf("the node before the cap: warm-up %+v", n0.Warmup)
	}
	capValue := 2 // two verifications under the cap; when the node already has a window of today the cap is that window's count plus two
	if n0.Warmup.Current {
		capValue = n0.Warmup.Count + 2
	}
	reason := "give the node a cap of its own " + randomHex(t, 3)
	var set m1oMove
	if st, raw := e.console(http.MethodPut, e.nodePath()+"/warmup-cap", map[string]any{"cap": capValue, "reason": reason}, &set); st != 200 {
		t.Fatalf("set the cap: HTTP %d: %s", st, raw)
	}
	if set.Node.Warmup.CapOverride == nil || *set.Node.Warmup.CapOverride != capValue || set.Node.Warmup.EffectiveCap != capValue || set.Operation.Action != "node.warmup_cap.set" {
		t.Fatalf("the node after the cap: %+v, operation %+v", set.Node.Warmup, set.Operation)
	}
	e.wantJoined("module.m1.node.warmup_cap.set", "node.warmup_cap.set", e.nodeID, reason, set.Operation)
	e.wantServed(e.probe("capped-1"), "the first verification under the cap")
	e.wantServed(e.probe("capped-2"), "the second verification under the cap")
	e.wantNotServed(e.probe("capped-3"), "the verification over the cap", "warmup_cap")

	reason = "take the cap away again " + randomHex(t, 3)
	var cleared m1oMove
	if st, raw := e.console(http.MethodPut, e.nodePath()+"/warmup-cap", map[string]any{"cap": nil, "reason": reason}, &cleared); st != 200 {
		t.Fatalf("remove the cap: HTTP %d: %s", st, raw)
	}
	if cleared.Node.Warmup.CapOverride != nil || cleared.Operation.Action != "node.warmup_cap.clear" {
		t.Fatalf("the node after the removal: %+v, operation %+v", cleared.Node.Warmup, cleared.Operation)
	}
	e.wantJoined("module.m1.node.warmup_cap.clear", "node.warmup_cap.clear", e.nodeID, reason, cleared.Operation)
	e.wantServed(e.probe("uncapped-again"), "after the cap is removed")

	// a cap over module 1's ceiling is its refusal of the field, the second removal a repeat; neither wrote a row of module 1's
	before := e.moduleAuditCount()
	st, raw := e.console(http.MethodPut, e.nodePath()+"/warmup-cap", map[string]any{"cap": n0.Warmup.Ceiling + 1, "reason": reason}, nil)
	if st != 400 || !strings.Contains(string(raw), `"invalid_value"`) || !strings.Contains(string(raw), `"cap"`) {
		t.Errorf("a cap over the ceiling: HTTP %d %s", st, raw)
	}
	if st, raw := e.console(http.MethodPut, e.nodePath()+"/warmup-cap", map[string]any{"cap": nil, "reason": reason}, nil); st != 409 || !strings.Contains(string(raw), `"already_in_state"`) {
		t.Errorf("a second removal: HTTP %d %s", st, raw)
	}
	if n := e.moduleAuditCount(); n != before {
		t.Errorf("module 1's audit has %d rows after two refusals, %d before", n, before)
	}
	e.noSecretAnywhere()
}

// TestM1Node_OperatorALiveDialTakesEffectWithoutARestartAndARestartOnlyDialIsRefused: audit_max_age_seconds is a reloadable dial that module 1's router reads at every routing decision. Set to 1 through the console
// it makes the node's audit stale at once: the next verification is not served (`audit_red`: module 1 names a stale audit with the health failures); cleared, it is served again. The proof that module 1 was not restarted is its own node row (registered_at
// is rewritten at every boot, and a boot leaves the node `provisioning`: it is unchanged and the node is still `active`). The dial is read back from module 1 itself; a dial that needs a restart is refused
// `restart_required` and left as it was; an ordering rule between two dials is refused too.
func TestM1Node_OperatorALiveDialTakesEffectWithoutARestartAndARestartOnlyDialIsRefused(t *testing.T) {
	e := newM1oEnv(t)
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if st, raw := e.console(http.MethodGet, "/v1/admin/modules/m1/config", nil, &list); st != 200 {
		t.Fatalf("GET the dials: HTTP %d: %s", st, raw)
	}
	dials := map[string]map[string]any{}
	reloadable := 0
	for _, d := range list.Items {
		dials[d["key"].(string)] = d
		if d["reloadable"] == true {
			reloadable++
		} else if r, _ := d["restart_reason"].(string); r == "" {
			t.Errorf("the restart-only dial %v gives no reason", d["key"])
		}
	}
	if len(dials) < 60 || reloadable < 20 {
		t.Fatalf("module 1 lists %d dials, %d reloadable: want its whole table (over 60, over 20 live)", len(dials), reloadable)
	}
	if d := dials["audit_max_age_seconds"]; d == nil || d["reloadable"] != true || d["source"] != "env" {
		t.Fatalf("the dial the test edits: %v", d)
	}
	for _, k := range []string{"database_url", "pepper", "operator_key_hashes", "node_tokens"} {
		if d := dials[k]; d == nil || d["hidden"] != true || d["reloadable"] != false || !strings.HasPrefix(fmt.Sprint(d["value"]), "[") {
			t.Errorf("the credential dial %s is %v: it must be listed, hidden and restart-only", k, d)
		}
	}
	if strings.Contains(e.seen.String(), "postgres://") {
		t.Error("a connection string is in the dial list")
	}

	nodeRow := func() (string, time.Time) {
		var status string
		var at time.Time
		if err := e.su.QueryRow(e.ctx, "SELECT status, registered_at FROM verify.nodes WHERE id = $1", e.nodeID).Scan(&status, &at); err != nil {
			t.Fatalf("reading the node row: %v", err)
		}
		return status, at
	}
	status1, registered1 := nodeRow()
	e.wantServed(e.probe("before-dial"), "before the dial is edited (the control)")

	reason := "make the audit stale to prove a live dial " + randomHex(t, 3)
	var set struct {
		Config    map[string]any     `json:"config"`
		Operation modops.M1Operation `json:"operation"`
	}
	if st, raw := e.console(http.MethodPut, "/v1/admin/modules/m1/config/audit_max_age_seconds", map[string]any{"value": 1, "reason": reason}, &set); st != 200 {
		t.Fatalf("set the dial: HTTP %d: %s", st, raw)
	}
	ov, _ := set.Config["override"].(map[string]any)
	if set.Config["value"] != float64(1) || set.Config["source"] != "override" || ov["set_by"] != e.name || ov["set_by_id"] != e.adminID || ov["reason"] != reason || set.Operation.Action != "config.set" {
		t.Fatalf("the dial after the edit: %v, operation %+v", set.Config, set.Operation)
	}
	e.wantJoined("module.m1.config.update", "config.set", "audit_max_age_seconds", reason, set.Operation)
	// read back from module 1 itself, not from the console
	var back struct {
		Value  any    `json:"value"`
		Source string `json:"source"`
	}
	if st, raw := e.direct(http.MethodGet, "/v1/admin/config/audit_max_age_seconds", e.opKey, nil); st != 200 || json.Unmarshal(raw, &back) != nil || back.Value != float64(1) || back.Source != "override" {
		t.Fatalf("module 1 itself says %d %s, want the value 1 from an override", st, raw)
	}
	e.wantNotServed(e.probe("stale-audit"), "with the audit age at one second", "audit_red") // a stale audit is a health failure of the node in module 1's vocabulary, not a capacity gap
	if n := e.node(); n.Eligibility.BlockedBy == nil || *n.Eligibility.BlockedBy != "audit_stale" {
		t.Errorf("the node says %v blocks it, want audit_stale", n.Eligibility.BlockedBy)
	}
	if status2, registered2 := nodeRow(); status2 != status1 || !registered2.Equal(registered1) || status2 != "active" {
		t.Fatalf("the node row went from %s at %v to %s at %v: module 1 was restarted (a boot registers the node again and leaves it provisioning)", status1, registered1, status2, registered2)
	}

	reason = "put the audit age back " + randomHex(t, 3)
	var cleared struct {
		Config    map[string]any     `json:"config"`
		Operation modops.M1Operation `json:"operation"`
	}
	if st, raw := e.console(http.MethodPost, "/v1/admin/modules/m1/config/audit_max_age_seconds/clear", map[string]any{"reason": reason}, &cleared); st != 200 {
		t.Fatalf("clear the dial: HTTP %d: %s", st, raw)
	}
	if cleared.Config["source"] != "env" || cleared.Config["override"] != nil || cleared.Operation.Action != "config.clear" {
		t.Fatalf("the dial after the clear: %v", cleared.Config)
	}
	e.wantJoined("module.m1.config.clear", "config.clear", "audit_max_age_seconds", reason, cleared.Operation)
	e.wantServed(e.probe("fresh-audit"), "after the dial is cleared")

	// the refusals: nothing changed, nothing of module 1's audit written, the platform's rows say what came of it
	before := e.moduleAuditCount()
	reason = "try what the module refuses " + randomHex(t, 3)
	for _, c := range []struct {
		name, key string
		value     any
		status    int
		code      string
		field     string
		why       string
	}{
		{"a dial that needs a restart", "listen_addr", ":9090", 422, "restart_required", "", ""},
		{"a value out of range", "queue_drain_batch_size", 0, 400, "invalid_value", "value", "out_of_range"},
		{"a value of the wrong kind", "queue_drain_batch_size", "many", 400, "invalid_value", "value", "malformed"},
		{"an ordering rule between two dials", "canary_warmup_cap", 3, 400, "invalid_value", "canary_warmup_cap", "ordering"},
		{"a dial module 1 does not have", "no_such_dial", 1, 404, "not_found", "", ""},
	} {
		st, raw := e.console(http.MethodPut, "/v1/admin/modules/m1/config/"+c.key, map[string]any{"value": c.value, "reason": reason}, nil)
		var env struct {
			Error struct {
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &env)
		if st != c.status || env.Error.Code != c.code || (c.field != "" && (env.Error.Details["field"] != c.field || env.Error.Details["why"] != c.why)) {
			t.Errorf("%s: HTTP %d %s, want %d %s %s %s", c.name, st, raw, c.status, c.code, c.field, c.why)
		}
		if c.status != 404 {
			rows := e.platformRows("module.m1.config.update", c.key, 2)
			if len(rows) != 2 || rows[0].Outcome != "requested" || rows[1].Outcome != "failed" || rows[1].ModuleReason != c.code {
				t.Errorf("%s: the platform's rows are %+v, want the request and `failed` with %q", c.name, rows, c.code)
			}
		}
	}
	if n := e.moduleAuditCount(); n != before {
		t.Errorf("module 1's audit has %d rows after five refusals, %d before", n, before)
	}
	if st, raw := e.direct(http.MethodGet, "/v1/admin/config/listen_addr", e.opKey, nil); st != 200 || !strings.Contains(string(raw), `"source":"env"`) {
		t.Errorf("the restart-only dial after the refusal: %d %s", st, raw)
	}
	e.noSecretAnywhere()
}

// TestM1Node_OperatorReauditIsAnsweredByModule1AndRecordedAsItIs: a re-audit asks module 1's health watcher to audit the pool now. In this stack module 1 runs its watcher for one pass at start and has no loop, so
// module 1 refuses with 503 `unavailable` and the console says `module_unavailable`, writes the request row and a `failed` outcome row, and module 1 writes no row of its own. If a loop is ever configured the
// other branch holds: the re-audit is applied, the node says the request is pending, and the two audits join. The test prints which branch ran.
func TestM1Node_OperatorReauditIsAnsweredByModule1AndRecordedAsItIs(t *testing.T) {
	e := newM1oEnv(t)
	reason := "ask for an audit now " + randomHex(t, 3)
	before := e.moduleAuditCount()
	st, raw := e.console(http.MethodPost, e.nodePath()+"/reaudit", map[string]string{"reason": reason}, nil)
	switch st {
	case http.StatusServiceUnavailable:
		if !strings.Contains(string(raw), `"module_unavailable"`) {
			t.Fatalf("a refused re-audit: %s, want module_unavailable", raw)
		}
		rows := e.platformRows("module.m1.node.reaudit", e.nodeID, 2)
		if len(rows) != 2 || rows[0].Outcome != "requested" || rows[1].Outcome != "failed" || rows[1].ModuleReason != "module_unavailable" {
			t.Fatalf("the platform's rows are %+v, want the request and `failed` with module_unavailable", rows)
		}
		if n := e.moduleAuditCount(); n != before {
			t.Fatalf("module 1 wrote %d audit row(s) for a re-audit it refused", n-before)
		}
		t.Logf("NOTE re-audit: branch `no watcher loop` ran: module 1 answered 503, the console module_unavailable, the platform's rows requested+failed, module 1's audit unchanged (%d rows)", before)
	case http.StatusOK:
		var m m1oMove
		if err := json.Unmarshal(raw, &m); err != nil || m.Operation.Action != "node.reaudit" || m.Node.LastAudit.ReauditRequestedAt == nil {
			t.Fatalf("an applied re-audit: %s (%v)", raw, err)
		}
		e.wantJoined("module.m1.node.reaudit", "node.reaudit", e.nodeID, reason, m.Operation)
		t.Logf("NOTE re-audit: branch `watcher loop` ran: the re-audit was applied and the two audits join on %s", *m.Operation.ID)
	default:
		t.Fatalf("a re-audit: HTTP %d %s, want 503 module_unavailable (no watcher loop) or 200", st, raw)
	}
	e.noSecretAnywhere()
}

// TestM1Node_OperatorWithoutTheKeyNothingIsDoneAndNothingChanges: the controls. Module 1 refuses a drain with no key, with a wrong key and with a caller's key, and refuses the operator key on a caller route;
// a platform that holds no key answers 503 module_unconfigured and calls nothing. In every case the node is as it was, module 1's audit and the platform's have no new row, and the SMTP fixture saw nothing. Then
// the same drain WITH the key succeeds, and the scan that proves the key and its hash are in no row and no answer is shown to be able to find what is there (the reason of that drain).
func TestM1Node_OperatorWithoutTheKeyNothingIsDoneAndNothingChanges(t *testing.T) {
	e := newM1oEnv(t)
	body := map[string]string{"reason": "a drain nobody may make", "requested_by": e.name, "requested_by_id": e.adminID}
	rowsBefore, platformBefore := e.moduleAuditCount(), e.platformCount("module.m1.node.drain", e.nodeID)
	sinceFx := e.fx.seq()

	wrong := randomHex(t, 32)
	for name, bearer := range map[string]string{"no key": "", "a wrong key": wrong, "a caller's key": e.key} {
		st, raw := e.direct(http.MethodPost, "/v1/admin/nodes/"+e.nodeID+"/drain", bearer, body)
		if st != http.StatusUnauthorized || !strings.Contains(string(raw), `"unauthenticated"`) {
			t.Errorf("module 1 with %s: HTTP %d %s, want 401 unauthenticated", name, st, raw)
		}
	}
	// the operator key is no caller key: it opens nothing of the callers' API
	st, raw := e.direct(http.MethodPost, "/v1/verify", e.opKey, map[string]string{"email": "op-callerroute-" + randomHex(t, 4) + "@valid.fixture.test"})
	if st != http.StatusUnauthorized {
		t.Errorf("the operator key on POST /v1/verify: HTTP %d %s, want 401", st, raw)
	}
	// a platform with no key
	st, raw = e.doConsole(e.bare, http.MethodPost, e.nodePath()+"/drain", map[string]string{"reason": "a drain nobody may make"})
	if st != http.StatusServiceUnavailable || !strings.Contains(string(raw), `"module_unconfigured"`) || !strings.Contains(string(raw), `"m1"`) {
		t.Errorf("the platform with no key: HTTP %d %s, want 503 module_unconfigured naming m1", st, raw)
	}
	st, raw = e.doConsole(e.bare, http.MethodGet, "/v1/admin/modules/m1/nodes", nil)
	if st != http.StatusServiceUnavailable {
		t.Errorf("the node list of the platform with no key: HTTP %d %s, want 503", st, raw)
	}
	// and the health route says the key is missing
	st, raw = e.doConsole(e.bare, http.MethodGet, "/v1/admin/modules/health", nil)
	var h struct {
		Modules []struct {
			Module          string `json:"module"`
			AdminConfigured bool   `json:"admin_configured"`
		} `json:"modules"`
	}
	if st != 200 || json.Unmarshal(raw, &h) != nil || len(h.Modules) < 1 || h.Modules[0].Module != "m1" || h.Modules[0].AdminConfigured {
		t.Errorf("the health of the platform with no key: HTTP %d %s, want module 1 with admin_configured false", st, raw)
	}
	st, raw = e.console(http.MethodGet, "/v1/admin/modules/health", nil, &h)
	if st != 200 || len(h.Modules) < 1 || h.Modules[0].Module != "m1" || !h.Modules[0].AdminConfigured {
		t.Errorf("the health of the platform with the key: HTTP %d %s, want module 1 with admin_configured true", st, raw)
	}

	if n := e.node(); n.Drained || n.Quarantine.Active {
		t.Fatalf("the node changed under requests that had no key: %+v", n)
	}
	if n := e.moduleAuditCount(); n != rowsBefore {
		t.Errorf("module 1's audit has %d rows, %d before: a refused request wrote a row", n, rowsBefore)
	}
	if n := e.platformCount("module.m1.node.drain", e.nodeID); n != platformBefore {
		t.Errorf("the platform's audit has %d drain rows, %d before: a call that was never made left a row", n, platformBefore)
	}
	if s := e.fx.sessions(sinceFx, ""); len(s) != 0 {
		t.Errorf("the SMTP fixture saw %d session(s) from requests that must verify nothing", len(s))
	}

	// the control: with the key the same move is made, and the scan finds what is really there
	reason := "a drain the key allows, with the words CANARYWORDS-" + randomHex(t, 4)
	d := e.move("drain", reason)
	e.wantJoined("module.m1.node.drain", "node.drain", e.nodeID, reason, d.Operation)
	e.move("undrain", "put it back after the control "+randomHex(t, 3))
	canary := strings.Fields(reason)[len(strings.Fields(reason))-1]
	if p, m, _ := e.scan(canary); p < 2 || m < 1 {
		t.Fatalf("control: the scan found the reason's words in %d row(s) of the platform's audit and %d of module 1's, want at least 2 and 1: it could not find a secret if there were one", p, m)
	}
	e.noSecretAnywhere()
}

// m1oLog gives the client's DEBUG lines to the test log: when module 1 answers something the client cannot use, the line names the route and the member (never the body), so the failure of a run says which.
type m1oLog struct{ t *testing.T }

func (w m1oLog) Write(p []byte) (int, error) {
	w.t.Logf("the module 1 client: %s", strings.TrimSpace(string(p)))
	return len(p), nil
}
