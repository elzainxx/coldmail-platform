//go:build harness && restore

package harness

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/suppress"
)

// THE RESTORE DRILL (Phase 8, chunk B3; the scope `restore`, tests/harness/restore/stage.sh, Docs/backup-restore.md). Six tests, run by the stage at six moments of one drill; each is selected by name (-test.run) and each
// PRINTS WHAT IT COMPARED (the lines that begin `COMPARE`):
//
//	1  Seed       the live stack, before the dump: module 1 verifies one probe address under the pepper (its log row must hold HMAC-SHA256(pepper, address)); a real unsubscribe link of a module 2 message is pressed
//	2  Record     the stack is quiet (the engine and module 1 stopped), the dump is taken: everything the drill compares is read and written to the host, OUTSIDE every volume of the stack
//	3  Restored   the stack is destroyed, restored from the backup alone and started WITHOUT the platform: the restored database equals the record (every user's balances, the ledger's rows and digest, the
//	              suppression and its filter, the stored ciphertexts, the held job and its module 1 rows) and the drift views are empty; the pepper joins the stored hashes; module 3's stored credential decrypts
//	4  Credentials the restored keys decrypt the OLD stored credentials of modules 2 and 3: a new message of each old account reaches the sink
//	5  WrongKeys  the NEGATIVE CONTROLS: the stage started module 3 with a wrong master key (RESTORE_CONTROL=m3) or module 1 with a wrong pepper (=pepper); the same helpers that said "yes" in test 3 must say "no"
//	6  Closed     the held job, resumed by the restored platform, ended: its reserve is closed, the drift views are empty, the ledger only grew
//
// THE PAIRED CONTROL of tests 3 and 4 is test 5: the helpers that report success with the restored keys are shown to report failure with a wrong one, so a helper that always said yes could not pass the drill.
// Every database read is the superuser's (it reads, and writes the one job item of a send); the platform's own filter of suppressed addresses is read through its real package as the platform's login.

const (
	rsRecord = "before.json"
	rsSeedF  = "seed.json"
)

func TestRestoreDrill_1_Seed(t *testing.T) {
	sc := rsScenarioBase(t) // the held job does not exist yet: it is made after this test, so that nothing runs beside it
	c := rsAdmin(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var seed rsSeed

	// (a) the pepper: module 1 verifies an address nobody ever saw and logs HMAC-SHA256(pepper, address); the test computes that hash itself from the key FILE
	pepper := rsSecret(t, "m1.pepper")
	seed.ProbeAddress = "restore-probe-" + randomHex(t, 6) + "@d1.example.test"
	seed.ProbeHash = rsPepperHash(pepper, seed.ProbeAddress)
	if n := rsCount(t, c, "count the probe's log rows", `SELECT count(*) FROM verify.verifications WHERE email_hash = decode($1, 'hex')`, seed.ProbeHash); n != 0 {
		t.Fatalf("the probe address is already in module 1's log (%d rows): it was meant to be new", n)
	}
	ad := rsM1Adapter(t)
	if v, err := ad.Verify(ctx, seed.ProbeAddress); err != nil || v.Malformed != "" {
		t.Fatalf("module 1 did not verify the probe address (verdict %+v, error %v)", v, err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for rsCount(t, c, "count the probe's log rows", `SELECT count(*) FROM verify.verifications WHERE email_hash = decode($1, 'hex')`, seed.ProbeHash) != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("module 1's log holds no row with HMAC-SHA256(the pepper file, the probe address) 30 s after the verification: either module 1 does not run with the pepper of the secrets directory, or its hash is not HMAC-SHA256 over the bytes of TM_PEPPER; the drill's pepper check would prove nothing")
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("SEED the pepper: module 1 logged the probe address under hash %s..., which is HMAC-SHA256(the pepper file, address): the check can pass", seed.ProbeHash[:16])

	// (b) an unsubscribe: the link of one message of the module 2 job, pressed the way a recipient's mail client presses it (RFC 8058 one-click POST)
	var email, link string
	rsScan(t, c, "a message of the module 2 job with its link", `SELECT recipient_email, unsubscribe_url FROM public.job_items WHERE user_id = $1::uuid AND unsubscribe_url IS NOT NULL ORDER BY created_at, id LIMIT 1`, []any{&email, &link}, sc.M2User)
	u, err := url.Parse(link)
	if err != nil || !strings.HasPrefix(u.Path, "/u/") {
		t.Fatalf("the unsubscribe link of the module 2 job is not a /u/<token> link: the messages carry no usable link (err %v)", err)
	}
	before := rsCount(t, c, "count the suppressions", `SELECT count(*) FROM platform.suppressions WHERE user_id = $1::uuid`, sc.M2User)
	resp, err := http.Post(strings.TrimRight(requireEnv(t, rsEnvPlatform), "/")+u.Path, "application/x-www-form-urlencoded", strings.NewReader("List-Unsubscribe=One-Click"))
	if err != nil {
		t.Fatalf("POST of the one-click unsubscribe: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the one-click unsubscribe answered HTTP %d, want 200", resp.StatusCode)
	}
	seed.UnsubUser, seed.UnsubEmail = sc.M2User, strings.ToLower(strings.TrimSpace(email))
	if n := rsCount(t, c, "the suppression the click made", `SELECT count(*) FROM platform.suppressions WHERE user_id = $1::uuid AND email = $2 AND source = 'unsubscribe'`, seed.UnsubUser, seed.UnsubEmail); n != 1 {
		t.Fatalf("after the click platform.suppressions holds %d row(s) of source unsubscribe for the recipient (suppressions of the user before: %d), want 1", n, before)
	}
	t.Logf("SEED the unsubscribe: the recipient of one module 2 message pressed its link (HTTP 200); platform.suppressions holds the row (source unsubscribe)")
	rsWriteJSON(t, rsSeedF, seed)
}

func TestRestoreDrill_2_Record(t *testing.T) {
	sc := rsScenarioOf(t)
	var seed rsSeed
	rsReadJSON(t, rsSeedF, &seed)
	c := rsAdmin(t)
	st := rsReadState(t, c, sc, seed)
	if len(st.Balances) < 3 || st.LedgerRows < 10 || st.Users < 4 || st.Suppressions < 1 || st.M3AccountID == "" || st.M2AccountID == "" || st.ProbeRows != 1 {
		t.Fatalf("the live stack holds too little for the drill to mean anything: %d balances, %d ledger rows, %d users, %d suppressions, module 3 account %q, module 2 account %q, probe rows %d (want at least 3, 10, 4, 1, an account of each module and exactly 1)",
			len(st.Balances), st.LedgerRows, st.Users, st.Suppressions, st.M3AccountID, st.M2AccountID, st.ProbeRows)
	}
	if st.HeldStatus != "running" || st.HeldResults < 1 || st.HeldResults >= st.HeldRows {
		t.Fatalf("the held job is %q with %d results of %d rows: it must be running, with some results recorded and some not, or the drill does not prove that a job in flight resumes", st.HeldStatus, st.HeldResults, st.HeldRows)
	}
	rsWriteJSON(t, rsRecord, st)
	t.Logf("RECORDED outside the stack: %d balances, %d ledger rows (max id %d, digest %s), %d users, %d suppressions, jobs %v, the held job %s is %s with %d of %d rows resolved, reserve (reserved, charged, released) %v, %d verification log rows, %d module 1 jobs",
		len(st.Balances), st.LedgerRows, st.LedgerMaxID, st.LedgerDigest, st.Users, st.Suppressions, st.JobsByStatus, sc.HeldJob, st.HeldStatus, st.HeldResults, st.HeldRows, st.HeldReserve, st.M1Verifs, st.M1Jobs)
}

func TestRestoreDrill_3_RestoredStateEqualsTheBackup(t *testing.T) {
	sc := rsScenarioOf(t)
	var seed rsSeed
	var want rsState
	rsReadJSON(t, rsSeedF, &seed)
	rsReadJSON(t, rsRecord, &want)
	c := rsAdmin(t)
	got := rsReadState(t, c, sc, seed)
	// every user's balances: the same set of (user, module) rows with the same two numbers
	rsCompare(t, "every user's balances (user, module, available, reserved)", want.Balances, got.Balances)
	rsCompare(t, "ledger rows", want.LedgerRows, got.LedgerRows)
	rsCompare(t, "ledger max id", want.LedgerMaxID, got.LedgerMaxID)
	rsCompare(t, "ledger digest (every row)", want.LedgerDigest, got.LedgerDigest)
	rsCompare(t, "ledger rows by kind", want.LedgerKinds, got.LedgerKinds)
	rsCompare(t, "users", want.Users, got.Users)
	rsCompare(t, "suppressions", want.Suppressions, got.Suppressions)
	rsCompare(t, "jobs by status", want.JobsByStatus, got.JobsByStatus)
	rsCompare(t, "the held job's status", want.HeldStatus, got.HeldStatus)
	rsCompare(t, "the held job's results recorded", want.HeldResults, got.HeldResults)
	rsCompare(t, "the held job's reserve (reserved, charged, released)", want.HeldReserve, got.HeldReserve)
	rsCompare(t, "module 3 account id", want.M3AccountID, got.M3AccountID)
	rsCompare(t, "module 3 stored credential (md5 of the ciphertext)", want.M3Cipher, got.M3Cipher)
	rsCompare(t, "module 2 stored credential (md5 of the ciphertext)", want.M2Cipher, got.M2Cipher)
	// module 1 is up on the restored database and its drainer has appended to its verification log since (it resumes the queue by itself, before and without the platform): the log only GROWS. What the backup held must
	// still be there byte for byte: the first rows (by the log's own created_at and id) have the recorded digest.
	rsAppendOnly(t, c, "module 1 verification log (oldest rows)", "verify.verifications", "true", "created_at, id", want.M1Verifs, want.M1VerifsDigest)
	rsCompare(t, "module 1 jobs", want.M1Jobs, got.M1Jobs)
	rsPrefixControls(t, c, want)
	// the invariants of the platform on the restored rows
	for _, v := range []string{"balance_drift", "reserve_overdrawn", "job_settlement_drift"} {
		n := rsCount(t, c, "count platform."+v, "SELECT count(*) FROM platform."+v)
		if n != 0 {
			t.Errorf("platform.%s holds %d row(s) after the restore, want none", v, n)
		} else {
			t.Logf("COMPARE %-44s empty", "platform."+v)
		}
	}
	// the consent: the recorded unsubscribe is in the table and the platform's own filter says the address is suppressed (the filter is what the engine asks before it hands a row to a module)
	pool := m3lAppPool(t, requireEnv(t, envAdminURL), requireEnv(t, envAppPassword))
	sup, err := suppress.Filter(context.Background(), pool, seed.UnsubUser, []string{seed.UnsubEmail, "never-unsubscribed@example.test"})
	if err != nil {
		t.Fatalf("suppress.Filter: %v", err)
	}
	if !sup[seed.UnsubEmail] || sup["never-unsubscribed@example.test"] {
		t.Errorf("the platform's filter of suppressed addresses says %v: the unsubscribed address must be suppressed and an address nobody unsubscribed must not be", sup)
	} else {
		t.Logf("COMPARE %-44s suppressed (and a control address is not)", "the unsubscribed address, through suppress.Filter")
	}
	// the pepper: module 1, running with the pepper of the restored secrets directory, writes the SAME hash for the probe address as the backup holds
	joined, b, a := rsPepperJoins(t, c, rsM1Adapter(t), seed)
	if !joined {
		t.Errorf("module 1 with the restored pepper wrote a different hash for the probe address (log rows of the stored hash %d -> %d): the pepper did not come back", b, a)
	} else {
		t.Logf("COMPARE %-44s the stored hash gained a row (%d -> %d): the restored pepper joins the history", "the pepper against the stored hashes", b, a)
	}
	// module 3: the stored credential decrypts with the restored master key
	e := m3lNewEnv(t, context.Background())
	ok, detail := rsM3Decrypts(t, e, sc.M3User, want.M3AccountID)
	if !ok {
		t.Errorf("module 3's test button on the restored account does not say verified (%s): the stored credential does not decrypt with the restored master key", detail)
	} else {
		t.Logf("COMPARE %-44s %s", "module 3: the stored credential decrypts", detail)
	}
}

func TestRestoreDrill_4_RestoredCredentialsStillWork(t *testing.T) {
	sc := rsScenarioOf(t)
	c := rsAdmin(t)
	e := m3lNewEnv(t, context.Background())
	r3 := rsSendAndSee(t, e, c, "m3", e.m3URL, e.token, sc.M3User, 3*time.Minute)
	t.Logf("COMPARE %-44s a new message of the OLD account reached the sink: %s", "module 3 sends through the restored credential", r3)
	m2 := strings.TrimRight(requireEnv(t, "HARNESS_M2_URL"), "/")
	r2 := rsSendAndSee(t, e, c, "m2", m2, config.Secret(requireEnv(t, "HARNESS_M2_TOKEN")), sc.M2User, 3*time.Minute)
	t.Logf("COMPARE %-44s a new message of the OLD account reached the sink: %s", "module 2 sends through the restored credential", r2)
}

func TestRestoreDrill_5_WrongKeysAreDetected(t *testing.T) {
	which := requireEnv(t, rsEnvControl)
	sc := rsScenarioOf(t)
	var seed rsSeed
	var want rsState
	rsReadJSON(t, rsSeedF, &seed)
	rsReadJSON(t, rsRecord, &want)
	c := rsAdmin(t)
	switch which {
	case "m3":
		e := m3lNewEnv(t, context.Background())
		ok, detail := rsM3Decrypts(t, e, sc.M3User, want.M3AccountID)
		if ok {
			t.Fatalf("CONTROL FAILED: module 3, started with a WRONG master key, still says the stored credential is verified (%s): the drill's check cannot go red, so its green proves nothing", detail)
		}
		t.Logf("CONTROL %-44s module 3 with a wrong master key does NOT decrypt the stored credential: %s", "the master key check can fail", detail)
	case "pepper":
		joined, b, a := rsPepperJoins(t, c, rsM1Adapter(t), seed)
		if joined {
			t.Fatalf("CONTROL FAILED: module 1, started with a WRONG pepper, still writes the stored hash for the probe address (log rows %d -> %d): the drill's check cannot go red", b, a)
		}
		t.Logf("CONTROL %-44s module 1 with a wrong pepper wrote another hash: the stored hash stayed at %d rows (%d)", "the pepper check can fail", b, a)
	default:
		t.Fatalf("%s=%q: the control is m3 or pepper", rsEnvControl, which)
	}
}

func TestRestoreDrill_6_ResumedJobClosedItsBooks(t *testing.T) {
	sc := rsScenarioOf(t)
	var seed rsSeed
	var want rsState
	rsReadJSON(t, rsSeedF, &seed)
	rsReadJSON(t, rsRecord, &want)
	c := rsAdmin(t)
	got := rsReadState(t, c, sc, seed)
	if got.HeldStatus != "succeeded" {
		t.Fatalf("the held job is %q after the restored platform resumed it, want succeeded", got.HeldStatus)
	}
	reserved, charged, released := got.HeldReserve[0], got.HeldReserve[1], got.HeldReserve[2]
	if reserved != want.HeldReserve[0] {
		t.Errorf("the held job's reserve changed from %d to %d credits: a reserve is fixed at confirm", want.HeldReserve[0], reserved)
	}
	if charged+released != reserved {
		t.Errorf("the held job's reserve is %d credits, charged %d and released %d (sum %d): the reserve is not fully released", reserved, charged, released, charged+released)
	} else {
		t.Logf("COMPARE %-44s reserved %d = charged %d + released %d", "the held job's reserve is closed", reserved, charged, released)
	}
	charges := rsCount(t, c, "count the held job's charge rows", `SELECT count(*) FROM platform.ledger WHERE job_id = $1::uuid AND kind = 'charge'`, sc.HeldJob)
	settled := rsCount(t, c, "count the held job's settled results", `SELECT count(*) FROM platform.job_results WHERE job_id = $1::uuid AND unit IS NOT NULL AND decision = 'charge'`, sc.HeldJob)
	t.Logf("COMPARE %-44s charge rows %d, settled results with a charge decision %d (the scenario program's verify holds the item-by-item equality)", "the held job's charges", charges, settled)
	if got.HeldResults <= want.HeldResults {
		t.Errorf("the held job has %d results recorded, no more than the %d it had when it was dumped: the engine did not resume it", got.HeldResults, want.HeldResults)
	}
	if got.LedgerRows <= want.LedgerRows {
		t.Errorf("the ledger has %d rows, no more than the %d of the backup: nothing was charged after the restore", got.LedgerRows, want.LedgerRows)
	}
	// the tables that only grow: what the backup held is still there, byte for byte, and the resumed work only appended to it
	rsAppendOnly(t, c, "ledger (the rows of the backup)", "platform.ledger", "true", "id", want.LedgerRows, want.LedgerRowDigest)
	rsAppendOnly(t, c, "job events (the rows of the backup)", "platform.job_events", "true", "id", want.EventRows, want.EventDigest)
	rsAppendOnly(t, c, "the held job's results (those of the backup)", "platform.job_results", "job_id = '"+sc.HeldJob+"'::uuid", "created_at, item_ref", want.HeldResults, want.HeldResultsDigest)
	rsAppendOnly(t, c, "module 1 verification log (oldest rows)", "verify.verifications", "true", "created_at, id", want.M1Verifs, want.M1VerifsDigest)
	for _, v := range []string{"balance_drift", "reserve_overdrawn", "job_settlement_drift"} {
		if n := rsCount(t, c, "count platform."+v, "SELECT count(*) FROM platform."+v); n != 0 {
			t.Errorf("platform.%s holds %d row(s) after the job resumed, want none", v, n)
		} else {
			t.Logf("COMPARE %-44s empty", "platform."+v)
		}
	}
	// the money of every user the backup knew: no balance below its restored value by more than what was spent on the held job (a conservative bound: the held user's available may have fallen; everyone else's must be equal)
	was := map[string]rsBalance{}
	for _, b := range want.Balances {
		was[b.User+"/"+b.Module] = b
	}
	for _, b := range got.Balances {
		w, known := was[b.User+"/"+b.Module]
		switch {
		case !known:
			t.Logf("COMPARE %-44s a balance the backup did not have: %v", "balances after the resume", b)
		case b.User == sc.HeldUser:
			if b.Available+b.Reserved > w.Available+w.Reserved {
				t.Errorf("the held user's credits grew from %d to %d after the resume", w.Available+w.Reserved, b.Available+b.Reserved)
			}
		case b != w:
			t.Errorf("the balance of %s at %s changed from %+v to %+v although no job of that user was in flight", b.User, b.Module, w, b)
		}
	}
	t.Log(fmt.Sprintf("COMPARE %-44s every other user's balance is unchanged", "balances after the resume"))
}
