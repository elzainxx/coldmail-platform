#!/usr/bin/env bash
# stage-selftest.sh — proves the checks of tests/harness/load/stage.sh go RED, for the reason they name, and stay green on a good input; and that the files of the load scope agree with each other (the properties the Go
# commands print and the ones the stage requires, the floor, the compose overlay, the dials, the wiring in run.sh and the workflows, the page-timing script and its statistics). No Docker, no Go build, no database: the
# functions are sourced and run against stand-ins for docker, docker compose, psql and the scenario program; the statistics of the page-timing script run in `node`. What it covers:
#   load_size_for        the size of the big send job from the pilot's rate: the whole 100,000 when it fits, the largest size that fits when not, the floor of 20,000 when less fits, never above the maximum, never below the floor,
#                        never smaller for a faster rate; a rate of 0 uses the floor and says so
#   load_floor           reads the scope's floor from tests/floors-harness.txt; red when the line is missing, says 0 or is not a number
#   load_require_oks     green only when every property of LOAD_OKS was printed exactly once and nothing else was (one case per property: red naming it when it is missing)
#   load_pages_check     green on a good summary; red, naming the page, when a p95 is over the bound or missing, a page was loaded too few times, a load failed, the console reported an error or a page is not in the summary
#   load_dials_check, load_dials_of, load_platform_dials, load_mint, load_m2_workers, load_secret_leak, load_join, load_fixtures_write, load_fact
#   stats.mjs            the nearest-rank percentile (a p95 of twenty samples is the nineteenth), the summary, the bound, the RFC 6238 vector of the one-time password and the freshness of its codes
#   consistency          the Go lists of properties and the stage's; the floor; the overlay's services, variables, ports and pins; the dials the stage names and the dials the overlay sets and the ones Docs/config-reference.md lists;
#                        run.sh's wiring (the alias of the scope, its dormancy executed on the real text, the guards); the workflows; the commands of the scenario program; the routes the page script loads
# NOT covered here (they need a Linux host with Docker): the real docker compose (the merged configuration is checked only when CI=true), Playwright's Chromium, the stack itself, the pace of any service.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; HARNESS="$(cd "$HERE/.." && pwd)"; ROOT="$(cd "$HARNESS/../.." && pwd)"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
MIN=60; cases=0; ok=0; bad=0
verdict() { # label want-rc want-substring out rc [forbidden-substring]
  local label="$1" want="$2" sub="$3" out="$4" rc="$5" forbid="${6:-}" n f=0
  cases=$((cases+1))
  n=$(printf '%s\n' "$out" | grep -c -F -- "$sub" || true)
  if [ -n "$forbid" ] && printf '%s\n' "$out" | grep -q -F -- "$forbid"; then f=1; fi
  if [ "$rc" -eq "$want" ] && [ "$n" -ge 1 ] && [ "$f" -eq 0 ]; then ok=$((ok+1)); echo "  ok [$label] rc=$rc — $sub"
  else bad=$((bad+1)); echo "  MISMATCH [$label]: rc=$rc (want $want), substring '$sub' found $n times${forbid:+, forbidden text present: $f}"; printf '%s\n' "$out" | sed 's/^/      | /'; fi
}

# a token-shaped string is built here, never stored: a committed file holds none (the secret scanner would be right to say so)
b64u() { printf '%s' "$1" | base64 | tr '+/' '-_' | tr -d '=
'; }
FAKE_JWT="$(b64u '{"alg":"HS256","typ":"JWT"}').$(b64u '{"sub":"stand-in","role":"authenticated"}').$(b64u 'a-signature-of-some-length')"
# the stand-ins for what run.sh and the other stages define
cat > "$T/env.sh" <<'EOF'
die() { echo "DIE: $*"; exit 1; }
banner() { echo "BANNER [$1] $2"; }
mask() { echo "MASKED ${#1} chars" >> "$WORK/mask.log"; }
DC() { echo "DC called: $*" >&2; return 1; }
E2E_JWT_SHAPE='eyJ[A-Za-z0-9_-]{5,}\.eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}'
EOF
RUNSH="$HARNESS/run.sh"; STG="$HERE/stage.sh"; COMPOSE="$HARNESS/docker-compose.load.yml"
fresh() { rm -rf "$T/w"; mkdir -p "$T/w/load" "$T/w/load-artifacts" "$T/pd/tests" "$T/pd/scripts"; W="$T/w"; }
mkpd() { mkdir -p "$T/pd/tests" "$T/pd/scripts"; cp "$ROOT/scripts/check-test-floors.sh" "$T/pd/scripts/"; }
mkpd
# the properties of the scope, as the stage names them
OKS="$( . "$T/env.sh"; WORK="$T"; . "$STG"; printf '%s\n' "${LOAD_OKS[@]}" )"
NOKS="$(printf '%s\n' "$OKS" | wc -l | tr -d ' ')"

# ── load_size_for: the pure arithmetic of the big send's size ──
sz() { ( . "$T/env.sh"; WORK="$T"; . "$STG"; load_size_for "$@" ); }
out="$(sz 100 2100 70 20000 100000 20000)"
verdict "size: a fast sender takes the whole 100,000" 0 "100000|the pilot measured 100.0 messages a second" "$out" 0
out="$(sz 40 2100 70 20000 100000 20000)"
verdict "size: a middling sender takes the largest size that fits, rounded down to a thousand" 0 "38000|" "$out" 0
verdict "size: ... and says why" 0 "the largest size that fits is 38000" "$out" 0
out="$(sz 20 2100 70 20000 100000 20000)"
verdict "size: a slow sender gets the floor of 20,000 and the answer says it may not finish" 0 "20000|" "$out" 0
verdict "size: ... naming the floor" 0 "less than the floor of 20000 fits" "$out" 0
out="$(sz 0 2100 70 20000 100000 20000)"
verdict "size: a rate of 0 uses the floor and says no rate was measured" 0 "no rate was measured" "$out" 0
bounds="$(for r in 1 5 10 20 30 50 80 100 150 300 1000; do sz "$r" 2100 70 20000 100000 20000 | cut -d'|' -f1; done | awk '$1 < 20000 || $1 > 100000 {bad++} END {print bad+0}')"
verdict "size: never below the floor and never above the maximum, at eleven rates" 0 "0" "$bounds" 0
mono="$(prev=0; for r in 1 5 10 20 30 50 80 100 150 300; do v="$(sz "$r" 2100 70 20000 100000 20000 | cut -d'|' -f1)"; [ "$v" -ge "$prev" ] || echo "NOT MONOTONE at $r"; prev="$v"; done; echo done)"
verdict "size: a faster rate never gives a smaller job" 0 "done" "$mono" 0 "NOT MONOTONE"
verdict "size: control: two rates give two answers (the function can say different things)" 0 "differ" "$([ "$(sz 100 2100 70 20000 100000 20000)" != "$(sz 20 2100 70 20000 100000 20000)" ] && echo differ || echo same)" 0

# ── load_floor ──
floor_run() { # floors-file-content
  printf '%s\n' "$1" > "$T/pd/tests/floors-harness.txt"
  ( . "$T/env.sh"; WORK="$T"; PLATFORM_DIR="$T/pd"; . "$STG"; v="$(load_floor)" || exit 1; echo "FLOOR=$v" ) 2>&1
}
out="$(floor_run 'go|x|617
# scope|restore|6
# scope|load|32')"; rc=$?
verdict "load_floor reads the scope's own line (not the restore scope's)" 0 "FLOOR=32" "$out" "$rc"
out="$(floor_run 'go|x|617
# scope|restore|6')"; rc=$?
verdict "load_floor is red when the file has no line for the scope" 1 "has no line '# scope|load|N'" "$out" "$rc"
out="$(floor_run '# scope|load|0')"; rc=$?
verdict "load_floor is red when the floor is 0 (a floor of 0 lets a scope that proved nothing pass)" 1 "has no line '# scope|load|N' with N >= 1" "$out" "$rc"
out="$(floor_run '# scope|load|many')"; rc=$?
verdict "load_floor is red when the number is not a number" 1 "has no line" "$out" "$rc"

# ── load_require_oks: every property exactly once ──
req_run() { # case: good | missing:<name> | twice:<name> | extra | belowfloor
  fresh
  printf '%s\n' "$OKS" > "$W/load-ok.log"
  case "$1" in
    missing:*) grep -vx "${1#missing:}" "$W/load-ok.log" > "$W/x" || true; mv "$W/x" "$W/load-ok.log";;
    twice:*) echo "${1#twice:}" >> "$W/load-ok.log";;
    extra) echo "a_property_nobody_named" >> "$W/load-ok.log";;
  esac
  printf '%s\n' "go|x|617" "# scope|load|$([ "$1" = belowfloor ] && echo $((NOKS+5)) || echo "$NOKS")" > "$T/pd/tests/floors-harness.txt"
  ( . "$T/env.sh"; WORK="$W"; PLATFORM_DIR="$T/pd"; . "$STG"; load_require_oks; echo "REQ-DONE" ) 2>&1
}
out="$(req_run good)"; rc=$?
verdict "load_require_oks: every property printed once, the floor agrees" 0 "all $NOKS properties printed their OK line exactly once" "$out" "$rc"
for name in $OKS; do
  out="$(req_run "missing:$name")"; rc=$?
  verdict "load_require_oks is red, naming '$name', when it was not printed" 1 "the property '$name' was printed 0 time(s)" "$out" "$rc" "REQ-DONE"
done
out="$(req_run "twice:every_job_ended_as_expected")"; rc=$?
verdict "load_require_oks is red when a property was printed twice" 1 "was printed 2 time(s)" "$out" "$rc" "REQ-DONE"
out="$(req_run extra)"; rc=$?
verdict "load_require_oks is red when a line this stage does not know was printed" 1 "a line this stage does not know" "$out" "$rc" "REQ-DONE"
out="$(req_run belowfloor)"; rc=$?
verdict "load_require_oks is red when the floor asks for more properties than the scope names" 1 "asks for at least" "$out" "$rc" "REQ-DONE"

# ── load_pages_check: the bound, the console, every load made ──
pages_run() { # variant: good | slow | nullp95 | missing | fewloads | failed | consoleerr | oneadmin
  fresh
  P="$1" node -e '
    const v = process.env.P
    const mk = (loads, p95, extra = {}) => ({ loads, failed: 0, load: { n: loads, p50: 800, p95, max: p95 + 500 }, ready: { n: loads, p50: 900, p95: p95 + 100, max: 4000 }, dataReady: { n: loads, p50: 1000, p95: p95 + 200, max: 4500 }, ...extra })
    const pages = { signin: mk(100, 700), dashboard: mk(100, 900), jobs: mk(100, 1100), job_detail: mk(100, 1300), admin_users: mk(20, 1500), admin_monitoring: mk(20, 1600) }
    if (v === "slow") pages.jobs = mk(100, 3500)
    if (v === "nullp95") pages.dashboard.load.p95 = null
    if (v === "missing") delete pages.admin_monitoring
    if (v === "fewloads") pages.signin = mk(99, 700)
    if (v === "failed") pages.job_detail.failed = 2
    const errors = v === "consoleerr" ? 3 : 0
    process.stdout.write(JSON.stringify({ loads: 360, failed_loads: 0, errors, expected_401: 100, pages }))
  ' > "$W/load-artifacts/pages-summary.json"
  printf '%s\n' "  pages: round 5 of 5" "  error in jobs u03 round 2: console: Failed to load resource (/v1/jobs)" > "$W/load/pages.out"
  ( . "$T/env.sh"; WORK="$W"; . "$STG"; LOAD_USERS_VERIFY=10; LOAD_USERS_SEND=10; LOAD_PAGES_ROUNDS=5; LOAD_ADMIN_TAGS=(a b c d); LOAD_P95_MS=3000
    load_pages_check; echo "PAGES-DONE"; cat "$WORK/load-ok.log" | tr '\n' ' ' ) 2>&1
}
out="$(pages_run good)"; rc=$?
verdict "load_pages_check: a good summary passes the three properties" 0 "every_page_loaded_by_every_user_every_round no_console_error_in_any_load page_p95_within_the_bound" "$out" "$rc"
out="$(pages_run slow)"; rc=$?
verdict "load_pages_check is red, naming the page, when a p95 is over the bound" 1 "over LOAD_P95_MS=3000 ms for: jobs(p95 3500 ms)" "$out" "$rc" "PAGES-DONE"
out="$(pages_run nullp95)"; rc=$?
verdict "load_pages_check is red when a page has no p95 at all" 1 "dashboard(p95 null ms)" "$out" "$rc" "PAGES-DONE"
out="$(pages_run missing)"; rc=$?
verdict "load_pages_check is red when a page is not in the summary" 1 "names 5 pages, want 6" "$out" "$rc" "PAGES-DONE"
out="$(pages_run fewloads)"; rc=$?
verdict "load_pages_check is red when a page was loaded too few times (20 users x 5 rounds = 100)" 1 "signin(99 loads, want 100)" "$out" "$rc" "PAGES-DONE"
out="$(pages_run failed)"; rc=$?
verdict "load_pages_check is red when a load failed" 1 "job_detail(2 failed)" "$out" "$rc" "PAGES-DONE"
out="$(pages_run consoleerr)"; rc=$?
verdict "load_pages_check is red when the JS console reported an error (and names how many)" 1 "reported 3 error(s)" "$out" "$rc" "PAGES-DONE"

# ── load_dials_check and load_dials_of ──
dials_run() { # variant: good | nodefault | few
  fresh
  ( . "$T/env.sh"; WORK="$W"; . "$STG"
    n=13; [ "$1" != few ] || n=5
    for i in $(seq 1 $n); do load_dial_note sys "dial$i" 10 20 >/dev/null; done
    [ "$1" != nodefault ] || LOAD_DIALS+=("m2|broken||5")
    load_dials_check; echo DIALS-DONE ) 2>&1
}
out="$(dials_run good)"; rc=$?
verdict "load_dials_check: thirteen dials with a default and a value pass" 0 "OK all_dials_recorded" "$out" "$rc"
out="$(dials_run nodefault)"; rc=$?
verdict "load_dials_check is red, naming the dial, when one has no default" 1 "the dial 'm2|broken||5' was recorded without a default or a value" "$out" "$rc" "DIALS-DONE"
out="$(dials_run few)"; rc=$?
verdict "load_dials_check is red when too few dials were recorded (a dial was set and not noted)" 1 "only 5 dial(s) were recorded" "$out" "$rc" "DIALS-DONE"
fresh
printf '%s\n' '{"fact":"dial","system":"m1","name":"queue_drain_batch_size","default":10,"before":10,"value":100,"source":"override","changed":true}' '{"fact":"dial","system":"m2","name":"retry_backoff_schedule","default":{"ladder_seconds":[30,120,600],"max_seconds":600},"before":{"ladder_seconds":[1,1,1],"max_seconds":1},"value":{"ladder_seconds":[30,120,600],"max_seconds":600},"source":"override","changed":true}' > "$W/load/d.out"
out="$( . "$T/env.sh"; WORK="$W"; . "$STG"; load_dials_of d; printf '%s\n' "${LOAD_DIALS[@]}" )"; rc=$?
verdict "load_dials_of: a number stays a number" 0 "m1|queue_drain_batch_size|10|100" "$out" "$rc"
verdict "load_dials_of: an object is kept whole (the module's own default of the retry ladder)" 0 'm2|retry_backoff_schedule|{"ladder_seconds":[30,120,600],"max_seconds":600}|{"ladder_seconds":[30,120,600],"max_seconds":600}' "$out" "$rc"

# ── load_platform_dials: read back from the running container ──
plat_run() { # variant: good | missing | nolimit
  fresh
  ( . "$T/env.sh"; WORK="$W"; . "$STG"
    jobs_cid() { echo cid; }
    docker() { case "$1" in inspect)
      printf '%s\n' PLATFORM_JOB_TICK_MS=500 PLATFORM_JOB_SETTLE_INTERVAL_SEC=3 PLATFORM_JOB_BACKOFF_CAP_SEC=10 PLATFORM_JOB_SUBMIT_BATCH=1000 PLATFORM_JOB_SUBMIT_CONCURRENCY=16
      [ "$1_$STUB" = inspect_nolimit ] || echo PLATFORM_RATE_LIMIT_ENABLED=false
      [ "$STUB" != missing ] || :;; esac; }
    STUB="$1"
    if [ "$1" = missing ]; then docker() { printf '%s\n' PLATFORM_JOB_TICK_MS=1500 PLATFORM_RATE_LIMIT_ENABLED=false; }; fi
    load_platform_dials; echo "PLAT-DONE: ${#LOAD_DIALS[@]} dials" ) 2>&1
}
out="$(plat_run good)"; rc=$?
verdict "load_platform_dials: the five dials the overlay sets are read back from the container" 0 "PLAT-DONE: 5 dials" "$out" "$rc"
verdict "load_platform_dials: ... each noted with its default and its value" 0 "LOAD DIAL  platform  PLATFORM_JOB_TICK_MS  default=1500  value=500" "$out" "$rc"
out="$(plat_run missing)"; rc=$?
verdict "load_platform_dials is red when a dial did not reach the container" 1 "does not have PLATFORM_JOB_TICK_MS=500" "$out" "$rc" "PLAT-DONE"
out="$(plat_run nolimit)"; rc=$?
verdict "load_platform_dials is red when the stack does not say its rate limits are off (the acknowledgement must be true)" 1 "PLATFORM_RATE_LIMIT_ENABLED=false" "$out" "$rc" "PLAT-DONE"

# ── load_mint: eleven workers' credentials, masked, none printed ──
mint_run() { # variant: good | nokey
  fresh; : > "$W/harness.env"; chmod 600 "$W/harness.env"
  ( . "$T/env.sh"; WORK="$W"; . "$STG"
    M2_ADMIN_KEY=adminkey; M2_TOKEN=svctoken; M2_WORKER_TOKEN=workertoken
    load_uuid() { echo "00000000-0000-4000-8000-0000000000$((10 + RANDOM % 80))"; }
    [ "$1" != nokey ] || M2_ADMIN_KEY=""
    n=0; mint() { n=$((n+1)); printf 'ADMIN_API_KEY=tok%s0123456789abcdef\nADMIN_API_KEY_HASH=hash%s$2a$10$xyz\n' "$n" "$n"; }
    field() { grep "^$1=" | head -1 | sed "s/^$1=//; s/ .*//"; }
    load_mint; echo "MINT-DONE" ) 2>&1
}
out="$(mint_run good)"; rc=$?
verdict "load_mint: eleven workers are minted and nothing is printed of them" 0 "minted for the load scope: 11 module 2 worker ids and tokens" "$out" "$rc" "tok1"
verdict "load_mint: the env file holds an id and a token for each of workers 2 to 12" 0 "22" "$(grep -c '^H_LOAD_M2_W' "$T/w/harness.env")" 0
verdict "load_mint: ... and no bcrypt hash (it stays in the shell)" 0 "0" "$(grep -c 'hash' "$T/w/harness.env")" 0
verdict "load_mint: twenty-two values were masked (eleven tokens and eleven hashes) before anything held them" 0 "22" "$(wc -l < "$T/w/mask.log" | tr -d ' ')" 0
out="$(mint_run nokey)"; rc=$?
verdict "load_mint is red when module 2's operator key is not set (it runs after m2w_mint)" 1 "load_mint runs after m2w_mint" "$out" "$rc" "MINT-DONE"

# ── load_m2_workers: the heartbeat count ──
wk_run() { # variant: good | short
  fresh
  ( . "$T/env.sh"; WORK="$W"; . "$STG"; M2W_SYSTEM_USER=sys; LOAD_M2_WORKERS=4; LOAD_T_WORKERS_S=4
    for i in 2 3 4; do LOAD_W_ID[$i]="id$i"; LOAD_W_HASH[$i]="hash$i"; done
    sleep() { :; }
    DC() { echo "DC $*" >> "$WORK/dc.log"; return 0; }
    psql_su() { case "$1" in *clock_timestamp*) echo "2026-01-01 00:00:00";; INSERT*) echo "$1" >> "$WORK/sql.log";; *count*) [ "$STUB" = good ] && echo 4 || echo 2;; esac; }
    STUB="$1"
    load_m2_workers; echo "WK-DONE" ) 2>&1
}
out="$(wk_run good)"; rc=$?
verdict "load_m2_workers: all workers heartbeat and the count is said" 0 "module 2: 4 workers registered and heartbeating" "$out" "$rc"
verdict "load_m2_workers: a box row is seeded for each of the extra workers BEFORE they start" 0 "3" "$(grep -c 'INSERT INTO send_managed.boxes' "$T/w/sql.log")" 0
verdict "load_m2_workers: the extra workers are built (from the cache) and started in two commands" 0 "DC build load-m2-worker-2 load-m2-worker-3 load-m2-worker-4" "$(cat "$T/w/dc.log")" 0
out="$(wk_run short)"; rc=$?
verdict "load_m2_workers is red, saying how many heartbeated, when some never do" 1 "only 2 of module 2's 4 workers heartbeated" "$out" "$rc" "WK-DONE"

# ── load_join and load_fact ──
join_run() { # variant: good | failed | hung
  fresh
  ( . "$T/env.sh"; WORK="$W"
    . "$STG"
    for n in one two; do
      ( if [ "$1" = hung ] && [ "$n" = two ]; then sleep 30; fi; [ "$1" = failed ] && [ "$n" = two ] && { echo 1 > "$WORK/load/$n.rc"; echo "boom of two" > "$WORK/load/$n.err"; exit 0; }; echo 0 > "$WORK/load/$n.rc" ) &
      LOAD_BG_PIDS+=("$!"); LOAD_BG_NAMES+=("$n")
    done
    load_join "the stand-ins to end" 3; echo "JOIN-DONE" ) 2>&1
}
out="$(join_run good)"; rc=$?
verdict "load_join: commands that all end with status 0 pass" 0 "JOIN-DONE" "$out" "$rc"
out="$(join_run failed)"; rc=$?
verdict "load_join is red, naming the command that failed and its reason" 1 "the scenario program failed in: two(exit 1) — the first said: boom of two" "$out" "$rc" "JOIN-DONE"
out="$(join_run hung)"; rc=$?
verdict "load_join is red, naming what it waited for, when a command does not end in time" 1 "timed out after 3 s waiting for: the stand-ins to end (1 of 2 commands still running)" "$out" "$rc" "JOIN-DONE"
fresh
printf '%s\n' '{"fact":"load_job","label":"v01","job":"j1","rows":5}' '{"fact":"load_job","label":"v02","job":"j2","rows":6}' > "$W/load/job-x.out"
out="$( . "$T/env.sh"; WORK="$W"; . "$STG"; jobs_get() { printf '%s' "$1" | sed -n "s/.*\"$2\":\"\{0,1\}\([^\",}]*\).*/\1/p" | head -1; }; echo "first=$(jobs_get "$(load_fact job-x load_job)" job) second=$(jobs_get "$(load_fact job-x load_job v02)" job)" )"
verdict "load_fact: with no label the first fact, with a label the fact of that label" 0 "first=j1 second=j2" "$out" 0

# ── the fixtures file of the browser run ──
fx_run() { # variant: good | nopw
  fresh; mkdir -p "$W/load-fixtures"
  ( . "$T/env.sh"; WORK="$W"; . "$STG"
    LOAD_USERS_VERIFY=1; LOAD_USERS_SEND=1; LOAD_ADMIN_TAGS=(a)
    for i in 1 2; do LOAD_U_EMAIL[$i]="u$i@example.test"; LOAD_U_PW[$i]="pw$i"; LOAD_JOB[seed0$i]="job$i"; done
    [ "$1" != nopw ] || LOAD_U_PW[2]=""
    E2E_ADMIN_EMAIL_a=a@example.test; E2E_ADMIN_PW_a=apw; E2E_ADMIN_CODE_a=acode
    load_fixtures_write; echo "FX-DONE"; cat "$W/load-fixtures/pages.json" ) 2>&1
}
out="$(fx_run good)"; rc=$?
verdict "load_fixtures_write: the users and the administrators are written with a job and a code" 0 '"job_id":"job2"' "$out" "$rc"
verdict "load_fixtures_write: ... the administrator's enrolment code is there" 0 '"enrol_code":"acode"' "$out" "$rc"
out="$(fx_run nopw)"; rc=$?
verdict "load_fixtures_write is red, naming the member, when a user has no password" 1 "fixtures: u02 has no password" "$out" "$rc" "FX-DONE"

# ── load_secret_leak ──
leak_run() { # variant: clean | token-in-m2 | jwt-in-gotrue | user-pw | outfile
  fresh
  ( . "$T/env.sh"; WORK="$W"; . "$STG"
    LOAD_USERS_VERIFY=1; LOAD_USERS_SEND=1; LOAD_ADMIN_TAGS=(a); LOAD_M2_WORKERS=3; LOAD_WORKER_SVCS=(load-m2-worker-2 load-m2-worker-3)
    for i in 2 3; do LOAD_W_TOKEN[$i]="worker-token-$i-0123456789abcdef"; done
    for i in 1 2; do LOAD_U_PW[$i]="user-password-$i-0123456789"; done
    e2e_infra_secrets() { for i in $(seq 1 30); do echo "infra-secret-$i-0123456789abcdef"; done; }
    e2e_user_secrets() { for i in $(seq 1 10); do echo "e2e-user-secret-$i-0123456789"; done; }
    DC() { if [ "$1" = logs ]; then echo "log of $3"; [ "$STUB" = token-in-m2 ] && [ "$3" = m2 ] && echo "boot with worker-token-2-0123456789abcdef"; [ "$STUB" = jwt-in-gotrue ] && [ "$3" = gotrue ] && echo "Bearer $FAKE_JWT"; [ "$STUB" = user-pw ] && [ "$3" = e2e-platform ] && echo "password user-password-2-0123456789"; return 0; fi; return 1; }
    STUB="$1"
    [ "$1" != outfile ] || echo "user-password-1-0123456789" > "$WORK/load/books.out"
    load_secret_leak; echo "LEAK-DONE" ) 2>&1
}
out="$(leak_run clean)"; rc=$?
verdict "load_secret_leak: clean logs are green and it says how many services and files it read" 0 "appears in the logs of 13 services" "$out" "$rc"
verdict "load_secret_leak: ... and the property is printed" 0 "OK no_secret_in_any_log" "$out" "$rc"
out="$(leak_run token-in-m2)"; rc=$?
verdict "load_secret_leak: red, naming the service and never the text, when a worker's token is in module 2's log" 1 "appears in the log of m2" "$out" "$rc" "worker-token-2"
out="$(leak_run jwt-in-gotrue)"; rc=$?
verdict "load_secret_leak: red when something shaped like a JWT is in a log" 1 "shaped like a JWT appears in the log of gotrue" "$out" "$rc" "eyJhbGci"
out="$(leak_run user-pw)"; rc=$?
verdict "load_secret_leak: red when a load user's password is in the platform's log" 1 "appears in the log of e2e-platform" "$out" "$rc" "user-password-2"
out="$(leak_run outfile)"; rc=$?
verdict "load_secret_leak: red when a secret is in a file the scenario program wrote" 1 "appears in load/books.out" "$out" "$rc" "user-password-1"

# ── the page-timing script's statistics (node) ──
cp "$HERE/stats.mjs" "$T/stats.mjs"
cat > "$T/stats-test.mjs" <<'EOF'
import { percentile, summarize, summarizePages, overBound, base32Decode, hotp, freshCode, candidateSteps } from './stats.mjs'
const out = []
const to20 = Array.from({ length: 20 }, (_, i) => i + 1)
out.push('p95-of-20=' + percentile(to20, 95), 'p50-of-20=' + percentile(to20, 50), 'p100=' + percentile(to20, 100), 'p95-of-1=' + percentile([7], 95), 'empty=' + percentile([], 95))
out.push('unsorted=' + percentile([9, 1, 5, 3, 7], 50), 'summary=' + JSON.stringify(summarize([10, 20, 30])))
let threw = 'no'
try { percentile([1], 0) } catch { threw = 'yes' }
out.push('p0-throws=' + threw)
const s = summarizePages([{ page: 'a', load_ms: 100, ok: true }, { page: 'a', load_ms: 3500, ok: true }, { page: 'b', load_ms: null, ok: false }])
out.push('over=' + JSON.stringify(overBound(s, 3000)), 'over-high-bound=' + JSON.stringify(overBound(s, 4000)))
out.push('rfc6238=' + hotp(base32Decode('GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ'), 1, 6))
const used = new Set()
const clock = { now: () => 1000 * 30 * 1000 + 5000, sleep: async () => { throw new Error('slept') } }
const a = await freshCode('GEZDGNBVGY3TQOJQ', used, clock), b = await freshCode('GEZDGNBVGY3TQOJQ', used, clock), c = await freshCode('GEZDGNBVGY3TQOJQ', used, clock)
out.push('three-distinct=' + (new Set([a, b, c]).size === 3), 'steps=' + candidateSteps(1000 * 30 * 1000 + 5000).length)
let slept = 'no'
try { await freshCode('GEZDGNBVGY3TQOJQ', used, clock) } catch { slept = 'yes' }
out.push('fourth-waits=' + slept)
console.log(out.join('\n'))
EOF
nout="$(cd "$T" && node stats-test.mjs 2>&1)"; nrc=$?
verdict "stats.mjs: the p95 of twenty samples is the nineteenth (nearest rank)" 0 "p95-of-20=19" "$nout" "$nrc"
verdict "stats.mjs: the median of twenty is the tenth" 0 "p50-of-20=10" "$nout" "$nrc"
verdict "stats.mjs: p100 is the largest, a single sample is its own p95" 0 "p100=20" "$nout" "$nrc"
verdict "stats.mjs: ... a single sample is its own p95" 0 "p95-of-1=7" "$nout" "$nrc"
verdict "stats.mjs: an empty list has no percentile (null, never 0)" 0 "empty=null" "$nout" "$nrc"
verdict "stats.mjs: the list need not be sorted" 0 "unsorted=5" "$nout" "$nrc"
verdict "stats.mjs: the summary" 0 'summary={"n":3,"p50":20,"p95":30,"max":30}' "$nout" "$nrc"
verdict "stats.mjs: a p of 0 is refused" 0 "p0-throws=yes" "$nout" "$nrc"
verdict "stats.mjs: the pages over the bound are named, a page with no number among them" 0 'over=[{"page":"a","p95":3500},{"page":"b","p95":null}]' "$nout" "$nrc"
verdict "stats.mjs: control: a bound above the slow page names only the page with no number" 0 'over-high-bound=[{"page":"b","p95":null}]' "$nout" "$nrc"
verdict "stats.mjs: the RFC 6238 test vector (step 1 of the 20-byte secret) is 287082" 0 "rfc6238=287082" "$nout" "$nrc"
verdict "stats.mjs: three codes asked at one instant are three different steps" 0 "three-distinct=true" "$nout" "$nrc"
verdict "stats.mjs: a fourth code at that instant waits for the next step (it would sleep)" 0 "fourth-waits=yes" "$nout" "$nrc"
verdict "stats.mjs: with ten seconds left in the step there are three candidate steps" 0 "steps=3" "$nout" "$nrc"
node --check "$HERE/pages.mjs" > "$T/check.log" 2>&1; crc=$?
verdict "pages.mjs: parses as a module" 0 "" "x$(cat "$T/check.log")" "$crc"

# ── consistency: the Go lists and the stage's ──
golist() { # name: the members of `var <name> = []string{...}` in load*.go
  cat "$HARNESS"/jobscenario/load*.go | awk -v n="var $1 = " 'index($0, n) == 1 {f=1; next} f && /^}/ {exit} f {gsub(/[ \t",]/, ""); if ($0 != "") print}'
}
for lst in loadBookOKs loadSinkOKs loadCancelOKs loadFairOKs; do
  got="$(golist "$lst" | tr '\n' ' ')"
  verdict "consistency: the Go list $lst is non-empty and every member is in the stage's LOAD_OKS" 0 "all-in" "$([ -n "$got" ] && for m in $got; do printf '%s\n' "$OKS" | grep -qx "$m" || { echo "$m is not in LOAD_OKS"; exit; }; done; [ -n "$got" ] && echo all-in || echo "empty list")" 0
done
go_all="$( { golist loadBookOKs; golist loadSinkOKs; golist loadCancelOKs; golist loadFairOKs; } | sort | tr '\n' ' ')"
own="$(grep -oE 'load_ok [a-z_0-9]+' "$STG" | grep -v 'load_ok "\$' | sed 's/^load_ok //' | sort -u | tr '\n' ' ')"
all_stage="$(printf '%s\n' "$OKS" | sort | tr '\n' ' ')"
verdict "consistency: LOAD_OKS is exactly the Go commands' properties plus the ones the stage prints itself" 0 "equal" "$([ "$all_stage" = "$(printf '%s\n' $go_all $own | sort -u | tr '\n' ' ')" ] && echo equal || echo "stage: $all_stage // go+own: $(printf '%s\n' $go_all $own | sort -u | tr '\n' ' ')")" 0
verdict "consistency: the stage prints eight properties itself" 0 "8" "$(printf '%s\n' $own | grep -c .)" 0
floorN="$(sed -n 's/^# scope|load|\([0-9][0-9]*\)$/\1/p' "$ROOT/tests/floors-harness.txt")"
verdict "consistency: the floor in tests/floors-harness.txt equals the number of properties" 0 "$NOKS" "$floorN" 0
verdict "consistency: the full run's floor line is still there, once" 0 "1" "$(grep -c '^go|' "$ROOT/tests/floors-harness.txt")" 0
verdict "consistency: the properties are unique" 0 "$NOKS" "$(printf '%s\n' "$OKS" | sort -u | wc -l | tr -d ' ')" 0

# ── consistency: the commands of the scenario program ──
for c in load-ready load-job load-wait load-cancel load-books load-sink load-sink-reset load-report load-dial; do
  verdict "consistency: main.go registers $c and runLoad handles it" 0 "both" "$(grep -q "\"$c\"" "$HARNESS/jobscenario/main.go" && grep -q "case \"$c\":" "$HARNESS/jobscenario/load.go" && grep -q "|$c[|>]" "$HARNESS/jobscenario/main.go" && echo both || echo missing)" 0
done
verdict "consistency: every command the stage runs is one the program has" 0 "known" "$(miss=""; for c in $(grep -oE 'load_(scn|bg) [a-z0-9-]+ (load-[a-z-]+)' "$STG" | awk '{print $3}' | sort -u); do grep -q "case \"$c\":" "$HARNESS/jobscenario/load.go" || miss="$miss $c"; done; [ -z "$miss" ] && echo known || echo "unknown:$miss")" 0
verdict "consistency: the stage runs the commands it needs (ready, job, wait, cancel, books, sink, sink-reset, report, dial)" 0 "9" "$(grep -oE 'load-(ready|job|wait|cancel|books|sink-reset|sink|report|dial)( |$)' "$STG" | sed 's/ $//' | sort -u | wc -l | tr -d ' ')" 0
verdict "consistency: the jobscenario files are behind the build tag harness" 0 "all" "$(for f in "$HARNESS"/jobscenario/load*.go; do [ "$(head -1 "$f")" = "//go:build harness" ] || { echo "$f"; exit; }; done; echo all)" 0
verdict "consistency: the big job's size never exceeds the job API's limit (Docs/config-reference.md PLATFORM_JOB_MAX_ROWS default)" 0 "100000" "$(sed -n 's/^| `PLATFORM_JOB_MAX_ROWS` | `\([0-9]*\)`.*/\1/p' "$ROOT/Docs/config-reference.md" | head -1)" 0
verdict "consistency: the stage's maximum send size equals that limit" 0 "100000" "$( . "$T/env.sh"; WORK="$T"; . "$STG"; echo "$LOAD_SEND_MAX_ROWS" )" 0
verdict "consistency: the floor of 10,000 is the one the first load run set" 0 "10000" "$( . "$T/env.sh"; WORK="$T"; . "$STG"; echo "$LOAD_SEND_MIN_ROWS" )" 0
verdict "consistency: an account's daily limit is within module 2's ceiling of 100,000" 0 "ok" "$( . "$T/env.sh"; WORK="$T"; . "$STG"; [ "$LOAD_M2_DAILY_BIG" -le 100000 ] && [ "$LOAD_M2_DAILY_SMALL" -le 100000 ] && [ $((LOAD_M2_DAILY_BIG * LOAD_M2_BIG_ACCOUNTS)) -ge "$LOAD_SEND_MAX_ROWS" ] && echo ok || echo "daily limits $LOAD_M2_DAILY_SMALL/$LOAD_M2_DAILY_BIG x $LOAD_M2_BIG_ACCOUNTS" )" 0
verdict "consistency: the sinks' urls name the services of the overlay and the base file" 0 "named" "$( . "$T/env.sh"; WORK="$T"; . "$STG"; [ "$LOAD_SINK_BIG" = "http://load-sink-big:8025" ] && grep -q '^  load-sink-big:$' "$COMPOSE" && [ "$LOAD_SINK_CTL" = "http://smtp-ctl:8025" ] && grep -q '^  smtp-ctl:$' "$HARNESS/docker-compose.yml" && echo named || echo wrong )" 0
verdict "consistency: LOAD_P95_MS is ONE constant, assigned once, with its comment above it" 0 "one" "$([ "$(grep -c '^LOAD_P95_MS=' "$STG")" = 1 ] && grep -B4 '^LOAD_P95_MS=' "$STG" | grep -q 'THE ONE CONSTANT' && ! grep -rq 'LOAD_P95_MS=' "$HARNESS/load/pages.mjs" "$HARNESS/load/stats.mjs" && echo one || echo wrong)" 0
verdict "consistency: every timeout constant of the stage is listed in LOAD_TIMEOUTS (the report prints them all)" 0 "listed" "$(miss=""; for v in $(grep -oE '^LOAD_T_[A-Z_]+=' "$STG" | tr -d '=' ); do [ "$v" = LOAD_T0 ] && continue; grep -A12 '^LOAD_TIMEOUTS=(' "$STG" | grep -q "\$$v" || miss="$miss $v"; done; [ -z "$miss" ] && echo listed || echo "not listed:$miss")" 0
verdict "consistency: the stage never turns on the shell's trace and never dumps the environment" 0 "none" "$(grep -nE '^[^#]*(set -x|(^|[^_a-zA-Z])printenv|(^|[ ;|(])env( |$))' "$STG" | grep -v 'env_out\|env file\|--env-file\|harness.env\|# ' | head -3 | grep . || echo none)" 0
verdict "consistency: the stage's own NOT CHECKED text says the rate limits are off and the numbers are of one runner" 0 "both" "$(sed -n '/^load_not_checked() {/,/^}/p' "$STG" | grep -q 'the rate limits are OFF' && sed -n '/^load_not_checked() {/,/^}/p' "$STG" | grep -q 'ONE runner' && echo both || echo missing)" 0

# ── consistency: the compose overlay ──
verdict "consistency: the overlay publishes no port" 0 "0" "$(grep -c '^[[:space:]]*ports:' "$COMPOSE")" 0
verdict "consistency: the overlay names no image: (the image pins gate reads every one; its builds are of recipes the repository holds)" 0 "0" "$(grep -c '^[[:space:]]*image:' "$COMPOSE")" 0
verdict "consistency: every service the overlay ADDS carries the profile load" 0 "all" "$(for s in load-sink-big $(seq 2 12 | sed 's/^/load-m2-worker-/'); do awk -v s="  $s:" '$0==s {p=1; next} p && /^  [a-z0-9]/ {exit} p && /profiles: \[load\]/ {f=1} END {exit !f}' "$COMPOSE" || { [ "${s#load-m2-worker-}" != "$s" ] && grep -q '<<: \*load-m2-worker$' "$COMPOSE" && continue; echo "$s"; exit; }; done; echo all)" 0
verdict "consistency: the overlay defines the workers 2 to 12 and the stage mints exactly those" 0 "11" "$(grep -c '^  load-m2-worker-[0-9]*:$' "$COMPOSE")" 0
verdict "consistency: LOAD_M2_WORKERS is one more than the overlay's extra workers (m2-worker is the first)" 0 "12" "$( . "$T/env.sh"; WORK="$T"; . "$STG"; echo "$LOAD_M2_WORKERS" )" 0
verdict "consistency: each extra worker reads its id and its token from the variables load_mint writes" 0 "match" "$(miss=""; for i in $(seq 2 12); do grep -q "WORKER_ID: \${H_LOAD_M2_W${i}_ID:?}" "$COMPOSE" && grep -q "WORKER_TOKEN: \${H_LOAD_M2_W${i}_TOKEN:?}" "$COMPOSE" || miss="$miss $i"; done; grep -q 'H_LOAD_M2_W${i}_ID=' "$STG" && grep -q 'H_LOAD_M2_W${i}_TOKEN=' "$STG" || miss="$miss mint"; [ -z "$miss" ] && echo match || echo "no:$miss")" 0
verdict "consistency: the extra workers' build is the m2-worker's (same context, same recipe)" 0 "same" "$(a="$(grep -A1 'x-load-m2-worker: &load-m2-worker' "$COMPOSE" | grep -c . )"; b="$(grep -o 'dockerfile: services/worker/Dockerfile' "$COMPOSE" "$HARNESS/docker-compose.m2worker.yml" | wc -l | tr -d ' ')"; [ "$b" = 2 ] && grep -q 'context: "${H_MODULES_ROOT:?}/coldmail-send-managed"' "$COMPOSE" && echo same || echo "other ($b)")" 0
verdict "consistency: the overlay's extra workers mount the same three certificate files as m2-worker" 0 "same" "$(for f in worker.crt worker.key ca.crt; do grep -q "coldmail-send-managed/secrets/dev/certs/$f:" "$COMPOSE" && grep -q "coldmail-send-managed/secrets/dev/certs/$f:" "$HARNESS/docker-compose.m2worker.yml" || { echo "$f"; exit; }; done; echo same)" 0
verdict "consistency: the second sink is smtp-ctl's recipe (same build context, same certificate mounts, same hardening)" 0 "same" "$(for pat in 'context: "${H_PLATFORM_DIR:?}/tests/harness/sink"' 'sink.crt:/certs/sink.crt:ro' 'sink.key:/certs/sink.key:ro' 'read_only: true' 'cap_drop: \[ALL\]' 'no-new-privileges:true'; do grep -q -- "$pat" "$COMPOSE" && sed -n '/^  smtp-ctl:$/,/^  [a-z0-9-]*:$/p' "$HARNESS/docker-compose.yml" | grep -q -- "$pat" || { echo "$pat"; exit; }; done; echo same)" 0
verdict "consistency: both sinks answer with no pause before a reply, the stage's constant says so" 0 "zero" "$([ "$(grep -c 'SINK_REPLY_DELAY_MS: "0"' "$COMPOSE")" = 2 ] && ( . "$T/env.sh"; WORK="$T"; . "$STG"; [ "$LOAD_SINK_REPLY_DELAY_MS" = 0 ] ) && echo zero || echo wrong)" 0
verdict "consistency: module 1's vendor fallback is OFF in the overlay and the stage asserts exactly that" 0 "off" "$(grep -q 'TM_FALLBACK_MODE: "off"' "$COMPOSE" && grep -q "TM_FALLBACK_MODE=off" "$STG" && echo off || echo wrong)" 0
# the platform's dials: the overlay's values, the stage's table and the documented defaults say the same thing
plat_table="$( . "$T/env.sh"; WORK="$T"; . "$STG"; printf '%s\n' "${LOAD_PLATFORM_DIALS[@]}" )"
for row in $plat_table; do
  name="${row%%|*}"; rest="${row#*|}"; def="${rest%%|*}"; val="${rest#*|}"
  verdict "consistency: $name is $val in the overlay, its default in Docs/config-reference.md is $def" 0 "agree" "$(o="$(sed -n '/^  e2e-platform:$/,/^  [a-z0-9-]*:$/p' "$COMPOSE" | sed -n "s/^      $name: \"\([0-9]*\)\".*/\1/p")"; d="$(sed -n "s/^| \`$name\` | \`\([0-9]*\)\` |.*/\1/p" "$ROOT/Docs/config-reference.md" | head -1)"; [ "$o" = "$val" ] && [ "$d" = "$def" ] && echo agree || echo "overlay '$o' (want $val), doc default '$d' (want $def)")" 0
done
verdict "consistency: the overlay's e2e-platform block sets exactly the dials the stage reads back" 0 "5" "$(sed -n '/^  e2e-platform:$/,/^  [a-z0-9-]*:$/p' "$COMPOSE" | grep -c '^      PLATFORM_')" 0
# every variable the overlay reads is one a stage writes to the env file
verdict "consistency: every H_ variable the overlay reads is written to the env file by run.sh or a stage it sources" 0 "all-written" "$(miss=""; for v in $(grep -oE '\$\{H_[A-Z0-9_]+' "$COMPOSE" | sed 's/^\${//' | sort -u); do case "$v" in H_LOAD_M2_W*) continue;; H_MODULES_ROOT|H_PLATFORM_DIR|H_WORK|H_HOST_UID|H_HOST_GID) grep -q "^$v=" "$RUNSH" <<< "$(sed -n '/^( umask 077; cat > "\$WORK\/harness.env"/,/^EOF/p' "$RUNSH")" && continue;; esac; grep -qE "(^|[^A-Z_])$v=|\"$v=|echo \"$v=" "$RUNSH" "$HARNESS"/jobs/stage.sh "$HARNESS"/gotrue/stage.sh "$HARNESS"/m2worker/stage.sh "$HARNESS"/e2e/stage.sh || miss="$miss $v"; done; [ -z "$miss" ] && echo all-written || echo "not written:$miss")" 0
# the script and the mounts it needs
verdict "consistency: the overlay mounts this directory at /loadkit and the stage runs /loadkit/pages.mjs" 0 "match" "$(grep -q 'tests/harness/load:/loadkit:ro' "$COMPOSE" && grep -q '/loadkit/pages.mjs' "$STG" && [ -f "$HERE/pages.mjs" ] && echo match || echo wrong)" 0
verdict "consistency: the script's environment names are the overlay's" 0 "match" "$(for n in LOAD_FIXTURES LOAD_OUT E2E_BASE_URL; do grep -q "$n" "$HERE/pages.mjs" || { echo "$n"; exit; }; done; grep -q 'LOAD_FIXTURES: /load-fixtures/pages.json' "$COMPOSE" && grep -q 'LOAD_OUT: /load-artifacts' "$COMPOSE" && grep -q 'E2E_BASE_URL' "$HARNESS/docker-compose.e2e.yml" && echo match || echo wrong)" 0
verdict "consistency: the fixtures the stage writes are where the overlay mounts them, and the numbers where the workflow uploads them" 0 "match" "$(grep -q 'load-fixtures/pages.json' "$STG" && grep -q '${H_WORK:?}/load-fixtures:/load-fixtures:ro' "$COMPOSE" && grep -q '${H_WORK:?}/load-artifacts:/load-artifacts' "$COMPOSE" && grep -q 'load-artifacts/pages-summary.json' "$STG" && grep -q 'path: ${{ runner.temp }}/harness/load-artifacts' "$ROOT/.github/workflows/harness.yml" && echo match || echo wrong)" 0
verdict "consistency: every host directory the overlay bind-mounts under H_WORK is made by the scope's first lines" 0 "made" "$(miss=""; for d in $(grep -oE '\$\{H_WORK:\?\}/[A-Za-z0-9/_-]+' "$COMPOSE" | sed 's#^\${H_WORK:?}/##' | sort -u); do sed -n '/^load_scope_run() {/,/^}/p' "$STG" | grep -q "mkdir -p .*\"\$WORK/$d\"" || miss="$miss $d"; done; [ -z "$miss" ] && echo made || echo "not made:$miss")" 0
verdict "consistency: the pages the script loads are routes of the app (src/pages/*/routes.ts)" 0 "routes" "$(miss=""; for p in "path: '/'," "path: '/jobs'," "path: '/jobs/:id'," "path: '/admin/users'," "path: '/admin/jobs',"; do grep -rqF "$p" "$ROOT"/web/src/pages --include=routes.ts || miss="$miss $p"; done; for lit in "'/jobs'" '`/jobs/${u.job_id}`' "'/admin/users'" "'/admin/jobs'"; do grep -qF "$lit" "$HERE/pages.mjs" || miss="$miss script:$lit"; done; [ -z "$miss" ] && echo routes || echo "no:$miss")" 0
verdict "consistency: the script signs in through the platform's own routes (login, the second step's enrol and verify)" 0 "routes" "$(for r in /session/login /session/mfa/enroll /session/mfa/verify; do grep -qF "$r" "$HERE/pages.mjs" || { echo "$r"; exit; }; grep -qF "$r" "$ROOT/Docs/session-api.md" || { echo "doc:$r"; exit; }; done; echo routes)" 0

# ── consistency: run.sh ──
verdict "consistency: run.sh sets LOAD_ON and aliases the scope to e2e on ONE line, before the line that allows the scopes (which is untouched)" 0 "aliased" "$(a="$(grep -n '^LOAD_ON=0; \[ "\$SCOPE" = load \] && { LOAD_ON=1; SCOPE=e2e; }' "$RUNSH" | cut -d: -f1)"; c="$(grep -n 'case "\$SCOPE" in full|m1node|m2worker|gotrue|jobs) ;; sendjobs|sendjobs-m2|sendjobs-m3) ;; e2e) ;; \*) echo "H_SCOPE must be' "$RUNSH" | cut -d: -f1)"; [ -n "$a" ] && [ -n "$c" ] && [ "$a" -lt "$c" ] && echo aliased || echo "alias $a case $c")" 0
verdict "consistency: run.sh sources the stage after the e2e, gotrue, jobs and m2worker stages whose functions it calls" 0 "sourced" "$(l="$(grep -n '^\. "\$HERE/load/stage.sh"' "$RUNSH" | cut -d: -f1)"; e="$(grep -n '^\. "\$HERE/e2e/stage.sh"' "$RUNSH" | cut -d: -f1)"; g="$(grep -n '^\. "\$HERE/gotrue/stage.sh"' "$RUNSH" | cut -d: -f1)"; j="$(grep -n '^\. "\$HERE/jobs/stage.sh"' "$RUNSH" | cut -d: -f1)"; [ -n "$l" ] && [ "$l" -gt "$e" ] && [ "$l" -gt "$g" ] && [ "$l" -gt "$j" ] && echo sourced || echo "load $l e2e $e")" 0
unguarded="$(grep -nE '(^|[^_a-z])load_(mint|scope_run)( |$)' "$RUNSH" | grep -vE '^[0-9]+:[[:space:]]*#' | grep -vE '\[ "\$LOAD_ON" = 1 \] &&' | head -5)"
verdict "consistency: every call of a load function in run.sh is under the LOAD_ON guard" 0 "all-guarded" "$([ -z "$unguarded" ] && echo all-guarded || echo "UNGUARDED: $unguarded")" 0
verdict "consistency: load_mint is called once, in stage 2, before the build" 0 "minted" "$(m="$(grep -nE '^\[ "\$LOAD_ON" = 1 \] && load_mint( |$)' "$RUNSH" | cut -d: -f1)"; b="$(grep -n '^STAGE=build; banner 3' "$RUNSH" | cut -d: -f1)"; w="$(grep -nE '^\[ "\$M2W_ON" = 1 \] && m2w_mint( |$)' "$RUNSH" | cut -d: -f1)"; [ "$(printf '%s\n' "$m" | grep -c .)" = 1 ] && [ "$m" -gt "$w" ] && [ "$m" -lt "$b" ] && echo minted || echo "mint $m m2w_mint $w build $b")" 0
verdict "consistency: the scope run is called once, BEFORE the e2e scope's own call and after stage 4b" 0 "ordered" "$(c="$(grep -nE '^\[ "\$LOAD_ON" = 1 \] && load_scope_run' "$RUNSH" | cut -d: -f1)"; e="$(grep -nE '^\[ "\$SCOPE" = e2e \] && e2e_scope_run' "$RUNSH" | cut -d: -f1)"; a="$(grep -n '^STAGE=first-admin; banner "4b"' "$RUNSH" | cut -d: -f1)"; [ "$(printf '%s\n' "$c" | grep -c .)" = 1 ] && [ "$c" -gt "$a" ] && [ "$c" -lt "$e" ] && echo ordered || echo "load $c e2e $e 4b $a")" 0
verdict "consistency: FULL_INCLUDES does not name the scope" 0 "no" "$(grep -m1 '^FULL_INCLUDES=' "$RUNSH" | grep -q 'load' && echo yes || echo no)" 0
verdict "consistency: the compose command line of run.sh is untouched by the scope (the overlay joins E2E_DC, which the DC line already merges last)" 0 "joined" "$(grep -q 'E2E_DC+=(-f "\$HERE/docker-compose.load.yml" --profile load)' "$RUNSH" && [ "$(grep -vE '^[[:space:]]*#' "$RUNSH" | grep -c 'docker-compose.load.yml')" = 1 ] && ! grep -m1 '^DC()' "$RUNSH" | grep -q 'LOAD' && echo joined || echo wrong)" 0
lb="$(sed -n '/^if \[ "\$LOAD_ON" = 1 \]; then$/,/^fi$/p' "$RUNSH")"
verdict "consistency: the guard block of run.sh was found (its subject is not empty)" 0 "found" "$([ "$(printf '%s\n' "$lb" | wc -l | tr -d ' ')" = 4 ] && echo found || echo "$(printf '%s\n' "$lb" | wc -l) lines")" 0
load_state() { # scope: executes the alias line and the guard block of run.sh as they are written
  ( set -u; HERE=/h; SCOPE="$1"; E2E_DC=(-f a -f b); BUILD_ONLY=original
    eval "$(grep '^LOAD_ON=0; \[ "\$SCOPE" = load \]' "$RUNSH")"
    eval "$lb"
    printf 'LOAD_ON=%s SCOPE=%s e2e_dc=%s build=%s' "$LOAD_ON" "$SCOPE" "${#E2E_DC[@]}" "$BUILD_ONLY" )
}
verdict "dormancy: the full run is untouched (nothing on, no file merged, the build list as it was)" 0 "LOAD_ON=0 SCOPE=full e2e_dc=4 build=original" "$(load_state full)" 0
verdict "dormancy: the e2e scope is untouched" 0 "LOAD_ON=0 SCOPE=e2e e2e_dc=4 build=original" "$(load_state e2e)" 0
verdict "dormancy: the restore scope is untouched" 0 "LOAD_ON=0 SCOPE=restore e2e_dc=4 build=original" "$(load_state restore)" 0
verdict "dormancy: a scope whose name merely contains load does not switch it on" 0 "LOAD_ON=0 SCOPE=loadtest e2e_dc=4" "$(load_state loadtest)" 0
verdict "dormancy: the scope load switches it on, runs on the e2e wiring, merges one more file with its profile and narrows the build" 0 "LOAD_ON=1 SCOPE=e2e e2e_dc=8 build=migrate-platform" "$(load_state load)" 0
bo="$(sed -n 's/^  BUILD_ONLY="\(migrate-platform[^"]*m1j[^"]*\)"$/\1/p' "$RUNSH" | head -1)"
for s in migrate-platform migrate-m1 migrate-m2 migrate-m3 m1j jobsdns m2 m2-worker m3 smtp-ctl e2e-platform; do
  verdict "consistency: the scope builds $s, which a merged compose file defines with a build recipe" 0 "recipe" "$(case " $bo " in *" $s "*) ;; *) echo "not in BUILD_ONLY"; exit;; esac; for f in "$HARNESS"/docker-compose*.yml; do awk -v s="  $s:" '$0==s {p=1; next} p && /^  [a-z0-9]/ {p=0} p && /^    build:/ {f=1} END {exit !f}' "$f" && { echo recipe; exit; }; done; echo "no recipe")" 0
done
verdict "consistency: the scope builds nothing it only pulls and nothing it does not start (no zbstub, no module 3 worker, no From-gate DNS)" 0 "narrow" "$(for s in zbstub m3-worker m3dns restore-tools; do case " $bo " in *" $s "*) echo "$s"; exit;; esac; done; echo narrow)" 0
verdict "consistency: the stage uses only functions that exist in a stage run.sh sources before it" 0 "exist" "$(miss=""; for fn in e2e_web gotrue_stage e2e_mail e2e_m2 e2e_platform e2e_admin e2e_fail e2e_json_get e2e_describe_body e2e_infra_secrets e2e_user_secrets jobs_cid jobs_ip jobs_get; do grep -hq "^$fn()" "$HARNESS"/e2e/stage.sh "$HARNESS"/gotrue/stage.sh "$HARNESS"/jobs/stage.sh || miss="$miss $fn"; done; for fn in mint field psql_su; do grep -q "^$fn()" "$RUNSH" || miss="$miss run.sh:$fn"; done; [ -z "$miss" ] && echo exist || echo "missing:$miss")" 0
verdict "consistency: the stage calls those functions and edits none of them (it defines no function of another stage)" 0 "own" "$(for fn in $(grep -oE '^[a-z_0-9]+\(\)' "$STG" | tr -d '()'); do case "$fn" in load_*) ;; *) echo "$fn"; exit;; esac; done; echo own)" 0

# ── consistency: the workflows ──
HW="$ROOT/.github/workflows/harness.yml"
verdict "workflows: the harness workflow offers the scope load" 0 "offered" "$(grep -qE '^          - load$' "$HW" && echo offered || echo missing)" 0
verdict "workflows: ... the dispatch description says what it does" 0 "described" "$(grep -q 'load = the LOAD TEST' "$HW" && echo described || echo missing)" 0
verdict "workflows: Node (the version web/ asks for) is set up for the scope load as for e2e, before the harness step, and for no other" 0 "node" "$(a="$(grep -n 'actions/setup-node@' "$HW" | cut -d: -f1)"; h="$(grep -n '^      - name: The harness$' "$HW" | cut -d: -f1)"; [ "$(printf '%s\n' "$a" | grep -c .)" = 1 ] && [ "$a" -lt "$h" ] && sed -n "$((a+1))p" "$HW" | grep -q "if: inputs.scope == 'e2e' || inputs.scope == 'load'$" && echo node || echo wrong)" 0
up="$(sed -n '/- name: The load test.s page timings/,$p' "$HW")"
verdict "workflows: the load artifact step runs whatever the harness step ended with, for the scope load only" 0 "always" "$(printf '%s\n' "$up" | grep -qxF "        if: \${{ always() && inputs.scope == 'load' }}" && echo always || echo wrong)" 0
verdict "workflows: ... it uploads load-artifacts for 14 days, with the action pinned by a full commit SHA" 0 "upload" "$(printf '%s\n' "$up" | grep -q '^          name: load-artifacts$' && printf '%s\n' "$up" | grep -q '^          retention-days: 14$' && printf '%s\n' "$up" | grep -qE '^        uses: actions/upload-artifact@[0-9a-f]{40} # v[0-9]+' && echo upload || echo wrong)" 0
verdict "workflows: every uses: of the harness workflow is still pinned by a full commit SHA" 0 "all-pinned" "$([ -z "$(grep -E '^\s*(- )?uses:' "$HW" | grep -vE '@[0-9a-f]{40} # v' )" ] && echo all-pinned || echo unpinned)" 0
verdict "workflows: the gates workflow runs this selftest" 0 "wired" "$(grep -q 'tests/harness/load/stage-selftest.sh' "$ROOT/.github/workflows/gates.yml" && echo wired || echo missing)" 0
verdict "docs: Docs/load-test.md exists, and names every dial the stage sets" 0 "named" "$(f="$ROOT/Docs/load-test.md"; [ -s "$f" ] || { echo "no Docs/load-test.md"; exit; }; miss=""; for n in $( . "$T/env.sh"; WORK="$T"; . "$STG"; for d in "${LOAD_M2_DIALS[@]}" "${LOAD_M1_DIALS[@]}" "${LOAD_PLATFORM_DIALS[@]}"; do echo "${d%%|*}"; done; printf '%s\n' "${LOAD_M2_RESET_DEFAULT[@]}" SINK_REPLY_DELAY_MS ); do grep -q "$n" "$f" || miss="$miss $n"; done; [ -z "$miss" ] && echo named || echo "not named:$miss")" 0
verdict "docs: Docs/load-test.md quotes the bound the stage asserts" 0 "quoted" "$(v="$( . "$T/env.sh"; WORK="$T"; . "$STG"; echo "$LOAD_P95_MS")"; grep -q "LOAD_P95_MS" "$ROOT/Docs/load-test.md" && grep -q "$v" "$ROOT/Docs/load-test.md" && echo quoted || echo "missing (the stage says $v)")" 0
verdict "docs: the scope's README exists next to the stage" 0 "present" "$([ -s "$HERE/README.md" ] && echo present || echo missing)" 0

# ── the merged configuration, where docker compose can run (the gates workflow: CI is true) ──
if [ "${CI:-}" = true ] && command -v docker >/dev/null 2>&1; then
  mergecfg() {
    local env="$T/merge.env" v vars
    vars="$(grep -ohE '\$\{H_[A-Z0-9_]+(:\?|:-|\})' "$HARNESS"/docker-compose.yml "$HARNESS"/docker-compose.m2worker.yml "$HARNESS"/docker-compose.jobs.yml "$HARNESS"/docker-compose.gotrue.yml "$HARNESS"/docker-compose.e2e.yml "$COMPOSE" | sed -E 's/^\$\{//; s/(:\?|:-|\})$//' | sort -u)"
    : > "$env"; for v in $vars; do echo "$v=dummy-$v" >> "$env"; done
    printf '%s\n' "H_PLATFORM_DIR=/repo" "H_MODULES_ROOT=/modules" "H_WORK=/work" "H_HOST_UID=1000" "H_HOST_GID=1000" >> "$env"
    timeout 120 docker compose --project-directory "$HARNESS" -f "$HARNESS/docker-compose.yml" -f "$HARNESS/docker-compose.m2worker.yml" --profile m2worker -f "$HARNESS/docker-compose.gotrue.yml" --profile gotrue -f "$HARNESS/docker-compose.jobs.yml" --profile jobs -f "$HARNESS/docker-compose.e2e.yml" --profile e2e -f "$COMPOSE" --profile load --env-file "$env" --profile probe --profile tests config 2>&1
  }
  MERGED="$(mergecfg)"; mrc=$?
  verdict "merge: docker compose config accepts the e2e overlay and the load overlay together" 0 "load-m2-worker-12:" "$MERGED" "$mrc"
  svc_of() { printf '%s\n' "$MERGED" | awk -v s="  $1:" '$0 == s {f=1; next} f && /^  [a-z0-9-]+:$/ {exit} f'; }
  verdict "merge: module 1's vendor fallback is off in the merged configuration (the load overlay wins over the e2e overlay's on)" 0 'TM_FALLBACK_MODE: "off"' "$(svc_of m1j)" 0 "TM_FALLBACK_MODE: enabled"
  verdict "merge: the engine's tick is the load overlay's, not the e2e overlay's 200 ms" 0 'PLATFORM_JOB_TICK_MS: "500"' "$(svc_of e2e-platform)" 0 '"200"'
  verdict "merge: the sink's pause is zero" 0 'SINK_REPLY_DELAY_MS: "0"' "$(svc_of smtp-ctl)" 0
  verdict "merge: the browser's container has the script, the fixtures and the output directory beside the e2e overlay's mounts" 0 "target: /loadkit" "$(svc_of e2e-runner)" 0
  verdict "merge: ... and still has the e2e overlay's web mount" 0 "target: /work/web" "$(svc_of e2e-runner)" 0
  verdict "merge: no service of the merged configuration publishes a port" 0 "0" "$(printf '%s\n' "$MERGED" | grep -c '^[[:space:]]*ports:')" 0
  verdict "merge: the network keeps its name and stays internal" 0 "internal: true" "$(printf '%s\n' "$MERGED" | sed -n '/^networks:/,/^[a-z]/p')" 0
else
  echo "  (the merged compose configuration is checked only where docker compose runs: CI=true)"
fi

# the helper can fail
wrong="$( cases=0; ok=0; bad=0; verdict "x" 0 "never printed" "$out" 0 >/dev/null; echo "$bad" )"
verdict "control: the verdict helper reports a wrong expectation as a mismatch" 0 "1" "$wrong" 0

echo
echo "load stage selftest: $ok of $cases cases as expected, $bad mismatched"
[ "$cases" -ge "$MIN" ] || { echo "load stage selftest: RED — only $cases cases ran, the minimum is $MIN"; exit 1; }
[ "$bad" -eq 0 ] || exit 1
echo "NOT covered: the real docker compose (outside CI), Playwright's Chromium, the stack itself and the pace of any service (the harness scope load)"
