#!/usr/bin/env bash
# deploy/init-secrets.sh — make deploy/.env and deploy/secrets/ for a NEW installation. Run it once, after deploy/build.sh and before deploy/setup.sh.
#
#   bash deploy/init-secrets.sh
#
# What it makes (nothing is printed but names and counts):
#   deploy/.env              a copy of .env.example (mode 600) with every generated value filled in: the four database login passwords, module 1's pepper and queue key, the platform's unsubscribe and key
#                            secrets, module 1's operator key (the platform's PLATFORM_M1_OPERATOR_KEY) with its SHA-256 (module 1's M1_OPERATOR_KEY_HASH), the edge network's subnet (EDGE_SUBNET), and — minted
#                            with module 2's own provision-worker tool, built from the pinned checkout — the six bearer tokens and their bcrypt hashes (a service token, an operator key and a
#                            worker token for each of modules 2 and 3) and the two workers' ids. What it cannot know (the domain, the Supabase addresses and keys, the migrating password) it leaves empty.
#   deploy/secrets/m2/, m3/  for each sending module: a private certificate authority (ca.crt, ca.key), the control's server leaf, the worker's client leaf and the module's master key (kms-master.key,
#                            32 random bytes: it wraps every SMTP credential the module stores; losing it makes them all unrecoverable, so BACK IT UP the day it is made).
#
# It REFUSES to run when deploy/.env or deploy/secrets already exists: replacing a pepper, a master key or a CA of a running installation would destroy data or lock the workers out. To start over on a
# machine that has never held real data, delete both by hand. To rotate one value, see the runbook (Docs/runbook.md).
#
# FILE MODES. deploy/secrets is mode 700 (only you can walk into it) and the files in it are mode 644 except ca.key: they are mounted one by one, read-only, into the container of the module that needs
# them, and that container runs as a user of its own that is not you, so a file only you could read would be unreadable to the very process it is for. ca.key is mounted nowhere (it is only needed to
# issue a new leaf): move it off the machine once the stack is up. deploy/.env is mode 600.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$HERE"
MODULE2="$HERE/.build/modules/coldmail-send-managed"
TOOL_IMAGE="coldmail-tool-provision-worker"

die() { printf 'init-secrets.sh: %s\n' "$*" >&2; exit 1; }
for tool in docker openssl awk sed; do command -v "$tool" >/dev/null 2>&1 || die "$tool is not installed"; done
[ ! -e "$HERE/.env" ] || die "deploy/.env already exists: this installation has been initialised (delete it by hand only if it never held real data)"
[ ! -e "$HERE/secrets" ] || die "deploy/secrets already exists: this installation has been initialised (delete it by hand only if it never held real data)"
[ -d "$MODULE2/tools/provision-worker" ] || die "the module checkouts are missing: run bash deploy/build.sh first"

umask 077
# a value a CI log must never show: GitHub Actions hides what a ::add-mask:: line names
mask() { if [ "${GITHUB_ACTIONS:-}" = true ]; then printf '::add-mask::%s\n' "$1"; fi; return 0; }

# set_var NAME VALUE [quote|plain]: the line NAME= of deploy/.env gets VALUE (single-quoted when asked: the bcrypt hashes hold dollar signs; `plain` is for a value that is no secret and is not masked in a CI
# log). The value goes through the environment, never a command line.
set_var() {
  local n="$1" v="$2" q="${3:-}"
  [ -n "$v" ] || die "refusing to write an empty value for $n"
  grep -q "^$n=" "$HERE/.env" || die "$n is not a variable of .env.example"
  [ "$q" = plain ] || mask "$v"
  [ "$q" = quote ] && v="'$v'"
  NAME="$n" VAL="$v" awk 'BEGIN{n=ENVIRON["NAME"]; v=ENVIRON["VAL"]} index($0, n "=") == 1 {print n "=" v; next} {print}' "$HERE/.env" > "$HERE/.env.tmp"
  mv "$HERE/.env.tmp" "$HERE/.env"
}
hex() { openssl rand -hex "$1"; }
uuid() { if [ -r /proc/sys/kernel/random/uuid ]; then cat /proc/sys/kernel/random/uuid; else uuidgen | tr 'A-Z' 'a-z'; fi; }

cp "$HERE/.env.example" "$HERE/.env"; chmod 600 "$HERE/.env"
mkdir -p "$HERE/secrets/m2" "$HERE/secrets/m3"; chmod 700 "$HERE/secrets" "$HERE/secrets/m2" "$HERE/secrets/m3"

# ── generated values ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
for v in PLATFORM_APP_PASSWORD M1_APP_PASSWORD M2_APP_PASSWORD M3_APP_PASSWORD; do set_var "$v" "$(hex 16)"; done
for v in M1_PEPPER M1_QUEUE_ADDR_KEY PLATFORM_UNSUBSCRIBE_SECRET PLATFORM_M1_KEY_SECRET; do set_var "$v" "$(hex 32)"; done
set_var M1_SUPABASE_KEY "$(hex 16)"
set_var M2_WORKER_ID "$(uuid)"
set_var M3_WORKER_ID "$(uuid)"
# the `edge` network's subnet: the platform trusts exactly this range as its proxy (PLATFORM_TRUSTED_PROXIES). Change it in .env, before the first start, only if it clashes with a network of this host.
set_var EDGE_SUBNET "${EDGE_SUBNET_DEFAULT:-172.30.80.0/24}" plain
# module 1's operator key (the admin console's node and dial controls and the panic switch's reach into module 1): the platform holds the KEY, module 1 holds only its SHA-256 (Docs/install.md, "Module 1's
# operator key"). Made here as a pair so that neither can be forgotten.
M1_OPKEY="$(hex 32)"
set_var PLATFORM_M1_OPERATOR_KEY "$M1_OPKEY"
set_var M1_OPERATOR_KEY_HASH "$(printf %s "$M1_OPKEY" | openssl dgst -sha256 -r | cut -d' ' -f1)"
M1_OPKEY=""

# ── the bearer tokens, minted with module 2's own tool ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
echo "== building module 2's provision-worker (the tool every token and bcrypt hash of the bundle is made with)"
docker build -q -f "$HERE/tools/provision-worker.Dockerfile" -t "$TOOL_IMAGE" "$MODULE2" >/dev/null || die "could not build the provision-worker tool image"
mint_pair() {  # <token variable> <hash variable>: one fresh token (24 random bytes in hex) and its bcrypt hash
  local out key hash
  out="$(docker run --rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges "$TOOL_IMAGE" admin-key)" || die "provision-worker admin-key failed"
  key="$(printf '%s\n' "$out" | sed -n 's/^ADMIN_API_KEY=\([^ ]*\).*/\1/p' | head -1)"
  hash="$(printf '%s\n' "$out" | sed -n 's/^ADMIN_API_KEY_HASH=\([^ ]*\).*/\1/p' | head -1)"
  [ -n "$key" ] && [ -n "$hash" ] || die "provision-worker admin-key printed no key or no hash"
  case "$hash" in '$2'*) ;; *) die "provision-worker admin-key printed a hash that is not bcrypt";; esac
  set_var "$1" "$key"; set_var "$2" "$hash" quote
}
mint_pair PLATFORM_M2_SERVICE_TOKEN M2_PLATFORM_TOKEN_HASH
mint_pair PLATFORM_M2_ADMIN_TOKEN M2_ADMIN_KEY_HASH
mint_pair M2_WORKER_TOKEN M2_WORKER_TOKEN_HASH
mint_pair PLATFORM_M3_SERVICE_TOKEN M3_PLATFORM_TOKEN_HASH
mint_pair PLATFORM_M3_ADMIN_TOKEN M3_ADMIN_KEY_HASH
mint_pair M3_WORKER_TOKEN M3_WORKER_TOKEN_HASH

# ── the master keys and the mutual-TLS material of modules 2 and 3 ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# RSA 2048 and the same extensions as the modules' own (dev-only) tools/gen-certs.sh, which the modules' images are proven with; a private CA per module, so that a worker of one module can never present a
# certificate the other module's control would accept. The control's name is `control`: it is what the worker checks (CONTROL_SERVER_NAME), whatever address it dials.
LEAF_DAYS=1825
mtls() {  # <module directory name>
  local m="$1" d="$HERE/secrets/$1" t
  t="$(mktemp -d)"
  cat > "$t/ca.cnf" <<EOF
[req]
distinguished_name = dn
prompt = no
x509_extensions = v3ca
[dn]
CN = coldmail-$m-ca
[v3ca]
basicConstraints = critical, CA:TRUE
keyUsage = critical, keyCertSign, cRLSign
EOF
  openssl genrsa -out "$d/ca.key" 2048 2>/dev/null
  openssl req -x509 -new -nodes -key "$d/ca.key" -sha256 -days 3650 -config "$t/ca.cnf" -out "$d/ca.crt"
  leaf() {  # <file name> <common name> <subject alternative name>
    cat > "$t/$1.cnf" <<EOF
[req]
distinguished_name = dn
prompt = no
[dn]
CN = $2
[v3]
subjectAltName = $3
extendedKeyUsage = serverAuth, clientAuth
basicConstraints = CA:FALSE
EOF
    openssl genrsa -out "$d/$1.key" 2048 2>/dev/null
    openssl req -new -key "$d/$1.key" -config "$t/$1.cnf" -out "$t/$1.csr"
    openssl x509 -req -in "$t/$1.csr" -CA "$d/ca.crt" -CAkey "$d/ca.key" -CAcreateserial -CAserial "$t/ca.srl" -days "$LEAF_DAYS" -sha256 -extfile "$t/$1.cnf" -extensions v3 -out "$d/$1.crt" 2>/dev/null
  }
  leaf control control "DNS:control,DNS:localhost"
  leaf worker "$m-worker" "DNS:worker,DNS:localhost"
  openssl rand -out "$d/kms-master.key" 32
  rm -rf "$t"
  chmod 644 "$d"/*.crt "$d/control.key" "$d/worker.key" "$d/kms-master.key"
  chmod 600 "$d/ca.key"
  openssl verify -CAfile "$d/ca.crt" "$d/control.crt" "$d/worker.crt" >/dev/null || die "the certificates made for $m do not verify against their CA"
}
echo "== making the master keys and the certificates of modules 2 and 3"
mtls m2
mtls m3

echo "== done: deploy/.env (mode 600) and deploy/secrets/ (mode 700) are made"
echo "   generated: 4 database passwords, module 1's pepper and queue key, the platform's two secrets, module 1's operator key with its hash, 6 tokens with their bcrypt hashes, 2 worker ids, 2 master keys, 2 certificate authorities with their leaves, the edge subnet"
echo "   still EMPTY and yours to fill in deploy/.env before deploy/setup.sh:"
for v in PLATFORM_DOMAIN ACME_EMAIL DB_HOST DB_MIGRATE_PASSWORD PLATFORM_GOTRUE_URL PLATFORM_PUBLIC_SUPABASE_ANON_KEY PLATFORM_JWT_ISSUER; do echo "     $v"; done
echo "     and ONE of PLATFORM_JWKS_URL or PLATFORM_JWT_SECRET (both while a project moves from one to the other); DB_PORT, DB_USER_SUFFIX (the session pooler needs it) as README.md says"
echo "   then: bash deploy/setup.sh (it checks the lines above first and names every one that is missing)"
echo "   BACK UP NOW, off this machine: deploy/secrets/m2/kms-master.key, deploy/secrets/m3/kms-master.key and M1_PEPPER from deploy/.env (README.md, \"What must be backed up\")"
