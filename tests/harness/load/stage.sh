#!/usr/bin/env bash
# stage.sh — THE LOAD TEST (Phase 8, chunk B5; scope `load`; the numbers are Docs/load-test.md, the first-run notes tests/harness/load/README.md). SOURCED by tests/harness/run.sh (it only defines functions; it runs
# nothing by itself) AFTER tests/harness/e2e/stage.sh, whose stage functions it CALLS (it edits none of them): e2e_web, gotrue_stage (gotrue/stage.sh), e2e_mail, e2e_m1, e2e_m2 (which calls m2w_stage_5c),
# e2e_platform, e2e_admin, e2e_scan_log, e2e_infra_secrets, e2e_user_secrets, e2e_fail, e2e_json_get, e2e_describe_body; and the jobs stage's jobs_cid, jobs_ip, jobs_get. It uses what run.sh defines: DC, die, banner,
# mask, mint, field, STAGE, WORK, HERE, PLATFORM_DIR, PROJECT_NET, psql_su.
#
# WHAT THE SCOPE IS. The runner at the sizes of a real day, recorded in numbers, with the money invariants and the duplicate guarantee holding. ONE platform instance (the job engine ON, the app and the API behind
# the TLS edge, the rate limits OFF as every harness stack's are: PLATFORM_RATE_LIMIT_ENABLED=false), the real login service, module 1 (as m1j, its fixture DNS, no vendor), module 2 with TWELVE workers and two
# controllable sinks, module 3's Control (up, never used), and Playwright's Chromium (a digest-pinned image) in the private network. What it measures and asserts:
#   (1) a 100,000-row VERIFICATION job through module 1 to its end: wall time, rows a second, the platform's recording span; books closed; every row exactly one result
#   (2) a SEND job through module 2 to a controllable sink: 100,000 recipients when the pilot's measured rate says that fits the budget, else the largest size that does (never fewer than 10,000: the size and the
#       reason are printed); the sink holds exactly one message per recipient the platform recorded as sent, no duplicate, none missing; books closed
#   (3) 20 users at once (10 verification jobs of 5,000 rows, 10 send jobs of 1,000 recipients) beside those two: every job ends with its books closed, no user's result is another's, no small job takes longer than a
#       bound derived from the run's own numbers, the engine raised no stale event and still holds its leader lock
#   (4) a SECOND 100,000-row job cancelled while the others run: `cancelled` within the cancel target plus a margin for the load
#   (5) the page load of the main screens as 20 users (and four administrators) each load each page five times while all of it runs: p50, p95 and max per page; the p95 of the load event is asserted (LOAD_P95_MS)
#   (6) the whole money invariant at the end, the rate limits acknowledged, no secret in any log, and the table `LOAD RESULT`
#
# DORMANT BY DEFAULT. run.sh switches this scope on with LOAD_ON=1 under H_SCOPE=load and NOWHERE else (it is not nameable in FULL_INCLUDES: it runs a stack of its own and ends with its own exit). It runs on the
# WHOLE wiring of the e2e scope (run.sh gives H_SCOPE=load the e2e scope's switches and appends docker-compose.load.yml to that overlay's list): with LOAD_ON=0 nothing here runs, the overlay is not merged, no secret is
# minted and no container exists.
#
# THE STAGES, each with its own banner and its own timing (printed at the end as LOAD TIMINGS); every wait names what it waited for and has a timeout (LOAD TIMEOUTS, printed):
#   L1 build     the web app (npm ci, npm run build), the scenario program compiled
#   L2 login     GoTrue and its mail sink
#   L3 module 1  m1j asking the fixture DNS; its live drain dial raised through its operator API, read back
#   L4 module 2  its dials set (every one printed with the module's own default), twelve workers registered, both sinks, module 3's Control
#   L5 platform  the platform and the TLS edge; the engine's dials read back from the running container
#   L6 users     twenty users made at the login service (a password each), four administrators, the big jobs' users, credits through the ledger, sending accounts at module 2
#   L7 seeds     a small verification job each for the twenty (the job detail page has a results table to show), a send pilot that measures the sender's rate and decides the big send's size
#   L8 load      everything at once: the two big jobs, the twenty users' jobs, the cancelled job, the browser's page loads
#   L9 checks    the books of every job and every user, the sink, the clock, the fairness, the drift views, the stale events, the leader lock
#   L10 result   the page bound, the balance invariant gate, the leak scan, the exposure check, the table
# Nothing here prints a credential: no `set -x`, no environment dump; the minted values are masked at once and given to a container through the env file or a mode-600 file only.

# ── the sizes (every one is a constant of this stage; the dispatch takes none) ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
LOAD_USERS_VERIFY=10; LOAD_USERS_SEND=10                  # the twenty users: ten with a verification job, ten with a send job
LOAD_VERIFY_ROWS=5000; LOAD_SEND_SMALL_ROWS=1000          # each small job
LOAD_BIG_VERIFY_ROWS=100000                               # (1) module 1's job
LOAD_SEND_ROWS="${LOAD_SEND_ROWS:-auto}"                  # (2) module 2's job: auto = decided from the pilot; a number (a rehearsal) is taken as given and printed as an override
LOAD_SEND_MAX_ROWS=100000; LOAD_SEND_MIN_ROWS=10000       # the size of (2): never more than the job API takes, never fewer than this floor (20,000 until the first load run: see Docs/load-test.md, "What the first runs showed")
LOAD_CANCEL_ROWS=100000                                   # (4) the cancelled job
LOAD_SEED_ROWS=300                                        # the small job each user has before the load begins: the job-detail page shows its results table
LOAD_PILOT_ROWS=1500                                      # the send pilot: long enough for a rate, short enough to cost a minute
LOAD_ADMIN_TAGS=(a b c1 c2)                               # four of the e2e cast's active administrators with a live one-time code (e2e_admin makes them)
LOAD_M2_WORKERS=12                                        # module 2's workers: m2-worker and load-m2-worker-2..12 (docker-compose.load.yml); one send in flight per worker
LOAD_M2_DAILY_SMALL=5000; LOAD_M2_DAILY_BIG=100000; LOAD_M2_BIG_ACCOUNTS=2    # an account's daily limit (module 2's ceiling is 100000): two accounts at the ceiling for the big sender
# the dials of the senders and module 1 the stage sets (name|value; the module's own default is read from the module and printed beside the value)
LOAD_M2_DIALS=(
  'concurrency_per_user_default|12'      # lanes per user; the module's default is 3 (3 sends in flight per user); a lane is a send in flight, so this and the workers bound a user's rate
  'dispatch_tick_interval_ms|100'        # the dispatcher's period; default 1000 (1 s): a lane is refilled once a tick
  'send_delay_min_sec|0'                 # the per-lane pause between two sends (a safety dial against a mailbox provider; a test sink needs none); default 3
  'send_delay_max_sec|0'                 # default 7
  'job_max_processing_time_sec|900'      # the lease of a pushed job (default 120): the clock runs from the push, so a job that waits in a busy worker's queue for longer is reclaimed and sent AGAIN (module 2's documented duplicate window); the first load run with the default sent 32 of 10,000 messages twice while the sender was saturated; must stay above smtp_operation_timeout_sec (30)
  'heartbeat_missed_threshold|10'          # missed heartbeats before a worker is presumed dead (default 3, a heartbeat every 120 s: 360 s of silence): a saturated runner can starve a worker's heartbeat for longer, and the reclaim loop then takes back the jobs the worker is still sending and they are sent AGAIN (the third load run repeated 10 of 996 messages with the lease already at 900 s)
)
LOAD_M2_RESET_DEFAULT=(job_max_failed_attempts retry_backoff_schedule)       # the e2e overlay shortens these two for its failure screens; a load test runs the module's own defaults
LOAD_M1_DIALS=('queue_drain_batch_size|100')                                 # module 1's drain batch through its operator API; default 10
# the platform's engine dials the overlay sets (name|default|value); read back from the running container
LOAD_PLATFORM_DIALS=(
  'PLATFORM_JOB_TICK_MS|1500|500'
  'PLATFORM_JOB_SETTLE_INTERVAL_SEC|10|3'
  'PLATFORM_JOB_BACKOFF_CAP_SEC|60|10'
  'PLATFORM_JOB_SUBMIT_BATCH|500|1000'
  'PLATFORM_JOB_SUBMIT_CONCURRENCY|8|16'
)
LOAD_SINK_REPLY_DELAY_MS=0                                # the controllable sinks' pause before every reply: default 8; 0 is the fastest mode
LOAD_M1_DRAIN_BATCH_NOTE="module 1's drainer leases a batch and settles it one item after another; the batch size changes the claim overhead, not the per-item cost"

# the bound of (5): THE ONE CONSTANT. The p95 of the LOAD EVENT of every page, in milliseconds, under the load. It starts at 3 seconds (the brief's first guess for a GitHub runner of 4 vCPUs running the whole stack,
# the browser and two big jobs); the first runner run prints the real figures (LOAD PAGES, the table) and the lead sets this number from them, with the reason beside it.
LOAD_P95_MS=3000
LOAD_PAGES_ROUNDS=5; LOAD_PAGES_SPACING_S=90; LOAD_PAGES_CONCURRENCY=4     # each of the 20 users loads each page 5 times (a round each, 90 s apart: the loads are spread over the run), 4 loads at once
LOAD_CANCEL_MARGIN_S=60                                   # (4): the dial's target (PLATFORM_CANCEL_TARGET_SECONDS, default 60) plus this many seconds for the load: module 1 is busy settling 100,000 other rows, the cancel waits for its own job's running step, and the engine runs up to PLATFORM_JOB_STEP_CONCURRENCY steps at once with a lane of its own for a cancel
LOAD_FAIR_SLACK_S=120                                     # (3): the engine's own lag added to every fairness bound

# ── the time budget: the harness job's limit is 90 minutes; the scope plans for about 62 of them after stage 4b, and every wait is bounded by what is left ──────────────────────────────────────────────────────────────
LOAD_SCOPE_BUDGET_S=3720                                  # from the start of load_scope_run to the end of the checks' last wait
LOAD_TAIL_S=480                                           # what the checks, the leak scan and the table need after the main phase
LOAD_MAIN_MAX_S=2700                                      # the main phase never waits longer than this (45 minutes)
LOAD_SEND_BUDGET_S=2100                                   # the share of the main phase the send jobs may take when the size of (2) is decided (35 minutes)
LOAD_SEND_SAFETY_PCT=20                                   # the pilot's rate (an idle sender, one user, the submission of its rows not counted) is taken at this percent: eleven users share the sender, and the platform submits every row before it is sent (the first load run did 2 messages a second while 68,000 rows were being submitted, then 57)
LOAD_T_WEB_S=600; LOAD_T_UP_S=300; LOAD_T_WORKERS_S=180; LOAD_T_USERS_S=300; LOAD_T_SEEDS_S=480; LOAD_T_PILOT_S=420; LOAD_T_CREATE_S=1200; LOAD_T_START_S=900; LOAD_T_PAGES_GRACE_S=600
LOAD_TIMEOUTS=(
  "web build (npm ci and npm run build)|$LOAD_T_WEB_S" "a service to become healthy|$LOAD_T_UP_S" "module 2's workers to heartbeat|$LOAD_T_WORKERS_S" "the users' creation|$LOAD_T_USERS_S"
  "the twenty seed jobs to end|$LOAD_T_SEEDS_S" "the send pilot to end|$LOAD_T_PILOT_S" "the big jobs and the twenty users' jobs to be created and confirmed|$LOAD_T_CREATE_S"
  "module 1 and module 2 to hold the two big jobs|$LOAD_T_START_S" "every job to end (the main phase)|$LOAD_MAIN_MAX_S" "the browser run after the jobs ended|$LOAD_T_PAGES_GRACE_S"
)

# the properties the scope proves, each printed once as `OK <name>` by the program that proves it or by this stage; the floor `# scope|load|N` of tests/floors-harness.txt is how many there are
# (stage-selftest.sh holds the first four groups equal to the Go lists loadBookOKs, loadSinkOKs, loadCancelOKs, loadFairOKs and the last to the names this file prints)
LOAD_OKS=(
  every_job_ended_as_expected rows_equal_results every_pending_row_has_one_result results_name_their_rows one_charge_per_item charges_equal_results_with_a_unit reserve_closed_per_job one_release_per_reserve
  user_balances_closed module_holds_each_job_once events_legal_and_once_each no_cross_user_results no_cross_user_api_access settlement_drift_empty balance_drift_empty reserve_overdrawn_empty no_stale_events
  leader_lock_held_by_the_instance control_checks_detect_corruption
  sink_exactly_one_message_per_sent_recipient sink_check_detects_corruption
  cancel_reached_cancelled_within_the_target_plus_the_margin
  every_small_job_within_its_derived_bound fairness_check_detects_a_starved_job
  all_dials_recorded pilot_rate_measured every_page_loaded_by_every_user_every_round page_p95_within_the_bound no_console_error_in_any_load balance_invariant_gate_green no_secret_in_any_log rate_limits_off_acknowledged
)

# state
declare -A LOAD_JOB=()          # label -> job id
declare -A LOAD_JOB_USER=()     # label -> user id
LOAD_U_ID=(); LOAD_U_EMAIL=(); LOAD_U_PW=(); LOAD_U_KIND=()   # index 1..20 (index 0 unused)
LOAD_W_ID=(); LOAD_W_TOKEN=(); LOAD_W_HASH=()                   # module 2's extra workers, index 2..LOAD_M2_WORKERS
LOAD_BIG_USER=""; LOAD_SBIG_USER=""; LOAD_CANCEL_USER=""; LOAD_PILOT_USER=""
LOAD_SEND_SIZE=""; LOAD_SEND_WHY=""; LOAD_PILOT_RATE=""
LOAD_DIALS=()                   # "system|name|default|value" lines, in the order they were set
LOAD_TIMES=(); LOAD_PHASE=""; LOAD_PHASE_T=0; LOAD_T0=0; LOAD_DEADLINE=0
LOAD_RC=0; LOAD_BG_PIDS=(); LOAD_BG_NAMES=(); LOAD_PAGES_PID=""
LOAD_SINK_BIG="http://load-sink-big:8025"; LOAD_SINK_CTL="http://smtp-ctl:8025"
LOAD_WORKER_SVCS=()

# ── the scope's floor: one line of tests/floors-harness.txt, `# scope|load|N` (a comment to check-test-floors.sh, a directive to this scope) ──────────────────────────────────────────────────────────────────────────
load_floor() {
  local n
  n="$(tr -d '\r' < "$PLATFORM_DIR/tests/floors-harness.txt" | sed -n 's/^# scope|load|\([0-9][0-9]*\)$/\1/p' | head -1)"
  if [ -z "$n" ] || [ "$n" -lt 1 ]; then echo "tests/floors-harness.txt has no line '# scope|load|N' with N >= 1: the load scope has no floor" >&2; return 1; fi
  echo "$n"
}

# ── small pure helpers (the selftest runs them) ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# load_size_for <rate: messages a second> <budget seconds> <safety percent> <rows of the other send jobs> <max> <min>: prints "<rows>|<why>". The big send takes what the sender can do in the budget at the safety
# percent of the pilot's rate, less what the small send jobs take of it, rounded down to a thousand; never above the max, never below the min (which may then not fit the budget: the why says so).
load_size_for() {
  awk -v r="$1" -v b="$2" -v s="$3" -v small="$4" -v mx="$5" -v mn="$6" 'BEGIN {
    cap = int(r * b * s / 100) - small; cap = int(cap / 1000) * 1000
    fit = sprintf("the pilot measured %.1f messages a second; in %d s at %d percent of that the sender does %d messages, %d of them the small jobs", r, b, s, int(r * b * s / 100), small)
    if (r + 0 <= 0)        print mn "|no rate was measured (" r "): the floor of " mn " is used and may not fit"
    else if (cap >= mx)    print mx "|" fit ": " mx " fit"
    else if (cap >= mn)    print cap "|" fit ": the largest size that fits is " cap
    else                   print mn "|" fit ": less than the floor of " mn " fits, the floor is used and may not finish in the budget"
  }'
}

# load_rate_of <fact line>: results a second of a `load_result` fact (empty when there is none)
load_rate_of() { jobs_get "$1" results_per_s; }

load_phase() {   # <id> <banner text>
  load_phase_end
  LOAD_PHASE="$1"; LOAD_PHASE_T="$(date +%s)"; STAGE="load-$1"
  banner "$1" "$2"
}
load_phase_end() {
  [ -z "$LOAD_PHASE" ] || LOAD_TIMES+=("$LOAD_PHASE|$(( $(date +%s) - LOAD_PHASE_T ))")
  LOAD_PHASE=""
}
load_left() { echo $(( LOAD_DEADLINE - $(date +%s) )); }     # seconds until the end of the main phase

load_ok() {   # <name>: one property holds
  echo "OK $1"; echo "$1" >> "$WORK/load-ok.log"
}
# load_oks_from <file>: the `OK <name>` lines a scenario command printed count as the scope's
load_oks_from() {
  local n
  while IFS= read -r n; do load_ok "${n#OK }"; done < <(grep '^OK ' "$1" || true)
}

load_uuid() { cat /proc/sys/kernel/random/uuid; }   # a random uuid (a function of its own so that the selftest, which may run where there is no /proc, can give it a stand-in)

# ── stage 2: the credentials of module 2's eleven extra workers ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# Called by run.sh after e2e_mint (module 2's own provision-worker has minted the operator key already: `mint` and `field` are run.sh's). Each worker has its own id and token; the bcrypt hash is for the box row the
# stage seeds before the worker starts. Tokens and hashes are masked BEFORE anything holds them; the id and token go to the env file (mode 600) for the compose overlay, the hash stays in this shell.
load_mint() {
  local i w
  [ -n "${M2_ADMIN_KEY:-}" ] && [ -f "$WORK/harness.env" ] || die "load_mint runs after m2w_mint and the env file (module 2's operator key is not set)"
  for i in $(seq 2 "$LOAD_M2_WORKERS"); do
    w="$(mint)"
    LOAD_W_TOKEN[$i]="$(printf '%s\n' "$w" | field ADMIN_API_KEY)"; LOAD_W_HASH[$i]="$(printf '%s\n' "$w" | field ADMIN_API_KEY_HASH)"; w=""
    LOAD_W_ID[$i]="$(load_uuid)"
    [ -n "${LOAD_W_TOKEN[$i]}" ] && [ -n "${LOAD_W_HASH[$i]}" ] && [ -n "${LOAD_W_ID[$i]}" ] || die "could not mint the credentials of module 2's worker $i (provision-worker admin-key printed no key or hash)"
    mask "${LOAD_W_TOKEN[$i]}"; mask "${LOAD_W_HASH[$i]}"
    [ "${LOAD_W_TOKEN[$i]}" != "$M2_TOKEN" ] && [ "${LOAD_W_TOKEN[$i]}" != "$M2_ADMIN_KEY" ] && [ "${LOAD_W_TOKEN[$i]}" != "$M2_WORKER_TOKEN" ] || die "a load worker's token equals another credential of module 2: they must all differ"
    ( umask 077; { echo "H_LOAD_M2_W${i}_ID=${LOAD_W_ID[$i]}"; echo "H_LOAD_M2_W${i}_TOKEN=${LOAD_W_TOKEN[$i]}"; } >> "$WORK/harness.env" ) || die "could not append module 2's load worker $i to the env file"
  done
  echo "  minted for the load scope: $((LOAD_M2_WORKERS - 1)) module 2 worker ids and tokens (+ bcrypt hashes) — masked, none printed"
}

# ── the scenario program ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# load_scn <name> <args...>: runs the scenario program (a one-off container of the compose service jobscenario) in the foreground; stdout is kept in $WORK/load/<name>.out and stderr in <name>.err, both are
# printed (indented) unless LOAD_QUIET=1, and the status is in LOAD_RC.
load_scn() {
  local name="$1"; shift
  DC run --rm -T --no-deps jobscenario "$@" > "$WORK/load/$name.out" 2> "$WORK/load/$name.err"; LOAD_RC=$?
  if [ "${LOAD_QUIET:-0}" != 1 ]; then
    echo "  \$ jobscenario $*" | cut -c1-400
    [ ! -s "$WORK/load/$name.out" ] || cut -c1-600 "$WORK/load/$name.out" | sed 's/^/     | /'
    [ ! -s "$WORK/load/$name.err" ] || cut -c1-600 "$WORK/load/$name.err" | sed 's/^/     ! /'
    echo "     (exit $LOAD_RC)"
  fi
  return "$LOAD_RC"
}
load_need() {
  [ "$LOAD_RC" = 0 ] && return 0
  # every property the program found false is named on its stderr (a line that begins FAIL) and its own last words are its reason: both are printed before the run goes red
  grep -E '^(FAIL|jobscenario)' "$WORK/load/$1.err" 2>/dev/null | cut -c1-700 | head -30 | sed 's/^/     ! /'
  die "$2: the scenario program ($1) exited $LOAD_RC: $(tail -3 "$WORK/load/$1.err" 2>/dev/null | tr '\n' ' ' | cut -c1-900)"
}
# load_fact <name> <fact> [label]: the first fact line of that name (and label) in the output kept for <name>
load_fact() {
  if [ -n "${3:-}" ]; then grep -m1 "^{\"fact\":\"$2\",\"label\":\"$3\"" "$WORK/load/$1.out" 2>/dev/null || true
  else grep -m1 "^{\"fact\":\"$2\"" "$WORK/load/$1.out" 2>/dev/null || true; fi
}

# load_bg <name> <args...>: the same, in the background (the output files are the record; nothing is printed); load_join waits for all of them
load_bg() {
  local name="$1"; shift
  rm -f "$WORK/load/$name.rc"
  ( DC run --rm -T --no-deps jobscenario "$@" > "$WORK/load/$name.out" 2> "$WORK/load/$name.err"; echo $? > "$WORK/load/$name.rc" ) &
  LOAD_BG_PIDS+=("$!"); LOAD_BG_NAMES+=("$name")
}
load_bg_kill() { local p; for p in ${LOAD_BG_PIDS[@]+"${LOAD_BG_PIDS[@]}"}; do kill "$p" 2>/dev/null || true; done; }
# load_join <what> <timeout s>: waits for every background command; red (naming each that failed and its reason) when one did, or when the time ran out
load_join() {
  local what="$1" timeout="$2" t0 alive p i rc bad="" first=""
  t0="$(date +%s)"
  while :; do
    alive=0; for p in ${LOAD_BG_PIDS[@]+"${LOAD_BG_PIDS[@]}"}; do kill -0 "$p" 2>/dev/null && alive=$((alive+1)); done
    [ "$alive" = 0 ] && break
    if [ $(( $(date +%s) - t0 )) -gt "$timeout" ]; then load_bg_kill; die "timed out after ${timeout} s waiting for: $what ($alive of ${#LOAD_BG_PIDS[@]} commands still running)"; fi
    sleep 2
  done
  for i in ${LOAD_BG_NAMES[@]+"${!LOAD_BG_NAMES[@]}"}; do
    wait "${LOAD_BG_PIDS[$i]}" 2>/dev/null || true
    rc="$(cat "$WORK/load/${LOAD_BG_NAMES[$i]}.rc" 2>/dev/null || true)"
    if [ "$rc" != 0 ]; then bad="$bad ${LOAD_BG_NAMES[$i]}(exit ${rc:-none})"; [ -n "$first" ] || first="$(tail -2 "$WORK/load/${LOAD_BG_NAMES[$i]}.err" 2>/dev/null | tr '\n' ' ')"; fi
  done
  LOAD_BG_PIDS=(); LOAD_BG_NAMES=()
  [ -z "$bad" ] || die "$what: the scenario program failed in:$bad — the first said: $first"
}

# ── L1: build ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
load_build_scenario() {
  DC pull jobscenario > "$WORK/load-pull.log" 2>&1 || { tail -10 "$WORK/load-pull.log" | sed 's/^/     | /'; die "the runner could not pull the digest-pinned image of the scenario program's container (service jobscenario, docker-compose.jobs.yml)"; }
  ( cd "$PLATFORM_DIR" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -tags harness -o "$WORK/out/jobscenario" ./tests/harness/jobscenario ) || die "the scenario program (tests/harness/jobscenario) did not compile"
  [ -x "$WORK/out/jobscenario" ] || die "the scenario program was built but is not executable"
  echo "  the scenario program is compiled (tag harness); its image is the digest-pinned alpine of the jobs overlay"
}

# ── dials ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# load_dial_note <system> <name> <default> <value>: one dial the stage set, printed now and kept for the table
load_dial_note() {
  LOAD_DIALS+=("$1|$2|$3|$4")
  echo "  LOAD DIAL  $1  $2  default=$3  value=$4"
}
# load_dials_of <name>: every `dial` fact the last command printed becomes a note
load_dials_of() {
  local line
  # each `dial` fact carries the module's own JSON (a number stays a number, an object an object): node reads it, and prints system|name|default|value
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    load_dial_note "${line%%|*}" "$(printf '%s' "$line" | cut -d'|' -f2)" "$(printf '%s' "$line" | cut -d'|' -f3)" "$(printf '%s' "$line" | cut -d'|' -f4-)"
  done < <(node -e '
    for (const l of require("fs").readFileSync(process.argv[1], "utf8").split("\n")) {
      if (!l.startsWith("{\"fact\":\"dial\"")) continue
      const f = JSON.parse(l)
      console.log([f.system, f.name, JSON.stringify(f.default), JSON.stringify(f.value)].join("|"))
    }' "$WORK/load/$1.out")
}

# every dial the stage set was noted with the module's own default and the value now in force (a dial with no default or no value is red: the table would print a blank)
load_dials_check() {
  local d n=0 sys name def val
  for d in ${LOAD_DIALS[@]+"${LOAD_DIALS[@]}"}; do
    IFS='|' read -r sys name def val <<< "$d"
    [ -n "$sys" ] && [ -n "$name" ] && [ -n "$def" ] && [ "$def" != null ] && [ -n "$val" ] && [ "$val" != null ] || die "the dial '$d' was recorded without a default or a value"
    n=$((n+1))
  done
  [ "$n" -ge 12 ] || die "only $n dial(s) were recorded, want at least 12 (module 1's drain batch, module 2's six, the platform's five, the sink's): a dial was set and not noted"
  load_ok all_dials_recorded
}

# module 1 as the e2e scope starts it (e2e_m1), but with its vendor fallback OFF: e2e_m1 asserts the fallback ON and starts the vendor stand-in, which the load test neither wants nor builds (the reserve is one credit a row)
load_m1() {
  STAGE=load-module1
  local ip got env_out
  mkdir -p "$WORK/jobs"
  DC up -d --no-deps --wait --wait-timeout "$LOAD_T_UP_S" jobsdns > "$WORK/load-up-jobsdns.log" 2>&1 || e2e_fail jobsdns "the fixture DNS (service jobsdns: tests/harness/fx, tests/harness/jobs/dns.json) did not become healthy"
  ip="$(jobs_ip jobsdns)"
  case "$ip" in [0-9]*.[0-9]*.[0-9]*.[0-9]*) ;; *) die "could not read the address of jobsdns on $PROJECT_NET (got '$ip')";; esac
  printf 'nameserver %s\noptions timeout:2 attempts:1\n' "$ip" > "$WORK/jobs/resolv.conf"; chmod 644 "$WORK/jobs/resolv.conf"
  DC up -d --no-deps --wait --wait-timeout "$LOAD_T_UP_S" m1j > "$WORK/load-up-m1j.log" 2>&1 || e2e_fail m1j "module 1 (service m1j) did not become healthy asking the fixture DNS"
  got="$(DC exec -T m1j cat /etc/resolv.conf 2>&1)"
  printf '%s\n' "$got" | grep -qx "nameserver $ip" || die "module 1's resolv.conf does not name the fixture ($ip) as its nameserver: its answers would be the runner's"
  env_out="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$(jobs_cid m1j)" 2>/dev/null)"
  printf '%s\n' "$env_out" | grep -qx 'TM_FALLBACK_MODE=off' || die "module 1's container does not have TM_FALLBACK_MODE=off: docker-compose.load.yml's override did not reach it, and a job would reserve two credits a row and may reach a vendor stand-in that is not running"
  printf '%s\n' "$env_out" | grep -q '^TM_OPERATOR_KEY_HASHES=.' || die "module 1's container has no TM_OPERATOR_KEY_HASHES: its operator API is not mounted, and its live drain dial cannot be set"
  echo "  fixture DNS $ip answers; module 1 (m1j) is healthy, its resolv.conf is the fixture's, its vendor fallback is OFF and its operator API is mounted (the hash of the operator key is present, not shown)"
}

load_m1_dials() {
  local d name val args=()
  for d in "${LOAD_M1_DIALS[@]}"; do name="${d%%|*}"; val="${d#*|}"; args+=(--set "$name=$val"); done
  LOAD_QUIET=1 load_scn dials-m1 load-dial --module m1 "${args[@]}"
  [ "$LOAD_RC" = 0 ] || { cat "$WORK/load/dials-m1.err" | sed 's/^/     ! /'; die "module 1's live dials could not be set through its operator API: $(tail -2 "$WORK/load/dials-m1.err" | tr '\n' ' ')"; }
  load_dials_of dials-m1
  echo "  $LOAD_M1_DRAIN_BATCH_NOTE"
}

load_m2_dials() {
  local d name val args=()
  for d in "${LOAD_M2_DIALS[@]}"; do name="${d%%|*}"; val="${d#*|}"; args+=(--set "$name=$val"); done
  for name in "${LOAD_M2_RESET_DEFAULT[@]}"; do args+=(--default "$name"); done
  LOAD_QUIET=1 load_scn dials-m2 load-dial --module m2 "${args[@]}"
  [ "$LOAD_RC" = 0 ] || die "module 2's live dials could not be set through its operator API: $(tail -2 "$WORK/load/dials-m2.err" | tr '\n' ' ')"
  load_dials_of dials-m2
}

# the engine's dials, read back from the RUNNING container (the overlay set them; a value that did not arrive is red)
load_platform_dials() {
  local env_out d name def val
  env_out="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$(jobs_cid e2e-platform)" 2>/dev/null)"
  for d in "${LOAD_PLATFORM_DIALS[@]}"; do
    name="${d%%|*}"; def="${d#*|}"; val="${def#*|}"; def="${def%%|*}"
    printf '%s\n' "$env_out" | grep -qx "$name=$val" || die "the platform's container does not have $name=$val: docker-compose.load.yml's e2e-platform block did not reach it"
    load_dial_note platform "$name" "$def" "$val"
  done
  printf '%s\n' "$env_out" | grep -qx 'PLATFORM_RATE_LIMIT_ENABLED=false' || die "the platform's container does not have PLATFORM_RATE_LIMIT_ENABLED=false: the load test acknowledges that this stack runs with the rate limits OFF, and it must say so truthfully"
}

# ── L4: module 2's twelve workers, the sinks, module 3's Control ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
load_m2_workers() {
  local i t0 svcs=() n
  [ "$LOAD_M2_WORKERS" -ge 1 ] && [ "$LOAD_M2_WORKERS" -le 12 ] || die "LOAD_M2_WORKERS is $LOAD_M2_WORKERS: docker-compose.load.yml defines the workers 2 to 12"
  t0="$(psql_su "select clock_timestamp()")"; [ -n "$t0" ] || die "could not read the database clock"
  for i in $(seq 2 "$LOAD_M2_WORKERS"); do
    psql_su "INSERT INTO send_managed.boxes (id, user_id, token_hash, status) VALUES ('${LOAD_W_ID[$i]}', '$M2W_SYSTEM_USER', '${LOAD_W_HASH[$i]}', 'active')" >/dev/null || die "could not seed the box row of module 2's load worker $i"
    svcs+=("load-m2-worker-$i")
  done
  LOAD_WORKER_SVCS=("${svcs[@]}")
  if [ "${#svcs[@]}" -gt 0 ]; then
    # built WITH the cache: the layers are the ones stage 3's `--no-cache` build of m2-worker made a few minutes ago in this very run (the same context and recipe), so nothing of a previous run can be in them
    DC build "${svcs[@]}" > "$WORK/load-build-workers.log" 2>&1 || { tail -15 "$WORK/load-build-workers.log" | sed 's/^/     | /'; die "module 2's load workers did not build (the recipe is the one m2-worker's is)"; }
    DC up -d --no-deps "${svcs[@]}" > "$WORK/load-up-workers.log" 2>&1 || { tail -15 "$WORK/load-up-workers.log" | sed 's/^/     | /'; die "module 2's load workers did not start"; }
  fi
  i=0; n=0
  while [ "$i" -lt $((LOAD_T_WORKERS_S / 2)) ]; do
    n="$(psql_su "select count(*) from send_managed.boxes where status = 'active' and last_heartbeat_at > '$t0'")"
    [ "$n" -ge "$LOAD_M2_WORKERS" ] && break
    i=$((i+1)); sleep 2
  done
  [ "$n" -ge "$LOAD_M2_WORKERS" ] || die "only $n of module 2's $LOAD_M2_WORKERS workers heartbeated within ${LOAD_T_WORKERS_S} s of the start (they register over mTLS with their token; the logs below)"
  echo "  module 2: $n workers registered and heartbeating (send_managed.boxes, database clock): one send in flight each"
}

load_m2() {
  e2e_m2
  load_m2_workers
  load_m2_dials
}

load_sinks() {
  local env_out
  DC build load-sink-big > "$WORK/load-build-sink.log" 2>&1 || { tail -10 "$WORK/load-build-sink.log" | sed 's/^/     | /'; die "the second controllable sink did not build (the recipe is smtp-ctl's)"; }
  DC up -d --no-deps --wait --wait-timeout "$LOAD_T_UP_S" load-sink-big > "$WORK/load-up-sink.log" 2>&1 || e2e_fail load-sink-big "the second controllable sink (load-sink-big) did not become healthy"
  for s in smtp-ctl load-sink-big; do
    env_out="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$(jobs_cid "$s")" 2>/dev/null)"
    printf '%s\n' "$env_out" | grep -qx "SINK_REPLY_DELAY_MS=$LOAD_SINK_REPLY_DELAY_MS" || die "the sink $s does not have SINK_REPLY_DELAY_MS=$LOAD_SINK_REPLY_DELAY_MS: the overlay did not reach it, and its replies are not at the fastest mode"
  done
  load_dial_note sink SINK_REPLY_DELAY_MS 8 "$LOAD_SINK_REPLY_DELAY_MS"
  echo "  both sinks answer with no pause before a reply (the default is 8 ms, there for module 3's worker, which this scope does not run); smtp-ctl keeps the small jobs, load-sink-big the big send job"
}

load_m3() {
  DC up -d --wait --wait-timeout 240 m3 > "$WORK/load-up-m3.log" 2>&1 || e2e_fail m3 "module 3's Control did not become healthy"
  echo "  module 3's Control is up so that the platform's health and the console see all three modules; it has no worker and no user: nothing of module 3 is exercised"
}

# ── L6: users ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# load_gotrue_user <tag> <email> <password>: a login at GoTrue (its admin route: a password and a confirmed address, so a browser can sign in at once) and the platform user with the login's id; sets LOAD_LAST_ID
load_gotrue_user() {
  local body id shape
  body="$(DC exec -T gotrue wget -q -O - --header "Authorization: Bearer $E2E_SERVICE" --header 'Content-Type: application/json' --post-data "{\"email\":\"$2\",\"password\":\"$3\",\"email_confirm\":true}" http://127.0.0.1:9999/admin/users 2>/dev/null)" \
    || e2e_fail gotrue "GoTrue refused to create the load user $1 at POST /admin/users (the service-role key is not accepted, the address exists already, or the route answered an error)"
  id="$(printf '%s' "$body" | e2e_json_get id)"; shape="$(printf '%s' "$body" | e2e_describe_body)"; body=""
  case "$id" in ????????-????-????-????-????????????) ;; *) die "GoTrue's answer to the creation of the load user $1 has no user id: $shape";; esac
  psql_su "INSERT INTO public.users (id, auth_user_id, email) VALUES ('$id', '$id', '$2')" >/dev/null || die "could not create the platform user of the load user $1"
  LOAD_LAST_ID="$id"
}

load_users() {
  local i tag pw ids_v="" ids_s="" f t t0
  t0="$(date +%s)"
  for i in $(seq 1 $((LOAD_USERS_VERIFY + LOAD_USERS_SEND))); do
    tag="$(printf 'u%02d' "$i")"
    pw="$(openssl rand -hex 12)"; [ "${#pw}" = 24 ] || die "could not mint the password of the load user $tag"; mask "$pw"
    load_gotrue_user "$tag" "load-$tag@example.test" "$pw"
    LOAD_U_ID[$i]="$LOAD_LAST_ID"; LOAD_U_EMAIL[$i]="load-$tag@example.test"; LOAD_U_PW[$i]="$pw"
    if [ "$i" -le "$LOAD_USERS_VERIFY" ]; then LOAD_U_KIND[$i]=verify; ids_v="$ids_v${ids_v:+,}$LOAD_LAST_ID"; else LOAD_U_KIND[$i]=send; ids_s="$ids_s${ids_s:+,}$LOAD_LAST_ID"; fi
    [ $(( $(date +%s) - t0 )) -lt "$LOAD_T_USERS_S" ] || die "timed out after ${LOAD_T_USERS_S} s waiting for: the twenty load users to be made at the login service (made $i)"
  done
  echo "  $((LOAD_USERS_VERIFY + LOAD_USERS_SEND)) users made at the login service with a password each and a platform user (ten for verification jobs, ten for send jobs)"
  for t in "${LOAD_ADMIN_TAGS[@]}"; do e2e_admin "$t"; done
  # credits through the ledger, and the sending accounts at module 2 (the verification users get no account; every user can verify: the seed job)
  f=$(( 10 * (LOAD_VERIFY_ROWS + LOAD_SEED_ROWS) + 2000 ))
  load_scn ready-v load-ready --users "$ids_v" --grant-m1 "$f"; load_need ready-v "L6 credits of the ten verification users"
  load_scn ready-s load-ready --users "$ids_s" --grant-m1 $(( 10 * LOAD_SEED_ROWS + 2000 )) --grant-m2 $(( 100 * LOAD_SEND_SMALL_ROWS + 1000 )) --m2-sink smtp-ctl --m2-accounts 1 --m2-daily-limit "$LOAD_M2_DAILY_SMALL"
  load_need ready-s "L6 credits and accounts of the ten send users"
  load_scn ready-big load-ready --new 1 --tag vbig --grant-m1 $(( 10 * LOAD_BIG_VERIFY_ROWS + 1000 )); load_need ready-big "L6 the big verification user"
  LOAD_BIG_USER="$(jobs_get "$(load_fact ready-big load_user)" user)"
  load_scn ready-sbig load-ready --new 1 --tag sbig --grant-m2 $(( 100 * LOAD_SEND_MAX_ROWS + 1000 )) --m2-sink load-sink-big --m2-accounts "$LOAD_M2_BIG_ACCOUNTS" --m2-daily-limit "$LOAD_M2_DAILY_BIG"; load_need ready-sbig "L6 the big send user"
  LOAD_SBIG_USER="$(jobs_get "$(load_fact ready-sbig load_user)" user)"
  load_scn ready-cancel load-ready --new 1 --tag cancel --grant-m1 $(( 10 * LOAD_CANCEL_ROWS + 1000 )); load_need ready-cancel "L6 the cancelled job's user"
  LOAD_CANCEL_USER="$(jobs_get "$(load_fact ready-cancel load_user)" user)"
  load_scn ready-pilot load-ready --new 1 --tag pilot --grant-m2 $(( 100 * LOAD_PILOT_ROWS + 1000 )) --m2-sink smtp-ctl --m2-accounts 1 --m2-daily-limit "$LOAD_M2_DAILY_SMALL"; load_need ready-pilot "L6 the pilot's user"
  LOAD_PILOT_USER="$(jobs_get "$(load_fact ready-pilot load_user)" user)"
  [ -n "$LOAD_BIG_USER" ] && [ -n "$LOAD_SBIG_USER" ] && [ -n "$LOAD_CANCEL_USER" ] && [ -n "$LOAD_PILOT_USER" ] || die "L6: a user of the big jobs, the cancelled job or the pilot has no id in the program's 'load_user' fact"
  echo "  credits granted through the ledger; module 2: one account each for the ten send users and the pilot, $LOAD_M2_BIG_ACCOUNTS accounts at a daily limit of $LOAD_M2_DAILY_BIG for the big sender"
}

# ── L7: seeds and the pilot ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
load_seed_label() { printf 'seed%02d' "$1"; }
load_seeds() {
  local i label spec="" n=$((LOAD_USERS_VERIFY + LOAD_USERS_SEND))
  for i in $(seq 1 "$n"); do
    label="$(load_seed_label "$i")"
    load_bg "job-$label" load-job --api "http://e2e-platform:8080" --user "${LOAD_U_ID[$i]}" --module m1 --rows "$LOAD_SEED_ROWS" --bad 2 --dup 2 --label "$label"
  done
  load_join "the twenty seed jobs to be created and confirmed" "$LOAD_T_CREATE_S"
  for i in $(seq 1 "$n"); do
    label="$(load_seed_label "$i")"
    LOAD_JOB[$label]="$(jobs_get "$(load_fact "job-$label" load_job)" job)"; LOAD_JOB_USER[$label]="${LOAD_U_ID[$i]}"
    [ -n "${LOAD_JOB[$label]}" ] || die "L7: the seed job $label has no id in the program's 'load_job' fact"
    spec="$spec${spec:+,}$label=${LOAD_JOB[$label]}"
  done
  load_scn wait-seeds load-wait --jobs "$spec" --until terminal --timeout "$LOAD_T_SEEDS_S" --every 20; load_need wait-seeds "L7 the twenty seed jobs to end"
  echo "  the twenty seed jobs ended: each user has a job with a results table of $LOAD_SEED_ROWS rows for the job-detail page"
}

load_pilot() {
  local f rate pick budget="$LOAD_SEND_BUDGET_S" left_now
  left_now=$(( LOAD_T0 + LOAD_SCOPE_BUDGET_S - LOAD_TAIL_S - $(date +%s) ))   # what is left of the scope's budget for the load itself, after the stages so far and the pilot's own minutes are counted below
  [ $(( left_now - 300 )) -ge "$budget" ] || budget=$(( left_now - 300 ))
  [ "$budget" -ge 600 ] || die "L7: only $left_now s of the scope's budget are left for the load itself (the send job needs at least 600 s): the stages before it took too long (LOAD TIMINGS above)"
  load_bg job-pilot load-job --api "http://e2e-platform:8080" --user "$LOAD_PILOT_USER" --module m2 --rows "$LOAD_PILOT_ROWS" --bad 2 --dup 2 --label pilot --tag pilot
  load_join "the send pilot to be created and confirmed" 300
  LOAD_JOB[pilot]="$(jobs_get "$(load_fact job-pilot load_job)" job)"; LOAD_JOB_USER[pilot]="$LOAD_PILOT_USER"
  [ -n "${LOAD_JOB[pilot]}" ] || die "L7: the pilot has no id in the program's 'load_job' fact"
  load_scn wait-pilot load-wait --jobs "pilot=${LOAD_JOB[pilot]}" --until terminal --timeout "$LOAD_T_PILOT_S" --every 15; load_need wait-pilot "L7 the send pilot to end"
  load_scn report-pilot load-report --fairness=false --jobs "pilot=${LOAD_JOB[pilot]}"; load_need report-pilot "L7 the pilot's numbers"
  f="$(load_fact report-pilot load_result pilot)"; rate="$(load_rate_of "$f")"
  [ -n "$rate" ] || die "L7: the pilot's 'load_result' fact has no results_per_s: $f"
  LOAD_PILOT_RATE="$rate"
  load_ok pilot_rate_measured
  echo "  the pilot: $LOAD_PILOT_ROWS lines through module 2 to the sink at $rate messages a second (one user, $LOAD_M2_WORKERS workers, $(jobs_get "$f" run_s) s from the start to the end)"
  if [ "$LOAD_SEND_ROWS" = auto ]; then
    pick="$(load_size_for "$rate" "$budget" "$LOAD_SEND_SAFETY_PCT" $(( LOAD_USERS_SEND * LOAD_SEND_SMALL_ROWS )) "$LOAD_SEND_MAX_ROWS" "$LOAD_SEND_MIN_ROWS")"
    LOAD_SEND_SIZE="${pick%%|*}"; LOAD_SEND_WHY="${pick#*|}"
  else
    case "$LOAD_SEND_ROWS" in ''|*[!0-9]*) die "LOAD_SEND_ROWS is '$LOAD_SEND_ROWS': auto or a whole number of recipients";; esac
    LOAD_SEND_SIZE="$LOAD_SEND_ROWS"; LOAD_SEND_WHY="OVERRIDE: LOAD_SEND_ROWS=$LOAD_SEND_ROWS was given to the stage, the pilot's rate did not decide it (a rehearsal; the scope's own size is decided from the pilot)"
  fi
  echo "  THE SIZE OF THE BIG SEND JOB: $LOAD_SEND_SIZE recipients — $LOAD_SEND_WHY"
}

# the fixtures file of the browser run: the users' and the administrators' passwords and enrolment codes, mode 600, handed to the script through the environment of one node process (never an argument)
load_fixtures_write() {
  local i tag n v ref
  n=$((LOAD_USERS_VERIFY + LOAD_USERS_SEND))
  ( umask 077
    export LOAD_FX_USERS="$n" LOAD_FX_ADMINS="${LOAD_ADMIN_TAGS[*]}"
    for i in $(seq 1 "$n"); do
      export "LOAD_U${i}_EMAIL=${LOAD_U_EMAIL[$i]}" "LOAD_U${i}_PW=${LOAD_U_PW[$i]}" "LOAD_U${i}_JOB=${LOAD_JOB[$(load_seed_label "$i")]}"
    done
    for tag in "${LOAD_ADMIN_TAGS[@]}"; do
      for v in EMAIL PW CODE; do ref="E2E_ADMIN_${v}_$tag"; export "LOAD_A_${v}_${tag}=${!ref-}"; done
    done
    node -e '
      const e = process.env, users = [], admins = []
      for (let i = 1; i <= Number(e.LOAD_FX_USERS); i++) users.push({ tag: "u" + String(i).padStart(2, "0"), email: e["LOAD_U" + i + "_EMAIL"], password: e["LOAD_U" + i + "_PW"], job_id: e["LOAD_U" + i + "_JOB"] })
      for (const t of e.LOAD_FX_ADMINS.split(" ")) admins.push({ tag: t, email: e["LOAD_A_EMAIL_" + t], password: e["LOAD_A_PW_" + t], enrol_code: e["LOAD_A_CODE_" + t] })
      for (const x of [...users, ...admins]) for (const [k, v] of Object.entries(x)) if (typeof v !== "string" || v === "") { console.error("fixtures: " + x.tag + " has no " + k); process.exit(1) }
      process.stdout.write(JSON.stringify({ users, admins }))
    ' > "$WORK/load-fixtures/pages.json" ) || die "the page-timing fixtures could not be written (a user or an administrator lacks an address, a password, a job or a code: the message above names which)"
  [ -s "$WORK/load-fixtures/pages.json" ] || die "the page-timing fixtures file is empty"
  [ "$(uname -s)" != Linux ] || [ "$(stat -c '%a' "$WORK/load-fixtures/pages.json")" = 600 ] || die "the page-timing fixtures file is not mode 600: it holds passwords"
}

# ── L8: the load ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
load_jobs_spec() {   # <labels...>: label=id,label=id
  local l out=""
  for l in "$@"; do out="$out${out:+,}$l=${LOAD_JOB[$l]}"; done
  printf '%s' "$out"
}
load_small_labels() { local i; for i in $(seq 1 $LOAD_USERS_VERIFY); do printf 'v%02d ' "$i"; done; for i in $(seq 1 $LOAD_USERS_SEND); do printf 's%02d ' "$i"; done; }
load_all_labels() { local i; for i in $(seq 1 $((LOAD_USERS_VERIFY + LOAD_USERS_SEND))); do printf '%s ' "$(load_seed_label "$i")"; done; printf '%s ' pilot; load_small_labels; printf '%s' 'vbig sbig cancel'; }

load_main() {
  local i label user mod rows api="http://e2e-platform:8080" spec small waited
  local main_end now
  now="$(date +%s)"
  main_end=$(( now + LOAD_MAIN_MAX_S )); [ "$main_end" -le $(( LOAD_T0 + LOAD_SCOPE_BUDGET_S - LOAD_TAIL_S )) ] || main_end=$(( LOAD_T0 + LOAD_SCOPE_BUDGET_S - LOAD_TAIL_S ))
  LOAD_DEADLINE="$main_end"
  [ "$(load_left)" -ge 900 ] || die "L8: only $(load_left) s of the scope's budget (${LOAD_SCOPE_BUDGET_S} s from its start, ${LOAD_TAIL_S} s kept for the checks) are left for the load itself: the stages before it took too long (LOAD TIMINGS above)"
  echo "  the main phase has $(load_left) s (the end of it is the deadline of every wait below)"
  load_scn sink-reset load-sink-reset --url "$LOAD_SINK_CTL" --url "$LOAD_SINK_BIG"; load_need sink-reset "L8 forgetting what the sinks hold (the pilot's messages)"
  # the page script needs the seed jobs' ids: the fixtures are written now
  load_fixtures_write

  # (1) and (2): the two big jobs, created and confirmed in the background, and (3): the twenty users' jobs at the same time
  load_bg job-vbig load-job --api "$api" --user "$LOAD_BIG_USER" --module m1 --rows "$LOAD_BIG_VERIFY_ROWS" --bad 20 --dup 20 --label vbig
  load_bg job-sbig load-job --api "$api" --user "$LOAD_SBIG_USER" --module m2 --rows "$LOAD_SEND_SIZE" --bad 20 --dup 20 --label sbig --tag sbig
  for i in $(seq 1 "$LOAD_USERS_VERIFY"); do
    load_bg "job-$(printf 'v%02d' "$i")" load-job --api "$api" --user "${LOAD_U_ID[$i]}" --module m1 --rows "$LOAD_VERIFY_ROWS" --bad 5 --dup 5 --label "$(printf 'v%02d' "$i")"
  done
  for i in $(seq 1 "$LOAD_USERS_SEND"); do
    load_bg "job-$(printf 's%02d' "$i")" load-job --api "$api" --user "${LOAD_U_ID[$((LOAD_USERS_VERIFY + i))]}" --module m2 --rows "$LOAD_SEND_SMALL_ROWS" --bad 2 --dup 2 --label "$(printf 's%02d' "$i")" --tag "small$i"
  done
  load_join "the two big jobs and the twenty users' jobs to be created and confirmed" "$LOAD_T_CREATE_S"
  for label in vbig sbig $(load_small_labels); do
    LOAD_JOB[$label]="$(jobs_get "$(load_fact "job-$label" load_job)" job)"
    [ -n "${LOAD_JOB[$label]}" ] || die "L8: the job $label has no id in the program's 'load_job' fact"
  done
  for i in $(seq 1 "$LOAD_USERS_VERIFY"); do LOAD_JOB_USER[$(printf 'v%02d' "$i")]="${LOAD_U_ID[$i]}"; done
  for i in $(seq 1 "$LOAD_USERS_SEND"); do LOAD_JOB_USER[$(printf 's%02d' "$i")]="${LOAD_U_ID[$((LOAD_USERS_VERIFY + i))]}"; done
  LOAD_JOB_USER[vbig]="$LOAD_BIG_USER"; LOAD_JOB_USER[sbig]="$LOAD_SBIG_USER"
  echo "  created and confirmed: vbig ($(jobs_get "$(load_fact job-vbig load_job)" pending) rows to module 1, create $(jobs_get "$(load_fact job-vbig load_job)" create_s) s, confirm $(jobs_get "$(load_fact job-vbig load_job)" confirm_s) s), sbig ($LOAD_SEND_SIZE recipients), twenty small jobs"

  # (5): the browser starts now, with every small job confirmed, and runs its five rounds while the jobs run
  load_pages_start

  # (4): the SECOND big job, created while the others run, and cancelled the moment module 1 holds it
  load_scn wait-held load-wait --jobs "$(load_jobs_spec vbig sbig)" --until started --timeout "$LOAD_T_START_S" --every 30; load_need wait-held "L8 module 1 and module 2 to hold the two big jobs"
  load_bg job-cancel load-job --api "$api" --user "$LOAD_CANCEL_USER" --module m1 --rows "$LOAD_CANCEL_ROWS" --bad 20 --dup 20 --label cancel
  load_join "the cancelled job to be created and confirmed" "$LOAD_T_CREATE_S"
  LOAD_JOB[cancel]="$(jobs_get "$(load_fact job-cancel load_job)" job)"; LOAD_JOB_USER[cancel]="$LOAD_CANCEL_USER"
  [ -n "${LOAD_JOB[cancel]}" ] || die "L8: the cancelled job has no id in the program's 'load_job' fact"
  load_scn cancel load-cancel --api "$api" --job "${LOAD_JOB[cancel]}" --user "$LOAD_CANCEL_USER" --margin "$LOAD_CANCEL_MARGIN_S" --start-timeout "$LOAD_T_START_S"
  load_need cancel "L8 the cancel of the second big job"
  load_oks_from "$WORK/load/cancel.out"

  # every job ends
  [ "$(load_left)" -ge 60 ] || die "L8: the main phase's deadline passed while the jobs were still being made and cancelled ($(load_left) s left): the load did not end in the budget (LOAD_MAIN_MAX_S $LOAD_MAIN_MAX_S s, the scope's $LOAD_SCOPE_BUDGET_S s less $LOAD_TAIL_S s for the checks)"
  spec="$(load_jobs_spec vbig sbig cancel $(load_small_labels))"
  load_scn wait-all load-wait --jobs "$spec" --until terminal --timeout "$(load_left)" --every 60; load_need wait-all "L8 every job to end (the main phase)"
  echo "  every job of the main phase ended; $(load_left) s of the main phase were left"
}

# ── the browser ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
load_pages_start() {
  rm -f "$WORK/load/pages.rc" "$WORK/load-artifacts/pages-summary.json"
  ( DC run --rm -T --no-deps --entrypoint node -e "LOAD_ROUNDS=$LOAD_PAGES_ROUNDS" -e "LOAD_SPACING_S=$LOAD_PAGES_SPACING_S" -e "LOAD_CONCURRENCY=$LOAD_PAGES_CONCURRENCY" e2e-runner /loadkit/pages.mjs > "$WORK/load/pages.out" 2>&1; echo $? > "$WORK/load/pages.rc" ) &
  LOAD_PAGES_PID="$!"
  echo "  the browser run started: $((LOAD_USERS_VERIFY + LOAD_USERS_SEND)) users and ${#LOAD_ADMIN_TAGS[@]} administrators, $LOAD_PAGES_ROUNDS rounds $LOAD_PAGES_SPACING_S s apart, $LOAD_PAGES_CONCURRENCY loads at once"
}
load_pages_wait() {
  local t0
  t0="$(date +%s)"
  while kill -0 "$LOAD_PAGES_PID" 2>/dev/null; do
    if [ $(( $(date +%s) - t0 )) -gt "$LOAD_T_PAGES_GRACE_S" ]; then kill "$LOAD_PAGES_PID" 2>/dev/null || true; die "timed out after ${LOAD_T_PAGES_GRACE_S} s waiting for: the browser run to end after the jobs did (it plans $LOAD_PAGES_ROUNDS rounds $LOAD_PAGES_SPACING_S s apart)"; fi
    sleep 3
  done
  wait "$LOAD_PAGES_PID" 2>/dev/null || true
  [ "$(cat "$WORK/load/pages.rc" 2>/dev/null)" = 0 ] || { tail -25 "$WORK/load/pages.out" | sed 's/^/     | /'; die "the browser run failed (exit $(cat "$WORK/load/pages.rc" 2>/dev/null || echo none)): the page-timing script's own output is above"; }
  [ -s "$WORK/load-artifacts/pages-summary.json" ] || die "the browser run wrote no summary (pages-summary.json): it did not run its rounds"
  sed 's/^/  | /' "$WORK/load/pages.out"
}

# the page bound, the console, and that every load happened: from the script's own summary, never from its exit status
load_pages_check() {
  local want_user=$(( (LOAD_USERS_VERIFY + LOAD_USERS_SEND) * LOAD_PAGES_ROUNDS )) want_admin=$(( ${#LOAD_ADMIN_TAGS[@]} * LOAD_PAGES_ROUNDS )) rows p page loads failed p95 problems=""
  rows="$(node -e '
    const s = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"))
    console.log("TOTAL|" + s.loads + "|" + s.failed_loads + "|" + s.errors + "|" + s.expected_401)
    const f = (x) => (x === null || x === undefined ? "null" : x)
    for (const [page, v] of Object.entries(s.pages)) console.log(["PAGE", page, v.loads, v.failed, f(v.load.p50), f(v.load.p95), f(v.load.max), f(v.ready.p95), f(v.dataReady.p95)].join("|"))
  ' "$WORK/load-artifacts/pages-summary.json")" || die "the browser run's summary could not be read"
  LOAD_PAGES_ROWS="$rows"
  [ "$(printf '%s\n' "$rows" | grep -c '^PAGE|')" = 6 ] || die "the browser run's summary names $(printf '%s\n' "$rows" | grep -c '^PAGE|') pages, want 6 (sign-in, dashboard, jobs, job detail, admin users, admin monitoring)"
  # every page was loaded by every user in every round
  while IFS='|' read -r _ page loads failed _ p95 _; do
    case "$page" in admin_*) want="$want_admin";; *) want="$want_user";; esac
    [ "$loads" = "$want" ] || problems="$problems $page($loads loads, want $want)"
    [ "$failed" = 0 ] || problems="$problems $page($failed failed)"
  done < <(printf '%s\n' "$rows" | grep '^PAGE|')
  [ -z "$problems" ] || die "the browser run did not make every load: $problems"
  load_ok every_page_loaded_by_every_user_every_round
  # the console
  p="$(printf '%s\n' "$rows" | sed -n 's/^TOTAL|[0-9]*|[0-9]*|\([0-9]*\)|.*/\1/p')"
  [ "$p" = 0 ] || { grep -E '^  (error in|failed load)' "$WORK/load/pages.out" | sed 's/^/     | /'; die "the JS console (or an uncaught page error) reported $p error(s) in the loads of the browser run: the lines above name the first"; }
  load_ok no_console_error_in_any_load
  # the bound
  while IFS='|' read -r _ page _ _ _ p95 _; do
    [ -n "$p95" ] && [ "$p95" != null ] && awk -v a="$p95" -v b="$LOAD_P95_MS" 'BEGIN { exit !(a + 0 <= b + 0) }' || problems="$problems $page(p95 ${p95} ms)"
  done < <(printf '%s\n' "$rows" | grep '^PAGE|')
  [ -z "$problems" ] || die "the p95 of the load event is over LOAD_P95_MS=$LOAD_P95_MS ms for:$problems (the table above prints every figure: the lead sets the bound from the first run's numbers)"
  load_ok page_p95_within_the_bound
}

# ── L9: the checks ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
load_checks() {
  local all sinkspec="" l
  all="$(load_jobs_spec $(load_all_labels))"
  load_scn books load-books --jobs "$all" --api "http://e2e-platform:8080" --leader e2e-platform; load_need books "L9 the books of every job and every user"
  load_oks_from "$WORK/load/books.out"
  for l in sbig $(for i in $(seq 1 "$LOAD_USERS_SEND"); do printf 's%02d ' "$i"; done); do
    case "$l" in sbig) sinkspec="$sinkspec${sinkspec:+,}$l=${LOAD_JOB[$l]}@$LOAD_SINK_BIG";; *) sinkspec="$sinkspec${sinkspec:+,}$l=${LOAD_JOB[$l]}@$LOAD_SINK_CTL";; esac
  done
  load_scn sink load-sink --jobs "$sinkspec"; load_need sink "L9 the sinks against the platform's results"
  load_oks_from "$WORK/load/sink.out"
  load_scn report load-report --jobs "$all" --slack "$LOAD_FAIR_SLACK_S"; load_need report "L9 the clock and the fairness of every job"
  load_oks_from "$WORK/load/report.out"
}

# ── L10: the end ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
load_balance_gate() {
  bash "$PLATFORM_DIR/scripts/check-balance-invariant.sh" --psql-cmd "docker compose --project-directory $HERE -f $HERE/docker-compose.yml --env-file $WORK/harness.env --profile probe --profile tests exec -T postgres psql -U supabase_admin -d postgres" --exercise \
    || die "the balance invariant gate is red on the live database after the load"
  load_ok balance_invariant_gate_green
}

# every secret of this run (the infrastructure's, the e2e users', the load users', the administrators', the workers') in no log of a service and in no output of the scenario program or the browser run
load_secret_list() {
  local i tag v n
  e2e_infra_secrets; e2e_user_secrets
  for i in $(seq 2 "$LOAD_M2_WORKERS"); do [ -z "${LOAD_W_TOKEN[$i]:-}" ] || printf '%s\n' "${LOAD_W_TOKEN[$i]}"; done
  for i in $(seq 1 $((LOAD_USERS_VERIFY + LOAD_USERS_SEND))); do [ -z "${LOAD_U_PW[$i]:-}" ] || printf '%s\n' "${LOAD_U_PW[$i]}"; done
  for tag in "${LOAD_ADMIN_TAGS[@]}"; do for v in PW CODE; do n="E2E_ADMIN_${v}_$tag"; [ -z "${!n:-}" ] || printf '%s\n' "${!n}"; done; done
}
load_secret_leak() {
  local list="$WORK/load-scan-list.txt" svc f hits=0 logs=0 known
  ( umask 077; load_secret_list > "$list" )
  known="$(wc -l < "$list" | tr -d ' ')"
  [ "$known" -ge 40 ] || { rm -f "$list"; die "only $known secret(s) of this run are known to the load scan: it would look for almost nothing"; }
  for svc in gotrue e2e-mail m1j jobsdns m2 m2-worker m3 smtp-ctl load-sink-big e2e-platform e2e-edge ${LOAD_WORKER_SVCS[@]+"${LOAD_WORKER_SVCS[@]}"}; do
    f="$WORK/load-leak-$svc.log"
    DC logs --no-color "$svc" > "$f" 2>&1 || { rm -f "$f" "$list"; die "could not read the log of $svc for the leak scan"; }
    case "$svc" in gotrue|e2e-platform|m1j|m2) [ -s "$f" ] || die "the log of $svc, which the leak scan must read, is empty: the instrument matched nothing";; esac
    if grep -qFf "$list" "$f"; then rm -f "$f" "$list"; E2E_NO_DUMP=1; die "a secret of this run appears in the log of $svc (the text is not shown: it is public)"; fi
    if grep -qE "$E2E_JWT_SHAPE" "$f"; then rm -f "$f" "$list"; E2E_NO_DUMP=1; die "something shaped like a JWT appears in the log of $svc (the text is not shown: it is public)"; fi
    rm -f "$f"; logs=$((logs+1))
  done
  for f in "$WORK"/load/*.out "$WORK"/load/*.err; do
    [ -f "$f" ] || continue
    if grep -qFf "$list" "$f"; then rm -f "$list"; E2E_NO_DUMP=1; die "a secret of this run appears in ${f#"$WORK"/} (the text is not shown: it is public)"; fi
    if grep -qE "$E2E_JWT_SHAPE" "$f"; then rm -f "$list"; E2E_NO_DUMP=1; die "something shaped like a JWT appears in ${f#"$WORK"/} (the text is not shown: it is public)"; fi
    hits=$((hits+1))
  done
  rm -f "$list"
  echo "  none of this run's secrets (the infrastructure's, the twenty users', the administrators', the workers'), nor anything shaped like a JWT, appears in the logs of $logs services or in the $hits output files of the scenario program and the browser run"
  load_ok no_secret_in_any_log
}

load_exposure() {
  local ids id pb cnt=0
  STAGE=exposure
  DC ps --all --format json > "$WORK/ps.json" || die "docker compose ps failed"
  bash "$HERE/check-exposure.sh" "$WORK/ps.json" postgres gotrue e2e-mail m1j jobsdns m2 m2-worker m3 smtp-ctl load-sink-big e2e-platform e2e-edge ${LOAD_WORKER_SVCS[@]+"${LOAD_WORKER_SVCS[@]}"} || die "a service is reachable from outside the network"
  [ "$(docker network inspect "$PROJECT_NET" -f '{{.Internal}}')" = true ] || die "$PROJECT_NET is not an internal network"
  ids="$(DC ps -q)"; [ -n "$ids" ] || die "no running containers to inspect"
  for id in $ids; do
    pb="$(docker inspect -f '{{json .HostConfig.PortBindings}}' "$id")"; cnt=$((cnt+1))
    case "$pb" in '{}'|'null') ;; *) die "container $(docker inspect -f '{{.Name}}' "$id") has host port bindings: $pb";; esac
  done
  echo "  second instrument: $cnt containers inspected, none has a host port binding; network $PROJECT_NET internal=true"
}

load_require_oks() {
  local n c total
  for n in "${LOAD_OKS[@]}"; do
    c="$(grep -cx "$n" "$WORK/load-ok.log" || true)"
    [ "$c" = 1 ] || die "the property '$n' was printed $c time(s) as OK, want exactly once: the check did not run (or ran twice)"
  done
  total="$(wc -l < "$WORK/load-ok.log" | tr -d ' ')"
  [ "$total" = "${#LOAD_OKS[@]}" ] || die "$total OK lines were printed, the scope names ${#LOAD_OKS[@]}: a line this stage does not know"
  [ "${#LOAD_OKS[@]}" -ge "$(load_floor)" ] || die "the scope names ${#LOAD_OKS[@]} properties, tests/floors-harness.txt asks for at least $(load_floor)"
  echo "  all ${#LOAD_OKS[@]} properties printed their OK line exactly once (floor $(load_floor))"
}

# ── the table ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
load_fv() { jobs_get "$1" "$2"; }   # <fact line> <member>
load_result_table() {
  local f g l fl took bound mn md mx n=0 vals="" t row d
  echo
  echo "================ LOAD RESULT (every number of this run; the lead pastes it into Docs/load-test.md and Docs/runbook.md section 12)"
  echo "  runner: $(uname -s) $(nproc 2>/dev/null || echo '?') vCPU, $(awk '/MemTotal/ {printf "%.0f", $2/1048576}' /proc/meminfo 2>/dev/null || echo '?') GiB; the stack: one Postgres, GoTrue, module 1 (one drainer), module 2 (the Control, $LOAD_M2_WORKERS workers), two sinks, the platform (engine on, rate limits OFF: PLATFORM_RATE_LIMIT_ENABLED=false), nginx, Chromium"
  echo "  (1) VERIFICATION, one job of $LOAD_BIG_VERIFY_ROWS lines through module 1"
  f="$(load_fact report load_result vbig)"
  echo "      pending rows $(load_fv "$f" pending) | confirm to start $(load_fv "$f" confirm_to_start_s) s | start to end $(load_fv "$f" run_s) s | $(load_fv "$f" results_per_s) rows/s | the platform recorded results over $(load_fv "$f" recording_span_s) s, and the job ended $(load_fv "$f" end_after_last_result_s) s after the last result | charge rows $(load_fv "$f" charge_rows) | books: closed (every OK line above)"
  echo "  (2) SEND, one job through module 2 to the controllable sink: $LOAD_SEND_SIZE recipients (the pilot measured $LOAD_PILOT_RATE messages a second)"
  echo "      size decided: $LOAD_SEND_WHY"
  f="$(load_fact report load_result sbig)"; g="$(load_fact sink load_sink sbig)"
  echo "      pending $(load_fv "$f" pending) | confirm to start $(load_fv "$f" confirm_to_start_s) s | start to end $(load_fv "$f" run_s) s | $(load_fv "$f" results_per_s) messages/s | sink: $(load_fv "$g" sink_messages) messages to $(load_fv "$g" sink_addresses) addresses, the platform recorded $(load_fv "$g" sent_by_platform) sent, module 2 says $(load_fv "$g" module2_sent) sent | duplicates 0, missing 0 | books: closed"
  echo "  (3) TWENTY USERS at once beside those two (ten verification jobs of $LOAD_VERIFY_ROWS rows, ten send jobs of $LOAD_SEND_SMALL_ROWS recipients)"
  for l in $(load_small_labels); do
    fl="$(grep -m1 "^{\"fact\":\"load_fair\",\"label\":\"$l\"" "$WORK/load/report.out" || true)"
    echo "      $l: took $(load_fv "$fl" took_s) s from its confirm to its end; the bound derived from this run is $(load_fv "$fl" bound_s) s (all the module's $(load_fv "$fl" backlog_rows) rows confirmed with it at $(load_fv "$fl" module_rate_per_s) rows/s, plus $(load_fv "$fl" lead_s) s before the module's first result, plus $LOAD_FAIR_SLACK_S s)"
  done
  echo "      no user's result is another's; no stale event; the leader lock is held by e2e-platform; the aggregates: $(grep '^{"fact":"load_aggregate"' "$WORK/load/report.out" | sed 's/^{"fact":"load_aggregate",//; s/}$//' | tr '\n' ';')"
  echo "  (4) CANCEL of a second job of $LOAD_CANCEL_ROWS lines while the others run"
  f="$(load_fact cancel load_cancel)"
  echo "      cancelled $(load_fv "$f" cancel_to_cancelled_db_s) s after the request (this program's clock: $(load_fv "$f" cancel_to_cancelled_client_s) s); the target is $(load_fv "$f" target_s) s and the margin for the load $(load_fv "$f" margin_s) s, so the bound is $(load_fv "$f" bound_s) s; module 1 had settled $(load_fv "$f" module_results_settled) rows and the cancel swept $(load_fv "$f" module_results_cancelled)"
  echo "  (5) PAGE LOADS, 20 users x 5 loads each (administrators: ${#LOAD_ADMIN_TAGS[@]} x 5), while the jobs ran; milliseconds of the load event, the bound is LOAD_P95_MS=$LOAD_P95_MS"
  echo "      page                loads  failed   p50    p95    max  | ready p95 | data p95"
  while IFS='|' read -r _ t row d mn md mx n vals; do printf '      %-18s %5s  %6s %6s %6s %6s  | %9s | %8s\n' "$t" "$row" "$d" "$mn" "$md" "$mx" "$n" "$vals"; done < <(printf '%s\n' "$LOAD_PAGES_ROWS" | grep '^PAGE|')
  echo "      console errors: $(printf '%s\n' "$LOAD_PAGES_ROWS" | sed -n 's/^TOTAL|[0-9]*|[0-9]*|\([0-9]*\)|.*/\1/p'); loads: $(printf '%s\n' "$LOAD_PAGES_ROWS" | sed -n 's/^TOTAL|\([0-9]*\)|.*/\1/p')"
  echo "  (6) MONEY at the end: platform.balance_drift, platform.reserve_overdrawn and platform.job_settlement_drift are empty; every reserve closed; every user's balance equals the grants less the charges (the OK lines above); the balance invariant gate is green"
  echo "      the rate limits are OFF in this stack (PLATFORM_RATE_LIMIT_ENABLED=false, read back from the running container): the numbers above are of a platform with no limiter in front of it"
  echo "  DIALS set for the run (system, name, the default, the value):"
  for t in "${LOAD_DIALS[@]}"; do IFS='|' read -r d row n mn <<< "$t"; printf '      %-9s %-36s default %-34s value %s\n' "$d" "$row" "$n" "$mn"; done
  echo "  TIMINGS of the stages (seconds):"
  for t in "${LOAD_TIMES[@]}"; do printf '      %-6s %s\n' "${t%%|*}" "${t#*|}"; done
  echo "  TIMEOUTS (seconds; each wait names what it waited for):"
  for t in "${LOAD_TIMEOUTS[@]}"; do printf '      %-80s %s\n' "${t%|*}" "${t##*|}"; done
}

# ── the scope ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# H_SCOPE=load: Postgres, the four migration chains, the install step after module 1's and the first admin (stages 1-4b ran), then the stages above and nothing else. It never returns (it exits with the run's own
# status; the EXIT trap tears the stack down).
load_scope_run() {
  LOAD_T0="$(date +%s)"
  : > "$WORK/load-ok.log"
  mkdir -p "$WORK/e2e-artifacts" "$WORK/e2e-fixtures" "$WORK/load" "$WORK/load-fixtures" "$WORK/load-artifacts"
  chmod 700 "$WORK/e2e-fixtures" "$WORK/load-fixtures"; chmod 777 "$WORK/load-artifacts"
  STAGE=services; banner L0 "scope load: the runner at realistic sizes: a 100000-row verification job, a send job to the sink, twenty users at once, a cancel of a second big job, the page loads under all of it"
  load_floor >/dev/null || die "the scope's floor line is missing"
  echo "  the budget: ${LOAD_SCOPE_BUDGET_S} s from now (the harness job's limit is 90 minutes); the load itself gets at most ${LOAD_MAIN_MAX_S} s and ${LOAD_TAIL_S} s are kept for the checks"
  load_phase L1 "the web app is built on the runner and the scenario program compiled"
  e2e_web
  load_build_scenario
  load_phase L2 "the login service (GoTrue) and its mail sink"
  gotrue_stage
  e2e_mail
  load_phase L3 "module 1 (m1j) asking the fixture DNS, no vendor; its drain batch raised through its operator API"
  load_m1
  load_m1_dials
  load_phase L4 "module 2 with twelve workers and its dials, the two sinks, module 3's Control"
  load_m2
  load_sinks
  load_m3
  load_phase L5 "the platform (the engine on, the app and the API from one origin) behind the TLS edge; the engine's dials read back"
  e2e_platform
  load_platform_dials
  load_phase L6 "twenty users, four administrators and the big jobs' users: logins, credits through the ledger, sending accounts"
  load_users
  load_phase L7 "a seed job for each of the twenty, and a send pilot that measures the sender and decides the big send's size"
  load_seeds
  load_pilot
  load_phase L8 "the load: the two big jobs, the twenty users' jobs, the cancelled job and the browser, all at once"
  load_main
  load_pages_wait
  load_phase L9 "the checks: the books, the sinks, the clock, the fairness, the drift views, the stale events, the leader lock"
  load_checks
  load_pages_check
  load_phase L10 "the balance invariant, the leak scan, the exposure check and the result"
  load_balance_gate
  load_ok rate_limits_off_acknowledged
  load_secret_leak
  load_exposure
  load_phase_end
  load_dials_check
  load_require_oks
  load_result_table
  STAGE=done
  echo
  echo "================ NOT CHECKED (scope load: what this run did not and could not vouch for)"
  load_not_checked
  echo
  echo "HARNESS RESULT: GREEN (scope load: ${#LOAD_OKS[@]} properties held; a verification job of $LOAD_BIG_VERIFY_ROWS lines, a send job of $LOAD_SEND_SIZE recipients, twenty users at once and a cancel of a second big job, the books closed and the sink exact; the figures are in LOAD RESULT above)"
  exit 0
}

load_not_checked() {
  cat <<'EOF'
  - ONE runner: a GitHub-hosted machine of a few vCPUs running the whole stack (the database, three modules' worth of services, twelve workers, the sinks, the browser and the platform) on one host. The numbers are of THIS runner and THIS stack;
    a production host, a separate database server, a network between the services and a real provider are not what they measure. Nothing here is a capacity claim for any other machine.
  - the rate limits are OFF (PLATFORM_RATE_LIMIT_ENABLED=false, like every harness stack): the platform's own limiter, GoTrue's per-address limits and a mailbox provider's limits are not in the numbers. The limiter's cost per request is not measured.
  - module 1 answers from a FIXTURE DNS with no SMTP stage and no vendor: a valid, a catch-all, a greylisted or a vendor answer never occurs, and the per-item cost of a real probe (an SMTP conversation of a second or more) is NOT in the rate;
    its single drainer settles about as fast as the fixture lets it, so a real day's verification rate is lower. Module 2 sends to a CONTROLLABLE SINK with no pause before its replies and with its pacing dials (the lanes, the tick, the per-lane delay)
    set as high as a test sink honestly allows: a real mailbox provider throttles, defers and bounces, and module 2's own defaults (three lanes, three to seven seconds between two sends) send about one message in five seconds per lane.
  - the dials are recorded one by one (LOAD DIALS): a number from this run holds for those values and for no other.
  - the size of the big send job is decided by a pilot at a percent of its rate: when the pilot's rate is low, the job is smaller than 100,000 and the table says so; a pilot is a measurement of ONE user with the sender to itself, and the job shares the sender with ten
    others at first.
  - the browser run measures the NAVIGATION TIMING of six screens with a cold cache and a fresh sign-in each, from a browser one hop from the platform on a private network with a self-signed TLS edge; a user's own network, a CDN, a warm cache and
    a real certificate chain are not in the numbers. Four administrators load the two admin screens five times each. A page's data may arrive after its load event (the table prints the time to its first data row too: it is not asserted).
  - 20 users is twenty LOGINS and twenty jobs, each user with ONE job in the main phase: a user with many jobs, a list near the engine's limit for every user and hours of load are not exercised. Module 3 is up and unused; the panic and kill switches, a
    kill of a service during the load and a restore under load are other scopes' (jobs, sendjobs, restore).
  - the cancelled job is cancelled when module 1 holds it, which behind 100,000 other rows means it has settled few or no rows of its own: the cancel's books are judged (every row one result, no charge for a row module 1 did not settle), but the money half of
    the cancel of a job that had settled a great many rows is the jobs scope's J8 proof.
  - the fairness bound is DERIVED from the run (the time the module needs for all the work confirmed with a job at its measured rate, plus the time before the module's first result, plus a slack): it proves no small job outlived the whole drain of its
    module, not that a small job overtakes a big one: module 1 claims by domain across every job and module 2 gets its rows one call each, so a small job ends with the big one it shares the module with (Docs/load-test.md, "The bounds").
EOF
  echo "NOT CHECKED: any other machine, the rate limits ON, a real DNS or SMTP probe, a real mailbox provider, a warm cache or a real network for the page loads, more than one job per user, hours of load, a kill during the load"
}
