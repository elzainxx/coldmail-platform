#!/usr/bin/env bash
# stage.sh — the crash, handover and outage proofs of the job engine, against the REAL service process, a REAL module 1 and REAL kills (Phase 4, chunk B17a; Docs/phase-4-spec.md "The loops" and the
# first three exit criteria). SOURCED by tests/harness/run.sh (it only defines functions; it runs nothing by itself) and it uses what run.sh defines: DC, die, banner, mask, STAGE, WORK, HERE, PLATFORM_DIR,
# PROJECT_NET, SCOPE.
#
# DORMANT BY DEFAULT. run.sh calls these functions only when JOBS_ON=1: under H_SCOPE=jobs, or in the full run once `jobs` is named in FULL_INCLUDES (run.sh, one place; the lead adds the name after a runner run
# of the scope is green). With JOBS_ON=0 nothing here runs, the compose override docker-compose.jobs.yml is not merged, no secret is minted and no container exists.
#
# WHAT IS PROVEN, and how each proof is made unable to pass on a run that did not do the thing (every stage prints evidence lines; the run is RED at the first failed assertion):
#   J1 baseline   two instances, engine on, NO fault armed: a job of 60 lines (four malformed, three repeats) runs to `succeeded` and `verify` holds (the control of every later stage). The scenario program's
#                 own controls: `verify` on a job that does not exist and on a job that was never confirmed must FAIL.
#   J2 kills      for each of the five fault points the platform's OWN process is killed by itself at that point (exit status 137, OOMKilled false, the log line of the armed build), the database is read AT THAT
#                 MOMENT and must be the mid-state the point names (a kill that landed at the end would prove nothing), the instance is re-created without the fault, the confirm is replayed, the job runs to the
#                 end and `verify` holds: no row lost, none duplicated, none charged twice, the three drift views empty, module 1 holds the job once, every transition once.
#   J3 two        both instances up: exactly one holds the leader lock and ONLY it logs engine activity for the job (the standby's API serves the request); the leader is SIGKILLed while the job runs, the other takes
#                 the lock within 60 s and finishes it exactly once; the killed instance comes back as a standby, and a second job runs on the survivor with no engine line in the standby's log.
#   J4 outage     module 1 is STOPPED while the job runs: for 25 s the job stays running, nothing is recorded, nothing is charged, nothing is invented; after the staleness limit a `stale` event exists and the job is
#                 still running; module 1 is started again and the job completes exactly once.
#   J6 vendor     module 1's vendor fallback is switched OFF, ON and OFF again by RE-CREATING its container with the four dials and the key of the compose overlay set (jobs_m1j_vendor; the key is a value minted per
#                 run, never printed, and the harness network is internal), and each time what the platform does is read from four places that cannot agree by accident: module 1's own describe, the platform's stored
#                 flag and its history, the preview the API answers and the ledger and price snapshot of a SCHEDULED confirm (an hour ahead, so the engine never starts it) and of its cancel. OFF: a preview shows 1
#                 credit per pending row, the confirm reserves 1 per row and the cancel releases it; ON: the next preview shows 2 per row (and a preview made under OFF is refused 409 preview_stale at the confirm),
#                 the confirm reserves 2 per row, frozen into the job's price snapshot with the vendor unit; OFF again: 1 per row, and the job confirmed under ON keeps its reserve and its snapshot. Last, module 1 is
#                 STOPPED: a preview says it was not read (vendor_reachable_known false) at the rate of the stored flag, and says it is read again once module 1 is back. Every assertion prints `J6 OK <name>`
#                 (JOBS_J6_OKS), each exactly once, and the summary is red without them.
#   J7 opt-out    (Phase 5 S6, the per-user vendor opt-out) module 1's vendor fallback is ON and wired to module 1's own ZeroBounce stand-in (service zbstub, which counts every request it gets). Two customers run the same
#                 kind of list (addresses module 1 routes to its vendor stage): the one who OPTED OUT (PUT /v1/settings before the job exists) holds 1 credit a row in a snapshot with no vendor unit, every one of module 1's
#                 results says it was made under the opt-out policy module 1's own describe publishes, and the stand-in received NOT ONE request; the one who did not (the paired control) holds 2 a row with the vendor unit,
#                 the stand-in received a request for every row and every answer was charged at the vendor's price. Every assertion prints `J7 OK <name>` (JOBS_J7_OKS), each exactly once (jobs_j7_summary). The two jobs are
#                 verified like J1's (the same invariants) but their runs are kept out of J1-J4's fixed counts.
#   J8 big cancel (Phase 8 A1) a verification job of 100000 lines is cancelled by its user as soon as module 1 holds it (and has settled a row); the platform job must be `cancelled` within the target of the dial
#                 PLATFORM_CANCEL_TARGET_SECONDS (the scenario program reads its default from internal/config), and the books close against module 1's own report (every row one result, the reserve closed, charges
#                 only for rows module 1 settled). It samples every five seconds while it waits and prints, whatever the verdict, the numbers that say where the time went (the `bigcancel` fact, the engine's own
#                 slow-step lines for the job) and, when it fails, every sample, module 1's cancel route called by hand and the log tails. Every assertion prints `J8 OK <name>` (JOBS_J8_OKS), each exactly once.
#   J9 panic      (Phase 8 B1) the panic switch and the kill switch of module 1, thrown through the platform's REAL admin API by an administrator in the middle of a job of JOBS_J9_ROWS lines, three times (the panic; the kill switch,
#                 with the control that another module's kill switch halts nothing here; the panic again with module 1 and the platform restarted, a dial changed by hand put back and a due scheduled job not started): module 1 is halted
#                 and converged, its own dial and job status say so, what was in flight finished and was reported, NOTHING moves for JOBS_J9_WINDOW seconds, the release resumes it and the job completes with the books closed. The
#                 evidence is `J9 OK <round> <name>` (jobs_j9_expected), each exactly once (jobs_j9_summary); the jobs are verified by the 18 invariants, kept apart from J1-J4's counts.
#   evidence      every `verify` prints one `OK <name>` line per invariant (JOBS_VERIFY_OKS); a run that prints fewer, more or other lines is RED, and so is a run with fewer `verify` runs than the stages make; J6's
#                 `J6 OK` lines are counted the same way.
#
# What is here, in the order run.sh calls it:
#   jobs_mint            stage 2: the JWT secret the instances verify access tokens with, the secret module 1's per-user keys are derived from and the stand-in vendor key of stage J6, minted with openssl, masked, appended mode 600 to the env file
#   jobs_scope_run       H_SCOPE=jobs: Postgres + migrations + the first admin (stages 1-4b ran), then J0-J4, J6 and the checks below, then the end of the run: it never returns
#   jobs_run             the stages J0-J4 and J6 and the summary (what a full run calls once `jobs` is in FULL_INCLUDES)
# Nothing here prints a credential: no `set -x`, no environment dump; the scenario program prints neither a secret nor a token.

JOBS_JWT=""; JOBS_M1K=""; JOBS_VENDOR=""; JOBS_M1OP=""     # set by jobs_mint (only the shell's copies: the leak scan looks for them; JOBS_M1OP is module 1's operator key, J9's)
JOBS_API_A="http://jobs-a:8080"; JOBS_API_B="http://jobs-b:8080"
JOBS_POINTS=(confirm.before_commit submit.after_module start.before_running settle.after_commit release.mid_tx)
# the lines `verify` must print, one each (tests/harness/jobscenario/verify.go, verifyOKs: the selftest holds the two lists equal)
JOBS_VERIFY_OKS=(
  rows_equal_results
  every_pending_row_has_one_result
  results_name_their_rows
  job_succeeded
  one_charge_per_item
  charges_equal_results_with_a_unit
  settlement_drift_empty
  balance_drift_empty
  reserve_closed
  one_release_per_reserve
  module_report_covers_the_pending_rows
  module_report_equals_results
  module_report_equals_ledger
  module_holds_the_job_once
  module_item_count_equals_pending
  events_legal_and_once_each
  proof_not_vacuous
  control_checks_detect_corruption
)
JOBS_VERIFY_RUNS_WANTED=9                    # J1 one, J2 five (one per point), J3 two, J4 one (J6 verifies no job: nothing it confirms is ever started)
JOBS_VERIFIED=0
# the lines stage J6 must print, one each, as `J6 OK <name>` (jobs_j6_ok; the selftest holds the list equal to the calls of jobs_j6)
JOBS_J6_OKS=(
  platform_registered_its_service_caller
  module_says_off_at_the_start
  off_preview_is_1_per_row_and_read_from_module_1
  off_confirm_reserves_1_per_row_without_the_vendor_unit
  off_cancel_releases_the_whole_reserve
  module_says_on_after_the_flip
  a_preview_made_under_off_is_stale_at_the_confirm
  the_flag_follows_module_1_and_says_whose_word_it_is
  on_preview_is_2_per_row_at_the_vendor_unit
  on_confirm_reserves_2_per_row_with_the_vendor_unit_frozen
  module_says_off_again
  off_again_preview_is_1_per_row
  off_again_confirm_reserves_1_per_row
  a_job_confirmed_under_on_is_not_changed_by_the_later_off
  a_module_that_cannot_be_read_is_said_not_to_be_read
  a_module_that_is_back_is_read_again
)
JOBS_J6_ROWS="${JOBS_J6_ROWS:-40}"           # J6: a list of 40 lines, 2 malformed and 2 repeats: 36 pending rows, so 1 credit a row is 36 and 2 a row is 72
JOBS_VENDOR_MEMORY_SEC=5                     # how long the platform keeps module 1's answer (internal/jobs DefaultVendorReadTTL: the selftest holds the two equal); J6 waits longer than this after every flip
JOBS_OUT=""; JOBS_ERR=""; JOBS_RC=0
# the size of the lists (a job of N lines has N-bad-dup addresses module 1 is asked about): small for the points whose kill needs no timing, large where the proof needs module 1 to still be working
JOBS_SMALL="${JOBS_SMALL:-60}"               # J1 and every point but settle.after_commit
JOBS_SETTLE_ROWS="${JOBS_SETTLE_ROWS:-1500}" # settle.after_commit: more rows than module 1 settles between two passes of the engine
JOBS_SETTLE_NTH="${JOBS_SETTLE_NTH:-2}"      # the kill lands in the SECOND recording of results
JOBS_J3_ROWS="${JOBS_J3_ROWS:-1500}"
JOBS_OUTAGE_ROWS="${JOBS_OUTAGE_ROWS:-1500}"
JOBS_LOCK_KEY=7200000002                     # the engine's leader lock (the entitlement loops' too): the one stage 9c reads
JOBS_LOCKWHERE="l.locktype = 'advisory' and l.granted and l.objsubid = 1 and l.database = (select d.oid from pg_database d where d.datname = current_database()) and ((l.classid::bigint << 32) | l.objid::bigint) = $JOBS_LOCK_KEY"

jobs_psql_su() { DC exec -T postgres psql -X -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -tAc "$1"; }
jobs_holders_sql() { jobs_psql_su "select coalesce(string_agg(a.application_name, ',' order by a.application_name), '') from pg_locks l join pg_stat_activity a on a.pid = l.pid where $JOBS_LOCKWHERE"; }
jobs_nlocks_sql() { jobs_psql_su "select count(*) from pg_locks l where $JOBS_LOCKWHERE"; }
jobs_cid() { DC ps -a -q "$1" 2>/dev/null | head -1; }
jobs_sleep() { sleep "${JOBS_SLEEP:-1}"; }

# ── stage 2: secrets ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# Called right AFTER run.sh wrote $WORK/harness.env: it mints, masks, then appends its three lines to the same file (written under umask 077, so mode 600, checked where the host keeps modes). Each is 32 random
# bytes in hex (64 characters: the platform asks for at least 32 bytes of printable ASCII for the first and at least 32 bytes for the second; the third is the stand-in API key of module 1's vendor fallback,
# which module 1 only tests for presence and which the stage hands to the compose file for the one command that switches the vendor ON). None is ever printed, and the leak scan looks for all three.
jobs_mint() {
  local a b c d h m
  a="$(openssl rand -hex 32)"; b="$(openssl rand -hex 32)"; c="$(openssl rand -hex 32)"
  [ "${#a}" = 64 ] && [ "${#b}" = 64 ] && [ "${#c}" = 64 ] || die "could not mint the jobs scope's three secrets (openssl rand printed ${#a}, ${#b} and ${#c} characters, want 64, 64 and 64)"
  [ "$a" != "$b" ] || die "the jobs scope's two secrets are the same value: the JWT secret and the key-derivation secret must be different credentials"
  [ "$a" != "$c" ] && [ "$b" != "$c" ] || die "the jobs scope's vendor key equals another of its secrets: the three must be different credentials"
  # the fourth credential (Phase 8 B1, stage J9): module 1's OPERATOR key, the credential of its operator API (the platform's PLATFORM_M1_OPERATOR_KEY: the panic switch puts module 1's live dial frontdoor_mode through it).
  # Module 1 holds only its SHA-256 (TM_OPERATOR_KEY_HASHES), which is written beside it; the key is a different credential from the other three.
  d="$(openssl rand -hex 32)"
  [ "${#d}" = 64 ] || die "could not mint module 1's operator key (openssl rand printed ${#d} characters, want 64)"
  [ "$d" != "$a" ] && [ "$d" != "$b" ] && [ "$d" != "$c" ] || die "module 1's operator key equals another secret of this run: the four must be different credentials"
  h="$(printf %s "$d" | sha256sum | cut -d' ' -f1)"; [[ "$h" =~ ^[0-9a-f]{64}$ ]] || die "could not hash module 1's operator key (sha256sum printed ${#h} characters, want 64 hexadecimal ones)"
  mask "$a"; mask "$b"; mask "$c"; mask "$d"                            # masked BEFORE they are written anywhere or handed to any command
  [ -f "$WORK/harness.env" ] || die "the env file is missing: jobs_mint runs after run.sh wrote it"
  if [ "$(uname -s)" = Linux ]; then
    m="$(stat -c '%a' "$WORK/harness.env" 2>/dev/null)"
    [ "$m" = 600 ] || die "the env file $WORK/harness.env is mode ${m:-unknown}, expected 600: it holds this run's secrets"
  fi
  ( umask 077; { echo "H_JOBS_JWT_SECRET=$a"; echo "H_JOBS_M1_KEY_SECRET=$b"; echo "H_JOBS_VENDOR_KEY=$c"; echo "H_JOBS_M1_OPERATOR_KEY=$d"; echo "H_JOBS_M1_OPERATOR_HASH=$h"; } >> "$WORK/harness.env" ) || die "could not append the jobs scope's secrets to the env file"
  JOBS_JWT="$a"; JOBS_M1K="$b"; JOBS_VENDOR="$c"; JOBS_M1OP="$d"
  echo "  minted for the jobs scope: 1 JWT secret (HS256, 32 random bytes in hex), 1 module-1 key-derivation secret and 1 stand-in vendor key (32 random bytes in hex each), plus module 1's operator key (32 random bytes in hex) and its SHA-256 — masked, none printed"
}

# ── the scenario program ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# jobs_scn <args...>: runs the scenario program (a one-off container of the compose service jobscenario, on the private network) and sets JOBS_OUT (its stdout: the facts and the OK lines), JOBS_ERR (its stderr: the
# reason of a failure) and JOBS_RC. Both are printed, indented, unless JOBS_QUIET=1 (a polling loop); everything printed is also kept in $WORK/jobs-run.log. It returns the program's exit status.
jobs_scn() {
  local errf="$WORK/jobs-scn-err.$$"
  JOBS_OUT="$(DC run --rm -T --no-deps jobscenario "$@" 2>"$errf")"; JOBS_RC=$?
  JOBS_ERR="$(cat "$errf" 2>/dev/null)"; rm -f "$errf"
  { echo "  \$ jobscenario $*"; [ -z "$JOBS_OUT" ] || printf '%s\n' "$JOBS_OUT" | sed 's/^/     | /'; [ -z "$JOBS_ERR" ] || printf '%s\n' "$JOBS_ERR" | sed 's/^/     ! /'; echo "     (exit $JOBS_RC)"; } > "$WORK/jobs-scn-last.txt"
  cat "$WORK/jobs-scn-last.txt" >> "$WORK/jobs-run.log"
  [ "${JOBS_QUIET:-0}" = 1 ] || cat "$WORK/jobs-scn-last.txt"
  return "$JOBS_RC"
}

# jobs_fact <name>: the first fact line of that name in JOBS_OUT. jobs_get <line> <member>: one member of a fact line, string or number, without its quotes.
jobs_fact() { printf '%s\n' "$JOBS_OUT" | grep -m1 "^{\"fact\":\"$1\"" || true; }
jobs_get() { printf '%s' "$1" | sed -n "s/.*\"$2\":\"\{0,1\}\([^\",}]*\).*/\1/p" | head -1; }

# jobs_need <what>: the last jobs_scn must have succeeded, else the run is red naming what it was doing and the program's own reason
jobs_need() { [ "$JOBS_RC" = 0 ] || die "$1: the scenario program exited $JOBS_RC: $(printf '%s' "$JOBS_ERR" | tail -3 | tr '\n' ' ')"; }

# jobs_expect_fail <label> <substring of its stderr> <args...>: the program MUST fail, and for the named reason (a control that failed for another reason proves nothing)
jobs_expect_fail() {
  local label="$1" want="$2"; shift 2
  jobs_scn "$@"
  [ "$JOBS_RC" != 0 ] || die "$label: the scenario program exited 0 where it must fail ($*): a verifier that cannot go red proves nothing"
  printf '%s\n' "$JOBS_ERR" | grep -qF -- "$want" || die "$label: the scenario program failed (exit $JOBS_RC) but not for the reason named ('$want'): $(printf '%s' "$JOBS_ERR" | tail -3 | tr '\n' ' ')"
  echo "  control holds: $label -> exit $JOBS_RC, '$want'"
}

# jobs_expect_oks <label>: JOBS_OUT (the output of a `verify`) holds each `OK <name>` line of JOBS_VERIFY_OKS exactly once and no other OK line. A program that printed nothing is red.
jobs_expect_oks() {
  local label="$1" name c total
  for name in "${JOBS_VERIFY_OKS[@]}"; do
    c="$(printf '%s\n' "$JOBS_OUT" | grep -cx "OK $name" || true)"
    [ "$c" = 1 ] || die "$label: the scenario program printed 'OK $name' $c time(s), want exactly once: the check did not run (or ran twice)"
  done
  total="$(printf '%s\n' "$JOBS_OUT" | grep -c '^OK ' || true)"
  [ "$total" = "${#JOBS_VERIFY_OKS[@]}" ] || die "$label: the scenario program printed $total OK line(s), want exactly ${#JOBS_VERIFY_OKS[@]}: it printed a line this stage does not know"
  printf '%s\n' "$JOBS_OUT" | grep '^OK ' | sed "s/^/$label /" >> "$WORK/jobs-ok.log"
}

# jobs_verify <label> <job>: the invariants of a finished job, every one printed and every one held
jobs_verify() {
  local label="$1" job="$2" f
  jobs_scn verify --job "$job"
  jobs_need "$label: verify of job $job"
  jobs_expect_oks "$label"
  JOBS_VERIFIED=$((JOBS_VERIFIED+1))
  f="$(jobs_fact verify)"
  echo "  $label: job $job holds ${#JOBS_VERIFY_OKS[@]} of ${#JOBS_VERIFY_OKS[@]} invariants: rows $(jobs_get "$f" rows), pending $(jobs_get "$f" pending), charged $(jobs_get "$f" charged), free by module $(jobs_get "$f" free_module), unmapped $(jobs_get "$f" unmapped), charge rows $(jobs_get "$f" charge_rows), events $(jobs_get "$f" events)"
  echo "     module 1 answered: $(jobs_get "$f" answers)"
}

# jobs_list <api> <rows> <bad> <dup>: creates a user and a draft, previews it (no confirm); sets JOB, PENDING from the fact
jobs_create() {
  local api="$1" rows="$2" bad="$3" dup="$4" f
  jobs_scn create --api "$api" --rows "$rows" --bad "$bad" --dup "$dup"
  jobs_need "creating a job of $rows lines"
  f="$(jobs_fact created)"; JOB="$(jobs_get "$f" job)"; PENDING="$(jobs_get "$f" pending)"
  [ -n "$JOB" ] && [ -n "$PENDING" ] || die "the scenario program's 'created' fact has no job or no pending count: $f"
}

# jobs_wait_terminal <job> <timeout seconds>: the job reaches a terminal status (the verdict on which one is verify's)
jobs_wait_terminal() {
  JOBS_QUIET=1 jobs_scn wait --job "$1" --until terminal --timeout "$2"
  if [ "$JOBS_RC" != 0 ]; then
    cat "$WORK/jobs-scn-last.txt"
    JOBS_QUIET=0 jobs_scn state --job "$1" || true
    die "job $1 did not reach a terminal status within ${2} s: $(printf '%s' "$JOBS_ERR" | tail -2 | tr '\n' ' ') (the engine did not run it to its end: see the instances' logs below)"
  fi
  echo "  job $1 is $(jobs_get "$(jobs_fact waited)" status) after $(jobs_get "$(jobs_fact waited)" seconds) s"
}

# ── the instances ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# jobs_up <jobs-a|jobs-b> [fault]: (re-)creates the instance with the fault armed (a point name, or name:n; empty for none) and waits until it is healthy. The variable is set for this one command only, so a
# later `up` without it creates the instance unarmed. --no-deps: the other services are the stage's to start and stop.
jobs_up() {
  local svc="$1" fault="${2:-}" var
  case "$svc" in jobs-a) var=H_JOBS_A_FAULT;; jobs-b) var=H_JOBS_B_FAULT;; *) die "jobs_up: $svc is not a platform instance of this scope";; esac
  ( export "$var=$fault"; DC up -d --no-deps --force-recreate --wait --wait-timeout 180 "$svc" ) > "$WORK/jobs-up-$svc.log" 2>&1 || { sed 's/^/     | /' "$WORK/jobs-up-$svc.log" | tail -20; die "$svc did not become healthy${fault:+ with the fault $fault armed}"; }
  if [ -n "$fault" ]; then echo "  $svc is up and healthy, the fault $fault armed"; else echo "  $svc is up and healthy, no fault armed"; fi
}

# jobs_wait_exited <service> <seconds>: the container leaves the running state (a kill: the process did it to itself)
jobs_wait_exited() {
  local i=0 n=$(( $2 * 2 )) st
  while [ "$i" -lt "$n" ]; do
    st="$(docker inspect -f '{{.State.Status}}' "$(jobs_cid "$1")" 2>/dev/null)"
    [ "$st" = exited ] && return 0
    i=$((i+1)); sleep 0.5
  done
  return 1
}

# jobs_prove_killed <service> <point> <nth>: the process was killed BY THE FAULT POINT and by nothing else: the container exited, with status 137 (128 + SIGKILL), the kernel's out-of-memory killer did not do it, and the
# armed build's own log says it killed itself at that point, exactly once. The log is kept in $WORK before anything re-creates the container.
jobs_prove_killed() {
  local svc="$1" point="$2" nth="$3" cid st n
  cid="$(jobs_cid "$svc")"; [ -n "$cid" ] || die "$svc has no container: nothing to read the exit status of"
  st="$(docker inspect -f '{{.State.Status}} {{.State.ExitCode}} {{.State.OOMKilled}}' "$cid" 2>/dev/null)"
  DC logs --no-color "$svc" > "$WORK/jobs-kill-$svc-$point.log" 2>&1 || die "could not read the log of $svc"
  case "$st" in
    "exited 137 false") ;;
    "exited 137 true")  die "$svc exited 137 but the kernel's OOM killer did it (OOMKilled true): this is not the fault point's kill";;
    *)                  die "$svc is '$st' (status, exit code, OOMKilled), want 'exited 137 false': the process was not SIGKILLed by $point";;
  esac
  grep -qF "faultpoint: \"$point\" hit $nth: killing the process" "$WORK/jobs-kill-$svc-$point.log" || die "the log of $svc has no 'faultpoint: \"$point\" hit $nth: killing the process' line: it was killed by something else, or by another point ($(grep -c 'killing the process' "$WORK/jobs-kill-$svc-$point.log" || true) such line(s))"
  n="$(grep -c 'killing the process' "$WORK/jobs-kill-$svc-$point.log" || true)"
  [ "$n" = 1 ] || die "the log of $svc says it killed itself $n times, want exactly once"
  echo "  killed by the fault point: $svc is '$st' (status, exit code, OOMKilled) and its log says: $(grep -F 'killing the process' "$WORK/jobs-kill-$svc-$point.log" | head -1 | sed 's/^.*| //' | cut -c1-120)"
}

# jobs_lines <service> <job>: how many lines of the service's log say the ENGINE did something for the job (a move it made, the results it recorded, a step the lifecycle refused it). The API's own lines (a draft,
# a confirm) are not engine activity.
jobs_lines() {
  DC logs --no-color "$1" 2>&1 | grep -F "\"job\":\"$2\"" | grep -cE '"msg":"(job moved by the engine|results recorded|engine step refused)"' || true
}

# ── J0: module 1 and the fixture DNS ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
jobs_ip() {   # <service>: its address on the harness network
  docker inspect -f "{{(index .NetworkSettings.Networks \"$PROJECT_NET\").IPAddress}}" "$(jobs_cid "$1")" 2>/dev/null
}

jobs_infra() {
  STAGE=jobs-infra; banner J0 "the fixture DNS, module 1 asking it (its resolv.conf written from the fixture's address), the scenario program compiled"
  local ip got
  mkdir -p "$WORK/jobs"
  DC pull jobscenario > "$WORK/jobs-pull.log" 2>&1 || { tail -10 "$WORK/jobs-pull.log" | sed 's/^/     | /'; die "the runner could not pull the digest-pinned image of the scenario program's container (service jobscenario, docker-compose.jobs.yml): the pin is not changed from the runner's side, report it"; }
  DC up -d --no-deps --wait --wait-timeout 180 jobsdns || die "the fixture DNS (service jobsdns: tests/harness/fx with its dns and api roles, tests/harness/jobs/dns.json) did not become healthy"
  ip="$(jobs_ip jobsdns)"
  case "$ip" in [0-9]*.[0-9]*.[0-9]*.[0-9]*) ;; *) die "could not read the address of jobsdns on $PROJECT_NET (got '$ip')";; esac
  printf 'nameserver %s\noptions timeout:2 attempts:1\n' "$ip" > "$WORK/jobs/resolv.conf"; chmod 644 "$WORK/jobs/resolv.conf"
  DC up -d --no-deps --wait --wait-timeout 240 m1j || die "module 1 (service m1j) did not become healthy asking the fixture DNS (it reaches its database through the fixture's forwarder)"
  got="$(DC exec -T m1j cat /etc/resolv.conf 2>&1)"
  printf '%s\n' "$got" | grep -qx "nameserver $ip" || die "module 1's resolv.conf does not name the fixture ($ip) as its nameserver: the bind mount over /etc/resolv.conf did not take, and its answers would be the runner's (resolv.conf: $(printf '%s' "$got" | tr '\n' ' '))"
  ( cd "$PLATFORM_DIR" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -tags harness -o "$WORK/out/jobscenario" ./tests/harness/jobscenario ) || die "the scenario program (tests/harness/jobscenario) did not compile"
  [ -x "$WORK/out/jobscenario" ] || die "the scenario program was built but is not executable"
  echo "  fixture DNS $ip answers; module 1 (m1j) is healthy and its resolv.conf is the fixture's; the scenario program is compiled (tag harness)"
}

# ── J1: the baseline and the program's own controls ─────────────────────────────────────────────────────────────────────────────────────────────────────────────
jobs_j1() {
  STAGE=jobs-baseline; banner J1 "two instances, the engine on, no fault: a job of $JOBS_SMALL lines runs to the end and every invariant holds; the verifier fails where it must"
  local f
  jobs_up jobs-a ""; jobs_up jobs-b ""
  jobs_scn setup --api "$JOBS_API_A" --rows "$JOBS_SMALL" --bad 4 --dup 3
  jobs_need "J1 setup"
  f="$(jobs_fact created)"; JOB="$(jobs_get "$f" job)"; PENDING="$(jobs_get "$f" pending)"
  [ -n "$JOB" ] && [ "$PENDING" = "$((JOBS_SMALL - 7))" ] || die "J1: the job has $PENDING pending rows, want $((JOBS_SMALL - 7))"
  f="$(jobs_fact confirm)"; [ "$(jobs_get "$f" outcome)" = ok ] && [ "$(jobs_get "$f" replayed)" = false ] || die "J1: the confirm was not a first, accepted confirm: $f"
  jobs_wait_terminal "$JOB" 300
  jobs_verify "J1" "$JOB"
  # the controls of the program itself: it fails on a job that does not exist and on one that was never confirmed (it holds no results, no module job, no succeeded status)
  jobs_expect_fail "J1 control: verify of a job that does not exist" "does not exist in platform.jobs" verify --job "00000000-0000-4000-8000-00000000dead"
  jobs_create "$JOBS_API_A" 5 0 0
  jobs_expect_fail "J1 control: verify of a job that was previewed and never confirmed" "FAIL job_succeeded" verify --job "$JOB"
  jobs_expect_fail "J1 control: ... and it names the module's missing job" "FAIL module_holds_the_job_once" verify --job "$JOB"
}

# ── J2: kills at the five points ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# jobs_kill_point <point> <nth or ""> <rows> <bad> <dup> <what the database must hold at the kill>
jobs_kill_point() {
  local point="$1" nth="$2" rows="$3" bad="$4" dup="$5" mid="$6" spec f replay reserved
  spec="$point"; [ -z "$nth" ] || spec="$point:$nth"
  STAGE="jobs-kill-$point"; banner "J2" "kill the platform at $spec: the process kills ITSELF there; the database is read at that moment; the instance is started without the fault and the job must end exactly as if nothing had happened"
  DC stop -t 10 jobs-b >/dev/null 2>&1 || true                            # ONLY jobs-a: the survivor of a kill must be the restarted instance, not a second one that was already there
  jobs_up jobs-a "$spec"
  if [ "$point" = confirm.before_commit ]; then
    jobs_create "$JOBS_API_A" "$rows" "$bad" "$dup"
    echo "  the draft is previewed (job $JOB, $PENDING pending); the confirm is sent and the process dies INSIDE the request, with the transaction open"
    jobs_scn confirm --api "$JOBS_API_A" --job "$JOB" --expect no-response
    jobs_need "J2 $point: the confirm was meant to get no answer"
  else
    jobs_scn setup --api "$JOBS_API_A" --rows "$rows" --bad "$bad" --dup "$dup"
    jobs_need "J2 $point: setup"
    f="$(jobs_fact created)"; JOB="$(jobs_get "$f" job)"; PENDING="$(jobs_get "$f" pending)"
    [ -n "$JOB" ] || die "J2 $point: no job in the 'created' fact: $f"
  fi
  jobs_wait_exited jobs-a 150 || { JOBS_QUIET=0 jobs_scn state --job "$JOB" || true; die "J2 $point: jobs-a is still running 150 s after the job was confirmed: the fault point $spec was never hit (the job is above), or the armed variable did not reach the process"; }
  jobs_prove_killed jobs-a "$point" "${nth:-1}"
  # the evidence that the kill landed MID-job: the database as the dead process left it (nothing writes it now; module 1 works on, which changes none of these numbers)
  jobs_scn state --job "$JOB" --expect "$mid"
  jobs_need "J2 $point: the database is not in the mid-state this point names ($mid)"
  echo "  mid-state holds at $spec: $mid"
  # the instance comes back with no fault and the confirm is sent again: a confirm that never committed is made now, once; one that had committed is a replay that writes nothing
  jobs_up jobs-a ""
  jobs_scn confirm-retry --api "$JOBS_API_A" --job "$JOB"
  jobs_need "J2 $point: confirm-retry"
  f="$(jobs_fact confirm)"; replay="$(jobs_get "$f" replayed)"; reserved="$(jobs_get "$f" reserved)"
  if [ "$point" = confirm.before_commit ]; then
    [ "$replay" = false ] && [ "$reserved" = "$PENDING" ] || die "J2 $point: the retried confirm should be the FIRST confirm (replayed false, reserved $PENDING credits) because the transaction rolled back, got: $f"
    echo "  the retried confirm is the first confirm of the job: it held $reserved credits, once"
  else
    [ "$replay" = true ] && [ "$reserved" = "$PENDING" ] || die "J2 $point: the retried confirm should be a REPLAY of the one that committed (replayed true, the same $PENDING credits), got: $f"
    echo "  the retried confirm is a replay (the same key): it wrote nothing and reports the $reserved credits the first confirm held"
  fi
  jobs_wait_terminal "$JOB" 600
  jobs_verify "J2 $point" "$JOB"
}

jobs_j2() {
  jobs_kill_point confirm.before_commit ""                 "$JOBS_SMALL" 4 3 "status=previewed,confirmed=0,confirm_key_set=0,reserves=0,charges=0,results=0,balance_reserved=0,module_jobs=0,rows>0"
  jobs_kill_point submit.after_module   ""                 "$JOBS_SMALL" 4 3 "status=confirmed,started=0,module_ref=,stamped=0,events_running=0,reserves=1,results_module=0,releases=0,finished=0,module_jobs=1"
  jobs_kill_point start.before_running  ""                 "$JOBS_SMALL" 4 3 "status=confirmed,started=0,module_ref=,stamped=0,events_running=0,reserves=1,results_module=0,releases=0,finished=0,module_jobs=1"
  jobs_kill_point settle.after_commit   "$JOBS_SETTLE_NTH" "$JOBS_SETTLE_ROWS" 10 10 "status=running,started=1,finished=0,events_running=1,stamped=@pending,results_module>0,results_module<@pending,releases=0,reserve_released=0,reserves=1,module_jobs=1"
  jobs_kill_point release.mid_tx        ""                 "$JOBS_SMALL" 4 3 "status=completing,started=1,finished=0,events_running=1,results=@rows,results_module=@pending,releases=0,reserve_released=0,reserves=1,module_jobs=1"
}

# ── J3: two instances ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
jobs_j3() {
  STAGE=jobs-two; banner J3 "two instances: only the leader runs the engine; the leader is SIGKILLed while a job runs; the other takes over and finishes it once; the killed one returns as a standby"
  local i lead other lsvc job1 job2 l0 o0 lk l1 o1 t0 f
  jobs_up jobs-a ""; jobs_up jobs-b ""
  # (a) exactly one lock, held by a session named after one of the instances
  i=0; lead=""
  while [ "$i" -lt 90 ]; do
    if [ "$(jobs_nlocks_sql)" = 1 ]; then lead="$(jobs_holders_sql)"; case "$lead" in jobs-a|jobs-b) break;; esac; lead=""; fi
    i=$((i+1)); sleep 1
  done
  [ -n "$lead" ] || die "J3: after 90 s there is not exactly one granted lock on the leader key held by a session named jobs-a or jobs-b: locks=$(jobs_nlocks_sql) holders='$(jobs_holders_sql)'"
  JOBS_QUIET=0 jobs_scn leader; jobs_need "J3 leader"
  [ "$(jobs_get "$(jobs_fact leader)" holders)" = "$lead" ] && [ "$(jobs_get "$(jobs_fact leader)" locks)" = 1 ] || die "J3: the scenario program's reading of the leader lock ($(jobs_fact leader)) is not the server's ('$lead', 1 lock)"
  case "$lead" in jobs-a) other=jobs-b;; *) other=jobs-a;; esac
  echo "  a. exactly one granted lock on key $JOBS_LOCK_KEY, held by a session named '$lead'; the other instance is '$other'"
  # (b) a job through the STANDBY's API: the engine of the leader runs it, the standby's engine does not
  jobs_scn setup --api "http://$other:8080" --rows "$JOBS_J3_ROWS" --bad 8 --dup 8
  jobs_need "J3 setup through the standby's API"
  f="$(jobs_fact created)"; job1="$(jobs_get "$f" job)"; [ -n "$job1" ] || die "J3: no job in the 'created' fact: $f"
  JOBS_QUIET=1 jobs_scn wait --job "$job1" --until running --timeout 120
  [ "$JOBS_RC" = 0 ] || { cat "$WORK/jobs-scn-last.txt"; die "J3: the job did not reach running: $(printf '%s' "$JOBS_ERR" | tail -2 | tr '\n' ' ')"; }
  l0="$(jobs_lines "$lead" "$job1")"; o0="$(jobs_lines "$other" "$job1")"
  [ "$l0" -ge 1 ] || die "J3: the leader $lead logged no engine line for the running job (the engine's moves are 'job moved by the engine' and 'results recorded')"
  [ "$o0" = 0 ] || die "J3: the standby $other logged $o0 engine line(s) for the job while $lead leads: two engines"
  echo "  b. job $job1 was confirmed through $other's API and is running: engine lines in the log, $lead (leader) $l0, $other (standby) $o0"
  # (c) the leader is killed while the job runs
  lsvc="$lead"
  docker kill -s KILL "$(jobs_cid "$lsvc")" >/dev/null 2>&1 || die "J3: could not SIGKILL the leader $lsvc"
  t0=$SECONDS
  lk="$(jobs_lines "$lsvc" "$job1")"   # the dead instance writes no more: this is how much of the job's engine activity it logged, once and for all
  JOBS_QUIET=1 jobs_scn state --job "$job1"; echo "  c. $lsvc was SIGKILLed with the job at: $(jobs_fact state | cut -c1-260)"
  i=0
  while [ "$i" -lt 60 ]; do
    [ "$(jobs_nlocks_sql)" = 1 ] && [ "$(jobs_holders_sql)" = "$other" ] && break
    i=$((i+1)); sleep 1
  done
  [ "$i" -lt 60 ] || die "J3: $other did not take the leader lock within 60 s of the kill of $lsvc: locks=$(jobs_nlocks_sql) holders='$(jobs_holders_sql)'"
  echo "     $other holds the lock $((SECONDS - t0)) s after the kill (exactly one granted lock)"
  DC logs --no-color "$other" 2>&1 | grep -qF 'loops: this instance is now the leader' || die "J3: $other holds the lock but never logged that it became the leader"
  jobs_wait_terminal "$job1" 600
  jobs_verify "J3 job 1 (leader killed)" "$job1"
  l1="$(jobs_lines "$lsvc" "$job1")"; o1="$(jobs_lines "$other" "$job1")"
  [ "$l1" = "$lk" ] || die "J3: the killed instance $lsvc logged $((l1 - lk)) engine line(s) for the job after it was killed"
  [ "$o1" -ge 1 ] || die "J3: the survivor $other logged no engine line for the job it finished"
  echo "     the job ended on the survivor: engine lines for it, $lsvc $l1 (all before the kill: $l0 when the job was seen running, $lk at the kill), $other $o1; module 1 holds it once and it started once (verify)"
  # (d) the killed instance comes back: a standby
  DC up -d --no-deps --wait --wait-timeout 180 "$lsvc" >/dev/null 2>&1 || die "J3: could not start the killed instance $lsvc again"
  i=0; while [ "$i" -lt 12 ]; do
    [ "$(jobs_nlocks_sql)" = 1 ] && [ "$(jobs_holders_sql)" = "$other" ] || die "J3: after $lsvc came back the leader lock is held by '$(jobs_holders_sql)' ($(jobs_nlocks_sql) lock(s)); it must stay with $other"
    i=$((i+1)); sleep 1
  done
  DC logs --no-color "$lsvc" 2>&1 | grep -qF 'loops: another instance holds the leader lock' || die "J3: the restarted $lsvc never logged that another instance holds the lock (it did not run its election)"
  echo "  d. $lsvc is back and healthy; for 12 s the lock stayed with $other (it is the standby)"
  jobs_scn setup --api "http://$lsvc:8080" --rows 400 --bad 4 --dup 4
  jobs_need "J3 second job through the restarted standby's API"
  f="$(jobs_fact created)"; job2="$(jobs_get "$f" job)"
  jobs_wait_terminal "$job2" 600
  jobs_verify "J3 job 2 (standby back)" "$job2"
  [ "$(jobs_lines "$lsvc" "$job2")" = 0 ] || die "J3: the standby $lsvc logged engine lines for the second job: it ran the engine while $other leads"
  [ "$(jobs_lines "$other" "$job2")" -ge 1 ] || die "J3: the leader $other logged no engine line for the second job"
  [ "$(jobs_holders_sql)" = "$other" ] || die "J3: the lock moved to '$(jobs_holders_sql)' while the second job ran"
  echo "     the second job (through $lsvc's API) was run by $other alone: engine lines for it, $lsvc 0, $other $(jobs_lines "$other" "$job2"); the lock did not move"
}

# ── J4: module 1 is stopped in the middle of a job ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────
jobs_probe_m1j() { DC run --rm -T --no-deps --entrypoint wget jobscenario -q -T 3 -O /dev/null http://m1j:8080/readyz 2>&1; }

jobs_j4() {
  STAGE=jobs-outage; banner J4 "module 1 is stopped while a job runs: the engine halts cleanly, invents nothing, flags the job stale and still waits; module 1 returns and the job completes exactly once"
  local f st r0 c0 i out rc job keep
  jobs_up jobs-a ""
  DC stop -t 10 jobs-b >/dev/null 2>&1 || true
  jobs_scn setup --api "$JOBS_API_A" --rows "$JOBS_OUTAGE_ROWS" --bad 6 --dup 6
  jobs_need "J4 setup"
  f="$(jobs_fact created)"; job="$(jobs_get "$f" job)"; [ -n "$job" ] || die "J4: no job in the 'created' fact: $f"
  # the stop must land in the middle: the job is running and module 1 has settled SOME of it and not all
  JOBS_QUIET=1 jobs_scn wait --job "$job" --until running --min-results 1 --timeout 180 --poll-ms 50
  [ "$JOBS_RC" = 0 ] || { cat "$WORK/jobs-scn-last.txt"; die "J4: the job did not reach running with a first result recorded: $(printf '%s' "$JOBS_ERR" | tail -2 | tr '\n' ' ')"; }
  echo "  the job is running and the engine has recorded its first results; module 1 is stopped now (docker compose stop: SIGTERM, a graceful stop)"
  DC stop -t 30 m1j >/dev/null 2>&1 || die "J4: could not stop module 1 (service m1j)"
  i=0; while [ "$i" -lt 40 ]; do st="$(docker inspect -f '{{.State.Status}}' "$(jobs_cid m1j)" 2>/dev/null)"; [ "$st" = exited ] && break; i=$((i+1)); sleep 1; done
  [ "$st" = exited ] || die "J4: module 1 is '$st' 40 s after the stop"
  out="$(jobs_probe_m1j)"; rc=$?
  [ "$rc" != 0 ] || die "J4: module 1 still answers: a request from a container on the private network to http://m1j:8080/readyz succeeded although the container is $st"
  case "$out" in
    *"server returned error"*) die "J4: module 1 still answers over the private network (an HTTP error, so something listens at the name m1j): $(printf '%s' "$out" | head -2 | tr '\n' ' ')";;
    *"Connection refused"*|*"bad address"*|*"can't connect"*|*"timed out"*|*"nreachable"*) ;;
    *) die "J4: the probe from the private network did not run, so 'gone' was not proven (wget printed: $(printf '%s' "$out" | head -3 | tr '\n' ' '))";;
  esac
  echo "  module 1 is gone: the container is '$st' and a request from a container on the private network gets: $(printf '%s\n' "$out" | grep -m1 'wget:' || printf '%s\n' "$out" | head -1)"
  JOBS_QUIET=1 jobs_scn state --job "$job"; jobs_need "J4 state at the stop"
  f="$(jobs_fact state)"; r0="$(jobs_get "$f" results_module)"; c0="$(jobs_get "$f" charges)"; keep="$(jobs_get "$f" pending)"
  echo "  at the stop: $(printf '%s' "$f" | cut -c1-300)"
  [ "$r0" -ge 1 ] && [ "$r0" -lt "$keep" ] || die "J4: at the stop the engine had recorded $r0 of $keep results: the stop did not land in the middle of the job (module 1 finished first: use a longer list, JOBS_OUTAGE_ROWS)"
  # (i) the control: a verify of a job that is still running must fail, for that reason
  jobs_expect_fail "J4 control: verify of a job that is still running" "FAIL job_succeeded" verify --job "$job"
  # (ii) 25 s of outage: the job stays running and nothing moves
  i=0; while [ "$i" -lt 5 ]; do
    sleep 5
    JOBS_QUIET=1 jobs_scn state --job "$job" --expect "status=running,results_module=$r0,charges=$c0,results_invented=0,events_running=1,releases=0,finished=0,reserves=1"
    jobs_need "J4: during the outage (module 1 down, $(( (i+1) * 5 )) s)"
    i=$((i+1))
  done
  echo "  for 25 s with module 1 down: the job stayed running, results recorded stayed $r0, charge rows stayed $c0, no result was invented, nothing was released"
  # (iii) after the staleness limit (one minute without progress) a stale event exists and the job is STILL running
  i=0; f=""
  while [ "$i" -lt 18 ]; do
    JOBS_QUIET=1 jobs_scn state --job "$job"; jobs_need "J4 state while waiting for the stale event"
    f="$(jobs_fact state)"
    [ "$(jobs_get "$f" events_stale)" -ge 1 ] && break
    i=$((i+1)); sleep 10
  done
  [ "$(jobs_get "$f" events_stale)" -ge 1 ] || die "J4: no stale event after $((i * 10 + 25)) s without progress (the limit is one minute): $f"
  JOBS_QUIET=1 jobs_scn state --job "$job" --expect "status=running,results_module=$r0,charges=$c0,results_invented=0,events_running=1,releases=0,finished=0,events_stale>0"
  jobs_need "J4: the stale job"
  echo "  the engine raised a stale event (events_stale $(jobs_get "$f" events_stale)) and the job is STILL running, with the same $r0 results and $c0 charge rows: it was flagged, not failed, expired or finished"
  # (iv) module 1 comes back: the job completes once
  DC up -d --no-deps --wait --wait-timeout 240 m1j >/dev/null 2>&1 || die "J4: module 1 did not become healthy again"
  out="$(jobs_probe_m1j)" || die "J4: module 1 is healthy by its own check but a request from the private network failed: $(printf '%s' "$out" | head -2 | tr '\n' ' ')"
  echo "  module 1 is back: healthy by its own check and /readyz answers from a container on the private network"
  jobs_wait_terminal "$job" 900
  jobs_verify "J4" "$job"
  JOBS_QUIET=1 jobs_scn state --job "$job" --expect "status=succeeded,finished=1,events_stale>0,reserves=1,results_invented=0,events_running=1"
  jobs_need "J4: the finished job"
  echo "  the job completed exactly once after the outage: succeeded, one reserve, started once, results $(jobs_get "$(jobs_fact state)" results) of $(jobs_get "$(jobs_fact state)" rows) rows (verify: one release, one finished transition)"
}

# ── J6: module 1's vendor fallback, switched by re-creating module 1 ──────────────────────────────────────────────────────────────────────────────────────────────
# jobs_j6_ok <name>: one assertion of J6 held: its line is printed and kept (jobs_summary counts them).
jobs_j6_ok() {
  echo "  J6 OK $1"
  echo "J6 OK $1" >> "$WORK/jobs-j6.log"
}

# jobs_m1j_vendor <on|off>: (re-)creates module 1 (service m1j) with the dials of its vendor fallback ON (TM_FALLBACK_MODE=enabled, TM_EXTERNAL_DPA_CONFIRMED=true, a daily spend cap of 100, the key variable
# holding this run's stand-in key) or OFF (off, false, 0, the key variable empty), waits until it is healthy, and PROVES the container got what was said from `docker inspect` (the names and the dials printed,
# the key only as present or absent and equal to the minted value, never printed). The values reach the compose file through variables set for this one command (docker-compose.jobs.yml, the m1j environment),
# like the fault points of the instances. The log of the container that is about to go is kept first (a re-created container's log is gone), so the leak scan still reads it.
jobs_m1j_vendor() {
  local mode="$1" want_mode want_dpa want_cap key="" cid env_out got_key
  case "$mode" in
    on)  want_mode=enabled; want_dpa=true;  want_cap=100; key="$JOBS_VENDOR";;
    off) want_mode=off;     want_dpa=false; want_cap=0;;
    *)   die "jobs_m1j_vendor: $mode is neither on nor off";;
  esac
  [ "$mode" = off ] || [ -n "$key" ] || die "jobs_m1j_vendor on: the stand-in vendor key was not minted (jobs_mint): module 1 would see no key and the vendor would stay unreachable"
  JOBS_M1J_GEN=$(( ${JOBS_M1J_GEN:-0} + 1 ))
  if [ -n "$(jobs_cid m1j)" ]; then
    DC logs --no-color m1j > "$WORK/jobs-m1j-before-switch-$JOBS_M1J_GEN.log" 2>&1 || die "could not keep the log of module 1 before it is re-created"
  fi
  ( export H_M1J_FALLBACK_MODE="$want_mode" H_M1J_DPA_CONFIRMED="$want_dpa" H_M1J_DAILY_SPEND_CAP="$want_cap" H_M1J_VENDOR_KEY="$key"
    DC up -d --no-deps --force-recreate --wait --wait-timeout 240 m1j ) > "$WORK/jobs-up-m1j.log" 2>&1 || { sed 's/^/     | /' "$WORK/jobs-up-m1j.log" | tail -20; die "module 1 (m1j) did not become healthy with its vendor fallback $mode"; }
  cid="$(jobs_cid m1j)"; [ -n "$cid" ] || die "module 1 (m1j) has no container after it was re-created"
  env_out="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$cid" 2>/dev/null)"
  [ -n "$env_out" ] || die "could not read the environment of module 1's container"
  printf '%s\n' "$env_out" | grep -qx "TM_FALLBACK_MODE=$want_mode" || die "module 1's container has TM_FALLBACK_MODE=$(printf '%s\n' "$env_out" | sed -n 's/^TM_FALLBACK_MODE=//p'), want $want_mode"
  printf '%s\n' "$env_out" | grep -qx "TM_EXTERNAL_DPA_CONFIRMED=$want_dpa" || die "module 1's container has TM_EXTERNAL_DPA_CONFIRMED=$(printf '%s\n' "$env_out" | sed -n 's/^TM_EXTERNAL_DPA_CONFIRMED=//p'), want $want_dpa"
  printf '%s\n' "$env_out" | grep -qx "TM_EXTERNAL_DAILY_SPEND_CAP=$want_cap" || die "module 1's container has TM_EXTERNAL_DAILY_SPEND_CAP=$(printf '%s\n' "$env_out" | sed -n 's/^TM_EXTERNAL_DAILY_SPEND_CAP=//p'), want $want_cap"
  printf '%s\n' "$env_out" | grep -qx "TM_EXTERNAL_ZEROBOUNCE_KEY_ENV=JOBS_VENDOR_VAR" || die "module 1's container does not name JOBS_VENDOR_VAR as the variable that holds the vendor key"
  got_key="$(printf '%s\n' "$env_out" | sed -n 's/^JOBS_VENDOR_VAR=//p')"
  if [ "$mode" = on ]; then
    [ -n "$got_key" ] && [ "$got_key" = "$JOBS_VENDOR" ] || die "module 1's key variable JOBS_VENDOR_VAR is not the minted stand-in key (it is ${#got_key} characters long): the switch did not reach the container"
  else
    [ -z "$got_key" ] || die "module 1's key variable JOBS_VENDOR_VAR holds a value (${#got_key} characters) with the vendor switched off"
  fi
  got_key=""
  echo "  module 1 (m1j) was re-created with its vendor fallback $mode: TM_FALLBACK_MODE=$want_mode, TM_EXTERNAL_DPA_CONFIRMED=$want_dpa, TM_EXTERNAL_DAILY_SPEND_CAP=$want_cap, the key variable JOBS_VENDOR_VAR $([ "$mode" = on ] && echo 'holds the minted stand-in key (not shown)' || echo 'is empty')"
}

# jobs_remember_wait: waits longer than the platform keeps module 1's last answer, so that the next preview or confirm asks module 1 again
jobs_remember_wait() { sleep "$((JOBS_VENDOR_MEMORY_SEC + 2))"; }

# jobs_vendor_says <true|false> <label>: module 1 ITSELF (its describe, read with the platform's own service caller's key) says vendor_fallback.reachable <the value>
jobs_vendor_says() {
  jobs_scn vendor --expect "known=1,reachable=$1"
  jobs_need "J6 $2: module 1's own describe"
  echo "  module 1 itself says vendor_fallback.reachable = $1 ($2)"
}

# jobs_j6_job <label>: a fresh user with a draft of the J6 list, previewed (sets JOB, PENDING, FP: the fingerprint of that preview)
jobs_j6_job() {
  local f
  jobs_create "$JOBS_API_A" "$JOBS_J6_ROWS" 2 2
  f="$(jobs_fact created)"; FP="$(jobs_get "$f" fingerprint)"
  [ "${#FP}" = 64 ] || die "J6 $1: the preview of the new job has no fingerprint: $f"
  [ "$PENDING" = "$((JOBS_J6_ROWS - 4))" ] || die "J6 $1: the job has $PENDING pending rows, want $((JOBS_J6_ROWS - 4))"
}

# jobs_j6_preview <job> <rate> <vendor on|off> <label>: the preview of the job, again, is at <rate> credits per pending row, module 1 was read for it, and the rate unit is (or is not) the vendor unit
jobs_j6_preview() {
  local job="$1" rate="$2" vendor="$3" label="$4" unit
  if [ "$vendor" = on ]; then unit="rate_unit=m1_vendor"; else unit="rate_unit!=m1_vendor"; fi
  jobs_scn preview --api "$JOBS_API_A" --job "$job" --expect "unit_cost=$rate,credits=$((PENDING * rate)),units=$PENDING,known=1,$unit"
  jobs_need "J6 $label: the preview of job $job"
}

# jobs_j6_reserve <job> <rate> <vendor on|off> <label>: the job holds <PENDING x rate> credits, frozen at <rate>, in a snapshot that holds the vendor unit exactly when the vendor was on at its confirm
jobs_j6_reserve() {
  local job="$1" rate="$2" vendor="$3" label="$4" snap
  if [ "$vendor" = on ]; then snap="snapshot_units=3,snapshot_vendor=2,rate_unit=m1_vendor"; else snap="snapshot_units=2,snapshot_vendor=0,rate_unit!=m1_vendor"; fi
  jobs_scn reserve --job "$job" --expect "reserve_rows=1,unit_cost=$rate,units=$PENDING,reserved_credits=$((PENDING * rate)),reserved=$((PENDING * rate)),charged=0,$snap"
  jobs_need "J6 $label: the reserve of job $job"
}

jobs_j6() {
  STAGE=jobs-vendor; banner J6 "module 1's vendor fallback is switched OFF, ON and OFF again by re-creating module 1: the platform reads it at the preview and the confirm, and the reserve is 1 credit a row, then 2, then 1"
  local f ja js jc jd fp0 pend2
  : > "$WORK/jobs-j6.log"
  DC stop -t 10 jobs-b >/dev/null 2>&1 || true                          # ONE instance: the one that serves every request below also runs the engine, which never starts a job scheduled an hour ahead
  jobs_up jobs-a ""

  # (a) OFF at the start: forced, through the very function that flips it later, so the stage does not depend on what an earlier stage left
  jobs_m1j_vendor off
  jobs_scn vendor --wait-registered 120 --expect "known=1,reachable=false"
  jobs_need "J6 the platform's service caller and module 1's answer at the start"
  jobs_j6_ok platform_registered_its_service_caller
  echo "  module 1 itself says vendor_fallback.reachable = false (the platform's own service caller is registered at module 1: it registered itself)"
  jobs_j6_ok module_says_off_at_the_start
  jobs_remember_wait

  # (b) OFF: a job is previewed at 1 per row, confirmed SCHEDULED (an hour ahead: the engine does not start it) and the reserve is 1 per row; its cancel releases all of it
  jobs_j6_job "off"; ja="$JOB"
  jobs_j6_preview "$ja" 1 off "off"
  jobs_scn flag --expect "reachable=false"; jobs_need "J6 off: the platform's flag"
  jobs_j6_ok off_preview_is_1_per_row_and_read_from_module_1
  jobs_scn confirm --api "$JOBS_API_A" --job "$ja" --scheduled-in 3600
  jobs_need "J6 off: the scheduled confirm"
  f="$(jobs_fact confirm)"
  [ "$(jobs_get "$f" status)" = scheduled ] && [ "$(jobs_get "$f" reserved)" = "$PENDING" ] || die "J6 off: the scheduled confirm did not hold $PENDING credits as a scheduled job: $f"
  jobs_j6_reserve "$ja" 1 off "off"
  jobs_j6_ok off_confirm_reserves_1_per_row_without_the_vendor_unit
  jobs_scn cancel --api "$JOBS_API_A" --job "$ja"; jobs_need "J6 off: the cancel of the scheduled job"
  jobs_scn reserve --job "$ja" --expect "reserve_rows=1,reserved=$PENDING,released=$PENDING,remainder=0,release_rows=1,balance_reserved=0"
  jobs_need "J6 off: the release after the cancel"
  jobs_j6_ok off_cancel_releases_the_whole_reserve

  # (c) a job is PREVIEWED under off and left there; then the vendor is switched ON
  jobs_j6_job "the job previewed under off"; js="$JOB"; fp0="$FP"
  jobs_j6_preview "$js" 1 off "the job previewed under off"
  fp0="$(jobs_get "$(jobs_fact preview)" fingerprint)"
  jobs_m1j_vendor on
  jobs_vendor_says true "after the flip"
  jobs_j6_ok module_says_on_after_the_flip
  jobs_remember_wait

  # (d) the confirm of the preview made under off: the platform reads module 1 (on), the flag and the prices follow, the fingerprint is not the one the user saw: refused, nothing held
  jobs_scn confirm --api "$JOBS_API_A" --job "$js" --scheduled-in 3600 --expect refused:preview_stale
  jobs_need "J6 on: the confirm of the preview made under off"
  jobs_scn reserve --job "$js" --expect "reserve_rows=0,reserved=0,snapshot_units=0,balance_reserved=0"
  jobs_need "J6 on: the refused confirm held something"
  jobs_j6_ok a_preview_made_under_off_is_stale_at_the_confirm
  jobs_scn flag --expect "reachable=true,source=m1_describe,from_module1>=1,last_reachable=true,last_source=m1_describe"
  jobs_need "J6 on: the platform's flag"
  jobs_j6_ok the_flag_follows_module_1_and_says_whose_word_it_is

  # (e) previewed again: 2 per row at the vendor unit, a new fingerprint; the scheduled confirm reserves 2 per row and freezes the vendor unit into the job's snapshot
  jobs_j6_preview "$js" 2 on "on"
  [ "$(jobs_get "$(jobs_fact preview)" fingerprint)" != "$fp0" ] || die "J6 on: the preview under on has the fingerprint of the preview under off ($fp0): the price of a reachable unit is not part of it"
  jobs_j6_ok on_preview_is_2_per_row_at_the_vendor_unit
  jobs_scn confirm --api "$JOBS_API_A" --job "$js" --scheduled-in 3600
  jobs_need "J6 on: the scheduled confirm"
  f="$(jobs_fact confirm)"; pend2=$((PENDING * 2))
  [ "$(jobs_get "$f" status)" = scheduled ] && [ "$(jobs_get "$f" reserved)" = "$pend2" ] || die "J6 on: the scheduled confirm did not hold $pend2 credits as a scheduled job: $f"
  jobs_j6_reserve "$js" 2 on "on"
  jobs_j6_ok on_confirm_reserves_2_per_row_with_the_vendor_unit_frozen

  # (f) OFF again: module 1 says so, a new job is previewed at 1 per row and reserves 1 per row; the job confirmed under ON is NOT changed
  jobs_m1j_vendor off
  jobs_vendor_says false "after the second flip"
  jobs_j6_ok module_says_off_again
  jobs_remember_wait
  jobs_j6_job "off again"; jc="$JOB"
  jobs_j6_preview "$jc" 1 off "off again"
  jobs_scn flag --expect "reachable=false,source=m1_describe,from_module1>=2,last_reachable=false,last_source=m1_describe"
  jobs_need "J6 off again: the platform's flag"
  jobs_j6_ok off_again_preview_is_1_per_row
  jobs_scn confirm --api "$JOBS_API_A" --job "$jc" --scheduled-in 3600
  jobs_need "J6 off again: the scheduled confirm"
  f="$(jobs_fact confirm)"
  [ "$(jobs_get "$f" status)" = scheduled ] && [ "$(jobs_get "$f" reserved)" = "$PENDING" ] || die "J6 off again: the scheduled confirm did not hold $PENDING credits as a scheduled job: $f"
  jobs_j6_reserve "$jc" 1 off "off again"
  jobs_j6_ok off_again_confirm_reserves_1_per_row
  jobs_j6_reserve "$js" 2 on "the job confirmed under on, after the flip back"
  jobs_scn state --job "$js" --expect "status=scheduled,reserves=1,releases=0"
  jobs_need "J6 off again: the job confirmed under on"
  jobs_j6_ok a_job_confirmed_under_on_is_not_changed_by_the_later_off
  jobs_scn cancel --api "$JOBS_API_A" --job "$jc"; jobs_need "J6 off again: the cancel"
  jobs_scn reserve --job "$jc" --expect "reserved=$PENDING,released=$PENDING,remainder=0,release_rows=1"
  jobs_need "J6 off again: the release after the cancel"
  jobs_scn cancel --api "$JOBS_API_A" --job "$js"; jobs_need "J6 on: the cancel of the job confirmed under on"
  jobs_scn reserve --job "$js" --expect "reserved=$pend2,released=$pend2,remainder=0,release_rows=1,balance_reserved=0"
  jobs_need "J6 on: the release after the cancel"
  echo "  both scheduled jobs were cancelled and every credit they held is back (the job confirmed under on released its $pend2, the other its $PENDING)"

  # (g) module 1 is STOPPED: a preview says it was not read, at the rate of the flag it last stored (off, set by module 1); module 1 comes back: read again
  jobs_j6_job "module 1 stopped"; jd="$JOB"
  DC stop -t 30 m1j >/dev/null 2>&1 || die "J6: could not stop module 1 (service m1j)"
  f="$(jobs_probe_m1j)" && die "J6: module 1 still answers after it was stopped: $f"
  jobs_remember_wait
  jobs_scn preview --api "$JOBS_API_A" --job "$jd" --expect "known=0,unit_cost=1,credits=$PENDING,rate_unit!=m1_vendor"
  jobs_need "J6 stopped: the preview"
  jobs_scn flag --expect "reachable=false,source=m1_describe"; jobs_need "J6 stopped: the flag"
  jobs_j6_ok a_module_that_cannot_be_read_is_said_not_to_be_read
  echo "  module 1 is stopped: the preview says vendor_reachable_known = false, at 1 per row (the flag module 1 last set), and the flag is untouched"
  DC up -d --no-deps --wait --wait-timeout 240 m1j >/dev/null 2>&1 || die "J6: module 1 did not become healthy again"
  jobs_remember_wait
  jobs_scn preview --api "$JOBS_API_A" --job "$jd" --expect "known=1,unit_cost=1,credits=$PENDING"
  jobs_need "J6 back: the preview"
  jobs_j6_ok a_module_that_is_back_is_read_again
  echo "  module 1 is back: the next preview says vendor_reachable_known = true"
}

# ── J7: the per-user vendor opt-out (Phase 5 S6) ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# WHAT IT PROVES, from places that cannot agree by accident (the platform's API and engine, module 1's own results and describe, the ledger and price snapshot, and module 1's OWN vendor stand-in, which counts every
# request it gets): two customers run the same kind of list (addresses module 1 routes to its vendor stage) with module 1's vendor fallback ON and wired to the stand-in. The one who OPTED OUT (PUT /v1/settings
# before the job is created) holds 1 credit a row in a snapshot with no vendor unit, every one of module 1's results says it was made under the opt-out policy module 1 itself publishes, and the stand-in received
# NOT ONE request for the job. The one who did not (the paired control) holds 2 a row with the vendor unit, the stand-in received a request for every row, and every row is a vendor answer, charged. Without the control
# the zero would prove nothing (a vendor that cannot be reached also receives nothing).
JOBS_J7_ROWS="${JOBS_J7_ROWS:-24}"           # J7: a list of 24 lines, 2 malformed and 2 repeats: 20 pending rows, so 1 credit a row is 20 and 2 a row is 40
# the lines stage J7 must print, one each, as `J7 OK <name>` (jobs_j7_ok; jobs_j7_summary counts them)
JOBS_J7_OKS=(
  the_vendor_stand_in_is_wired_and_module_1_says_its_vendor_is_reachable
  opted_out_job_holds_1_credit_a_row_and_no_vendor_unit
  opted_out_job_ran_to_the_end_with_every_row_under_module_1s_opt_out_policy
  opted_out_job_reached_the_vendor_not_once
  opted_in_job_holds_2_credits_a_row_with_the_vendor_unit
  opted_in_job_is_not_under_the_opt_out_policy
  opted_in_job_reached_the_vendor_and_was_charged_for_every_answer
)
jobs_j7_ok() {
  echo "  J7 OK $1"
  echo "J7 OK $1" >> "$WORK/jobs-j7.log"
}

# jobs_m1j_vendor_stub: (re-)creates module 1 (service m1j) with its vendor fallback ON as jobs_m1j_vendor on does AND its vendor base URL pointing at the stand-in (http://zbstub:8080), waits until it is healthy and
# PROVES from `docker inspect` that the container got the base URL and the minted key (the key only as present and equal, never printed). The log of the container that goes is kept first, like J6's.
jobs_m1j_vendor_stub() {
  local cid env_out got_key
  [ -n "$JOBS_VENDOR" ] || die "jobs_m1j_vendor_stub: the stand-in vendor key was not minted (jobs_mint): module 1 would see no key and the vendor would stay unreachable"
  JOBS_M1J_GEN=$(( ${JOBS_M1J_GEN:-0} + 1 ))
  if [ -n "$(jobs_cid m1j)" ]; then
    DC logs --no-color m1j > "$WORK/jobs-m1j-before-switch-$JOBS_M1J_GEN.log" 2>&1 || die "could not keep the log of module 1 before it is re-created"
  fi
  ( export H_M1J_FALLBACK_MODE=enabled H_M1J_DPA_CONFIRMED=true H_M1J_DAILY_SPEND_CAP=100 H_M1J_VENDOR_KEY="$JOBS_VENDOR" H_M1J_VENDOR_BASE="http://zbstub:8080"
    DC up -d --no-deps --force-recreate --wait --wait-timeout 240 m1j ) > "$WORK/jobs-up-m1j.log" 2>&1 || { sed 's/^/     | /' "$WORK/jobs-up-m1j.log" | tail -20; die "module 1 (m1j) did not become healthy with its vendor fallback on and the stand-in as its vendor"; }
  cid="$(jobs_cid m1j)"; [ -n "$cid" ] || die "module 1 (m1j) has no container after it was re-created"
  env_out="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$cid" 2>/dev/null)"
  [ -n "$env_out" ] || die "could not read the environment of module 1's container"
  printf '%s\n' "$env_out" | grep -qx "TM_FALLBACK_MODE=enabled" || die "module 1's container does not have TM_FALLBACK_MODE=enabled"
  printf '%s\n' "$env_out" | grep -qx "TM_EXTERNAL_DPA_CONFIRMED=true" || die "module 1's container does not have TM_EXTERNAL_DPA_CONFIRMED=true"
  printf '%s\n' "$env_out" | grep -qx "TM_EXTERNAL_DAILY_SPEND_CAP=100" || die "module 1's container does not have TM_EXTERNAL_DAILY_SPEND_CAP=100"
  printf '%s\n' "$env_out" | grep -qx "TM_EXTERNAL_ZEROBOUNCE_BASE_URL=http://zbstub:8080" || die "module 1's container does not have TM_EXTERNAL_ZEROBOUNCE_BASE_URL=http://zbstub:8080: the vendor would be the real one, which the network cannot reach"
  got_key="$(printf '%s\n' "$env_out" | sed -n 's/^JOBS_VENDOR_VAR=//p')"
  [ -n "$got_key" ] && [ "$got_key" = "$JOBS_VENDOR" ] || die "module 1's key variable JOBS_VENDOR_VAR is not the minted stand-in key (it is ${#got_key} characters long)"
  got_key=""
  echo "  module 1 (m1j) was re-created with its vendor fallback ON and http://zbstub:8080 as its vendor (the stand-in key present, not shown)"
}

# jobs_j7_verify <label> <job>: the invariants of a finished job, every one printed and every one held, exactly as jobs_verify makes them, but kept apart from the evidence of J1-J4 (their counts are asserted by
# jobs_summary against fixed numbers): each name of JOBS_VERIFY_OKS exactly once and no other OK line
jobs_j7_verify() {   # jobs_j7_verify <label> <job> [normal|scheduled]: the path the job took (default normal: confirmed at once); a job confirmed with a start time takes the scheduled one, and verify is TOLD which
  local label="$1" job="$2" path="${3:-normal}" name c total
  jobs_scn verify --job "$job" --path "$path"
  jobs_need "$label: verify of job $job (path $path)"
  for name in "${JOBS_VERIFY_OKS[@]}"; do
    c="$(printf '%s\n' "$JOBS_OUT" | grep -cx "OK $name" || true)"
    [ "$c" = 1 ] || die "$label: the scenario program printed 'OK $name' $c time(s), want exactly once: the check did not run (or ran twice)"
  done
  total="$(printf '%s\n' "$JOBS_OUT" | grep -c '^OK ' || true)"
  [ "$total" = "${#JOBS_VERIFY_OKS[@]}" ] || die "$label: the scenario program printed $total OK line(s), want exactly ${#JOBS_VERIFY_OKS[@]}"
  echo "  $label: job $job holds ${#JOBS_VERIFY_OKS[@]} of ${#JOBS_VERIFY_OKS[@]} invariants (path $path)"
}

jobs_j7() {
  STAGE=jobs-optout; banner J7 "the per-user vendor opt-out: with module 1's vendor fallback ON and wired to its own stand-in, an opted-out customer's job holds 1 credit a row, runs under module 1's opt-out policy and reaches the vendor not once; an opted-in customer's job (the control) holds 2 a row and reaches it for every row"
  local f jo ji po pi t0 t1
  : > "$WORK/jobs-j7.log"
  DC up -d --no-deps --wait --wait-timeout 180 zbstub > "$WORK/jobs-up-zbstub.log" 2>&1 || { sed 's/^/     | /' "$WORK/jobs-up-zbstub.log" | tail -20; die "J7: the vendor stand-in (zbstub) did not become healthy"; }
  jobs_m1j_vendor_stub
  jobs_vendor_says true "J7: the stand-in is the vendor"
  jobs_remember_wait
  jobs_scn stub; jobs_need "J7: the vendor stand-in's counters"
  t0="$(jobs_get "$(jobs_fact stub)" total)"
  [ -n "$t0" ] || die "J7: the vendor stand-in's total is not readable: $(jobs_fact stub)"
  jobs_j7_ok the_vendor_stand_in_is_wired_and_module_1_says_its_vendor_is_reachable

  # (a) the customer who OPTED OUT: the same list, the setting stated before the job exists
  jobs_scn setup --api "$JOBS_API_A" --rows "$JOBS_J7_ROWS" --bad 2 --dup 2 --vendor-tag oo --optout
  jobs_need "J7 opted out: the setting, the list and the confirm"
  f="$(jobs_fact created)"; jo="$(jobs_get "$f" job)"; po="$(jobs_get "$f" pending)"
  [ -n "$jo" ] && [ "$po" = "$((JOBS_J7_ROWS - 4))" ] || die "J7 opted out: the 'created' fact has no job or $po pending rows, want $((JOBS_J7_ROWS - 4)): $f"
  jobs_scn reserve --job "$jo" --expect "reserve_rows=1,unit_cost=1,units=$po,reserved_credits=$po,snapshot_units=2,snapshot_vendor=0,rate_unit!=m1_vendor"
  jobs_need "J7 opted out: the reserve of job $jo"
  jobs_j7_ok opted_out_job_holds_1_credit_a_row_and_no_vendor_unit
  jobs_wait_terminal "$jo" 300
  jobs_j7_verify "J7 opted out" "$jo"
  jobs_scn policy --job "$jo" --expect "rows=$po,key_known=1,all_under_key=1,external_verified=0,provider_no_smtp=$po"
  jobs_need "J7 opted out: module 1's results of job $jo"
  jobs_j7_ok opted_out_job_ran_to_the_end_with_every_row_under_module_1s_opt_out_policy
  jobs_scn stub --expect "total=$t0"
  jobs_need "J7 opted out: the vendor stand-in's counters after the job"
  jobs_j7_ok opted_out_job_reached_the_vendor_not_once

  # (b) the CONTROL: the customer who did not opt out, the same kind of list, the same module 1, the same vendor
  jobs_scn setup --api "$JOBS_API_A" --rows "$JOBS_J7_ROWS" --bad 2 --dup 2 --vendor-tag oi
  jobs_need "J7 opted in: the list and the confirm"
  f="$(jobs_fact created)"; ji="$(jobs_get "$f" job)"; pi="$(jobs_get "$f" pending)"
  [ -n "$ji" ] && [ "$pi" = "$((JOBS_J7_ROWS - 4))" ] || die "J7 opted in: the 'created' fact has no job or $pi pending rows, want $((JOBS_J7_ROWS - 4)): $f"
  jobs_scn reserve --job "$ji" --expect "reserve_rows=1,unit_cost=2,units=$pi,reserved_credits=$((pi * 2)),snapshot_units=3,snapshot_vendor=2,rate_unit=m1_vendor"
  jobs_need "J7 opted in: the reserve of job $ji"
  jobs_j7_ok opted_in_job_holds_2_credits_a_row_with_the_vendor_unit
  jobs_wait_terminal "$ji" 300
  jobs_j7_verify "J7 opted in" "$ji"
  jobs_scn policy --job "$ji" --expect "rows=$pi,key_known=1,all_under_key=0,external_verified=$pi,provider_no_smtp=0"
  jobs_need "J7 opted in: module 1's results of job $ji"
  jobs_j7_ok opted_in_job_is_not_under_the_opt_out_policy
  jobs_scn reserve --job "$ji" --expect "charged=$((pi * 2))"
  jobs_need "J7 opted in: the vendor answers were charged"
  jobs_scn stub; jobs_need "J7 opted in: the vendor stand-in's counters after the job"
  t1="$(jobs_get "$(jobs_fact stub)" total)"
  [ -n "$t1" ] && [ "$t1" -ge "$((t0 + pi))" ] || die "J7 opted in: the vendor stand-in received $((t1 - t0)) request(s) for $pi rows: the vendor is not reached by an opted-in job, so the zero of the opted-out job proves nothing"
  jobs_j7_ok opted_in_job_reached_the_vendor_and_was_charged_for_every_answer
  echo "  the stand-in received $((t1 - t0)) request(s) in all: none for the $po rows of the opted-out job, $((t1 - t0)) for the $pi rows of the opted-in job"
}

# jobs_j7_summary: the J7 evidence: every name of JOBS_J7_OKS printed exactly once and nothing else, by the lines jobs_j7_ok kept
jobs_j7_summary() {
  local name c total
  [ -s "$WORK/jobs-j7.log" ] || die "no J7 line was kept: stage J7 proved nothing (it did not run, or it printed no assertion)"
  for name in "${JOBS_J7_OKS[@]}"; do
    c="$(grep -cx "J7 OK $name" "$WORK/jobs-j7.log" || true)"
    [ "$c" = 1 ] || die "J7 printed 'J7 OK $name' $c time(s), want exactly once: the assertion did not run (or ran twice)"
  done
  total="$(grep -c '^J7 OK ' "$WORK/jobs-j7.log" || true)"
  [ "$total" = "${#JOBS_J7_OKS[@]}" ] || die "J7 printed $total 'J7 OK' line(s), want exactly ${#JOBS_J7_OKS[@]}: it printed an assertion this stage does not know"
  echo "  J7: ${#JOBS_J7_OKS[@]} of ${#JOBS_J7_OKS[@]} assertions held (the per-user vendor opt-out: an opted-out job holds 1 a row and never reaches the vendor, the opted-in control holds 2 and reaches it)"
}

# ── J8: a cancel of a big job (Phase 8, chunk A1) ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# WHAT IT PROVES. A verification job of JOBS_J8_ROWS distinct addresses (100000: the longest list the job API takes) is created, previewed, confirmed and started through the platform's HTTP API, and its user CANCELS it
# as soon as module 1 holds it and has settled a row. The scenario program (tests/harness/jobscenario/bigcancel.go, command bigcancel) measures the seconds from the cancel request until the platform job is
# `cancelled` and asserts the target of the dial PLATFORM_CANCEL_TARGET_SECONDS: the program reads the dial's DEFAULT from internal/config (this stage names no number of its own, and the instances run with the
# default). A cancel of 10240 rows ended in seconds and one of 50000 or 100000 stayed `cancelling` for a quarter of an hour with nothing recorded; this stage is the proof that it no longer does, and, when it does,
# the evidence of where the time goes: the samples (every five seconds: the job's status and results, module 1's own totals and how long they took to read, one page of the platform's results and how long it took),
# module 1's cancel route called by hand once the window has passed, the engine's own slow-step lines for the job and the tails of the two logs. The books are then checked against module 1's own report (every row
# one result, the reserve closed and released once, charges only for rows module 1 settled, the drift views empty).
# THE DATABASE'S OWN TRUTH (a cancel that stuck with rows neither cancelled nor settled): the scenario program reads module 1's work items of the job by status (with their locks), the job's cancelled_at, the sessions and
# locks of the database and the claim's plan every 15 seconds (the facts bigcancel_db) and module 1's raw status body at the end; on a failure the stage reads the work items, the job and the sessions once more itself
# (jobs_j8_dbtruth) after the program has exited.
# THE TIMELINE OF THE CANCEL CALLS, on EVERY run (jobs_j8_timeline): module 1's log lines that start with `cancel:` (its one line per cancel call and its slow chunk and slow acquire lines) or hold `cancel-sweep:`, each
# prefixed `J8 m1 |`, read since the stage began, and the engine's lines for the job (the slow steps with their phases and the debug lines of the steps that were not slow: a Cancel call that returned or did not answer,
# the observe walk, the listing's walk), each prefixed `J8 engine |`, with their times: a green run still shows how long each Cancel call took, and where.
# The numbers to read: the `{"fact":"bigcancel",...}` line (cancel_to_cancelled_s, cancel_to_cancelled_db_s, cancelling_to_completing_db_s, module1_cancel_route_s, max_results_page_ms) and, in the evidence,
# the lines `a job step took longer than the slow-step limit` (their `phases` say how long the cancel call, module 1's listing and the recording of the pages took).
JOBS_J8_ROWS="${JOBS_J8_ROWS:-100000}"       # J8: a list of this many lines (20 malformed and 20 repeats among them)
# the lines stage J8 must print, one each, as `J8 OK <name>` (the scenario program prints `OK <name>` for each: tests/harness/jobscenario/bigcancel.go, bigCancelOKs; the selftest holds the two lists equal)
JOBS_J8_OKS=(
  cancel_reached_cancelled_within_the_target
  job_cancelled_with_its_dates
  every_row_has_one_result_and_results_equal_rows
  one_charge_per_item
  charges_equal_results_with_a_unit
  charges_only_for_rows_module_1_settled
  settlement_drift_empty
  balance_drift_empty
  reserve_closed
  one_release_per_reserve
  module_report_covers_the_pending_rows
  module_report_equals_results
  module_totals_settled_plus_cancelled_equal_submitted
  module_holds_the_job_once
  events_legal_and_once_each
  cancel_slow_event_only_when_past_the_target
  proof_not_vacuous
  control_checks_detect_corruption
)

# jobs_j8_evidence <job> [full|slow] [module 1's id of the job]: what the platform's instance logged for the job: always the engine's slow-step lines (a step over five seconds, with where its time went) and how many
# there were; with `full` (the stage failed) also the last 150 lines that mention the job, the last 80 lines of module 1 and the database's own truth about module 1's work items of the job (jobs_j8_dbtruth). The job's
# id and the engine's own words are in these lines; no token, key or address is.
jobs_j8_evidence() {
  local job="$1" mode="${2:-full}" ref="${3:-}" lines n
  if [ -z "$job" ]; then echo "  J8 evidence: the scenario program printed no job id (the job was never created): there is no engine line to read"; return 0; fi
  lines="$(DC logs --no-color jobs-a 2>&1 | grep -F "\"job\":\"$job\"" || true)"
  n="$(printf '%s\n' "$lines" | grep -cF 'a job step took longer than the slow-step limit' || true)"
  echo "  ---- J8 evidence: $n engine step(s) of job $job took longer than the slow-step limit (jobs-a's log; the last 40, each with its phases) ----"
  printf '%s\n' "$lines" | grep -F 'a job step took longer than the slow-step limit' | tail -40 | cut -c1-1000 | sed 's/^/     | /'
  if [ "$mode" = full ]; then
    echo "  ---- J8 evidence: the last 150 lines of jobs-a that mention job $job ----"
    printf '%s\n' "$lines" | tail -150 | cut -c1-700 | sed 's/^/     | /'
    echo "  ---- J8 evidence: the last 80 lines of module 1 (m1j) ----"
    DC logs --no-color --tail 80 m1j 2>&1 | cut -c1-500 | sed 's/^/     | /'
    jobs_j8_dbtruth "$ref"
  fi
}

# jobs_j8_dbtruth <module 1's id of the job>: module 1's work items of the job as the DATABASE has them, read by the stage itself (the superuser of the postgres container) once the scenario program has exited, so that it shows
# what is still held when nothing of ours is running: the items by status (how many hold a lock, when the oldest and newest were locked, the earliest and latest not_before, the highest attempt, who holds them), the
# job's cancelled_at against now(), and every session of the database that is not idle (a long transaction, an idle-in-transaction session, a session waiting for a lock), with the number of locks not granted.
# The scenario program reads the same things every 15 seconds while it waits (bigcancel_db.go, the facts bigcancel_db); this is the last look, from outside it. Read-only. The id is checked to be a uuid first.
jobs_j8_dbtruth() {
  local ref="$1"
  case "$ref" in
    [0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;;
    *) echo "  J8 evidence: the scenario program printed no module 1 job id (the job never reached running): there is no work item to read"; return 0;;
  esac
  echo "  ---- J8 evidence: module 1's work items of its job $ref by status, read by the stage after the scenario program ended (status | n | locked | oldest lock | newest lock | earliest not_before | latest not_before | max attempt | held by) ----"
  jobs_psql_su "select status, count(*), count(*) filter (where locked_by is not null), coalesce(min(locked_at)::text,'-'), coalesce(max(locked_at)::text,'-'), coalesce(min(not_before)::text,'-'), coalesce(max(not_before)::text,'-'), coalesce(max(attempt),0), coalesce(string_agg(distinct locked_by, ',') filter (where locked_by is not null),'-') from verify.work_items where job_id = '$ref'::uuid group by status order by 1" 2>&1 | cut -c1-400 | sed 's/^/     | /'
  echo "  ---- J8 evidence: the job's cancelled_at against now() (cancelled_at | now | total_count | settled_count) ----"
  jobs_psql_su "select coalesce(cancelled_at::text,'-'), now()::text, total_count, settled_count from verify.jobs where id = '$ref'::uuid" 2>&1 | cut -c1-300 | sed 's/^/     | /'
  echo "  ---- J8 evidence: the sessions of the database (state | wait event | n | oldest open transaction | idle for | a query) and the locks not granted ----"
  jobs_psql_su "select coalesce(state,'-'), coalesce(wait_event_type,'-') || '/' || coalesce(wait_event,'-'), count(*), coalesce(max(now() - xact_start)::text,'-'), coalesce(max(now() - state_change)::text,'-'), replace(left(coalesce(min(query),'-'),120), chr(10), ' ') from pg_stat_activity where datname = current_database() and pid <> pg_backend_pid() group by 1, 2 order by 3 desc" 2>&1 | cut -c1-400 | sed 's/^/     | /'
  jobs_psql_su "select 'locks not granted: ' || count(*) from pg_locks where not granted" 2>&1 | sed 's/^/     | /'
}

# jobs_j8_timeline <job> [module 1's id of the job]: ON EVERY RUN, green or red, the timeline of the cancel as the two logs tell it (Phase 8 A1, round 3: one cancel call of module 1 took 45 s inside the engine's single cancelling
# step and the run was green with no margin: a green run must still show every Cancel call).
#   (1) every line of module 1's log since this stage began that starts with `cancel:` (module 1's one line per cancel call, its `slow chunk` and `slow acquire` lines) or that contains `cancel-sweep:` (its maintenance
#       pass), each prefixed `J8 m1 |`. The log is read with `docker compose logs --since <the stage's start>` (JOBS_J8_SINCE, the host's clock in UTC, set by jobs_j8): the container the stage re-created for J8, not an older one.
#   (2) the engine's own lines for THIS job, each prefixed `J8 engine |`, with their timestamps (the platform logs JSON with a `time`): every step that took longer than five seconds (its `phases` line: the module's cancel
#       call, its listing, the recording of the pages, each with its seconds), and, because the engine logs only slow steps at the info level, the debug lines that show the steps that were not slow: `module 1 answered the
#       cancel` (a Cancel call that returned, with the outcome), `the module cannot answer` (one that did not: the reason), `a job step was cut off`, `the observe walk ended` (pages, items, the module's part and the store's part)
#       and `module 1 results walk ended` (the listing's own pages and its slowest page; it names the module's id of the job, not the platform's). The last 300 lines at most.
# Nothing here decides anything: it prints, and a run with no such line (module 1 older than the per-call line, an instance not at the debug level) says it found none.
jobs_j8_timeline() {
  local job="$1" ref="${2:-}" m1 eng n
  m1="$(DC logs --no-color --since "$JOBS_J8_SINCE" m1j 2>&1 | grep -E '(^|[ |])cancel: |cancel-sweep:' || true)"
  n="$(printf '%s\n' "$m1" | grep -c . || true)"
  echo "  ---- J8 timeline: $n line(s) of module 1's log since $JOBS_J8_SINCE that start with 'cancel:' or hold 'cancel-sweep:' ----"
  [ -z "$m1" ] || printf '%s\n' "$m1" | cut -c1-700 | sed -E 's/^[A-Za-z0-9_.-]+ +\| //; s/^/J8 m1 | /'
  if [ -z "$job" ]; then echo "  J8 timeline: the scenario program printed no job id: there is no engine line to read"; return 0; fi
  eng="$(DC logs --no-color --since "$JOBS_J8_SINCE" jobs-a 2>&1 | grep -E "\"job\":\"$job\"${ref:+|\"module_job\":\"$ref\"}" | grep -E 'a job step took longer than the slow-step limit|module 1 answered the cancel|the module cannot answer|a job step was cut off|the observe walk ended|module 1 results walk ended' | tail -300 || true)"
  n="$(printf '%s\n' "$eng" | grep -c . || true)"
  echo "  ---- J8 timeline: $n engine line(s) of jobs-a for job $job (slow steps with their phases, and the debug lines of the steps that were not slow) ----"
  [ -z "$eng" ] || printf '%s\n' "$eng" | cut -c1-1000 | sed -E 's/^[A-Za-z0-9_.-]+ +\| //; s/^/J8 engine | /'
}

jobs_j8() {
  STAGE=jobs-bigcancel; banner J8 "a cancel of a big job: a verification job of $JOBS_J8_ROWS lines is cancelled by its user as soon as module 1 holds it; the platform job must be cancelled within the target of PLATFORM_CANCEL_TARGET_SECONDS (its default), the books must close, and where the time goes is measured"
  local f job ref name c total
  JOBS_J8_SINCE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"                       # the start of this stage, for the timeline of the logs (jobs_j8_timeline): module 1 is re-created below, so its log begins here
  : > "$WORK/jobs-j8.log"
  DC stop -t 10 jobs-b >/dev/null 2>&1 || true                          # ONE instance: the one that serves the requests is the one whose engine and log are read
  jobs_up jobs-a ""
  jobs_m1j_vendor off                                                    # module 1 as stages J1 to J4 ran it: J7 left its vendor fallback ON and wired to the stand-in, and a list of NXDOMAIN names must not reach it
  jobs_scn bigcancel --api "$JOBS_API_A" --rows "$JOBS_J8_ROWS"
  f="$(jobs_fact created)"; job="$(jobs_get "$f" job)"
  ref="$(jobs_get "$(printf '%s\n' "$JOBS_OUT" | grep -m1 '"phase":"start"' || true)" module_ref)"      # module 1's own id of the job (verify.jobs.id), once the engine has started it
  jobs_j8_timeline "$job" "$ref"                                         # on EVERY run, green or red: module 1's cancel lines and the engine's step lines for the job
  if [ "$JOBS_RC" != 0 ]; then
    jobs_j8_evidence "$job" full "$ref"
    die "J8: the cancel of a job of $JOBS_J8_ROWS rows: the scenario program exited $JOBS_RC (its reason, the evidence and every sample are above)"
  fi
  for name in "${JOBS_J8_OKS[@]}"; do
    c="$(printf '%s\n' "$JOBS_OUT" | grep -cx "OK $name" || true)"
    [ "$c" = 1 ] || die "J8: the scenario program printed 'OK $name' $c time(s), want exactly once: the check did not run (or ran twice)"
    jobs_j8_ok "$name"
  done
  total="$(printf '%s\n' "$JOBS_OUT" | grep -c '^OK ' || true)"
  [ "$total" = "${#JOBS_J8_OKS[@]}" ] || die "J8: the scenario program printed $total OK line(s), want exactly ${#JOBS_J8_OKS[@]}: it printed a line this stage does not know"
  f="$(jobs_fact bigcancel)"
  [ -n "$f" ] || die "J8: the scenario program printed no summary line (the fact bigcancel)"
  echo "  J8: job $job of $JOBS_J8_ROWS lines was cancelled $(jobs_get "$f" cancel_to_cancelled_s) s after the request (the database says $(jobs_get "$f" cancel_to_cancelled_db_s) s; target $(jobs_get "$f" target_s) s): cancelling to completing $(jobs_get "$f" cancelling_to_completing_db_s) s, completing to cancelled $(jobs_get "$f" completing_to_cancelled_db_s) s; module 1 ended: $(jobs_get "$f" module1_final); $(jobs_get "$f" charged) charge row(s); slowest results page $(jobs_get "$f" max_results_page_ms) ms, slowest read of module 1's status $(jobs_get "$f" max_module1_status_ms) ms"
  jobs_j8_evidence "$job" slow
}

# jobs_j8_ok <name>: one assertion of J8 held: its line is printed and kept (jobs_j8_summary counts them).
jobs_j8_ok() {
  echo "  J8 OK $1"
  echo "J8 OK $1" >> "$WORK/jobs-j8.log"
}

# jobs_j8_summary: the J8 evidence: every name of JOBS_J8_OKS printed exactly once and nothing else, by the lines jobs_j8_ok kept
jobs_j8_summary() {
  local name c total
  [ -s "$WORK/jobs-j8.log" ] || die "no J8 line was kept: stage J8 proved nothing (it did not run, or it printed no assertion)"
  for name in "${JOBS_J8_OKS[@]}"; do
    c="$(grep -cx "J8 OK $name" "$WORK/jobs-j8.log" || true)"
    [ "$c" = 1 ] || die "J8 printed 'J8 OK $name' $c time(s), want exactly once: the assertion did not run (or ran twice)"
  done
  total="$(grep -c '^J8 OK ' "$WORK/jobs-j8.log" || true)"
  [ "$total" = "${#JOBS_J8_OKS[@]}" ] || die "J8 printed $total 'J8 OK' line(s), want exactly ${#JOBS_J8_OKS[@]}: it printed an assertion this stage does not know"
  echo "  J8: ${#JOBS_J8_OKS[@]} of ${#JOBS_J8_OKS[@]} assertions held (a cancel of a job of $JOBS_J8_ROWS lines reached cancelled within the target, and the books closed)"
}

# ── J9: the panic switch and the kill switch, module 1 (Phase 8, chunk B1) ─────────────────────────────────────────────────────────────────────────────────────────────
# WHAT IT PROVES. The platform has ONE panic switch and a kill switch per module (POST /v1/admin/switches/{panic|kill_m1|kill_m2|kill_m3}/engage and /release): engaged, they halt NEW work in the module losslessly (module 1: its
# live dial frontdoor_mode becomes accept_and_defer, bulk work is still accepted and stored, the drainer leases nothing new and the items it had leased finish and settle once), the job engine stops feeding a halted
# module and Confirm is refused 503 platform_halted; released, the module is put back and the job goes on. Three rounds, each a verification job of JOBS_J9_ROWS lines, thrown in the MIDDLE of it by an administrator through the REAL admin
# API (the scenario program's admin-new: a user, a platform.admins row and a live session row written by the harness's superuser, the token minted from the run's JWT secret with aal2 and that session):
#   panic    the panic is engaged; the platform says module 1 is halted and CONVERGED (the dial the platform read back from module 1 is the halting one) and module 1's OWN dial and its own job status (processing_paused) say so;
#            the in-flight work finishes and the platform records it (its results equal module 1's settled count); module 1 still holds pending rows (the halt landed mid-job); for JOBS_J9_WINDOW seconds NOTHING moves at module 1
#            (settled, cancelled, pending) nor in the platform (results, charges) while the job stays running; a confirm of a draft is refused 503 platform_halted and holds nothing; a repeat of the switch is a 409 conflict;
#            the release puts module 1 back (its own dial says serving) and it settles again; the job completes and verify holds (the 18 invariants: nothing lost, nothing twice, one charge per item, the reserve closed, drift views
#            empty); the draft confirms and completes after the release.
#   kill     the same for kill_m1; and first a CONTROL: the kill switch of ANOTHER module (kill_m2) is engaged and module 1 keeps settling (the switches say module 1 is not halted) while the very instrument that proves a halt
#            (halt-hold) FAILS on it, for its reason, then it is released: so the zero movement of the halted rounds is the switch's and not an idle module's.
#   restart  the panic again, and with it engaged module 1 is stopped and started, the platform instance is SIGKILLed and re-created: the halt still holds (module 1 still says accept_and_defer; the platform, read again from
#            the database, still says halted and converged) and nothing moves for the window; a dial changed BY HAND at module 1 (set back to serving) is put back by the platform's reconcile loop; a job scheduled
#            to start while the panic is on, and due long before it is released, is NOT started (it stays scheduled, nothing handed to module 1), and starts and completes once the switch is released.
# Every assertion prints `J9 OK <round> <name>` (JOBS_J9_*; jobs_j9_summary counts them: each exactly once, none unknown). The jobs of this stage are verified by the same 18 invariants as J7's (jobs_j7_verify) but kept out of
# the fixed counts of J1-J4. The platform instances are given the 2-second reconcile of the switches (docker-compose.jobs.yml).
JOBS_J9_ROWS="${JOBS_J9_ROWS:-5000}"           # J9: the list of the job the switch is thrown in the middle of (module 1 must still hold pending rows when the halt has taken: the stage is red, naming this, when it does not)
JOBS_J9_WINDOW="${JOBS_J9_WINDOW:-30}"         # J9: seconds the counters must not move
JOBS_J9_WHEN="${JOBS_J9_WHEN:-20}"             # J9: the switch is thrown when the platform has recorded this many results of module 1 for the job
JOBS_J9_ROUNDS=(panic kill restart)
# the assertions of every round, and the ones that belong to one round (<round>:<name>); jobs_j9_expected lists every `<round> <name>` the stage must print once
JOBS_J9_COMMON=(
  switch_engaged_and_module_1_converged
  module_1_itself_says_it_is_halted
  in_flight_work_finished_and_the_platform_reported_it
  the_halt_landed_in_the_middle_of_the_job
  nothing_moves_at_module_1_while_halted
  release_puts_module_1_back_and_it_works_again
  job_completed_once_with_nothing_lost
)
JOBS_J9_EXTRA=(
  panic:the_switches_are_idle_at_the_start
  panic:a_confirm_is_refused_while_halted_and_accepted_after_the_release
  panic:a_repeat_of_a_switch_is_a_conflict
  kill:a_kill_switch_of_another_module_halts_nothing_here
  kill:the_hold_instrument_fails_on_a_module_that_is_working
  restart:the_halt_holds_after_module_1_and_the_platform_restarted
  restart:the_loop_puts_back_a_dial_changed_by_hand
  restart:a_due_scheduled_job_is_not_started_while_halted
)
JOBS_ADMIN=""; JOBS_ADMIN_SESSION=""; JOBS_ADM_ARGS=()

jobs_j9_expected() {
  local r p e
  for r in "${JOBS_J9_ROUNDS[@]}"; do
    for p in "${JOBS_J9_COMMON[@]}"; do echo "$r $p"; done
    for e in "${JOBS_J9_EXTRA[@]}"; do
      if [ "${e%%:*}" = "$r" ]; then echo "$r ${e#*:}"; fi
    done
  done
}

# jobs_j9_ok <round> <name>: one assertion of J9 held: its line is printed and kept (jobs_j9_summary counts them).
jobs_j9_ok() {
  echo "  J9 OK $1 $2"
  echo "J9 OK $1 $2" >> "$WORK/jobs-j9.log"
}

# jobs_admin_new: an administrator the platform's admin routes accept (the scenario program's admin-new); sets JOBS_ADMIN, JOBS_ADMIN_SESSION and JOBS_ADM_ARGS, the arguments every admin command takes. The access token is
# minted by each command from the run's JWT secret and is never printed. Shared with the senders' stage SJ-P (send-stage.sh).
jobs_admin_new() {
  local f
  jobs_scn admin-new
  jobs_need "making the administrator of the switch proofs"
  f="$(jobs_fact admin)"; JOBS_ADMIN="$(jobs_get "$f" admin)"; JOBS_ADMIN_SESSION="$(jobs_get "$f" session)"
  [ -n "$JOBS_ADMIN" ] && [ -n "$JOBS_ADMIN_SESSION" ] || die "the scenario program's 'admin' fact has no administrator or no session: $f"
  JOBS_ADM_ARGS=(--api "$JOBS_API_A" --admin "$JOBS_ADMIN" --session "$JOBS_ADMIN_SESSION")
  echo "  the stage's administrator is $JOBS_ADMIN, with a live session ($JOBS_ADMIN_SESSION): every switch below is thrown through the platform's admin API as that administrator"
}

# jobs_sw <switch name> <engage|release> [more flags of the scenario program's `switch`]: the REAL route, as the administrator; the answer must be what the flags say (200 by default)
jobs_sw() {
  local name="$1" action="$2"
  shift 2
  jobs_scn switch "${JOBS_ADM_ARGS[@]}" --name "$name" --action "$action" --reason "harness B1: $action $name ($STAGE)" "$@"
  jobs_need "the $action of the switch $name"
}

# jobs_j9_round <round> <the switch the round engages> <the control's switch, or -> <1 when the round restarts module 1 and the platform>
jobs_j9_round() {
  local round="$1" sw="$2" ctl="$3" restart="$4" draft="" dj="" sched="" t2=0 f job pend secs when=()
  STAGE="jobs-panic-$round"
  banner "J9 $round" "a job of $JOBS_J9_ROWS lines runs at module 1; $sw is engaged in the middle of it through the admin API: module 1 halts losslessly (nothing moves for $JOBS_J9_WINDOW s, what was in flight is finished and reported), then the release resumes it and the books close"
  # what must exist BEFORE the switch is thrown
  if [ "$round" = panic ]; then
    jobs_scn switches "${JOBS_ADM_ARGS[@]}" --expect "panic=0,kill_m1=0,kill_m2=0,kill_m3=0,m1_halted=0,m1_converged=1"
    jobs_need "J9 panic: the switches at the start (none engaged, module 1 not halted)"
    jobs_j9_ok panic the_switches_are_idle_at_the_start
    jobs_create "$JOBS_API_A" 40 0 0; draft="$JOB"                      # a draft, previewed: its confirm is refused while the module is halted and accepted after
    echo "  a draft of 40 lines (job $draft) is previewed and left: its confirm is tried while the panic is on"
  fi
  if [ "$round" = restart ]; then
    jobs_scn setup --api "$JOBS_API_A" --rows 40 --bad 2 --dup 2 --scheduled-in 70
    jobs_need "J9 restart: the job scheduled to start in 70 s"
    f="$(jobs_fact created)"; sched="$(jobs_get "$f" job)"; t2=$SECONDS
    [ -n "$sched" ] && [ "$(jobs_get "$(jobs_fact confirm)" status)" = scheduled ] || die "J9 restart: the job scheduled for 70 s ahead is not a scheduled job: $(jobs_fact confirm)"
    echo "  job $sched is scheduled to start 70 s from now: it will be DUE while the panic is on"
  fi
  jobs_scn setup --api "$JOBS_API_A" --rows "$JOBS_J9_ROWS" --bad 6 --dup 6
  jobs_need "J9 $round: the job the switch is thrown in the middle of"
  f="$(jobs_fact created)"; job="$(jobs_get "$f" job)"; pend="$(jobs_get "$f" pending)"
  [ -n "$job" ] && [ "$pend" = "$((JOBS_J9_ROWS - 12))" ] || die "J9 $round: the job has $pend pending rows, want $((JOBS_J9_ROWS - 12)): $f"
  [ "$(jobs_get "$(jobs_fact confirm)" outcome)" = ok ] || die "J9 $round: the confirm was not accepted: $(jobs_fact confirm)"
  echo "  job $job of $JOBS_J9_ROWS lines ($pend pending) is confirmed; the switch is thrown when the platform has recorded $JOBS_J9_WHEN results of module 1"
  when=(--when-job "$job" --when-results "$JOBS_J9_WHEN")

  # the control of the kill round: the kill switch of ANOTHER module halts nothing here
  if [ "$ctl" != - ]; then
    jobs_sw "$ctl" engage ${when[@]+"${when[@]}"}
    jobs_scn switches "${JOBS_ADM_ARGS[@]}" --expect "$ctl=1,panic=0,kill_m1=0,m1_halted=0"
    jobs_need "J9 $round control: the switches while only $ctl is engaged (module 1 is not halted)"
    jobs_scn halt-grow --job "$job" --field m1_settled --by 20 --timeout 60
    jobs_need "J9 $round control: module 1 must keep settling while $ctl is engaged"
    echo "  $ctl is engaged and module 1 is NOT halted: it kept settling ($(jobs_fact halt_grew | cut -c1-200))"
    jobs_expect_fail "J9 $round control: the instrument that proves a halt reports a module that is working" "FAIL halt_holds" halt-hold --job "$job" --seconds 6 --every-ms 1000
    jobs_sw "$ctl" release
    jobs_j9_ok "$round" a_kill_switch_of_another_module_halts_nothing_here
    jobs_j9_ok "$round" the_hold_instrument_fails_on_a_module_that_is_working
    when=()                                                              # past the middle already: the switch of this round is thrown at once
  fi

  # the switch of the round: thrown, converged, and module 1 itself says so
  jobs_sw "$sw" engage ${when[@]+"${when[@]}"}
  jobs_scn switch-wait "${JOBS_ADM_ARGS[@]}" --module m1 --halted true --timeout 60
  jobs_need "J9 $round: the platform did not report module 1 halted and converged"
  secs="$(jobs_get "$(jobs_fact switch_waited)" seconds)"
  [ "${secs%%.*}" -le 30 ] || die "J9 $round: module 1 took $secs s to converge on the halt (at most 30 s are allowed: the reconcile is every 2 s)"
  echo "  the platform says module 1 is halted and converged $secs s after the answer to the switch: $(jobs_fact switch_waited | cut -c1-240)"
  jobs_j9_ok "$round" switch_engaged_and_module_1_converged
  jobs_scn module-dial --module m1 --expect accept_and_defer
  jobs_need "J9 $round: module 1's OWN dial is not the halting one"
  jobs_scn halt-state --job "$job" --expect "m1_known=1,m1_paused=1"
  jobs_need "J9 $round: module 1's own job status does not say its processing is paused"
  jobs_j9_ok "$round" module_1_itself_says_it_is_halted
  jobs_scn halt-quiet --job "$job" --for-s 8 --timeout 120 --expect "status=running,results_module=@m1_done,m1_cancelled=0"
  jobs_need "J9 $round: the in-flight work did not finish and get reported (module 1's settled count and the platform's results must agree and stand still)"
  echo "  the in-flight work is finished and the platform has reported all of it: $(jobs_get "$(jobs_fact halt_quiet)" fields)"
  jobs_j9_ok "$round" in_flight_work_finished_and_the_platform_reported_it
  jobs_scn halt-state --job "$job" --expect "status=running,m1_pending>0,m1_complete=0,results_module<@pending,finished=0,releases=0,results_invented=0"
  jobs_need "J9 $round: the halt did not land in the middle of the job (module 1 holds no pending row, or the job has moved: raise JOBS_J9_ROWS)"
  jobs_j9_ok "$round" the_halt_landed_in_the_middle_of_the_job

  if [ "$round" = panic ]; then
    # the user-facing half: a confirm is refused while the module is halted, nothing held; a repeat of the switch is a conflict
    jobs_scn confirm --api "$JOBS_API_A" --job "$draft" --expect refused:platform_halted
    jobs_need "J9 panic: the confirm of a draft while module 1 is halted must be refused platform_halted"
    [ "$(jobs_get "$(jobs_fact confirm)" status)" = 503 ] || die "J9 panic: the refused confirm was answered $(jobs_get "$(jobs_fact confirm)" status), want 503: $(jobs_fact confirm)"
    jobs_scn state --job "$draft" --expect "status=previewed,confirmed=0,reserves=0,balance_reserved=0"
    jobs_need "J9 panic: the refused confirm held something"
    echo "  the confirm of the draft was refused 503 platform_halted and nothing was held for it"
    jobs_sw "$sw" engage --expect-status 409 --expect-code conflict
  fi

  if [ "$restart" = 1 ]; then
    echo "  module 1 (m1j) is stopped and started again, then the platform instance is SIGKILLed and re-created, with the panic engaged"
    DC stop -t 30 m1j >/dev/null 2>&1 || die "J9 $round: could not stop module 1 (service m1j)"
    DC up -d --no-deps --wait --wait-timeout 240 m1j >/dev/null 2>&1 || die "J9 $round: module 1 did not become healthy again"
    jobs_scn module-dial --module m1 --expect accept_and_defer --wait 90
    jobs_need "J9 $round: module 1's own dial after its restart is not the halting one (module 1 keeps its overrides across a restart, and the platform's loop puts it back if it does not)"
    echo "  module 1 is back and its own dial says $(jobs_get "$(jobs_fact module_dial)" value) ($(jobs_get "$(jobs_fact module_dial)" seconds) s of waiting for it)"
    docker kill -s KILL "$(jobs_cid jobs-a)" >/dev/null 2>&1 || die "J9 $round: could not SIGKILL the platform instance jobs-a"
    jobs_up jobs-a ""
    jobs_scn switch-wait "${JOBS_ADM_ARGS[@]}" --module m1 --halted true --timeout 90
    jobs_need "J9 $round: the re-created platform instance does not say module 1 is halted and converged (the switch is in the database)"
    echo "  the re-created instance reads the switch from the database and says module 1 is halted and converged: $(jobs_fact switch_waited | cut -c1-240)"
    # a dial changed BY HAND at module 1 while the panic is engaged: the loop puts it back
    jobs_scn module-dial --module m1 --set serving
    jobs_need "J9 $round: the hand edit of module 1's dial"
    jobs_scn module-dial --module m1 --expect accept_and_defer --wait 40
    jobs_need "J9 $round: the platform did not put the dial back within 40 s of a hand edit"
    echo "  module 1's dial was set to serving by hand and the platform put it back to accept_and_defer in $(jobs_get "$(jobs_fact module_dial)" seconds) s"
    jobs_j9_ok "$round" the_loop_puts_back_a_dial_changed_by_hand
    jobs_scn halt-quiet --job "$job" --for-s 8 --timeout 120 --expect "status=running,results_module=@m1_done,m1_cancelled=0"
    jobs_need "J9 $round: after the restarts and the hand edit the in-flight work did not finish and get reported"
    jobs_scn halt-state --job "$job" --expect "status=running,m1_pending>0,m1_complete=0,m1_paused=1,finished=0,releases=0,results_invented=0"
    jobs_need "J9 $round: after the restarts the job is not in the middle of its run, held (raise JOBS_J9_ROWS)"
  fi

  # THE HALT: nothing moves, at module 1 or in the platform, for the whole window
  jobs_scn halt-hold --job "$job" --seconds "$JOBS_J9_WINDOW" --every-ms 2000 --expect "status=running,m1_paused=1,results_invented=0,finished=0,releases=0"
  jobs_need "J9 $round: module 1 or the platform moved while the switch was engaged"
  f="$(jobs_fact hold)"
  echo "  for $(jobs_get "$f" seconds) s ($(jobs_get "$f" polls) reads) NOTHING moved at module 1 or in the platform, and the job stayed running: $(jobs_get "$f" fields)"
  jobs_j9_ok "$round" nothing_moves_at_module_1_while_halted
  if [ "$restart" = 1 ]; then jobs_j9_ok "$round" the_halt_holds_after_module_1_and_the_platform_restarted; fi

  if [ "$round" = restart ]; then
    # the scheduled job was due long ago (70 s) and the module is halted: it must not have started
    secs=$((95 - (SECONDS - t2))); if [ "$secs" -gt 0 ]; then sleep "$secs"; fi
    jobs_scn state --job "$sched" --expect "status=scheduled,started=0,stamped=0,module_jobs=0,events_running=0,reserves=1,finished=0"
    jobs_need "J9 restart: the job scheduled for 70 s after t0 was due $((SECONDS - t2 - 70)) s ago and must still be waiting (a halted module is not fed)"
    echo "  the scheduled job was due $((SECONDS - t2 - 70)) s ago: still scheduled, nothing of it at module 1"
    jobs_j9_ok "$round" a_due_scheduled_job_is_not_started_while_halted
  fi

  # THE RELEASE: module 1 is put back and works again; the job completes and the books close
  jobs_sw "$sw" release
  if [ "$round" = panic ]; then
    jobs_sw "$sw" release --expect-status 409 --expect-code conflict
    jobs_j9_ok "$round" a_repeat_of_a_switch_is_a_conflict
  fi
  jobs_scn switch-wait "${JOBS_ADM_ARGS[@]}" --module m1 --halted false --timeout 90
  jobs_need "J9 $round: the platform did not report module 1 released and put back"
  jobs_scn module-dial --module m1 --expect serving --wait 10
  jobs_need "J9 $round: module 1's OWN dial is not serving after the release"
  jobs_scn halt-grow --job "$job" --field m1_settled --by 1 --timeout 120
  jobs_need "J9 $round: module 1 does not settle again after the release"
  echo "  released: module 1's own dial says serving and it settles again ($(jobs_fact halt_grew | cut -c1-200))"
  jobs_j9_ok "$round" release_puts_module_1_back_and_it_works_again
  if [ "$round" = panic ]; then
    jobs_scn confirm --api "$JOBS_API_A" --job "$draft"
    jobs_need "J9 panic: the draft's confirm after the release"
    dj="$draft"
    jobs_j9_ok "$round" a_confirm_is_refused_while_halted_and_accepted_after_the_release
  fi
  jobs_wait_terminal "$job" 900
  jobs_j7_verify "J9 $round" "$job"
  jobs_scn halt-state --job "$job" --expect "status=succeeded,m1_pending=0,m1_cancelled=0,m1_paused=0,m1_complete=1,m1_settled=@pending,results_module=@pending,finished=1,reserves=1,events_running=1,results_invented=0"
  jobs_need "J9 $round: the finished job is not what a lossless resume leaves (module 1 settled every pending row once, the platform recorded each once)"
  echo "  the job completed once: module 1 settled all $pend rows (none cancelled, none left), the platform holds $pend results, the reserve was held once"
  jobs_j9_ok "$round" job_completed_once_with_nothing_lost
  if [ -n "$dj" ]; then
    jobs_wait_terminal "$dj" 600
    jobs_j7_verify "J9 $round (the draft confirmed after the release)" "$dj"
  fi
  if [ -n "$sched" ]; then
    jobs_wait_terminal "$sched" 600
    jobs_j7_verify "J9 $round (the job that was due while halted)" "$sched" scheduled   # confirmed 70 s ahead: its path is the SCHEDULED one, and verify is told so
  fi
}

jobs_j9() {
  STAGE=jobs-panic; banner J9 "the panic switch and the kill switch of module 1, through the admin API: a halt in the middle of a job that is lossless, held for $JOBS_J9_WINDOW s, survives restarts and is repaired, and a release that resumes the job"
  : > "$WORK/jobs-j9.log"
  DC stop -t 10 jobs-b >/dev/null 2>&1 || true                          # ONE instance: the one the administrator calls is the one whose loop is read
  jobs_up jobs-a ""
  jobs_m1j_vendor off                                                    # module 1 as J1 to J4 ran it (J7 left its vendor fallback on, wired to the stand-in)
  jobs_admin_new
  jobs_j9_round panic panic - 0
  jobs_j9_round kill kill_m1 kill_m2 0
  jobs_j9_round restart panic - 1
}

# jobs_j9_summary: the J9 evidence: every `<round> <name>` of jobs_j9_expected printed exactly once and nothing else, by the lines jobs_j9_ok kept
jobs_j9_summary() {
  local r p c total n=0
  [ -s "$WORK/jobs-j9.log" ] || die "no J9 line was kept: stage J9 proved nothing (it did not run, or it printed no assertion)"
  while read -r r p; do
    c="$(grep -cx "J9 OK $r $p" "$WORK/jobs-j9.log" || true)"
    [ "$c" = 1 ] || die "J9 printed 'J9 OK $r $p' $c time(s), want exactly once: the assertion did not run (or ran twice)"
    n=$((n+1))
  done < <(jobs_j9_expected)
  [ "$n" -ge 20 ] || die "J9 expects only $n assertions: the list is empty or broken"
  total="$(grep -c '^J9 OK ' "$WORK/jobs-j9.log" || true)"
  [ "$total" = "$n" ] || die "J9 printed $total 'J9 OK' line(s), want exactly $n: it printed an assertion this stage does not know"
  echo "  J9: $n of $n assertions held (the panic and the kill switch of module 1: a halt in the middle of a job that nothing moves through for $JOBS_J9_WINDOW s, a release that resumes it, and the books closed, three times; the restarts, the hand edit and the due scheduled job once)"
}

# ── the end: evidence, leak scan, exposure ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
jobs_summary() {
  local want n
  STAGE=jobs-summary; banner "J5" "what the scenario program verified (and the assertions of J6)"
  [ "$JOBS_VERIFIED" = "$JOBS_VERIFY_RUNS_WANTED" ] || die "the stages ran $JOBS_VERIFIED verify run(s), want $JOBS_VERIFY_RUNS_WANTED (J1, five kills, two jobs of J3, J4): a stage did not reach its verify"
  want=$(( JOBS_VERIFY_RUNS_WANTED * ${#JOBS_VERIFY_OKS[@]} ))
  [ -s "$WORK/jobs-ok.log" ] || die "no OK line was kept: the scenario program verified nothing"
  n="$(grep -c ' OK ' "$WORK/jobs-ok.log" || true)"
  [ "$n" = "$want" ] || die "$n OK line(s) were printed by the $JOBS_VERIFIED verify runs, want $want ($JOBS_VERIFY_RUNS_WANTED runs x ${#JOBS_VERIFY_OKS[@]} invariants)"
  echo "  $n OK lines from $JOBS_VERIFIED verify runs ($JOBS_VERIFY_RUNS_WANTED x ${#JOBS_VERIFY_OKS[@]} invariants), by run:"
  sed 's/ OK .*//' "$WORK/jobs-ok.log" | sort | uniq -c | sed 's/^/     /'
  echo "  by invariant (each must hold in every run):"
  sed 's/^.* OK //' "$WORK/jobs-ok.log" | sort | uniq -c | sed 's/^/     /'
  jobs_j6_summary
}

# jobs_j6_summary: the J6 evidence: every name of JOBS_J6_OKS printed exactly once and nothing else, by the lines jobs_j6_ok kept
jobs_j6_summary() {
  local name c total
  [ -s "$WORK/jobs-j6.log" ] || die "no J6 line was kept: stage J6 proved nothing (it did not run, or it printed no assertion)"
  for name in "${JOBS_J6_OKS[@]}"; do
    c="$(grep -cx "J6 OK $name" "$WORK/jobs-j6.log" || true)"
    [ "$c" = 1 ] || die "J6 printed 'J6 OK $name' $c time(s), want exactly once: the assertion did not run (or ran twice)"
  done
  total="$(grep -c '^J6 OK ' "$WORK/jobs-j6.log" || true)"
  [ "$total" = "${#JOBS_J6_OKS[@]}" ] || die "J6 printed $total 'J6 OK' line(s), want exactly ${#JOBS_J6_OKS[@]}: it printed an assertion this stage does not know"
  echo "  J6: ${#JOBS_J6_OKS[@]} of ${#JOBS_J6_OKS[@]} assertions held (module 1's vendor fallback off, on, off again, and unreadable)"
}

# the secrets of this run, and anything shaped like a JWT, in no log that is printed or kept: the logs of the instances, of module 1 (the container that runs now AND every one re-created away by J6, whose log
# jobs_m1j_vendor kept) and of the fixture, and the scenario program's own output. The three secrets are the JWT secret, the key-derivation secret and the stand-in vendor key. grep reads the patterns from a
# file descriptor, so no secret is on a command line; nothing is printed but a name.
jobs_secret_leak() {
  local svc f kept
  [ -n "$JOBS_JWT" ] && [ -n "$JOBS_M1K" ] && [ -n "$JOBS_VENDOR" ] && [ -n "$JOBS_M1OP" ] || die "the secrets of this run are empty: the leak scan would look for nothing"
  for svc in jobs-a jobs-b m1j jobsdns; do
    DC logs --no-color "$svc" > "$WORK/leak-$svc.log" 2>&1 || die "could not read the logs of $svc"
    [ -s "$WORK/leak-$svc.log" ] || { rm -f "$WORK/leak-$svc.log"; die "the log of $svc, which the leak check must read, is empty: the instrument matched nothing"; }
  done
  kept="$(ls "$WORK"/jobs-m1j-before-switch-*.log 2>/dev/null | tr '\n' ' ')"
  for f in "$WORK/leak-jobs-a.log" "$WORK/leak-jobs-b.log" "$WORK/leak-m1j.log" "$WORK/leak-jobsdns.log" "$WORK/jobs-run.log" $kept; do
    [ -s "$f" ] || die "the log $(basename "$f"), which the leak check must read, is missing or empty"
    if grep -qFf <(printf '%s\n' "$JOBS_JWT" "$JOBS_M1K" "$JOBS_VENDOR" "$JOBS_M1OP") "$f"; then rm -f "$WORK"/leak-*.log; die "a secret of this run (the JWT secret, the key-derivation secret, the stand-in vendor key or module 1's operator key) appears in $(basename "$f") (the log is not shown: it is public)"; fi
    if grep -qE 'eyJ[A-Za-z0-9_-]{5,}\.eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}' "$f"; then rm -f "$WORK"/leak-*.log; die "something shaped like a JWT (an access token) appears in $(basename "$f") (the log is not shown: it is public)"; fi
  done
  rm -f "$WORK"/leak-*.log
  echo "  none of the four secrets of this run (the JWT secret, the key-derivation secret, the stand-in vendor key, module 1's operator key), nor anything shaped like a JWT, appears in the logs of jobs-a, jobs-b, m1j and jobsdns (module 1: the present container and $(printf '%s' "$kept" | wc -w | tr -d ' ') kept before a switch) or in the scenario program's own output"
}

jobs_exposure() {
  STAGE=exposure; banner 8 "scope jobs: no service publishes a port; the network is internal"
  local ids id pb cnt=0
  DC ps --all --format json > "$WORK/ps.json" || die "docker compose ps failed"
  bash "$HERE/check-exposure.sh" "$WORK/ps.json" postgres m1j jobsdns zbstub jobs-a jobs-b || die "a service is reachable from outside the network"
  [ "$(docker network inspect "$PROJECT_NET" -f '{{.Internal}}')" = true ] || die "$PROJECT_NET is not an internal network"
  ids="$(DC ps -q)"; [ -n "$ids" ] || die "no running containers to inspect"
  for id in $ids; do
    pb="$(docker inspect -f '{{json .HostConfig.PortBindings}}' "$id")"; cnt=$((cnt+1))
    case "$pb" in '{}'|'null') ;; *) die "container $(docker inspect -f '{{.Name}}' "$id") has host port bindings: $pb";; esac
  done
  echo "  second instrument: $cnt containers inspected, none has a host port binding; network $PROJECT_NET internal=true"
}

# ── the whole stage, and the scope ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
jobs_run() {
  : > "$WORK/jobs-run.log"; : > "$WORK/jobs-ok.log"; : > "$WORK/jobs-j6.log"; : > "$WORK/jobs-j7.log"; : > "$WORK/jobs-j8.log"; : > "$WORK/jobs-j9.log"
  rm -f "$WORK"/jobs-m1j-before-switch-*.log
  # in a full run the legacy platform containers (engine OFF) would win the leader lock and hold every job where it is, and the legacy module 1 would drain the same queue: they stop here
  if [ "$SCOPE" = full ]; then DC stop -t 10 platform platform-2 m1 >/dev/null 2>&1 || true; fi
  jobs_infra
  jobs_j1
  jobs_j2
  jobs_j3
  jobs_j4
  jobs_j6
  jobs_j7
  jobs_j8
  jobs_j9
  jobs_summary
  jobs_j7_summary
  jobs_j8_summary
  jobs_j9_summary
  jobs_secret_leak
  jobs_exposure
}

# H_SCOPE=jobs: Postgres, the four migration chains, the install step after module 1's and the first admin (stages 1-4b ran), then the stages above (J0-J4, J6, J7 and J8) and nothing else (no module 2 or 3, no probe, no outage or
# leader stage of the full run). Called by run.sh after stage 4b; it never returns (it exits with the run's own status, the EXIT trap tears the stack down).
jobs_scope_run() {
  STAGE=services; banner 5 "scope jobs: module 1 (m1j), its fixture DNS and two platform instances with the job engine on (modules 2 and 3 are not started)"
  jobs_run
  STAGE=done
  echo
  echo "================ NOT CHECKED (scope jobs: what this run did not and could not vouch for)"
  jobs_not_checked
  echo "  - everything outside the job engine: module 2, module 3, the probe, the outage and leader stages of the full run and the ledger check are NOT run in this scope (H_SCOPE=full runs them)"
  echo
  echo "HARNESS RESULT: GREEN (scope jobs: $JOBS_VERIFIED verified jobs, $(grep -c ' OK ' "$WORK/jobs-ok.log" || true) invariant lines, ${#JOBS_J6_OKS[@]} J6 assertions, ${#JOBS_J7_OKS[@]} J7 assertions, ${#JOBS_J8_OKS[@]} J8 assertions, $(jobs_j9_expected | wc -l | tr -d " ") J9 assertions) — the platform's own process was killed at five points, a leader was killed, module 1 was stopped: every job ended with the books closed; module 1's vendor fallback was switched off, on and off again and the reserve followed it (1, 2, 1 credits a row); and with the vendor ON, a customer who opted out held 1 credit a row and never reached it, the one who did not held 2 and reached it for every row; and a cancel of a job of $JOBS_J8_ROWS lines reached cancelled within the target, with the books closed; and the panic switch and the kill switch of module 1 halted it in the middle of a job without losing or doubling anything, survived restarts, were repaired after a hand edit and released it again"
  exit 0
}

# what the jobs stage does not vouch for (printed by the scoped run and, in the full run, run.sh's own list refers to it)
jobs_not_checked() {
  cat <<'EOF'
  - module 1 ONLY: modules 2 and 3 (their campaigns, workers, sinks, pauses and cancels) are the scope sendjobs's (tests/harness/jobs/send-stage.sh: seven kills and an outage per sender, ONE instance); the two instances are not exercised for them anywhere.
  - the kill points are five of the eight of internal/faultpoint/names.txt (submit.before_module, pause.after_module and cancel.after_module are killed by the scope sendjobs only), each hit by the real process killing ITSELF (SIGKILL, exit status 137): NOT exercised are a kill at any other instant (between two statements of one transaction other than
    the named ones, mid-HTTP-response, mid-write of a log line), an out-of-memory kill, a kill of the database or of module 1 together with the platform, and two kills in a row in one job. Which instant of the job each point lands at is asserted
    from the database at the moment of the kill (the state conditions in stage.sh); that the kill of `settle.after_commit` lands with SOME results recorded and not all depends on module 1 settling the list over more than one pass of the
    engine, which a list of JOBS_SETTLE_ROWS lines makes certain on the runners measured and nothing makes certain on every machine (the stage is red, naming it, when the kill lands with every result recorded).
  - the outage stops module 1's container gracefully (SIGTERM): a SIGKILL of module 1, a module that answers 500 or garbage, a slow module and a network partition are not exercised; the leases module 1's drainer holds on a stop are
    shortened (TM_QUEUE_LEASE_MARGIN_SECONDS 5) for the run, not module 1's default.
  - module 1's answers come from a fixture DNS (names under .test: NXDOMAIN, so invalid/no_mx and a charge; one name with an MX, so risky/plausible with smtp_unwired and no charge) and an unwired SMTP stage: a valid, a catch-all, a greylisted, a
    vendor (m1_vendor) or a cached answer never occurs, and neither does an unmapped one. What is proven is the platform's handling of module 1's answers and its books, not module 1's verdicts.
  - J6 switches module 1's vendor fallback by re-creating its container (module 1 has no hot reload: a change of a dial is a restart) and reads the PREVIEW and the RESERVE of a scheduled job and its cancel; NOT exercised: a vendor
    answer (module 1 is given a stand-in key and no verification is ever sent to the vendor: the network is internal and J6 starts no job), the charge of a vendor answer (the platform's settlement of m1_vendor is the db-tests'), a
    confirm that module 1's unreadable describe refuses (it needs the seeded flag that module 1 never set, which J1-J4 have already made module 1's word: the db-tests prove it, TestJobsStore_VendorReachabilityFromTheModule*),
    an IMMEDIATE confirm under any of the three states, and more than one platform instance reading module 1 at once.
  - J7 (the per-user vendor opt-out) runs ONE opted-out and ONE opted-in customer through the real platform and the real module 1 with module 1's own ZeroBounce stand-in as the vendor (its test/zbstub: no real vendor, no real key); NOT exercised: a vendor
    that errors, times out or is over its cap for an opted-in job, a vendor-derived cache answer that answers an opted-out job (no call is made for it: it is charged at the cache unit by rule M1-01), an opted-out job whose module 1 loses the opt-out policy
    after the confirm (the unit tests of internal/jobengine hold that it waits, free), the settings routes beyond the one PUT the scenario program makes (the db-tests and the API unit tests hold them), and more than one job per customer.
  - J8 (a cancel of a big job) cancels ONE job of JOBS_J8_ROWS (100000) distinct addresses, through ONE instance, with module 1's vendor fallback off, and measures the seconds from the request until the platform job is
    `cancelled`; NOT exercised: a cancel of a send job of that size (modules 2 and 3), a cancel while two instances take turns, a cancel with module 1 down or answering slowly (the stage waits for the answer it is
    given), several cancels at once, a job whose rows module 1 has mostly settled, and a cancel before module 1 holds the job. The timing is of this runner and this module 1 (its resolver is the fixture DNS, its
    SMTP stage is unwired): a number from another machine is not this number, which is why the assertion is the dial's target and the rest is printed as evidence, never a bound of its own.
  - J9 (the panic switch and the kill switch of module 1) throws the switches through the admin API as ONE administrator whose session row the harness's superuser wrote with the triggers off (the second-factor enrolment is the harness's
    admin tests'), against ONE instance, in three jobs of JOBS_J9_ROWS (5000) lines, with module 1 halted by its live dial frontdoor_mode; NOT exercised: modules 2 and 3 (the scope sendjobs's stage SJ-P), a halt while two instances take
    turns, a halt with module 1 DOWN when the switch is thrown (a module that is down converges when it returns: proved by the loop's unit tests, not here), the platform's alert for a module that does not converge, the user app's banner,
    a job of another user at module 1 during the halt (what module 1's drainer does between users is its own), and a halt in the middle of a cancel. That module 1 still holds pending rows when the halt has taken depends on its
    drainer being slower than the platform's reconcile (2 s): a list of JOBS_J9_ROWS lines makes it certain on the runners measured and the stage is red, naming it, when it does not hold.
  - the two instances share one database and one network: a partition between the leader and the database (a leader that is cut off and not killed keeps its server-side session and so the lock), more than two instances and a pass that is
    already running when its instance loses the lock are not exercised; the leader is killed with SIGKILL, so the server sees the closed socket at once.
  - the scenario program mints its users' tokens itself (HS256, the secret both instances were given): GoTrue's own tokens are the gotrue scope's; the program is a harness caller, not a browser.
  - a job's size: 60 lines for four kills and the baseline, JOBS_SETTLE_ROWS (1500) for the settle kill, JOBS_J3_ROWS (1500) and JOBS_OUTAGE_ROWS (1500) for the others; a list of 100000 lines is run by J8 alone (a cancel), never through a kill, an outage or a second instance; two jobs of one customer at
    once and a job that runs for hours are not exercised.
EOF
  echo "NOT CHECKED: modules 2 and 3, a kill at any instant but the five points, a SIGKILL or a slow module 1, a verdict module 1 does not give on the fixture DNS, a partition, more than two instances, a cancel of a job that is not module 1's 100000-address job"
}
