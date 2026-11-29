#!/usr/bin/env bash
# check-deploy-bundle.sh [--root DIR] — BLOCKING gate: the production bundle (deploy/) keeps the rules its own header says it keeps. It reads FILES; it starts nothing (the `deploy` workflow starts the bundle).
#
# WHAT IT FAILS ON (one RED line per problem, naming the file and the reason):
#   files    a file of the bundle is missing (README.md, setup.sh, init-secrets.sh, build.sh, Caddyfile, .env.example, docker-compose.yml, ci/, m1-node/).
#   compose  docker-compose.yml, read with awk (block style, one key a line, no merge keys; the one anchor is the logging one):
#            * a service publishes a host port other than caddy's "80:80" and "443:443" (any other `ports`, a host address, `network_mode: host`);
#            * a service of the internal network is also on the edge network (the platform is the one exception), the edge network holds anything but caddy and the platform, `internal` is not `internal: true`;
#            * an image is not `name:tag@sha256:<64 hex>` (a tag alone, a variable), or a service has both `image` and `build`, or neither;
#            * a runtime service lacks a healthcheck, a restart policy, a stop_grace_period, the logging anchor, `init`, a read-only root file system, no-new-privileges, every capability dropped, a memory limit,
#              or a depends_on that waits for service_healthy; a setup step lacks its logging anchor, its profile or `restart: "no"`;
#            * a stop_grace_period is not longer than the drain its own comment names (`drain Ns`), the platform's is not longer than PLATFORM_SHUTDOWN_TIMEOUT_SEC (the compose value, else the default of
#              Docs/config-reference.md), and a row of deploy/README.md's table of stop periods says another number than the file;
#            * the platform's PLATFORM_ENV is not production, or the file offers any way to switch the rate limiter off.
#   env      a variable the compose file uses is missing from .env.example, or one .env.example names is used by nothing; a variable the compose file REQUIRES (`:?`) is not an active line; an active line
#            holds a value (the file is a template: no values); a value, active or commented, looks like a secret (a long hex or base64 string, a bcrypt hash, a token, a key block, a password in an address).
#   posture  a dial the platform REFUSES to start without in production (read from productionCrossCheck in internal/config/security.go: the names, the either-or pair, the "must not be false" one) is not set
#            by the compose file's platform service; PLATFORM_METRICS_ADDR is not set, or its port is published.
#   caddy    a reverse_proxy target other than platform:8080, a route or address for the metrics port, `/metrics` or `/readyz` not answered 404 by the file, an Access-Control-*, Cross-Origin-*, Permissions-Policy or
#            Cache-Control header, a Referrer-Policy / Content-Security-Policy / Strict-Transport-Security / X-Frame-Options that is not `?`-prefixed (default only), no `header_up X-Request-Id`, a {$VARIABLE} that is
#            not an environment variable of the caddy service.
#   setup    setup.sh runs a service that is not a setup service of the compose file, a /deploy-sql file that does not exist, init-secrets.sh does not set exactly the variables the compose file requires except
#            the ones it tells the operator to fill in, or the runbook names a `setup-` service the compose file does not have.
#   m1-node  a WireGuard template with an AllowedIPs that is not one /32, a 0.0.0.0/0 or ::/0, no PersistentKeepalive, a private key that is not a <placeholder>; the node's compose file publishing a port that does
#            not start with ${NODE_TUNNEL_ADDRESS, or no health check; a value in its .env.example.
#   ci       the CI override publishing a port, using an image without a digest, or redefining a service of the bundle (it may only ADD services).
#
# FLOORS (a gate whose subject is empty is red): at least 7 runtime and 5 setup services, 20 variables in the compose file and in .env.example, the dial list read from security.go has at least 4 entries, and
# every sub-check says how many things it looked at.
# NOT CHECKED (printed on every run): that a healthcheck command works, that an image digest still exists, that a limit is the right size, YAML that is not in the block style named above (flow style, merge keys,
# a `#` inside a value), anything inside the images, the Docker network behaviour (the `deploy` workflow's smoke test proves the published ports from outside), the sign-in service and database settings, and
# that the Caddyfile is valid Caddy (Caddy itself says so at its first start in CI).
# Paired control: scripts/check-deploy-bundle-selftest.sh. Exit status: 0 green, 1 red, 2 usage error.
set -u
export LC_ALL=C

ROOT="."
while [ $# -gt 0 ]; do
  case "$1" in
    --root) ROOT="${2:?--root needs a directory}"; shift 2;;
    *) echo "check-deploy-bundle: unknown argument '$1'" >&2; echo "usage: check-deploy-bundle.sh [--root DIR]" >&2; exit 2;;
  esac
done
NOT_CHECKED="NOT CHECKED: that a healthcheck command works; that an image digest still exists; that a limit is the right size; YAML outside the block style named in the header (flow style, merge keys, a # inside a value); anything inside the images; the Docker network behaviour (the deploy workflow's smoke test proves the published ports from outside); the sign-in service and the database settings; that the Caddyfile is valid Caddy (Caddy says so at its first start in CI)"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
fail=0; nreq=0
bad() { echo "  RED: $*"; fail=$((fail+1)); }
die() { echo "check-deploy-bundle: RED — $*"; echo "$NOT_CHECKED"; exit 1; }
[ -d "$ROOT" ] || die "the root '$ROOT' is not a directory: the instrument matched nothing"

D="$ROOT/deploy"
for f in docker-compose.yml .env.example Caddyfile README.md setup.sh init-secrets.sh build.sh ci/docker-compose.ci.yml ci/smoke.sh m1-node/README.md m1-node/docker-compose.yml m1-node/.env.example m1-node/wg0.control.conf.template m1-node/wg0.node.conf.template; do
  [ -s "$D/$f" ] || bad "deploy/$f does not exist or is empty: it is a file of the bundle"
done
[ "$fail" -eq 0 ] || die "$fail file(s) of the bundle are missing: nothing else can be read"
rd() { tr -d '\r' < "$1"; }
rd "$D/docker-compose.yml" > "$T/compose.yml"; rd "$D/.env.example" > "$T/env.example"; rd "$D/Caddyfile" > "$T/Caddyfile"; rd "$D/README.md" > "$T/README.md"

# ── the compose file, flattened: path <TAB> value <TAB> trailing comment ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
flatten() {  # <file>
  awk '
    function trim(s) { sub(/^[ \t]+/, "", s); sub(/[ \t]+$/, "", s); return s }
    function unq(s) { if (s ~ /^".*"$/ || s ~ /^\047.*\047$/) s = substr(s, 2, length(s) - 2); return s }
    function path_below(n,   p, i) { p = ""; for (i = 0; i < n; i++) if (i in ks) p = (p == "" ? ks[i] : p "." ks[i]); return p }
    {
      line = $0
      if (line ~ /^[ \t]*#/ || line ~ /^[ \t]*$/) next
      com = ""
      if (match(line, /[ \t]+#.*$/)) { com = trim(substr(line, RSTART)); line = substr(line, 1, RSTART - 1) }
      match(line, /^ */); ind = RLENGTH; body = substr(line, ind + 1)
      if (body ~ /^- /) {
        item = trim(substr(body, 3)); par = path_below(ind)
        if (match(item, /^[A-Za-z0-9_.\/-]+: /) || item ~ /^[A-Za-z0-9_.\/-]+:$/) {
          k = item; sub(/:.*$/, "", k); v = item; sub(/^[^:]*: */, "", v)
          printf "%s[].%s\t%s\t%s\n", par, k, unq(trim(v)), com
        } else printf "%s[]\t%s\t%s\n", par, unq(item), com
        next
      }
      if (match(body, /^[A-Za-z0-9_.\/-]+:( |$)/)) {
        k = body; sub(/:.*$/, "", k); v = body; sub(/^[^:]*:[ ]*/, "", v); v = trim(v)
        for (i in ks) if (i + 0 >= ind) delete ks[i]
        ks[ind] = k; p = path_below(ind); p = (p == "" ? k : p "." k)
        printf "%s\t%s\t%s\n", p, unq(v), com
      }
    }' "$1"
}
flatten "$T/compose.yml" > "$T/compose.tsv"
[ -s "$T/compose.tsv" ] || die "the compose file flattened to nothing: the instrument matched nothing"
# The flattened file is loaded ONCE into bash arrays (a fork per lookup made a run take 40 s on a machine where a process costs 50 ms): CV the first value of a path, CC its trailing comment, CH that
# the path exists, CL the items of a list (one per line, each ended by a newline; a list is the path with an @ for its []).
declare -A CV=() CC=() CH=() CL=()
SERVICES=""; ncompose=0
while IFS=$'\037' read -r p v c; do   # the unit separator, not a tab: a tab is white space to `read`, and an empty value would swallow its neighbour
  ncompose=$((ncompose+1)); lp="${p//\[\]/@}"
  if [[ "$lp" == *@ ]]; then CL["$lp"]+="$v"$'\n'; fi
  [ -z "${CH[$lp]+x}" ] || continue
  CH["$lp"]=1; CV["$lp"]="$v"; CC["$lp"]="$c"
  if [[ "$lp" =~ ^services\.[A-Za-z0-9_-]+$ ]]; then SERVICES="$SERVICES ${lp#services.}"; fi
done < <(tr '\t' '\037' < "$T/compose.tsv")
cv() { printf '%s' "${CV[${1//\[\]/@}]:-}"; }                                  # first value of a path
cc() { printf '%s' "${CC[${1//\[\]/@}]:-}"; }                                  # its trailing comment
cl() { printf '%s' "${CL[${1//\[\]/@}@]:-}"; }                                 # the items of a list: cl <path of the list> (one per line)
chas() { [ -n "${CH[${1//\[\]/@}]+x}" ]; }                                      # the path exists
clhas() { [[ $'\n'"${CL[${1//\[\]/@}@]:-}" == *$'\n'"$2"$'\n'* ]]; }              # clhas <list path> <item>
RUNTIME=""; SETUP=""; nrun=0; nset=0
for s in $SERVICES; do if chas "services.$s.profiles@"; then SETUP="$SETUP $s"; nset=$((nset+1)); else RUNTIME="$RUNTIME $s"; nrun=$((nrun+1)); fi; done
[ "$nrun" -ge 7 ] || bad "found $nrun runtime service(s) in deploy/docker-compose.yml, fewer than the floor of 7 (the instrument matched too little)"
[ "$nset" -ge 5 ] || bad "found $nset setup service(s) (profile setup) in deploy/docker-compose.yml, fewer than the floor of 5"

secs() {  # 60s, 2m, 90 -> SECS, in seconds ('' when it is not one); no subshell: a process is dear where this runs slowest
  SECS=""
  case "$1" in *[!0-9sm]*|'') return;; esac
  case "$1" in *s) SECS="${1%s}";; *m) SECS=$(( ${1%m} * 60 ));; *) SECS="$1";; esac
}
DIG='^[a-z0-9][a-z0-9._/-]*:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}$'
DEPS="$(awk -F'\t' '$1 ~ /\.depends_on\.[A-Za-z0-9_-]+\.condition$/ { print $1 "=" $2 }' "$T/compose.tsv")"
declare -A GRACE=()
nsvc_checked=0
for s in $SERVICES; do
  nsvc_checked=$((nsvc_checked+1)); p="services.$s"
  kind=runtime; case " $SETUP " in *" $s "*) kind=setup;; esac
  # ports
  if chas "$p.ports"; then
    if [ "$s" = caddy ]; then
      ports="${CL[$p.ports@]%$'\n'}"
      [ "$ports" = $'80:80\n443:443' ] || [ "$ports" = $'443:443\n80:80' ] || bad "caddy publishes '${ports//$'\n'/ }', want exactly 80:80 and 443:443 (no other host port, no host address)"
    else bad "service $s publishes a host port (ports: ...): only caddy may, and only 80 and 443"; fi
  fi
  [ "$s" != caddy ] || chas "$p.ports" || bad "caddy publishes no port: it is the one public edge"
  if chas "$p.network_mode"; then bad "service $s sets network_mode (${CV[$p.network_mode]:-}): a service is on the three networks of the file and no other"; fi
  # image or build, never both, never neither; every image is pinned by digest
  hi=0; hb=0; chas "$p.image" && hi=1; chas "$p.build" && hb=1
  if [ $((hi+hb)) -ne 1 ]; then bad "service $s has image=$hi and build=$hb: exactly one (an image is pinned by digest, anything else is built from source here)"; fi
  if [ "$hi" = 1 ]; then [[ "${CV[$p.image]:-}" =~ $DIG ]] || bad "service $s: the image '${CV[$p.image]:-}' is not name:tag@sha256:<64 hex> (an image that is not built here must be pinned by digest)"; fi
  # logging anchor, hardening
  [ "${CV[$p.logging]:-}" = "*logging" ] || bad "service $s does not name the logging anchor (logging: *logging): its log would not be rotated"
  [ "${CV[$p.init]:-}" = true ] || bad "service $s lacks init: true"
  [ "${CV[$p.read_only]:-}" = true ] || bad "service $s lacks read_only: true (a read-only root file system)"
  clhas "$p.security_opt" 'no-new-privileges:true' || bad "service $s lacks security_opt no-new-privileges:true"
  clhas "$p.cap_drop" ALL || bad "service $s does not drop every capability (cap_drop: ALL)"
  if [ "$kind" = runtime ]; then
    case "${CV[$p.restart]:-}" in unless-stopped|always) ;; *) bad "service $s has no restart policy (unless-stopped or always)";; esac
    chas "$p.healthcheck.test" || bad "service $s has no healthcheck"
    chas "$p.mem_limit" || bad "service $s has no mem_limit"
    secs "${CV[$p.stop_grace_period]:-}"; g="$SECS"
    if [ -z "$g" ]; then bad "service $s has no stop_grace_period (a stop would wait the default 10 s and kill what is still draining)"
    else
      dr=""; if [[ "${CC[$p.stop_grace_period]:-}" =~ drain\ ([0-9]+)s ]]; then dr="${BASH_REMATCH[1]}"; fi
      if [ -z "$dr" ]; then bad "service $s: the comment beside stop_grace_period does not say how long the service takes to drain (the text 'drain <N>s')"
      elif [ "$g" -le "$dr" ]; then bad "service $s: stop_grace_period ${g}s is not longer than the ${dr}s it needs to drain"; fi
      GRACE["$s"]="$g"
    fi
    for dep in $DEPS; do
      [ "${dep%%.depends_on.*}" = "$p" ] || continue
      [ "${dep#*=}" = service_healthy ] || bad "service $s: depends_on ${dep%%=*} does not wait for service_healthy (it says '${dep#*=}')"
    done
  else
    [ "${CV[$p.restart]:-}" = no ] || bad "setup step $s lacks restart: \"no\""
  fi
  # networks
  nets="${CL[$p.networks@]%$'\n'}"; nets="${nets//$'\n'/ }"
  if clhas "$p.networks" edge && [ "$s" != caddy ] && [ "$s" != platform ]; then bad "service $s is on the edge network ($nets): only caddy and the platform may be"; fi
  if clhas "$p.networks" edge && clhas "$p.networks" internal && [ "$s" != platform ]; then bad "service $s is on both the edge and the internal network: only the platform is"; fi
  if [ "$s" = caddy ]; then [ "$nets" = "edge" ] || bad "caddy is on '$nets', want the edge network only"; fi
  [ -n "$nets" ] || bad "service $s names no network"
done
[ "$nsvc_checked" -ge 12 ] || bad "only $nsvc_checked service(s) were read, fewer than the floor of 12"
# the edge network's members, the internal network
edge_members=""; for s in $SERVICES; do if clhas "services.$s.networks" edge; then edge_members="$edge_members $s"; fi; done
[ "$edge_members" = " caddy platform" ] || [ "$edge_members" = " platform caddy" ] || bad "the edge network holds '${edge_members# }', want exactly caddy and platform"
[ "${CV[networks.internal.internal]:-}" = true ] || bad "the internal network is not 'internal: true' (it would have a route to the outside)"
[ "${CV[networks.egress.internal]:-}" != true ] || bad "the egress network is internal: the database in the cloud could not be reached"
[[ "${CV[networks.edge.ipam.config@.subnet]:-}" == *EDGE_SUBNET* ]] || bad "the edge network has no fixed subnet from EDGE_SUBNET (PLATFORM_TRUSTED_PROXIES cannot name its proxy)"
# the stop periods against the drain of the platform's own dial and against README.md's table
dial_def="$(awk -F'|' '$2 ~ /`PLATFORM_SHUTDOWN_TIMEOUT_SEC`/ { gsub(/[ `]/, "", $3); print $3; exit }' "$ROOT/Docs/config-reference.md" 2>/dev/null)"
dial_set="${CV[services.platform.environment.PLATFORM_SHUTDOWN_TIMEOUT_SEC]:-}"
dial="${dial_set:-$dial_def}"
case "$dial" in ''|*[!0-9]*) bad "could not read the platform's PLATFORM_SHUTDOWN_TIMEOUT_SEC (compose '${dial_set}', Docs/config-reference.md '${dial_def}')";;
  *) pg="${GRACE[platform]:-}"
     if [ -n "$pg" ] && [ "$pg" -le "$dial" ]; then bad "the platform's stop_grace_period ${pg}s is not longer than PLATFORM_SHUTDOWN_TIMEOUT_SEC (${dial}s)"; fi;;
esac
nreadme=0
while IFS='|' read -r _ c1 c2 _; do
  c2="${c2// /}"; case "$c2" in *[!0-9s]*|'') continue;; esac
  case "$c2" in [0-9]*s) ;; *) continue;; esac
  rest="$c1"
  while [[ "$rest" =~ \`([a-z0-9-]+)\` ]]; do
    nm="${BASH_REMATCH[1]}"; rest="${rest#*\`$nm\`}"
    want="${GRACE[$nm]:-}"; [ -n "$want" ] || continue
    nreadme=$((nreadme+1))
    [ "${c2%s}" = "$want" ] || bad "deploy/README.md says $nm stops in ${c2%s}s, the compose file says ${want}s"
  done
done < <(grep -E '^\| `' "$T/README.md")
[ "$nreadme" -ge 5 ] || bad "deploy/README.md's table of stop periods matched $nreadme service(s), fewer than 5: the table moved or the check read nothing"
# production, and no switch for the limiter
[ "${CV[services.platform.environment.PLATFORM_ENV]:-}" = production ] || bad "the platform's PLATFORM_ENV is not the literal 'production'"
if chas services.platform.environment.PLATFORM_RATE_LIMIT_ENABLED; then bad "the platform service sets PLATFORM_RATE_LIMIT_ENABLED: the bundle must offer no way to switch the rate limiter off (production refuses it)"; fi
grep -v '^[[:space:]]*#' "$T/compose.yml" | grep -qE 'PLATFORM_RATE_LIMIT_ENABLED' && bad "docker-compose.yml names PLATFORM_RATE_LIMIT_ENABLED"

# ── variables: the compose file against .env.example ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
grep -v '^[[:space:]]*#' "$T/compose.yml" | sed 's/[[:space:]]#.*$//' > "$T/compose.nocomment"
grep -oE '\$\{[A-Z][A-Z0-9_]*' "$T/compose.nocomment" | sed 's/^\${//' | sort -u > "$T/vars.used"
grep -oE '\$\{[A-Z][A-Z0-9_]*:\?' "$T/compose.nocomment" | sed 's/^\${//; s/:?$//' | sort -u > "$T/vars.required"
sed -n 's/^\([A-Z][A-Z0-9_]*\)=.*/\1/p' "$T/env.example" | sort -u > "$T/env.active"
sed -n 's/^# \([A-Z][A-Z0-9_]*\)=.*/\1/p' "$T/env.example" | sort -u > "$T/env.commented"
sort -u "$T/env.active" "$T/env.commented" > "$T/env.all"
nused="$(grep -c . "$T/vars.used")"; nenv="$(grep -c . "$T/env.all")"
[ "$nused" -ge 20 ] || bad "found $nused variable(s) used by the compose file, fewer than the floor of 20: the instrument matched nothing"
[ "$nenv" -ge 20 ] || bad "found $nenv variable(s) in .env.example, fewer than the floor of 20"
for v in $(comm -23 "$T/vars.used" "$T/env.all"); do bad "docker-compose.yml uses \${$v}, which deploy/.env.example does not list (an operator could not know it exists)"; done
for v in $(comm -13 "$T/vars.used" "$T/env.all"); do bad "deploy/.env.example lists $v, which docker-compose.yml does not use (the line would do nothing)"; done
for v in $(comm -23 "$T/vars.required" "$T/env.active"); do bad "docker-compose.yml REQUIRES \${$v:?}, which is not an active line of .env.example (a commented line is an optional setting)"; done
nact="$(grep -c . "$T/env.active")"
# values: the template has none, and nothing in it may look like a secret
grep -nE '^[A-Z][A-Z0-9_]*=.+' "$T/env.example" | while IFS= read -r l; do echo "$l"; done > "$T/env.values"
while IFS= read -r l; do bad "deploy/.env.example line ${l%%:*} gives a variable a value (${l#*:} is cut here): the template holds no value, only deploy/.env does"; done < <(sed -E 's/^([0-9]+:[A-Z][A-Z0-9_]*)=.*/\1/' "$T/env.values")
secret_shape() {  # <value> -> 0 when it looks like a secret
  local v="$1" r
  for r in '^[0-9a-fA-F]{32,}$' '[A-Za-z0-9+/_-]{28,}={0,2}$' '\$2[aby]\$[0-9]{2}\$' '^eyJ[A-Za-z0-9_-]+\.' '-----BEGIN' '://[^/ ]*:[^/@ ]+@' '(^|[^A-Za-z0-9])(sk_|pk_|AKIA|ghp_|gho_|xox[bpas]-)[A-Za-z0-9]{8,}'; do
    if [[ "$v" =~ $r ]]; then return 0; fi
  done
  return 1
}
nvals=0
while IFS= read -r l; do
  v="${l#*=}"; [ -n "$v" ] || continue; nvals=$((nvals+1))
  if secret_shape "$v"; then bad "deploy/.env.example holds a value that looks like a secret (${l%%=*}): write no value in the template"; fi
done < <(sed -n -E 's/^#? ?([A-Z][A-Z0-9_]*=.*)$/\1/p' "$T/env.example")

# ── the platform's production posture, read from internal/config ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
SEC="$ROOT/internal/config/security.go"
if [ ! -f "$SEC" ]; then bad "internal/config/security.go does not exist: the dials the platform requires in production cannot be read"; else
  rd "$SEC" | awk '/^func productionCrossCheck[(]/ { f = 1 } f { print } f && /^}/ { exit }' > "$T/posture.go"
  { ls "$ROOT"/internal/config/*.go | grep -v '_test\.go$' | tr '\n' '\0' | xargs -0 cat | tr -d '\r'; } | sed -n -E 's/^[[:space:]]*(Var[A-Za-z0-9]+)[[:space:]]*=[[:space:]]*"(PLATFORM_[A-Z0-9_]+)".*/\1 \2/p' | sort -u > "$T/varmap.txt"
  nreq=0
  while IFS= read -r l; do
    ids="$(printf '%s' "$l" | grep -oE 'Var[A-Za-z0-9]+' | sort -u)"; [ -n "$ids" ] || continue
    names=""; for i in $ids; do n="$(awk -v i="$i" '$1 == i { print $2 }' "$T/varmap.txt")"; [ -z "$n" ] || names="$names $n"; done
    [ -n "$names" ] || { bad "productionCrossCheck names $ids, which internal/config does not define as a PLATFORM_ variable"; continue; }
    nreq=$((nreq+1))
    if printf '%s' "$l" | grep -q 'must not be false'; then
      for n in $names; do
        if chas "services.platform.environment.$n"; then bad "the platform service sets $n: production refuses it switched off, and the bundle must not offer the switch"; fi
      done
      continue
    fi
    ok=0; for n in $names; do chas "services.platform.environment.$n" && ok=1; done
    [ "$ok" = 1 ] || bad "the platform refuses to start in production without${names}, and the platform service of the compose file sets none of them"
    for n in $names; do
      chas "services.platform.environment.$n" || continue
      v="${CV[services.platform.environment.$n]:-}"
      case "$v" in *'${'*:\?*) var="$(printf '%s' "$v" | grep -oE '\$\{[A-Z][A-Z0-9_]*:\?' | head -1 | sed 's/^\${//; s/:?$//')"; grep -qx "$var" "$T/env.active" || bad "the platform's $n is required through \${$var:?}, which is not an active line of .env.example";; esac
      grep -q "$n" "$T/env.example" || case "$v" in *'${'*) grep -qE "(^|[^A-Z0-9_])$(printf '%s' "$v" | grep -oE '\$\{[A-Z][A-Z0-9_]*' | head -1 | sed 's/^\${//')=" "$T/env.example" || bad "$n (required by the platform in production) is not named in .env.example";; *) bad "$n (required by the platform in production) is not named in .env.example";; esac
    done
  done < <(grep -E 'add\(' "$T/posture.go")
  [ "$nreq" -ge 4 ] || bad "read $nreq production requirement(s) from productionCrossCheck, fewer than the floor of 4: the function moved or the check read nothing"
  # the key source pair needs one ACTIVE line in .env.example
  grep -qx 'PLATFORM_JWKS_URL' "$T/env.active" || grep -qx 'PLATFORM_JWT_SECRET' "$T/env.active" || bad ".env.example has neither PLATFORM_JWKS_URL nor PLATFORM_JWT_SECRET as an active line"
fi
# the metrics listener: set, internal, never published
mport="${CV[services.platform.environment.PLATFORM_METRICS_ADDR]:-}"; mport="${mport//:/}"
case "$mport" in ''|*[!0-9]*) bad "the platform service does not set PLATFORM_METRICS_ADDR to a :port (the metrics listener is how the alerts and the backup age are seen)";;
  *) for s in $SERVICES; do
       if cl "services.$s.ports" | grep -qE "(^|:)$mport(:|/|\$)"; then bad "service $s publishes the metrics port $mport (the listener has no authentication: it is internal only)"; fi
       if cl "services.$s.expose" | grep -qx "$mport"; then bad "service $s exposes the metrics port $mport"; fi
     done
     grep -v '^[[:space:]]*#' "$T/Caddyfile" | grep -qE "(^|[^0-9])$mport([^0-9]|\$)" && bad "the Caddyfile names the metrics port $mport: nothing may route to it";;
esac

# ── the Caddyfile ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
grep -v '^[[:space:]]*#' "$T/Caddyfile" | sed 's/[[:space:]]#.*$//' > "$T/caddy.nocomment"
nproxy=0
while IFS= read -r l; do
  nproxy=$((nproxy+1)); tgt="$(printf '%s' "$l" | awk '{ print $2 }')"
  [ "$tgt" = "platform:8080" ] || bad "the Caddyfile has a reverse_proxy to '$tgt': the only upstream is platform:8080 (no module is ever public)"
done < <(grep -E '^[[:space:]]*reverse_proxy[[:space:]]' "$T/caddy.nocomment")
[ "$nproxy" -ge 1 ] || bad "the Caddyfile has no reverse_proxy line: the instrument matched nothing"
grep -qE '@never_public[[:space:]]+path[^}]*/metrics' "$T/caddy.nocomment" || bad "the Caddyfile does not answer /metrics itself (the @never_public matcher must name it)"
grep -qE '@never_public[[:space:]]+path[^}]*/readyz' "$T/caddy.nocomment" || bad "the Caddyfile does not answer /readyz itself (the @never_public matcher must name it)"
grep -qE 'header_up[[:space:]]+X-Request-Id[[:space:]]' "$T/caddy.nocomment" || bad "the Caddyfile does not hand the platform a fresh X-Request-Id (header_up X-Request-Id {http.request.uuid})"
for h in 'Access-Control-' 'Cross-Origin-' 'Permissions-Policy' 'Cache-Control'; do
  grep -qiE "(^|[[:space:]]|\?|-)$h" "$T/caddy.nocomment" && bad "the Caddyfile sets or touches $h: the platform's secheaders owns it (Docs/security-review.md, section 8)"
done
for h in 'Referrer-Policy' 'Content-Security-Policy' 'Strict-Transport-Security' 'X-Frame-Options'; do
  while IFS= read -r l; do
    tok="$(printf '%s' "$l" | awk '{ print $1 }')"
    case "$tok" in \?*) ;; *) bad "the Caddyfile sets $h without the ? prefix (default only): it would replace the platform's own, stricter value";; esac
  done < <(grep -iE "^[[:space:]]*\??$h[[:space:]]" "$T/caddy.nocomment")
done
grep -qiE 'preload' "$T/caddy.nocomment" && bad "the Caddyfile says preload: it is a one-way door and never set here"
grep -v '^[[:space:]]*#' "$T/Caddyfile" | grep -oE '\{\$[A-Z][A-Z0-9_]*' | sed 's/^{\$//' | sort -u > "$T/caddy.vars"
for v in $(cat "$T/caddy.vars"); do chas "services.caddy.environment.$v" || bad "the Caddyfile reads {\$$v}, which is not an environment variable of the caddy service"; done
ncv="$(grep -c . "$T/caddy.vars")"; [ "$ncv" -ge 2 ] || bad "found $ncv {\$VARIABLE} in the Caddyfile, fewer than the floor of 2"

# ── setup.sh, init-secrets.sh, the runbook ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
rd "$D/setup.sh" | grep -v '^[[:space:]]*#' > "$T/setup.sh"; rd "$D/init-secrets.sh" > "$T/init.sh"
nsetupuse=0
for s in $(grep -oE '(^|[[:space:]"(])(setup-[a-z0-9]+)' "$T/setup.sh" | grep -oE 'setup-[a-z0-9]+' | sort -u); do
  nsetupuse=$((nsetupuse+1)); case " $SETUP " in *" $s "*) ;; *) bad "deploy/setup.sh runs '$s', which is not a setup service of the compose file";; esac
done
for s in $SETUP; do grep -q "$s" "$T/setup.sh" || bad "the setup service $s is used by no step of deploy/setup.sh"; done
[ "$nsetupuse" -ge 4 ] || bad "deploy/setup.sh names $nsetupuse setup service(s), fewer than the floor of 4"
for f in $(grep -oE '/deploy-sql/[A-Za-z0-9_.-]+' "$T/setup.sh" | sort -u); do [ -f "$D/sql/${f#/deploy-sql/}" ] || bad "deploy/setup.sh runs $f, and deploy/sql/${f#/deploy-sql/} does not exist"; done
for f in $(grep -oE '/sql/[A-Za-z0-9_.-]+' "$T/setup.sh" | grep -v '^/deploy-sql' | sort -u); do [ -f "$ROOT/db/install/${f#/sql/}" ] || bad "deploy/setup.sh runs $f, and db/install/${f#/sql/} does not exist"; done
grep -HoE 'run --rm (-T )?setup-[a-z0-9]+' "$ROOT"/Docs/*.md 2>/dev/null | tr -d '\r' | sed -E 's#^.*/([^/:]+):run --rm (-T )?(setup-[a-z0-9]+)$#\1 \3#' | sort -u > "$T/doc-setup.txt"
ndocsetup=0
while read -r docname s; do
  ndocsetup=$((ndocsetup+1))
  case " $SETUP " in *" $s "*) ;; *) bad "$docname names the setup service '$s', which the compose file does not have";; esac
done < "$T/doc-setup.txt"
[ "$ndocsetup" -ge 1 ] || bad "no document of Docs/ names a setup service in a command: the instrument matched nothing"
# every required variable is generated by init-secrets.sh or told to the operator, nothing else
{ sed -n -E 's/^set_var ([A-Z][A-Z0-9_]*) .*/\1/p' "$T/init.sh"
  sed -n -E 's/^mint_pair ([A-Z][A-Z0-9_]*) ([A-Z][A-Z0-9_]*)$/\1 \2/p' "$T/init.sh" | tr ' ' '\n'
  sed -n -E 's/^for v in ([A-Z][A-Z0-9_ ]*); do set_var .*/\1/p' "$T/init.sh" | tr ' ' '\n'; } | grep . | sort -u > "$T/init.sets"
grep -E '^for v in [A-Z0-9_ ]+; do echo' "$T/init.sh" | grep -oE '\b[A-Z][A-Z0-9_]{3,}\b' | grep -vE '^(for|echo)$' | sort -u > "$T/init.tell"
grep -qE 'ONE of PLATFORM_JWKS_URL or PLATFORM_JWT_SECRET' "$T/init.sh" || bad "init-secrets.sh does not tell the operator that one of PLATFORM_JWKS_URL or PLATFORM_JWT_SECRET is needed"
ninit="$(grep -c . "$T/init.sets")"; [ "$ninit" -ge 15 ] || bad "init-secrets.sh sets $ninit variable(s), fewer than the floor of 15: the check read nothing"
for v in $(comm -23 "$T/vars.required" <(sort -u "$T/init.sets" "$T/init.tell")); do bad "the compose file requires $v and init-secrets.sh neither makes it nor tells the operator to fill it in"; done
for v in $(comm -12 "$T/init.sets" "$T/init.tell"); do bad "init-secrets.sh both makes $v and tells the operator to fill it in"; done
for v in $(comm -23 "$T/init.sets" "$T/env.active"); do case "$v" in EDGE_SUBNET_DEFAULT|GITHUB_ACTIONS) ;; *) bad "init-secrets.sh sets $v, which is not an active line of .env.example";; esac; done
bash -n "$D/setup.sh" 2>/dev/null || bad "deploy/setup.sh does not parse (bash -n)"
bash -n "$D/init-secrets.sh" 2>/dev/null || bad "deploy/init-secrets.sh does not parse (bash -n)"
bash -n "$D/build.sh" 2>/dev/null || bad "deploy/build.sh does not parse (bash -n)"
bash -n "$D/ci/smoke.sh" 2>/dev/null || bad "deploy/ci/smoke.sh does not parse (bash -n)"

# ── the node's bundle ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
nwg=0
for f in "$D/m1-node/wg0.control.conf.template" "$D/m1-node/wg0.node.conf.template"; do
  b="$(basename "$f")"; rd "$f" | grep -v '^[[:space:]]*#' > "$T/wg.nocomment"; nwg=$((nwg+1))
  grep -qE '0\.0\.0\.0/0|::/0' "$T/wg.nocomment" && bad "$b routes everything (0.0.0.0/0 or ::/0): AllowedIPs is the peer's single /32"
  nai=0
  while IFS= read -r l; do
    nai=$((nai+1)); val="$(printf '%s' "$l" | sed 's/^[^=]*=[[:space:]]*//; s/[[:space:]]*$//')"
    printf '%s' "$val" | grep -Eq '^[0-9]{1,3}(\.[0-9]{1,3}){3}/32$' || bad "$b: AllowedIPs is '$val', want the peer's one address with a /32"
  done < <(grep -E '^[[:space:]]*AllowedIPs[[:space:]]*=' "$T/wg.nocomment")
  [ "$nai" -ge 1 ] || bad "$b has no AllowedIPs line"
  grep -qE '^[[:space:]]*PersistentKeepalive[[:space:]]*=[[:space:]]*[0-9]+' "$T/wg.nocomment" || bad "$b has no PersistentKeepalive"
  grep -E '^[[:space:]]*PrivateKey[[:space:]]*=' "$T/wg.nocomment" | grep -vqE '=[[:space:]]*<[A-Z_]+>[[:space:]]*$' && bad "$b: the PrivateKey is not a <PLACEHOLDER> (a real key must never be committed)"
  grep -E '^[[:space:]]*(PrivateKey|PresharedKey)[[:space:]]*=' "$T/wg.nocomment" | grep -qE '=[[:space:]]*[A-Za-z0-9+/]{43}=' && bad "$b holds a key-shaped value"
  grep -E '^[[:space:]]*Address[[:space:]]*=' "$T/wg.nocomment" | grep -vqE '/32[[:space:]]*$' && bad "$b: Address is not one /32 (the tunnel is two hosts, not a network)"
done
rd "$D/m1-node/docker-compose.yml" > "$T/node.yml"; flatten "$T/node.yml" > "$T/node.tsv"
nports=0
while IFS= read -r p; do
  nports=$((nports+1)); case "$p" in '${NODE_TUNNEL_ADDRESS'*) ;; *) bad "the node's compose file publishes '$p': its API port is published on \${NODE_TUNNEL_ADDRESS} only (never on every address)";; esac
done < <(awk -F'\t' '$1 ~ /\.ports\[\]$/ { print $2 }' "$T/node.tsv")
[ "$nports" -ge 1 ] || bad "the node's compose file publishes no port: module 1 could not reach it over the tunnel"
awk -F'\t' '$1 ~ /\.network_mode$/ { f = 1 } END { exit f ? 0 : 1 }' "$T/node.tsv" && bad "the node's compose file sets network_mode"
awk -F'\t' '$1 ~ /\.healthcheck\.test$/ { f = 1 } END { exit f ? 0 : 1 }' "$T/node.tsv" || bad "the node's compose file has no healthcheck"
grep -qE '^[A-Z][A-Z0-9_]*=.+' "$D/m1-node/.env.example" && bad "deploy/m1-node/.env.example gives a variable a value: the template holds none"

# ── the CI override ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
rd "$D/ci/docker-compose.ci.yml" > "$T/ci.yml"; flatten "$T/ci.yml" > "$T/ci.tsv"
CISVC="$(awk -F'\t' '$1 ~ /^services\.[A-Za-z0-9_-]+$/ { sub(/^services\./, "", $1); print $1 }' "$T/ci.tsv")"
nci=0
for s in $CISVC; do
  nci=$((nci+1))
  case " $SERVICES " in *" $s "*) bad "the CI override redefines the bundle's service $s: it may only ADD services (the bundle is tested as shipped)";; esac
  awk -F'\t' -v p="services.$s.ports" '$1 == p || $1 == p "[]" { f = 1 } END { exit f ? 0 : 1 }' "$T/ci.tsv" && bad "the CI service $s publishes a port"
  im="$(awk -F'\t' -v p="services.$s.image" '$1 == p { print $2 }' "$T/ci.tsv")"
  [ -z "$im" ] || printf '%s' "$im" | grep -Eq "$DIG" || bad "the CI service $s: the image '$im' is not pinned by digest"
done
[ "$nci" -ge 3 ] || bad "the CI override defines $nci service(s), fewer than the floor of 3 (postgres, gotrue, sink)"

echo "check-deploy-bundle: $nsvc_checked service(s) read ($nrun runtime, $nset setup) and $(grep -c . "$T/compose.tsv") compose key(s); $nused variable(s) used, $nenv listed, $nact active; $nvals commented default(s) looked at for secrets; $nreq production requirement(s) read from security.go; $nproxy reverse_proxy line(s); $nsetupuse setup service(s) named by setup.sh; $nwg WireGuard template(s); $nci CI service(s); $nreadme README row(s) compared with the compose file"
echo "$NOT_CHECKED"
if [ "$fail" -gt 0 ]; then echo "check-deploy-bundle: RED ($fail problem(s))"; exit 1; fi
echo "check-deploy-bundle: OK"
