#!/usr/bin/env bash
# deploy/ci/install-owner.sh — THE OWNER'S ROLE in the `install` workflow (Phase 8, chunk C3). It is NOT a step of any document and it is the only thing the workflow runs that was not extracted from
# Docs/install.md or deploy/README.md: it stands in for what the owner's accounts provide (a Supabase project: a database and a sign-in service; a person who types the values of deploy/.env that only the
# owner knows), and the workflow prints its name and its commands' effects ("OWNER'S ROLE") so that nobody can mistake it for the documents.
#
#   bash deploy/ci/install-owner.sh bundle     after deploy/README.md's `secrets` step: mint this run's secrets, FILL the lines of deploy/.env that init-secrets.sh leaves empty (by name; no value is printed),
#                                              start the stand-ins (deploy/ci/docker-compose.ci.yml: the digest-pinned Postgres and sign-in service, and the mail sink) and make the administrator's login
#   bash deploy/ci/install-owner.sh database   for the SECOND document (Docs/install.md): throw the first database away, start a fresh one with the same stand-ins and a fresh login, and give the
#                                              commands of the document what the owner's shell holds (the migrating connection string by the container's address on the runner, the passwords the bundle's
#                                              deploy/.env already holds)
#
# It writes <run directory>/owner.env (mode 600; every value masked in the log first): the workflow sources it before every step that needs it (`set -a; . owner.env; set +a`). The run directory is
# $INSTALL_RUN_DIR (default $RUNNER_TEMP/install-run). It makes no change to the bundle's files except the empty lines of deploy/.env.
#
# NOT THE BUNDLE'S PROOF OF ANYTHING: what it fills in is what a Supabase project would give (the same names and the same stand-ins deploy/ci/smoke.sh uses, minted per run).
set -euo pipefail
export LC_ALL=C

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY="$(cd "$HERE/.." && pwd)"
ROOT="$(cd "$DEPLOY/.." && pwd)"
RUN="${INSTALL_RUN_DIR:-${RUNNER_TEMP:-/tmp}/install-run}"
ENVF="$RUN/owner.env"
cd "$DEPLOY"

say() { printf '%s\n' "$*"; }
fail() { printf 'install-owner: FAILED: %s\n' "$*" >&2; exit 1; }
mask() { if [ "${GITHUB_ACTIONS:-}" = true ]; then printf '::add-mask::%s\n' "$1"; fi; return 0; }
dc() { docker compose "$@"; }
mint() {  # <NAME> <value>: masked first, then written to owner.env, then set in this shell
  mask "$2"
  ( umask 077; printf '%s=%s\n' "$1" "$2" >> "$ENVF" )
  export "$1=$2"
}
put() {  # <NAME> <value>: like mint, for a value that holds a space (single-quoted in the file)
  ( umask 077; printf "%s='%s'\n" "$1" "$2" >> "$ENVF" )
  export "$1=$2"
}
envget() { tr -d '\r' < "$DEPLOY/.env" | awk -v n="$1" 'index($0, n "=") == 1 { sub(/^[^=]*=/, ""); print; exit }' | sed "s/^'//; s/'\$//"; }
envset() {  # <NAME> <value>: the line NAME= of deploy/.env gets the value (added when the line is not there: a commented optional dial)
  NAME="$1" VAL="$2" awk 'BEGIN { n = ENVIRON["NAME"]; v = ENVIRON["VAL"]; done = 0 } index($0, n "=") == 1 { print n "=" v; done = 1; next } { print } END { if (!done) print n "=" v }' "$DEPLOY/.env" > "$DEPLOY/.env.tmp" && mv "$DEPLOY/.env.tmp" "$DEPLOY/.env"
}
psql_su() { dc exec -T postgres psql -X -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -tAc "$1"; }

# the stand-ins: the database and the sign-in service of the owner's Supabase project, and a login in it
standins() {  # <yes|no>: whether the mail sink is wanted too
  dc up -d --wait --wait-timeout 300 postgres || fail "the stand-in database did not become healthy"
  n="$(psql_su "SELECT count(*) FROM pg_namespace WHERE nspname IN ('platform', 'verify', 'send_managed', 'send_byo')")" || fail "could not ask the stand-in database"
  [ "$n" = 0 ] || fail "the stand-in database is not fresh ($n of the platform's and the modules' schemas exist): a clean install starts from an empty project"
  say "   the stand-in database is fresh: none of the schemas platform, verify, send_managed, send_byo exists"
  printf '%s\n' '\getenv pw CI_GOTRUE_DB_PASSWORD' "ALTER ROLE supabase_auth_admin PASSWORD :'pw';" | dc exec -T -e CI_GOTRUE_DB_PASSWORD postgres psql -X -q -U supabase_admin -d postgres -v ON_ERROR_STOP=1 >/dev/null \
    || fail "could not give the sign-in service's database role its password"
  if [ "$1" = yes ]; then dc up -d --wait --wait-timeout 240 gotrue sink || fail "the sign-in service or the sink did not become healthy"; else dc up -d --wait --wait-timeout 240 gotrue || fail "the sign-in service did not become healthy"; fi
  say "   the stand-in sign-in service is healthy (it made the auth schema the platform's first migration needs)"
  body="$(jq -nc --arg e "ci-install-admin@example.test" --arg p "$CI_ADMIN_PASSWORD" '{email:$e, password:$p, email_confirm:true}')"
  id="$(GT_BODY="$body" dc exec -T -e GT_BODY -e CI_SERVICE_KEY gotrue sh -c 'wget -q -O - --header "Authorization: Bearer $CI_SERVICE_KEY" --header "Content-Type: application/json" --post-data "$GT_BODY" http://127.0.0.1:9999/admin/users' | jq -r '.id // empty')"
  case "$id" in ????????-????-????-????-????????????) ;; *) fail "the sign-in service did not return an id for the administrator's login";; esac
  sed -i '/^AUTH_USER_ID=/d' "$ENVF"
  mint AUTH_USER_ID "$id"
  say "   the administrator's login exists at the stand-in sign-in service (its id is in AUTH_USER_ID)"
}

for t in docker openssl jq node awk sed; do command -v "$t" >/dev/null 2>&1 || fail "$t is not installed"; done
[ -f "$DEPLOY/.env" ] || fail "deploy/.env does not exist: the bundle's secrets step (deploy/init-secrets.sh) has to run before the owner's role"

case "${1:-}" in
  bundle)
    say "== OWNER'S ROLE (not a step of a document): the values only the owner knows, and the owner's accounts, as stand-ins"
    [ ! -e "$ENVF" ] || fail "$ENVF exists: this step runs once per job"
    mkdir -p "$RUN"; chmod 700 "$RUN"; ( umask 077; : > "$ENVF" )
    mint CI_DB_PASSWORD "$(openssl rand -hex 16)"
    mint CI_GOTRUE_DB_PASSWORD "$(openssl rand -hex 16)"
    mint CI_JWT_SECRET "$(openssl rand -hex 32)"
    mint CI_ADMIN_PASSWORD "$(openssl rand -hex 12)"
    CI_ANON="$(E2E_JWT_SECRET="$CI_JWT_SECRET" node "$ROOT/tests/harness/e2e/jwt.mjs" anon 86400)" || fail "could not mint the anon key (tests/harness/e2e/jwt.mjs)"
    CI_SERVICE="$(E2E_JWT_SECRET="$CI_JWT_SECRET" node "$ROOT/tests/harness/e2e/jwt.mjs" service_role 7200)" || fail "could not mint the service-role key (tests/harness/e2e/jwt.mjs)"
    mint CI_ANON_KEY "$CI_ANON"; mint CI_SERVICE_KEY "$CI_SERVICE"
    put CI_UID "$(id -u)"; put CI_GID "$(id -g)"
    CI_SINK_CERT_DIR="$RUN/sink"; mkdir -p "$CI_SINK_CERT_DIR"; chmod 700 "$CI_SINK_CERT_DIR"
    ( umask 077; openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=sink" -addext "subjectAltName=DNS:sink" -keyout "$CI_SINK_CERT_DIR/sink.key" -out "$CI_SINK_CERT_DIR/sink.crt" >/dev/null 2>&1 ) || fail "could not make the sink's certificate"
    put CI_SINK_CERT_DIR "$CI_SINK_CERT_DIR"
    BACKUP_DIR="$RUN/backup"; mkdir -p "$BACKUP_DIR"; chmod 755 "$BACKUP_DIR"
    printf 'epoch=%s\n' "$(date +%s)" > "$BACKUP_DIR/last_success"; chmod 644 "$BACKUP_DIR/last_success"
    put BACKUP_DIR "$BACKUP_DIR"
    put COMPOSE_FILE "docker-compose.yml:ci/docker-compose.ci.yml"
    mint DB_MIGRATE_PASSWORD "$CI_DB_PASSWORD"
    put ADMIN_NAME "CI Install"
    # the lines init-secrets.sh leaves empty (it lists them), filled the way a Supabase project's values would be; the names only are printed
    for kv in PLATFORM_DOMAIN=localhost ACME_EMAIL=ci@example.test DB_HOST=postgres DB_SSLMODE=disable PLATFORM_GOTRUE_URL=http://gotrue:9999 PLATFORM_JWT_ISSUER=http://gotrue:9999/auth/v1 PLATFORM_VERSION=ci-install; do
      envset "${kv%%=*}" "${kv#*=}"; say "   deploy/.env: ${kv%%=*} set"
    done
    envset DB_MIGRATE_PASSWORD "$CI_DB_PASSWORD"; say "   deploy/.env: DB_MIGRATE_PASSWORD set"
    envset PLATFORM_PUBLIC_SUPABASE_ANON_KEY "$CI_ANON"; say "   deploy/.env: PLATFORM_PUBLIC_SUPABASE_ANON_KEY set"
    envset PLATFORM_GOTRUE_SERVICE_KEY "$CI_SERVICE"; say "   deploy/.env: PLATFORM_GOTRUE_SERVICE_KEY set"
    envset PLATFORM_JWT_SECRET "$CI_JWT_SECRET"; say "   deploy/.env: PLATFORM_JWT_SECRET set"
    envset BACKUP_DIR "$BACKUP_DIR"; say "   deploy/.env: BACKUP_DIR set"
    # production stays production: the limiter is on and the limits are high enough for a check that makes a few requests from one address (as deploy/ci/smoke.sh)
    for r in LOGIN_PER_MINUTE_IP LOGIN_PER_MINUTE_ACCOUNT REFRESH_PER_MINUTE_IP SESSION_PER_MINUTE_IP API_PER_MINUTE_USER API_ANON_PER_MINUTE_IP ADMIN_PER_MINUTE; do envset "PLATFORM_RATE_$r" 100000; done
    say "   deploy/.env: the seven rate limits set high (the limiter stays on)"
    chmod 600 "$DEPLOY/.env"
    for n in PLATFORM_DOMAIN EDGE_SUBNET PLATFORM_M1_OPERATOR_KEY M1_OPERATOR_KEY_HASH PLATFORM_JWT_ISSUER DB_HOST; do [ -n "$(envget "$n")" ] || fail "deploy/.env has no $n after the owner's values"; done
    dc config --quiet || fail "docker compose cannot read the bundle with the CI override and this deploy/.env"
    say "   the bundle and the stand-ins' override read together"
    dc build sink > "$RUN/build-sink.log" 2>&1 || { tail -30 "$RUN/build-sink.log" | sed 's/^/build sink | /'; fail "could not build the sink"; }
    standins yes
    ;;
  database)
    say "== OWNER'S ROLE (Step 1 of Docs/install.md, not a command of it): a fresh Supabase project, and what the owner's shell holds"
    [ -f "$ENVF" ] || fail "$ENVF does not exist: the bundle's owner role runs first (it minted this run's secrets)"
    set -a; . "$ENVF"; set +a
    dc down -v --remove-orphans --timeout 30 >/dev/null 2>&1 || fail "could not take the first stand-ins down"
    say "   the first database and the bundle are gone (docker compose down -v)"
    standins no
    cid="$(dc ps -q postgres)"; [ -n "$cid" ] || fail "no container for the stand-in database"
    ip="$(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{if eq $k "coldmail_egress"}}{{$v.IPAddress}}{{end}}{{end}}' "$cid")"
    case "$ip" in [0-9]*.[0-9]*.[0-9]*.[0-9]*) ;; *) fail "could not read the stand-in database's address on the egress network (got '$ip')";; esac
    mask "$ip"
    mint MIGRATE_DATABASE_URL "postgres://postgres:${CI_DB_PASSWORD}@${ip}:5432/postgres?sslmode=disable"
    for n in PLATFORM_APP_PASSWORD M1_APP_PASSWORD M2_APP_PASSWORD M3_APP_PASSWORD; do
      v="$(envget "$n")"; [ -n "$v" ] || fail "deploy/.env has no $n"
      sed -i "/^$n=/d" "$ENVF"; mint "$n" "$v"
    done
    say "   the migrating connection string, the four application passwords (from deploy/.env) and the login's id are in the environment file (no value is printed)"
    ;;
  *) fail "usage: install-owner.sh bundle | database";;
esac
say "== OWNER'S ROLE done"
