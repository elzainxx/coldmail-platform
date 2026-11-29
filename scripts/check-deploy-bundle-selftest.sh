#!/usr/bin/env bash
# check-deploy-bundle-selftest.sh — the paired control of scripts/check-deploy-bundle.sh. It takes the REAL files of the bundle (deploy/, the two documents the gate reads, the dial sources of internal/config) as the
# green baseline, proves the gate is green on them, then breaks ONE thing at a time on a fresh copy and requires the gate to go red FOR THE NAMED REASON (exit status 1 and the reason text in its output).
# A case whose edit changes nothing fails the selftest (a mutation that did not happen would pass for the wrong reason). The selftest has a floor on its case count, and a control that proves its own
# assertion can fail (a wrong expected reason must be refused).
set -u
export LC_ALL=C
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/.." && pwd)"
GATE="$HERE/check-deploy-bundle.sh"
MIN_CASES=40
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
BASE="$T/base"; W="$T/work"
mkdir -p "$BASE/Docs" "$BASE/internal/config"
cp -r "$REPO/deploy" "$BASE/deploy"; rm -rf "$BASE/deploy/backup" "$BASE/deploy/.build" "$BASE/deploy/secrets"
rm -f "$BASE/deploy/.env"
cp "$REPO/Docs/config-reference.md" "$REPO/Docs/runbook.md" "$BASE/Docs/"
mkdir -p "$BASE/db/install"; cp "$REPO"/db/install/*.sql "$BASE/db/install/"
for f in "$REPO"/internal/config/*.go; do case "$f" in *_test.go) ;; *) cp "$f" "$BASE/internal/config/";; esac; done

pass=0; failn=0; ncases=0; nran=0
# SELFTEST_SHARD=<i>/<m> runs only the cases whose number is i modulo m (a run of every case is slow on a machine where a process is dear: m shards run side by side). Every shard still counts
# every case, so the floor holds in each; the default 0/1 runs them all, and CI runs it so.
SHARD="${SELFTEST_SHARD:-0/1}"; SHARD_N="${SHARD%/*}"; SHARD_M="${SHARD#*/}"
case "$SHARD_N$SHARD_M" in *[!0-9]*|'') echo "SELFTEST: SELFTEST_SHARD must look like 2/6"; exit 2;; esac
[ "$SHARD_M" -ge 1 ] && [ "$SHARD_N" -lt "$SHARD_M" ] || { echo "SELFTEST: SELFTEST_SHARD i/m needs 0 <= i < m"; exit 2; }
mine() { [ $((ncases % SHARD_M)) -eq "$SHARD_N" ]; }   # is the case just counted this shard's
note_fail() { echo "  FAIL: $*"; failn=$((failn+1)); }

# assert_red <name> <root> <reason>: the gate on <root> exits 1 and says <reason>
assert_red() {
  local name="$1" root="$2" reason="$3" out rc
  out="$(bash "$GATE" --root "$root" 2>&1)"; rc=$?
  if [ "$rc" -ne 1 ]; then note_fail "$name: the gate exited $rc, want 1 (RED)"; return 1; fi
  if ! printf '%s\n' "$out" | grep -qF -- "$reason"; then note_fail "$name: the gate is red but not for '$reason'"; printf '%s\n' "$out" | grep 'RED' | head -3 | sed 's/^/       got: /'; return 1; fi
  return 0
}
# case <name> <file> <sed expression> <reason>: one edit of one file of a fresh copy
case_sed() {
  local name="$1" file="$2" expr="$3" reason="$4" b a
  ncases=$((ncases+1)); mine || return 0; nran=$((nran+1))
  rm -rf "$W"; cp -r "$BASE" "$W"
  b="$(cksum < "$W/$file")"; sed -i -e "$expr" "$W/$file"; a="$(cksum < "$W/$file")"
  if [ "$a" = "$b" ]; then note_fail "$name: the edit changed nothing in $file (the selftest's pattern is stale)"; return; fi
  if assert_red "$name" "$W" "$reason"; then pass=$((pass+1)); echo "  ok  $name"; fi
}
case_rm() {   # <name> <file> <reason>
  ncases=$((ncases+1)); mine || return 0; nran=$((nran+1)); rm -rf "$W"; cp -r "$BASE" "$W"; rm -f "$W/$2"
  if assert_red "$1" "$W" "$3"; then pass=$((pass+1)); echo "  ok  $1"; fi
}
HEX64="$(printf '0%.0s' $(seq 1 64))"

echo "== control: the baseline is green"
out="$(bash "$GATE" --root "$BASE" 2>&1)"; rc=$?
if [ "$rc" -ne 0 ]; then echo "SELFTEST FAILED: the gate is red on the real bundle ($rc):"; printf '%s\n' "$out" | grep -E 'RED|check-deploy' | head -8; exit 1; fi
printf '%s\n' "$out" | grep -q 'check-deploy-bundle: OK' || { echo "SELFTEST FAILED: the baseline did not say OK"; exit 1; }
printf '%s\n' "$out" | grep -q '^NOT CHECKED:' || { echo "SELFTEST FAILED: the gate does not print what it did not check"; exit 1; }
echo "  ok  the real bundle is green and the gate prints its NOT CHECKED line"
echo "== control: the assertion can fail (a wrong reason, and a green root, are both refused)"
rm -rf "$W"; cp -r "$BASE" "$W"; sed -i -e 's/^      - internal$/      - internal\n      - edge/' "$W/deploy/docker-compose.yml"
if ( failn=0; assert_red control "$W" "a reason the gate never says" >/dev/null 2>&1 ); then echo "SELFTEST FAILED: assert_red accepted a reason the gate did not give"; exit 1; fi
if ( failn=0; assert_red control "$BASE" "anything" >/dev/null 2>&1 ); then echo "SELFTEST FAILED: assert_red accepted a green root"; exit 1; fi
echo "  ok  assert_red refuses a wrong reason and a green gate"

echo "== every reject case: one break, one reason"
C=deploy/docker-compose.yml
# --- the ports and the networks
case_sed "m1 publishes a port"                 $C 's/^    build: \*m1-build$/&\n    ports:\n      - "8080:8080"/' "publishes a host port"
case_sed "caddy publishes a third port"        $C 's/^      - "443:443"$/&\n      - "8081:8081"/' "caddy publishes"
case_sed "caddy publishes one port only"       $C '/^      - "443:443"$/d' "caddy publishes"
case_sed "caddy on a host address"             $C 's/^      - "80:80"$/      - "127.0.0.1:80:80"/' "caddy publishes"
case_sed "a service on the host network"       $C 's/^    build: \*m1-build$/&\n    network_mode: host/' "sets network_mode"
case_sed "a module on the edge network"        $C '/^  m2:$/,/^  m2-worker:$/ s/^      - internal$/      - internal\n      - edge/' "service m2 is on the edge network"
case_sed "the internal network is not internal" $C 's/^    internal: true$/    internal: false/' "is not 'internal: true'"
case_sed "no fixed edge subnet"                $C 's/^        - subnet: .*$/        - subnet: 172.30.1.0\/24/' "no fixed subnet from EDGE_SUBNET"
# --- images
case_sed "an image without its digest"        $C 's/caddy:2.11.9-alpine@sha256:[0-9a-f]*/caddy:2.11.9-alpine/' "is not name:tag@sha256"
case_sed "an image by variable"               $C 's/^    image: caddy:.*$/    image: ${CADDY_IMAGE:-caddy:2}/' "is not name:tag@sha256"
case_sed "both image and build"               $C "/^  m3:\$/,/^  m3-worker:\$/ s/^    build:\$/    image: x:1@sha256:$HEX64\n    build:/" "has image=1 and build=1"
# --- what every runtime service has
case_sed "no healthcheck"                     $C '/^  m1:$/,/^  # ── module 2/ { /^    healthcheck:$/,/^      start_period: 30s$/d }' "service m1 has no healthcheck"
case_sed "no restart policy"                  $C '/^  m1:$/,/^  # ── module 2/ s/^    restart: unless-stopped$/    restart: "no"/' "has no restart policy"
case_sed "no stop_grace_period"               $C '/^  m3-worker:$/,/^  # ── one-shot/ { /^    stop_grace_period:/d }' "service m3-worker has no stop_grace_period"
case_sed "no logging anchor"                  $C '/^  m2-worker:$/,/^  # ── module 3/ { /^    logging: \*logging$/d }' "service m2-worker does not name the logging anchor"
case_sed "no memory limit"                    $C '/^  m2:$/,/^  m2-worker:$/ { /^    mem_limit:/d }' "service m2 has no mem_limit"
case_sed "a writable root file system"        $C '/^  m1:$/,/^  # ── module 2/ s/^    read_only: true$/    read_only: false/' "service m1 lacks read_only"
case_sed "a capability left"                  $C '/^  m1:$/,/^  # ── module 2/ { /^      - ALL$/d }' "service m1 does not drop every capability"
case_sed "a dependency that does not wait"    $C '0,/^        condition: service_healthy$/ s//        condition: service_started/' "does not wait for service_healthy"
case_sed "a setup step that restarts"         $C '/^  setup-psql:$/,/^  setup-platform:$/ s/^    restart: "no"$/    restart: unless-stopped/' "setup step setup-psql lacks restart"
# --- the stop periods
case_sed "a grace not longer than the drain"  $C 's/stop_grace_period: 60s   # drain 30s/stop_grace_period: 30s   # drain 30s/' "is not longer than the 30s it needs to drain"
case_sed "a grace comment without a drain"    $C 's/# drain 5s: control-plane/# control-plane/' "does not say how long the service takes to drain"
case_sed "the platform's own dial raised"     $C 's/^      PLATFORM_ENV: production$/&\n      PLATFORM_SHUTDOWN_TIMEOUT_SEC: "90"/' "is not longer than PLATFORM_SHUTDOWN_TIMEOUT_SEC"
case_sed "README table says another period"   deploy/README.md 's/^| `platform` | 60 s |/| `platform` | 90 s |/' "says platform stops in 90s"
# --- production and the platform's refusals
case_sed "PLATFORM_ENV is not production"     $C 's/^      PLATFORM_ENV: production$/      PLATFORM_ENV: staging/' "not the literal 'production'"
case_sed "the limiter can be switched off"    $C 's/^      PLATFORM_ENV: production$/&\n      PLATFORM_RATE_LIMIT_ENABLED: ${PLATFORM_RATE_LIMIT_ENABLED:-true}/' "must offer no way to switch the rate limiter off"
case_sed "no token issuer"                    $C '/^      PLATFORM_JWT_ISSUER:/d' "refuses to start in production without"
case_sed "no trusted proxies"                 $C '/^      PLATFORM_TRUSTED_PROXIES:/d' "refuses to start in production without"
case_sed "no public base address"             $C '/^      PLATFORM_PUBLIC_BASE_URL:/d' "refuses to start in production without"
case_sed "no key source at all"               $C '/^      PLATFORM_JWKS_URL:/d; /^      PLATFORM_JWT_SECRET:/d' "refuses to start in production without"
case_sed "the metrics listener is not set"    $C '/^      PLATFORM_METRICS_ADDR:/d' "does not set PLATFORM_METRICS_ADDR"
case_sed "the metrics port is published"      $C '/^  platform:$/,/^  # ── module 1/ s/^    mem_limit: 768m$/&\n    ports:\n      - "9100:9100"/' "publishes the metrics port 9100"
# --- the variables
case_sed "a variable the template lacks"      deploy/.env.example '/^M3_ADMIN_KEY_HASH=$/d' 'which deploy/.env.example does not list'
case_sed "a variable nothing uses"            deploy/.env.example '$a UNUSED_THING=' 'which docker-compose.yml does not use'
case_sed "a required variable only commented" deploy/.env.example 's/^PLATFORM_JWT_ISSUER=$/# PLATFORM_JWT_ISSUER=/' 'not an active line of .env.example'
case_sed "a value in the template"            deploy/.env.example 's/^ACME_EMAIL=$/ACME_EMAIL=ops@example.test/' 'gives a variable a value'
# the secret-shaped values are built here at run time and never written in this file (a token-shaped string in a committed file is a finding of the secret scan)
FAKE_HEX="$(printf '%s' 0123 4567 89ab cdef 0123 4567 89ab cdef 0123 4567 89ab cdef)"
FAKE_TOKEN="gh""p_$(printf 'a%.0s' $(seq 1 24))"
case_sed "a secret-shaped value"              deploy/.env.example "s/^M1_PEPPER=\$/M1_PEPPER=$FAKE_HEX/" 'looks like a secret'
case_sed "a secret in a commented default"    deploy/.env.example "s/^# PLATFORM_HSTS=on\$/# PLATFORM_HSTS=$FAKE_TOKEN/" 'looks like a secret'
# --- the Caddyfile
K=deploy/Caddyfile
case_sed "a second upstream"                  $K 's/reverse_proxy platform:8080 {/reverse_proxy m2:8080 {/' "the only upstream is platform:8080"
case_sed "a route for the metrics port"       $K 's/^\treverse_proxy platform:8080 {$/&\n\t\t# upstream platform:9100/; s/^\t\ttransport http {$/\t\theader_up X-Metrics-Port 9100\n&/' "names the metrics port 9100"
case_sed "an unconditional Referrer-Policy"   $K 's/^\t\t-Server$/\t\tReferrer-Policy same-origin\n&/' "Referrer-Policy without the ? prefix"
case_sed "an unconditional CSP"               $K 's/^\t\t-Server$/\t\tContent-Security-Policy "default-src self"\n&/' "Content-Security-Policy without the ? prefix"
case_sed "a second HSTS value"                $K 's/^\t\t-Server$/\t\tStrict-Transport-Security "max-age=1"\n&/' "Strict-Transport-Security without the ? prefix"
case_sed "a CORS header"                      $K 's/^\t\t-Server$/\t\tAccess-Control-Allow-Origin *\n&/' "Access-Control-"
case_sed "a Cache-Control header"             $K 's/^\t\t-Server$/\t\tCache-Control no-cache\n&/' "Cache-Control"
case_sed "a Permissions-Policy header"        $K 's/^\t\t-Server$/\t\tPermissions-Policy camera=()\n&/' "Permissions-Policy"
case_sed "no request id for the platform"     $K '/header_up X-Request-Id/d' "does not hand the platform a fresh X-Request-Id"
case_sed "/metrics no longer a 404"           $K 's#^\t@never_public path /readyz /readyz/\* /metrics /metrics/\*#\t@never_public path /readyz /readyz/*#' "does not answer /metrics itself"
case_sed "a variable the caddy service lacks" $K 's/^\temail {\$ACME_EMAIL}$/&\n\tadmin {$NOT_PASSED}/' "is not an environment variable of the caddy service"
# --- setup.sh, init-secrets.sh, the runbook
case_sed "setup.sh runs a service that is not there" deploy/setup.sh 's/ setup-m3$/ setup-m9/' "which is not a setup service"
case_sed "setup.sh runs a script that is not there"  deploy/setup.sh 's#/deploy-sql/seed-workers.sql#/deploy-sql/seed-nobody.sql#' "does not exist"
case_sed "init-secrets forgets a generated value"    deploy/init-secrets.sh '/^set_var M2_WORKER_ID /d' "the compose file requires M2_WORKER_ID"
case_sed "init-secrets both makes and asks"          deploy/init-secrets.sh 's/^for v in PLATFORM_DOMAIN ACME_EMAIL/for v in M1_PEPPER PLATFORM_DOMAIN ACME_EMAIL/' "both makes M1_PEPPER and tells the operator"
case_sed "the runbook names a missing step"          Docs/runbook.md '$a docker compose --profile setup run --rm setup-zzz' "names the setup service 'setup-zzz'"
case_sed "productionCrossCheck moved away"           internal/config/security.go 's/^func productionCrossCheck/func productionCrossCheckGone/' "fewer than the floor of 4"
# --- the node's bundle
W1=deploy/m1-node/wg0.control.conf.template; W2=deploy/m1-node/wg0.node.conf.template
case_sed "a tunnel that routes everything"    $W1 's#^AllowedIPs = 192.0.2.2/32#AllowedIPs = 0.0.0.0/0#' "routes everything"
case_sed "a tunnel that allows a range"       $W2 's#^AllowedIPs = 192.0.2.1/32#AllowedIPs = 192.0.2.0/24#' "want the peer's one address with a /32"
case_sed "a real-looking private key"         $W1 's#<CONTROL_PRIVATE_KEY>#not-a-placeholder#' "is not a <PLACEHOLDER>"
case_sed "no keepalive"                       $W2 '/^PersistentKeepalive/d' "has no PersistentKeepalive"
case_sed "an address that is a network"       $W1 's#^Address = 192.0.2.1/32#Address = 192.0.2.1/24#' "Address is not one /32"
case_sed "the node API on every address"      deploy/m1-node/docker-compose.yml 's#^      - "\${NODE_TUNNEL_ADDRESS:?[^"]*:3000:3000"#      - "3000:3000"#' "publishes '3000:3000'"
case_sed "the node has no health check"      deploy/m1-node/docker-compose.yml '/^    healthcheck:$/,/^      start_period: 30s$/d' "has no healthcheck"
case_sed "a value in the node's template"     deploy/m1-node/.env.example 's/^SMTP_PORT=$/SMTP_PORT=25/' "gives a variable a value"
# --- the CI override
CI=deploy/ci/docker-compose.ci.yml
case_sed "the CI database publishes a port"   $CI '/^  postgres:$/,/^  gotrue:$/ s/^    restart: "no"$/&\n    ports:\n      - "5432:5432"/' "publishes a port"
case_sed "the CI sign-in service unpinned"    $CI 's#supabase/gotrue:v2.198.0@sha256:[0-9a-f]*#supabase/gotrue:v2.198.0#' "is not pinned by digest"
case_sed "the CI override redefines caddy"    $CI '$a \  caddy:\n    restart: "no"' "redefines the bundle's service caddy"
# --- files
case_rm "the README is missing"               deploy/README.md "deploy/README.md does not exist or is empty"
case_rm "the smoke test is missing"           deploy/ci/smoke.sh "deploy/ci/smoke.sh does not exist or is empty"
case_rm "the node's firewall README missing"  deploy/m1-node/README.md "deploy/m1-node/README.md does not exist or is empty"

echo
echo "check-deploy-bundle-selftest: shard $SHARD ran $nran of $ncases case(s): $pass went red for the named reason, $failn problem(s)"
[ "$pass" -eq "$nran" ] || { echo "SELFTEST FAILED: $nran case(s) ran and only $pass went red for the named reason"; exit 1; }
[ "$nran" -ge 1 ] || { echo "SELFTEST FAILED: this shard ran no case"; exit 1; }
if [ "$ncases" -lt "$MIN_CASES" ]; then echo "SELFTEST FAILED: only $ncases case(s) ran, fewer than the floor of $MIN_CASES (cases were removed, or the list stopped early)"; exit 1; fi
[ "$failn" -eq 0 ] || { echo "SELFTEST FAILED"; exit 1; }
echo "check-deploy-bundle-selftest: OK"
