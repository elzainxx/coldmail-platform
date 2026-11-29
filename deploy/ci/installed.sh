#!/usr/bin/env bash
# deploy/ci/installed.sh — the END STATE of a clean install, asserted by the `install` workflow after it has followed a document (Phase 8, chunk C3). The documents' own steps are extracted and run by
# scripts/doc-steps.sh; THIS file is the second instrument: a step that succeeds and leaves the wrong thing is green there and red here.
#
#   bash deploy/ci/installed.sh database [--logs FILE...]   after Docs/install.md: the migrations, the modules' schemas, the step after module 1, the passwords, the first administrator
#   bash deploy/ci/installed.sh stack    [--logs FILE...]   after deploy/README.md: all of the above, and the stack: the edge answers, every service is healthy, nothing but Caddy publishes a port
#   bash deploy/ci/installed.sh --selftest-scan             prove that the log scanner finds a code (a planted one) and does not find one that is not there; used by scripts/doc-steps-selftest.sh
#
# It needs the environment the workflow's owner role writes (COMPOSE_FILE, the CI_* values, AUTH_USER_ID) and the stand-in database of deploy/ci/docker-compose.ci.yml, which it asks as the superuser
# `supabase_admin` (the way deploy/ci/smoke.sh does). It prints one line per check and the NOT RUN list at its end, and changes nothing.
#
# WHAT IT CHECKS (database): every migration file of db/migrations/platform_*.up.sql is recorded as applied; the three modules' schemas hold tables; the two functions of db/install/postmodule1.sql exist;
# the four application logins have a password; exactly ONE administrator, the one of AUTH_USER_ID, with ONE enrolment code that is unused (the code itself exists nowhere: it is stored as a hash); and no
# line of any log it is given or of any service's log holds a code that hashes to a LIVE code (the scanner reads every code-shaped token: eight groups of four hexadecimal characters, or 32 of them).
# (stack) the edge answers /healthz through Caddy's own certificate authority and 404s /readyz; each of the seven services is healthy; only caddy publishes a port and only 80 and 443; deploy/.env is
# mode 600, deploy/secrets mode 700 and `DB_MIGRATE_PASSWORD` is gone from deploy/.env (the README's last step).
#
# NOT CHECKED, and printed as NOT RUN at the end: module 1, 2 and 3's health through the platform's admin health (it needs an administrator's second factor, which a shell cannot give), a sign-in, a job,
# a real certificate, a real Supabase project, the verifier node, the backup scripts, the break-glass state. deploy/ci/smoke.sh covers a job through the public door; this file does not.
set -euo pipefail
export LC_ALL=C

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY="$(cd "$HERE/.." && pwd)"
ROOT="$(cd "$DEPLOY/.." && pwd)"

scan_codes() {
  local hf="$1" f t h n=0 hits=0 toks
  shift
  for f in "$@"; do
    # a code is eight groups of four hexadecimal characters (what a person is shown) or its 32 canonical ones; -w keeps a longer hexadecimal string from being cut into candidates
    toks="$(grep -ohwE '([0-9A-Fa-f]{4}-){7}[0-9A-Fa-f]{4}|[0-9A-Fa-f]{32}' "$f" | tr -d '-' | tr 'A-F' 'a-f' | sort -u || true)"
    for t in $toks; do
      n=$((n+1))
      h="$(printf '%s' "$t" | sha256sum | cut -d' ' -f1)"
      if grep -qxF "$h" "$hf"; then hits=$((hits+1)); echo "LEAK: a code that is still live is in $(basename "$f")"; fi
    done
  done
  echo "$n code-shaped token(s), $hits match a live code"
  [ "$hits" -eq 0 ]
}
if [ "${1:-}" = "--selftest-scan" ]; then
  T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
  code="$(printf "%s" 3f9a12bc 77de4a01 b2c3d4e5 f6a7b8c9)"   # built here: a committed string of this shape is a finding of the secret scan
  fmt="$(printf '%s' "$code" | tr 'a-f' 'A-F' | sed -E 's/(....)/\1-/g; s/-$//')"
  printf '%s\n' "$(printf '%s' "$code" | sha256sum | cut -d' ' -f1)" > "$T/hashes"
  printf 'create-first-admin: enrolment code (shown once): %s\n' "$fmt" > "$T/leaky.log"
  printf 'a request id %s and nothing else\n' "$(printf "%s" 00112233 44556677 8899aabb ccddeeff)" > "$T/clean.log"
  printf 'the canonical form %s\n' "$code" > "$T/canonical.log"
  scan_codes "$T/hashes" "$T/leaky.log" >/dev/null && { echo "installed.sh: the scanner missed a planted code in its grouped form"; exit 1; }
  scan_codes "$T/hashes" "$T/canonical.log" >/dev/null && { echo "installed.sh: the scanner missed a planted code in its canonical form"; exit 1; }
  scan_codes "$T/hashes" "$T/clean.log" >/dev/null || { echo "installed.sh: the scanner found a code in a log that has none"; exit 1; }
  echo "installed.sh: the scanner finds a planted code (grouped and canonical) and nothing in a clean log"
  exit 0
fi

MODE="${1:-}"; shift || true
case "$MODE" in database|stack) ;; *) echo "usage: installed.sh database|stack [--logs FILE...] | --selftest-scan" >&2; exit 2;; esac
LOGS=()
if [ "${1:-}" = "--logs" ]; then shift; LOGS=("$@"); fi

say() { printf '%s\n' "$*"; }
FAILS=0
ok() { say "   ok: $*"; }
bad() { say "   FAIL: $*"; FAILS=$((FAILS+1)); }
dc() { docker compose "$@"; }
psql_su() { dc exec -T postgres psql -X -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -tAc "$1"; }
cd "$DEPLOY"
for t in docker curl awk sed sha256sum; do command -v "$t" >/dev/null 2>&1 || { echo "installed.sh: $t is not installed" >&2; exit 2; }; done
[ -n "${AUTH_USER_ID:-}" ] || { echo "installed.sh: AUTH_USER_ID is not set (the workflow's owner role writes it)" >&2; exit 2; }
RUN="$(mktemp -d)"; trap 'rm -rf "$RUN"' EXIT

say "== the database ($MODE)"
want="$(ls "$ROOT"/db/migrations/platform_*.up.sql | wc -l | tr -d ' ')"
[ "$want" -ge 1 ] || { echo "installed.sh: found no migration file: the check would read nothing" >&2; exit 2; }
got="$(psql_su "SELECT count(*) FROM platform.schema_migrations")" || got="none"
if [ "$got" = "$want" ]; then ok "all $want platform migrations are recorded as applied (one per db/migrations/platform_*.up.sql)"; else bad "platform.schema_migrations holds $got version(s), db/migrations has $want up file(s)"; fi
for s in verify send_managed send_byo; do
  n="$(psql_su "SELECT count(*) FROM information_schema.tables WHERE table_schema = '$s'")" || n=0
  if [ "${n:-0}" -ge 1 ]; then ok "the schema $s holds $n table(s): its module's migrations ran"; else bad "the schema $s holds no table: its module's migrations did not run"; fi
done
n="$(psql_su "SELECT (to_regprocedure('platform.provision_m1_caller(uuid,bytea)') IS NOT NULL)::int + (to_regprocedure('platform.m1_nodes()') IS NOT NULL)::int")" || n=0
if [ "$n" = 2 ]; then ok "step 3b ran: platform.provision_m1_caller and platform.m1_nodes exist"; else bad "step 3b (db/install/postmodule1.sql) left $n of its 2 functions"; fi
for r in platform_app verify_app send_managed_app send_byo_app; do
  n="$(psql_su "SELECT count(*) FROM pg_authid WHERE rolname = '$r' AND rolcanlogin AND rolpassword IS NOT NULL")" || n=0
  if [ "$n" = 1 ]; then ok "the login $r exists and has a password"; else bad "the login $r is missing or has no password"; fi
done
n="$(psql_su "SELECT count(*) FROM platform.admins")" || n=0
m="$(psql_su "SELECT count(*) FROM platform.admins a JOIN public.users u ON u.id = a.id WHERE u.auth_user_id = '$AUTH_USER_ID' AND a.disabled_at IS NULL")" || m=0
if [ "$n" = 1 ] && [ "$m" = 1 ]; then ok "exactly one administrator exists and it is the login that was made for it"; else bad "platform.admins holds $n row(s), $m of them the expected login (want 1 and 1)"; fi
n="$(psql_su "SELECT count(*) FROM platform.admin_enrolment_codes c JOIN platform.admins a ON a.id = c.admin_id WHERE c.used_at IS NULL AND c.superseded_at IS NULL")" || n=0
if [ "$n" = 1 ]; then ok "the administrator has one enrolment code, unused (it is stored as a hash: nothing here can read it)"; else bad "the administrator has $n live enrolment code(s), want exactly 1"; fi
psql_su "SELECT code_hash FROM platform.admin_enrolment_codes WHERE used_at IS NULL AND superseded_at IS NULL" > "$RUN/hashes" || bad "could not read the code hashes"

if [ "$MODE" = stack ]; then
  say "== the stack"
  for s in caddy platform m1 m2 m2-worker m3 m3-worker; do
    cid="$(dc ps -q "$s")"
    st=""; [ -z "$cid" ] || st="$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}no-healthcheck{{end}}' "$cid")"
    if [ "$st" = healthy ]; then ok "$s is healthy"; else bad "$s is '${st:-not running}', want healthy"; fi
  done
  i=0; until dc cp caddy:/data/caddy/pki/authorities/local/root.crt "$RUN/caddy-root.crt" >/dev/null 2>&1 || [ "$i" -ge 30 ]; do i=$((i+1)); sleep 3; done
  if [ -s "$RUN/caddy-root.crt" ]; then
    code="$(curl -sS --max-time 30 --cacert "$RUN/caddy-root.crt" -o /dev/null -w '%{http_code}' https://localhost/healthz || true)"
    if [ "$code" = 200 ]; then ok "https://localhost/healthz answers 200 through Caddy (its own certificate authority)"; else bad "https://localhost/healthz answered '$code', want 200"; fi
    code="$(curl -sS --max-time 30 --cacert "$RUN/caddy-root.crt" -o /dev/null -w '%{http_code}' https://localhost/readyz || true)"
    if [ "$code" = 404 ]; then ok "https://localhost/readyz is a 404 at the edge (never public)"; else bad "https://localhost/readyz answered '$code', want 404"; fi
  else
    bad "could not copy Caddy's root certificate: the edge could not be asked"
  fi
  pub="$(for c in $(dc ps -aq); do n="$(docker inspect -f '{{index .Config.Labels "com.docker.compose.service"}}' "$c")"; docker inspect -f '{{range $p, $b := .NetworkSettings.Ports}}{{range $b}}{{.HostPort}} {{end}}{{end}}' "$c" | tr ' ' '\n' | { grep . || true; } | sort -u | sed "s/^/$n /"; done | sort -u)"
  if [ "$pub" = "$(printf 'caddy 443\ncaddy 80')" ]; then ok "only caddy publishes a port, and only 80 and 443"; else bad "the published ports are not exactly caddy's 80 and 443: $(printf '%s' "$pub" | tr '\n' ';')"; fi
  [ "$(stat -c %a "$DEPLOY/.env" 2>/dev/null || true)" = 600 ] && ok "deploy/.env is mode 600" || bad "deploy/.env is not mode 600"
  [ "$(stat -c %a "$DEPLOY/secrets" 2>/dev/null || true)" = 700 ] && ok "deploy/secrets is mode 700" || bad "deploy/secrets is not mode 700"
  if grep -q '^DB_MIGRATE_PASSWORD=' "$DEPLOY/.env"; then bad "DB_MIGRATE_PASSWORD is still in deploy/.env (the README's closing step removes it)"; else ok "DB_MIGRATE_PASSWORD is not in deploy/.env"; fi
  for s in caddy platform m1 m2 m2-worker m3 m3-worker postgres gotrue; do dc logs --no-color --no-log-prefix "$s" > "$RUN/svc-$s.log" 2>&1 || true; LOGS+=("$RUN/svc-$s.log"); done
fi

say "== the logs: no code that is still live"
if [ "${#LOGS[@]}" -eq 0 ]; then bad "no log was given to scan"; else
  existing=()
  for f in "${LOGS[@]}"; do if [ -f "$f" ]; then existing+=("$f"); else bad "the log $f does not exist"; fi; done
  if [ "${#existing[@]}" -gt 0 ]; then
    if out="$(scan_codes "$RUN/hashes" "${existing[@]}")"; then ok "${#existing[@]} log file(s) scanned: $out"; else bad "$out"; fi
  fi
fi

say "== NOT RUN here (the owner's, or another job's)"
say "   NOT RUN: module 1, 2 and 3 health through the platform's admin health (an administrator's second factor is needed; a shell cannot give it)"
say "   NOT RUN: a sign-in, a verification job and a send job (deploy/ci/smoke.sh, the deploy workflow, does these through the public door)"
say "   NOT RUN: a real certificate authority, a real Supabase project (its dashboard settings), a real sending provider, the verifier node, the backup scripts, the break-glass state"
if [ "$FAILS" -gt 0 ]; then say "installed: FAILED, $FAILS check(s) red"; exit 1; fi
say "installed: OK ($MODE)"
