//go:build harness

package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// THE PANIC SWITCH AND THE KILL SWITCHES (Phase 8, chunk B1; stages J9 of tests/harness/jobs/stage.sh and SJ-P of tests/harness/jobs/send-stage.sh). The platform has ONE panic switch and one kill switch per module;
// engaged, they halt NEW work in the module (module 1: its live dial frontdoor_mode becomes accept_and_defer; modules 2 and 3: their config dial dispatch_mode becomes accept_and_defer) while what is in flight finishes
// and is reported once, and the job engine stops feeding a halted module. Released, the modules are put back and the job goes on. These commands drive that through the PLATFORM'S OWN ADMIN API, as an administrator, and
// read what each module says from the module itself, so that the stages can prove the halt from places that cannot agree by accident (the platform's report, the module's own dial, the module's own counts, the sink):
//
//	admin-new                                  an administrator the platform accepts: a user, a platform.admins row and a LIVE row of platform.admin_sessions (written by the harness's superuser with the triggers off,
//	                                           because the second-factor enrolment is the subject of the harness's admin tests, not of this stage), and the access tokens of it, aal2, minted per command from the
//	                                           run's JWT secret like every user's. Prints the ids; a token is never printed.
//	switch --name N --action engage|release    the REAL route POST /v1/admin/switches/{name}/engage|release with a reason, as that administrator. --when-job J --when-results K waits until the platform has
//	                                           recorded K of module results for the job (so the switch is thrown in the middle of it). --expect-status/--expect-code state what the answer must be (409 conflict for a repeat)
//	switches [--expect ...]                    GET /v1/admin/switches: the four switches and the three modules, checked against the documented shape and against each other (a module is halted exactly when the
//	                                           panic or its own kill switch is engaged); printed flat (panic, kill_m1, m1_halted, m1_desired, m1_observed, m1_converged, ...) so that conditions can be stated on it
//	switch-wait --module M --halted true|false   polls GET /v1/admin/switches until the module is halted AND converged on the halting dial (true), or no longer halted and put back, nothing asked of it (false)
//	module-dial --module M [--set V|--expect V --wait S]   the module's OWN dial, read (or set by hand) at the module itself, not through the platform: frontdoor_mode at module 1's operator API, dispatch_mode at module 2's
//	                                           and module 3's admin API
//	halt-state --job J [--expect ...]          the job as the platform and the module hold it NOW: the state's fields, the sink's (a send job), module 1's own totals (a module 1 job)
//	halt-quiet --job J --for-s N --timeout S   waits until what the module finishes (and the platform reports) has stopped changing for N seconds: the in-flight work is done
//	halt-hold --job J --seconds S [--expect ..]   the halt itself: for S seconds, every poll must read exactly the counts the first poll read (and meet the conditions); a change is FAIL halt_holds
//	halt-grow --job J --field F --by N         waits until a counter has risen by N: a module that is NOT halted, or has been released, is seen working
//
// The environment is the scenario program's own (JOBS_JWT_*, HARNESS_ADMIN_DATABASE_URL), plus JOBS_M1_URL and JOBS_M1_OPERATOR_KEY for module 1's own dial and SENDJOBS_* for module 2's and module 3's.

// mintAdmin is mint for an administrator: the platform user's id as `sub`, `aal2` and the `session_id` of the row admin-new wrote. (The token of a user names no session and no assurance level.)
func (s *signer) mintAdmin(admin, session string, now time.Time) string {
	hdr := b64url(mustJSON(map[string]string{"alg": "HS256", "typ": "JWT"}))
	claims := b64url(mustJSON(map[string]any{
		"sub": admin, "iss": s.issuer, "aud": s.audience, "role": "authenticated", "email": "jobs-scenario-admin@example.test",
		"aal": "aal2", "session_id": session, "iat": now.Unix() - 10, "exp": now.Unix() + 3600,
	}))
	mac := hmac.New(sha256.New, s.signing)
	mac.Write([]byte(hdr + "." + claims))
	return hdr + "." + claims + "." + b64url(mac.Sum(nil))
}

// newAdmin makes an administrator the platform's admin routes accept: a login and a platform user (newUser), their row of platform.admins and a LIVE session for them. The session row is written inside a
// transaction with session_replication_role = replica (the superuser's, as the harness's own admin tests do it: tests/harness/admin_session_helpers_test.go), because a real row needs a registered authenticator
// and the enrolment flow, which the admin tests of the harness run for real; this scenario is about the switch, not about how an administrator becomes one.
func (d *db) newAdmin(ctx context.Context, name string) (admin, session string, err error) {
	if admin, err = d.newUser(ctx, "adm"); err != nil {
		return "", "", err
	}
	if session, err = uuidV4(); err != nil {
		return "", "", err
	}
	tx, err := d.c.Begin(ctx)
	if err != nil {
		return "", "", d.scrub(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `INSERT INTO platform.admins (id, display_name) VALUES ($1::uuid, $2)`, admin, name); err != nil {
		return "", "", failf(exitFail, "could not make the scenario's administrator: %v", d.scrub(err))
	}
	if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		return "", "", failf(exitFail, "could not switch the triggers off for the session row (the harness's superuser may): %v", d.scrub(err))
	}
	if _, err := tx.Exec(ctx, `INSERT INTO platform.admin_sessions (session_id, admin_id, expires_at) VALUES ($1::uuid, $2::uuid, now() + interval '6 days')`, session, admin); err != nil {
		return "", "", failf(exitFail, "could not give the scenario's administrator a live session: %v", d.scrub(err))
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", d.scrub(err)
	}
	return admin, session, nil
}

func cmdAdminNew(args []string) error {
	fs := flags("admin-new")
	var name string
	fs.StringVar(&name, "name", "Harness panic administrator", "the administrator's display name (what the switch's `changed_by_name` says)")
	if err := parse(fs, args); err != nil {
		return err
	}
	ctx, cancel := ctxFor(2 * time.Minute)
	defer cancel()
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	admin, session, err := d.newAdmin(ctx, name)
	if err != nil {
		return err
	}
	fact("admin", "admin", admin, "session", session, "name", name)
	return nil
}

// ---- the admin API --------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// adminArgs is who calls and where: the instance, the administrator and the session admin-new printed.
type adminArgs struct{ api, admin, session string }

func addAdminFlags(fs *flag.FlagSet, a *adminArgs) {
	fs.StringVar(&a.api, "api", "http://jobs-a:8080", "the platform instance to call")
	fs.StringVar(&a.admin, "admin", "", "the administrator's id (the `admin` of the fact admin-new printed)")
	fs.StringVar(&a.session, "session", "", "the administrator's session id (the `session` of the same fact)")
}

func (a adminArgs) need() error {
	if !isUUID(a.admin) || !isUUID(a.session) {
		return failf(exitUsage, "--admin and --session are required: the ids the fact of admin-new carries")
	}
	return nil
}

func (a adminArgs) request(ctx context.Context, sg *signer, method, path string, body any) (answer, error) {
	return call(ctx, httpClient(45*time.Second), a.api, method, path, sg.mintAdmin(a.admin, a.session, time.Now()), nil, body)
}

// The shapes of Docs/admin-api.md, "Panic switch and kill switches" (members are only ever added: an unknown one is ignored).
type switchRow struct {
	Name          string  `json:"name"`
	Engaged       bool    `json:"engaged"`
	Reason        *string `json:"reason"`
	ChangedByName *string `json:"changed_by_name"`
	ChangedAt     string  `json:"changed_at"`
}

type moduleRow struct {
	Module    string  `json:"module"`
	Halted    bool    `json:"halted"`
	Desired   *string `json:"desired"`
	Observed  *string `json:"observed"`
	Converged bool    `json:"converged"`
	Since     *string `json:"since"`
}

type switchesBody struct {
	Switches []switchRow `json:"switches"`
	Modules  []moduleRow `json:"modules"`
}

var (
	switchNames = []string{"panic", "kill_m1", "kill_m2", "kill_m3"}
	moduleIDs   = []string{"m1", "m2", "m3"}
)

// haltedWord is the value of the module's dial that halts it (module 1's frontdoor_mode, module 2's and module 3's dispatch_mode): bulk work or runs are still accepted and stored, nothing new is processed.
const haltedWord = "accept_and_defer"

func (b switchesBody) switchByName(n string) (switchRow, bool) {
	for _, s := range b.Switches {
		if s.Name == n {
			return s, true
		}
	}
	return switchRow{}, false
}

func (b switchesBody) moduleByID(m string) (moduleRow, bool) {
	for _, r := range b.Modules {
		if r.Module == m {
			return r, true
		}
	}
	return moduleRow{}, false
}

// contract holds the answer to the shape the document gives, and its two halves to each other: exactly the four switches and the three modules, each once, and a module is halted exactly when the panic or its own
// kill switch is engaged; a halted module's desired value is the halting one; a module nobody asks anything of (no desired value) is converged by definition.
func (b switchesBody) contract() []string {
	var out []string
	count := map[string]int{}
	for _, s := range b.Switches {
		count[s.Name]++
		if s.ChangedAt == "" {
			out = append(out, "the switch "+s.Name+" has no changed_at")
		}
	}
	for _, n := range switchNames {
		if count[n] != 1 {
			out = append(out, fmt.Sprintf("the switch %s appears %d times, want once", n, count[n]))
		}
	}
	if len(b.Switches) != len(switchNames) {
		out = append(out, fmt.Sprintf("%d switches, want exactly %d", len(b.Switches), len(switchNames)))
	}
	mc := map[string]int{}
	for _, m := range b.Modules {
		mc[m.Module]++
	}
	for _, m := range moduleIDs {
		if mc[m] != 1 {
			out = append(out, fmt.Sprintf("the module %s appears %d times, want once", m, mc[m]))
		}
	}
	if len(b.Modules) != len(moduleIDs) {
		out = append(out, fmt.Sprintf("%d modules, want exactly %d", len(b.Modules), len(moduleIDs)))
	}
	panicOn := false
	if s, ok := b.switchByName("panic"); ok {
		panicOn = s.Engaged
	}
	for _, m := range moduleIDs {
		r, ok := b.moduleByID(m)
		if !ok {
			continue
		}
		kill := false
		if s, ok := b.switchByName("kill_" + m); ok {
			kill = s.Engaged
		}
		if r.Halted != (panicOn || kill) {
			out = append(out, fmt.Sprintf("module %s says halted=%t, the switches say panic=%t and kill_%s=%t", m, r.Halted, panicOn, m, kill))
		}
		if r.Halted && (r.Desired == nil || *r.Desired != haltedWord) {
			out = append(out, fmt.Sprintf("module %s is halted and its desired value is %s, want %s", m, strOr(r.Desired, "null"), haltedWord))
		}
		if r.Desired == nil && !r.Converged {
			out = append(out, fmt.Sprintf("module %s has no desired value (nothing is asked of it) and says converged=false", m))
		}
	}
	return out
}

func strOr(p *string, def string) string {
	if p == nil {
		return def
	}
	return *p
}

// snapshot is the answer flattened for conditions: panic, kill_m1.. as 0 or 1, then <m>_halted, <m>_desired, <m>_observed, <m>_converged for each module (a null is "-").
func (b switchesBody) snapshot() snapshot {
	var vals []kv
	for _, n := range switchNames {
		s, _ := b.switchByName(n)
		vals = append(vals, kv{n, b2i(s.Engaged)})
	}
	for _, m := range moduleIDs {
		r, _ := b.moduleByID(m)
		vals = append(vals, kv{m + "_halted", b2i(r.Halted)}, kv{m + "_desired", strOr(r.Desired, "-")}, kv{m + "_observed", strOr(r.Observed, "-")}, kv{m + "_converged", b2i(r.Converged)})
	}
	return snapshot{Vals: vals}
}

func (a adminArgs) readSwitches(ctx context.Context, sg *signer) (switchesBody, error) {
	ans, err := a.request(ctx, sg, http.MethodGet, "/v1/admin/switches", nil)
	if err != nil {
		return switchesBody{}, err
	}
	if ans.Status != http.StatusOK {
		return switchesBody{}, refused("reading the switches (GET /v1/admin/switches)", ans)
	}
	var b switchesBody
	if err := json.Unmarshal(ans.Body, &b); err != nil {
		return switchesBody{}, failf(exitFail, "FAIL switches_contract: the answer of GET /v1/admin/switches is not the documented document (request %s)", orDash(ans.RequestID))
	}
	if problems := b.contract(); len(problems) > 0 {
		return b, failf(exitFail, "FAIL switches_contract: %s", strings.Join(problems, "; "))
	}
	return b, nil
}

func unmetOf(conds []condition, s snapshot) ([]string, error) {
	var unmet []string
	for _, c := range conds {
		ok, got, err := c.holds(s)
		if err != nil {
			return nil, err
		}
		if !ok {
			unmet = append(unmet, fmt.Sprintf("%s%s%s (it is %s%s)", c.name, c.op, c.value, got, atNote(c, s)))
		}
	}
	return unmet, nil
}

func pairsOf(s snapshot) []any {
	out := make([]any, 0, 2*len(s.Vals))
	for _, p := range s.Vals {
		out = append(out, p.Name, p.Value)
	}
	return out
}

func cmdSwitches(args []string) error {
	fs := flags("switches")
	var a adminArgs
	var expect string
	addAdminFlags(fs, &a)
	fs.StringVar(&expect, "expect", "", "conditions that must hold, comma separated: panic=0, m1_halted=1, m1_converged=1, m1_observed=serving, ...")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := a.need(); err != nil {
		return err
	}
	conds, err := parseConditions(expect)
	if err != nil {
		return err
	}
	sg, err := newSigner()
	if err != nil {
		return err
	}
	ctx, cancel := ctxFor(2 * time.Minute)
	defer cancel()
	b, err := a.readSwitches(ctx, sg)
	if err != nil {
		return err
	}
	s := b.snapshot()
	fact("switches", pairsOf(s)...)
	unmet, err := unmetOf(conds, s)
	if err != nil {
		return err
	}
	if len(unmet) > 0 {
		return failf(exitFail, "the switches do not hold: %s", strings.Join(unmet, "; "))
	}
	if len(conds) > 0 {
		fact("switches_hold", "conditions", len(conds))
	}
	return nil
}

func cmdSwitch(args []string) error {
	fs := flags("switch")
	var a adminArgs
	var name, action, reason, expectCode, whenJob string
	var expectStatus, whenResults int
	addAdminFlags(fs, &a)
	fs.StringVar(&name, "name", "", "panic, kill_m1, kill_m2 or kill_m3")
	fs.StringVar(&action, "action", "", "engage or release")
	fs.StringVar(&reason, "reason", "harness: the panic switch proof", "the reason the administrator gives (3 to 500 characters)")
	fs.IntVar(&expectStatus, "expect-status", http.StatusOK, "the HTTP status the answer must have")
	fs.StringVar(&expectCode, "expect-code", "", "the error code the answer must carry (for a refusal)")
	fs.StringVar(&whenJob, "when-job", "", "wait, before throwing the switch, until this job has recorded --when-results results of its module (the switch lands in the middle of the job)")
	fs.IntVar(&whenResults, "when-results", 1, "with --when-job: how many results of the module the platform must have recorded")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := a.need(); err != nil {
		return err
	}
	if action != "engage" && action != "release" {
		return failf(exitUsage, "--action is engage or release (got %q)", action)
	}
	if name == "" {
		return failf(exitUsage, "--name is required")
	}
	sg, err := newSigner()
	if err != nil {
		return err
	}
	ctx, cancel := ctxFor(6 * time.Minute)
	defer cancel()
	if whenJob != "" {
		if err := waitForResults(ctx, whenJob, whenResults); err != nil {
			return err
		}
	}
	t0 := time.Now()
	ans, err := a.request(ctx, sg, http.MethodPost, "/v1/admin/switches/"+name+"/"+action, map[string]string{"reason": reason})
	if err != nil {
		return err
	}
	engaged := action == "engage"
	fact("switch", "name", name, "action", action, "status", ans.Status, "code", orDash(ans.ErrorCode), "request", orDash(ans.RequestID), "ms", time.Since(t0).Milliseconds(), "at", time.Now().UTC().Format(time.RFC3339Nano))
	if ans.Status != expectStatus {
		return failf(exitRefused, "FAIL switch_answer: %s of %s was answered %d %s (request %s), want %d", action, name, ans.Status, orDash(ans.ErrorCode), orDash(ans.RequestID), expectStatus)
	}
	if expectCode != "" && ans.ErrorCode != expectCode {
		return failf(exitRefused, "FAIL switch_answer: %s of %s was answered %d with the code %s, want %s", action, name, ans.Status, orDash(ans.ErrorCode), expectCode)
	}
	if ans.Status != http.StatusOK {
		return nil
	}
	var body struct {
		Switch switchRow `json:"switch"`
	}
	if err := json.Unmarshal(ans.Body, &body); err != nil || body.Switch.Name != name {
		return failf(exitFail, "FAIL switch_answer: the answer to %s of %s is not {\"switch\": the switch} (request %s)", action, name, orDash(ans.RequestID))
	}
	if body.Switch.Engaged != engaged {
		return failf(exitFail, "FAIL switch_answer: after the %s of %s the answer says engaged=%t", action, name, body.Switch.Engaged)
	}
	if engaged && (body.Switch.Reason == nil || *body.Switch.Reason == "") {
		return failf(exitFail, "FAIL switch_answer: the engaged switch %s carries no reason", name)
	}
	fact("switch_done", "name", name, "engaged", engaged, "by", strOr(body.Switch.ChangedByName, "-"), "changed_at", body.Switch.ChangedAt)
	return nil
}

// waitForResults waits until the platform has recorded at least n results of the module for the job, and fails when the job has ended first (a switch thrown after the end proves nothing).
func waitForResults(ctx context.Context, job string, n int) error {
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	deadline := time.Now().Add(3 * time.Minute)
	for {
		h, err := d.head(ctx, job)
		if err != nil {
			return err
		}
		var got int
		if err := d.c.QueryRow(ctx, `SELECT count(*) FROM platform.job_results WHERE job_id = $1::uuid AND origin = 'module'`, job).Scan(&got); err != nil {
			return d.scrub(err)
		}
		if got >= n {
			if terminal(h.Status) {
				return failf(exitFail, "job %s is already %s when the switch was to be thrown: the job is too short for the switch to land in the middle of it (raise its size)", job, h.Status)
			}
			fact("switch_when", "job", job, "status", h.Status, "results_module", got)
			return nil
		}
		if terminal(h.Status) || pastRunning(h.Status) {
			return failf(exitFail, "job %s is %s with %d of the %d results waited for: it ended before the switch could land in the middle of it", job, h.Status, got, n)
		}
		if time.Now().After(deadline) {
			return failf(exitFail, "job %s has %d of the %d results waited for after 3 minutes (status %s)", job, got, n, h.Status)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// switchWaitDone is the condition cmdSwitchWait waits for, judged on one module row of GET /v1/admin/switches, which is a JSON document with JSON booleans (halted, converged) and nullable strings (desired, observed).
//
//   - halted true: the module IS halted, the platform has read the halting value back from the module (converged, and observed is accept_and_defer): the halt has TAKEN.
//   - halted false: the module is NOT halted and the platform has finished putting it back: nothing is asked of it any more (desired is null: the value it held before was restored and read back, then forgotten, or the
//     dial was changed by hand and the platform left it alone) and it is converged. `observed` is null in this state BY DESIGN (docs/admin-api.md: the platform reads the dial of a module only while a switch concerns it
//     or a value waits to be put back), so it is NOT part of the condition: that the module's own dial reads `serving` is proved by reading the MODULE (module-dial), never by the platform's say-so.
//     Before the restore is done the row reads halted=false, desired=<the prior>, observed=accept_and_defer, converged=false: not done.
func switchWaitDone(r moduleRow, halted bool) bool {
	if halted {
		return r.Halted && r.Converged && r.Observed != nil && *r.Observed == haltedWord
	}
	return !r.Halted && r.Converged && r.Desired == nil
}

// parseHalted reads the --halted flag as the boolean it is: true or 1 (wait until halted and converged), false or 0 (until released and put back). Anything else is a usage error, never a silent "not halted".
func parseHalted(s string) (bool, error) {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return false, fmt.Errorf("%q is not true or false", s)
	}
	return v, nil
}

func cmdSwitchWait(args []string) error {
	fs := flags("switch-wait")
	var a adminArgs
	var module string
	var halted, haltedSet bool
	var timeout, pollMS int
	addAdminFlags(fs, &a)
	fs.StringVar(&module, "module", "", "m1, m2 or m3")
	fs.Func("halted", "true (or 1): wait until the module is halted and converged; false (or 0): until it is no longer halted and the platform has put it back (nothing is asked of it)", func(s string) error {
		v, err := parseHalted(s)
		if err != nil {
			return err
		}
		halted, haltedSet = v, true
		return nil
	})
	fs.IntVar(&timeout, "timeout", 90, "seconds to wait")
	fs.IntVar(&pollMS, "poll-ms", 500, "milliseconds between two reads")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := a.need(); err != nil {
		return err
	}
	if (module != "m1" && module != "m2" && module != "m3") || !haltedSet || timeout < 1 || pollMS < 100 {
		return failf(exitUsage, "--module m1|m2|m3, --halted true|false, --timeout >= 1 and --poll-ms >= 100 are required")
	}
	sg, err := newSigner()
	if err != nil {
		return err
	}
	ctx, cancel := ctxFor(time.Duration(timeout)*time.Second + time.Minute)
	defer cancel()
	start := time.Now()
	deadline := start.Add(time.Duration(timeout) * time.Second)
	var last moduleRow
	for {
		b, err := a.readSwitches(ctx, sg)
		if err != nil {
			return err
		}
		r, _ := b.moduleByID(module)
		last = r
		if switchWaitDone(r, halted) {
			fact("switch_waited", "module", module, "halted", halted, "seconds", round1(time.Since(start).Seconds()), "desired", strOr(r.Desired, "-"), "observed", strOr(r.Observed, "-"), "since", strOr(r.Since, "-"))
			return nil
		}
		if time.Now().After(deadline) {
			return failf(exitFail, "FAIL switch_converges: after %d s the platform says module %s is halted=%t, desired %s, observed %s, converged=%t (wanted halted=%t)", timeout, module, last.Halted, strOr(last.Desired, "null"), strOr(last.Observed, "null"), last.Converged, halted)
		}
		time.Sleep(time.Duration(pollMS) * time.Millisecond)
	}
}

// ---- the module's own dial ------------------------------------------------------------------------------------------------------------------------------------------------------------------

// dialOf names the dial and where it lives: module 1's live dial frontdoor_mode at its operator API (the platform's own key, which the scenario was given), module 2's and module 3's dispatch_mode at their admin API.
func moduleDialKey(module string) string {
	if module == "m1" {
		return "frontdoor_mode"
	}
	return "dispatch_mode"
}

// moduleDialGet reads the dial AT THE MODULE.
func moduleDialGet(ctx context.Context, module string) (string, error) {
	var status int
	var body []byte
	var err error
	path := "/v1/admin/config/" + moduleDialKey(module)
	switch module {
	case "m1":
		key, kerr := env("JOBS_M1_OPERATOR_KEY")
		if kerr != nil {
			return "", kerr
		}
		var a answer
		a, err = call(ctx, httpClient(30*time.Second), envOr("JOBS_M1_URL", "http://m1:8080"), http.MethodGet, path, key, nil, nil)
		status, body = a.Status, a.Body
	case "m2", "m3":
		e, lerr := loadSendEnv(module)
		if lerr != nil {
			return "", lerr
		}
		status, body, err = e.do(ctx, http.MethodGet, e.url+path, e.admin, nil)
	default:
		return "", failf(exitUsage, "--module is m1, m2 or m3")
	}
	if err != nil {
		return "", failf(exitFail, "module %s's own dial %s cannot be read: %v", module, moduleDialKey(module), err)
	}
	if status != http.StatusOK {
		return "", failf(exitFail, "module %s answered HTTP %d to the read of its own dial %s", module, status, moduleDialKey(module))
	}
	var e struct {
		Value json.RawMessage `json:"value"`
	}
	var v string
	if json.Unmarshal(body, &e) != nil || json.Unmarshal(e.Value, &v) != nil || v == "" {
		return "", failf(exitFail, "module %s's dial %s has no text value in its answer", module, moduleDialKey(module))
	}
	return v, nil
}

// moduleDialSet changes the dial BY HAND at the module, as an operator would with the module's own console (not through the platform): the stage proves the platform puts it back.
func moduleDialSet(ctx context.Context, module, value string) error {
	path := "/v1/admin/config/" + moduleDialKey(module)
	switch module {
	case "m1":
		key, err := env("JOBS_M1_OPERATOR_KEY")
		if err != nil {
			return err
		}
		id, err := uuidV4()
		if err != nil {
			return err
		}
		body := map[string]any{"value": value, "reason": "harness: a hand edit the platform must put back", "requested_by": "harness hand edit", "requested_by_id": id}
		a, err := call(ctx, httpClient(30*time.Second), envOr("JOBS_M1_URL", "http://m1:8080"), http.MethodPut, path, key, map[string]string{"Idempotency-Key": "harness-hand-" + id}, body)
		if err != nil {
			return failf(exitFail, "module 1's own dial cannot be set by hand: %v", err)
		}
		if a.Status != http.StatusOK {
			return failf(exitFail, "module 1 answered HTTP %d %s to the hand edit of its dial", a.Status, orDash(a.ErrorCode))
		}
	case "m2", "m3":
		e, err := loadSendEnv(module)
		if err != nil {
			return err
		}
		if _, err := e.expect(ctx, "module "+module+"'s dial set by hand", http.MethodPut, e.url+path, e.admin, map[string]json.RawMessage{"value": mustJSON(value)}, http.StatusOK); err != nil {
			return err
		}
	default:
		return failf(exitUsage, "--module is m1, m2 or m3")
	}
	return nil
}

func cmdModuleDial(args []string) error {
	fs := flags("module-dial")
	var module, set, expect string
	var wait int
	fs.StringVar(&module, "module", "", "m1 (frontdoor_mode), m2 or m3 (dispatch_mode)")
	fs.StringVar(&set, "set", "", "set the dial by hand to this value (an operator at the module's own console)")
	fs.StringVar(&expect, "expect", "", "the value the dial must have (waited for up to --wait seconds)")
	fs.IntVar(&wait, "wait", 0, "with --expect: seconds to wait for the dial to read that value")
	if err := parse(fs, args); err != nil {
		return err
	}
	if module != "m1" && module != "m2" && module != "m3" {
		return failf(exitUsage, "--module is m1, m2 or m3")
	}
	ctx, cancel := ctxFor(time.Duration(wait)*time.Second + 2*time.Minute)
	defer cancel()
	if set != "" {
		if err := moduleDialSet(ctx, module, set); err != nil {
			return err
		}
		fact("module_dial_set", "module", module, "dial", moduleDialKey(module), "value", set)
	}
	start := time.Now()
	for {
		v, err := moduleDialGet(ctx, module)
		if err != nil {
			return err
		}
		if expect == "" || v == expect {
			fact("module_dial", "module", module, "dial", moduleDialKey(module), "value", v, "seconds", round1(time.Since(start).Seconds()))
			return nil
		}
		if time.Since(start) > time.Duration(wait)*time.Second {
			return failf(exitFail, "FAIL module_dial: module %s's own dial %s reads %q, want %q (waited %d s)", module, moduleDialKey(module), v, expect, wait)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// ---- what the module has finished -----------------------------------------------------------------------------------------------------------------------------------------------------------

// haltFields are the counters whose constancy is the halt: what the module has finished and what the platform has recorded and charged of it, plus (a send job) what the SINK holds and (module 1) what module 1 itself
// reports. A halted module finishes nothing, so none of them moves.
func haltFields(module string) []string {
	if module == "m1" {
		return []string{"status", "m1_submitted", "m1_settled", "m1_cancelled", "m1_pending", "results_module", "charges"}
	}
	return []string{"status", "sink_msgs", "module_sent", "module_terminal", "module_queued", "results_module", "charges"}
}

// haltSnapshot is the state of the job (check.go snapshotOf) with what the module and the sink say: a send job's module tables and sink (send.go sendSnapshot), a module 1 job's own totals (module 1's status route,
// read with the user's derived key). module 1's `processing_paused` is its own word that the drainer is held.
func (d *db) haltSnapshot(ctx context.Context, job string) (snapshot, error) {
	s, err := d.snapshotOf(ctx, job)
	if err != nil {
		return snapshot{}, err
	}
	if s.Head.Module != "m1" {
		return d.sendSnapshot(ctx, s, false)
	}
	if s.Head.ModuleRef == "" {
		s.Vals = append(s.Vals, kv{"m1_known", int64(0)})
		return s, nil
	}
	ad, err := m1Client(s.Head.User, 30*time.Second, 1)
	if err != nil {
		return snapshot{}, err
	}
	st, err := ad.Status(ctx, s.Head.ModuleRef)
	if err != nil {
		return snapshot{}, failf(exitFail, "module 1's own status of job %s cannot be read: %v", job, err)
	}
	t := st.Totals
	s.Vals = append(s.Vals, kv{"m1_known", int64(1)}, kv{"m1_submitted", int64(t.Submitted)}, kv{"m1_settled", int64(t.Settled)}, kv{"m1_cancelled", int64(t.Cancelled)}, kv{"m1_pending", int64(t.Pending)},
		kv{"m1_done", int64(t.Settled + t.Cancelled)}, kv{"m1_paused", b2i(st.ProcessingPaused)}, kv{"m1_complete", b2i(st.Complete)})
	return s, nil
}

func fieldLine(s snapshot, fields []string) string {
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		v, _ := s.get(f)
		parts = append(parts, f+"="+v)
	}
	return strings.Join(parts, " ")
}

func haltArgs(name string, args []string, extra func(*flag.FlagSet)) (job, expect string, err error) {
	fs := flags(name)
	fs.StringVar(&job, "job", "", "the job")
	fs.StringVar(&expect, "expect", "", "conditions that must hold, comma separated")
	if extra != nil {
		extra(fs)
	}
	if err = parse(fs, args); err != nil {
		return "", "", err
	}
	if job == "" {
		return "", "", failf(exitUsage, "--job is required")
	}
	return job, expect, nil
}

func cmdHaltState(args []string) error {
	job, expect, err := haltArgs("halt-state", args, nil)
	if err != nil {
		return err
	}
	conds, err := parseConditions(expect)
	if err != nil {
		return err
	}
	ctx, cancel := ctxFor(2 * time.Minute)
	defer cancel()
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	s, err := d.haltSnapshot(ctx, job)
	if err != nil {
		return err
	}
	fact("halt_state", append([]any{"job", job}, pairsOf(s)...)...)
	unmet, err := unmetOf(conds, s)
	if err != nil {
		return err
	}
	if len(unmet) > 0 {
		return failf(exitFail, "FAIL halt_state: the state of job %s does not hold: %s", job, strings.Join(unmet, "; "))
	}
	if len(conds) > 0 {
		fact("halt_state_holds", "job", job, "conditions", len(conds))
	}
	return nil
}

func cmdHaltQuiet(args []string) error {
	var forS, timeout, pollMS int
	job, expect, err := haltArgs("halt-quiet", args, func(fs *flag.FlagSet) {
		fs.IntVar(&forS, "for-s", 8, "seconds the counters must stand still")
		fs.IntVar(&timeout, "timeout", 120, "seconds to wait for them to stand still")
		fs.IntVar(&pollMS, "poll-ms", 1000, "milliseconds between two reads")
	})
	if err != nil {
		return err
	}
	if forS < 1 || timeout < forS || pollMS < 100 {
		return failf(exitUsage, "--for-s is at least 1, --timeout at least --for-s and --poll-ms at least 100")
	}
	conds, err := parseConditions(expect)
	if err != nil {
		return err
	}
	ctx, cancel := ctxFor(time.Duration(timeout)*time.Second + 2*time.Minute)
	defer cancel()
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	start := time.Now()
	deadline := start.Add(time.Duration(timeout) * time.Second)
	var prev snapshot
	var fields []string
	stableSince := time.Time{}
	for {
		s, err := d.haltSnapshot(ctx, job)
		if err != nil {
			return err
		}
		if fields == nil {
			fields = haltFields(s.Head.Module)
		}
		if prev.Vals != nil && fieldLine(prev, fields) == fieldLine(s, fields) {
			if stableSince.IsZero() {
				stableSince = time.Now()
			}
			if time.Since(stableSince) >= time.Duration(forS)*time.Second {
				unmet, err := unmetOf(conds, s)
				if err != nil {
					return err
				}
				if len(unmet) > 0 {
					return failf(exitFail, "FAIL halt_quiet: the counters stood still for %d s but the state does not hold: %s (%s)", forS, strings.Join(unmet, "; "), fieldLine(s, fields))
				}
				fact("halt_quiet", "job", job, "module", s.Head.Module, "seconds", round1(time.Since(start).Seconds()), "still_for_s", forS, "fields", fieldLine(s, fields))
				return nil
			}
		} else {
			stableSince = time.Time{}
		}
		prev = s
		if time.Now().After(deadline) {
			return failf(exitFail, "FAIL halt_quiet: the counters of job %s did not stand still for %d s within %d s (the module keeps working, or the halt did not take): %s", job, forS, timeout, fieldLine(s, fields))
		}
		time.Sleep(time.Duration(pollMS) * time.Millisecond)
	}
}

func cmdHaltHold(args []string) error {
	var seconds, everyMS int
	job, expect, err := haltArgs("halt-hold", args, func(fs *flag.FlagSet) {
		fs.IntVar(&seconds, "seconds", 30, "how long the counters must not move")
		fs.IntVar(&everyMS, "every-ms", 2000, "milliseconds between two reads")
	})
	if err != nil {
		return err
	}
	if seconds < 1 || everyMS < 200 {
		return failf(exitUsage, "--seconds is at least 1 and --every-ms at least 200")
	}
	conds, err := parseConditions(expect)
	if err != nil {
		return err
	}
	ctx, cancel := ctxFor(time.Duration(seconds)*time.Second + 3*time.Minute)
	defer cancel()
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	first, err := d.haltSnapshot(ctx, job)
	if err != nil {
		return err
	}
	fields := haltFields(first.Head.Module)
	base := fieldLine(first, fields)
	fact("hold_sample", "job", job, "at_s", 0, "fields", base)
	unmet, err := unmetOf(conds, first)
	if err != nil {
		return err
	}
	if len(unmet) > 0 {
		return failf(exitFail, "FAIL halt_expect: at the start of the window the state of job %s does not hold: %s (%s)", job, strings.Join(unmet, "; "), base)
	}
	t0 := time.Now()
	polls, mid := 1, false
	for time.Since(t0) < time.Duration(seconds)*time.Second {
		time.Sleep(time.Duration(everyMS) * time.Millisecond)
		s, err := d.haltSnapshot(ctx, job)
		if err != nil {
			return err
		}
		polls++
		at := time.Since(t0).Seconds()
		if now := fieldLine(s, fields); now != base {
			fact("hold_sample", "job", job, "at_s", round1(at), "fields", now)
			return failf(exitFail, "FAIL halt_holds: %.1f s into the window the counters of job %s are no longer what they were at its start\n    start: %s\n    now:   %s", at, job, base, now)
		}
		if unmet, err := unmetOf(conds, s); err != nil {
			return err
		} else if len(unmet) > 0 {
			return failf(exitFail, "FAIL halt_expect: %.1f s into the window the state of job %s does not hold: %s", at, job, strings.Join(unmet, "; "))
		}
		if !mid && at >= float64(seconds)/2 {
			mid = true
			fact("hold_sample", "job", job, "at_s", round1(at), "fields", fieldLine(s, fields))
		}
	}
	end := time.Since(t0).Seconds()
	fact("hold_sample", "job", job, "at_s", round1(end), "fields", base)
	fact("hold", "job", job, "module", first.Head.Module, "seconds", round1(end), "polls", polls, "unchanged", true, "fields", base)
	return nil
}

func cmdHaltGrow(args []string) error {
	var field string
	var by, timeout, pollMS int
	job, _, err := haltArgs("halt-grow", args, func(fs *flag.FlagSet) {
		fs.StringVar(&field, "field", "", "the counter (sink_msgs, module_terminal, m1_settled, results_module, ...)")
		fs.IntVar(&by, "by", 1, "how much it must rise")
		fs.IntVar(&timeout, "timeout", 60, "seconds to wait")
		fs.IntVar(&pollMS, "poll-ms", 500, "milliseconds between two reads")
	})
	if err != nil {
		return err
	}
	if field == "" || by < 1 || timeout < 1 || pollMS < 100 {
		return failf(exitUsage, "--field is required, --by and --timeout at least 1, --poll-ms at least 100")
	}
	ctx, cancel := ctxFor(time.Duration(timeout)*time.Second + 2*time.Minute)
	defer cancel()
	d, err := connect(ctx)
	if err != nil {
		return err
	}
	defer d.close()
	num := func(s snapshot) (int64, error) {
		v, ok := s.get(field)
		if !ok {
			return 0, failf(exitUsage, "the state has no field %q", field)
		}
		var n int64
		if _, err := fmt.Sscan(v, &n); err != nil {
			return 0, failf(exitUsage, "the field %q is %q, not a number", field, v)
		}
		return n, nil
	}
	s, err := d.haltSnapshot(ctx, job)
	if err != nil {
		return err
	}
	from, err := num(s)
	if err != nil {
		return err
	}
	start := time.Now()
	for {
		time.Sleep(time.Duration(pollMS) * time.Millisecond)
		if s, err = d.haltSnapshot(ctx, job); err != nil {
			return err
		}
		now, err := num(s)
		if err != nil {
			return err
		}
		if now >= from+int64(by) {
			fact("halt_grew", "job", job, "field", field, "from", from, "to", now, "seconds", round1(time.Since(start).Seconds()))
			return nil
		}
		if time.Since(start) > time.Duration(timeout)*time.Second {
			return failf(exitFail, "FAIL halt_grows: %s of job %s stayed at %d (wanted at least %d more within %d s): the module is not working", field, job, now, by, timeout)
		}
	}
}
