#!/usr/bin/env bash
# stage-selftest.sh — proves the checks of tests/harness/jobs/stage.sh go RED, for the reason they name, and stay green on a good input; and that the files of the jobs scope agree with each other (the list of fault
# points and the registry of internal/faultpoint, the list of invariants of the scenario program and of the stage, the compose file, the environment the scenario program reads, the wiring in run.sh and the workflows).
# No Docker, no Go build: the functions are sourced and run against stand-ins for docker, docker compose, openssl and psql. What it covers:
#   jobs_mint          writes exactly three lines to the env file (three different 64-character secrets: the JWT secret, the key-derivation secret, the stand-in vendor key of J6), masks each BEFORE it is written,
#                      never prints any, refuses a tool that printed nothing, the wrong length, one value twice (any two of the three), a missing env file and (where the host keeps file modes) one that is not mode 600
#   jobs_get, jobs_fact the members of a fact line are read exactly (a name that is the suffix of another is not confused with it)
#   jobs_expect_oks    green when every OK line of JOBS_VERIFY_OKS is printed once; red, naming the line, when ANY ONE is missing (one case per name), printed twice or joined by a line the stage does not know; red on no output
#   jobs_expect_fail   the program's own control: green when it fails for the named reason; red when it exits 0, and red when it fails for another reason
#   jobs_prove_killed  green on exit 137, OOMKilled false and the armed build's log line; red on any other exit status, on the OOM killer, on a container that is still running, on a missing or doubled log line
#   jobs_summary       red when the stages ran fewer verify runs than they make, and when the OK lines are not runs x invariants; green otherwise; and, for J6, red when its log is missing, when ANY ONE of the sixteen
#                      `J6 OK` lines is missing (one case per name), printed twice or joined by a line the stage does not know
#   jobs_secret_leak   green on clean logs; red, naming the log and never printing it, when any of the three secrets or anything shaped like a JWT is in a log (module 1's logs kept before a switch of J6 included);
#                      red on an empty log, an empty kept log or empty secrets
#   jobs_m1j_vendor    (J6) the container is re-created with the four dials and the key the mode says (on: enabled, true, 100, the minted key; off: off, false, 0, no key), the stage hands them to compose for that
#                      one command, PROVES from `docker inspect` that the container got them, never prints the key, keeps the log of the container it replaces; red on every way the container does not match, on a key
#                      that was never minted and on a container that does not become healthy
#   jobs_j6            (J6) the whole stage run against stand-ins for the scenario program, the instance and module 1: with everything answering it prints the sixteen `J6 OK` lines in order and flips module 1
#                      off, on, off; a scenario command that fails stops it, naming the step; the numbers it asks for are 1 and 2 credits a row exactly where the vendor is off and on
#   jobs_j8            (J8, Phase 8 A1) the whole stage against stand-ins: it stops jobs-b, brings jobs-a up and module 1 up with its vendor fallback off, gives the scenario program the list size and NO target, prints every
#                      `J8 OK` line once and the summary (the seconds, the database's seconds, the split, module 1's end), prints the engine's slow-step lines of THAT job only; red when ANY ONE of the eighteen `OK` lines is
#                      missing (one case per name), printed twice or joined by a line it does not know, when the summary fact is missing, and when the scenario program fails (then the whole evidence is printed: the
#                      job's last engine lines and module 1's tail, or, with no job id, the statement that there is none); jobs_j8_summary is red for a missing, doubled, unknown or never-kept line, the J6 and J7 way
#   consistency        the J6 names are the calls of jobs_j6 in order; the commands the stage gives the scenario program are commands it has; the service caller's id and the platform's memory of module 1's answer are the
#                      platform's own constants; the compose file's vendor switches are off unless the stage sets them, and the stage sets exactly those;
#                      the kill points, with the senders' of send-stage.sh, are exactly the registry's names (and the senders' stage selftest is run and must be green); the stage's list of invariants is the scenario program's, in order, and each is checked once in verify.go; the compose file publishes no port, names every
#                      service of the scope in the profile jobs, arms the fault points from the two variables, keeps the engine on in the instances and off in the legacy ones, and gives the scenario program every variable it
#                      reads; every H_ variable it needs is written by run.sh or jobs_mint; run.sh allows the scope, sources the stage, builds only what it needs and calls every jobs_ function only under its guard; the stage is
#                      DORMANT in `full` until FULL_INCLUDES names it (the guard block of run.sh is evaluated for settings); the workflows offer the scope, vet the scenario program and run this selftest
# NOT covered here (they need a Linux host with Docker): the real docker compose, wget, psql, module 1, the platform image and the kills themselves.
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

# the stand-ins for what run.sh defines
cat > "$T/env.sh" <<'EOF'
die() { echo "DIE: $*"; exit 1; }
banner() { echo "BANNER [$1] $2"; }
MASKLOG="$WORK/mask.log"
mask() { if [ -f "$WORK/harness.env" ] && grep -qF -- "$1" "$WORK/harness.env"; then echo "AFTER_WRITE" >> "$MASKLOG"; else echo "BEFORE_WRITE" >> "$MASKLOG"; fi; }
DC() { echo "DC called: $*" >&2; return 1; }
EOF

# ── jobs_mint ──
bumpf() { local n; n="$(cat "$T/ctr.$1" 2>/dev/null || echo 0)"; n=$((n+1)); echo "$n" > "$T/ctr.$1"; echo "$n"; }
mint_run() { # mode: good | empty | short | same | samevendor | samejwtvendor | noenv | mode644 | mode600
  W="$T/w-$1"; rm -rf "$W"; mkdir -p "$W"; rm -f "$T"/ctr.*; ( umask 077; : > "$W/harness.env" ); [ "$1" != noenv ] || rm -f "$W/harness.env"
  ( set -u; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"
    case "$1" in
      empty)         openssl() { :; };;
      short)         openssl() { printf 'abcd\n'; };;
      same)          openssl() { printf '%064x\n' 7; };;
      samevendor)    openssl() { local n; n="$(bumpf ossl)"; [ "$n" -le 2 ] || n=2; printf '%064x\n' "$(( n * 4097 + 31 ))"; };;      # the third value equals the second
      samejwtvendor) openssl() { local n; n="$(bumpf ossl)"; [ "$n" -ne 3 ] || n=1; printf '%064x\n' "$(( n * 4097 + 31 ))"; };;      # the third value equals the first
      sameoperator)  openssl() { local n; n="$(bumpf ossl)"; [ "$n" -le 3 ] || n=3; printf '%064x\n' "$(( n * 4097 + 31 ))"; };;      # the fourth value (module 1's operator key) equals the third
      *)             openssl() { printf '%064x\n' "$(( $(bumpf ossl) * 4097 + 31 ))"; };;
    esac
    case "$1" in
      mode644) uname() { echo Linux; }; stat() { echo 644; };;
      mode600) uname() { echo Linux; }; stat() { echo 600; };;
      *)       uname() { echo Other; };;
    esac
    jobs_mint ) 2>&1
}
out="$(mint_run good)"; rc=$?
verdict "jobs_mint: a good mint" 0 "masked, none printed" "$out" "$rc"
env="$T/w-good/harness.env"
verdict "jobs_mint: exactly five H_ lines in the env file (the four secrets and the hash of module 1's operator key), one of each name" 0 "five" "$([ "$(grep -c '^H_' "$env")" = 5 ] && [ "$(grep -c '^H_JOBS_JWT_SECRET=' "$env")" = 1 ] && [ "$(grep -c '^H_JOBS_M1_KEY_SECRET=' "$env")" = 1 ] && [ "$(grep -c '^H_JOBS_VENDOR_KEY=' "$env")" = 1 ] && [ "$(grep -c '^H_JOBS_M1_OPERATOR_KEY=' "$env")" = 1 ] && [ "$(grep -c '^H_JOBS_M1_OPERATOR_HASH=' "$env")" = 1 ] && echo five || echo "$(grep -c '^H_' "$env") lines")" 0
verdict "jobs_mint: the four secrets are 64 hexadecimal characters and differ" 0 "hex64-different" "$(a="$(sed -n 's/^H_JOBS_JWT_SECRET=//p' "$env")"; b="$(sed -n 's/^H_JOBS_M1_KEY_SECRET=//p' "$env")"; c="$(sed -n 's/^H_JOBS_VENDOR_KEY=//p' "$env")"; d="$(sed -n 's/^H_JOBS_M1_OPERATOR_KEY=//p' "$env")"; [ "$(printf '%s\n%s\n%s\n%s\n' "$a" "$b" "$c" "$d" | grep -cE '^[0-9a-f]{64}$')" = 4 ] && [ "$a" != "$b" ] && [ "$a" != "$c" ] && [ "$b" != "$c" ] && [ "$d" != "$a" ] && [ "$d" != "$b" ] && [ "$d" != "$c" ] && echo hex64-different || echo WRONG)" 0
verdict "jobs_mint: module 1's operator hash is the SHA-256 of the operator key (module 1 holds the hash, the platform the key)" 0 "hash-of-key" "$(d="$(sed -n 's/^H_JOBS_M1_OPERATOR_KEY=//p' "$env")"; h="$(sed -n 's/^H_JOBS_M1_OPERATOR_HASH=//p' "$env")"; [ -n "$d" ] && [ "$h" = "$(printf %s "$d" | sha256sum | cut -d' ' -f1)" ] && [ "$h" != "$d" ] && echo hash-of-key || echo "WRONG: $h")" 0
verdict "jobs_mint: all four secrets were masked BEFORE they were written to the env file" 0 "4 before, 0 after" "$(printf '%s before, %s after' "$(grep -c BEFORE_WRITE "$T/w-good/mask.log")" "$(grep -c AFTER_WRITE "$T/w-good/mask.log" || true)")" 0
sa="$(sed -n 's/^H_JOBS_JWT_SECRET=//p' "$env")"; sb="$(sed -n 's/^H_JOBS_M1_KEY_SECRET=//p' "$env")"; sc="$(sed -n 's/^H_JOBS_VENDOR_KEY=//p' "$env")"; sd="$(sed -n 's/^H_JOBS_M1_OPERATOR_KEY=//p' "$env")"
case "$out" in *"$sa"*|*"$sb"*|*"$sc"*|*"$sd"*) leaked=yes;; *) leaked=no;; esac
verdict "jobs_mint: the output never shows a secret (the vendor key and module 1's operator key included)" 0 "no" "$leaked" 0
out="$(mint_run empty)"; rc=$?
verdict "jobs_mint: a tool that printed nothing is refused" 1 "could not mint the jobs scope's three secrets" "$out" "$rc"
out="$(mint_run short)"; rc=$?
verdict "jobs_mint: secrets of the wrong length are refused" 1 "openssl rand printed 4, 4 and 4 characters, want 64, 64 and 64" "$out" "$rc"
out="$(mint_run same)"; rc=$?
verdict "jobs_mint: one value three times is refused (two credentials must differ)" 1 "the JWT secret and the key-derivation secret must be different credentials" "$out" "$rc"
out="$(mint_run samevendor)"; rc=$?
verdict "jobs_mint: a vendor key equal to the key-derivation secret is refused" 1 "the jobs scope's vendor key equals another of its secrets" "$out" "$rc"
out="$(mint_run samejwtvendor)"; rc=$?
verdict "jobs_mint: a vendor key equal to the JWT secret is refused" 1 "the jobs scope's vendor key equals another of its secrets" "$out" "$rc"
out="$(mint_run sameoperator)"; rc=$?
verdict "jobs_mint: an operator key equal to another secret of the run is refused (the four must differ)" 1 "module 1's operator key equals another secret of this run" "$out" "$rc"
out="$(mint_run noenv)"; rc=$?
verdict "jobs_mint: no env file" 1 "the env file is missing" "$out" "$rc"
out="$(mint_run mode644)"; rc=$?
verdict "jobs_mint: an env file that is mode 644 (where modes are kept)" 1 "is mode 644, expected 600" "$out" "$rc"
out="$(mint_run mode600)"; rc=$?
verdict "jobs_mint: the same host with a mode-600 env file is green (the control of the case above)" 0 "masked, none printed" "$out" "$rc"

# ── jobs_get and jobs_fact ──
line='{"fact":"state","job":"j-1","status":"running","module_ref":"","results":12,"results_module":7,"finished":0,"replayed":false}'
getf() { ( set -u; WORK="$T"; . "$T/env.sh"; . "$HERE/stage.sh"; jobs_get "$line" "$1" ); }
verdict "jobs_get: a string member" 0 "running" "$(getf status)" 0
verdict "jobs_get: a number is read whole, and 'results' is not 'results_module'" 0 "12" "$(getf results)" 0 "7"
verdict "jobs_get: the member whose name is the longer one" 0 "7" "$(getf results_module)" 0 "12"
verdict "jobs_get: an empty string member reads as empty" 0 "[]" "$(printf '[%s]' "$(getf module_ref)")" 0
verdict "jobs_get: a boolean" 0 "false" "$(getf replayed)" 0
verdict "jobs_get: a member that is not there reads as empty" 0 "[]" "$(printf '[%s]' "$(getf nope)")" 0
fact_of() { ( set -u; WORK="$T"; . "$T/env.sh"; . "$HERE/stage.sh"; JOBS_OUT="$(printf '%s\n%s\n' '{"fact":"created","job":"a"}' "$line")"; jobs_fact "$1" ); }
verdict "jobs_fact: the first line of the name" 0 '{"fact":"state","job":"j-1"' "$(fact_of state)" 0
verdict "jobs_fact: a name that is not there is empty" 0 "[]" "$(printf '[%s]' "$(fact_of verify)")" 0

# ── jobs_expect_oks ──
oks() { ( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_VERIFY_OKS[@]}" ); }
nok="$(oks | wc -l | tr -d ' ')"
[ "$nok" -ge 15 ] || { echo "selftest: RED — stage.sh lists only $nok invariants: the brief names more than fifteen"; exit 1; }
good="$(oks | sed 's/^/OK /')"
expect_run() { # <the program's output> -> the verdict of jobs_expect_oks
  ( set -u; W="$T/eo"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"; JOBS_OUT="$1"; jobs_expect_oks "label" && echo "ALL-FOUND $(wc -l < "$W/jobs-ok.log" | tr -d ' ') kept" ) 2>&1
}
out="$(expect_run "$good")"; rc=$?
verdict "jobs_expect_oks: every OK line, once" 0 "ALL-FOUND $nok kept" "$out" "$rc"
for name in $(oks); do
  out="$(expect_run "$(printf '%s\n' "$good" | grep -vx "OK $name")")"; rc=$?
  verdict "jobs_expect_oks: 'OK $name' is missing" 1 "printed 'OK $name' 0 time(s)" "$out" "$rc"
done
out="$(expect_run "$(printf '%s\nOK %s\n' "$good" "$(oks | head -1)")")"; rc=$?
verdict "jobs_expect_oks: a line printed twice" 1 "printed 'OK $(oks | head -1)' 2 time(s)" "$out" "$rc"
out="$(expect_run "$(printf '%s\nOK a_check_nobody_listed\n' "$good")")"; rc=$?
verdict "jobs_expect_oks: a line the stage does not know" 1 "printed $((nok+1)) OK line(s), want exactly $nok" "$out" "$rc"
out="$(expect_run "")"; rc=$?
verdict "jobs_expect_oks: a program that printed nothing" 1 "the check did not run" "$out" "$rc"
out="$(expect_run "$(printf '%s\n' "$good" | sed 's/^OK /ok /')")"; rc=$?
verdict "jobs_expect_oks: a lower-case 'ok' is not an OK line" 1 "the check did not run" "$out" "$rc"

# ── jobs_expect_fail (the program's own control) ──
cat > "$T/scn-env.sh" <<'EOF'
DC() {   # the scenario program, as a stand-in: SC_RC and SC_ERR say what it did
  case "$1" in
    run) [ -z "${SC_OUT:-}" ] || printf '%s\n' "$SC_OUT"; [ -z "${SC_ERR:-}" ] || printf '%s\n' "$SC_ERR" >&2; return "${SC_RC:-0}";;
  esac
  return 0
}
EOF
efail() { ( set -u; W="$T/ef"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"; . "$T/scn-env.sh"; JOBS_QUIET=1; jobs_expect_fail "control" "FAIL job_succeeded" verify --job x ) 2>&1; }
out="$(SC_RC=1 SC_ERR='FAIL job_succeeded: the job is previewed, want succeeded' efail)"; rc=$?
verdict "jobs_expect_fail: the program fails for the reason named" 0 "control holds: control -> exit 1, 'FAIL job_succeeded'" "$out" "$rc"
out="$(SC_RC=0 efail)"; rc=$?
verdict "jobs_expect_fail: a program that exits 0 where it must fail is red" 1 "exited 0 where it must fail" "$out" "$rc"
out="$(SC_RC=1 SC_ERR='the environment variable X is not set' efail)"; rc=$?
verdict "jobs_expect_fail: a program that fails for ANOTHER reason is red" 1 "failed (exit 1) but not for the reason named" "$out" "$rc"
out="$(SC_RC=2 SC_ERR='usage: jobscenario' efail)"; rc=$?
verdict "jobs_expect_fail: a usage failure is not the named reason" 1 "not for the reason named" "$out" "$rc"

# ── jobs_prove_killed ──
cat > "$T/kill-env.sh" <<'EOF'
DC() {
  case "$1" in
    ps)   [ "${SC_NOCID:-0}" = 1 ] || echo cid-jobs-a; return 0;;
    logs) printf '%s\n' "${SC_LOG-jobs-a  | faultpoint: \"submit.after_module\" hit 1: killing the process}"; return 0;;
  esac
  return 0
}
docker() { echo "${SC_STATE:-exited 137 false}"; }
EOF
killrun() { ( set -u; W="$T/kr"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"; . "$T/kill-env.sh"; jobs_prove_killed jobs-a submit.after_module 1 ) 2>&1; }
out="$(killrun)"; rc=$?
verdict "jobs_prove_killed: SIGKILL (137), no OOM kill, the armed build's line" 0 "killed by the fault point: jobs-a is 'exited 137 false'" "$out" "$rc"
out="$(SC_STATE='exited 1 false' killrun)"; rc=$?
verdict "jobs_prove_killed: another exit status is not a kill" 1 "is 'exited 1 false' (status, exit code, OOMKilled), want 'exited 137 false'" "$out" "$rc"
out="$(SC_STATE='exited 137 true' killrun)"; rc=$?
verdict "jobs_prove_killed: the OOM killer is not the fault point" 1 "the kernel's OOM killer did it" "$out" "$rc"
out="$(SC_STATE='running 0 false' killrun)"; rc=$?
verdict "jobs_prove_killed: a container that is still running" 1 "want 'exited 137 false'" "$out" "$rc"
out="$(SC_LOG='jobs-a  | a perfectly ordinary line' killrun)"; rc=$?
verdict "jobs_prove_killed: no log line of the armed build" 1 "has no 'faultpoint: \"submit.after_module\" hit 1: killing the process' line" "$out" "$rc"
out="$(SC_LOG='jobs-a  | faultpoint: "confirm.before_commit" hit 1: killing the process' killrun)"; rc=$?
verdict "jobs_prove_killed: the line of ANOTHER point" 1 "has no 'faultpoint: \"submit.after_module\" hit 1" "$out" "$rc"
out="$(SC_LOG='jobs-a  | faultpoint: "submit.after_module" hit 2: killing the process' killrun)"; rc=$?
verdict "jobs_prove_killed: the right point at another occurrence" 1 "hit 1: killing the process' line" "$out" "$rc"
out="$(SC_LOG="$(printf 'faultpoint: "submit.after_module" hit 1: killing the process\nfaultpoint: "submit.after_module" hit 1: killing the process')" killrun)"; rc=$?
verdict "jobs_prove_killed: a process that killed itself twice" 1 "killed itself 2 times, want exactly once" "$out" "$rc"
out="$(SC_NOCID=1 killrun)"; rc=$?
verdict "jobs_prove_killed: no container at all" 1 "has no container" "$out" "$rc"

# ── jobs_summary ──
sumrun() { # <verified> <number of OK lines kept, as <label> OK <name> lines of one label per run> [j6 mode: all (default) | none | missing:<name> | twice:<name> | extra]
  ( set -u; W="$T/su"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"
    : > "$W/jobs-ok.log"; : > "$W/jobs-j6.log"; local r name mode="${3:-all}"
    for r in $(seq 1 "$2"); do for name in "${JOBS_VERIFY_OKS[@]}"; do echo "run$r OK $name" >> "$W/jobs-ok.log"; done; done
    case "$mode" in
      none)       rm -f "$W/jobs-j6.log";;
      all|twice:*|missing:*|extra)
        for name in "${JOBS_J6_OKS[@]}"; do
          case "$mode" in missing:*) [ "$name" != "${mode#missing:}" ] || continue;; esac
          echo "J6 OK $name" >> "$W/jobs-j6.log"
          case "$mode" in twice:*) [ "$name" != "${mode#twice:}" ] || echo "J6 OK $name" >> "$W/jobs-j6.log";; esac
        done
        [ "$mode" != extra ] || echo "J6 OK an_assertion_nobody_listed" >> "$W/jobs-j6.log";;
    esac
    JOBS_VERIFIED="$1"; jobs_summary ) 2>&1
}
nj6="$( . "$HERE/stage.sh" >/dev/null 2>&1; echo "${#JOBS_J6_OKS[@]}" )"
[ "$nj6" -ge 12 ] || { echo "selftest: RED — stage.sh lists only $nj6 J6 assertions: stage J6 states at least twelve"; exit 1; }
out="$(sumrun 9 9)"; rc=$?
verdict "jobs_summary: nine verify runs of every invariant" 0 "$((9 * nok)) OK lines from 9 verify runs" "$out" "$rc"
verdict "jobs_summary: ... and every J6 assertion once" 0 "J6: $nj6 of $nj6 assertions held" "$out" "$rc"
out="$(sumrun 8 8)"; rc=$?
verdict "jobs_summary: eight runs where the stages make nine" 1 "the stages ran 8 verify run(s), want 9" "$out" "$rc"
out="$(sumrun 9 8)"; rc=$?
verdict "jobs_summary: nine runs counted, eight runs' lines kept" 1 "$((8 * nok)) OK line(s) were printed by the 9 verify runs, want $((9 * nok))" "$out" "$rc"
out="$(sumrun 9 0)"; rc=$?
verdict "jobs_summary: nothing was kept" 1 "the scenario program verified nothing" "$out" "$rc"
out="$(sumrun 0 0)"; rc=$?
verdict "jobs_summary: no run at all" 1 "the stages ran 0 verify run(s)" "$out" "$rc"
out="$(sumrun 9 9 none)"; rc=$?
verdict "jobs_summary: J6 never ran (no J6 log)" 1 "no J6 line was kept" "$out" "$rc"
for name in $( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J6_OKS[@]}" ); do
  out="$(sumrun 9 9 "missing:$name")"; rc=$?
  verdict "jobs_summary: 'J6 OK $name' is missing" 1 "J6 printed 'J6 OK $name' 0 time(s)" "$out" "$rc"
done
firstj6="$( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J6_OKS[0]}" )"
out="$(sumrun 9 9 "twice:$firstj6")"; rc=$?
verdict "jobs_summary: a J6 line printed twice" 1 "J6 printed 'J6 OK $firstj6' 2 time(s)" "$out" "$rc"
out="$(sumrun 9 9 extra)"; rc=$?
verdict "jobs_summary: a J6 line the stage does not know" 1 "J6 printed $((nj6 + 1)) 'J6 OK' line(s), want exactly $nj6" "$out" "$rc"

# ── jobs_secret_leak ──
rnd() { local n="$1" i=0 s=""; while [ "$i" -lt "$n" ]; do s="$s$(printf '%02x' $((RANDOM % 256)))"; i=$((i+1)); done; printf '%s\n' "$s"; }
b64u() { printf '%s' "$1" | base64 | tr -d '=\n' | tr '+/' '-_'; }
FAKE_JWT="$(b64u '{"alg":"HS256","typ":"JWT"}').$(b64u '{"sub":"stand-in","role":"authenticated"}').$(b64u 'a-signature-of-some-length')"   # built here, never stored: a token-shaped string must not sit in a committed file
SA="$(rnd 32)"; SB="$(rnd 32)"; SV="$(rnd 32)"; SO="$(rnd 32)"
leak_run() { # <jobs-a log> <jobs-b log> <m1j log> <jobsdns log> <the scenario program's own log> [empty-secrets] [kept log of module 1: its text, or NONE for no kept log, or EMPTY for an empty one]
  rm -rf "$T/lk"; mkdir -p "$T/lk"; printf '%s' "$1" > "$T/lk/jobs-a.txt"; printf '%s' "$2" > "$T/lk/jobs-b.txt"; printf '%s' "$3" > "$T/lk/m1j.txt"; printf '%s' "$4" > "$T/lk/jobsdns.txt"; printf '%s\n' "$5" > "$T/lk/jobs-run.log"
  case "${7:-NONE}" in NONE) ;; EMPTY) : > "$T/lk/jobs-m1j-before-switch-1.log";; *) printf '%s\n' "$7" > "$T/lk/jobs-m1j-before-switch-1.log";; esac
  ( set -u; WORK="$T/lk"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"
    DC() { if [ "$1" = logs ]; then cat "$T/lk/${@: -1}.txt"; else return 1; fi; }
    if [ -n "${6:-}" ]; then JOBS_JWT=""; JOBS_M1K=""; JOBS_VENDOR=""; JOBS_M1OP=""; else JOBS_JWT="$SA"; JOBS_M1K="$SB"; JOBS_VENDOR="$SV"; JOBS_M1OP="$SO"; fi
    jobs_secret_leak ) 2>&1
}
out="$(leak_run 'engine started' 'standby' 'drainer starting' 'dns up' 'verify ok')"; rc=$?
verdict "jobs_secret_leak: clean logs" 0 "appears in the logs of jobs-a, jobs-b, m1j and jobsdns" "$out" "$rc"
verdict "jobs_secret_leak: ... and says how many logs of module 1 it kept (none here)" 0 "module 1: the present container and 0 kept before a switch" "$out" "$rc"
out="$(leak_run 'engine started' 'standby' 'drainer starting' 'dns up' 'verify ok' "" 'module 1 before the switch')"; rc=$?
verdict "jobs_secret_leak: a clean kept log of module 1 is read too" 0 "the present container and 1 kept before a switch" "$out" "$rc"
out="$(leak_run "config $SA loaded" 'standby' 'drainer' 'dns' 'fine')"; rc=$?
verdict "jobs_secret_leak: the JWT secret in an instance's log is red, names the log, shows nothing" 1 "appears in leak-jobs-a.log (the log is not shown" "$out" "$rc" "$SA"
out="$(leak_run 'engine' 'standby' "derived from $SB" 'dns' 'fine')"; rc=$?
verdict "jobs_secret_leak: the key-derivation secret in module 1's log is red" 1 "appears in leak-m1j.log (the log is not shown" "$out" "$rc" "$SB"
out="$(leak_run 'engine' 'standby' "a key $SV was here" 'dns' 'fine')"; rc=$?
verdict "jobs_secret_leak: the stand-in vendor key in module 1's present log is red" 1 "appears in leak-m1j.log (the log is not shown" "$out" "$rc" "$SV"
out="$(leak_run 'engine' 'standby' 'drainer' 'dns' 'fine' "" "the vendor key $SV in the container the switch replaced")"; rc=$?
verdict "jobs_secret_leak: the stand-in vendor key in a log module 1 kept before a switch is red, naming it" 1 "appears in jobs-m1j-before-switch-1.log (the log is not shown" "$out" "$rc" "$SV"
out="$(leak_run 'engine' 'standby' "operator key $SO in a log" 'dns' 'fine')"; rc=$?
verdict "jobs_secret_leak: module 1's operator key in module 1's log is red, names the log, shows nothing" 1 "appears in leak-m1j.log (the log is not shown" "$out" "$rc" "$SO"
out="$(leak_run 'engine' 'standby' 'drainer' 'dns' "Authorization: Bearer $SO")"; rc=$?
verdict "jobs_secret_leak: module 1's operator key in the scenario program's own output is red" 1 "appears in jobs-run.log" "$out" "$rc" "$SO"
out="$(leak_run 'engine' 'standby' 'drainer' 'dns' 'fine' "" EMPTY)"; rc=$?
verdict "jobs_secret_leak: an empty log kept before a switch is a scan of nothing" 1 "the log jobs-m1j-before-switch-1.log, which the leak check must read, is missing or empty" "$out" "$rc"
out="$(leak_run 'engine' 'standby' 'drainer' 'dns' "key=$SV")"; rc=$?
verdict "jobs_secret_leak: the stand-in vendor key in the scenario program's own output is red" 1 "appears in jobs-run.log" "$out" "$rc" "$SV"
out="$(leak_run 'engine' 'standby' 'drainer' 'dns' "Authorization: Bearer $FAKE_JWT")"; rc=$?
verdict "jobs_secret_leak: a JWT-shaped string in the scenario program's own log is red" 1 "something shaped like a JWT" "$out" "$rc" "$FAKE_JWT"
verdict "jobs_secret_leak: ... naming the log it was in" 1 "appears in jobs-run.log" "$out" "$rc"
out="$(leak_run 'a header eyJhbGci on its own, and a.b.c, and eyJ.x.y' 'standby' 'drainer' 'dns' 'fine')"; rc=$?
verdict "jobs_secret_leak: strings that only start like a token are not a token" 0 "appears in the logs of jobs-a" "$out" "$rc"
out="$(leak_run '' 'standby' 'drainer' 'dns' 'fine')"; rc=$?
verdict "jobs_secret_leak: an empty log is a scan of nothing" 1 "the log of jobs-a, which the leak check must read, is empty" "$out" "$rc"
out="$(leak_run 'engine' 'standby' 'drainer' 'dns' 'fine' empty)"; rc=$?
verdict "jobs_secret_leak: empty secrets would match every line: refused" 1 "the secrets of this run are empty" "$out" "$rc"

# ── jobs_m1j_vendor (J6): re-creating module 1 with its vendor fallback on or off, and proving the container got it ──
cat > "$T/m1j-env.sh" <<'EOF'
DC() {   # docker compose, as a stand-in: ps answers a container id, logs a line, up records the variables the stage set for that one command and answers SC_UP_RC
  case "$1" in
    ps)   [ "${SC_NOCID:-0}" = 1 ] || echo cid-m1j; return 0;;
    logs) echo "module 1 logged a line"; return 0;;
    up)   echo "UP mode=${H_M1J_FALLBACK_MODE-unset} dpa=${H_M1J_DPA_CONFIRMED-unset} cap=${H_M1J_DAILY_SPEND_CAP-unset} keylen=${#H_M1J_VENDOR_KEY}" >> "$WORK/m1j-up.log"; return "${SC_UP_RC:-0}";;
  esac
  return 0
}
docker() {   # docker inspect -f '{{range .Config.Env}}...' <cid>: what the container "has"
  [ "$1" = inspect ] || return 0
  printf 'PATH=/usr/bin\nTM_FALLBACK_MODE=%s\nTM_EXTERNAL_DPA_CONFIRMED=%s\nTM_EXTERNAL_DAILY_SPEND_CAP=%s\nTM_EXTERNAL_ZEROBOUNCE_KEY_ENV=%s\nJOBS_VENDOR_VAR=%s\n' "${SC_MODE-off}" "${SC_DPA-false}" "${SC_CAP-0}" "${SC_KEYENV-JOBS_VENDOR_VAR}" "${SC_KEYVAL-}"
}
EOF
m1jrun() { # <on|off> [stage's vendor key] -- the container's answer is the SC_* variables of the caller
  ( set -u; W="$T/m1j"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"; . "$T/m1j-env.sh"; JOBS_VENDOR="${2-$SV}"; jobs_m1j_vendor "$1"; echo "UPLOG: $(cat "$W/m1j-up.log" 2>/dev/null | tr '\n' ' ')"; echo "KEPT: $(ls "$W"/jobs-m1j-before-switch-*.log 2>/dev/null | wc -l | tr -d ' ')" ) 2>&1
}
out="$(SC_MODE=enabled SC_DPA=true SC_CAP=100 SC_KEYVAL="$SV" m1jrun on)"; rc=$?
verdict "jobs_m1j_vendor: on, and the container has what was said" 0 "was re-created with its vendor fallback on: TM_FALLBACK_MODE=enabled, TM_EXTERNAL_DPA_CONFIRMED=true, TM_EXTERNAL_DAILY_SPEND_CAP=100" "$out" "$rc" "$SV"
verdict "jobs_m1j_vendor: on: the stage set the four variables for that one command (the key as 64 characters)" 0 "UP mode=enabled dpa=true cap=100 keylen=64" "$out" "$rc"
verdict "jobs_m1j_vendor: on: the log of the container it replaces was kept" 0 "KEPT: 1" "$out" "$rc"
verdict "jobs_m1j_vendor: on: the key is not shown, only that the container holds it" 0 "holds the minted stand-in key (not shown)" "$out" "$rc" "$SV"
out="$(m1jrun off)"; rc=$?
verdict "jobs_m1j_vendor: off, and the container has what was said" 0 "was re-created with its vendor fallback off: TM_FALLBACK_MODE=off, TM_EXTERNAL_DPA_CONFIRMED=false, TM_EXTERNAL_DAILY_SPEND_CAP=0, the key variable JOBS_VENDOR_VAR is empty" "$out" "$rc"
verdict "jobs_m1j_vendor: off: no key and a cap of 0 are what compose is handed" 0 "UP mode=off dpa=false cap=0 keylen=0" "$out" "$rc"
out="$(SC_MODE=off SC_DPA=true SC_CAP=100 SC_KEYVAL="$SV" m1jrun on)"; rc=$?
verdict "jobs_m1j_vendor: on, a container whose mode is still off is red naming the dial" 1 "TM_FALLBACK_MODE=off, want enabled" "$out" "$rc" "$SV"
out="$(SC_MODE=enabled SC_DPA=false SC_CAP=100 SC_KEYVAL="$SV" m1jrun on)"; rc=$?
verdict "jobs_m1j_vendor: on, a DPA that is not confirmed is red" 1 "TM_EXTERNAL_DPA_CONFIRMED=false, want true" "$out" "$rc"
out="$(SC_MODE=enabled SC_DPA=true SC_CAP=0 SC_KEYVAL="$SV" m1jrun on)"; rc=$?
verdict "jobs_m1j_vendor: on, a spend cap of 0 is red" 1 "TM_EXTERNAL_DAILY_SPEND_CAP=0, want 100" "$out" "$rc"
out="$(SC_MODE=enabled SC_DPA=true SC_CAP=100 SC_KEYENV=ZEROBOUNCE_API_KEY SC_KEYVAL="$SV" m1jrun on)"; rc=$?
verdict "jobs_m1j_vendor: on, a container that names another variable for the key is red" 1 "does not name JOBS_VENDOR_VAR as the variable that holds the vendor key" "$out" "$rc" "$SV"
out="$(SC_MODE=enabled SC_DPA=true SC_CAP=100 SC_KEYVAL="" m1jrun on)"; rc=$?
verdict "jobs_m1j_vendor: on, a container with an empty key is red" 1 "is not the minted stand-in key (it is 0 characters long)" "$out" "$rc"
out="$(SC_MODE=enabled SC_DPA=true SC_CAP=100 SC_KEYVAL="$SB" m1jrun on)"; rc=$?
verdict "jobs_m1j_vendor: on, a container with another key is red and shows neither" 1 "is not the minted stand-in key (it is 64 characters long)" "$out" "$rc" "$SB"
out="$(SC_MODE=off SC_DPA=false SC_CAP=0 SC_KEYVAL="$SV" m1jrun off)"; rc=$?
verdict "jobs_m1j_vendor: off, a container that still holds a key is red" 1 "holds a value (64 characters) with the vendor switched off" "$out" "$rc" "$SV"
out="$(SC_MODE=enabled SC_DPA=true SC_CAP=100 SC_KEYVAL="" m1jrun on "")"; rc=$?
verdict "jobs_m1j_vendor: on with no minted key is refused before anything is re-created" 1 "the stand-in vendor key was not minted" "$out" "$rc"
out="$(SC_UP_RC=1 SC_MODE=enabled SC_DPA=true SC_CAP=100 SC_KEYVAL="$SV" m1jrun on)"; rc=$?
verdict "jobs_m1j_vendor: a container that does not become healthy is red, naming the mode" 1 "did not become healthy with its vendor fallback on" "$out" "$rc"
out="$(SC_NOCID=1 SC_MODE=off m1jrun off)"; rc=$?
verdict "jobs_m1j_vendor: no container after the re-create is red" 1 "has no container after it was re-created" "$out" "$rc"
out="$(m1jrun sideways)"; rc=$?
verdict "jobs_m1j_vendor: a mode that is neither on nor off" 1 "sideways is neither on nor off" "$out" "$rc"

# ── jobs_j6 and its helpers, against stand-ins ──
cat > "$T/j6-env.sh" <<'EOF'
# stand-ins for what jobs_j6 calls: the scenario program (jobs_scn), the instance, module 1's switch, the creation of a job. STUB_MODE is what module 1 is "switched to"; a scenario command whose arguments
# contain J6_FAIL_AT fails (exit 1) with the reason "stand-in failure".
JOBS_API_A="http://jobs-a:8080"
STUB_MODE=off; : > "$WORK/j6-trace.log"
jobs_up() { echo "stub: $1 is up" >> "$WORK/j6-trace.log"; }
jobs_m1j_vendor() { STUB_MODE="$1"; echo "m1j $1" >> "$WORK/j6-trace.log"; }
jobs_remember_wait() { :; }
jobs_probe_m1j() { echo "wget: can't connect to remote host: Connection refused"; return 1; }
DC() { echo "stub DC $*" >> "$WORK/j6-trace.log"; return 0; }
jobs_create() { N=$((${N:-0} + 1)); JOB="00000000-0000-4000-8000-0000000000$(printf '%02d' "$N")"; PENDING=$(( ${JOBS_J6_ROWS:-40} - 4 )); JOBS_OUT="{\"fact\":\"created\",\"job\":\"$JOB\",\"pending\":$PENDING,\"fingerprint\":\"$(printf '%064x' "$N")\"}"; JOBS_RC=0; }
jobs_scn() {
  echo "$*" >> "$WORK/j6-scn.log"
  JOBS_RC=0; JOBS_ERR=""; JOBS_OUT=""
  case "$*" in *"${J6_FAIL_AT:-@@never@@}"*) JOBS_RC=1; JOBS_ERR="stand-in failure"; return 1;; esac
  case "$1" in
    confirm) case "$*" in *refused:*) JOBS_OUT='{"fact":"confirm","outcome":"refused","status":409,"code":"preview_stale"}';;
                          *) [ "$STUB_MODE" = on ] && r=$((PENDING * 2)) || r=$PENDING; JOBS_OUT="{\"fact\":\"confirm\",\"outcome\":\"ok\",\"status\":\"scheduled\",\"reserved\":$r}";; esac;;
    preview) JOBS_OUT="{\"fact\":\"preview\",\"fingerprint\":\"$(printf '%064x' "$([ "$STUB_MODE" = on ] && echo 9999 || echo 1)")\"}";;
  esac
  return 0
}
EOF
j6run() { # [env assignments are the caller's] -> the output of jobs_j6 over the stand-ins, then the trace
  ( set -u; W="$T/j6"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"; . "$T/j6-env.sh"; jobs_j6; echo "RC-OF-J6: $?"; echo "TRACE: $(tr '\n' '|' < "$W/j6-trace.log")"; echo "J6LOG: $(tr '\n' '|' < "$W/jobs-j6.log")" ) 2>&1
}
names_j6="$( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s|' "${JOBS_J6_OKS[@]}" )"
out="$(j6run)"; rc=$?
verdict "jobs_j6: with everything answering it ends green" 0 "RC-OF-J6: 0" "$out" "$rc"
verdict "jobs_j6: ... printing every J6 line, once each, in the order of the list" 0 "J6LOG: $(printf '%s' "$names_j6" | sed 's/\([^|]*\)|/J6 OK \1|/g')" "$out" "$rc"
verdict "jobs_j6: ... and switching module 1 off, on and off again, in that order, after the instance is up" 0 "stub: jobs-a is up|m1j off|" "$out" "$rc"
verdict "jobs_j6: ... off, then on, then off (the trace says it in that order)" 0 "$([ "$(printf '%s' "$out" | grep -o 'm1j \(on\|off\)|' | tr -d '\n')" = 'm1j off|m1j on|m1j off|' ] && echo 'm1j off|m1j on|m1j off|' || echo WRONG-ORDER)" "$out" "$rc"
verdict "jobs_j6: module 1 is stopped and started again for the last proof" 0 "stub DC stop -t 30 m1j" "$out" "$rc"
verdict "jobs_j6: ... and started again" 0 "stub DC up -d --no-deps --wait --wait-timeout 240 m1j" "$out" "$rc"
scn="$T/j6/j6-scn.log"
verdict "jobs_j6: the OFF preview asks for 1 credit a row, 36 credits, 36 units, the module read, and a rate unit that is NOT the vendor's" 0 "preview --api http://jobs-a:8080 --job 00000000-0000-4000-8000-000000000001 --expect unit_cost=1,credits=36,units=36,known=1,rate_unit!=m1_vendor" "$(cat "$scn")" 0
verdict "jobs_j6: the ON preview asks for 2 credits a row, 72 credits and the vendor unit" 0 "unit_cost=2,credits=72,units=36,known=1,rate_unit=m1_vendor" "$(cat "$scn")" 0
verdict "jobs_j6: the OFF reserve is 36 credits at 1, the snapshot without the vendor unit" 0 "reserve_rows=1,unit_cost=1,units=36,reserved_credits=36,reserved=36,charged=0,snapshot_units=2,snapshot_vendor=0,rate_unit!=m1_vendor" "$(cat "$scn")" 0
verdict "jobs_j6: the ON reserve is 72 credits at 2, the snapshot with the vendor unit frozen at 2" 0 "reserve_rows=1,unit_cost=2,units=36,reserved_credits=72,reserved=72,charged=0,snapshot_units=3,snapshot_vendor=2,rate_unit=m1_vendor" "$(cat "$scn")" 0
verdict "jobs_j6: the confirm of the preview made under off is expected to be REFUSED as stale, and nothing held" 0 "--expect refused:preview_stale" "$(cat "$scn")" 0
verdict "jobs_j6: ... the refused confirm holds nothing (no reserve row, no snapshot, no reserved balance)" 0 "reserve_rows=0,reserved=0,snapshot_units=0,balance_reserved=0" "$(cat "$scn")" 0
verdict "jobs_j6: every confirm is SCHEDULED an hour ahead (the engine never starts the job)" 0 "--scheduled-in 3600" "$(cat "$scn")" 0
verdict "jobs_j6: the cancels release the whole reserve (36, 36 and 72 credits)" 0 "reserved=72,released=72,remainder=0,release_rows=1,balance_reserved=0" "$(cat "$scn")" 0
verdict "jobs_j6: the flag is asserted to follow module 1 with its source" 0 "reachable=true,source=m1_describe,from_module1>=1,last_reachable=true,last_source=m1_describe" "$(cat "$scn")" 0
verdict "jobs_j6: ... and back (two changes by module 1's word)" 0 "reachable=false,source=m1_describe,from_module1>=2,last_reachable=false,last_source=m1_describe" "$(cat "$scn")" 0
verdict "jobs_j6: while module 1 is stopped the preview says it was not read, at 1 a row" 0 "known=0,unit_cost=1,credits=36,rate_unit!=m1_vendor" "$(cat "$scn")" 0
verdict "jobs_j6: once it is back the preview says it was read" 0 "known=1,unit_cost=1,credits=36" "$(cat "$scn")" 0
verdict "jobs_j6: module 1's own describe is read in each of the five states (false, true, false and the wait for the registration)" 0 "vendor --wait-registered 120 --expect known=1,reachable=false" "$(cat "$scn")" 0
verdict "jobs_j6: ... true after the flip" 0 "vendor --expect known=1,reachable=true" "$(cat "$scn")" 0
verdict "jobs_j6: ... false after the second flip" 0 "vendor --expect known=1,reachable=false" "$(cat "$scn")" 0
# a failing step stops the stage at that step
for at in "vendor --wait-registered" "--expect refused:preview_stale" "reserve_rows=1,unit_cost=2" "reachable=false,source=m1_describe,from_module1>=2" "known=0,unit_cost=1"; do
  out="$(J6_FAIL_AT="$at" j6run)"; rc=$?
  verdict "jobs_j6: a scenario command that fails ($at) stops the stage (exit 1) with its reason" 1 "the scenario program exited 1: stand-in failure" "$out" "$rc" "RC-OF-J6: 0"
done
out="$(J6_FAIL_AT="--expect refused:preview_stale" j6run)"; rc=$?
verdict "jobs_j6: ... a stage that stopped at the stale confirm had printed the lines before it" 1 "J6 OK module_says_on_after_the_flip" "$out" "$rc"
verdict "jobs_j6: ... and printed no line after it" 1 "the scenario program exited 1" "$out" "$rc" "J6 OK a_preview_made_under_off_is_stale_at_the_confirm"
# the helpers' arguments, once each way
hp() { ( set -u; W="$T/hp"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"; JOBS_API_A="http://a:1"; PENDING=10; jobs_scn() { echo "SCN $*"; JOBS_RC=0; JOBS_ERR=""; }; "$@" ) 2>&1; }
verdict "jobs_j6_preview: on" 0 "SCN preview --api http://a:1 --job J --expect unit_cost=2,credits=20,units=10,known=1,rate_unit=m1_vendor" "$(hp jobs_j6_preview J 2 on x)" 0
verdict "jobs_j6_preview: off" 0 "SCN preview --api http://a:1 --job J --expect unit_cost=1,credits=10,units=10,known=1,rate_unit!=m1_vendor" "$(hp jobs_j6_preview J 1 off x)" 0
verdict "jobs_j6_reserve: on" 0 "SCN reserve --job J --expect reserve_rows=1,unit_cost=2,units=10,reserved_credits=20,reserved=20,charged=0,snapshot_units=3,snapshot_vendor=2,rate_unit=m1_vendor" "$(hp jobs_j6_reserve J 2 on x)" 0
verdict "jobs_j6_reserve: off" 0 "SCN reserve --job J --expect reserve_rows=1,unit_cost=1,units=10,reserved_credits=10,reserved=10,charged=0,snapshot_units=2,snapshot_vendor=0,rate_unit!=m1_vendor" "$(hp jobs_j6_reserve J 1 off x)" 0
verdict "jobs_j6_ok: prints the line and keeps it" 0 "J6 OK some_name" "$(hp jobs_j6_ok some_name; cat "$T/hp/jobs-j6.log" 2>/dev/null)" 0

# ── jobs_m1j_vendor_stub (J7): module 1 re-created with its vendor fallback ON and the stand-in as its vendor, and the container proved to have the base URL ──
cat > "$T/m1js-env.sh" <<'EOF'
DC() {   # docker compose, as a stand-in: ps answers a container id, logs a line, up records the variables the stage set for that one command and answers SC_UP_RC
  case "$1" in
    ps)   [ "${SC_NOCID:-0}" = 1 ] || echo cid-m1j; return 0;;
    logs) echo "module 1 logged a line"; return 0;;
    up)   echo "UP base=${H_M1J_VENDOR_BASE-unset} mode=${H_M1J_FALLBACK_MODE-unset} dpa=${H_M1J_DPA_CONFIRMED-unset} cap=${H_M1J_DAILY_SPEND_CAP-unset} keylen=${#H_M1J_VENDOR_KEY}" >> "$WORK/m1js-up.log"; return "${SC_UP_RC:-0}";;
  esac
  return 0
}
docker() {   # docker inspect: what the container "has" (the base URL and the key are the caller's SC_ variables)
  [ "$1" = inspect ] || return 0
  printf 'PATH=/usr/bin\nTM_FALLBACK_MODE=enabled\nTM_EXTERNAL_DPA_CONFIRMED=true\nTM_EXTERNAL_DAILY_SPEND_CAP=100\nTM_EXTERNAL_ZEROBOUNCE_BASE_URL=%s\nJOBS_VENDOR_VAR=%s\n' "${SC_BASE-http://zbstub:8080}" "${SC_KEYVAL-}"
}
EOF
m1jsrun() { # [stage's vendor key] -- the container's answer is the SC_* variables of the caller
  ( set -u; W="$T/m1js"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"; . "$T/m1js-env.sh"; JOBS_VENDOR="${1-$SV}"; jobs_m1j_vendor_stub; echo "UPLOG: $(cat "$W/m1js-up.log" 2>/dev/null | tr '\n' ' ')" ) 2>&1
}
out="$(SC_KEYVAL="$SV" m1jsrun)"; rc=$?
verdict "jobs_m1j_vendor_stub: the container has the dials, the stand-in as its vendor and the minted key" 0 "was re-created with its vendor fallback ON and http://zbstub:8080 as its vendor" "$out" "$rc" "$SV"
verdict "jobs_m1j_vendor_stub: the stage set the five variables for that one command (the base URL, the key as 64 characters)" 0 "UP base=http://zbstub:8080 mode=enabled dpa=true cap=100 keylen=64" "$out" "$rc"
out="$(SC_BASE="" SC_KEYVAL="$SV" m1jsrun)"; rc=$?
verdict "jobs_m1j_vendor_stub: a container with no base URL (the real vendor, which the network cannot reach) is red naming the variable" 1 "does not have TM_EXTERNAL_ZEROBOUNCE_BASE_URL=http://zbstub:8080" "$out" "$rc" "$SV"
out="$(SC_BASE="https://api.zerobounce.net" SC_KEYVAL="$SV" m1jsrun)"; rc=$?
verdict "jobs_m1j_vendor_stub: a container that dials another vendor is red" 1 "does not have TM_EXTERNAL_ZEROBOUNCE_BASE_URL=http://zbstub:8080" "$out" "$rc"
out="$(SC_KEYVAL="$SB" m1jsrun)"; rc=$?
verdict "jobs_m1j_vendor_stub: a container with another key is red and shows neither" 1 "is not the minted stand-in key (it is 64 characters long)" "$out" "$rc" "$SB" "$SV"
out="$(SC_KEYVAL="" m1jsrun)"; rc=$?
verdict "jobs_m1j_vendor_stub: a container with an empty key is red" 1 "is not the minted stand-in key (it is 0 characters long)" "$out" "$rc"
out="$(SC_KEYVAL="$SV" m1jsrun "")"; rc=$?
verdict "jobs_m1j_vendor_stub: no minted key is refused before anything is re-created" 1 "the stand-in vendor key was not minted" "$out" "$rc"
out="$(SC_UP_RC=1 SC_KEYVAL="$SV" m1jsrun)"; rc=$?
verdict "jobs_m1j_vendor_stub: a container that does not become healthy is red" 1 "did not become healthy with its vendor fallback on and the stand-in as its vendor" "$out" "$rc"
out="$(SC_NOCID=1 SC_KEYVAL="$SV" m1jsrun)"; rc=$?
verdict "jobs_m1j_vendor_stub: no container after the re-create is red" 1 "has no container after it was re-created" "$out" "$rc"

# ── jobs_j7_summary (J7): every assertion once, and nothing else ──
sum7() { # [mode: all (default) | none | missing:<name> | twice:<name> | extra]
  ( set -u; W="$T/su7"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"
    local name mode="${1:-all}"
    case "$mode" in
      none) ;;
      *) : > "$W/jobs-j7.log"
         for name in "${JOBS_J7_OKS[@]}"; do
           case "$mode" in missing:*) [ "$name" != "${mode#missing:}" ] || continue;; esac
           echo "J7 OK $name" >> "$W/jobs-j7.log"
           case "$mode" in twice:*) [ "$name" != "${mode#twice:}" ] || echo "J7 OK $name" >> "$W/jobs-j7.log";; esac
         done
         [ "$mode" != extra ] || echo "J7 OK an_assertion_nobody_listed" >> "$W/jobs-j7.log";;
    esac
    jobs_j7_summary ) 2>&1
}
nj7="$( . "$HERE/stage.sh" >/dev/null 2>&1; echo "${#JOBS_J7_OKS[@]}" )"
[ "$nj7" -ge 6 ] || { echo "selftest: RED — stage.sh lists only $nj7 J7 assertions: stage J7 states at least six"; exit 1; }
out="$(sum7)"; rc=$?
verdict "jobs_j7_summary: every J7 assertion once" 0 "J7: $nj7 of $nj7 assertions held" "$out" "$rc"
out="$(sum7 none)"; rc=$?
verdict "jobs_j7_summary: J7 never ran (no J7 log)" 1 "no J7 line was kept" "$out" "$rc"
for name in $( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J7_OKS[@]}" ); do
  out="$(sum7 "missing:$name")"; rc=$?
  verdict "jobs_j7_summary: 'J7 OK $name' is missing" 1 "J7 printed 'J7 OK $name' 0 time(s)" "$out" "$rc"
done
firstj7="$( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J7_OKS[0]}" )"
out="$(sum7 "twice:$firstj7")"; rc=$?
verdict "jobs_j7_summary: a J7 line printed twice" 1 "J7 printed 'J7 OK $firstj7' 2 time(s)" "$out" "$rc"
out="$(sum7 extra)"; rc=$?
verdict "jobs_j7_summary: a J7 line the stage does not know" 1 "J7 printed $((nj7 + 1)) 'J7 OK' line(s), want exactly $nj7" "$out" "$rc"

# ── jobs_j8_summary (J8): every assertion once, and nothing else ──
sum8() { # [mode: all (default) | none | missing:<name> | twice:<name> | extra]
  ( set -u; W="$T/su8"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"
    local name mode="${1:-all}"
    case "$mode" in
      none) ;;
      *) : > "$W/jobs-j8.log"
         for name in "${JOBS_J8_OKS[@]}"; do
           case "$mode" in missing:*) [ "$name" != "${mode#missing:}" ] || continue;; esac
           echo "J8 OK $name" >> "$W/jobs-j8.log"
           case "$mode" in twice:*) [ "$name" != "${mode#twice:}" ] || echo "J8 OK $name" >> "$W/jobs-j8.log";; esac
         done
         [ "$mode" != extra ] || echo "J8 OK an_assertion_nobody_listed" >> "$W/jobs-j8.log";;
    esac
    jobs_j8_summary ) 2>&1
}
nj8="$( . "$HERE/stage.sh" >/dev/null 2>&1; echo "${#JOBS_J8_OKS[@]}" )"
[ "$nj8" -ge 15 ] || { echo "selftest: RED — stage.sh lists only $nj8 J8 assertions: stage J8 states at least fifteen"; exit 1; }
out="$(sum8)"; rc=$?
verdict "jobs_j8_summary: every J8 assertion once" 0 "J8: $nj8 of $nj8 assertions held" "$out" "$rc"
out="$(sum8 none)"; rc=$?
verdict "jobs_j8_summary: J8 never ran (no J8 log)" 1 "no J8 line was kept" "$out" "$rc"
for name in $( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J8_OKS[@]}" ); do
  out="$(sum8 "missing:$name")"; rc=$?
  verdict "jobs_j8_summary: 'J8 OK $name' is missing" 1 "J8 printed 'J8 OK $name' 0 time(s)" "$out" "$rc"
done
firstj8="$( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J8_OKS[0]}" )"
out="$(sum8 "twice:$firstj8")"; rc=$?
verdict "jobs_j8_summary: a J8 line printed twice" 1 "J8 printed 'J8 OK $firstj8' 2 time(s)" "$out" "$rc"
out="$(sum8 extra)"; rc=$?
verdict "jobs_j8_summary: a J8 line the stage does not know" 1 "J8 printed $((nj8 + 1)) 'J8 OK' line(s), want exactly $nj8" "$out" "$rc"

# ── jobs_j8 (J8) and its evidence, against stand-ins for the scenario program, the instance and module 1 ──
cat > "$T/j8-env.sh" <<'EOF'
# stand-ins for what jobs_j8 calls: the scenario program (jobs_scn: it prints what J8_OUT says and exits J8_RC), the instance, module 1's switch and the logs. Every call is traced.
JOBS_API_A="http://jobs-a:8080"
: > "$WORK/j8-trace.log"; : > "$WORK/j8-scn.log"; : > "$WORK/j8-sql.log"; : > "$WORK/j8-logs.log"
jobs_up() { echo "up $1" >> "$WORK/j8-trace.log"; }
jobs_m1j_vendor() { echo "m1j $1" >> "$WORK/j8-trace.log"; }
DC() {
  case "$1" in
    logs)
      echo "$*" >> "$WORK/j8-logs.log"
      case "${@: -1}" in
        jobs-a) printf 'jobs-a  | {"msg":"a job step took longer than the slow-step limit","job":"%s","step":"cancelling","phases":"cancel 14.9s (failed: timed out)"}\njobs-a  | {"msg":"results recorded","job":"%s"}\njobs-a  | {"msg":"a line of another job","job":"ffffffff-0000-4000-8000-0000000000ff"}\n' "$J8_JOB" "$J8_JOB"
                printf 'jobs-a  | {"time":"2026-11-29T12:00:05.100Z","level":"DEBUG","msg":"module 1 answered the cancel","job":"%s","outcome":"cancelled"}\n' "$J8_JOB"
                printf 'jobs-a  | {"time":"2026-11-29T12:00:50.600Z","level":"DEBUG","msg":"the module cannot answer; the job stays where it is","job":"%s","why":"cancel timed out"}\n' "$J8_JOB"
                printf 'jobs-a  | {"time":"2026-11-29T12:00:51.000Z","level":"DEBUG","msg":"the observe walk ended","job":"%s","pages":94,"module_ms":6700,"store_ms":4000}\n' "$J8_JOB"
                printf 'jobs-a  | {"time":"2026-11-29T12:00:51.100Z","level":"DEBUG","msg":"module 1 results walk ended","module_job":"11111111-2222-4333-8444-555555555555","pages":94,"slowest_page_ms":300}\n'
                printf 'jobs-a  | {"time":"2026-11-29T12:00:52.000Z","level":"DEBUG","msg":"module 1 answered the cancel","job":"ffffffff-0000-4000-8000-0000000000ff","outcome":"cancelled-of-another-job"}\n';;
        m1j)    echo "m1j     | module 1 logged a line"
                echo "m1j-1  | 2026/11/29 12:00:01 cancel: job=11111111-2222-4333-8444-555555555555 outcome=cancelled mark_ms=3 sweep_ms=44000 chunks=19 rows=93803 total_ms=45010 pool=3/12 pool_waits=0 pool_wait_ms=0"
                echo "m1j-1  | 2026/11/29 12:00:02 cancel: slow chunk job=11111111-2222-4333-8444-555555555555 rows=5000 chunk_size=5000 ms=4100"
                echo "m1j-1  | 2026/11/29 12:00:03 cancel-sweep: moved 12 unclaimed row(s) of cancelled job(s) to cancelled (pass: jobs=1 rows=12)"
                echo "m1j-1  | 2026/11/29 12:00:04 queue drainer: starting (worker=w lease_ttl=1m5s batch=10)"
                echo "m1j-1  | 2026/11/29 12:00:05 queue drainer: cancel gate failed for item x (left leased, not probed): boom";;
      esac
      return 0;;
    exec)
      printf '%s\n' "${@: -1}" >> "$WORK/j8-sql.log"
      echo "in_flight|6157|6157|STUB-PSQL-ROW"
      return 0;;
  esac
  echo "stub DC $*" >> "$WORK/j8-trace.log"; return 0
}
jobs_scn() {
  echo "$*" >> "$WORK/j8-scn.log"
  JOBS_RC="${J8_RC:-0}"; JOBS_OUT="$J8_OUT"; JOBS_ERR=""
  [ "$JOBS_RC" = 0 ] || JOBS_ERR="FAIL cancel_reached_cancelled_within_the_target: stand-in failure"
  return "$JOBS_RC"
}
EOF
j8run() { # <mode: all (default) | rc1 | rc1nojob | missing:<name> | twice:<name> | extra | nosummary> -> the output of jobs_j8 over the stand-ins, then its trace
  ( set -u; W="$T/j8"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"; . "$T/j8-env.sh"
    J8_JOB="00000000-0000-4000-8000-0000000000e8"; export J8_JOB
    local name mode="${1:-all}" out summary
    summary='{"fact":"bigcancel","job":"'"$J8_JOB"'","rows":100000,"pending":99960,"target_s":60,"status":"cancelled","cancel_to_cancelled_s":41.2,"cancel_to_cancelled_db_s":41,"cancelling_to_completing_db_s":40.1,"completing_to_cancelled_db_s":0.9,"max_results_page_ms":210,"max_module1_status_ms":150,"module1_final":"complete complete=true submitted=99960 settled=600 cancelled=99360 pending=0 cancel_requested=true","charged":590,"verdict":"ok"}'
    out='{"fact":"created","user":"u","job":"'"$J8_JOB"'","rows":100000}'$'\n''{"fact":"bigcancel_phase","phase":"start","seconds":3.1,"module_ref":"11111111-2222-4333-8444-555555555555"}'
    for name in "${JOBS_J8_OKS[@]}"; do
      case "$mode" in missing:*) [ "$name" != "${mode#missing:}" ] || continue;; esac
      out="$out"$'\n'"OK $name"
      case "$mode" in twice:*) [ "$name" != "${mode#twice:}" ] || out="$out"$'\n'"OK $name";; esac
    done
    [ "$mode" != extra ] || out="$out"$'\n'"OK an_assertion_nobody_listed"
    [ "$mode" = nosummary ] || out="$out"$'\n'"$summary"
    case "$mode" in
      rc1)       J8_RC=1;;
      rc1nojob)  J8_RC=1; out='{"fact":"nothing"}';;
      rc1noref)  J8_RC=1; out="$(printf '%s\n' "$out" | grep -v '"phase":"start"')";;
    esac
    J8_OUT="$out"; export J8_OUT J8_RC
    ( jobs_j8; echo "RC-OF-J8: $?" ) 2>&1
    echo "TRACE: $(tr '\n' '|' < "$W/j8-trace.log")"
    echo "SCN: $(tr '\n' '|' < "$W/j8-scn.log")"
    echo "SQL: $(wc -l < "$W/j8-sql.log" | tr -d ' ') statement(s)"
    echo "LOGCALLS: $(tr '\n' '|' < "$W/j8-logs.log")"
    echo "J8LOG: $(grep -c '^J8 OK ' "$W/jobs-j8.log") lines" ) 2>&1
}
out="$(j8run)"; rc=$?
verdict "jobs_j8: with everything answering it ends green" 0 "RC-OF-J8: 0" "$out" "$rc"
verdict "jobs_j8: ... printing every J8 line (and keeping them for the summary)" 0 "J8LOG: $nj8 lines" "$out" "$rc"
verdict "jobs_j8: ... jobs-b is stopped, then jobs-a is up, then module 1 is re-created with its vendor fallback off, in that order (one instance serves the requests whose log is read)" 0 "TRACE: stub DC stop -t 10 jobs-b|up jobs-a|m1j off|" "$out" "$rc"
verdict "jobs_j8: ... and gives the scenario program the list size and NO target of its own (it reads the dial's default)" 0 "SCN: bigcancel --api http://jobs-a:8080 --rows 100000|" "$out" "$rc"
verdict "jobs_j8: ... and says the seconds, the database's seconds, the split and module 1's end" 0 "was cancelled 41.2 s after the request (the database says 41 s; target 60 s): cancelling to completing 40.1 s, completing to cancelled 0.9 s; module 1 ended: complete complete=true submitted=99960 settled=600 cancelled=99360 pending=0 cancel_requested=true; 590 charge row(s)" "$out" "$rc"
verdict "jobs_j8: ... and prints the engine's slow-step lines of THAT job, and none of another job's" 0 "1 engine step(s) of job 00000000-0000-4000-8000-0000000000e8 took longer than the slow-step limit" "$out" "$rc" "a line of another job"
verdict "jobs_j8: ... the slow-step line carries its phases" 0 "cancel 14.9s (failed: timed out)" "$out" "$rc"
verdict "jobs_j8: ON A GREEN RUN the timeline prints module 1's per-call cancel line, prefixed J8 m1 |" 0 "J8 m1 | 2026/11/29 12:00:01 cancel: job=11111111-2222-4333-8444-555555555555 outcome=cancelled mark_ms=3 sweep_ms=44000 chunks=19 rows=93803 total_ms=45010 pool=3/12" "$out" "$rc"
verdict "jobs_j8: ... and its slow chunk line" 0 "J8 m1 | 2026/11/29 12:00:02 cancel: slow chunk job=11111111-2222-4333-8444-555555555555 rows=5000 chunk_size=5000 ms=4100" "$out" "$rc"
verdict "jobs_j8: ... and its maintenance pass (a line that holds cancel-sweep:)" 0 "J8 m1 | 2026/11/29 12:00:03 cancel-sweep: moved 12 unclaimed row(s)" "$out" "$rc"
verdict "jobs_j8: ... and counts them (three lines of module 1's)" 0 "J8 timeline: 3 line(s) of module 1's log since" "$out" "$rc"
verdict "jobs_j8: ... and prints no other line of module 1's (the drainer's, a line that says 'cancel gate' and not 'cancel:')" 0 "J8 m1 |" "$out" "$rc" "queue drainer"
verdict "jobs_j8: ... the engine's debug line of a Cancel call that returned, with its time, prefixed J8 engine |" 0 'J8 engine | {"time":"2026-11-29T12:00:05.100Z","level":"DEBUG","msg":"module 1 answered the cancel","job":"00000000-0000-4000-8000-0000000000e8","outcome":"cancelled"}' "$out" "$rc"
verdict "jobs_j8: ... the one of a Cancel call that did not answer, with its reason" 0 'J8 engine | {"time":"2026-11-29T12:00:50.600Z","level":"DEBUG","msg":"the module cannot answer; the job stays where it is","job":"00000000-0000-4000-8000-0000000000e8","why":"cancel timed out"}' "$out" "$rc"
verdict "jobs_j8: ... the observe walk's own line, and the listing's (which names module 1's id of the job)" 0 'J8 engine | {"time":"2026-11-29T12:00:51.100Z","level":"DEBUG","msg":"module 1 results walk ended","module_job":"11111111-2222-4333-8444-555555555555"' "$out" "$rc"
verdict "jobs_j8: ... the slow step too, in the same timeline (not only in the evidence)" 0 'J8 engine | {"msg":"a job step took longer than the slow-step limit","job":"00000000-0000-4000-8000-0000000000e8","step":"cancelling"' "$out" "$rc"
verdict "jobs_j8: ... five engine lines of THIS job and none of another's (the line that answered another job's cancel is not printed)" 0 "J8 timeline: 5 engine line(s) of jobs-a for job 00000000-0000-4000-8000-0000000000e8" "$out" "$rc" "cancelled-of-another-job"
verdict "jobs_j8: ... and not the lines that are not about a step's time (results recorded)" 0 "J8 engine |" "$out" "$rc" 'J8 engine | {"msg":"results recorded"'
verdict "jobs_j8: the logs are read since the stage began (a UTC time of the host), for module 1 and for jobs-a" 0 "logs-since" "$(f="$T/j8/j8-logs.log"; [ "$(grep -cE '^logs --no-color --since 20[0-9]{2}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z m1j$' "$f")" = 1 ] && grep -qE '^logs --no-color --since 20[0-9]{2}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z jobs-a$' "$f" && echo logs-since || { echo WRONG; cat "$f"; })" 0
verdict "jobs_j8: ... and, being green, not the whole tail of the log (that is for a failure)" 0 "took longer than the slow-step limit (jobs-a's log; the last 40, each with its phases)" "$out" "$rc" "the last 150 lines of jobs-a"
for name in $( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J8_OKS[@]}" ); do
  out="$(j8run "missing:$name")"; rc=$?
  verdict "jobs_j8: 'OK $name' is missing from the scenario program's output" 0 "J8: the scenario program printed 'OK $name' 0 time(s)" "$out" "$rc"
done
out="$(j8run "twice:$firstj8")"; rc=$?
verdict "jobs_j8: a line printed twice is red" 0 "J8: the scenario program printed 'OK $firstj8' 2 time(s)" "$out" "$rc"
out="$(j8run extra)"; rc=$?
verdict "jobs_j8: a line the stage does not know is red" 0 "J8: the scenario program printed $((nj8 + 1)) OK line(s), want exactly $nj8" "$out" "$rc"
out="$(j8run nosummary)"; rc=$?
verdict "jobs_j8: no summary fact is red" 0 "J8: the scenario program printed no summary line" "$out" "$rc"
out="$(j8run rc1)"; rc=$?
verdict "jobs_j8: a scenario program that fails is red, naming its exit status and pointing at the evidence" 0 "J8: the cancel of a job of 100000 rows: the scenario program exited 1" "$out" "$rc"
verdict "jobs_j8: ... and then prints the whole evidence: the job's last engine lines and module 1's tail" 0 "the last 150 lines of jobs-a that mention job 00000000-0000-4000-8000-0000000000e8" "$out" "$rc"
verdict "jobs_j8: ... module 1's tail too" 0 "the last 80 lines of module 1 (m1j)" "$out" "$rc"
verdict "jobs_j8: ... and the failure is the stage's own die, never a green" 0 "DIE: J8: the cancel of a job of 100000 rows" "$out" "$rc" "RC-OF-J8: 0"
verdict "jobs_j8: ON A RED RUN the same timeline is printed too (module 1's cancel line and the engine's debug line of the cancel)" 0 "J8 m1 | 2026/11/29 12:00:01 cancel: job=11111111-2222-4333-8444-555555555555 outcome=cancelled" "$out" "$rc" "RC-OF-J8: 0"
verdict "jobs_j8: ... the engine's, with its time" 0 '"time":"2026-11-29T12:00:05.100Z","level":"DEBUG","msg":"module 1 answered the cancel"' "$out" "$rc"
verdict "jobs_j8: ... before the evidence and the failure (the timeline comes first, so a red run still shows it)" 0 "timeline-first" "$(printf '%s\n' "$out" | awk '/J8 timeline: .* line\(s\) of module 1/ {a=NR} /J8 evidence: .* engine step\(s\)/ {b=NR} /^DIE: J8:/ {c=NR} END {print (a>0 && b>0 && c>0 && a<b && b<c) ? "timeline-first" : "WRONG a=" a " b=" b " c=" c}')" 0
verdict "jobs_j8: ... and the database's own truth about module 1's work items of THAT job, read by the stage after the program ended" 0 "module 1's work items of its job 11111111-2222-4333-8444-555555555555 by status" "$out" "$rc"
verdict "jobs_j8: ... the rows it read are printed (status, n, locked, ...)" 0 "in_flight|6157|6157|STUB-PSQL-ROW" "$out" "$rc"
verdict "jobs_j8: ... with the job's cancelled_at against now() and the sessions of the database" 0 "the sessions of the database (state | wait event | n | oldest open transaction | idle for | a query) and the locks not granted" "$out" "$rc"
verdict "jobs_j8: ... four reads and no more (the items, the job, the sessions, the locks)" 0 "SQL: 4 statement(s)" "$out" "$rc"
verdict "jobs_j8: the stage's reads of the database are SELECTs, over module 1's tables and the server's views, and name the job's module id" 0 "selects-only" "$(f="$T/j8/j8-sql.log"; [ -s "$f" ] && [ "$(grep -ciE '^select ' "$f")" = 4 ] && ! grep -qiE 'insert|update|delete|truncate|alter|drop|create' "$f" && grep -q "verify.work_items where job_id = '11111111-2222-4333-8444-555555555555'::uuid" "$f" && grep -q 'pg_stat_activity' "$f" && grep -q 'pg_locks' "$f" && echo selects-only || echo WRONG)" 0
out="$(j8run)"; rc=$?
verdict "jobs_j8: a GREEN run reads nothing from the database itself (the control of the case above: the reads are for a failure)" 0 "SQL: 0 statement(s)" "$out" "$rc"
out="$(j8run rc1nojob)"; rc=$?
verdict "jobs_j8: a failure before the job existed says there is no engine line to read" 0 "the scenario program printed no job id (the job was never created)" "$out" "$rc"
verdict "jobs_j8: ... (no statement was sent)" 0 "SQL: 0 statement(s)" "$out" "$rc"
verdict "jobs_j8: a failure before the job existed still prints module 1's lines, and says there is no engine line to read" 0 "J8 timeline: the scenario program printed no job id: there is no engine line to read" "$out" "$rc"
out="$(j8run rc1noref)"; rc=$?
verdict "jobs_j8: a job that was created and never reached running has the engine's lines but no work item to read" 0 "the scenario program printed no module 1 job id (the job never reached running): there is no work item to read" "$out" "$rc"
verdict "jobs_j8: ... and the stage sent no statement for it" 0 "SQL: 0 statement(s)" "$out" "$rc"

# ── jobs_j9_summary (J9, Phase 8 B1): every assertion of every round once, and nothing else ──
j9names() { ( . "$HERE/stage.sh" >/dev/null 2>&1; jobs_j9_expected ); }
nj9="$(j9names | wc -l | tr -d ' ')"
[ "$nj9" -ge 25 ] || { echo "selftest: RED — stage.sh expects only $nj9 J9 assertions: three rounds of seven and eight more"; exit 1; }
sum9() { # [mode: all (default) | none | missing:<round>:<name> | twice:<round>:<name> | extra]
  ( set -u; W="$T/su9"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"
    local r p mode="${1:-all}"
    case "$mode" in
      none) ;;
      *) : > "$W/jobs-j9.log"
         while read -r r p; do
           case "$mode" in missing:*) [ "$r:$p" != "${mode#missing:}" ] || continue;; esac
           echo "J9 OK $r $p" >> "$W/jobs-j9.log"
           case "$mode" in twice:*) [ "$r:$p" != "${mode#twice:}" ] || echo "J9 OK $r $p" >> "$W/jobs-j9.log";; esac
         done < <(jobs_j9_expected)
         [ "$mode" != extra ] || echo "J9 OK panic an_assertion_nobody_listed" >> "$W/jobs-j9.log";;
    esac
    jobs_j9_summary ) 2>&1
}
out="$(sum9)"; rc=$?
verdict "jobs_j9_summary: every J9 assertion of every round once" 0 "J9: $nj9 of $nj9 assertions held" "$out" "$rc"
out="$(sum9 none)"; rc=$?
verdict "jobs_j9_summary: J9 never ran (no J9 log)" 1 "no J9 line was kept" "$out" "$rc"
j9pair() { j9names | sed -n "${1}p" | tr ' ' ':'; }
for i in $(seq 1 "$nj9"); do
  pr="$(j9pair "$i")"
  out="$(sum9 "missing:$pr")"; rc=$?
  verdict "jobs_j9_summary: 'J9 OK ${pr%%:*} ${pr#*:}' is missing" 1 "J9 printed 'J9 OK ${pr%%:*} ${pr#*:}' 0 time(s)" "$out" "$rc"
done
pr="$(j9pair 1)"
out="$(sum9 "twice:$pr")"; rc=$?
verdict "jobs_j9_summary: a J9 line printed twice" 1 "J9 printed 'J9 OK ${pr%%:*} ${pr#*:}' 2 time(s)" "$out" "$rc"
out="$(sum9 extra)"; rc=$?
verdict "jobs_j9_summary: a J9 line the stage does not know" 1 "J9 printed $((nj9 + 1)) 'J9 OK' line(s), want exactly $nj9" "$out" "$rc"

# ── jobs_j9 and its rounds (J9), against stand-ins for the scenario program, the instance and module 1 ──
cat > "$T/j9-env.sh" <<'EOF'
# stand-ins for what jobs_j9 calls: the scenario program (jobs_scn: it prints the facts the stage reads and records every call), the instance, module 1's switch, the creation and the end of a job. A scenario command
# whose arguments contain J9_FAIL_AT fails (exit 1) with the reason "stand-in failure"; the control's hold (--seconds 6) fails for ITS reason, as the real instrument does on a module that is working.
JOBS_API_A="http://jobs-a:8080"
: > "$WORK/j9-trace.log"; : > "$WORK/j9-scn.log"
jobs_up() { echo "up $1 [${2:-}]" >> "$WORK/j9-trace.log"; }
jobs_m1j_vendor() { echo "m1j $1" >> "$WORK/j9-trace.log"; }
jobs_cid() { echo "cid-$1"; }
jobs_wait_terminal() { echo "terminal $1" >> "$WORK/j9-trace.log"; }
jobs_j7_verify() { echo "verify $1 | $2 | ${3:-normal}" >> "$WORK/j9-trace.log"; }
sleep() { echo "sleep $*" >> "$WORK/j9-trace.log"; }
docker() { echo "docker $*" >> "$WORK/j9-trace.log"; }
DC() { echo "DC $*" >> "$WORK/j9-trace.log"; return 0; }
N=0
jobs_job_id() { N=$((N + 1)); printf '00000000-0000-4000-8000-0000000000%02d' "$N"; }
jobs_create() { JOB="$(jobs_job_id)"; PENDING=40; JOBS_OUT="{\"fact\":\"created\",\"job\":\"$JOB\",\"pending\":40}"; JOBS_RC=0; echo "create $JOB" >> "$WORK/j9-trace.log"; }
jobs_scn() {
  echo "$*" >> "$WORK/j9-scn.log"
  JOBS_RC=0; JOBS_ERR=""; JOBS_OUT=""
  case "$*" in *"${J9_FAIL_AT:-@@never@@}"*) JOBS_RC=1; JOBS_ERR="stand-in failure"; return 1;; esac
  local rows bad dup job
  case "$1" in
    admin-new) JOBS_OUT='{"fact":"admin","admin":"aaaaaaaa-0000-4000-8000-000000000001","session":"bbbbbbbb-0000-4000-8000-000000000002","name":"x"}';;
    setup)
      rows="$(printf '%s' "$*" | sed -n 's/.*--rows \([0-9]*\).*/\1/p')"; bad="$(printf '%s' "$*" | sed -n 's/.*--bad \([0-9]*\).*/\1/p')"; dup="$(printf '%s' "$*" | sed -n 's/.*--dup \([0-9]*\).*/\1/p')"
      job="$(jobs_job_id)"
      JOBS_OUT="{\"fact\":\"created\",\"job\":\"$job\",\"pending\":$((rows - bad - dup))}"
      case "$*" in *--scheduled-in*) JOBS_OUT="$JOBS_OUT"$'\n''{"fact":"confirm","outcome":"ok","status":"scheduled"}';; *) JOBS_OUT="$JOBS_OUT"$'\n''{"fact":"confirm","outcome":"ok","status":"confirmed"}';; esac;;
    switch-wait) JOBS_OUT="{\"fact\":\"switch_waited\",\"module\":\"m1\",\"seconds\":${J9_SECS:-3.2},\"desired\":\"accept_and_defer\",\"observed\":\"accept_and_defer\"}";;
    confirm) case "$*" in *refused:platform_halted*) JOBS_OUT="{\"fact\":\"confirm\",\"outcome\":\"refused\",\"status\":${J9_REFUSED_STATUS:-503},\"code\":\"platform_halted\"}";; *) JOBS_OUT='{"fact":"confirm","outcome":"ok","status":"confirmed"}';; esac;;
    module-dial) JOBS_OUT='{"fact":"module_dial","module":"m1","dial":"frontdoor_mode","value":"accept_and_defer","seconds":1.5}';;
    halt-quiet) JOBS_OUT='{"fact":"halt_quiet","module":"m1","seconds":9.1,"still_for_s":8,"fields":"status=running m1_settled=100"}';;
    halt-grow) JOBS_OUT='{"fact":"halt_grew","field":"m1_settled","from":100,"to":130,"seconds":1.2}';;
    halt-hold)
      case "$*" in
        *"--seconds 6 "*|*"--seconds 6") JOBS_RC=1; JOBS_ERR="FAIL halt_holds: 1.0 s into the window the counters are no longer what they were at its start"; return 1;;
      esac
      JOBS_OUT='{"fact":"hold","module":"m1","seconds":30.1,"polls":16,"unchanged":true,"fields":"status=running m1_settled=100"}';;
  esac
  return 0
}
EOF
j9run() { # [env assignments are the caller's] -> the output of jobs_j9 and its summary over the stand-ins, then the traces
  ( set -u; W="$T/j9"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"; . "$T/j9-env.sh"
    ( jobs_j9; echo "RC-OF-J9: $?"; jobs_j9_summary ) 2>&1
    echo "TRACE: $(tr '\n' '|' < "$W/j9-trace.log")"
    echo "SWITCHES: $(sed -n 's/^switch .*--name \([a-z_0-9]*\) --action \([a-z]*\).*/\1 \2/p' "$W/j9-scn.log" | tr '\n' '|')"
    echo "J9LOG: $(grep -c '^J9 OK ' "$W/jobs-j9.log") lines" ) 2>&1
}
out="$(j9run)"; rc=$?
verdict "jobs_j9: with everything answering it ends green" 0 "RC-OF-J9: 0" "$out" "$rc"
verdict "jobs_j9: ... printing every assertion of every round once (and the summary agrees)" 0 "J9: $nj9 of $nj9 assertions held" "$out" "$rc"
verdict "jobs_j9: ... the log holds one line per assertion" 0 "J9LOG: $nj9 lines" "$out" "$rc"
verdict "jobs_j9: ... one instance serves (jobs-b is stopped), module 1 is put as J1-J4 ran it, and the administrator is made before the first switch" 0 "DC stop -t 10 jobs-b|up jobs-a []|m1j off|" "$out" "$rc"
verdict "jobs_j9: ... the switches are thrown in the order of the three rounds: the panic (and its repeat), the control's kill switch of module 2, module 1's own kill switch, the panic with the restarts" 0 "SWITCHES: panic engage|panic engage|panic release|panic release|kill_m2 engage|kill_m2 release|kill_m1 engage|kill_m1 release|panic engage|panic release|" "$out" "$rc"
scn="$T/j9/j9-scn.log"
verdict "jobs_j9: ... every switch is thrown through the scenario program's admin command with the administrator and session its admin-new made" 0 "all-as-the-admin" "$([ "$(grep -c '^switch ' "$scn")" = 10 ] && [ "$(grep '^switch ' "$scn" | grep -c -- '--api http://jobs-a:8080 --admin aaaaaaaa-0000-4000-8000-000000000001 --session bbbbbbbb-0000-4000-8000-000000000002 ')" = 10 ] && echo all-as-the-admin || echo WRONG)" 0
verdict "jobs_j9: ... the first engage of a round waits for the job's own results (the switch lands in the middle of the job): three of them, and the repeats do not" 0 "three-when" "$([ "$(grep '^switch ' "$scn" | grep -c -- '--action engage .*--when-job')" = 3 ] && [ "$(grep '^switch ' "$scn" | grep -- '--expect-status 409' | grep -c -- '--when-job')" = 0 ] && echo three-when || echo WRONG)" 0
verdict "jobs_j9: ... the repeat of a switch (an engage of an engaged one, a release of a released one) is expected to be a 409 conflict, twice" 0 "two-conflicts" "$([ "$(grep -c -- '--expect-status 409 --expect-code conflict' "$scn")" = 2 ] && echo two-conflicts || echo WRONG)" 0
verdict "jobs_j9: ... each round waits for module 1 to be halted AND converged after the engage, and put back after the release (three of each)" 0 "waits" "$([ "$(grep -c -- 'switch-wait .*--module m1 --halted true ' "$scn")" -ge 4 ] && [ "$(grep -c -- 'switch-wait .*--module m1 --halted false ' "$scn")" = 3 ] && echo waits || echo WRONG)" 0
verdict "jobs_j9: ... module 1's OWN dial is read at the module (halting after the engage, serving after the release)" 0 "own-dial" "$([ "$(grep -c -- 'module-dial --module m1 --expect accept_and_defer' "$scn")" -ge 4 ] && [ "$(grep -c -- 'module-dial --module m1 --expect serving' "$scn")" = 3 ] && echo own-dial || echo WRONG)" 0
verdict "jobs_j9: ... the window is held three times for 30 s (the default), the instrument's control once for 6 s on a module that is working" 0 "windows" "$([ "$(grep -c -- 'halt-hold .*--seconds 30 ' "$scn")" = 3 ] && [ "$(grep -c -- 'halt-hold .*--seconds 6 ' "$scn")" = 1 ] && echo windows || echo WRONG)" 0
verdict "jobs_j9: ... the control's hold runs while ONLY the other module's kill switch is engaged (kill_m2 is engaged before it and released after it)" 0 "control-bracketed" "$(a="$(grep -n 'name kill_m2 --action engage' "$scn" | cut -d: -f1)"; b="$(grep -n -- '--seconds 6 ' "$scn" | cut -d: -f1)"; c="$(grep -n 'name kill_m2 --action release' "$scn" | cut -d: -f1)"; [ -n "$a" ] && [ -n "$b" ] && [ -n "$c" ] && [ "$a" -lt "$b" ] && [ "$b" -lt "$c" ] && echo control-bracketed || echo "$a $b $c")" 0
verdict "jobs_j9: ... the confirm of the draft is tried while the panic is on and expected to be REFUSED platform_halted, then made after the release" 0 "refuse-then-accept" "$(r="$(grep -n -- 'confirm .*--expect refused:platform_halted' "$scn" | cut -d: -f1)"; a="$(grep -n '^confirm --api http://jobs-a:8080 --job [0-9a-f-]*$' "$scn" | cut -d: -f1)"; rel="$(grep -n 'name panic --action release' "$scn" | head -1 | cut -d: -f1)"; [ -n "$r" ] && [ -n "$a" ] && [ "$r" -lt "$rel" ] && [ "$rel" -lt "$a" ] && echo refuse-then-accept || echo "refused $r release $rel accepted $a")" 0
verdict "jobs_j9: ... the restart round stops and starts module 1, SIGKILLs the instance and re-creates it, in that order" 0 "DC stop -t 30 m1j|DC up -d --no-deps --wait --wait-timeout 240 m1j|docker kill -s KILL cid-jobs-a|up jobs-a []|" "$out" "$rc"
verdict "jobs_j9: ... a dial is changed BY HAND once (set to serving) and the platform is given 40 s to put it back" 0 "one-hand-edit" "$([ "$(grep -c -- 'module-dial --module m1 --set serving' "$scn")" = 1 ] && grep -q -- 'module-dial --module m1 --expect accept_and_defer --wait 40' "$scn" && echo one-hand-edit || echo WRONG)" 0
verdict "jobs_j9: ... the scheduled job is created before the main job, 70 s ahead, and checked (still scheduled, nothing at module 1) only after it was due" 0 "scheduled-held" "$(s="$(grep -n -- 'setup .*--scheduled-in 70' "$scn" | cut -d: -f1)"; m="$(grep -n -- 'setup .*--rows 5000 ' "$scn" | tail -1 | cut -d: -f1)"; c="$(grep -n -- 'state --job .* --expect status=scheduled,started=0,stamped=0,module_jobs=0,events_running=0' "$scn" | cut -d: -f1)"; [ -n "$s" ] && [ -n "$m" ] && [ -n "$c" ] && [ "$s" -lt "$m" ] && [ "$m" -lt "$c" ] && echo scheduled-held || echo "scheduled $s main $m check $c")" 0
verdict "jobs_j9: ... every job the stage ran is waited for and verified (the three jobs, the draft and the scheduled one: five verifies of the same invariants)" 0 "five-verifies" "$([ "$(grep -c '^verify J9 ' "$T/j9/j9-trace.log")" = 5 ] && [ "$(grep -c '^terminal ' "$T/j9/j9-trace.log")" = 5 ] && echo five-verifies || echo WRONG)" 0
verdict "jobs_j9: ... the job scheduled 70 s ahead is verified on the SCHEDULED path (previewed>scheduled>running) and every other job of the stage on the normal one: one of the first, four of the second" 0 "paths" "$(t="$T/j9/j9-trace.log"; [ "$(grep -c '^verify J9 .* | scheduled$' "$t")" = 1 ] && grep '^verify J9 .*due while halted' "$t" | grep -q '| scheduled$' && [ "$(grep -c '^verify J9 .* | normal$' "$t")" = 4 ] && echo paths || { grep '^verify ' "$t" | tr '\n' ';'; })" 0
# jobs_j7_verify itself (the real function, over a stand-in for the scenario program): it tells verify the path of the job: normal when none is given, scheduled when asked
vp() { ( set -u; W="$T/vp"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"
    : > "$W/vp-scn.log"
    jobs_scn() { echo "$*" >> "$W/vp-scn.log"; JOBS_RC=0; JOBS_ERR=""; JOBS_OUT="$(printf 'OK %s\n' "${JOBS_VERIFY_OKS[@]}")"; return 0; }
    jobs_need() { return 0; }
    jobs_j7_verify "label" 00000000-0000-4000-8000-000000000001 "$@" 2>&1
    echo "SCN: $(cat "$W/vp-scn.log")" ) 2>&1; }
out="$(vp)"; rc=$?
verdict "jobs_j7_verify: with no path it tells verify the job is on the normal one" 0 "SCN: verify --job 00000000-0000-4000-8000-000000000001 --path normal" "$out" "$rc"
out="$(vp scheduled)"; rc=$?
verdict "jobs_j7_verify: told 'scheduled' it tells verify the job is on the scheduled path (and never the normal one)" 0 "SCN: verify --job 00000000-0000-4000-8000-000000000001 --path scheduled" "$out" "$rc" "--path normal"
verdict "jobs_j7_verify: ... and says so in its own line" 0 "invariants (path scheduled)" "$out" "$rc"
verdict "jobs_verify (J1 to J4's): still calls verify with no path of its own (the default is the normal path: the confirmed jobs of J1 to J4 are judged as before)" 0 "unchanged" "$(b="$(. "$HERE/stage.sh" >/dev/null 2>&1; declare -f jobs_verify)"; printf '%s\n' "$b" | grep -q 'jobs_scn verify --job "\$job";' && ! printf '%s\n' "$b" | grep -q -- '--path' && echo unchanged || echo changed)" 0
for at in "switch-wait" "module-dial --module m1 --expect accept_and_defer" "halt-quiet" "halt-state" "halt-hold" "halt-grow" "refused:platform_halted"; do
  out="$(J9_FAIL_AT="$at" j9run)"; rc=$?
  verdict "jobs_j9: a scenario command that fails ($at) stops the stage with its reason, and the stage does not go on to release" 0 "the scenario program exited 1: stand-in failure" "$out" "$rc" "RC-OF-J9: 0"
done
out="$(J9_FAIL_AT="--seconds 30" j9run)"; rc=$?
verdict "jobs_j9: a window in which module 1 moved is red, naming it, and no release follows" 0 "J9 panic: module 1 or the platform moved while the switch was engaged" "$out" "$rc" "J9 OK panic release_puts_module_1_back"
verdict "jobs_j9: ... (no release of any switch was made after the failed window)" 0 "SWITCHES: panic engage|panic engage|" "$out" "$rc" "panic release"
out="$(J9_SECS=45 j9run)"; rc=$?
verdict "jobs_j9: a module that needs more than 30 s to converge on the halt is red" 0 "took 45 s to converge on the halt" "$out" "$rc" "RC-OF-J9: 0"
out="$(J9_REFUSED_STATUS=409 j9run)"; rc=$?
verdict "jobs_j9: a confirm refused with another status than 503 is red" 0 "the refused confirm was answered 409, want 503" "$out" "$rc" "RC-OF-J9: 0"
out="$(J9_FAIL_AT="--seconds 6" j9run)"; rc=$?
verdict "jobs_j9: the control's hold that does NOT fail (the instrument cannot go red on a module that is working) is red" 0 "stand-in failure" "$out" "$rc" "RC-OF-J9: 0"
jo() { ( . "$HERE/stage.sh" >/dev/null 2>&1; declare -f "$1" ); }
verdict "jobs_j9_expected: every round-and-name pair is listed once" 0 "unique-pairs" "$([ -z "$(j9names | sort | uniq -d)" ] && echo unique-pairs || echo duplicated)" 0
verdict "jobs_j9_expected: the rounds are the panic, the kill switch and the restart, with seven assertions in common and eight of their own (29)" 0 "29-in-3" "$([ "$nj9" = 29 ] && [ "$(j9names | cut -d' ' -f1 | sort -u | tr '\n' ' ')" = 'kill panic restart ' ] && echo 29-in-3 || echo "$nj9")" 0
j9src="$(jo jobs_j9_round)"
miss=""; for p in $( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J9_COMMON[@]}" ); do printf '%s\n' "$j9src" | grep -qE "jobs_j9_ok \"?[\$]?round\"? $p( |;|$)" || miss="$miss $p"; done
for e in $( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J9_EXTRA[@]}" ); do printf '%s\n' "$j9src" | grep -qE "jobs_j9_ok [^ ]+ ${e#*:}( |;|$)" || miss="$miss ${e#*:}"; done
verdict "consistency: every assertion of J9's lists is printed by a call of jobs_j9_ok in jobs_j9_round (a name added to the list and never printed is red)" 0 "all-printed" "$([ -z "$miss" ] && echo all-printed || echo "never printed:$miss")" 0
calls="$(printf '%s\n' "$j9src" | grep -oE 'jobs_j9_ok [^ ]+ [a-z0-9_]+' | awk '{print $3}' | sort -u)"; listed="$(j9names | awk '{print $2}' | sort -u)"
verdict "consistency: jobs_j9_round prints no assertion the lists do not name" 0 "same-names" "$([ -n "$calls" ] && [ "$calls" = "$listed" ] && echo same-names || printf 'printed: %s\nlisted: %s' "$(printf '%s' "$calls" | tr '\n' ' ')" "$(printf '%s' "$listed" | tr '\n' ' ')")" 0
verdict "consistency: J9 throws the switches only through the scenario program's admin route (jobs_sw) and writes no SQL of its own" 0 "api-only" "$(printf '%s\n' "$j9src" "$(jo jobs_j9)" "$(jo jobs_sw)" | grep -qiE 'psql|INSERT INTO|UPDATE platform|platform\.switch' && echo "SQL" || { printf '%s\n' "$(jo jobs_sw)" | grep -q 'jobs_scn switch ' && echo api-only; })" 0
verdict "consistency: every round releases the switch it engages, and the control releases its own" 0 "paired" "$(e="$(printf '%s\n' "$j9src" | grep -c 'jobs_sw "\$sw" engage \${when')"; r="$(printf '%s\n' "$j9src" | grep -c 'jobs_sw "\$sw" release;*$')"; ce="$(printf '%s\n' "$j9src" | grep -c 'jobs_sw "\$ctl" engage')"; cr="$(printf '%s\n' "$j9src" | grep -c 'jobs_sw "\$ctl" release;*$')"; [ "$e" = 1 ] && [ "$r" = 1 ] && [ "$ce" = 1 ] && [ "$cr" = 1 ] && echo paired || echo "engage $e release $r control $ce/$cr")" 0
verdict "consistency: J9's window is at least 20 s by default and is the number the hold is given" 0 "window" "$(w="$( . "$HERE/stage.sh" >/dev/null 2>&1; echo "$JOBS_J9_WINDOW" )"; [ "$w" -ge 20 ] && printf '%s\n' "$j9src" | grep -q -- 'halt-hold --job "\$job" --seconds "\$JOBS_J9_WINDOW"' && echo window || echo "$w")" 0
verdict "consistency: J9's list is a few thousand lines (module 1 must still hold pending rows when the halt has taken)" 0 "thousands" "$(n="$( . "$HERE/stage.sh" >/dev/null 2>&1; echo "$JOBS_J9_ROWS" )"; [ "$n" -ge 2000 ] && [ "$n" -le 100000 ] && echo thousands || echo "$n")" 0
SWG="$HERE/../jobscenario/switches.go"; CHK="$HERE/../jobscenario/db.go"
names9="$( { printf '%s\n' "$j9src"; } | grep -E 'jobs_scn (halt-state|halt-quiet|halt-hold|state) ' | grep -oE -- '--expect "[^"]*"' | sed 's/^--expect "//; s/"$//' | tr ',' '\n' | sed 's/[<>=!@].*//' | sort -u )"
bad9=""; for n in $names9; do grep -q "\"$n\"" "$SWG" "$CHK" || bad9="$bad9 $n"; done
verdict "consistency: every field a J9 condition names is a field the scenario program prints (state's or halt-state's), and J9 names at least ten" 0 "fields-exist" "$([ -z "$bad9" ] && [ "$(printf '%s\n' "$names9" | grep -c .)" -ge 10 ] && echo fields-exist || echo "no such field:$bad9 ($(printf '%s' "$names9" | tr '\n' ' '))")" 0
verdict "consistency: the scenario program's instruments fail for the reasons the stage names (a window that moved, a state that stands still for nothing, a switch that does not converge, a dial that is not what is wanted, an answer that is not the documented one)" 0 "reasons" "$(for w in 'FAIL halt_holds' 'FAIL halt_quiet' 'FAIL halt_state' 'FAIL halt_expect' 'FAIL switch_converges' 'FAIL module_dial' 'FAIL switches_contract' 'FAIL switch_answer' 'FAIL halt_grows'; do grep -q "$w" "$SWG" || { echo "missing $w"; exit 0; }; done; echo reasons)" 0
J9COMPOSE="$HARNESS/docker-compose.jobs.yml"
verdict "consistency: both instances hold module 1's operator key and the 2-second reconcile, module 1 holds only its hash, and the scenario program holds the key (J9)" 0 "operator-wired" "$([ "$(grep -c 'PLATFORM_M1_OPERATOR_KEY: ${H_JOBS_M1_OPERATOR_KEY:?}' "$J9COMPOSE")" = 2 ] && [ "$(grep -c 'PLATFORM_SWITCH_RECONCILE_SECONDS: "2"' "$J9COMPOSE")" = 2 ] && [ "$(grep -c 'TM_OPERATOR_KEY_HASHES: ${H_JOBS_M1_OPERATOR_HASH:?}' "$J9COMPOSE")" = 1 ] && [ "$(grep -c '^      JOBS_M1_OPERATOR_KEY: ${H_JOBS_M1_OPERATOR_KEY:?}' "$J9COMPOSE")" = 1 ] && echo operator-wired || echo WRONG)" 0
verdict "consistency: the key and its hash are two variables, both written by jobs_mint and nothing else writes them" 0 "mint-writes" "$([ "$(grep -c 'echo "H_JOBS_M1_OPERATOR_KEY=' "$HERE/stage.sh")" = 1 ] && [ "$(grep -c 'echo "H_JOBS_M1_OPERATOR_HASH=' "$HERE/stage.sh")" = 1 ] && ! grep -q 'H_JOBS_M1_OPERATOR' "$HARNESS/run.sh" && echo mint-writes || echo WRONG)" 0
verdict "consistency: J9 runs after J8 and its log is emptied at the start of the run" 0 "after-j8" "$(sed -n '/^jobs_run() {/,/^}/p' "$HERE/stage.sh" | grep -q ': > "\$WORK/jobs-j9.log"' && echo after-j8 || echo WRONG)" 0

# ── jobs_not_checked ──
out="$( WORK="$T"; . "$T/env.sh"; . "$HERE/stage.sh"; jobs_not_checked )"; rc=$?
verdict "jobs_not_checked: says it is module 1 only" 0 "module 1 ONLY" "$out" "$rc"
verdict "jobs_not_checked: names the kills it does not make" 0 "a kill at any other instant" "$out" "$rc"
verdict "jobs_not_checked: names the verdicts the fixture DNS cannot give" 0 "a valid, a catch-all, a greylisted" "$out" "$rc"
verdict "jobs_not_checked: ends with one grep-able line that starts with NOT CHECKED:" 0 "line-ok" "$(printf '%s\n' "$out" | grep -q '^NOT CHECKED: modules 2 and 3' && echo line-ok || echo LINE-MISSING)" 0

# ── the wiring of the scope run: its text is read (it needs Docker to run) ──
wire="$( WORK="$T"; . "$T/env.sh"; . "$HERE/stage.sh"; declare -f jobs_run jobs_scope_run jobs_j2 jobs_kill_point )"
verdict "jobs_run: runs the infrastructure, the stages J1-J4, J6, J7, J8 and J9, the summary (and J7's, J8's and J9's), the leak scan and the exposure check, in that order" 0 "line-ok" "$(printf '%s\n' "$wire" | grep -E '^    (jobs_infra|jobs_j1|jobs_j2|jobs_j3|jobs_j4|jobs_j6|jobs_j7|jobs_j8|jobs_j9|jobs_summary|jobs_j7_summary|jobs_j8_summary|jobs_j9_summary|jobs_secret_leak|jobs_exposure);?$' | tr -d ' ;' | tr '\n' ' ' | grep -qx 'jobs_infra jobs_j1 jobs_j2 jobs_j3 jobs_j4 jobs_j6 jobs_j7 jobs_j8 jobs_j9 jobs_summary jobs_j7_summary jobs_j8_summary jobs_j9_summary jobs_secret_leak jobs_exposure ' && echo line-ok || echo WRONG-ORDER)" 0
verdict "jobs_scope_run: calls jobs_run and ends the run" 0 "exit 0" "$wire" 0
verdict "jobs_kill_point: the kill is proven, the mid-state is asserted and the confirm is replayed" 0 "jobs_prove_killed jobs-a" "$wire" 0
verdict "jobs_kill_point: ... the state of the database is asserted at the kill" 0 'jobs_scn state --job "$JOB" --expect "$mid"' "$wire" 0
verdict "jobs_kill_point: ... the confirm is sent again" 0 "confirm-retry" "$wire" 0
verdict "jobs_kill_point: ... and the job is verified at the end" 0 'jobs_verify "J2 $point"' "$wire" 0

# ── consistency of the files of the scope ──
GOV="$HERE/../jobscenario/verify.go"; COMPOSE="$HARNESS/docker-compose.jobs.yml"; RUNSH="$HARNESS/run.sh"; REG="$ROOT/internal/faultpoint/names.txt"
goloc="$(sed -n '/^var verifyOKs = \[\]string{/,/^}/p' "$GOV" | sed -n 's/^[[:space:]]*"\([a-z0-9_]*\)",$/\1/p')"
verdict "consistency: the stage's invariants are the scenario program's, in the same order (a name added to one and not the other is red)" 0 "same" "$([ -n "$goloc" ] && [ "$goloc" = "$(oks)" ] && echo same || printf 'go: %s\nstage: %s' "$(printf '%s' "$goloc" | tr '\n' ' ')" "$(oks | tr '\n' ' ')")" 0
bad_names=""
for name in $goloc; do [ "$(grep -c "v.check(\"$name\"" "$GOV")" = 1 ] || bad_names="$bad_names $name"; done
verdict "consistency: every invariant is checked, exactly once, by a v.check call of verify.go" 0 "once-each" "$([ -z "$bad_names" ] && echo once-each || echo "not exactly once:$bad_names")" 0
verdict "consistency: no invariant name appears twice in the stage's list" 0 "unique" "$([ -z "$(oks | sort | uniq -d)" ] && echo unique || echo duplicated)" 0
points="$( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_POINTS[@]}" | sort )"
registry="$(sed -n 's/^\([a-z0-9_]*\.[a-z0-9_]*\)[[:space:]]*#.*/\1/p' "$REG" | sort)"
sjpoints="$( . "$HERE/send-stage.sh" >/dev/null 2>&1; printf '%s\n' "${SJ_POINTS[@]}" | sort )"
both="$(printf '%s\n%s\n' "$points" "$sjpoints" | sort -u)"
verdict "consistency: every name of internal/faultpoint/names.txt is killed by this scope (module 1) or by the senders' scope (send-stage.sh), and nothing else is (a point added to the registry and killed nowhere is red)" 0 "same" "$([ -n "$registry" ] && [ -n "$sjpoints" ] && [ "$both" = "$registry" ] && echo same || printf 'stages: %s\nregistry: %s' "$(printf '%s' "$both" | tr '\n' ' ')" "$(printf '%s' "$registry" | tr '\n' ' ')")" 0
verdict "consistency: every kill point of this scope is a name of the registry" 0 "listed" "$(miss=""; for p in $points; do printf '%s\n' "$registry" | grep -qx "$p" || miss="$miss $p"; done; [ -n "$points" ] && [ -z "$miss" ] && echo listed || echo "not in the registry:$miss")" 0
verdict "consistency: every point has a kill stage (jobs_j2 names each, with the state it must leave)" 0 "all-killed" "$(miss=""; for p in $points; do grep -q "^  jobs_kill_point $p " "$HERE/stage.sh" || miss="$miss $p"; done; [ -z "$miss" ] && echo all-killed || echo "no kill stage for:$miss")" 0
verdict "consistency: the compose file publishes no port" 0 "none" "$(grep -qE '^[[:space:]]*ports:' "$COMPOSE" && echo "a ports: key" || echo none)" 0
verdict "consistency: the compose file names jobs-a, jobs-b, m1j, jobsdns and jobscenario, each in the profile jobs" 0 "all-profiled" "$(c=0; for s in jobs-a jobs-b m1j jobsdns jobscenario; do awk -v s="  $s:" '$0==s {p=1; next} p && /^  [a-z0-9]/ {p=0} p && /profiles: \[jobs\]/ {f=1} END {exit f?0:1}' "$COMPOSE" && c=$((c+1)); done; [ "$c" = 5 ] && echo all-profiled || echo "$c of 5")" 0
verdict "consistency: the two instances arm the fault point from their own variable and nothing else sets it" 0 "armed" "$(grep -c 'PLATFORM_FAULTPOINT: ${H_JOBS_A_FAULT:-}' "$COMPOSE" | grep -qx 1 && grep -c 'PLATFORM_FAULTPOINT: ${H_JOBS_B_FAULT:-}' "$COMPOSE" | grep -qx 1 && [ "$(grep -c 'PLATFORM_FAULTPOINT' "$COMPOSE" | tr -d ' ')" = 2 ] && echo armed || echo WRONG)" 0
verdict "consistency: the instances are built with the fault-point tag (the one build that has one)" 0 "tagged" "$([ "$(grep -c 'args: { GO_TAGS: faultpoints }' "$COMPOSE")" = 2 ] && echo tagged || echo WRONG)" 0
verdict "consistency: the engine is ON in both instances and OFF in the legacy ones (docker-compose.yml)" 0 "engine-split" "$([ "$(grep -c 'PLATFORM_JOB_ENGINE_ENABLED: "true"' "$COMPOSE")" = 2 ] && [ "$(grep -c 'PLATFORM_JOB_ENGINE_ENABLED: "false"' "$HARNESS/docker-compose.yml")" = 2 ] && echo engine-split || echo WRONG)" 0
verdict "consistency: the staleness limit of module 1 is at its minimum (one minute) and the tick and settle interval are short, in both instances" 0 "dials" "$([ "$(grep -c 'PLATFORM_JOB_STALE_AFTER_MIN_M1: "1"' "$COMPOSE")" = 2 ] && [ "$(grep -c 'PLATFORM_JOB_TICK_MS: "200"' "$COMPOSE")" = 2 ] && [ "$(grep -c 'PLATFORM_JOB_SETTLE_INTERVAL_SEC: "1"' "$COMPOSE")" = 2 ] && echo dials || echo WRONG)" 0
verdict "consistency: the instances are named jobs-a and jobs-b (the application_name of the leader's session)" 0 "named" "$(grep -q 'PLATFORM_INSTANCE_ID: jobs-a' "$COMPOSE" && grep -q 'PLATFORM_INSTANCE_ID: jobs-b' "$COMPOSE" && echo named || echo WRONG)" 0
verdict "consistency: a killed instance stays dead until the stage starts it (restart: \"no\")" 0 "no-restart" "$([ "$(grep -c 'restart: "no"' "$COMPOSE")" -ge 3 ] && echo no-restart || echo WRONG)" 0
verdict "consistency: the scope's image of the scenario program is pinned name:tag@sha256:<64 hex>" 0 "pin-ok" "$(grep -qE '^    image: alpine:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}$' "$COMPOSE" && echo pin-ok || echo PIN-FAIL)" 0
missing=""
for v in $(grep -o '\${H_[A-Z0-9_]*' "$COMPOSE" | sed 's/^\${//' | sort -u); do
  case "$v" in H_JOBS_A_FAULT|H_JOBS_B_FAULT|H_M1J_FALLBACK_MODE|H_M1J_DPA_CONFIRMED|H_M1J_DAILY_SPEND_CAP|H_M1J_VENDOR_KEY|H_M1J_VENDOR_BASE) continue;; esac       # set for one command by jobs_up (the faults) and jobs_m1j_vendor (module 1's switches), defaulted everywhere else
  grep -q "^$v=" "$RUNSH" || grep -q "echo \"$v=" "$HERE/stage.sh" || missing="$missing $v"
done
verdict "consistency: every H_ variable the compose file needs is written by run.sh or by jobs_mint" 0 "written" "$([ -z "$missing" ] && echo written || echo "nobody writes:$missing")" 0
verdict "consistency: jobs_up sets exactly the two fault variables" 0 "set" "$(grep -q 'jobs-a) var=H_JOBS_A_FAULT' "$HERE/stage.sh" && grep -q 'jobs-b) var=H_JOBS_B_FAULT' "$HERE/stage.sh" && echo set || echo WRONG)" 0
missing=""; nvars=0
for v in $(grep -ohE '(env|envOr)\("JOBS_[A-Z0-9_]+"' "$HERE"/../jobscenario/*.go | sed 's/.*"\(JOBS_[A-Z0-9_]*\)"/\1/' | sort -u); do
  nvars=$((nvars+1)); grep -q "^      $v:" "$COMPOSE" || missing="$missing $v"
done
verdict "consistency: the scenario program's container is given every JOBS_ variable the program reads (and it reads at least five)" 0 "given" "$([ -z "$missing" ] && [ "$nvars" -ge 5 ] && echo given || echo "missing:$missing, the program reads $nvars")" 0
verdict "consistency: the secrets of the instances and of the scenario program are the same two variables" 0 "same-secrets" "$([ "$(grep -c '\${H_JOBS_JWT_SECRET:?}' "$COMPOSE")" = 3 ] && [ "$(grep -c '\${H_JOBS_M1_KEY_SECRET:?}' "$COMPOSE")" = 3 ] && echo same-secrets || echo WRONG)" 0
verdict "consistency: the scenario program names no fault-point variable (a Go file under tests/ that does must carry the armed build tag)" 0 "none" "$(grep -il 'platform_faultpoint' "$HERE"/../jobscenario/*.go | head -1 | grep -q . && echo "names it" || echo none)" 0
verdict "consistency: every Go file of the scenario program carries the build tag harness on its first line" 0 "tagged" "$(bad=""; for f in "$HERE"/../jobscenario/*.go; do [ "$(head -1 "$f")" = '//go:build harness' ] || bad="$bad $(basename "$f")"; done; [ -z "$bad" ] && echo tagged || echo "not tagged:$bad")" 0
verdict "consistency: the scenario program's only test files are load_test.go, switches_test.go and verify_test.go, which the go workflow runs and the harness floor does not count (the full run compiles ./tests/harness alone)" 0 "go-workflow-only" "$(only="$(ls "$HERE"/../jobscenario/*_test.go 2>/dev/null | xargs -n1 basename | tr '\n' ' ')"; if [ "$only" = 'load_test.go switches_test.go verify_test.go ' ] && grep -qF -- '-o "$WORK/out/harness.test" ./tests/harness &&' "$ROOT/tests/harness/run.sh" && grep -qF -- 'go test -race -count=1 -tags harness ./tests/harness/jobscenario/' "$ROOT/.github/workflows/go.yml"; then echo go-workflow-only; else echo "test files: $only"; fi)" 0
verdict "consistency: run.sh allows the scope jobs" 0 "scope-allowed-ok" "$(grep -q 'case "\$SCOPE" in full|m1node|m2worker|gotrue|jobs) ;;' "$RUNSH" && echo scope-allowed-ok || echo "SCOPE-NOT-ALLOWED-FAIL")" 0
verdict "consistency: run.sh sources the stage and ends the scope through jobs_scope_run" 0 "wired" "$(grep -q '^\. "\$HERE/jobs/stage.sh"' "$RUNSH" && grep -q '^\[ "\$SCOPE" = jobs \] && jobs_scope_run' "$RUNSH" && echo wired || echo missing)" 0
verdict "consistency: the scope builds only the four migration images, module 1, the fixture DNS, the vendor stand-in and the two instances" 0 "scoped" "$(grep -q 'jobs)     BUILD_ONLY="migrate-platform migrate-m1 migrate-m2 migrate-m3 m1j jobsdns zbstub jobs-a jobs-b";;' "$RUNSH" && echo scoped || echo missing)" 0
unguarded="$(grep -nE '(^|[^_a-z])jobs_(mint|run|scope_run|not_checked)( |$)' "$RUNSH" | grep -vE '^[0-9]+:[[:space:]]*#' | grep -vE '\[ "\$JOBS_ON" = 1 \] &&|\[ "\$SCOPE" = jobs \] &&' | head -5)"
verdict "consistency: every call of a jobs_ function in run.sh is under the JOBS_ON or the scope guard (the stage is dormant otherwise)" 0 "all-guarded-ok" "$([ -z "$unguarded" ] && echo all-guarded-ok || echo "UNGUARDED-FAIL: $unguarded")" 0
ncalls="$(grep -cE '\[ "\$JOBS_ON" = 1 \] && (\[ "\$SCOPE" = full \] && )?jobs_(mint|run|not_checked)' "$RUNSH")"
verdict "consistency: run.sh calls the three stage functions of the full run (mint, run, not_checked) under the JOBS_ON guard" 0 "three" "$([ "$ncalls" = 3 ] && echo three || echo "$ncalls")" 0
verdict "consistency: the docker compose function of run.sh merges the scope's compose file only through JOBS_DC" 0 "merged" "$(grep -q '\${JOBS_DC\[@\]+"\${JOBS_DC\[@\]}"}' "$RUNSH" && grep -q 'JOBS_DC=(-f "\$HERE/docker-compose.jobs.yml" --profile jobs)' "$RUNSH" && echo merged || echo missing)" 0

verdict "consistency: the J6 list is exactly the calls of jobs_j6_ok in jobs_j6, in the same order (a name added to one and not the other is red)" 0 "same" "$(called="$(sed -n '/^jobs_j6() {/,/^}/p' "$HERE/stage.sh" | grep -o 'jobs_j6_ok [a-z0-9_]*' | awk '{print $2}')"; [ -n "$called" ] && [ "$called" = "$( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J6_OKS[@]}" )" ] && echo same || printf 'called: %s\nlisted: %s' "$(printf '%s' "$called" | tr '\n' ' ')" "$(printf '%s' "$names_j6")")" 0
verdict "consistency: no name of the J6 list appears twice" 0 "unique" "$([ -z "$( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J6_OKS[@]}" | sort | uniq -d)" ] && echo unique || echo duplicated)" 0
verdict "consistency: the J7 list is exactly the calls of jobs_j7_ok in jobs_j7, in the same order (a name added to one and not the other is red)" 0 "same" "$(called="$(sed -n '/^jobs_j7() {/,/^}/p' "$HERE/stage.sh" | grep -o 'jobs_j7_ok [a-z0-9_]*' | awk '{print $2}')"; [ -n "$called" ] && [ "$called" = "$( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J7_OKS[@]}" )" ] && echo same || printf 'called: %s' "$(printf '%s' "$called" | tr '\n' ' ')")" 0
verdict "consistency: no name of the J7 list appears twice" 0 "unique" "$([ -z "$( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J7_OKS[@]}" | sort | uniq -d)" ] && echo unique || echo duplicated)" 0
verdict "consistency: stage J7 runs two jobs through the engine (immediate confirms, none scheduled), opts exactly ONE of them out, and waits for each to end and verifies it" 0 "two-and-one" "$(blk="$(sed -n '/^jobs_j7() {/,/^}/p' "$HERE/stage.sh")"; [ "$(printf '%s\n' "$blk" | grep -c 'jobs_scn setup ')" = 2 ] && [ "$(printf '%s\n' "$blk" | grep -c -- '--optout')" = 1 ] && ! printf '%s\n' "$blk" | grep -q -- '--scheduled-in' && [ "$(printf '%s\n' "$blk" | grep -c 'jobs_wait_terminal ')" = 2 ] && [ "$(printf '%s\n' "$blk" | grep -c 'jobs_j7_verify ')" = 2 ] && echo two-and-one || echo WRONG)" 0
verdict "consistency: stage J7's two lists are the same shape (rows, malformed, repeats), so the only difference between the jobs is the setting" 0 "same-shape" "$([ "$(sed -n '/^jobs_j7() {/,/^}/p' "$HERE/stage.sh" | grep -o 'setup --api "$JOBS_API_A" --rows "$JOBS_J7_ROWS" --bad 2 --dup 2' | wc -l | tr -d ' ')" = 2 ] && echo same-shape || echo WRONG)" 0
verdict "consistency: J7's vendor stand-in is module 1's own recipe (built from the module-1 checkout, patched by nobody), in the profile jobs, and publishes no port" 0 "stand-in-ok" "$(blk="$(awk '$0=="  zbstub:" {p=1; next} p && /^  [a-z0-9]/ {p=0} p' "$COMPOSE")"; printf '%s\n' "$blk" | grep -q 'profiles: \[jobs\]' && printf '%s\n' "$blk" | grep -q 'coldmail-verify/control-plane/test/zbstub' && ! printf '%s\n' "$blk" | grep -q 'ports:' && echo stand-in-ok || echo WRONG)" 0
verdict "consistency: module 1 is told its vendor's base URL ONLY by the per-command variable (empty in every stage but J7)" 0 "base-by-variable" "$([ "$(grep -c 'TM_EXTERNAL_ZEROBOUNCE_BASE_URL: ${H_M1J_VENDOR_BASE:-}' "$COMPOSE")" = 1 ] && [ "$(grep -c 'H_M1J_VENDOR_BASE=' "$HERE/stage.sh")" = 1 ] && echo base-by-variable || echo WRONG)" 0
verdict "consistency: the fixture DNS answers the MX of the J7 domain (a big provider's host, which module 1 routes to its vendor stage) and the scenario program's domain is that name" 0 "domain-ok" "$(dom="$(sed -n 's/^const vendorDomain = "\(.*\)"$/\1/p' "$HERE/../jobscenario/optout.go")"; [ -n "$dom" ] && grep -q "\"name\":\"$dom\",\"type\":\"MX\",\"values\":\[\"10 aspmx.l.google.com.\"\]" "$HERE/dns.json" && echo domain-ok || echo "WRONG ($dom)")" 0
cmds="$(grep -vE '^[[:space:]]*#' "$HERE/stage.sh" | grep -oE 'jobs_scn [a-z][a-z-]*' | awk '{print $2}' | sort -u)"
miss=""; for c in $cmds; do grep -q "case \"$c\":" "$HERE/../jobscenario/main.go" || miss="$miss $c"; done
verdict "consistency: every command the stage gives the scenario program is a command of it (and the stage gives it at least ten kinds)" 0 "all-commands" "$([ -z "$miss" ] && [ "$(printf '%s\n' "$cmds" | wc -l | tr -d ' ')" -ge 10 ] && echo all-commands || echo "no such command:$miss")" 0
verdict "consistency: the platform's service caller at module 1 is the same id in the service and in the scenario program" 0 "same-id" "$(a="$(sed -n 's/^const m1ServiceCallerID = "\(.*\)"$/\1/p' "$ROOT/internal/app/reachability_provider.go")"; b="$(sed -n 's/^const serviceCallerID = "\(.*\)"$/\1/p' "$HERE/../jobscenario/vendor.go")"; [ -n "$a" ] && [ "$a" = "$b" ] && echo same-id || echo "service: '$a' scenario: '$b'")" 0
verdict "consistency: the stage waits longer than the platform keeps module 1's answer (the stage's memory constant is the store's DefaultVendorReadTTL)" 0 "same-memory" "$(a="$(sed -n 's/^const DefaultVendorReadTTL = \([0-9]*\) \* time.Second$/\1/p' "$ROOT/internal/jobs/vendor.go")"; b="$( . "$HERE/stage.sh" >/dev/null 2>&1; echo "$JOBS_VENDOR_MEMORY_SEC" )"; [ -n "$a" ] && [ "$a" = "$b" ] && echo same-memory || echo "store: '$a' stage: '$b'")" 0
verdict "consistency: module 1's vendor switches in the compose file are OFF unless the stage sets them (five lines, each once, in the m1j service)" 0 "switches-off" "$(blk="$(awk '$0=="  m1j:" {p=1; next} p && /^  [a-z0-9]/ {p=0} p' "$COMPOSE")"; ok=1; for l in 'TM_FALLBACK_MODE: ${H_M1J_FALLBACK_MODE:-off}' 'TM_EXTERNAL_DPA_CONFIRMED: ${H_M1J_DPA_CONFIRMED:-false}' 'TM_EXTERNAL_DAILY_SPEND_CAP: ${H_M1J_DAILY_SPEND_CAP:-0}' 'TM_EXTERNAL_ZEROBOUNCE_KEY_ENV: JOBS_VENDOR_VAR' 'JOBS_VENDOR_VAR: ${H_M1J_VENDOR_KEY:-}'; do [ "$(printf '%s\n' "$blk" | grep -cF "      $l")" = 1 ] && [ "$(grep -cF "$l" "$COMPOSE")" = 1 ] || ok=0; done; [ "$ok" = 1 ] && echo switches-off || echo WRONG)" 0
verdict "consistency: the stage sets exactly the five per-command variables the compose file reads for module 1's switches (J7's base URL of the vendor stand-in included)" 0 "five-set" "$(n=0; for v in H_M1J_FALLBACK_MODE H_M1J_DPA_CONFIRMED H_M1J_DAILY_SPEND_CAP H_M1J_VENDOR_KEY H_M1J_VENDOR_BASE; do grep -q "export .*$v=" "$HERE/stage.sh" && grep -q "\${$v:-" "$COMPOSE" && n=$((n+1)); done; [ "$n" = 5 ] && [ "$(grep -o '\${H_M1J_[A-Z_]*' "$COMPOSE" | sort -u | wc -l | tr -d ' ')" = 5 ] && echo five-set || echo "$n of 5")" 0
verdict "consistency: the compose file keeps no switch of its own for the vendor on the platform's side (the instances' environment names no vendor setting)" 0 "none" "$(blk="$(awk '$0=="  jobs-a:" || $0=="  jobs-b:" {p=1} /^  [a-z0-9]/ && $0!="  jobs-a:" && $0!="  jobs-b:" {p=0} p' "$COMPOSE")"; printf '%s\n' "$blk" | grep -qiE 'vendor|reachab' && echo "a vendor setting" || echo none)" 0
verdict "consistency: stage J6 starts no verification of module 1's (it previews, confirms scheduled jobs an hour ahead and cancels them: it never waits for a job to run)" 0 "no-wait" "$(sed -n '/^jobs_j6() {/,/^}/p' "$HERE/stage.sh" | grep -qE 'jobs_wait_terminal|jobs_verify|--until' && echo "J6 waits for a job" || echo no-wait)" 0
verdict "consistency: every confirm of J6 is scheduled (an immediate confirm would start a job and spend at the vendor), and there are at least four" 0 "scheduled-only" "$(c="$(sed -n '/^jobs_j6() {/,/^}/p' "$HERE/stage.sh" | grep -E 'jobs_scn confirm')"; [ "$(printf '%s
' "$c" | wc -l | tr -d ' ')" -ge 4 ] && ! printf '%s
' "$c" | grep -vq -- '--scheduled-in 3600' && echo scheduled-only || echo "an immediate confirm, or too few confirms")" 0

# DORMANCY, executed on the real text of run.sh: the guard block is cut out of it and evaluated for settings
block="$(sed -n '/^JOBS_ON=0; JOBS_DC=()$/,/^\[ "\$JOBS_ON" = 1 \] && JOBS_DC=/p' "$RUNSH")"
verdict "dormancy: the guard block of run.sh was found (its subject is not empty)" 0 "found" "$([ "$(printf '%s\n' "$block" | wc -l | tr -d ' ')" = 4 ] && echo found || echo "$(printf '%s\n' "$block" | wc -l) lines")" 0
jobs_state() { # scope full-includes
  ( set -u; HERE=/h; SCOPE="$1"; FULL_INCLUDES="$2"; eval "$block"; printf 'JOBS_ON=%s files=%s' "$JOBS_ON" "${#JOBS_DC[@]}" )
}
verdict "dormancy: the full run with FULL_INCLUDES as it stands in run.sh is exactly what it names" 0 "$(sed -n 's/^FULL_INCLUDES="\([^"]*\)".*/\1/p' "$RUNSH" | head -1 | grep -qw jobs && echo 'JOBS_ON=1 files=4' || echo 'JOBS_ON=0 files=0')" "$(jobs_state full "$(sed -n 's/^FULL_INCLUDES="\([^"]*\)".*/\1/p' "$RUNSH" | head -1)")" 0
verdict "dormancy: the full run with FULL_INCLUDES = m2worker m1node: no compose file, nothing on" 0 "JOBS_ON=0 files=0" "$(jobs_state full 'm2worker m1node')" 0
verdict "dormancy: the full run with FULL_INCLUDES empty" 0 "JOBS_ON=0 files=0" "$(jobs_state full '')" 0
verdict "dormancy: a name that merely contains jobs does not switch it on" 0 "JOBS_ON=0 files=0" "$(jobs_state full 'notjobs jobs2')" 0
verdict "dormancy: the scope gotrue (FULL_INCLUDES names jobs) does not switch it on" 0 "JOBS_ON=0 files=0" "$(jobs_state gotrue 'jobs')" 0
verdict "dormancy: the scope jobs switches it on: the compose file and the profile" 0 "JOBS_ON=1 files=4" "$(jobs_state jobs '')" 0
verdict "dormancy: the full run with FULL_INCLUDES naming jobs switches it on (the lead's one-word change)" 0 "JOBS_ON=1 files=4" "$(jobs_state full 'm2worker m1node jobs')" 0

BIGC="$HERE/../jobscenario/bigcancel.go"
j8go="$(sed -n '/^var bigCancelOKs = \[\]string{/,/^}/p' "$BIGC" | sed -n 's/^[[:space:]]*"\([a-z0-9_]*\)",$/\1/p')"
j8oks="$( . "$HERE/stage.sh" >/dev/null 2>&1; printf '%s\n' "${JOBS_J8_OKS[@]}" )"
verdict "consistency: the J8 list of the stage is the scenario program's bigCancelOKs, in the same order (a name added to one and not the other is red)" 0 "same" "$([ -n "$j8go" ] && [ "$j8go" = "$j8oks" ] && echo same || printf 'go: %s\nstage: %s' "$(printf '%s' "$j8go" | tr '\n' ' ')" "$(printf '%s' "$j8oks" | tr '\n' ' ')")" 0
bad_names=""
for name in $j8go; do [ "$(grep -c "v.check(\"$name\"" "$BIGC")" = 1 ] || bad_names="$bad_names $name"; done
verdict "consistency: every property of J8 is checked, exactly once, by a v.check call of bigcancel.go" 0 "once-each" "$([ -z "$bad_names" ] && echo once-each || echo "not exactly once:$bad_names")" 0
verdict "consistency: no name of the J8 list appears twice" 0 "unique" "$([ -z "$(printf '%s\n' "$j8oks" | sort | uniq -d)" ] && echo unique || echo duplicated)" 0
verdict "consistency: stage J8 names no cancel target of its own: it gives the scenario program no --target, and the program's default is the dial's (config.DefaultCancelTargetSeconds)" 0 "dials-default" "$(! sed -n '/^jobs_j8() {/,/^}/p' "$HERE/stage.sh" | grep -qE -- '--target' && grep -q 'config.DefaultCancelTargetSeconds' "$BIGC" && echo dials-default || echo WRONG)" 0
verdict "consistency: the instances run with the dial's default (the compose file sets no PLATFORM_CANCEL_TARGET_SECONDS), so the target the program asserts is the target the engine uses" 0 "default-runs" "$(grep -q 'PLATFORM_CANCEL_TARGET_SECONDS' "$COMPOSE" && echo "the compose file sets the dial" || echo default-runs)" 0
verdict "consistency: stage J8's default list is the longest list the job API takes (internal/jobs DefaultMaxRows)" 0 "same-limit" "$(a="$(sed -n 's/^[[:space:]]*DefaultMaxRows = \([0-9]*\).*/\1/p' "$ROOT/internal/jobs/validate.go" | head -1)"; b="$( . "$HERE/stage.sh" >/dev/null 2>&1; echo "$JOBS_J8_ROWS" )"; [ -n "$a" ] && [ "$a" = "$b" ] && echo same-limit || echo "store: '$a' stage: '$b'")" 0
verdict "consistency: J8 cancels through the platform's API as the user (POST /v1/jobs/{id}/cancel), and calls module 1's cancel route itself exactly once, after the window (it must never do the engine's work during the measurement)" 0 "api-then-window" "$(n="$(grep -c '\.Cancel(ctx, b\.ref)' "$BIGC")"; l1="$(grep -n '"/v1/jobs/"+job+"/cancel"' "$BIGC" | head -1 | cut -d: -f1)"; l2="$(grep -n 'termAt := b\.waitTerminal' "$BIGC" | head -1 | cut -d: -f1)"; l3="$(grep -n '\.Cancel(ctx, b\.ref)' "$BIGC" | head -1 | cut -d: -f1)"; [ "$n" = 1 ] && [ -n "$l1" ] && [ -n "$l2" ] && [ -n "$l3" ] && [ "$l1" -lt "$l2" ] && [ "$l2" -lt "$l3" ] && grep -q 'http.MethodPost, "/v1/jobs/"+job+"/cancel"' "$BIGC" && echo api-then-window || echo "calls=$n api=$l1 wait=$l2 hand=$l3")" 0
verdict "consistency: J8 samples while it waits (every five seconds by default, in a goroutine with a database connection of its own) and prints every sample when it fails" 0 "samples" "$(grep -q 'sample-s", 5' "$BIGC" && grep -q 'go b.sampler(' "$BIGC" && grep -q 'func (b \*bigCancel) printSamples' "$BIGC" && grep -q 'b.printSamples()' "$BIGC" && echo samples || echo WRONG)" 0
verdict "consistency: stage J8 notes its start (the host's UTC time) before it re-creates module 1, and prints the timeline of the logs once the scenario program has ended, before it judges (so a green and a red run print it)" 0 "since-and-timeline" "$(b="$(sed -n '/^jobs_j8() {/,/^}/p' "$HERE/stage.sh")"; s="$(printf '%s\n' "$b" | grep -n 'JOBS_J8_SINCE="$(date -u' | head -1 | cut -d: -f1)"; m="$(printf '%s\n' "$b" | grep -n 'jobs_m1j_vendor off' | head -1 | cut -d: -f1)"; r="$(printf '%s\n' "$b" | grep -n 'jobs_scn bigcancel' | head -1 | cut -d: -f1)"; tl="$(printf '%s\n' "$b" | grep -n 'jobs_j8_timeline "$job"' | head -1 | cut -d: -f1)"; d="$(printf '%s\n' "$b" | grep -n 'if \[ "$JOBS_RC" != 0 \]' | head -1 | cut -d: -f1)"; [ -n "$s" ] && [ -n "$m" ] && [ -n "$r" ] && [ -n "$tl" ] && [ -n "$d" ] && [ "$s" -lt "$m" ] && [ "$m" -lt "$r" ] && [ "$r" -lt "$tl" ] && [ "$tl" -lt "$d" ] && echo since-and-timeline || echo "since=$s m1=$m scn=$r timeline=$tl judge=$d")" 0
verdict "consistency: J8's timeline reads module 1's lines that start with cancel: or hold cancel-sweep:, from the container the stage names (m1j), and the engine's step, answer, cannot-answer, walk lines of the job from jobs-a" 0 "reads" "$(b="$(sed -n '/^jobs_j8_timeline() {/,/^}/p' "$HERE/stage.sh")"; printf '%s\n' "$b" | grep -q 'logs --no-color --since "$JOBS_J8_SINCE" m1j' && printf '%s\n' "$b" | grep -q 'cancel: |cancel-sweep:' && printf '%s\n' "$b" | grep -q 'logs --no-color --since "$JOBS_J8_SINCE" jobs-a' && printf '%s\n' "$b" | grep -q 'module 1 answered the cancel' && printf '%s\n' "$b" | grep -q 'a job step took longer than the slow-step limit' && printf '%s\n' "$b" | grep -q 'J8 m1 | ' && printf '%s\n' "$b" | grep -q 'J8 engine | ' && echo reads || echo WRONG)" 0
verdict "consistency: the engine still logs the line J8's timeline looks for when a Cancel call returns, at the debug level (internal/jobengine/module_m1.go), and the step's debug lines it reads (engine.go: the observe walk, the module that cannot answer)" 0 "logged" "$(grep -q 'DebugContext(ctx, "module 1 answered the cancel"' "$ROOT/internal/jobengine/module_m1.go" && grep -q 'DebugContext(ctx, "the module cannot answer; the job stays where it is"' "$ROOT/internal/jobengine/engine.go" && grep -q 'DebugContext(ctx, "the observe walk ended"' "$ROOT/internal/jobengine/engine.go" && grep -q 'DebugContext(ctx, "module 1 results walk ended"' "$ROOT/internal/jobengine/module_m1.go" && grep -q 'InfoContext(ctx, "a job step took longer than the slow-step limit"' "$ROOT/internal/jobengine/trace.go" && echo logged || echo WRONG)" 0
DBGO="$HERE/../jobscenario/bigcancel_db.go"
verdict "consistency: J8 reads the database's own truth every fifteen seconds by default: module 1's work items of the job by status with their locks, the job's cancelled_at against now(), the sessions and the locks not granted, the job's rows against their work items, and module 1's raw status once at the end" 0 "db-truth" "$(grep -q 'diag-s", 15' "$BIGC" && grep -q 'FROM verify.work_items WHERE job_id = \$1::uuid GROUP BY status' "$DBGO" && grep -q 'locked_by IS NOT NULL' "$DBGO" && grep -q 'verify.jobs WHERE id = \$1::uuid' "$DBGO" && grep -q 'cancelled_at' "$DBGO" && grep -q 'FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() GROUP BY 1, 2, 3 ORDER BY 4 DESC' "$DBGO" && grep -q 'FROM pg_locks WHERE NOT granted' "$DBGO" && grep -q 'FROM verify.job_rows x LEFT JOIN verify.work_items w ON w.id = x.work_item_id WHERE x.job_id' "$DBGO" && grep -q 'func rawM1Status' "$DBGO" && grep -q 'rawM1Status(ctx, user, b.ref)' "$BIGC" && echo db-truth || echo WRONG)" 0
verdict "consistency: J8's database reads write nothing (the scenario program's file of them holds no INSERT, UPDATE, DELETE or other write, and its one EXPLAIN is never run)" 0 "read-only" "$(! grep -v 'EXPLAIN UPDATE verify' "$DBGO" | grep -qE '(INSERT INTO|UPDATE verify|DELETE FROM|TRUNCATE|ALTER TABLE|DROP |CREATE TABLE|pg_terminate_backend|pg_cancel_backend)' && ! grep -q 'EXPLAIN ANALYZE' "$DBGO" && grep -c '^const bcClaimExplainSQL = `EXPLAIN UPDATE' "$DBGO" | grep -qx 1 && echo read-only || echo WRONG)" 0
verdict "consistency: J8 runs after J7 and its summary after J7's, in jobs_run (and the stage keeps its lines in jobs-j8.log, emptied at the start of the run)" 0 "ordered" "$(sed -n '/^jobs_run() {/,/^}/p' "$HERE/stage.sh" | grep -E '^  (jobs_j7|jobs_j8|jobs_summary|jobs_j7_summary|jobs_j8_summary);?$' | tr -d ' ;' | tr '\n' ' ' | grep -qx 'jobs_j7 jobs_j8 jobs_summary jobs_j7_summary jobs_j8_summary ' && sed -n '/^jobs_run() {/,/^}/p' "$HERE/stage.sh" | grep -q ': > "\$WORK/jobs-j8.log"' && echo ordered || echo WRONG)" 0
verdict "consistency: the engine and module 1 are given the time J8 needs: the step timeout is the dial's default (two minutes) and the compose file keeps the instances at the debug level (the walk's own lines are debug)" 0 "debug-and-default" "$(blk="$(awk '$0=="  jobs-a:" {p=1; next} p && /^  [a-z0-9]/ {p=0} p' "$COMPOSE")"; ! printf '%s\n' "$blk" | grep -q 'PLATFORM_JOB_STEP_TIMEOUT_SEC' && printf '%s\n' "$blk" | grep -q 'PLATFORM_LOG_LEVEL: debug' && echo debug-and-default || echo WRONG)" 0

# the workflows
verdict "workflows: the harness workflow offers the scope jobs" 0 "offered" "$(grep -qE '^          - jobs$' "$ROOT/.github/workflows/harness.yml" && echo offered || echo missing)" 0
verdict "workflows: the go workflow vets every program under tests/harness with the scoped tags" 0 "vetted" "$(grep -q 'go vet -tags "harness m1node m2worker gotrue" ./tests/harness/\.\.\.' "$ROOT/.github/workflows/go.yml" && echo vetted || echo missing)" 0
verdict "workflows: the go workflow builds the scenario program" 0 "built" "$(grep -q 'go build -tags harness -o /dev/null ./tests/harness/jobscenario' "$ROOT/.github/workflows/go.yml" && echo built || echo missing)" 0
verdict "workflows: the gates workflow runs this selftest" 0 "wired" "$(grep -q 'tests/harness/jobs/stage-selftest.sh' "$ROOT/.github/workflows/gates.yml" && echo wired || echo missing)" 0
verdict "workflows: the go workflow runs the scenario program's own tests (what the stages wait for is judged on the real API's answers before a runner is spent)" 0 "tested" "$(grep -q 'go test -race -count=1 -tags harness ./tests/harness/jobscenario/' "$ROOT/.github/workflows/go.yml" && echo tested || echo missing)" 0
verdict "switches: no stage passes --halted as a number (the scenario program parses it as a boolean: true or false)" 0 "booleans" "$(grep -nE -- '--halted +[0-9]' "$HERE/stage.sh" "$HERE/send-stage.sh" > "$T/halted-numbers.txt" 2>&1; [ ! -s "$T/halted-numbers.txt" ] && [ "$(grep -c -- '--halted true' "$HERE/stage.sh")" = 2 ] && [ "$(grep -c -- '--halted false' "$HERE/stage.sh")" = 1 ] && [ "$(grep -c -- '--halted true' "$HERE/send-stage.sh")" = 2 ] && [ "$(grep -c -- '--halted false' "$HERE/send-stage.sh")" = 1 ] && echo booleans || echo "$(cat "$T/halted-numbers.txt")")" 0
verdict "switches: the scenario program's tests state both halves (an answer of halted:false with nothing asked passes the wait for false and fails the wait for true) on the documents the real handler is held to" 0 "both-halves" "$(g="$ROOT/tests/harness/jobscenario"; for f in switches-idle switches-halted switches-restoring; do [ -s "$g/testdata/$f.json" ] || { echo "no golden $f"; exit; }; grep -q "switches-restoring\|switches-idle" "$g/switches_test.go" || { echo "no use"; exit; }; done; grep -q 'func TestCmdSwitchWait_AgainstTheDocumentsOfTheRealAPI' "$g/switches_test.go" && grep -q 'func TestSwitchWaitDone_TheDocumentsCanTellTheFirstRunsWaitFromTheRightOne' "$g/switches_test.go" && grep -q 'wanted halted=true' "$g/switches_test.go" && grep -q 'TheAnswerIsExactlyTheDocumentsOfTheHarnessStages' "$ROOT/internal/adminapi/switches_test.go" && echo both-halves || echo missing)" 0
verdict "switches: the wait for a release does not ask the platform for what it leaves null by design (a module nothing concerns is not read): the program's predicate names neither observed nor serving" 0 "no-observed" "$(f="$ROOT/tests/harness/jobscenario/switches.go"; body="$(awk '/^func switchWaitDone\(/ {on=1} on {print} on && /^}/ {exit}' "$f")"; printf '%s\n' "$body" | awk '/^\treturn !r.Halted/' | grep -qE 'Observed|serving' && echo "observed-required" || { [ -n "$body" ] && echo no-observed || echo "no-function"; })" 0

# the senders' scope (send-stage.sh) has a selftest of its own; this one runs it (the gates workflow runs this file) and is red when it is red
out="$(bash "$HERE/send-stage-selftest.sh" 2>&1)"; rc=$?
verdict "the senders' stage selftest (tests/harness/jobs/send-stage-selftest.sh) is green" 0 "behaved as expected, 0 did not" "$(printf '%s\n' "$out" | tail -3)" "$rc" "MISMATCH"
printf '%s\n' "$out" | grep '^selftest: ' | sed 's/^/      (send-stage-selftest) /'

# ── the control: the verdict function itself fails when the substring is wrong (a selftest that cannot fail proves nothing) ──
before_bad=$bad; before_ok=$ok; before_cases=$cases
verdict "CONTROL (expected to MISMATCH): a wrong expectation" 0 "this text is not in the output" "some other output" 0 >/dev/null
if [ "$bad" -eq $((before_bad+1)) ] && [ "$ok" -eq "$before_ok" ]; then bad=$before_bad; cases=$((before_cases+1)); ok=$((before_ok+1)); echo "  ok [control: the verdict function reports a wrong expectation as a mismatch]"
else echo "  MISMATCH [control]: the verdict function did not fail on a wrong expectation"; bad=$((bad+1)); fi

echo "selftest: $cases cases, $ok behaved as expected, $bad did not"
[ "$cases" -ge "$MIN" ] || { echo "selftest: RED — $cases cases ran, floor is $MIN"; exit 1; }
[ "$bad" -eq 0 ]
