#!/usr/bin/env bash
# deploy/setup.sh — the database steps of a NEW installation (or of an upgrade), in the one order that works. Run it after deploy/build.sh and deploy/init-secrets.sh and after you have filled in deploy/.env.
#
#   bash deploy/setup.sh               every step, in order (a new installation)
#   bash deploy/setup.sh --upgrade     only the steps an upgrade repeats: the platform's migrations, module 1's, the install step after module 1, modules 2 and 3 (Docs/runbook.md section 3)
#   bash deploy/setup.sh --check       read deploy/.env and say what is missing, change nothing, start nothing
#
# WHAT IT DOES, in order (each step is a one-shot container of the compose profile `setup`; each is idempotent, a repeat is safe, and the first that fails stops the list):
#   1. psql    db/install/preprovision.sql   the role provisioning the platform's migrations need (Docs/install.md, step 2)
#   2. platform  platform-migrate up-and-set-password     the platform's chain, then the password of platform_app
#   3. m1      module 1's migrations (its own runner)
#   4. psql    deploy/sql/m1-set-password.sql  the password of verify_app (module 1 creates the role without one)
#   5. psql    db/install/postmodule1.sql    the install step after module 1 (Docs/install.md, step 3b)
#   6. m2      module 2's migrations and the password of send_managed_app (its pre-flight against the platform's two tables runs first)
#   7. m3      module 3's migrations and the password of send_byo_app
#   8. psql    deploy/sql/seed-workers.sql   the two workers' rows (a worker is authorised by its token, whose hash lives there)
# Then it prints the platform's migration status (nothing may be PENDING). The platform's own order comes first because modules 2 and 3 refuse to migrate against a database that lacks the columns the
# platform adds.
#
# THE MIGRATING PASSWORD. The steps connect as the project's role `postgres`, the one privileged credential of the bundle: DB_MIGRATE_PASSWORD. Give it in the shell (it is asked for without an echo when
# it is neither in the environment nor in deploy/.env); it is read by these one-shot containers and by no runtime service, and after the first start it should not be in deploy/.env at all (deploy/README.md).
# THE CHECK BEFORE THE FIRST STEP: every variable the compose file requires is set (the list is read from the compose file itself, so it cannot drift), the domain is a name and not a URL, one of the two
# token key sources is set (a compose file cannot say "one of two"; the platform would refuse to start without one); it notes a Supabase address that is not https. It never prints a value.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$HERE"
MODE=all
while [ $# -gt 0 ]; do
  case "$1" in
    --upgrade) MODE=upgrade; shift;;
    --check) MODE=check; shift;;
    -h|--help) sed -n 2,24p "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0;;
    *) echo "setup.sh: unknown argument '$1'" >&2; exit 2;;
  esac
done

say() { printf '%s\n' "$*"; }
die() { printf 'setup.sh: %s\n' "$*" >&2; exit 1; }
command -v docker >/dev/null 2>&1 || die "docker is not installed"
docker compose version >/dev/null 2>&1 || die "the docker compose plugin is not installed (Docker Compose v2 is required)"
[ -f "$HERE/.env" ] || die "deploy/.env does not exist: run bash deploy/init-secrets.sh first"

# the effective value of a variable the way compose reads it: the shell's environment first, then deploy/.env (one `NAME=value` per line; one pair of single or double quotes is taken off)
envval() {
  local n="$1" v
  if [ -n "${!n:-}" ]; then printf '%s' "${!n}"; return 0; fi
  v="$(tr -d '\r' < "$HERE/.env" | awk -v n="$n" 'index($0, n "=") == 1 { sub(/^[^=]*=/, ""); print; exit }')"
  case "$v" in \'*\') v="${v#\'}"; v="${v%\'}";; \"*\") v="${v#\"}"; v="${v%\"}";; esac
  printf '%s' "$v"
}

problems=0
miss() { printf '  MISSING: %s\n' "$*"; problems=$((problems+1)); }
say "== checking deploy/.env (no value is printed)"
required="$(tr -d '\r' < "$HERE/docker-compose.yml" | grep -oE '\$\{[A-Z][A-Z0-9_]*:\?' | sed 's/^\${//; s/:?$//' | sort -u)"
[ -n "$required" ] || die "found no required variable in docker-compose.yml: the check matched nothing"
nreq=0
for n in $required; do
  nreq=$((nreq+1))
  v="$(envval "$n")"
  if [ -z "$v" ]; then miss "$n is empty (required by docker-compose.yml)"; elif [ "$v" = build-only ]; then miss "$n holds the placeholder of build.sh: it is a variable of this shell and not of deploy/.env"; fi
done
if [ -z "$(envval PLATFORM_JWKS_URL)" ] && [ -z "$(envval PLATFORM_JWT_SECRET)" ]; then miss "PLATFORM_JWKS_URL or PLATFORM_JWT_SECRET: the platform refuses to start in production without a source of token keys"; fi
case "$(envval PLATFORM_DOMAIN)" in *://*|*/*|*' '*) miss "PLATFORM_DOMAIN must be a host name (app.example.com), not a URL";; esac
for n in PLATFORM_GOTRUE_URL PLATFORM_JWT_ISSUER PLATFORM_JWKS_URL; do
  v="$(envval "$n")"; [ -z "$v" ] || case "$v" in https://*) ;; *) say "   NOTE: $n is not an https address (right for a sign-in service on a private network, wrong for a Supabase project)";; esac
done
say "   $nreq required variables read; $problems problem(s)"
[ "$problems" -eq 0 ] || die "deploy/.env is not complete: fix the lines above and run this again"
docker compose config --quiet || die "docker compose could not read the compose file with this deploy/.env (the message above says why)"
say "   the compose file reads"
[ "$MODE" != check ] || { say "== the check is done: nothing was changed"; exit 0; }

# the migrating password: the environment, else deploy/.env, else asked for here
if [ -z "$(envval DB_MIGRATE_PASSWORD)" ]; then
  [ -t 0 ] || die "DB_MIGRATE_PASSWORD is not set: export it in this shell (read -rs DB_MIGRATE_PASSWORD; export DB_MIGRATE_PASSWORD) and run this again"
  read -rs -p "password of the migrating role postgres (not echoed): " DB_MIGRATE_PASSWORD; echo
  [ -n "$DB_MIGRATE_PASSWORD" ] || die "no password given"
  export DB_MIGRATE_PASSWORD
fi

STEP_OUT="$(mktemp)" || die "could not make a temporary file"
trap 'rm -f "$STEP_OUT"' EXIT
# Every step's output is kept and shown by the step itself: the last 3 lines when it passed (so one log says what each step ended with), the last 40 and its exit status when it failed (so one log
# says why). None of the steps prints a secret: the migrators print versions and counts, psql prints what the scripts echo.
step() {  # <number> <what> <compose run arguments...>
  local n="$1" what="$2" rc=0; shift 2
  say "== step $n: $what"
  docker compose --profile setup run --rm -T "$@" > "$STEP_OUT" 2>&1 || rc=$?
  if [ "$rc" -ne 0 ]; then
    say "   step $n FAILED (exit status $rc); the last lines of what it printed:"
    tail -n 40 "$STEP_OUT" | tr -d '\r' | sed 's/^/      | /'
    die "step $n ($what) failed: the lines above are its own message; fix the cause and run this again (every step can be repeated)"
  fi
  tail -n 3 "$STEP_OUT" | tr -d '\r' | sed 's/^/      | /'
}
PSQL=(setup-psql -v ON_ERROR_STOP=1)
if [ "$MODE" = all ]; then
  step 1 "the role provisioning (db/install/preprovision.sql)" "${PSQL[@]}" -f /sql/preprovision.sql
fi
step 2 "the platform's migrations and the password of platform_app" setup-platform
step 3 "module 1's migrations" setup-m1
if [ "$MODE" = all ]; then
  step 4 "the password of verify_app" "${PSQL[@]}" -f /deploy-sql/m1-set-password.sql
fi
step 5 "the install step after module 1 (db/install/postmodule1.sql)" "${PSQL[@]}" -f /sql/postmodule1.sql
step 6 "module 2's migrations and the password of send_managed_app" setup-m2
step 7 "module 3's migrations and the password of send_byo_app" setup-m3
if [ "$MODE" = all ]; then
  step 8 "the two workers' rows" "${PSQL[@]}" -f /deploy-sql/seed-workers.sql
fi
say "== the platform's migration status (every version must read applied)"
rc=0; docker compose --profile setup run --rm -T setup-platform status > "$STEP_OUT" 2>&1 || rc=$?
tr -d '\r' < "$STEP_OUT" | sed 's/^/      | /'
[ "$rc" -eq 0 ] || die "could not read the platform's migration status (exit status $rc; its output is above)"
# the migrator ends its status with `summary: <n> applied, <m> pending`; a version that is not applied is a row that ends in the word in capitals
summary="$(tr -d '\r' < "$STEP_OUT" | sed -n 's/^summary: \([0-9][0-9]*\) applied, \([0-9][0-9]*\) pending$/\1 \2/p' | tail -n 1)"
[ -n "$summary" ] || die "the migrator's status ended with no 'summary: <n> applied, <m> pending' line (its output is above): the check would read nothing"
[ "${summary#* }" = 0 ] || die "${summary#* } migration(s) of the platform are still not applied after the steps (the rows above say which)"
[ "${summary%% *}" -ge 1 ] || die "the platform's status says no migration is applied"
say "   ${summary%% *} platform migration(s) applied, none pending"
say "== the database steps are done."
if [ "$MODE" = all ]; then
  say "next: the first administrator (docker compose --profile setup run --rm setup-platform create-first-admin --auth-user-id <login id> --display-name \"<name>\"), then docker compose up -d --no-build --wait"
  say "      and remove DB_MIGRATE_PASSWORD from deploy/.env once the stack is up (deploy/README.md)"
else
  say "next: docker compose up -d --no-build --wait"
fi
