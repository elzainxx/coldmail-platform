#!/usr/bin/env bash
# stage.sh — THE RESTORE DRILL (Phase 8, chunk B3; scope `restore`): the platform, the three modules and one real Postgres are brought up, given a life (users with credits, settled jobs, a stored module 3 credential, an
# unsubscribe, a job still running), BACKED UP with the real deploy/backup scripts, DESTROYED, and brought back from the backup alone, on a fresh database and a fresh secrets directory. SOURCED by tests/harness/run.sh
# (it only defines functions; it runs nothing by itself) and it uses what run.sh and the stages sourced before it define: DC, die, banner, mask, STAGE, WORK, HERE, PLATFORM_DIR, PROJECT_NET, M2, M3, psql_su, the jobs
# stage's helpers (jobs_infra, jobs_scn, jobs_fact, jobs_get, jobs_need, jobs_wait_terminal, jobs_verify, jobs_up), the senders' (sj_infra, sj_setup, sj_verify, sj_m3_workers) and module 2's (m2w_outage_worker).
#
# DORMANT BY DEFAULT. run.sh calls these functions only when RESTORE_ON=1: under H_SCOPE=restore and nowhere else (it is not nameable in FULL_INCLUDES: it destroys its own stack and ends with its own exit). With
# RESTORE_ON=0 nothing here runs, docker-compose.restore.yml is not merged, no secret is minted and no container exists.
#
# THE EXIT CRITERION IT PROVES: "a restore from backup alone passes". Alone means: after the destroy nothing of the old stack is left that the new one could read (no container, no volume, no network, no secrets
# directory, no env-file copy of a key, no module dev key); the new database is a fresh image, its schema comes from the install steps of Docs/install.md, its rows from the dump, its keys from the key bundle, and
# the only things carried across the gap are the backup set and the key bundle (copied to a directory the stack never mounts), the age private key (a file of the drill's own `offline` directory, given to the restore
# script as an operator gives it) and the facts the tests wrote OUTSIDE the stack before the destroy.
#
# THE STAGES (each prints a banner; the run is RED at the first failed assertion, with the logs of every container):
#   R0  mint      (run.sh stage 2) the age binary (built from a pinned release by `go install`), a throwaway age key pair per run, the secrets directory secrets-a (every key file of deploy/backup/keys.list, random, the
#                 values masked), the variables docker-compose.restore.yml reads; the test binary (tags harness and restore) compiled
#   R1  infra     module 1 with its fixture DNS, modules 2 and 3 with their workers and the sinks (the jobs and senders' stages' own functions), the toolbox (the database's own image: psql, pg_dump, pg_restore of the server's version)
#   R2  state     a module 1 job settled, a module 2 send job settled, a module 3 account with a stored credential and a send job settled; test 1; then a module 1 job of RS_HELD_ROWS lines held RUNNING (module 1 and the platform instance stopped in one command as soon as a result is recorded, and the state READ BACK until 0 < results recorded < rows: no timer)
#                 (test 1 is the pepper probe and a real one-click unsubscribe, run before the held job exists)
#   R3  backup    test 2 writes the record OUTSIDE the stack; deploy/backup/dump.sh makes the set; export-keys.sh the bundle; both are copied to the drill's offsite directory and checked there
#   R4  destroy   `docker compose down -v`; nothing of the stack is left (asserted from docker); secrets-a, the backup directory and the modules' own dev master keys are deleted; the env file's copies of the keys are
#                 overwritten with fresh random values
#   R5  restore   a fresh database; the control runs of the restore (a flipped byte, a flipped byte whose checksum was made good again, a wrong private key: each REFUSED before the database is touched, which is read back);
#                 import-keys.sh into secrets-b; restore.sh with the install steps as hooks; the missing logins made again and the foreign key validated; a second restore refused because the target holds data
#   R6  start     the modules and the sinks on the restored keys, WITHOUT the platform: test 3 (the restored database equals the record; the drift views are empty; the consent holds; the pepper joins the stored hashes; a
#                 stored module 3 credential decrypts) and test 4 (a new message of the OLD module 2 and module 3 accounts reaches the sink)
#   R7  resume    the platform starts; the job that was running resumes and ends; the scenario program's verify holds for it; test 6; a NEW module 2 send job is made and verified
#   R8  controls  module 3 is started with a WRONG master key and module 1 with a WRONG pepper: test 5 requires the helpers that said yes in R6 to say no; the right keys are put back
#   R9  evidence  every test has a PASS line; the floor; no secret of this run in any log; exposure
#
# Nothing here prints a credential: no `set -x`, no environment dump; the age private key is masked at once and lives in one file (mode 600).

RS_AGE_VERSION="v1.2.1"   # filippo.io/age: built from this tag on the runner (the Go module proxy and the checksum database vouch for the source)
RS_HELD_ROWS="${RS_HELD_ROWS:-8000}"   # at most about 10000: module 1 at the pinned commit has a slow-claim hazard near 100000 lines (the jobs scope's J8 looks at that)
RS_TESTS=(
  TestRestoreDrill_1_Seed
  TestRestoreDrill_2_Record
  TestRestoreDrill_3_RestoredStateEqualsTheBackup
  TestRestoreDrill_4_RestoredCredentialsStillWork
  TestRestoreDrill_5_WrongKeysAreDetected
  TestRestoreDrill_6_ResumedJobClosedItsBooks
)
# the key files the drill makes and the stack reads: exactly the REQUIRED items of deploy/backup/keys.list (the selftest holds the two lists equal)
RS_KEYS=(m1.pepper m1.queue-key m2.master-key m2.credential-key-id m3.master-key m3.credential-key-id platform.unsubscribe-secret platform.m1-key-secret platform.m1-key-version)
# the lines of the restore's own table that must read PASS (the selftest holds them equal to what restore.sh prints)
RS_TABLE_PASS=("ledger rows" "ledger hash (sha256 of every row)" "balances hash (every user's balance)" "platform.balance_drift" "platform.reserve_overdrawn" "every comparable fact of the manifest" "user triggers enabled")
RS=""; RS_CID=""; RS_PSQL=""; RS_PGR=""; RS_SET=""
RS_M1_USER=""; RS_M1_JOB=""; RS_M2_USER=""; RS_M2_JOB=""; RS_M3_USER=""; RS_M3_JOB=""; RS_HELD_USER=""; RS_HELD_JOB=""
RS_SECRETS_NOW=""
RS_CTL_COUNT=0

# ── the scope's floor: one line of tests/floors-harness.txt, `# scope|restore|N` (a comment to check-test-floors.sh, which reads the full run's package floor) ────────────────────────────────────────────────────────
rs_floor() {
  local n
  n="$(tr -d '\r' < "$PLATFORM_DIR/tests/floors-harness.txt" | sed -n 's/^# scope|restore|\([0-9][0-9]*\)$/\1/p' | head -1)"
  if [ -z "$n" ] || [ "$n" -lt 1 ]; then echo "tests/floors-harness.txt has no line '# scope|restore|N' with N >= 1: the restore scope has no floor" >&2; return 1; fi
  echo "$n"
}

# ── helpers ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# rs_uid_of <module checkout>: the uid its Control container runs as (read from the module's own Dockerfile, as the module's own-secrets.sh does)
rs_uid_of() { sed -n 's/.*adduser -D -u \([0-9]\{1,\}\) control.*/\1/p' "$1/services/control/Dockerfile" | head -1; }

# rs_give <file> <uid>: mode 640, owned by <uid>, group the host's: the module's Control reads it, the host user (in the group) can still read it to export it into the bundle. Nobody else can.
rs_give() {
  local f="$1" uid="$2" gid; gid="$(id -g)"
  case "$uid" in ''|*[!0-9]*) die "no uid for the Control of the module whose key $f is: its Dockerfile has no 'adduser -D -u N control'";; esac
  chmod 640 "$f" || die "cannot chmod $f"
  if [ "$(id -u)" = 0 ]; then chown "$uid:$gid" "$f" || die "cannot chown $f"
  elif command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then sudo -n chown "$uid:$gid" "$f" || die "cannot chown $f to the Control's uid"
  else docker run --rm -v "$(dirname "$f"):/s" alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf chown "$uid:$gid" "/s/$(basename "$f")" || die "cannot chown $f to the Control's uid"; fi
}

# rs_flip <file>: change ONE byte in the middle of the file (to a different value)
rs_flip() {
  local f="$1" size mid b new
  size="$(wc -c < "$f")"; mid=$((size / 2))
  b="$(dd if="$f" bs=1 skip="$mid" count=1 2>/dev/null | od -An -tx1 | tr -d ' \n')"
  new="$([ "$b" = 41 ] && echo 42 || echo 41)"
  printf "\\x$new" | dd of="$f" bs=1 seek="$mid" conv=notrunc 2>/dev/null
}

# restore_use_secrets <dir>: points the stack's key variables (docker-compose.restore.yml) at a secrets directory, exported so that every later `docker compose` reads them
restore_use_secrets() {
  local d="$1" f
  for f in "${RS_KEYS[@]}"; do [ -s "$d/$f" ] || die "the secrets directory $d lacks the key file $f"; done
  RS_SECRETS_NOW="$d"
  export H_RESTORE_DIR="$RS" H_RESTORE_BIN="$RS/bin" H_RESTORE_SECRETS_DIR="$d"
  H_RESTORE_M1_PEPPER="$(cat "$d/m1.pepper")"; H_RESTORE_M1_QUEUE_KEY="$(cat "$d/m1.queue-key")"
  H_RESTORE_M2_KEY_ID="$(cat "$d/m2.credential-key-id")"; H_RESTORE_M3_KEY_ID="$(cat "$d/m3.credential-key-id")"
  H_RESTORE_UNSUBSCRIBE_SECRET="$(cat "$d/platform.unsubscribe-secret")"; H_RESTORE_M1_KEY_SECRET="$(cat "$d/platform.m1-key-secret")"; H_RESTORE_M1_KEY_VERSION="$(cat "$d/platform.m1-key-version")"
  export H_RESTORE_M1_PEPPER H_RESTORE_M1_QUEUE_KEY H_RESTORE_M2_KEY_ID H_RESTORE_M3_KEY_ID H_RESTORE_UNSUBSCRIBE_SECRET H_RESTORE_M1_KEY_SECRET H_RESTORE_M1_KEY_VERSION
}

# ── R0: stage 2 ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# restore_mint: called by run.sh right after the other scopes' secrets are minted (it reuses module 1's pepper and queue key, and the unsubscribe and key-derivation secrets of the senders' and jobs' overlays, as the key
# FILES of secrets-a: the same values the first stack runs on), BEFORE the build, because docker-compose.restore.yml needs its variables on every `docker compose` call.
restore_mint() {
  RS="$WORK/restore"
  ( umask 077; mkdir -p "$RS/bin" "$RS/offline" "$RS/secrets-a" "$RS/keys-out" "$RS/hooks" ) || die "cannot create the drill's directory $RS"
  mkdir -p "$RS/records" "$RS/backups" "$RS/tmp" "$RS/offsite" "$RS/restore-in" && chmod 755 "$RS" "$RS/bin" "$RS/records" "$RS/backups" "$RS/tmp" "$RS/offsite" "$RS/restore-in" || die "cannot create the drill's directories"
  chmod 700 "$RS/offline" "$RS/secrets-a" "$RS/keys-out" "$RS/hooks"
  [ -n "${M1_PEPPER:-}" ] && [ -n "${M1_QUEUE_KEY:-}" ] && [ -n "${JOBS_M1K:-}" ] && [ -n "${SJ_UNSUB:-}" ] || die "the secrets of stage 2 are not set: restore_mint runs after jobs_mint and sj_mint"
  # the age binary and a key pair of this run's own: the private key is the drill's `offline` key and is given to the restore script only when it asks
  ( cd "$RS" && GOBIN="$RS/bin" CGO_ENABLED=0 GOTOOLCHAIN=local go install "filippo.io/age/cmd/age@$RS_AGE_VERSION" "filippo.io/age/cmd/age-keygen@$RS_AGE_VERSION" ) > "$WORK/restore-age-install.log" 2>&1 || { tail -20 "$WORK/restore-age-install.log" | sed 's/^/     | /'; die "could not build age $RS_AGE_VERSION with go install (needs the Go module proxy)"; }
  [ -x "$RS/bin/age" ] && [ -x "$RS/bin/age-keygen" ] || die "go install left no age and age-keygen in $RS/bin"
  "$RS/bin/age-keygen" -o "$RS/offline/age.key" > /dev/null 2> "$WORK/restore-keygen.log" || die "age-keygen failed"
  "$RS/bin/age-keygen" -y "$RS/offline/age.key" > "$RS/offline/age.pub" 2>/dev/null || die "age-keygen -y failed"
  chmod 600 "$RS/offline/age.key"; mask "$(grep -m1 '^AGE-SECRET-KEY-' "$RS/offline/age.key")"
  [ "$(wc -c < "$RS/offline/age.pub")" -gt 40 ] || die "the age public key is not a key"
  "$RS/bin/age-keygen" -o "$RS/offline/other.key" > /dev/null 2>&1 && chmod 600 "$RS/offline/other.key" && mask "$(grep -m1 '^AGE-SECRET-KEY-' "$RS/offline/other.key")"   # a second pair: the wrong private key of a control
  # secrets-a: one file per key of deploy/backup/keys.list, the bytes the stack runs on (printf '%s': no trailing newline, so that a file's content is exactly the variable's value)
  printf '%s' "$M1_PEPPER" > "$RS/secrets-a/m1.pepper"
  printf '%s' "$M1_QUEUE_KEY" > "$RS/secrets-a/m1.queue-key"
  openssl rand -out "$RS/secrets-a/m2.master-key" 32; openssl rand -out "$RS/secrets-a/m3.master-key" 32
  printf '%s' "cred-dek-v1" > "$RS/secrets-a/m2.credential-key-id"; printf '%s' "cred-dek-v1" > "$RS/secrets-a/m3.credential-key-id"   # the label docker-compose.yml gives both Controls
  printf '%s' "$SJ_UNSUB" > "$RS/secrets-a/platform.unsubscribe-secret"
  printf '%s' "$JOBS_M1K" > "$RS/secrets-a/platform.m1-key-secret"; printf '%s' "1" > "$RS/secrets-a/platform.m1-key-version"
  chmod 600 "$RS/secrets-a"/*
  [ "$(wc -c < "$RS/secrets-a/m2.master-key")" = 32 ] && [ "$(wc -c < "$RS/secrets-a/m3.master-key")" = 32 ] || die "a master key is not 32 bytes"
  [ "$(cmp -s "$RS/secrets-a/m2.master-key" "$RS/secrets-a/m3.master-key" && echo same)" != same ] || die "the two master keys are the same bytes"
  rs_give "$RS/secrets-a/m2.master-key" "$(rs_uid_of "$M2")"; rs_give "$RS/secrets-a/m3.master-key" "$(rs_uid_of "$M3")"
  restore_use_secrets "$RS/secrets-a"
  # the test binary: the full harness' tests plus the drill's, selected by name at run time
  ( cd "$PLATFORM_DIR" && CGO_ENABLED=0 GOTOOLCHAIN=local go test -tags "harness restore" -c -o "$WORK/out/harness.test" ./tests/harness ) || die "the harness test binary (tags: harness restore) did not compile"
  echo "  minted for the restore scope: age $RS_AGE_VERSION and a key pair (the private key in $RS/offline, mode 600, masked), the secrets directory secrets-a (${#RS_KEYS[@]} key files: the pepper, the queue key, two master keys at the Controls' uid, two key labels, the unsubscribe secret and the module 1 key secret and version) — none printed"
}

restore_tools_up() {
  DC up -d --no-deps --wait --wait-timeout 120 restore-tools > "$WORK/restore-tools-up.log" 2>&1 || { sed 's/^/     | /' "$WORK/restore-tools-up.log" | tail -20; die "the toolbox (service restore-tools: the database's image with its client tools) did not start"; }
  RS_CID="$(DC ps -q restore-tools | head -1)"; [ -n "$RS_CID" ] || die "the toolbox has no container id"
  local t
  for t in psql pg_dump pg_restore age bash sha256sum; do docker exec "$RS_CID" sh -c "command -v $t" > /dev/null 2>&1 || die "the toolbox has no '$t' on its PATH"; done
  [ "$(docker exec "$RS_CID" psql -X -A -t -c 'select 1' 2>/dev/null)" = 1 ] || die "the toolbox cannot connect to the database as postgres (its libpq variables are in docker-compose.restore.yml)"
  local pv sv
  pv="$(docker exec "$RS_CID" pg_dump --version | sed -n 's/^pg_dump (PostgreSQL) \([0-9]*\).*/\1/p')"; sv="$(docker exec "$RS_CID" psql -X -A -t -c "select current_setting('server_version_num')::int / 10000")"
  [ -n "$pv" ] && [ "$pv" = "$sv" ] || die "the toolbox's pg_dump is version '$pv' and the server is '$sv': they must match"
  RS_PSQL="docker exec -i $RS_CID psql"; RS_PGR="docker exec -i $RS_CID pg_restore"
  echo "  the toolbox $(printf '%s' "$RS_CID" | cut -c1-12): psql, pg_dump and pg_restore $pv, age and bash; connected as postgres on the private network"
}

# ── R1 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
restore_infra() {
  STAGE=restore-infra; banner R1 "module 1 with its fixture DNS, modules 2 and 3 with their workers and the sinks, the platform instance, the toolbox"
  jobs_infra
  sj_infra
  restore_tools_up
}

# rs_test <regex> <log name> [extra docker compose run arguments]: one invocation of the test binary for the tests the regex selects; prints the evidence lines, and the whole output when it fails
rs_test() {
  local re="$1" log="$2" rc; shift 2
  DC run --rm -T "$@" harness-tests -test.v -test.count=1 -test.timeout=25m -test.run "$re" > "$WORK/$log" 2>&1; rc=$?
  grep -E ' (COMPARE|RECORDED|SEED|CONTROL) |^--- (PASS|FAIL): |^(ok|FAIL|PASS)' "$WORK/$log" | sed 's/^[[:space:]]*[a-z_]*_test.go:[0-9]*: /  | /; t; s/^/  | /'
  if [ "$rc" != 0 ]; then
    echo "  ---- the whole output of the failed test run ($log) ----"; sed 's/^/  | /' "$WORK/$log" | tail -150
    die "the tests $re failed (exit $rc): the lines above say what was compared and what differed"
  fi
}

# ── R2 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
restore_state() {
  STAGE=restore-state; banner R2 "a life for the stack: settled jobs of the three modules, a module 3 credential, a module 1 job still running"
  local f
  jobs_scn setup --api "$JOBS_API_A" --rows 40 --bad 2 --dup 2; jobs_need "R2 the module 1 job"
  f="$(jobs_fact created)"; RS_M1_JOB="$(jobs_get "$f" job)"; RS_M1_USER="$(jobs_get "$f" user)"
  [ -n "$RS_M1_JOB" ] && [ -n "$RS_M1_USER" ] || die "R2: the module 1 job has no job or user in its 'created' fact: $f"
  jobs_wait_terminal "$RS_M1_JOB" 300; jobs_verify "R2 module 1" "$RS_M1_JOB"
  sj_setup m2 restore-m2 500 "$SJ_TEXT_GENERATED"
  f="$(jobs_fact created)"; RS_M2_JOB="$JOB"; RS_M2_USER="$(jobs_get "$f" user)"
  [ -n "$RS_M2_USER" ] || die "R2: the module 2 job has no user in its 'created' fact: $f"
  jobs_wait_terminal "$RS_M2_JOB" 300; sj_verify "R2 module 2" "$RS_M2_JOB" normal
  sj_setup m3 restore-m3 500 "$SJ_TEXT_GENERATED"
  f="$(jobs_fact created)"; RS_M3_JOB="$JOB"; RS_M3_USER="$(jobs_get "$f" user)"
  [ -n "$RS_M3_USER" ] || die "R2: the module 3 job has no user in its 'created' fact: $f"
  jobs_wait_terminal "$RS_M3_JOB" 300; sj_verify "R2 module 3" "$RS_M3_JOB" normal
  echo "  settled: module 1 job $RS_M1_JOB, module 2 job $RS_M2_JOB, module 3 job $RS_M3_JOB (the account of module 3 holds a stored credential)"
  # the facts of the scenario so far (the held job's two are empty until it exists): test 1 reads only the module 2 user
  rs_scenario_write
  # test 1 BEFORE the held job exists: the probe and the unsubscribe need module 1 and the platform instance running, and nothing may run alongside a job that is being held
  rs_test '^TestRestoreDrill_1_Seed$' restore-t1.log -e "RESTORE_SECRETS_DIR=$RS/secrets-a"
  restore_hold
  rs_scenario_write
  echo "  the held job $RS_HELD_JOB is held; the facts of the scenario are in $RS/records/scenario.json"
}

# rs_scenario_write: the users and jobs the tests compare, written where the tests read them (outside every volume of the stack)
rs_scenario_write() {
  printf '{\n  "m1_user": "%s",\n  "m1_job": "%s",\n  "m2_user": "%s",\n  "m2_job": "%s",\n  "m3_user": "%s",\n  "m3_job": "%s",\n  "held_user": "%s",\n  "held_job": "%s"\n}\n' \
    "$RS_M1_USER" "$RS_M1_JOB" "$RS_M2_USER" "$RS_M2_JOB" "$RS_M3_USER" "$RS_M3_JOB" "$RS_HELD_USER" "$RS_HELD_JOB" > "$RS/records/scenario.json" || die "cannot write $RS/records/scenario.json"
}

# restore_hold: a module 1 job that is RUNNING, with some of its results recorded and some not, and everything stopped so that it stays so. Deterministic: the list is long enough that module 1 cannot settle it between the
# moment the engine has recorded its first result and the moment both are stopped (the jobs scope's J4 does the same with 1500 lines and the stop of module 1 alone; here the engine is stopped in the same command, so what
# the platform has recorded is frozen as well), and the state is READ BACK after the stop, polling until 0 < results recorded < rows to do: there is no timer, and a hold that landed at the end is red, never a vacuous green.
restore_hold() {
  local f job user st i c r0 keep open
  jobs_scn setup --api "$JOBS_API_A" --rows "$RS_HELD_ROWS" --bad 4 --dup 3; jobs_need "R2 the held module 1 job"
  f="$(jobs_fact created)"; job="$(jobs_get "$f" job)"; user="$(jobs_get "$f" user)"
  [ -n "$job" ] && [ -n "$user" ] || die "R2: the held job has no job or user in its 'created' fact: $f"
  RS_HELD_JOB="$job"; RS_HELD_USER="$user"
  JOBS_QUIET=1 jobs_scn wait --job "$job" --until running --min-results 1 --timeout 180 --poll-ms 50
  [ "$JOBS_RC" = 0 ] || { cat "$WORK/jobs-scn-last.txt"; die "R2: the held job did not reach running with a result recorded: $(printf '%s' "$JOBS_ERR" | tail -2 | tr '\n' ' ')"; }
  # the very next thing: module 1 AND the platform instance, in one command (compose stops them side by side), module 1 first in the log of what follows
  DC stop -t 10 m1j jobs-a > "$WORK/restore-hold-stop.log" 2>&1 || { sed 's/^/     | /' "$WORK/restore-hold-stop.log" | tail -10; die "R2: could not stop module 1 and the platform instance"; }
  for svc in m1j jobs-a; do
    i=0; st=""; while [ "$i" -lt 40 ]; do st="$(docker inspect -f '{{.State.Status}}' "$(jobs_cid "$svc")" 2>/dev/null)"; [ "$st" = exited ] && break; i=$((i+1)); sleep 1; done
    [ "$st" = exited ] || die "R2: $svc is '$st' 40 s after the stop"
  done
  # read back, nothing moves any more: the job is running, the platform recorded some of module 1's answers and not all, and module 1 itself still holds an unfinished job
  i=0; c=1
  while [ "$i" -lt 10 ]; do
    JOBS_QUIET=1 jobs_scn state --job "$job"; jobs_need "R2: the held job's state after the stop"
    f="$(jobs_fact state)"; r0="$(jobs_get "$f" results_module)"; keep="$(jobs_get "$f" pending)"; st="$(jobs_get "$f" status)"
    [ "$r0" -ge 1 ] 2>/dev/null && [ "$r0" -lt "$keep" ] 2>/dev/null && { c=0; break; }
    i=$((i+1)); sleep 1
  done
  [ "$c" = 0 ] || die "R2: after the stop the held job has $r0 of $keep results recorded (status '$st'): the stop did not land in the middle of the job (module 1 finished first: a longer list, RS_HELD_ROWS, now $RS_HELD_ROWS, at most about 10000). State: $(printf '%s' "$f" | cut -c1-300)"
  [ "$st" = running ] || die "R2: the held job is '$st' after the stop, want running: $(printf '%s' "$f" | cut -c1-300)"
  open="$(psql_su "select count(*) from verify.jobs where status in ('submitted','running') and settled_count < total_count")"
  [ "${open:-0}" -ge 1 ] 2>/dev/null || die "R2: module 1 holds no unfinished job after the stop ($open): it settled the whole list before it was stopped, so the queue key and the leased items are not part of what the drill restores (a longer list, RS_HELD_ROWS)"
  echo "  module 1 and the platform instance are stopped: the held job is running with $r0 of $keep results recorded, module 1 holds $open unfinished job(s), and nothing writes to the database any more"
}

# ── R3 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
restore_backup() {
  STAGE=restore-backup; banner R3 "the record outside the stack; deploy/backup/dump.sh; export-keys.sh; both copied off the host"
  local pub rc stamp
  rs_test '^TestRestoreDrill_2_Record$' restore-t2.log -e "RESTORE_SECRETS_DIR=$RS/secrets-a"
  [ -s "$RS/records/before.json" ] || die "R3: test 2 left no record in $RS/records"
  pub="$(cat "$RS/offline/age.pub")"
  # the control of the configuration: a dump without a recipient must refuse, before it connects to anything
  env -u BACKUP_AGE_RECIPIENT -u BACKUP_AGE_RECIPIENT_FILE BACKUP_DIR="$RS/backups" PSQL="$RS_PSQL" AGE="$RS/bin/age" bash "$PLATFORM_DIR/deploy/backup/dump.sh" > "$WORK/restore-dump-norecipient.log" 2>&1; rc=$?
  [ "$rc" = 1 ] && grep -q 'set exactly one of BACKUP_AGE_RECIPIENT' "$WORK/restore-dump-norecipient.log" || { cat "$WORK/restore-dump-norecipient.log"; die "R3: dump.sh with no recipient exited $rc, want 1 'set exactly one of BACKUP_AGE_RECIPIENT'"; }
  # a refused run leaves the marker the alert reads (last_failure, exit=1) and no set
  grep -q '^exit=1$' "$RS/backups/last_failure" && [ "$(ls -A "$RS/backups" | grep -c 'dump\|manifest\|sha256')" = 0 ] || die "R3: the refused dump left a set in $RS/backups, or no last_failure marker with exit=1: $(ls -A "$RS/backups" | tr '\n' ' ')"
  rm -f "$RS/backups/last_failure" "$RS/backups/.lock"
  echo "  control holds: dump.sh without an age recipient exits 1, naming the setting, writes no set and leaves the last_failure marker the alert reads"
  # the real dump
  BACKUP_DIR="$RS/backups" BACKUP_AGE_RECIPIENT="$pub" BACKUP_RELEASE="restore-drill" AGE="$RS/bin/age" PSQL="$RS_PSQL" bash "$PLATFORM_DIR/deploy/backup/dump.sh" > "$WORK/restore-dump.log" 2>&1; rc=$?
  sed 's/^/     | /' "$WORK/restore-dump.log"
  [ "$rc" = 0 ] || die "R3: dump.sh exited $rc"
  RS_SET="$(ls -1 "$RS/backups" | sed -n 's/^\(coldmail-[0-9]\{8\}T[0-9]\{6\}Z\)\.sha256$/\1/p' | sort | tail -1)"
  [ -n "$RS_SET" ] || die "R3: dump.sh left no complete set (no .sha256 file) in $RS/backups"
  for f in "$RS_SET.dump.age" "$RS_SET.manifest.json" "$RS_SET.sha256" last_success; do [ -s "$RS/backups/$f" ] || die "R3: $f is missing or empty after the dump"; done
  grep -q "^name=$RS_SET\$" "$RS/backups/last_success" || die "R3: last_success does not name the set $RS_SET: $(cat "$RS/backups/last_success")"
  head -c 21 "$RS/backups/$RS_SET.dump.age" | grep -q '^age-encryption.org/v1' || die "R3: the dump does not start with an age header"
  [ "$(grep -c '^    "eq\.' "$RS/backups/$RS_SET.manifest.json")" -ge 20 ] || die "R3: the manifest holds fewer than 20 comparable facts"
  ( cd "$RS/backups" && sha256sum -c --quiet "$RS_SET.sha256" ) || die "R3: the set does not verify against its own checksum file"
  echo "  the set $RS_SET: $(bk_file_size_of "$RS/backups/$RS_SET.dump.age") bytes encrypted, $(grep -c '^    "eq\.' "$RS/backups/$RS_SET.manifest.json") comparable facts in the manifest, last_success written"
  echo "  the manifest's money facts (no personal data):"; grep -E '"eq\.(ledger|sum|jobs)\.|"eq\.hash\.platform\.(ledger|balances)"' "$RS/backups/$RS_SET.manifest.json" | sed 's/^/     | /'
  # the keys
  stamp="$(date -u +%Y%m%dT%H%M%SZ)"
  BACKUP_AGE_RECIPIENT="$pub" AGE="$RS/bin/age" bash "$PLATFORM_DIR/deploy/backup/export-keys.sh" --out "$RS/keys-out/coldmail-keys-$stamp.age" --secrets-dir "$RS/secrets-a" > "$WORK/restore-export-keys.log" 2>&1 || { cat "$WORK/restore-export-keys.log"; die "R3: export-keys.sh failed"; }
  sed 's/^/     | /' "$WORK/restore-export-keys.log" | head -16
  # off the host: the drill's offsite directory is the copy the stack never mounts
  cp "$RS/backups/$RS_SET".dump.age "$RS/backups/$RS_SET".manifest.json "$RS/backups/$RS_SET".sha256 "$RS/offsite/" && cp "$RS/keys-out/coldmail-keys-$stamp.age" "$RS/offsite/keys.age" || die "R3: could not copy the set and the key bundle to the offsite directory"
  ( cd "$RS/offsite" && sha256sum -c --quiet "$RS_SET.sha256" ) || die "R3: the offsite copy does not verify"
  echo "  copied to $RS/offsite (the only things that will cross the destroy, with the age private key and the records): the set and keys.age"
}
bk_file_size_of() { wc -c < "$1" | tr -d ' '; }

# ── R4 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
restore_destroy() {
  STAGE=restore-destroy; banner R4 "DESTROY everything: containers, volumes, networks, the secrets directory, the backup directory of the host, the modules' dev keys, the env file's keys"
  local label="com.docker.compose.project=coldmail-platform-harness" n k
  DC down -v --remove-orphans -t 30 > "$WORK/restore-down.log" 2>&1 || { sed 's/^/     | /' "$WORK/restore-down.log" | tail -20; die "R4: docker compose down -v failed"; }
  n="$(docker ps -a -q --filter "label=$label" | wc -l | tr -d ' ')"; [ "$n" = 0 ] || die "R4: $n container(s) of the stack are still there after down -v"
  n="$(docker volume ls -q --filter "label=$label" | wc -l | tr -d ' ')"; [ "$n" = 0 ] || die "R4: $n volume(s) of the stack are still there after down -v"
  if docker network inspect "$PROJECT_NET" > /dev/null 2>&1; then die "R4: the network $PROJECT_NET is still there after down -v"; fi
  RS_CID=""
  rm -rf "$RS/secrets-a" "$RS/backups" "$RS/keys-out" || die "R4: could not delete the secrets directory and the host's backup directory"
  rm -f "$M2/secrets/dev/kms/dev-master.key" "$M3/secrets/dev/kms/dev-master.key" || die "R4: could not delete the modules' dev master keys"
  # the env file's copies of the keys the stack read: overwritten with fresh random values (a service that still read one would be reading a wrong key). The files themselves stay: compose needs the variables to exist.
  for k in H_M1_PEPPER H_M1_QUEUE_KEY H_JOBS_M1_KEY_SECRET H_SJ_UNSUBSCRIBE_SECRET; do
    n="$(openssl rand -hex 32)"; mask "$n"
    grep -q "^$k=" "$WORK/harness.env" || die "R4: $k is not in the env file"
    sed -i "s/^$k=.*/$k=$n/" "$WORK/harness.env" || die "R4: could not overwrite $k in the env file"
  done
  [ ! -e "$RS/secrets-a" ] && [ ! -e "$RS/backups" ] && [ ! -e "$M2/secrets/dev/kms/dev-master.key" ] || die "R4: something of the old stack's secrets is still there"
  echo "  nothing is left: 0 containers, 0 volumes, no network; the secrets directory, the host's backup directory, module 2's and module 3's own dev master keys are deleted; four keys of the env file now hold random values"
  echo "  what survives, and may be used: $RS/offsite (the backup set, keys.age), $RS/offline (the age private key), $RS/records (what the tests wrote before), the install files of the repository"
}

# ── R5 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# rs_hooks: writes $RS/hooks/dc.sh (the DC function and the arrays it reads, so that a hook of the restore script can run `docker compose` the way run.sh does) and sets the restore script's hook variables
rs_hooks() {
  { declare -p HERE WORK M2W_DC GT_DC JOBS_DC SJ_DC M1N_FILES E2E_DC RESTORE_DC; declare -f DC; } > "$RS/hooks/dc.sh" || die "cannot write the hooks' DC function"
  export RESTORE_HOOK_MIGRATE_PLATFORM=". '$RS/hooks/dc.sh'; DC run --rm -T -v \"\$RESTORE_PLATFORM_MIGRATIONS_DIR:/restore-migrations:ro\" -e PLATFORM_MIGRATIONS_DIR=/restore-migrations migrate-platform"
  export RESTORE_HOOK_MIGRATE_M1=". '$RS/hooks/dc.sh'; DC run --rm -T migrate-m1 && DC run --rm -T migrate-m1-password"
  export RESTORE_HOOK_MIGRATE_M2=". '$RS/hooks/dc.sh'; DC run --rm -T migrate-m2"
  export RESTORE_HOOK_MIGRATE_M3=". '$RS/hooks/dc.sh'; DC run --rm -T migrate-m3"
}

# rs_restore_sh <backup dir> <identity file> [extra args]: the real restore script, with the toolbox for the client tools; output to $WORK/restore-run.log, status in RS_RC
rs_restore_sh() {
  local dir="$1" ident="$2"; shift 2
  RESTORE_TMPDIR="$RS/tmp" RESTORE_REPO_DIR="$PLATFORM_DIR" PSQL="$RS_PSQL" PG_RESTORE="$RS_PGR" AGE="$RS/bin/age" \
    bash "$PLATFORM_DIR/deploy/backup/restore.sh" --backup-dir "$dir" --set latest --identity "$ident" "$@" > "$WORK/restore-run.log" 2>&1
  RS_RC=$?
}

# rs_virgin <what>: the target database holds no platform schema (the control runs touched nothing)
rs_virgin() { [ "$(psql_su "select to_regnamespace('platform') is null and to_regnamespace('verify') is null")" = t ] || die "R5: after $1 the database holds a platform or verify schema: the refused restore touched the database"; }

restore_fresh() {
  STAGE=restore-fresh; banner R5 "a fresh database; the refusals; the keys; the restore; the logins"
  local d f n missing linked
  # the offsite copy is fetched and the keys come back FIRST: the bundle, the private key and a new directory (every `docker compose` call needs the key variables to exist)
  cp "$RS/offsite/$RS_SET".dump.age "$RS/offsite/$RS_SET".manifest.json "$RS/offsite/$RS_SET".sha256 "$RS/restore-in/" || die "R5: cannot fetch the set from the offsite copy"
  AGE="$RS/bin/age" bash "$PLATFORM_DIR/deploy/backup/import-keys.sh" --bundle "$RS/offsite/keys.age" --to "$RS/secrets-b" --identity "$RS/offline/age.key" > "$WORK/restore-import-keys.log" 2>&1 || { cat "$WORK/restore-import-keys.log"; die "R5: import-keys.sh failed"; }
  sed 's/^/     | /' "$WORK/restore-import-keys.log" | head -14
  [ "$(ls -A "$RS/secrets-b" | wc -l | tr -d ' ')" = "${#RS_KEYS[@]}" ] || die "R5: secrets-b holds $(ls -A "$RS/secrets-b" | wc -l | tr -d ' ') files, want ${#RS_KEYS[@]}"
  rs_give "$RS/secrets-b/m2.master-key" "$(rs_uid_of "$M2")"; rs_give "$RS/secrets-b/m3.master-key" "$(rs_uid_of "$M3")"
  restore_use_secrets "$RS/secrets-b"
  DC up -d --wait --wait-timeout 300 postgres > "$WORK/restore-pg-up.log" 2>&1 || { sed 's/^/     | /' "$WORK/restore-pg-up.log" | tail -20; die "R5: the fresh postgres did not become healthy"; }
  restore_tools_up
  rs_virgin "starting the fresh database"
  [ "$(psql_su "select count(*) from pg_namespace where nspname in ('platform','verify','send_managed','send_byo')")" = 0 ] || die "R5: the fresh database already has a module schema"
  rs_hooks
  # the controls: a restore that must be REFUSED, each before the database is touched, which is read back
  d="$RS/restore-bad"; rm -rf "$d"; mkdir -p "$d"
  cp "$RS/restore-in/$RS_SET".dump.age "$RS/restore-in/$RS_SET".manifest.json "$RS/restore-in/$RS_SET".sha256 "$d/"
  rs_flip "$d/$RS_SET.dump.age"
  rs_restore_sh "$d" "$RS/offline/age.key"
  [ "$RS_RC" = 3 ] && grep -q 'does not match' "$WORK/restore-run.log" || { sed 's/^/     | /' "$WORK/restore-run.log" | tail -20; die "R5 control 1: a dump with one byte flipped should be refused with exit 3 (checksum), got $RS_RC"; }
  rs_virgin "a dump with one byte flipped"; echo "  control holds: one flipped byte in the dump -> restore.sh exit 3 (the checksum), the database untouched"
  # the same flipped byte with the checksum file and the manifest made good again (damage that also fixed the paperwork): the authentication of the encryption is the wall
  ( cd "$d" && newsum="$(sha256sum "$RS_SET.dump.age" | cut -d' ' -f1)" && sed -i "s/\"dump_sha256\": \"[0-9a-f]*\"/\"dump_sha256\": \"$newsum\"/" "$RS_SET.manifest.json" && sha256sum "$RS_SET.dump.age" "$RS_SET.manifest.json" > "$RS_SET.sha256" ) || die "R5: could not forge the control set"
  rs_restore_sh "$d" "$RS/offline/age.key"
  [ "$RS_RC" = 4 ] && grep -q 'did not decrypt' "$WORK/restore-run.log" || { sed 's/^/     | /' "$WORK/restore-run.log" | tail -20; die "R5 control 2: a dump with a flipped byte and good checksums should be refused with exit 4 (decryption), got $RS_RC"; }
  rs_virgin "a dump with a flipped byte and good checksums"; echo "  control holds: a flipped byte under good checksums -> exit 4 (the age authentication), the database untouched"
  rs_restore_sh "$RS/restore-in" "$RS/offline/other.key"
  [ "$RS_RC" = 4 ] && grep -q 'did not decrypt' "$WORK/restore-run.log" || { sed 's/^/     | /' "$WORK/restore-run.log" | tail -20; die "R5 control 3: the wrong private key should be refused with exit 4, got $RS_RC"; }
  rs_virgin "the wrong private key"; echo "  control holds: the wrong age private key -> exit 4, the database untouched"
  # the real restore
  rs_restore_sh "$RS/restore-in" "$RS/offline/age.key" --facts-out "$RS/records/restored.facts"
  sed 's/^/     | /' "$WORK/restore-run.log"
  [ "$RS_RC" = 0 ] || die "R5: restore.sh exited $RS_RC (its output is above)"
  for n in "${RS_TABLE_PASS[@]}"; do grep -E "^$(printf '%s' "$n" | sed 's/[.[\*^$()]/\\&/g') .* PASS\$" "$WORK/restore-run.log" > /dev/null || die "R5: the restore's table has no PASS line for '$n'"; done
  grep -q '^restore: PASSED' "$WORK/restore-run.log" || die "R5: restore.sh did not print its PASSED line"
  grep -qE "^foreign keys validated .* WARN$" "$WORK/restore-run.log" || die "R5: the restore's table says nothing of the one foreign key left NOT VALID (users -> auth.users): the fresh database has no login, so it must read WARN"
  echo "  restore.sh passed: every line of its table that must read PASS does (${#RS_TABLE_PASS[@]} named, the rest are the facts)"
  # the logins: the provider's auth.users is not in the dump (Docs/backup-restore.md): the restore says how many users have none, the drill makes them again with a superuser (as the operator does it with the provider's tools) and validates
  missing="$(sed -n 's/^users without a login (auth.users) .* \([0-9][0-9]*\)  *WARN$/\1/p' "$WORK/restore-run.log" | head -1)"
  linked="$(psql_su "select count(*) from public.users where auth_user_id is not null")"
  [ -n "$missing" ] && [ "$missing" = "$linked" ] && [ "$linked" -ge 4 ] || die "R5: the restore reports '$missing' users without a login, the database has $linked users with an auth link (the fresh database has no auth.users row at all, so every one must be reported)"
  [ "$(psql_su "select count(*) from pg_constraint where contype = 'f' and not convalidated")" = 1 ] || die "R5: exactly one foreign key (users -> auth.users) should be NOT VALID after the restore"
  psql_su "INSERT INTO auth.users (id, email) SELECT id, email FROM public.users WHERE auth_user_id IS NOT NULL" > /dev/null || die "R5: could not make the logins again"
  PSQL="$RS_PSQL" bash "$PLATFORM_DIR/deploy/backup/restore.sh" --validate-logins > "$WORK/restore-validate.log" 2>&1 || { cat "$WORK/restore-validate.log"; die "R5: restore.sh --validate-logins failed"; }
  [ "$(psql_su "select count(*) from pg_constraint where contype = 'f' and not convalidated")" = 0 ] || die "R5: a foreign key is still not valid after --validate-logins"
  echo "  the $missing missing logins were made again (as the provider's tools would) and the foreign key users -> auth.users is validated: every foreign key of the database is valid"
  # the second restore into the same, now populated, database is refused and changes nothing
  n="$(psql_su "select count(*) from platform.ledger")"
  rs_restore_sh "$RS/restore-in" "$RS/offline/age.key"
  [ "$RS_RC" = 6 ] && grep -q 'already holds data' "$WORK/restore-run.log" || { sed 's/^/     | /' "$WORK/restore-run.log" | tail -20; die "R5 control 4: a restore into a database that holds data should be refused with exit 6, got $RS_RC"; }
  [ "$(psql_su "select count(*) from platform.ledger")" = "$n" ] || die "R5: the refused second restore changed the ledger"
  echo "  control holds: a second restore into the populated database -> exit 6, nothing changed ($n ledger rows)"
}

# ── R6 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
restore_start() {
  STAGE=restore-start; banner R6 "the modules and the sinks on the restored keys, without the platform; the restored database against the record"
  local t0
  jobs_infra   # the fixture DNS, module 1 asked by it (its resolv.conf is rewritten: the fixture has a new address), the scenario program compiled
  DC up -d --no-deps --wait --wait-timeout 240 m2 > "$WORK/restore-m2-up.log" 2>&1 || { sed 's/^/     | /' "$WORK/restore-m2-up.log" | tail -10; die "R6: module 2 did not become healthy on the restored database and the restored master key"; }
  m2w_outage_worker
  DC up -d --no-deps --wait --wait-timeout 240 m3 > "$WORK/restore-m3-up.log" 2>&1 || { sed 's/^/     | /' "$WORK/restore-m3-up.log" | tail -10; die "R6: module 3 did not become healthy on the restored database and the restored master key"; }
  DC up -d --no-deps smtp-sink smtp-ctl > /dev/null 2>&1 || die "R6: the sinks did not start"
  DC up -d --no-deps --wait --wait-timeout 90 m3dns > /dev/null 2>&1 || die "R6: the From-gate's fixture DNS did not become healthy"
  sj_m3_workers
  t0=0; while [ "$t0" -lt 30 ]; do DC exec -T smtp-ctl wget -q -O /dev/null http://127.0.0.1:8025/readyz 2>/dev/null && break; t0=$((t0+1)); sleep 2; done
  [ "$t0" -lt 30 ] || die "R6: the controllable sink did not answer"
  echo "  modules 1, 2 and 3 are up on the restored database and the keys of secrets-b; the platform instance is NOT started: nothing writes the money tables while the record is compared"
  rs_test '^TestRestoreDrill_3_' restore-t3.log -e "RESTORE_SECRETS_DIR=$RS/secrets-b"
  rs_test '^TestRestoreDrill_4_' restore-t4.log -e "RESTORE_SECRETS_DIR=$RS/secrets-b"
}

# ── R7 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
restore_resume() {
  STAGE=restore-resume; banner R7 "the platform starts: the job that was running resumes and ends with its books closed; a NEW module 2 job works"
  jobs_up jobs-a ""
  jobs_wait_terminal "$RS_HELD_JOB" 900
  jobs_verify "R7 the resumed module 1 job" "$RS_HELD_JOB"
  rs_test '^TestRestoreDrill_6_' restore-t6.log -e "RESTORE_SECRETS_DIR=$RS/secrets-b"
  local f
  sj_setup m2 after-restore 500 "$SJ_TEXT_GENERATED"
  f="$(jobs_fact created)"
  jobs_wait_terminal "$JOB" 300; sj_verify "R7 a new module 2 send job" "$JOB" normal
  echo "  the held job ended and holds every invariant of the scenario program's verify; a new module 2 send job (a new user, a new account, the restored master key) ended and holds them too"
}

# ── R8 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
restore_controls() {
  STAGE=restore-controls; banner R8 "the negative controls: a wrong master key and a wrong pepper must be DETECTED by the helpers that said yes"
  local good="$RS/secrets-b" wrong="$RS/wrong"
  # module 3 with a master key that is not the one that encrypted the stored credentials
  rm -rf "$wrong"; mkdir -p "$wrong"; openssl rand -out "$wrong/m3.master-key" 32; chmod 640 "$wrong/m3.master-key"
  rs_give "$wrong/m3.master-key" "$(rs_uid_of "$M3")"
  H_RESTORE_SECRETS_DIR="$wrong" DC up -d --no-deps --force-recreate --wait --wait-timeout 240 m3 > "$WORK/restore-m3-wrong.log" 2>&1 || { sed 's/^/     | /' "$WORK/restore-m3-wrong.log" | tail; die "R8: module 3 did not start with a wrong master key (it starts cleanly with any 32-byte key: the failure is at send time)"; }
  sj_m3_workers
  rs_test '^TestRestoreDrill_5_' restore-t5-m3.log -e "RESTORE_SECRETS_DIR=$good" -e RESTORE_CONTROL=m3
  RS_CTL_COUNT=$((RS_CTL_COUNT+1))
  H_RESTORE_SECRETS_DIR="$good" DC up -d --no-deps --force-recreate --wait --wait-timeout 240 m3 > "$WORK/restore-m3-right.log" 2>&1 || die "R8: module 3 did not start again with the right master key"
  sj_m3_workers
  # module 1 with a pepper that is not the one that made the stored hashes
  H_RESTORE_M1_PEPPER="$(openssl rand -hex 32)"; mask "$H_RESTORE_M1_PEPPER"
  DC up -d --no-deps --force-recreate --wait --wait-timeout 240 m1j > "$WORK/restore-m1-wrong.log" 2>&1 || { sed 's/^/     | /' "$WORK/restore-m1-wrong.log" | tail; die "R8: module 1 did not start with a wrong pepper"; }
  rs_test '^TestRestoreDrill_5_' restore-t5-pepper.log -e "RESTORE_SECRETS_DIR=$good" -e RESTORE_CONTROL=pepper
  RS_CTL_COUNT=$((RS_CTL_COUNT+1))
  restore_use_secrets "$good"
  DC up -d --no-deps --force-recreate --wait --wait-timeout 240 m1j > "$WORK/restore-m1-right.log" 2>&1 || die "R8: module 1 did not start again with the right pepper"
  echo "  module 3 and module 1 are back on the restored keys"
  rm -rf "$wrong"
}

# ── R9 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# restore_evidence: every test of the drill has a column-0 PASS line in a log this run wrote, both negative controls ran and printed their CONTROL line, and the scope's floor holds on those lines (check-test-floors.sh, the gate of the other scopes)
restore_evidence() {
  local t floor n=0 f rl="$WORK/h-run.log" ll="$WORK/h-list.log" nc
  : > "$rl"
  for t in "${RS_TESTS[@]}"; do
    f="$(grep -h -m1 "^--- PASS: $t " "$WORK"/restore-t*.log 2>/dev/null | head -1)"
    [ -n "$f" ] || die "R9: $t has no '--- PASS' line in any log of this run: it did not run, or did not pass"
    echo "$f" >> "$rl"; n=$((n+1))
  done
  [ "$RS_CTL_COUNT" = 2 ] || die "R9: $RS_CTL_COUNT negative control run(s) were made, want exactly two (a wrong master key and a wrong pepper)"
  nc="$(grep -c ' CONTROL ' "$WORK/restore-t5-m3.log" "$WORK/restore-t5-pepper.log" 2>/dev/null | awk -F: '{s+=$NF} END {print s+0}')"
  [ "$nc" = 2 ] || die "R9: the two negative controls printed $nc CONTROL line(s), want 2 (one each: the wrong master key and the wrong pepper were each seen to be detected)"
  printf 'ok  \t%s\t0.000s\n' "$GO_PKG" >> "$rl"
  DC run --rm -T harness-tests -test.list '^TestRestoreDrill_' > "$ll" 2>&1 || { cat "$ll"; die "R9: listing the drill's tests failed"; }
  printf 'ok  \t%s\t0.000s\n' "$GO_PKG" >> "$ll"
  floor="$(rs_floor)" || die "R9: the scope's floor cannot be read from tests/floors-harness.txt"; [ "${#RS_TESTS[@]}" -ge "$floor" ] || die "R9: the drill names ${#RS_TESTS[@]} tests, below the floor $floor of tests/floors-harness.txt"
  printf '# the TestRestoreDrill tests of scope restore\ngo|%s|%s\n' "$GO_PKG" "$floor" > "$WORK/floors-restore.txt"
  bash "$PLATFORM_DIR/scripts/check-test-floors.sh" --floors "$WORK/floors-restore.txt" --go-run-log "$rl" --go-list-log "$ll" || die "R9: the restore scope's test-count floor"
  echo "  $n of ${#RS_TESTS[@]} tests passed (floor $floor); $(cat "$WORK"/restore-t*.log | grep -c ' COMPARE ') COMPARE lines were printed (what each test compared), $RS_CTL_COUNT negative controls ran and said no"
}

# restore_secret_leak: none of this run's secrets is in any log that is kept or printed (the stack's, the dump's, the restore's, the stage's own)
restore_secret_leak() {
  local f logs=() secrets=() svc
  for f in "$(cat "$RS/secrets-b/m1.pepper" 2>/dev/null)" "$(cat "$RS/secrets-b/m1.queue-key" 2>/dev/null)" "$(cat "$RS/secrets-b/platform.unsubscribe-secret" 2>/dev/null)" "$(cat "$RS/secrets-b/platform.m1-key-secret" 2>/dev/null)" "$(grep -m1 '^AGE-SECRET-KEY-' "$RS/offline/age.key" 2>/dev/null)" "$(grep -m1 '^AGE-SECRET-KEY-' "$RS/offline/other.key" 2>/dev/null)"; do [ -n "$f" ] && secrets+=("$f"); done
  [ "${#secrets[@]}" -ge 5 ] || die "R9: only ${#secrets[@]} secret(s) are known to the leak scan: it would look for almost nothing"
  for svc in jobs-a m1j m2 m3 m2-worker m3-worker smtp-ctl; do
    DC logs --no-color "$svc" > "$WORK/rsleak-$svc.log" 2>&1 || die "R9: could not read the logs of $svc"
    logs+=("$WORK/rsleak-$svc.log")
  done
  for f in "$WORK"/restore-*.log "$WORK"/jobs-run.log; do [ -s "$f" ] && logs+=("$f"); done
  for f in "${logs[@]}"; do
    if grep -qFf <(printf '%s\n' "${secrets[@]}") "$f"; then rm -f "$WORK"/rsleak-*.log; die "R9: a secret of this run appears in $(basename "$f") (the log is not shown: it is public)"; fi
  done
  rm -f "$WORK"/rsleak-*.log
  echo "  none of the ${#secrets[@]} secrets (the pepper, the queue key, the unsubscribe secret, the module 1 key secret, both age private keys) appears in ${#logs[@]} logs: the stack's, the dump's, the restore's and the stage's own"
}

restore_exposure() {
  STAGE=exposure; banner 8 "scope restore: no service publishes a port; the network is internal"
  local ids id pb cnt=0
  DC ps --all --format json > "$WORK/ps.json" || die "docker compose ps failed"
  bash "$HERE/check-exposure.sh" "$WORK/ps.json" postgres m1j m2 m2-worker m3 m3-worker m3-worker-2 m3-worker-3 jobs-a smtp-ctl smtp-sink m3dns jobsdns restore-tools || die "a service is reachable from outside the network"
  [ "$(docker network inspect "$PROJECT_NET" -f '{{.Internal}}')" = true ] || die "$PROJECT_NET is not an internal network"
  ids="$(DC ps -q)"; [ -n "$ids" ] || die "no running containers to inspect"
  for id in $ids; do
    pb="$(docker inspect -f '{{json .HostConfig.PortBindings}}' "$id")"; cnt=$((cnt+1))
    case "$pb" in '{}'|'null') ;; *) die "container $(docker inspect -f '{{.Name}}' "$id") has host port bindings: $pb";; esac
  done
  echo "  second instrument: $cnt containers inspected, none has a host port binding; network $PROJECT_NET internal=true"
}

restore_summary() {
  STAGE=restore-summary; banner R9 "the evidence: every test passed, the floor, no secret of the run in a log, nothing published"
  restore_evidence
  restore_secret_leak
  restore_exposure
}

# H_SCOPE=restore: Postgres, the four migration chains, the install step after module 1's and the first admin (run.sh stages 1-4b ran, on the FIRST database), then the drill. It never returns.
restore_scope_run() {
  STAGE=services; banner 5 "scope restore: the first stack (module 1, 2 and 3 with their sinks, one platform instance, a toolbox) on the keys of secrets-a"
  restore_infra
  restore_state
  restore_backup
  restore_destroy
  restore_fresh
  restore_start
  restore_resume
  restore_controls
  restore_summary
  STAGE=done
  echo
  echo "================ NOT CHECKED (scope restore: what this run did not and could not vouch for)"
  restore_not_checked
  echo
  echo "HARNESS RESULT: GREEN (scope restore: ${#RS_TESTS[@]} tests, a restore from the backup set and the key bundle alone) — a fresh database, a fresh secrets directory, the stack destroyed in between; the restored database equals what was recorded before the destroy, the job that was running resumed and ended, the OLD stored credentials of modules 2 and 3 sent again, a wrong master key and a wrong pepper were detected"
  exit 0
}

restore_not_checked() {
  cat <<'EOF'
  - the PROVIDER. The database here is the digest-pinned supabase/postgres image, reached as its migrating role `postgres` (not a superuser), through a direct connection. NOT here: a hosted project's own pooler, its point-in-time recovery
    (plan (a) of Docs/backup-restore.md: the owner turns it on in the dashboard, and the restore of it is a new project), the provider's own backups, a project whose auth schema is restored with it, and what the dashboard does when
    a login is created again (the drill makes the missing logins with a superuser INSERT into auth.users: on a real project the owner uses the provider's own tools, with the same ids).
  - the OFF-HOST COPY. dump.sh's rclone step (an S3-compatible bucket or an SFTP target) is not run here (no rclone, no remote): the drill copies the set to a directory the stack never mounts, which proves the set can leave the host and
    that nothing but the set and the key bundle is needed, not that rclone reaches a bucket. prune.sh runs in its own selftest (deploy/backup/prune-selftest.sh), not here.
  - the SYSTEMD timer and the cron line (deploy/backup/systemd): the scripts run from the stage, not from a timer.
  - TIME. The set is a few hundred kilobytes: the drill proves the procedure, not how long a restore of a production-sized database takes (the restore reads the whole archive and the foreign keys are validated by a scan of every
    table: Docs/backup-restore.md says what to expect and how to rehearse it on the real size).
  - what is compared. The manifest holds counts of every table and a SHA-256 of ten of them (the money, the identity and the consent); the tests compare the balances of every user, the ledger's rows and digest, the jobs by status, the
    stored ciphertexts of one module 2 and one module 3 account and the rows of module 1's verification log; the restore script checks the foreign keys and the user triggers. A row of another table that differed and kept its table's count
    is not found here.
  - the DOMAIN of the keys. The drill restores the nine required key files and shows the master keys of modules 2 and 3 and the pepper work (and fail when wrong). It does not rotate any key (Docs/backup-restore.md says what a rotation does to
    old backups), it does not restore the worker tokens, the mTLS certificates or the service tokens (they are issued again, not backed up), and it uses the dev master-key FILE of the modules (module 2 and 3 have no KMS client).
  - a backup taken while the platform WRITES. Here the engine and module 1 are stopped before the dump, so that what the tests recorded is exactly what the dump holds. dump.sh's snapshot (one SERIALIZABLE READ ONLY DEFERRABLE transaction, the
    dump and the manifest read from it) is what makes a live dump consistent: it is run, but under no concurrent write; the drill does not prove it under one.
  - the sink's ADDRESS. Module 2's account of a user names the controllable sink by its private address, so the drill gives the private network a subnet of its own (10.217.0.0/24, a private class) and the sink a fixed address in it
    (docker-compose.restore.yml): a re-created stack must give a service the address a stored account names. A real deployment's module 2 accounts name a provider's host, whose address is not the stack's to keep.
  - the MODULE 1 partitions of another month. The restore creates the partitions the manifest names through module 1's own function; the drill's data is all in the current month, so the creation of a missing partition is not exercised.
  - the one-click unsubscribe is pressed against the platform instance as a mail client would; the "send to the unsubscribed address is skipped" is shown through the platform's own filter (internal/suppress.Filter, the call the engine
    makes), not through a new job that lists the address.
EOF
}
