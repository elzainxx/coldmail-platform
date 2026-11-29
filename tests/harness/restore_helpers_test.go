//go:build harness && restore

package harness

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	m1ad "github.com/coldmail-platform/platform/internal/adapters/m1"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// Helpers of the restore drill (restore_drill_test.go; the scope `restore`, tests/harness/restore/stage.sh). Every name starts with `rs` so it cannot clash with another file's helpers. The tests are behind the build tags
// `harness` and `restore`: they compile only in the scope's test binary, never in the full run.
//
// THE RECORD OUTSIDE THE STACK. What the drill compares after the restore is written BEFORE the stack is destroyed, to a directory of the host that no container volume holds ($RESTORE_DIR/records, a bind mount that
// `docker compose down -v` does not touch): the test that reads it after the restore therefore compares the restored database with what the live one held, not with itself.

const (
	rsEnvDir      = "RESTORE_DIR"          // the drill's directory on the host, mounted at the same path in the test container
	rsEnvSecrets  = "RESTORE_SECRETS_DIR"  // the secrets directory the running stack reads its keys from (secrets-a before the destroy, secrets-b after)
	rsEnvControl  = "RESTORE_CONTROL"      // for the negative controls: which wrong key the stack was started with (m3 or pepper)
	rsEnvPlatform = "RESTORE_PLATFORM_URL" // the platform instance whose public unsubscribe route the drill presses
)

// rsScenario is what the stage made (from the scenario program's own facts): the users and jobs whose state the drill compares.
type rsScenario struct {
	M1User   string `json:"m1_user"`
	M1Job    string `json:"m1_job"`
	M2User   string `json:"m2_user"`
	M2Job    string `json:"m2_job"`
	M3User   string `json:"m3_user"`
	M3Job    string `json:"m3_job"`
	HeldUser string `json:"held_user"`
	HeldJob  string `json:"held_job"`
}

type rsBalance struct {
	User      string `json:"user"`
	Module    string `json:"module"`
	Available int64  `json:"available"`
	Reserved  int64  `json:"reserved"`
}

// rsSeed is what test 1 did to the live stack: a verification under the pepper and an unsubscribe.
type rsSeed struct {
	ProbeAddress string `json:"probe_address"` // the address module 1 verified, under the pepper
	ProbeHash    string `json:"probe_hash"`    // HMAC-SHA256(pepper, address), hex: what its log row must hold
	UnsubUser    string `json:"unsub_user"`    // the user whose message carried the link
	UnsubEmail   string `json:"unsub_email"`   // the address that pressed it
}

// rsState is everything the drill compares. It is read by ONE function before the destroy and after the restore.
type rsState struct {
	RecordedAt   string           `json:"recorded_at"`
	Balances     []rsBalance      `json:"balances"`
	LedgerRows   int64            `json:"ledger_rows"`
	LedgerMaxID  int64            `json:"ledger_max_id"`
	LedgerDigest string           `json:"ledger_digest"` // md5 over a canonical text of every ledger row, computed by this test's own SQL (the manifest holds another, independent hash)
	LedgerKinds  map[string]int64 `json:"ledger_kinds"`
	Users        int64            `json:"users"`
	Suppressions int64            `json:"suppressions"`
	JobsByStatus map[string]int64 `json:"jobs_by_status"`
	M3AccountID  string           `json:"m3_account_id"`
	M3Cipher     string           `json:"m3_ciphertext_md5"` // md5 of the stored ciphertext of the module 3 account: the same bytes must come back
	M2AccountID  string           `json:"m2_account_id"`
	M2Cipher     string           `json:"m2_ciphertext_md5"`
	HeldStatus   string           `json:"held_status"`
	HeldResults  int64            `json:"held_results"`
	HeldRows     int64            `json:"held_rows"`
	HeldReserve  []int64          `json:"held_reserve"` // reserved, charged, released of the held job's reserve
	M1Verifs     int64            `json:"m1_verifications"`
	ProbeRows    int64            `json:"probe_rows"` // rows of module 1's verification log that hold the probe's hash
	M1Jobs       int64            `json:"m1_jobs"`
}

func rsDir(t *testing.T) string {
	t.Helper()
	d := requireEnv(t, rsEnvDir)
	if st, err := os.Stat(d); err != nil || !st.IsDir() {
		t.Fatalf("%s=%q is not a directory (the drill's directory is bind-mounted into this container at the same path)", rsEnvDir, d)
	}
	return d
}

func rsWriteJSON(t *testing.T, name string, v any) {
	t.Helper()
	dir := filepath.Join(rsDir(t), "records")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("cannot create %s: %v", dir, err)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("cannot encode %s: %v", name, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), append(b, '\n'), 0o644); err != nil {
		t.Fatalf("cannot write %s: %v", name, err)
	}
}

func rsReadJSON(t *testing.T, name string, v any) {
	t.Helper()
	p := filepath.Join(rsDir(t), "records", name)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("cannot read the record %s: %v (the stage writes it before the stack is destroyed; a test that needs it fails, it never skips)", p, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("the record %s is not the JSON this test reads: %v", p, err)
	}
}

// rsScenarioBase is the scenario as it stands before the held job exists (test 1 runs then): the users and jobs of the three settled jobs, and no held job yet.
func rsScenarioBase(t *testing.T) rsScenario {
	t.Helper()
	var s rsScenario
	rsReadJSON(t, "scenario.json", &s)
	for name, v := range map[string]string{"m1_user": s.M1User, "m2_user": s.M2User, "m2_job": s.M2Job, "m3_user": s.M3User} {
		if v == "" {
			t.Fatalf("scenario.json has no %s: the stage did not record what the scenario program made", name)
		}
	}
	return s
}

// rsScenarioOf is the whole scenario, the held job included (every test but the first).
func rsScenarioOf(t *testing.T) rsScenario {
	t.Helper()
	s := rsScenarioBase(t)
	for name, v := range map[string]string{"held_user": s.HeldUser, "held_job": s.HeldJob} {
		if v == "" {
			t.Fatalf("scenario.json has no %s: the stage did not record the held job", name)
		}
	}
	return s
}

// rsAdmin is a superuser connection: it reads what the stack holds (and writes the one job item of a send).
func rsAdmin(t *testing.T) *pgx.Conn {
	t.Helper()
	return dial(t, requireEnv(t, envAdminURL), func(cfg *pgx.ConnConfig) { cfg.RuntimeParams["application_name"] = "restore-drill" })
}

// rsSecret reads one file of the secrets directory the stack runs on.
func rsSecret(t *testing.T, name string) string {
	t.Helper()
	d := requireEnv(t, rsEnvSecrets)
	b, err := os.ReadFile(filepath.Join(d, name))
	if err != nil {
		t.Fatalf("cannot read the key file %s of %s: %v", name, d, err)
	}
	return strings.TrimRight(string(b), "\r\n")
}

// rsPepperHash is module 1's email_hash: HMAC-SHA256 keyed with the BYTES OF THE ENVIRONMENT VARIABLE TM_PEPPER (module 1's internal/secrets keeps the text as it is; internal/hash.EmailHash), over the normalised
// address. The address of the probe is plain lower-case ASCII, so its normal form is itself.
func rsPepperHash(pepper, address string) string {
	mac := hmac.New(sha256.New, []byte(pepper))
	mac.Write([]byte(address))
	return hex.EncodeToString(mac.Sum(nil))
}

// rsScan runs one query that returns one row and scans it into dests.
func rsScan(t *testing.T, c *pgx.Conn, what, sql string, dests []any, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := c.QueryRow(ctx, sql, args...).Scan(dests...); err != nil {
		t.Fatalf("%s: %v\n  sql: %s", what, err, strings.Join(strings.Fields(sql), " "))
	}
}

func rsCount(t *testing.T, c *pgx.Conn, what, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	rsScan(t, c, what, sql, []any{&n}, args...)
	return n
}

// rsReadState reads everything the drill compares.
func rsReadState(t *testing.T, c *pgx.Conn, sc rsScenario, seed rsSeed) rsState {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	st := rsState{RecordedAt: time.Now().UTC().Format(time.RFC3339), JobsByStatus: map[string]int64{}, LedgerKinds: map[string]int64{}}
	rows, err := c.Query(ctx, `SELECT user_id::text, module_id, available, reserved FROM platform.balances ORDER BY user_id, module_id`)
	if err != nil {
		t.Fatalf("read platform.balances: %v", err)
	}
	for rows.Next() {
		var b rsBalance
		if err := rows.Scan(&b.User, &b.Module, &b.Available, &b.Reserved); err != nil {
			rows.Close()
			t.Fatalf("scan platform.balances: %v", err)
		}
		st.Balances = append(st.Balances, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("read platform.balances: %v", err)
	}
	rsScan(t, c, "the ledger's extent and digest", `SELECT count(*), coalesce(max(id), 0),
		md5(coalesce(string_agg(id::text || '|' || user_id::text || '|' || module_id || '|' || kind || '|' || available_delta::text || '|' || reserved_delta::text || '|' || coalesce(job_id::text, '') || '|' ||
			coalesce(reserve_id::text, '') || '|' || coalesce(unit, '') || '|' || coalesce(units::text, '') || '|' || coalesce(unit_cost::text, '') || '|' || idempotency_key || '|' ||
			extract(epoch FROM created_at)::text, ',' ORDER BY id), ''))
		FROM platform.ledger`, []any{&st.LedgerRows, &st.LedgerMaxID, &st.LedgerDigest})
	kinds, err := c.Query(ctx, `SELECT kind, count(*) FROM platform.ledger GROUP BY kind`)
	if err != nil {
		t.Fatalf("read the ledger's kinds: %v", err)
	}
	for kinds.Next() {
		var k string
		var n int64
		if err := kinds.Scan(&k, &n); err != nil {
			kinds.Close()
			t.Fatalf("scan the ledger's kinds: %v", err)
		}
		st.LedgerKinds[k] = n
	}
	kinds.Close()
	st.Users = rsCount(t, c, "count public.users", `SELECT count(*) FROM public.users`)
	st.Suppressions = rsCount(t, c, "count platform.suppressions", `SELECT count(*) FROM platform.suppressions`)
	js, err := c.Query(ctx, `SELECT status, count(*) FROM platform.jobs GROUP BY status`)
	if err != nil {
		t.Fatalf("read the jobs by status: %v", err)
	}
	for js.Next() {
		var s string
		var n int64
		if err := js.Scan(&s, &n); err != nil {
			js.Close()
			t.Fatalf("scan the jobs by status: %v", err)
		}
		st.JobsByStatus[s] = n
	}
	js.Close()
	rsScan(t, c, "module 3's account of the user", `SELECT id::text, md5(credential_ciphertext) FROM send_byo.accounts WHERE user_id = $1::uuid ORDER BY created_at, id LIMIT 1`, []any{&st.M3AccountID, &st.M3Cipher}, sc.M3User)
	rsScan(t, c, "module 2's account of the user", `SELECT id::text, md5(credential_ciphertext) FROM send_managed.accounts WHERE user_id = $1::uuid ORDER BY created_at, id LIMIT 1`, []any{&st.M2AccountID, &st.M2Cipher}, sc.M2User)
	rsScan(t, c, "the held job", `SELECT status, (SELECT count(*) FROM platform.job_results WHERE job_id = j.id), (SELECT count(*) FROM platform.job_rows WHERE job_id = j.id) FROM platform.jobs j WHERE id = $1::uuid`,
		[]any{&st.HeldStatus, &st.HeldResults, &st.HeldRows}, sc.HeldJob)
	var reserved, charged, released int64
	rsScan(t, c, "the held job's reserve", `SELECT reserved, charged, released FROM platform.reserves WHERE job_id = $1::uuid`, []any{&reserved, &charged, &released}, sc.HeldJob)
	st.HeldReserve = []int64{reserved, charged, released}
	st.M1Verifs = rsCount(t, c, "count module 1's verification log", `SELECT count(*) FROM verify.verifications`)
	st.M1Jobs = rsCount(t, c, "count module 1's jobs", `SELECT count(*) FROM verify.jobs`)
	if seed.ProbeHash != "" {
		st.ProbeRows = rsCount(t, c, "count the probe's log rows", `SELECT count(*) FROM verify.verifications WHERE email_hash = decode($1, 'hex')`, seed.ProbeHash)
	}
	return st
}

// rsCompare fails unless the two values are equal, and prints what it compared either way (the drill's evidence).
func rsCompare(t *testing.T, what string, before, after any) {
	t.Helper()
	if reflect.DeepEqual(before, after) {
		t.Logf("COMPARE %-44s equal: %v", what, rsClip(fmt.Sprint(before)))
		return
	}
	t.Errorf("COMPARE %s DIFFERS: before the destroy %v, after the restore %v", what, rsClip(fmt.Sprint(before)), rsClip(fmt.Sprint(after)))
}

func rsClip(s string) string {
	if len(s) > 300 {
		return s[:300] + "...(clipped)"
	}
	return s
}

// ---- module 1: the pepper ----

func rsM1Adapter(t *testing.T) *m1ad.Adapter {
	t.Helper()
	ad, err := m1ad.New(requireEnv(t, "HARNESS_M1_URL"), config.Secret(requireEnv(t, "HARNESS_M1_KEY")), nil, modclient.Options{Timeout: 60 * time.Second})
	if err != nil {
		t.Fatalf("m1ad.New: %v", err) // never carries the URL or the key
	}
	return ad
}

// rsPepperJoins asks module 1 (running with whatever pepper it was given) to verify the probe address once more and reports whether the new log row carries the SAME hash as the ones the backup holds: the count of
// log rows with the probe's hash goes up by one exactly when the running pepper is the one that made the stored hash. That is the property "a restore without the pepper cannot re-join a single address".
func rsPepperJoins(t *testing.T, c *pgx.Conn, ad *m1ad.Adapter, seed rsSeed) (joined bool, before, after int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	before = rsCount(t, c, "count the probe's log rows before", `SELECT count(*) FROM verify.verifications WHERE email_hash = decode($1, 'hex')`, seed.ProbeHash)
	total0 := rsCount(t, c, "count module 1's log before", `SELECT count(*) FROM verify.verifications`)
	v, err := ad.Verify(ctx, seed.ProbeAddress)
	if err != nil || v.Malformed != "" {
		t.Fatalf("module 1 did not verify the probe address (verdict %+v, error %v): module 1 must be up with a pepper for this check", v, err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		after = rsCount(t, c, "count the probe's log rows after", `SELECT count(*) FROM verify.verifications WHERE email_hash = decode($1, 'hex')`, seed.ProbeHash)
		total1 := rsCount(t, c, "count module 1's log after", `SELECT count(*) FROM verify.verifications`)
		if after > before {
			return true, before, after
		}
		if total1 > total0 { // the module logged the verification under another hash: it holds another pepper
			return false, before, after
		}
		if time.Now().After(deadline) {
			t.Fatalf("module 1 answered the probe but wrote no verification-log row in 30 s (log rows %d -> %d): the premise of the pepper check, that every verification is logged, does not hold", total0, total1)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// ---- module 3 (and module 2): a stored credential ----

// rsM3Decrypts presses module 3's test button on the account (POST /v1/send-byo/accounts/{id}/test): the Control decrypts the stored credential with ITS master key and a worker logs in to the sink with it. It reports
// true only for verification.state "verified". With a wrong key the Control cannot decrypt, and whatever it answers instead (an error, "failed", "unavailable") is false, with the answer as the detail.
func rsM3Decrypts(t *testing.T, e *m3lEnv, user, account string) (ok bool, detail string) {
	t.Helper()
	status, body := e.do(t, e.m3URL, http.MethodPost, "/v1/send-byo/accounts/"+account+"/test?user_id="+user, e.token, map[string]bool{"acknowledge_alignment_warning": false})
	var w struct {
		Verification struct {
			State string  `json:"state"`
			Code  *string `json:"code"`
		} `json:"verification"`
	}
	if status == http.StatusOK && json.Unmarshal(body, &w) == nil && w.Verification.State != "" {
		code := ""
		if w.Verification.Code != nil {
			code = *w.Verification.Code
		}
		return w.Verification.State == "verified", fmt.Sprintf("HTTP 200, verification.state=%q code=%q", w.Verification.State, code)
	}
	return false, fmt.Sprintf("HTTP %d: %s", status, e.snip(body))
}

// rsSinkTo is the set of recipients (lower case) the controllable sink has accepted a message for.
func rsSinkTo(t *testing.T, e *m3lEnv) map[string]bool {
	t.Helper()
	status, body := e.do(t, strings.TrimRight(requireEnv(t, "HARNESS_CTL_URL"), "/"), http.MethodGet, "/api/messages", "", nil)
	if status != http.StatusOK {
		t.Fatalf("the controllable sink answered HTTP %d to GET /api/messages: %s", status, e.snip(body))
	}
	var msgs []struct {
		To []string `json:"to"`
	}
	if err := json.Unmarshal(body, &msgs); err != nil {
		t.Fatalf("the controllable sink's messages are not the JSON this test reads: %v", err)
	}
	out := map[string]bool{}
	for _, m := range msgs {
		for _, a := range m.To {
			out[strings.ToLower(strings.TrimSpace(a))] = true
		}
	}
	return out
}

// rsSendAndSee makes one new message for the user (a row of public.job_items, the way the platform hands one to a module), asks the module to run it (POST /v1/run with its service token) and waits until the
// controllable sink holds a message for its recipient. A module that cannot decrypt the user's stored credential never reaches the sink. It returns the recipient.
func rsSendAndSee(t *testing.T, e *m3lEnv, c *pgx.Conn, label, base string, token config.Secret, user string, within time.Duration) string {
	t.Helper()
	var camp, item string
	rsScan(t, c, "a campaign id", `SELECT gen_random_uuid()::text`, []any{&camp})
	rcpt := fmt.Sprintf("restore-%s-%s@example.test", label, randomHex(t, 4))
	rsScan(t, c, "the job item of the send", `INSERT INTO public.job_items (campaign_id, user_id, recipient_email, rendered_subject, rendered_body) VALUES ($1::uuid, $2::uuid, $3, $4, $5) RETURNING id::text`,
		[]any{&item}, camp, user, rcpt, "[restore drill] "+label, "<p>restore drill "+label+"</p>")
	status, body := e.do(t, base, http.MethodPost, "/v1/run", token, map[string]string{"job_item_id": item, "user_id": user})
	e.expect(t, "POST /v1/run of the restore drill ("+label+")", status, body, http.StatusAccepted, "")
	deadline := time.Now().Add(within)
	for {
		if rsSinkTo(t, e)[rcpt] {
			return rcpt
		}
		if time.Now().After(deadline) {
			t.Fatalf("the message of the restore drill (%s) to %s did not reach the sink within %s: the module accepted the run (202) but sent nothing (its stored credential does not decrypt, or its worker is not up)", label, rcpt, within)
		}
		time.Sleep(time.Second)
	}
}
