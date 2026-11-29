#!/usr/bin/env bash
# stage-selftest.sh — proves the checks of tests/harness/restore/stage.sh go RED, for the reason they name, and stay green on a good input; and that the files of the restore scope agree with each other (the keys of the
# key list and the key files the stage makes, the tests of the Go file and the tests the stage runs, the floor, the compose overlay, the wiring in run.sh and the workflows). No Docker, no Go build, no database: the
# functions are sourced and run against stand-ins for docker, docker compose, go, openssl and psql. What it covers:
#   rs_flip, rs_uid_of       one byte of a file is changed (and only one); the Control's uid is read from its Dockerfile
#   rs_floor                 reads the scope's floor from tests/floors-harness.txt; red when the line is missing or says 0
#   restore_use_secrets      exports the key variables with the exact bytes of the files, prints none of them; red, naming the file, when one is missing
#   restore_mint             makes the secrets directory (nine key files, the master keys 32 random bytes each and different, the others the run's values byte for byte and without a newline), a key pair, masks both private keys,
#                            gives the master keys to the Controls' uid, builds the test binary with the tags harness and restore; red when a secret of stage 2 is missing
#   restore_destroy          green when docker says nothing is left; red, naming it, when a container, a volume or the network is still there, when the env file lacks a key, and it overwrites exactly the four keys of the env
#                            file, deletes the secrets directory, the host's backup directory and the modules' dev keys
#   rs_virgin                red when the control run of a refused restore left a platform schema behind
#   restore_evidence         green only when every one of the six tests has a column-0 PASS line, both negative controls ran and printed their CONTROL line and the floor gate (the real one) agrees; red, naming the test, when
#                            ANY ONE of the six is missing (one case per test), when a control is missing, when the floor line is missing
#   restore_secret_leak      green on clean logs; red, naming the log and never printing it, when a secret of the run (the pepper, the age private key) is in a log of a service or of the stage; red with too few secrets
#   consistency              RS_KEYS is exactly the required items of deploy/backup/keys.list; RS_TESTS is exactly the TestRestoreDrill functions of the Go file and each is run by the stage; the floor equals the count; the Go files are
#                            behind both tags; the overlay publishes no port, pins its one image by the digest of the database's, names only services the other compose files define, and reads only variables the stage exports; run.sh
#                            allows the scope, sources the stage, builds only what the scope needs, never runs the senders' scope run for it and does not name it in FULL_INCLUDES; the workflows offer the scope and run this selftest and
#                            the backup scripts' selftests; every function the stage borrows from another stage exists; every label the stage requires PASS for is one restore.sh prints
# NOT covered here (they need a Linux host with Docker): the real docker compose, go install, age, psql and the stack itself.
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
mask() { echo "MASKED ${#1} chars" >> "$WORK/mask.log"; }
DC() { echo "DC called: $*" >&2; return 1; }
GO_PKG="github.com/coldmail-platform/platform/tests/harness"
EOF
S="$T/stage-fns.sh"   # the stage with the helper that needs the real world replaced where a case says so

# ── rs_flip, rs_uid_of ──
( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; head -c 200 /dev/urandom > "$T/f1"; cp "$T/f1" "$T/f2"; rs_flip "$T/f2"; echo "DIFF=$(cmp -l "$T/f1" "$T/f2" | wc -l | tr -d ' ')" )
out="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; head -c 200 /dev/urandom > "$T/f1"; cp "$T/f1" "$T/f2"; rs_flip "$T/f2"; echo "DIFF=$(cmp -l "$T/f1" "$T/f2" | wc -l | tr -d ' ')" )"
verdict "rs_flip changes exactly one byte" 0 "DIFF=1" "$out" 0
mkdir -p "$T/mod/services/control"; printf 'RUN addgroup -S control && adduser -D -u 10001 control && true\n' > "$T/mod/services/control/Dockerfile"
out="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; echo "UID=$(rs_uid_of "$T/mod")" )"
verdict "rs_uid_of reads the Control's uid from its Dockerfile" 0 "UID=10001" "$out" 0
out="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; echo "UID=[$(rs_uid_of "$T/nomod")]" 2>/dev/null )"
verdict "rs_uid_of says nothing for a module with no Dockerfile (and rs_give then stops)" 0 "UID=[]" "$out" 0
out="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; echo x > "$T/k"; rs_give "$T/k" "" 2>&1 )"; rc=$?
verdict "rs_give refuses an empty uid, naming the cause" 1 "no uid for the Control" "$out" "$rc"

# ── rs_floor ──
mkdir -p "$T/pd/tests" "$T/pd/scripts"; cp "$ROOT/scripts/check-test-floors.sh" "$T/pd/scripts/"
floor_run() { # floors-file-content
  printf '%s\n' "$1" > "$T/pd/tests/floors-harness.txt"
  ( . "$T/env.sh"; WORK="$T"; PLATFORM_DIR="$T/pd"; . "$HERE/stage.sh"; v="$(rs_floor)" || exit 1; echo "FLOOR=$v" ) 2>&1
}
out="$(floor_run 'go|x|617
# scope|restore|6')"; rc=$?
verdict "rs_floor reads the scope's line" 0 "FLOOR=6" "$out" "$rc"
out="$(floor_run 'go|x|617')"; rc=$?
verdict "rs_floor is red when the file has no line for the scope" 1 "has no line '# scope|restore|N'" "$out" "$rc"
out="$(floor_run '# scope|restore|0')"; rc=$?
verdict "rs_floor is red when the floor is 0 (a floor of 0 lets a scope that ran nothing pass)" 1 "has no line '# scope|restore|N' with N >= 1" "$out" "$rc"
out="$(floor_run '# scope|restore|six')"; rc=$?
verdict "rs_floor is red when the number is not a number" 1 "has no line" "$out" "$rc"

# ── restore_use_secrets ──
mkkeys() { # dir
  mkdir -p "$1"; local f; for f in m1.pepper m1.queue-key m2.credential-key-id m3.credential-key-id platform.unsubscribe-secret platform.m1-key-secret platform.m1-key-version; do printf 'value-of-%s' "$f" > "$1/$f"; done
  head -c 32 /dev/urandom > "$1/m2.master-key"; head -c 32 /dev/urandom > "$1/m3.master-key"
}
mkkeys "$T/sec"
out="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; RS="$T/rsdir"; restore_use_secrets "$T/sec"; echo "PEPPER=$H_RESTORE_M1_PEPPER DIR=$H_RESTORE_SECRETS_DIR VER=$H_RESTORE_M1_KEY_VERSION"; env | grep -c '^H_RESTORE_' | sed 's/^/EXPORTED=/' )"; rc=$?
verdict "restore_use_secrets exports the key variables with the file's exact bytes" 0 "PEPPER=value-of-m1.pepper DIR=$T/sec VER=value-of-platform.m1-key-version" "$out" "$rc"
verdict "... ten variables are exported (the directory, the binary directory, the secrets directory and seven key variables)" 0 "EXPORTED=10" "$out" "$rc"
out="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; RS="$T/rsdir"; restore_use_secrets "$T/sec" )"; rc=$?
verdict "... and prints no key" 0 "" "x$out" "$rc" "value-of-"
rm -f "$T/sec/m3.master-key"
out="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; RS="$T/rsdir"; restore_use_secrets "$T/sec" )"; rc=$?
verdict "restore_use_secrets is red, naming the file, when a key file is missing" 1 "lacks the key file m3.master-key" "$out" "$rc"

# ── restore_mint, against stand-ins ──
cat > "$T/mintenv.sh" <<'EOF'
. "$T/env.sh"
go() {
  case "$1" in
    install) mkdir -p "$GOBIN"
      printf '#!/bin/sh\nexit 0\n' > "$GOBIN/age"
      printf '#!/bin/sh\nif [ "$1" = "-o" ]; then printf "# created: now\\n# public key: x\\nAGE-SECRET-KEY-1%%s\\n" "$(printf "Q%%.0s" $(seq 1 58))" > "$2"; elif [ "$1" = "-y" ]; then printf "age1%%s\\n" "$(printf "q%%.0s" $(seq 1 58))"; fi\n' > "$GOBIN/age-keygen"
      chmod +x "$GOBIN/age" "$GOBIN/age-keygen"; echo "GO install $*" >> "$WORK/go.log";;
    test) echo "GO test $*" >> "$WORK/go.log"; prev=""; for a in "$@"; do case "$prev" in -o) : > "$a";; esac; prev="$a"; done;;
  esac
}
openssl() { case "$1" in rand) if [ "$2" = -out ]; then head -c "$4" /dev/urandom > "$3"; fi;; esac; }
EOF
mint_run() { # mode: good | nopepper
  W="$T/w-$1"; rm -rf "$W"; mkdir -p "$W/out"
  ( set -u; WORK="$W"; export WORK; PLATFORM_DIR="$T/pd"; M2="$T/mod"; M3="$T/mod"; . "$T/mintenv.sh"; . "$HERE/stage.sh"; rs_give() { echo "GIVE $(basename "$1") $2" >> "$WORK/give.log"; }
    M1_PEPPER="pepper-of-the-run"; M1_QUEUE_KEY="queue-key-of-the-run"; JOBS_M1K="m1-key-secret-of-the-run"; SJ_UNSUB="unsubscribe-secret-of-the-run"
    [ "$1" != nopepper ] || M1_PEPPER=""
    restore_mint; echo "RS=$RS" ) 2>&1
}
out="$(mint_run good)"; rc=$?
verdict "restore_mint: a good mint prints what it made and no key" 0 "minted for the restore scope" "$out" "$rc" "pepper-of-the-run"
RSD="$T/w-good/restore"
verdict "restore_mint: nine key files in secrets-a" 0 "9" "$(ls "$RSD/secrets-a" | wc -l | tr -d ' ')" 0
verdict "restore_mint: the pepper file holds the run's pepper byte for byte, no newline" 0 "pepper-of-the-run" "$(cat "$RSD/secrets-a/m1.pepper")" 0
verdict "restore_mint: ... and is exactly that long" 0 "17" "$(wc -c < "$RSD/secrets-a/m1.pepper" | tr -d ' ')" 0
verdict "restore_mint: both master keys are 32 bytes" 0 "32 32" "$(wc -c < "$RSD/secrets-a/m2.master-key" | tr -d ' ') $(wc -c < "$RSD/secrets-a/m3.master-key" | tr -d ' ')" 0
verdict "restore_mint: ... and are not the same bytes" 0 "different" "$(cmp -s "$RSD/secrets-a/m2.master-key" "$RSD/secrets-a/m3.master-key" && echo same || echo different)" 0
verdict "restore_mint: both master keys were given to the Controls' uid" 0 "GIVE m3.master-key 10001" "$(cat "$T/w-good/give.log")" 0
verdict "restore_mint: the age private key and the second private key are masked (two masks) before anything else uses them" 0 "MASKED" "$(cat "$T/w-good/mask.log")" 0
verdict "restore_mint: exactly two values were masked" 0 "2" "$(wc -l < "$T/w-good/mask.log" | tr -d ' ')" 0
verdict "restore_mint: the test binary is built with the tags harness and restore" 0 'tags harness restore' "$(cat "$T/w-good/go.log")" 0
verdict "restore_mint: age is installed at the pinned version" 0 "age@v1.2.1" "$(cat "$T/w-good/go.log")" 0
verdict "restore_mint: the public key is written beside the private one" 0 "age1" "$(cat "$RSD/offline/age.pub")" 0
out="$(mint_run nopepper)"; rc=$?
verdict "restore_mint is red when a secret of stage 2 is not set" 1 "the secrets of stage 2 are not set" "$out" "$rc"

# ── restore_destroy ──
destroy_run() { # mode: good | container | volume | network | nokey
  W="$T/d-$1"; rm -rf "$W"; mkdir -p "$W/restore/secrets-a" "$W/restore/backups" "$W/restore/keys-out" "$W/m2/secrets/dev/kms" "$W/m3/secrets/dev/kms"
  : > "$W/restore/secrets-a/m1.pepper"; : > "$W/restore/backups/x"; : > "$W/m2/secrets/dev/kms/dev-master.key"; : > "$W/m3/secrets/dev/kms/dev-master.key"
  { echo "H_PG_SUPERPASS=keep-this"; echo "H_M1_PEPPER=the-old-pepper"; echo "H_M1_QUEUE_KEY=the-old-queue"; echo "H_JOBS_M1_KEY_SECRET=the-old-m1key"; echo "H_SJ_UNSUBSCRIBE_SECRET=the-old-unsub"; echo "H_M2_TOKEN=keep-this-too"; } > "$W/harness.env"
  [ "$1" != nokey ] || sed -i '/^H_M1_QUEUE_KEY=/d' "$W/harness.env"
  ( set -u; WORK="$W"; export WORK; PLATFORM_DIR="$T/pd"; M2="$W/m2"; M3="$W/m3"; PROJECT_NET="stub_private"; . "$T/env.sh"; . "$HERE/stage.sh"; RS="$W/restore"
    DC() { echo "DC $*" >> "$W/dc.log"; return 0; }
    docker() { case "$1" in ps) [ "$STUB" = container ] && echo abc123;; volume) [ "$STUB" = volume ] && echo vol1;; network) [ "$STUB" = network ];; esac; }
    STUB="$1"; export STUB
    restore_destroy; echo "DESTROY-DONE" ) 2>&1
}
out="$(destroy_run good)"; rc=$?
verdict "restore_destroy: green when docker says nothing of the stack is left" 0 "nothing is left: 0 containers, 0 volumes, no network" "$out" "$rc"
verdict "restore_destroy: docker compose down -v ran" 0 "DC down -v --remove-orphans" "$(cat "$T/d-good/dc.log")" 0
verdict "restore_destroy: the secrets directory and the host's backup directory are gone" 0 "gone" "$([ ! -e "$T/d-good/restore/secrets-a" ] && [ ! -e "$T/d-good/restore/backups" ] && echo gone || echo present)" 0
verdict "restore_destroy: the modules' dev master keys are gone" 0 "gone" "$([ ! -e "$T/d-good/m2/secrets/dev/kms/dev-master.key" ] && [ ! -e "$T/d-good/m3/secrets/dev/kms/dev-master.key" ] && echo gone || echo present)" 0
verdict "restore_destroy: the four keys of the env file were overwritten" 0 "0 of the old" "$(grep -c 'the-old' "$T/d-good/harness.env" | sed 's/$/ of the old/')" 0
verdict "restore_destroy: ... and the other lines are untouched" 0 "H_PG_SUPERPASS=keep-this" "$(cat "$T/d-good/harness.env")" 0
verdict "restore_destroy: ... and each key got a 64-character random value" 0 "64" "$(sed -n 's/^H_M1_PEPPER=//p' "$T/d-good/harness.env" | awk '{print length($0)}')" 0
out="$(destroy_run container)"; rc=$?
verdict "restore_destroy is red when a container of the stack is still there" 1 "container(s) of the stack are still there" "$out" "$rc" "DESTROY-DONE"
out="$(destroy_run volume)"; rc=$?
verdict "restore_destroy is red when a volume is still there" 1 "volume(s) of the stack are still there" "$out" "$rc" "DESTROY-DONE"
out="$(destroy_run network)"; rc=$?
verdict "restore_destroy is red when the network is still there" 1 "is still there after down -v" "$out" "$rc" "DESTROY-DONE"
out="$(destroy_run nokey)"; rc=$?
verdict "restore_destroy is red when the env file lacks a key it must overwrite" 1 "H_M1_QUEUE_KEY is not in the env file" "$out" "$rc"

# ── rs_virgin ──
out="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; psql_su() { echo t; }; rs_virgin "a control" && echo VIRGIN )"; rc=$?
verdict "rs_virgin is green on a database with no platform schema" 0 "VIRGIN" "$out" "$rc"
out="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; psql_su() { echo f; }; rs_virgin "a dump with one byte flipped" )"; rc=$?
verdict "rs_virgin is red, naming the control, when the refused restore left a schema" 1 "after a dump with one byte flipped" "$out" "$rc"

# ── restore_evidence, with the REAL floor gate ──
ev_run() { # case: good | missing-N | noctl | onectl | nofloor
  W="$T/e-$1"; rm -rf "$W"; mkdir -p "$W"; local t i=0
  printf '%s\n' 'go|github.com/coldmail-platform/platform/tests/harness|617' '# scope|restore|6' > "$T/pd/tests/floors-harness.txt"
  [ "$1" != nofloor ] || printf '%s\n' 'go|github.com/coldmail-platform/platform/tests/harness|617' > "$T/pd/tests/floors-harness.txt"
  ( . "$T/env.sh"; WORK="$W"; . "$HERE/stage.sh"
    for t in "${RS_TESTS[@]}"; do
      i=$((i+1)); [ "$1" != "missing-$i" ] || continue
      printf '=== RUN   %s\n    x_test.go:1: COMPARE something\n--- PASS: %s (0.01s)\nPASS\n' "$t" "$t" > "$W/restore-t$i.log"
    done
    printf '=== RUN   TestRestoreDrill_5_WrongKeysAreDetected\n    x_test.go:1: CONTROL the check can fail\n--- PASS: TestRestoreDrill_5_WrongKeysAreDetected (0.01s)\n' > "$W/restore-t5-m3.log"
    printf '=== RUN   TestRestoreDrill_5_WrongKeysAreDetected\n    x_test.go:1: CONTROL the pepper check can fail\n--- PASS: TestRestoreDrill_5_WrongKeysAreDetected (0.01s)\n' > "$W/restore-t5-pepper.log"
    [ "$1" != noctl ] || printf '=== RUN   X\n--- PASS: X\n' > "$W/restore-t5-pepper.log"
[ "$1" != missing-5 ] || sed -i '/^--- PASS/d' "$W/restore-t5-m3.log" "$W/restore-t5-pepper.log"
    PLATFORM_DIR="$T/pd"; RS_CTL_COUNT=2; [ "$1" != onectl ] || RS_CTL_COUNT=1
    DC() { if [ "$1" = run ]; then printf '%s\n' "${RS_TESTS[@]}"; return 0; fi; return 1; }
    restore_evidence; echo "EVIDENCE-DONE" ) 2>&1
}
out="$(ev_run good)"; rc=$?
verdict "restore_evidence: every test passed, both controls ran, the real floor gate agrees" 0 "6 of 6 tests passed (floor 6)" "$out" "$rc"
verdict "restore_evidence: the floor gate printed its own verdict" 0 "check-test-floors" "$out" "$rc"
for i in 1 2 3 4 5 6; do
  out="$(ev_run "missing-$i")"; rc=$?
  verdict "restore_evidence is red, naming the test, when test $i has no PASS line" 1 "$(printf 'TestRestoreDrill_%s_' "$i")" "$out" "$rc" "EVIDENCE-DONE"
done
out="$(ev_run onectl)"; rc=$?
verdict "restore_evidence is red when only one negative control ran" 1 "negative control run(s) were made, want exactly two" "$out" "$rc" "EVIDENCE-DONE"
out="$(ev_run noctl)"; rc=$?
verdict "restore_evidence is red when a control printed no CONTROL line (the run did not see the wrong key detected)" 1 "printed 1 CONTROL line" "$out" "$rc" "EVIDENCE-DONE"
out="$(ev_run nofloor)"; rc=$?
verdict "restore_evidence is red when tests/floors-harness.txt has no line for the scope" 1 "has no line" "$out" "$rc" "EVIDENCE-DONE"

# ── restore_secret_leak ──
leak_run() { # case: clean | pepper-in-service | age-in-stage | few
  W="$T/l-$1"; rm -rf "$W"; mkdir -p "$W/restore/secrets-b" "$W/restore/offline"
  printf 'pepper-of-the-run' > "$W/restore/secrets-b/m1.pepper"; printf 'queue-key-of-the-run' > "$W/restore/secrets-b/m1.queue-key"
  printf 'unsub-of-the-run' > "$W/restore/secrets-b/platform.unsubscribe-secret"; printf 'm1key-of-the-run' > "$W/restore/secrets-b/platform.m1-key-secret"
  printf 'AGE-SECRET-KEY-1%s\n' "$(printf 'Q%.0s' $(seq 1 58))" > "$W/restore/offline/age.key"; printf 'AGE-SECRET-KEY-1%s\n' "$(printf 'P%.0s' $(seq 1 58))" > "$W/restore/offline/other.key"
  [ "$1" != few ] || rm -f "$W/restore/secrets-b/m1.queue-key" "$W/restore/secrets-b/platform.unsubscribe-secret" "$W/restore/secrets-b/platform.m1-key-secret"
  echo "a clean line of the dump" > "$W/restore-dump.log"
  ( . "$T/env.sh"; WORK="$W"; . "$HERE/stage.sh"; RS="$W/restore"
    DC() { if [ "$1" = logs ]; then echo "log of $3"; [ "$STUB" = pepper-in-service ] && [ "$3" = m2 ] && echo "boot with pepper-of-the-run"; return 0; fi; return 1; }
    STUB="$1"
    [ "$1" != age-in-stage ] || cat "$W/restore/offline/age.key" >> "$W/restore-dump.log"
    restore_secret_leak; echo "LEAK-DONE" ) 2>&1
}
out="$(leak_run clean)"; rc=$?
verdict "restore_secret_leak: clean logs are green and it says how many secrets and logs it read" 0 "none of the 6 secrets" "$out" "$rc"
out="$(leak_run pepper-in-service)"; rc=$?
verdict "restore_secret_leak: red, naming the log, when the pepper is in a service's log" 1 "appears in rsleak-m2.log" "$out" "$rc" "boot with"
out="$(leak_run age-in-stage)"; rc=$?
verdict "restore_secret_leak: red when the age private key is in the stage's own log" 1 "appears in restore-dump.log" "$out" "$rc" "AGE-SECRET-KEY-1QQQ"
out="$(leak_run few)"; rc=$?
verdict "restore_secret_leak: red when it knows too few secrets to look for (a scan of almost nothing)" 1 "known to the leak scan" "$out" "$rc"


# ── restore_hold: the held job is held by what is READ BACK, never by a timer ──
hold_run() { # case: good | finished | none | completing | noopen | notexited | waitfails
  W="$T/h-$1"; rm -rf "$W"; mkdir -p "$W/restore/records"
  ( . "$T/env.sh"; WORK="$W"; . "$HERE/stage.sh"; RS="$W/restore"; RS_HELD_ROWS=8000; JOBS_API_A="http://jobs-a:8080"; STUB="$1"
    sleep() { :; }
    jobs_fact() { printf '%s\n' "$JOBS_OUT" | grep -m1 "^{\"fact\":\"$1\"" || true; }
    jobs_get() { printf '%s' "$1" | sed -n "s/.*\"$2\":\"\{0,1\}\([^\",}]*\).*/\1/p" | head -1; }
    jobs_need() { [ "$JOBS_RC" = 0 ] || die "$1"; }
    jobs_cid() { echo "cid-$1"; }
    jobs_scn() {
      echo "SCN $1" >> "$WORK/calls.log"; JOBS_RC=0; JOBS_ERR=""; JOBS_OUT=""
      case "$1" in
        setup) JOBS_OUT='{"fact":"created","user":"user-held","job":"job-held","pending":7993}';;
        wait) [ "$STUB" != waitfails ] || { JOBS_RC=1; JOBS_ERR="waited 180 s"; };;
        state) case "$STUB" in
                 finished)   JOBS_OUT='{"fact":"state","status":"running","results_module":7993,"pending":7993}';;
                 none)       JOBS_OUT='{"fact":"state","status":"running","results_module":0,"pending":7993}';;
                 completing) JOBS_OUT='{"fact":"state","status":"completing","results_module":400,"pending":7993}';;
                 *)          JOBS_OUT='{"fact":"state","status":"running","results_module":412,"pending":7993}';;
               esac;;
      esac
      return 0
    }
    DC() { echo "DC $*" >> "$WORK/calls.log"; return 0; }
    docker() { case "$1" in inspect) [ "$STUB" = notexited ] && echo running || echo exited;; esac; }
    psql_su() { [ "$STUB" = noopen ] && echo 0 || echo 3; }
    restore_hold; echo "HOLD-DONE" ) 2>&1
}
out="$(hold_run good)"; rc=$?
verdict "restore_hold: a job with some results recorded and not all is held, and the evidence line says how many" 0 "the held job is running with 412 of 7993 results recorded, module 1 holds 3 unfinished job(s)" "$out" "$rc"
verdict "restore_hold: the order is setup, the wait for a first result, ONE stop command naming both module 1 and the platform instance, then the read-back" 0 "SCN setup SCN wait DC stop -t 10 m1j jobs-a SCN state" "$(tr '\n' ' ' < "$T/h-good/calls.log" | sed 's/ $//')" 0
verdict "restore_hold: no timer decides: the stage has no sleep between the first result and the stop" 0 "0" "$(sed -n '/^restore_hold()/,/^}/p' "$HERE/stage.sh" | sed -n '/jobs_scn wait/,/DC stop/p' | grep -c 'sleep')" 0
out="$(hold_run finished)"; rc=$?
verdict "restore_hold is red when module 1 settled the whole list before the stop (results equal rows)" 1 "the stop did not land in the middle of the job" "$out" "$rc" "HOLD-DONE"
out="$(hold_run none)"; rc=$?
verdict "restore_hold is red when nothing was recorded" 1 "the stop did not land in the middle of the job" "$out" "$rc" "HOLD-DONE"
out="$(hold_run completing)"; rc=$?
verdict "restore_hold is red when the job is not running any more, whatever the counts" 1 "want running" "$out" "$rc" "HOLD-DONE"
out="$(hold_run noopen)"; rc=$?
verdict "restore_hold is red when module 1 itself holds no unfinished job (the queue key would prove nothing)" 1 "module 1 holds no unfinished job" "$out" "$rc" "HOLD-DONE"
out="$(hold_run notexited)"; rc=$?
verdict "restore_hold is red when a container is still running after the stop" 1 "40 s after the stop" "$out" "$rc" "HOLD-DONE"
out="$(hold_run waitfails)"; rc=$?
verdict "restore_hold is red, naming the cause, when the job never reached running with a result" 1 "did not reach running with a result recorded" "$out" "$rc" "HOLD-DONE"
verdict "consistency: the held list is long enough that module 1 cannot finish it before the stop and short enough for the pinned module 1 (8000, at most 10000)" 0 "ok" "$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; [ "$RS_HELD_ROWS" -ge 5000 ] && [ "$RS_HELD_ROWS" -le 10000 ] && echo ok || echo "RS_HELD_ROWS=$RS_HELD_ROWS" )" 0
verdict "consistency: test 1 runs before the held job is made and the scenario is written both before and after" 0 "scenario1 test1 hold scenario2" "$(awk '/^restore_state\(\)/ {f=1} f && /^  rs_scenario_write/ {n++; if (n==1) printf "scenario1 "; else printf "scenario2 "} f && /rs_test .\^TestRestoreDrill_1_Seed/ {printf "test1 "} f && /^  restore_hold$/ {printf "hold "} f && /^}/ {exit}' "$HERE/stage.sh" | sed 's/ $//')" 0
# ── consistency ──
keys_required="$(awk -F'|' '!/^#/ && NF >= 4 && $3 == "yes" {print $1}' "$ROOT/deploy/backup/keys.list" | sort | tr '\n' ' ')"
keys_stage="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; printf '%s\n' "${RS_KEYS[@]}" | sort | tr '\n' ' ' )"
verdict "consistency: RS_KEYS is exactly the required items of deploy/backup/keys.list" 0 "$keys_required" "$keys_stage" 0
tests_go="$(grep -ho '^func \(TestRestoreDrill_[A-Za-z0-9_]*\)(t \*testing.T)' "$HARNESS"/restore_drill_test.go | sed 's/^func \(.*\)(t \*testing.T)$/\1/' | sort | tr '\n' ' ')"
tests_stage="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; printf '%s\n' "${RS_TESTS[@]}" | sort | tr '\n' ' ' )"
verdict "consistency: RS_TESTS is exactly the TestRestoreDrill functions of the Go file" 0 "$tests_go" "$tests_stage" 0
verdict "consistency: the Go file declares six tests" 0 "6" "$(printf '%s' "$tests_go" | wc -w | tr -d ' ')" 0
for i in 1 2 3 4 5 6; do
  verdict "consistency: the stage runs test $i by name" 0 "TestRestoreDrill_${i}_" "$(grep -o "TestRestoreDrill_${i}_" "$HERE/stage.sh" | head -1)" 0
done
floorN="$(sed -n 's/^# scope|restore|\([0-9][0-9]*\)$/\1/p' "$ROOT/tests/floors-harness.txt")"
verdict "consistency: the floor in tests/floors-harness.txt equals the number of tests" 0 "$(printf '%s' "$tests_go" | wc -w | tr -d ' ')" "$floorN" 0
verdict "consistency: the full run's floor line is still there and does not name the scope's package twice" 0 "1" "$(grep -c '^go|' "$ROOT/tests/floors-harness.txt")" 0
for f in "$HARNESS"/restore_drill_test.go "$HARNESS"/restore_helpers_test.go; do
  verdict "consistency: $(basename "$f") is behind both tags" 0 "//go:build harness && restore" "$(head -1 "$f")" 0
done
OV="$HARNESS/docker-compose.restore.yml"
verdict "consistency: the overlay publishes no port" 0 "0" "$(grep -c '^[[:space:]]*ports:' "$OV")" 0
pgimg="$(grep -m1 'image: supabase/postgres' "$HARNESS/docker-compose.yml" | sed 's/^[[:space:]]*image: //')"
verdict "consistency: the toolbox is the database's image, by the same digest" 0 "$pgimg" "$(grep 'image: supabase/postgres' "$OV" | sed 's/^[[:space:]]*image: //')" 0
used="$(grep -o 'H_RESTORE_[A-Z0-9_]*' "$OV" | sort -u | tr '\n' ' ')"
exported="$(sed -n '/^restore_use_secrets()/,/^}/p' "$HERE/stage.sh" | grep -o 'H_RESTORE_[A-Z0-9_]*' | sort -u | tr '\n' ' ')"
verdict "consistency: every H_RESTORE_ variable the overlay reads is one restore_use_secrets exports" 0 "$used" "$exported" 0
for s in m1j jobs-a jobs-b jobscenario; do
  verdict "consistency: the overlay's service $s is defined in the jobs overlay" 0 "  $s:" "$(grep -m1 "^  $s:" "$HARNESS/docker-compose.jobs.yml")" 0
done
for s in m2 m3 harness-tests; do
  verdict "consistency: the overlay's service $s is defined in the base compose file" 0 "  $s:" "$(grep -m1 "^  $s:" "$HARNESS/docker-compose.yml")" 0
done
RUN="$HARNESS/run.sh"
verdict "consistency: run.sh allows the scope (a test of its own in front of the case line, so the line the other stages' selftests read is untouched)" 0 '[ "$SCOPE" = restore ] ||' "$(grep -m1 'case "\$SCOPE" in full' "$RUN" | grep -o '\[ "\$SCOPE" = restore \] ||')" 0
verdict "consistency: run.sh sources the stage" 0 'restore/stage.sh' "$(grep -m1 '^\. "\$HERE/restore/stage.sh"' "$RUN")" 0
verdict "consistency: run.sh calls restore_mint only under its guard" 0 '[ "$RESTORE_ON" = 1 ] && restore_mint' "$(grep -o '\[ "\$RESTORE_ON" = 1 \] && restore_mint' "$RUN" | head -1)" 0
verdict "consistency: run.sh runs the scope only for H_SCOPE=restore" 0 '[ "$SCOPE" = restore ] && restore_scope_run' "$(grep -o '\[ "\$SCOPE" = restore \] && restore_scope_run' "$RUN" | head -1)" 0
verdict "consistency: RESTORE_ON is 1 under the scope and nowhere else" 0 'restore) RESTORE_ON=1' "$(grep -o 'restore) RESTORE_ON=1' "$RUN" | head -1)" 0 "FULL_INCLUDES=\"m2worker m1node restore"
verdict "consistency: the compose command line of run.sh reads the overlay's files" 0 'RESTORE_DC[@]' "$(grep -m1 '^DC()' "$RUN" | grep -o 'RESTORE_DC\[@\]' | head -1)" 0
verdict "consistency: the senders' scope run is not started for this scope (its switch is turned off on a line of its own, before the line that runs it)" 0 '[ "$SCOPE" = restore ] && SJ_ON=0' "$(grep -o '\[ "\$SCOPE" = restore \] && SJ_ON=0' "$RUN" | head -1)" 0
verdict "consistency: FULL_INCLUDES does not name the scope" 0 "no" "$(grep -m1 '^FULL_INCLUDES=' "$RUN" | grep -q restore && echo yes || echo no)" 0
bo="$(grep -m1 '^  restore) *BUILD_ONLY=' "$RUN" | sed 's/^[^"]*"\([^"]*\)".*/\1/')"
for s in migrate-platform migrate-m1 migrate-m2 migrate-m3 m1j jobsdns m2 m2-worker m3 m3-worker m3-worker-2 m3-worker-3 smtp-ctl m3dns jobs-a; do
  verdict "consistency: the scope builds $s" 0 " $s " " $bo " 0
done
verdict "consistency: the toolbox is never built (it is the database's image)" 0 "no" "$(printf ' %s ' "$bo" | grep -q ' restore-tools ' && echo yes || echo no)" 0
verdict "consistency: the harness workflow offers the scope" 0 "- restore" "$(grep -m1 '^          - restore$' "$ROOT/.github/workflows/harness.yml" | sed 's/^ *//')" 0
GA="$ROOT/.github/workflows/gates.yml"
for st in tests/harness/restore/stage-selftest.sh deploy/backup/prune-selftest.sh deploy/backup/verify-manifest-selftest.sh deploy/backup/keys-selftest.sh deploy/backup/restore-selftest.sh deploy/backup/dump-selftest.sh; do
  verdict "consistency: the gates workflow runs $st" 0 "$st" "$(grep -o "$st" "$GA" | head -1)" 0
done
for fn in jobs_infra jobs_scn jobs_fact jobs_get jobs_need jobs_wait_terminal jobs_verify jobs_up sj_infra sj_setup sj_verify sj_m3_workers m2w_outage_worker; do
  verdict "consistency: the borrowed function $fn exists in a stage the scope sources before its own" 0 "$fn()" "$(grep -h -m1 "^$fn()" "$HARNESS"/jobs/stage.sh "$HARNESS"/jobs/send-stage.sh "$HARNESS"/m2worker/stage.sh | head -1 | sed 's/ *{.*//')" 0
done
verdict "consistency: psql_su, used by the stage, is run.sh's own" 0 "psql_su()" "$(grep -m1 '^psql_su()' "$RUN" | sed 's/ *{.*//')" 0
for s in dump.sh restore.sh export-keys.sh import-keys.sh restore-pre.sql restore-post.sql manifest.sql verify-manifest.sh prune.sh lib.sh dump-pipe.sh; do
  verdict "consistency: the backup file $s the stage runs exists" 0 "exists" "$([ -f "$ROOT/deploy/backup/$s" ] && echo exists || echo missing)" 0
done
# every label the stage requires PASS for is one restore.sh writes into its table
for lbl in "ledger rows" "ledger hash (sha256 of every row)" "balances hash (every user's balance)" "every comparable fact of the manifest" "user triggers enabled" "foreign keys validated" "users without a login (auth.users)"; do
  verdict "consistency: restore.sh prints the table row '$lbl'" 0 "$lbl" "$(grep -F -m1 "\"$lbl\"" "$ROOT/deploy/backup/restore.sh" | grep -o "\"$lbl\"" | head -1 | tr -d '"')" 0
done
verdict "consistency: restore.sh checks the drift views the stage names" 0 "balance_drift reserve_overdrawn" "$(grep -o 'balance_drift reserve_overdrawn' "$ROOT/deploy/backup/restore.sh" | head -1)" 0
labels_stage="$( . "$T/env.sh"; WORK="$T"; . "$HERE/stage.sh"; printf '%s\n' "${RS_TABLE_PASS[@]}" | grep -vc '^platform\.' )"
verdict "consistency: the stage requires PASS for the five non-view rows and the two drift views" 0 "5" "$labels_stage" 0


# ── the MERGED compose configuration (docker compose config needs no daemon): the overlay really replaces what it says it replaces ──
mergecfg() {
  local env="$T/merge.env" v vars
  vars="$(grep -ohE '\$\{H_[A-Z0-9_]+(:\?|:-|\})' "$HARNESS"/docker-compose.yml "$HARNESS"/docker-compose.m2worker.yml "$HARNESS"/docker-compose.jobs.yml "$HARNESS"/docker-compose.sendjobs.yml "$HARNESS"/docker-compose.restore.yml | sed -E 's/^\$\{//; s/(:\?|:-|\})$//' | sort -u)"
  : > "$env"; for v in $vars; do echo "$v=dummy-$v" >> "$env"; done
  printf '%s\n' "H_PLATFORM_DIR=/repo" "H_MODULES_ROOT=/modules" "H_WORK=/work" "H_RESTORE_DIR=/work/restore" "H_RESTORE_BIN=/work/restore/bin" "H_RESTORE_SECRETS_DIR=/work/restore/secrets-x" "H_HOST_UID=1000" "H_HOST_GID=1000" >> "$env"
  docker compose --project-directory "$HARNESS" -f "$HARNESS/docker-compose.yml" -f "$HARNESS/docker-compose.m2worker.yml" --profile m2worker -f "$HARNESS/docker-compose.jobs.yml" --profile jobs -f "$HARNESS/docker-compose.sendjobs.yml" -f "$HARNESS/docker-compose.restore.yml" --profile restore --env-file "$env" --profile probe --profile tests config 2>&1
}
MERGED="$(mergecfg)"; mrc=$?
verdict "merge: docker compose config accepts the five files together" 0 "restore-tools:" "$MERGED" "$mrc"
svc_of() { printf '%s\n' "$MERGED" | awk -v s="  $1:" '$0 == s {f=1; next} f && /^  [a-z0-9-]+:$/ {exit} f'; }
verdict "merge: module 2 mounts the restored master key over the module's own" 0 "source: /work/restore/secrets-x/m2.master-key" "$(svc_of m2 | grep -B1 'target: /secrets/kms/dev-master.key')" 0 "coldmail-send-managed/secrets/dev/kms"
verdict "merge: module 3 mounts the restored master key over the module's own" 0 "source: /work/restore/secrets-x/m3.master-key" "$(svc_of m3 | grep -B1 'target: /secrets/kms/dev-master.key')" 0 "coldmail-send-byo/secrets/dev/kms"
verdict "merge: each Control still has its three certificate mounts (only the key was replaced)" 0 "3" "$(svc_of m3 | grep -c 'target: /secrets/mtls/')" 0
verdict "merge: module 1 reads its pepper and queue key from the restore variables" 0 "TM_PEPPER: dummy-H_RESTORE_M1_PEPPER" "$(svc_of m1j | grep 'TM_PEPPER\|TM_QUEUE_ADDR_KEY')" 0 "dummy-H_M1_PEPPER"
verdict "merge: the platform instance reads the unsubscribe secret from the restore variable, not the senders' scope's" 0 "PLATFORM_UNSUBSCRIBE_SECRET: dummy-H_RESTORE_UNSUBSCRIBE_SECRET" "$(svc_of jobs-a | grep 'PLATFORM_UNSUBSCRIBE_SECRET')" 0 "H_SJ_UNSUBSCRIBE_SECRET"
verdict "merge: ... and the module 1 key secret from the restore variable, not the jobs scope's" 0 "PLATFORM_M1_KEY_SECRET: dummy-H_RESTORE_M1_KEY_SECRET" "$(svc_of jobs-a | grep 'PLATFORM_M1_KEY_SECRET')" 0 "H_JOBS_M1_KEY_SECRET"
verdict "merge: the scenario program derives and signs with the same restore variables" 0 "SENDJOBS_UNSUBSCRIBE_SECRET: dummy-H_RESTORE_UNSUBSCRIBE_SECRET" "$(svc_of jobscenario | grep 'SENDJOBS_UNSUBSCRIBE_SECRET')" 0
verdict "merge: the test container talks to module 1 as m1j and gets the drill's directory" 0 "HARNESS_M1_URL: http://m1j:8080" "$(svc_of harness-tests | grep 'HARNESS_M1_URL\|RESTORE_DIR')" 0
verdict "merge: the sink has the fixed address inside the subnet and outside the dynamic range" 0 "ipv4_address: 10.217.0.200" "$(svc_of smtp-ctl)" 0
verdict "merge: the network keeps its name and stays internal" 0 "internal: true" "$(printf '%s\n' "$MERGED" | sed -n '/^networks:/,/^[a-z]/p')" 0
verdict "merge: no service of the merged configuration publishes a port" 0 "0" "$(printf '%s\n' "$MERGED" | grep -c '^[[:space:]]*ports:')" 0
# the helper can fail
wrong="$( cases=0; ok=0; bad=0; verdict "x" 0 "never printed" "$out" 0 >/dev/null; echo "$bad" )"
verdict "control: the verdict helper reports a wrong expectation as a mismatch" 0 "1" "$wrong" 0

echo
echo "restore stage selftest: $ok of $cases cases as expected, $bad mismatched"
[ "$cases" -ge "$MIN" ] || { echo "restore stage selftest: RED — only $cases cases ran, the minimum is $MIN"; exit 1; }
[ "$bad" -eq 0 ] || exit 1
echo "NOT covered: the real docker compose, go install, age, psql and the stack itself (the harness scope restore)"
