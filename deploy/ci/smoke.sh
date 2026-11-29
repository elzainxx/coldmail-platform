#!/usr/bin/env bash
# deploy/ci/smoke.sh — bring the production bundle up FROM NOTHING and prove it through its public door (Phase 8, chunk C1). Run by the `deploy` workflow after `BUILD_NO_CACHE=1 bash deploy/build.sh`.
#
#   bash deploy/ci/smoke.sh
#
# WHAT IT DOES, in order. Every step is the operator's own: the bundle's init-secrets.sh and setup.sh run unmodified, and the stack is started with `docker compose up -d --no-build --wait`.
#   1. mints this run's secrets (mode 600 under a temp directory, masked in the log), makes deploy/.env with the bundle's own init-secrets.sh and fills in what a Supabase project would give;
#   2. starts what the cloud provides (deploy/ci/docker-compose.ci.yml: the Postgres and the sign-in service of the platform's other workflows, and the mail sink), runs setup.sh, makes the first administrator;
#   3. starts the bundle for the site `localhost` (Caddy makes its own certificate authority for it: the unmodified Caddyfile runs) in production mode with the rate limits HIGH, not off: the posture check of
#      the platform (the production refusals of internal/config/security.go) is exercised, not bypassed;
#   4. through https://localhost ONLY (the one door a customer has): the edge answers and its 404s, the headers (one HSTS, the platform's own Referrer-Policy kept), sign-in as a user made through the
#      sign-in service's admin API, a VERIFICATION job to completion with its results, a SEND job through module 2 to the sink, the message read back carrying ONE working unsubscribe link (header and body),
#      the link opened (a page that changes nothing) and pressed (one-click), the suppression seen in the user's list and honoured by the next preview, a wrong link a 404;
#   5. the request id from the edge in the platform's log and the edge's, and no secret (the user's password, the access token, the unsubscribe token, the keys) in the log of any service;
#   6. from OUTSIDE the stack: only caddy publishes a port and only 80 and 443 (two instruments: the containers' own port tables and a connection attempt to every port a service listens on), the edge
#      network holds only caddy and the platform, the internal network is internal.
# It prints one line per request with a short excerpt of the answer (never a token, password or key: tokens are cut out of what it prints), prints the log of every service when anything fails, and ALWAYS
# ends with `docker compose down -v`. It refuses to run when deploy/.env or deploy/secrets exists (it would have to delete a real installation).
#
# NOT PROVED HERE (printed at the end): a real Let's Encrypt certificate, a real Supabase project, a real sending provider, the browser, an administrator's second factor, module 3 and the verifier node.
set -euo pipefail
export LC_ALL=C

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY="$(cd "$HERE/.." && pwd)"
ROOT="$(cd "$DEPLOY/.." && pwd)"
cd "$DEPLOY"

STEP="start"; MADE_ENV=0; MADE_SECRETS=0; RUN=""; PASSED=0
say() { printf '%s\n' "$*"; }
step() { STEP="$*"; printf '\n== %s\n' "$*"; }
mask() { if [ "${GITHUB_ACTIONS:-}" = true ]; then printf '::add-mask::%s\n' "$1"; fi; return 0; }
fail() { printf 'smoke: FAILED at "%s": %s\n' "$STEP" "$*" >&2; exit 1; }
dc() { docker compose "$@"; }

dump_logs() {
  printf '\n==== the state and the log of every service (the run failed) ====\n'
  dc ps -a 2>&1 | sed 's/^/ps | /' || true
  local svc
  for svc in caddy platform m1 m2 m2-worker m3 m3-worker postgres gotrue sink; do
    printf '\n---- %s ----\n' "$svc"
    dc logs --no-color --tail 150 "$svc" 2>&1 || true
  done
}
cleanup() {
  local rc=$?
  set +e
  if [ "$rc" -ne 0 ] && [ "${DUMPED:-0}" = 0 ]; then DUMPED=1; dump_logs; fi
  say "== down -v"
  dc down -v --remove-orphans --timeout 30 >/dev/null 2>&1
  if [ "$MADE_ENV" = 1 ]; then rm -f "$DEPLOY/.env"; fi
  if [ "$MADE_SECRETS" = 1 ]; then rm -rf "$DEPLOY/secrets"; fi
  if [ -n "$RUN" ]; then rm -rf "$RUN"; fi
  if [ "$rc" -eq 0 ] && [ "$PASSED" = 1 ]; then say "smoke: PASSED"; fi
  exit "$rc"
}

# ── preflight ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step "preflight"
for t in docker openssl jq node curl python3 awk sed grep tr; do command -v "$t" >/dev/null 2>&1 || fail "$t is not installed"; done
docker compose version >/dev/null 2>&1 || fail "the docker compose plugin is not installed (Docker Compose v2 is required)"
[ ! -e "$DEPLOY/.env" ] || fail "deploy/.env exists: this script makes its own and deletes it afterwards, so it will not run beside a real installation"
[ ! -e "$DEPLOY/secrets" ] || fail "deploy/secrets exists: this script makes its own and deletes it afterwards, so it will not run beside a real installation"
for img in coldmail-platform coldmail-m1 coldmail-m2 coldmail-m2-worker coldmail-m3 coldmail-m3-worker coldmail-setup-m2 coldmail-setup-m3 coldmail-setup-platform coldmail-setup-m1; do
  docker image inspect "$img" >/dev/null 2>&1 || fail "the image $img does not exist: run BUILD_NO_CACHE=1 bash deploy/build.sh first"
done
RUN="$(mktemp -d)"; chmod 700 "$RUN"
trap cleanup EXIT
say "   run directory (mode 700): made; compose files: docker-compose.yml + ci/docker-compose.ci.yml"

# ── this run's secrets ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step "this run's secrets (mode 600, masked)"
CI_ENV="$RUN/ci.env"
( umask 077; : > "$CI_ENV" )
declare -A SECRET_NAMES=()
mint() {  # <variable> <value>: the value is masked before it is written anywhere
  mask "$2"
  ( umask 077; printf '%s=%s\n' "$1" "$2" >> "$CI_ENV" )
  SECRET_NAMES["$1"]=1
}
mint CI_DB_PASSWORD "$(openssl rand -hex 16)"
mint CI_GOTRUE_DB_PASSWORD "$(openssl rand -hex 16)"
mint CI_JWT_SECRET "$(openssl rand -hex 32)"
mint CI_USER_PASSWORD "$(openssl rand -hex 12)"
mint CI_ADMIN_PASSWORD "$(openssl rand -hex 12)"
mint CI_SMTP_SECRET "$(openssl rand -hex 12)"
set -a; . "$CI_ENV"; set +a
for n in "${!SECRET_NAMES[@]}"; do [ -n "${!n}" ] || fail "could not mint $n"; done
CI_ANON="$(E2E_JWT_SECRET="$CI_JWT_SECRET" node "$ROOT/tests/harness/e2e/jwt.mjs" anon 86400)" || fail "could not mint the anon key (tests/harness/e2e/jwt.mjs)"
CI_SERVICE="$(E2E_JWT_SECRET="$CI_JWT_SECRET" node "$ROOT/tests/harness/e2e/jwt.mjs" service_role 7200)" || fail "could not mint the service-role key (tests/harness/e2e/jwt.mjs)"
mint CI_ANON_KEY "$CI_ANON"; mint CI_SERVICE_KEY "$CI_SERVICE"
set -a; . "$CI_ENV"; set +a
CI_UID="$(id -u)"; CI_GID="$(id -g)"; export CI_UID CI_GID
CI_SINK_CERT_DIR="$RUN/sink"; export CI_SINK_CERT_DIR
mkdir -p "$CI_SINK_CERT_DIR"; chmod 700 "$CI_SINK_CERT_DIR"
( umask 077; openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=sink" -addext "subjectAltName=DNS:sink" -keyout "$CI_SINK_CERT_DIR/sink.key" -out "$CI_SINK_CERT_DIR/sink.crt" >/dev/null 2>&1 ) || fail "could not make the sink's certificate"
BACKUP_DIR="$RUN/backup"; export BACKUP_DIR
mkdir -p "$BACKUP_DIR"; chmod 755 "$BACKUP_DIR"
printf 'epoch=%s\n' "$(date +%s)" > "$BACKUP_DIR/last_success"; chmod 644 "$BACKUP_DIR/last_success"
say "   minted: 6 passwords and secrets, the anon key and the service-role key, a one-day certificate for the sink"

# ── deploy/.env, made by the bundle's own script ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step "deploy/init-secrets.sh, then the values a Supabase project would give"
MADE_ENV=1; MADE_SECRETS=1
bash "$DEPLOY/init-secrets.sh" > "$RUN/init-secrets.log" 2>&1 || { sed 's/^/init-secrets | /' "$RUN/init-secrets.log" | tail -20; fail "init-secrets.sh failed"; }
tail -n 3 "$RUN/init-secrets.log" | sed 's/^/   | /'
envset() {  # <NAME> <value>: set the line NAME= of deploy/.env (it is added when it is not there: the commented optional dials)
  NAME="$1" VAL="$2" awk 'BEGIN { n = ENVIRON["NAME"]; v = ENVIRON["VAL"]; done = 0 } index($0, n "=") == 1 { print n "=" v; done = 1; next } { print } END { if (!done) print n "=" v }' "$DEPLOY/.env" > "$DEPLOY/.env.tmp" && mv "$DEPLOY/.env.tmp" "$DEPLOY/.env"
}
envget() { tr -d '\r' < "$DEPLOY/.env" | awk -v n="$1" 'index($0, n "=") == 1 { sub(/^[^=]*=/, ""); print; exit }' | sed "s/^'//; s/'\$//"; }
envset PLATFORM_DOMAIN localhost
envset ACME_EMAIL ci@example.test
envset DB_HOST postgres
envset DB_SSLMODE disable
envset DB_MIGRATE_PASSWORD "$CI_DB_PASSWORD"
envset PLATFORM_GOTRUE_URL http://gotrue:9999
envset PLATFORM_PUBLIC_SUPABASE_ANON_KEY "$CI_ANON"
envset PLATFORM_GOTRUE_SERVICE_KEY "$CI_SERVICE"
envset PLATFORM_JWT_SECRET "$CI_JWT_SECRET"
envset PLATFORM_JWT_ISSUER http://gotrue:9999/auth/v1
envset PLATFORM_VERSION ci-smoke
envset BACKUP_DIR "$BACKUP_DIR"
# production stays production: the limiter is ON and the limits are high enough for a test that makes a hundred requests from one address
for r in LOGIN_PER_MINUTE_IP LOGIN_PER_MINUTE_ACCOUNT REFRESH_PER_MINUTE_IP SESSION_PER_MINUTE_IP API_PER_MINUTE_USER API_ANON_PER_MINUTE_IP ADMIN_PER_MINUTE; do envset "PLATFORM_RATE_$r" 100000; done
chmod 600 "$DEPLOY/.env"
for n in PLATFORM_DOMAIN EDGE_SUBNET PLATFORM_M1_OPERATOR_KEY M1_OPERATOR_KEY_HASH PLATFORM_JWT_ISSUER; do [ -n "$(envget "$n")" ] || fail "deploy/.env has no $n after init-secrets.sh"; done
export COMPOSE_FILE="docker-compose.yml:ci/docker-compose.ci.yml"
dc config --quiet || fail "docker compose cannot read the bundle with the CI override and this .env"
say "   deploy/.env ready (mode 600); the bundle and the override read"

# ── what the cloud provides ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step "the database, the sign-in service and the mail sink (deploy/ci/docker-compose.ci.yml)"
psql_su() { dc exec -T postgres psql -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -tAc "$1"; }
dc build sink > "$RUN/build-sink.log" 2>&1 || { tail -30 "$RUN/build-sink.log" | sed 's/^/build sink | /'; fail "could not build the sink"; }
dc up -d --wait --wait-timeout 300 postgres || fail "the database did not become healthy"
printf '%s\n' '\getenv pw CI_GOTRUE_DB_PASSWORD' "ALTER ROLE supabase_auth_admin PASSWORD :'pw';" | dc exec -T -e CI_GOTRUE_DB_PASSWORD postgres psql -X -q -U supabase_admin -d postgres -v ON_ERROR_STOP=1 >/dev/null \
  || fail "could not give the sign-in service's database role its password"
dc up -d --wait --wait-timeout 240 gotrue sink || fail "the sign-in service or the sink did not become healthy"
say "   postgres, gotrue and sink are healthy; nothing of the three publishes a port"

step "deploy/setup.sh (the real one): every database step, in order"
bash "$DEPLOY/setup.sh" --check
bash "$DEPLOY/setup.sh" > "$RUN/setup.log" 2>&1 || { sed 's/^/setup | /' "$RUN/setup.log" | tail -80; fail "setup.sh failed (its own step output is above)"; }
# setup.sh prints, for every step, its header and the last lines it ended with, and the platform's whole status: all of it is shown, so that one log says what every step did
tr -d '\r' < "$RUN/setup.log" | sed 's/^/   | /'
# the platform's status ends `summary: <n> applied, <m> pending`; setup.sh turns it into one line (this script must not grep the word PENDING: setup.sh's own header says it)
grep -qE '^   [0-9]+ platform migration\(s\) applied, none pending$' "$RUN/setup.log" || fail "setup.sh did not end with its line '<n> platform migration(s) applied, none pending' (the log above says what it did print)"
if tr -d '\r' < "$RUN/setup.log" | grep -qE 'summary: [0-9]+ applied, [1-9][0-9]* pending$'; then fail "the platform's status reports migrations that are not applied (the summary line above)"; fi

# users of the sign-in service, made through its admin API (the service-role key is the one the platform holds for invitations)
gt_create() {  # <email> <password variable name> -> prints the new user's id
  local body
  body="$(jq -nc --arg e "$1" --arg p "${!2}" '{email:$e, password:$p, email_confirm:true}')"
  GT_BODY="$body" dc exec -T -e GT_BODY -e CI_SERVICE_KEY gotrue sh -c 'wget -q -O - --header "Authorization: Bearer $CI_SERVICE_KEY" --header "Content-Type: application/json" --post-data "$GT_BODY" http://127.0.0.1:9999/admin/users' | jq -r '.id // empty'
}
ADMIN_EMAIL="ci-admin@example.test"; USER_EMAIL="ci-customer@example.test"
ADMIN_ID="$(gt_create "$ADMIN_EMAIL" CI_ADMIN_PASSWORD)"; USER_ID="$(gt_create "$USER_EMAIL" CI_USER_PASSWORD)"
case "$ADMIN_ID" in ????????-????-????-????-????????????) ;; *) fail "the sign-in service did not return an id for the administrator's login";; esac
case "$USER_ID" in ????????-????-????-????-????????????) ;; *) fail "the sign-in service did not return an id for the customer's login";; esac
say "   two logins made through the sign-in service's admin API"
dc --profile setup run --rm -T setup-platform create-first-admin --auth-user-id "$ADMIN_ID" --display-name "CI smoke" > "$RUN/first-admin.out" 2>&1 \
  || { grep -vi 'code' "$RUN/first-admin.out" | tail -10 | sed 's/^/first-admin | /'; fail "create-first-admin failed"; }
rm -f "$RUN/first-admin.out"
say "   the first administrator exists (its one-time enrolment code is not printed or kept)"

# the customer: a platform user row and credits through the LEDGER, as the harness's e2e stage makes its users (the console's invitation needs the administrator's second factor, which a shell cannot do)
psql_su "INSERT INTO public.users (id, auth_user_id, email) VALUES ('$USER_ID', '$USER_ID', '$USER_EMAIL')" >/dev/null || fail "could not make the customer's platform user"
for m in m1 m2; do
  n="$(psql_su "WITH i AS (INSERT INTO platform.ledger (user_id, module_id, kind, available_delta, acting_admin_id, reason, idempotency_key) SELECT '$USER_ID'::uuid, '$m', 'grant', 1000, a.id, 'the deploy smoke test funds its customer', 'ci-grant-$m-$USER_ID' FROM platform.admins a WHERE a.disabled_at IS NULL ORDER BY a.created_at, a.id LIMIT 1 RETURNING 1) SELECT count(*) FROM i")" || fail "could not grant credits at $m"
  [ "$n" = 1 ] || fail "the grant at $m wrote $n ledger row(s), want 1 (no active administrator)"
done
say "   the customer has a platform user row and 1000 credits at module 1 and at module 2"

# ── start the stack, as the operator does ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step "docker compose up -d --no-build --wait (the bundle: caddy, platform, three modules, two workers)"
dc up -d --no-build --wait --wait-timeout 420 || fail "the stack did not become healthy"
dc ps --format 'table {{.Service}}\t{{.Status}}' | sed 's/^/   /'
for s in caddy platform m1 m2 m2-worker m3 m3-worker; do
  [ "$(dc ps --status running --format '{{.Service}}' | grep -cx "$s")" = 1 ] || fail "$s is not running"
done

# module 2 for the customer: a dedicated pool and one sending account that names the sink (module 2's operator API, from inside: it is not public), and no pause between two sends
m2_call() {  # <METHOD> <PATH> <JSON body> -> M2_CODE, M2_BODY
  local out
  out="$(M2_BODY_IN="$3" M2_ADMIN_TOKEN="$(envget PLATFORM_M2_ADMIN_TOKEN)" dc exec -T -e M2_BODY_IN -e M2_ADMIN_TOKEN m2 sh -c 'curl -sS -m 30 -X "'"$1"'" -H "Authorization: Bearer $M2_ADMIN_TOKEN" -H "Content-Type: application/json" -d "$M2_BODY_IN" -w "\n%{http_code}" "http://127.0.0.1:8080'"$2"'"')" || true
  M2_CODE="${out##*$'\n'}"; M2_BODY="${out%$'\n'*}"
  printf '   module 2 %s %s -> %s\n' "$1" "$2" "$M2_CODE"
}
step "module 2: a pool and an account for the customer, the sink as its mail server"
SINK_IP="$(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{if eq $k "coldmail_egress"}}{{$v.IPAddress}}{{end}}{{end}}' "$(dc ps -q sink)")"
case "$SINK_IP" in [0-9]*.[0-9]*.[0-9]*.[0-9]*) ;; *) fail "could not read the sink's address on the egress network (got '$SINK_IP')";; esac
m2_call POST /v1/admin/pools "$(jq -nc --arg o "$USER_ID" '{kind:"dedicated", owner_user_id:$o, name:"ci smoke"}')"
[ "$M2_CODE" = 201 ] || fail "module 2 answered $M2_CODE to the pool (want 201)"
POOL_ID="$(printf '%s' "$M2_BODY" | jq -r '.id // empty')"; [ -n "$POOL_ID" ] || fail "module 2's answer to the pool has no id"
m2_call POST /v1/admin/accounts "$(jq -nc --arg p "$POOL_ID" --arg h "$SINK_IP" --arg s "$CI_SMTP_SECRET" '{pool_id:$p, smtp_host:$h, smtp_port:1025, smtp_username:"ci-smoke", smtp_secret:$s, from_address:"sender-ci@example.test", from_name:"CI Smoke", daily_limit:1000}')"
[ "$M2_CODE" = 201 ] || fail "module 2 answered $M2_CODE to the sending account (want 201)"
m2_call PUT /v1/admin/config/send_delay_min_sec '{"value":0}'; [ "$M2_CODE" = 200 ] || fail "module 2 refused send_delay_min_sec ($M2_CODE)"
m2_call PUT /v1/admin/config/send_delay_max_sec '{"value":0}'; [ "$M2_CODE" = 200 ] || fail "module 2 refused send_delay_max_sec ($M2_CODE)"

# ── through the public door ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step "the edge: Caddy's own certificate authority, the redirect, the 404s, the headers"
BASE="https://localhost"
wait_for() {  # <seconds> <what> <command...>
  local secs="$1" what="$2" i=0; shift 2
  while [ "$i" -lt "$secs" ]; do if "$@" >/dev/null 2>&1; then return 0; fi; i=$((i+3)); sleep 3; done
  fail "timed out after ${secs}s waiting for: $what"
}
wait_for 90 "Caddy's root certificate to exist" dc cp caddy:/data/caddy/pki/authorities/local/root.crt "$RUN/caddy-root.crt"
[ -s "$RUN/caddy-root.crt" ] || fail "could not copy Caddy's root certificate"
CURL=(curl -sS --max-time 120 --cacert "$RUN/caddy-root.crt")
HDR="$RUN/hdr.txt"; BODYF="$RUN/body.txt"
QUIET=0
excerpt() {  # <body file>: the first 200 bytes, one line, every token and secret-looking member cut out
  head -c 200 "$1" | tr '\r\n\t' '   ' | sed -E 's/"(access_token|refresh_token|token|password)" *: *"[^"]*"/"\1":"[cut]"/g; s#/u/[A-Za-z0-9_-]{20,}#/u/[token]#g'
}
call() {  # <METHOD> <PATH> [curl arguments] -> HTTP_CODE, HTTP_BODY; headers in $HDR
  local m="$1" p="$2"; shift 2
  HTTP_CODE="$("${CURL[@]}" -o "$BODYF" -D "$HDR" -w '%{http_code}' -X "$m" "$@" "$BASE$p")" || HTTP_CODE=000
  [ -f "$BODYF" ] || : > "$BODYF"
  HTTP_BODY="$(cat "$BODYF")"
  if [ "$QUIET" = 0 ]; then printf '   %s %s -> %s  %s\n' "$m" "$(printf '%s' "$p" | sed -E 's#/u/[A-Za-z0-9_-]{20,}#/u/[token]#')" "$HTTP_CODE" "$(excerpt "$BODYF")"; fi
}
expect() { [ "$HTTP_CODE" = "$1" ] || fail "${2:-the request} answered $HTTP_CODE, want $1"; }
hdr_count() { tr -d '\r' < "$HDR" | grep -ic "^$1:" || true; }
hdr_value() { tr -d '\r' < "$HDR" | awk -v n="$(printf '%s' "$1" | tr 'A-Z' 'a-z')" -F': ' 'tolower($1) == n { sub(/^[^:]*: */, ""); print; exit }'; }

call GET /healthz; expect 200 "the liveness route"
[ "$(hdr_count strict-transport-security)" = 1 ] || fail "the platform's answer carries $(hdr_count strict-transport-security) Strict-Transport-Security headers, want exactly 1 (one owner: the platform; Caddy adds none to its answers)"
[ "$(hdr_value strict-transport-security)" = "max-age=31536000; includeSubDomains" ] || fail "the Strict-Transport-Security value is not the platform's own"
[ "$(hdr_count x-content-type-options)" = 1 ] || fail "X-Content-Type-Options is not sent exactly once"
[ "$(hdr_count cache-control)" = 1 ] || fail "Cache-Control is not sent exactly once on the platform's answer"
[ "$(hdr_count access-control-allow-origin)" = 0 ] || fail "an Access-Control-Allow-Origin header is sent"
call GET /readyz; expect 404 "/readyz (never public)"
[ "$(hdr_count strict-transport-security)" = 1 ] || fail "Caddy's own 404 does not carry exactly one Strict-Transport-Security"
call GET /metrics; expect 404 "/metrics (never public)"
call GET /v1/me; expect 401 "an unauthenticated /v1/me"
call GET /v1/admin/ops/stuck-jobs
case "$HTTP_CODE" in 401|403) ;; *) fail "an unauthenticated admin route answered $HTTP_CODE, want 401 or 403";; esac
call POST /anything-else; expect 404 "a POST to a path that is not the platform's"
red="$("${CURL[@]}" -o /dev/null -w '%{http_code} %{redirect_url}' --max-redirs 0 http://localhost/some/path || true)"
printf '   GET http://localhost/some/path -> %s\n' "$red"
[ "$red" = "308 https://localhost/some/path" ] || fail "port 80 does not redirect to https (got '$red')"

step "sign-in through /session/login (a wrong password first)"
call POST /session/login -H 'Content-Type: application/json' --data "$(jq -nc --arg e "$USER_EMAIL" '{email:$e, password:"not-the-password"}')"; expect 401 "a wrong password"
call POST /session/login -H 'Content-Type: application/json' --data "$(jq -nc --arg e "$USER_EMAIL" --arg p "$CI_USER_PASSWORD" '{email:$e, password:$p}')"; expect 200 "the customer's sign-in"
TOKEN="$(printf '%s' "$HTTP_BODY" | jq -r '.access_token // empty')"; [ -n "$TOKEN" ] || fail "the sign-in answer has no access token"
mask "$TOKEN"
AUTH="$RUN/auth.hdr"; ( umask 077; printf 'Authorization: Bearer %s\n' "$TOKEN" > "$AUTH" )
A=(-H "@$AUTH")
J=(-H 'Content-Type: application/json')
call GET /v1/me "${A[@]}"; expect 200 "/v1/me"
[ "$(printf '%s' "$HTTP_BODY" | jq -r .email)" = "$USER_EMAIL" ] || fail "/v1/me names another address"
RID="$(hdr_value x-request-id)"; [ -n "$RID" ] || fail "the answer carries no X-Request-Id"
call GET /v1/admin/ops/stuck-jobs "${A[@]}"
case "$HTTP_CODE" in 401|403) ;; *) fail "a customer's token reached the admin API (answered $HTTP_CODE, want 401 or 403)";; esac
call GET /v1/balances "${A[@]}"; expect 200 "/v1/balances"
M1_START="$(printf '%s' "$HTTP_BODY" | jq -r '.modules.m1.available')"
[ "$M1_START" = 1000 ] || fail "the customer's module 1 balance is $M1_START, want 1000"

job_wait() {  # <job id> <seconds>: until the job leaves its working states
  local id="$1" secs="$2" i=0 st=""
  QUIET=1
  while [ "$i" -lt "$secs" ]; do
    call GET "/v1/jobs/$id" "${A[@]}"
    st="$(printf '%s' "$HTTP_BODY" | jq -r '.job.status // empty')"
    case "$st" in succeeded|failed|cancelled|expired) QUIET=0; JOB_STATUS="$st"; return 0;; esac
    i=$((i+3)); sleep 3
  done
  QUIET=0; fail "job $id did not finish within ${secs}s (last status '$st')"
}
run_job() {  # <create body> <idempotency key> -> JOB_ID, FINGERPRINT, JOB_STATUS (the job is created, previewed, confirmed and waited for)
  call POST /v1/jobs "${A[@]}" "${J[@]}" --data-binary "$1"; expect 201 "the job create"
  JOB_ID="$(printf '%s' "$HTTP_BODY" | jq -r '.job.id // empty')"; [ -n "$JOB_ID" ] || fail "the create answer has no job id"
  call POST "/v1/jobs/$JOB_ID/preview" "${A[@]}"; expect 200 "the preview"
  FINGERPRINT="$(printf '%s' "$HTTP_BODY" | jq -r '.job.preview.fingerprint // empty')"; [ -n "$FINGERPRINT" ] || fail "the preview has no fingerprint"
  call POST "/v1/jobs/$JOB_ID/confirm" "${A[@]}" "${J[@]}" -H "Idempotency-Key: $2" --data-binary "$(jq -nc --arg f "$FINGERPRINT" '{fingerprint:$f}')"; expect 200 "the confirm"
  job_wait "$JOB_ID" 360
}

step "a VERIFICATION job (module 1), to completion"
VERIFY_BODY="$(jq -nc '{module:"m1", rows:[{email:"ci-one@ci-smoke.test"},{email:"ci-two@ci-smoke.test"},{email:"ci-three@ci-smoke.test"},{email:"no-at-sign"}]}')"
run_job "$VERIFY_BODY" ci-smoke-verify
[ "$JOB_STATUS" = succeeded ] || fail "the verification job ended '$JOB_STATUS', want succeeded"
call GET "/v1/jobs/$JOB_ID/results" "${A[@]}"; expect 200 "the results"
[ "$(printf '%s' "$HTTP_BODY" | jq '.results | length')" = 4 ] || fail "the verification job has $(printf '%s' "$HTTP_BODY" | jq '.results | length') results, want 4 (three addresses and one malformed)"
call GET "/v1/jobs/$JOB_ID/results.csv" "${A[@]}"; expect 200 "the results download"
[ "$(wc -l < "$BODYF")" = 5 ] || fail "results.csv has $(wc -l < "$BODYF") lines, want 5 (a header and four results)"
call GET /v1/balances "${A[@]}"
M1_END="$(printf '%s' "$HTTP_BODY" | jq -r '.modules.m1.available')"; M1_RES="$(printf '%s' "$HTTP_BODY" | jq -r '.modules.m1.reserved')"
[ "$M1_RES" = 0 ] || fail "credits are still held after the job ended (reserved $M1_RES)"
say "   module 1 balance: $M1_START -> $M1_END (the reserve was settled; whatever the verdicts, nothing is left held)"

step "a SEND job (module 2), through the sink, with its unsubscribe link"
RCPT="ci-recipient@ci-smoke.test"
SEND_BODY="$(jq -nc --arg r "$RCPT" '{module:"m2", rows:[{email:$r, fields:{first_name:"Ann"}}], content:{subject:"Hello {{first_name}}", html:"<p>Hi {{first_name}}</p>", text:"Hi {{first_name}}"}}')"
run_job "$SEND_BODY" ci-smoke-send
[ "$JOB_STATUS" = succeeded ] || fail "the send job ended '$JOB_STATUS', want succeeded"
sink_api() { dc exec -T sink wget -q -O - "http://127.0.0.1:8025$1"; }
wait_for 120 "the message to reach the sink" sh -c "[ \"\$(docker compose exec -T sink wget -q -O - http://127.0.0.1:8025/api/messages | jq length)\" -ge 1 ]"
MSGS="$(sink_api /api/messages)"
printf '   the sink holds %s message(s); subject of the first: %s\n' "$(printf '%s' "$MSGS" | jq length)" "$(printf '%s' "$MSGS" | jq -r '.[0].subject')"
[ "$(printf '%s' "$MSGS" | jq length)" = 1 ] || fail "the sink holds $(printf '%s' "$MSGS" | jq length) messages, want exactly 1"
[ "$(printf '%s' "$MSGS" | jq -r '.[0].subject')" = "Hello Ann" ] || fail "the message's subject is not the rendered template"
[ "$(printf '%s' "$MSGS" | jq -r '.[0].to[0]')" = "$RCPT" ] || fail "the message went to another recipient"
sink_api "/api/message?seq=$(printf '%s' "$MSGS" | jq -r '.[0].seq')" > "$RUN/message.eml"
MIME_OUT="$(python3 -I -c '
import sys, re, email
from email import policy
m = email.message_from_bytes(sys.stdin.buffer.read(), policy=policy.default)
rx = re.compile(r"https://localhost/u/[A-Za-z0-9_-]{54}")
head = [x for h in (m.get_all("List-Unsubscribe") or []) for x in rx.findall(str(h))]
post = [str(h) for h in (m.get_all("List-Unsubscribe-Post") or [])]
parts = []
for p in m.walk():
    if p.get_content_maintype() == "text":
        try:
            parts.append(p.get_content())
        except Exception:
            parts.append("")
if len(set(head)) != 1:
    print("BAD the List-Unsubscribe header holds %d distinct links, want 1" % len(set(head)))
elif not any("One-Click" in h for h in post):
    print("BAD there is no List-Unsubscribe-Post: List-Unsubscribe=One-Click header")
elif len(parts) < 1:
    print("BAD the message has no text part")
elif any(head[0] not in t for t in parts):
    print("BAD a text part of the message does not show the link the header names (%d parts)" % len(parts))
else:
    print("OK " + head[0])
' < "$RUN/message.eml")" || fail "could not read the message"
case "$MIME_OUT" in OK\ *) ;; *) fail "the message is not as required: ${MIME_OUT#BAD }";; esac
UNSUB_URL="${MIME_OUT#OK }"; UNSUB_TOKEN="${UNSUB_URL##*/u/}"; mask "$UNSUB_TOKEN"
say "   the message carries one link, in the List-Unsubscribe header (with the one-click post header) and in every text part"

step "the unsubscribe link: the page changes nothing, the button records, a wrong link is a 404"
call GET "/u/$UNSUB_TOKEN"; expect 200 "the unsubscribe page"
grep -qi 'unsubscribe' "$BODYF" || fail "the unsubscribe page does not offer the button"
[ "$(hdr_count referrer-policy)" = 1 ] || fail "the unsubscribe page carries $(hdr_count referrer-policy) Referrer-Policy headers, want 1"
[ "$(hdr_value referrer-policy)" = "no-referrer" ] || fail "the unsubscribe page's Referrer-Policy is '$(hdr_value referrer-policy)', want the platform's own no-referrer (the edge must not replace it)"
call GET /v1/suppressions "${A[@]}"; expect 200 "the suppression list"
[ "$(printf '%s' "$HTTP_BODY" | jq '.entries | length')" = 0 ] || fail "opening the link already suppressed the address"
call POST "/u/$UNSUB_TOKEN" -H 'Content-Type: application/x-www-form-urlencoded' --data 'List-Unsubscribe=One-Click'; expect 200 "the one-click unsubscribe"
call POST "/u/$UNSUB_TOKEN" -H 'Content-Type: application/x-www-form-urlencoded' --data 'List-Unsubscribe=One-Click'; expect 200 "a repeated unsubscribe"
call GET /v1/suppressions "${A[@]}"; expect 200 "the suppression list"
[ "$(printf '%s' "$HTTP_BODY" | jq '.entries | length')" = 1 ] || fail "the suppression list holds $(printf '%s' "$HTTP_BODY" | jq '.entries | length') entries, want 1"
[ "$(printf '%s' "$HTTP_BODY" | jq -r '.entries[0].email')" = "$RCPT" ] || fail "the suppressed address is not the recipient's"
[ "$(printf '%s' "$HTTP_BODY" | jq -r '.entries[0].source')" = unsubscribe ] || fail "the suppression's source is not 'unsubscribe'"
call GET "/u/$(printf 'A%.0s' $(seq 1 54))"; expect 404 "a link that is wrong"
call POST /v1/jobs "${A[@]}" "${J[@]}" --data-binary "$SEND_BODY"; expect 201 "a second send job to the same address"
J2="$(printf '%s' "$HTTP_BODY" | jq -r '.job.id')"
call POST "/v1/jobs/$J2/preview" "${A[@]}"; expect 200 "its preview"
[ "$(printf '%s' "$HTTP_BODY" | jq -r '.job.preview.suppressed')" = 1 ] || fail "the next preview does not see the address as suppressed"
[ "$(printf '%s' "$HTTP_BODY" | jq -r '.job.preview.units')" = 0 ] || fail "the next preview would still send to the suppressed address"
call POST "/v1/jobs/$J2/discard" "${A[@]}"; expect 200 "discarding the second job"

step "the logs: the request id from the edge, and no secret in any service's log"
for svc in caddy platform; do
  dc logs --no-color --no-log-prefix "$svc" > "$RUN/log-$svc.txt" 2>&1 || true
  grep -qF "$RID" "$RUN/log-$svc.txt" || fail "the request id of /v1/me ('$RID') is not in the $svc log: the edge's id did not reach the platform's log, or the platform did not believe it (PLATFORM_TRUSTED_PROXIES)"
done
say "   the request id of one /v1/me call is in the edge's log and in the platform's"
dc exec -T platform wget -q -O - http://127.0.0.1:9100/metrics > "$RUN/metrics.txt" || fail "the platform's metrics listener does not answer inside the stack"
grep -q '^coldmail_build_info{.*version="ci-smoke"' "$RUN/metrics.txt" || fail "the metrics do not carry the build label PLATFORM_VERSION"
grep -q '^coldmail_backup_marker_present 1' "$RUN/metrics.txt" || fail "the platform did not read the backup marker through its read-only mount"
say "   the metrics answer on :9100 inside the stack, name the version and see the backup marker"
for svc in caddy platform m1 m2 m2-worker m3 m3-worker; do dc logs --no-color --no-log-prefix "$svc" > "$RUN/log-$svc.txt" 2>&1 || true; done
# the secrets of this run, one per line (an empty line would match every line of every log, so empty ones are dropped and the number is asserted)
{ printf '%s
' "$CI_USER_PASSWORD" "$CI_ADMIN_PASSWORD" "$CI_SMTP_SECRET" "$CI_JWT_SECRET" "$TOKEN" "$UNSUB_TOKEN" "$CI_SERVICE" "$(envget PLATFORM_UNSUBSCRIBE_SECRET)" "$(envget M1_PEPPER)" "$(envget PLATFORM_M2_ADMIN_TOKEN)" "$(envget PLATFORM_M1_OPERATOR_KEY)" "$(envget M2_WORKER_TOKEN)"; } | grep -v '^$' > "$RUN/canaries.txt" || true
ncanary="$(grep -c . "$RUN/canaries.txt" || true)"
[ "$ncanary" = 12 ] || fail "the leak scan has $ncanary secrets to look for, want 12: it would look for nothing (an empty value was dropped)"
leaks=0
for svc in caddy platform m1 m2 m2-worker m3 m3-worker; do
  if grep -qFf "$RUN/canaries.txt" "$RUN/log-$svc.txt"; then printf '   LEAK: a secret of this run is in the %s log
' "$svc"; leaks=$((leaks+1)); fi
  [ -s "$RUN/log-$svc.txt" ] || fail "the $svc log is empty: the leak scan would read nothing"
done
[ "$leaks" = 0 ] || fail "$leaks service log(s) hold a secret of this run (the values are not printed)"
say "   $ncanary secrets of this run (the password, the access token, the unsubscribe token, the keys, the pepper, the operator keys) were searched for in 7 service logs: none found"

step "from OUTSIDE: only caddy publishes a port, and only 80 and 443"
pub="$(for c in $(dc ps -aq); do n="$(docker inspect -f '{{index .Config.Labels "com.docker.compose.service"}}' "$c")"; docker inspect -f '{{range $p, $b := .NetworkSettings.Ports}}{{range $b}}{{.HostPort}} {{end}}{{end}}' "$c" | tr ' ' '\n' | { grep . || true; } | sort -u | sed "s/^/$n /"; done | sort -u)"   # a container that publishes nothing makes `grep .` exit 1: under pipefail that killed the script silently (the first full run of this step did)
printf '%s\n' "$pub" | sed 's/^/   published: /'
[ "$pub" = "$(printf 'caddy 443\ncaddy 80')" ] || fail "the published ports are not exactly caddy's 80 and 443 (see the list above)"
HOST_IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
probed=0
for port in 8080 8081 8443 8444 9100 3000 5432 9999 8025 1025; do
  for addr in 127.0.0.1 $HOST_IP; do
    [ -n "$addr" ] || continue
    rc=0; curl -sS --connect-timeout 2 --max-time 4 -o /dev/null "http://$addr:$port/" >/dev/null 2>&1 || rc=$?
    probed=$((probed+1))
    case "$rc" in 7|28) ;; *) fail "something answers (curl exit $rc) at $addr:$port from outside the stack: no service port may be reachable from the host";; esac
  done
done
say "   $probed connection attempts to the ports the modules, the platform's metrics, the database, the sign-in service and the sink listen on: every one refused or silent (host address '${HOST_IP:-none found}')"
edge_members="$(docker network inspect coldmail_edge -f '{{range .Containers}}{{.Name}} {{end}}' | tr ' ' '\n' | grep . | sed -E 's/^coldmail-//; s/-[0-9]+$//' | sort | tr '\n' ' ')"
[ "$edge_members" = "caddy platform " ] || fail "the edge network holds '$edge_members', want exactly caddy and platform"
[ "$(docker network inspect coldmail_internal -f '{{.Internal}}')" = true ] || fail "the internal network is not internal"
say "   the edge network holds caddy and platform only; the internal network is internal (no route out)"

PASSED=1
step "done"
say "   NOT PROVED HERE: a real Let's Encrypt certificate (Caddy used its own authority for localhost), a real Supabase project, a real sending provider, a browser, an administrator's second factor, module 3 and the verifier node (deploy/m1-node), the backup scripts"
