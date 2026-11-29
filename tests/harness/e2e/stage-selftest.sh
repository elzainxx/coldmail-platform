#!/usr/bin/env bash
# stage-selftest.sh — proves the checks of tests/harness/e2e/stage.sh (the browser end-to-end scope) go RED, for the reason they name, and stay green on a good input; and that the files of the scope agree with each
# other (the compose file, the TLS edge's configuration, the names written in four places, the dials of the platform against the Go code that reads them, the pinned versions of Playwright, the wiring in run.sh and the
# workflows, the specs against the floor). No Docker, no browser, no network: the functions are sourced and run against stand-ins for docker compose, psql and the services; the small node programs (jwt.mjs,
# check-report.mjs, fixtures.mjs) and openssl run for real. What it covers:
#   jwt.mjs             a token that verifies under HS256 with the secret and under no other, with the claims GoTrue's admin routes and the anon key need; refuses a missing or short secret, an unknown role and a bad ttl
#   e2e_mint            two lines (a 64-character secret and a three-segment anon key) appended to the env file, every secret masked BEFORE it is written or used, none printed, four distinct passwords; red for a tool that
#                       printed nothing, a secret of the wrong length or equal to another, no GoTrue secret, no env file, and (where modes are kept) an env file that is not mode 600
#   e2e_tls             the certificate carries both names, is not about to expire and pairs with its key; red for a certificate that lacks either name, one that expires within the hour, a key that is not its key, a tool that fails
#   check-report.mjs    green on a run that did what it listed; red, for its reason, on a failed, flaky or skipped test, a floor not met, a count that is not the list's, an empty, missing or foreign file
#   fixtures.mjs        writes the document the specs read; red, naming the variable and never a value, for every rule it holds
#   e2e_scan_log        every secret of the run (infrastructure and users), one case each, and anything shaped like a JWT, is red and never shown; near misses are green; too few secrets known is red
#   e2e_scan_artifacts  clean artifacts are green; a secret in a text file or inside a zip is red, never shown, and EMPTIES the directory; an unreadable zip, an empty directory and too few secrets are red
#   e2e_require_shots, e2e_secret_leak, e2e_run_tests, e2e_user, e2e_users, e2e_m2, e2e_m3, e2e_web, e2e_platform  against stand-ins: every sentence they die with is reached
#   Phase 7 (chunk C13, the infrastructure half): e2e_admin and e2e_admins (the administrators' GoTrue login, public.users row, platform.admins row, the disabled one's UPDATE, the read-back; no TOTP factor is made),
#                       e2e_mint's third env line (the service-role key for the platform) and the administrators' passwords, e2e_mail (GoTrue's mail sink, a real invite sent through GoTrue and read back: every way it can go
#                       wrong), e2e_mailpit_read (the two readers of Mailpit's answers, run for real), e2e_m1_nodes (the exact INSERTs of module 1's node rows, in ONE statement, and the read-back through
#                       platform.m1_nodes()), the new GoTrue and platform environment checks of e2e_platform, the preflight's new hops, fixtures.mjs's administrators; and in the compose file: TOTP MFA, GoTrue's SMTP host, the
#                       mail sink (the same image as module 3's), the platform's session dials and their values (impersonation 2 minutes, MFA freshness 30 seconds), module 2's operator key only in the platform's container,
#                       module 3's ADMIN_BREAK_GLASS, no dial of Phase 6's browser configuration; and the helpers of web/e2e/support (TOTP, admin, audit, mail) exist and say what the README says
#   Phase 7 (chunk C13, specs part 4: the break-glass canary): e2e_mint_canary (minted per run, 'bgcanary-' and 32 hex digits, masked before it is kept, printed nowhere, written to no env file, compose file or container),
#                       fixtures.mjs's `breakglassCanary` (shape, never a login's password, never shown in a refusal), e2e_infra_secrets (the canary is one of the secrets every log, output and artifact is read for),
#                       e2e_canary_scan (the logs of the platform, the TLS edge, module 3, its three workers and GoTrue: one red case per container, naming the container and the number of lines and never the canary, a paired
#                       green control, an unreadable log, no canary minted, a container outside the seven), e2e_canary_scan_file (the browser run's own output), their order before the general scans in e2e_secret_leak and
#                       e2e_run_tests, the artifact scan on the canary (a report, a trace), and the specs that carry the canary (the three of them switch their traces and failure pictures off, one helper reads it)
#   consistency         the compose file (digest-pinned images, no port, the profile, hardening, the runner holds no secret), the names in nginx.conf, the compose aliases and the stage, the dials of e2e-platform
#                       against internal/config, the Playwright image tag against web/package.json and the lockfile, the specs against the floor, run.sh (dormant in `full`, E2E_ON evaluated for six settings), the workflows
# NOT covered here (they need a Linux host with Docker): the real docker compose, nginx, GoTrue, the modules, the platform image and Chromium itself; e2e_scope_run, e2e_m1 and e2e_exposure run only there.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; HARNESS="$(cd "$HERE/.." && pwd)"; ROOT="$(cd "$HARNESS/../.." && pwd)"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
unset H_E2E_REPEAT H_E2E_GREP E2E_RUN_ARGS   # the repeat mode's inputs are named per case below: the caller's environment must not leak into a case
MIN=670; cases=0; ok=0; bad=0   # the cases a full run makes (670 at Phase 8 chunk A2): fewer is a selftest that lost its subject
verdict() { # label want-rc want-substring out rc [forbidden-substring]
  local label="$1" want="$2" sub="$3" out="$4" rc="$5" forbid="${6:-}" n f=0
  cases=$((cases+1))
  n=$(printf '%s\n' "$out" | grep -c -F -- "$sub" || true)
  if [ -n "$forbid" ] && printf '%s\n' "$out" | grep -q -F -- "$forbid"; then f=1; fi
  if [ "$rc" -eq "$want" ] && [ "$n" -ge 1 ] && [ "$f" -eq 0 ]; then ok=$((ok+1)); echo "  ok [$label] rc=$rc — $sub"
  else bad=$((bad+1)); echo "  MISMATCH [$label]: rc=$rc (want $want), substring '$sub' found $n times${forbid:+, forbidden text present: $f}"; printf '%s\n' "$out" | sed 's/^/      | /'; fi
}
rnd() { command openssl rand -hex "$1"; }   # `command`: the stand-ins below replace the function openssl, and this must stay the real tool
b64u() { printf '%s' "$1" | base64 | tr -d '=\n' | tr '+/' '-_'; }
FAKE_JWT="$(b64u '{"alg":"HS256","typ":"JWT"}').$(b64u '{"sub":"stand-in","role":"authenticated"}').$(b64u 'a-signature-of-some-length')"   # built here, never stored: a token-shaped string must not sit in a committed file
# hs256_ok <token> <secret>: ok when the token's signature is the HMAC-SHA256 of its first two segments under the secret (an independent computation: openssl, not the program under test)
hs256_ok() { local h p s sig; IFS=. read -r h p s <<< "$1"; sig="$(printf '%s' "$h.$p" | openssl dgst -sha256 -hmac "$2" -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')"; [ -n "$s" ] && [ "$sig" = "$s" ] && echo ok || echo bad; }
claim() { # <token> <member>: one member of the payload
  node -e 'const p=JSON.parse(Buffer.from(process.argv[1].split(".")[1],"base64url").toString());process.stdout.write(String(p[process.argv[2]]))' "$1" "$2"
}

# ── jwt.mjs ──
JWT="$HERE/jwt.mjs"
jwt_run() { ( E2E_JWT_SECRET="$1" node "$JWT" "${@:2}" ) 2>&1; }
SEC="$(rnd 48)"
tok="$(jwt_run "$SEC" anon 3600)"; rc=$?
verdict "jwt.mjs: a token for the role anon" 0 "three-segments" "$([ "$(printf '%s' "$tok" | tr -cd . | wc -c | tr -d ' ')" = 2 ] && echo three-segments || echo "$tok")" "$rc"
verdict "jwt.mjs: its signature is the HMAC-SHA256 of its segments under the secret (computed by openssl)" 0 "ok" "$(hs256_ok "$tok" "$SEC")" 0
verdict "jwt.mjs: CONTROL: the same token does not verify under another secret" 0 "bad" "$(hs256_ok "$tok" "$(rnd 48)")" 0
verdict "jwt.mjs: the header says HS256" 0 "HS256" "$(node -e 'process.stdout.write(Buffer.from(process.argv[1].split(".")[0],"base64url").toString())' "$tok")" 0
verdict "jwt.mjs: the role claim is anon" 0 "anon" "$(claim "$tok" role)" 0
verdict "jwt.mjs: the issuer claim is the one GoTrue accepted for its admin routes" 0 "supabase" "$(claim "$tok" iss)" 0
verdict "jwt.mjs: the lifetime is the ttl asked for" 0 "3600" "$(node -e 'const p=JSON.parse(Buffer.from(process.argv[1].split(".")[1],"base64url").toString());process.stdout.write(String(p.exp-p.iat))' "$tok")" 0
svc="$(jwt_run "$SEC" service_role 14400)"
verdict "jwt.mjs: a token for the role service_role" 0 "service_role" "$(claim "$svc" role)" 0
out="$(jwt_run "" anon 3600)"; rc=$?
verdict "jwt.mjs: no secret is refused" 2 "E2E_JWT_SECRET is missing or shorter than 32 characters" "$out" "$rc"
out="$(jwt_run "short" anon 3600)"; rc=$?
verdict "jwt.mjs: a short secret is refused" 2 "shorter than 32 characters" "$out" "$rc"
out="$(jwt_run "$SEC" admin 3600)"; rc=$?
verdict "jwt.mjs: a role that is neither anon nor service_role is refused" 2 "the role must be one of anon, service_role (got 'admin')" "$out" "$rc"
out="$(jwt_run "$SEC" anon 5)"; rc=$?
verdict "jwt.mjs: a ttl under a minute is refused" 2 "the ttl must be a whole number of seconds" "$out" "$rc"
out="$(jwt_run "$SEC" anon soon)"; rc=$?
verdict "jwt.mjs: a ttl that is not a number is refused" 2 "the ttl must be a whole number of seconds" "$out" "$rc"
case "$out" in *"$SEC"*) leaked=yes;; *) leaked=no;; esac
verdict "jwt.mjs: a refusal never shows the secret" 0 "no" "$leaked" 0

# ── the stand-ins of the stage ──
cat > "$T/env.sh" <<'EOF'
die() { echo "DIE: $*"; exit 1; }
banner() { echo "BANNER [$1] $2"; }
MASKLOG="$WORK/mask.log"
mask() { if [ -f "$WORK/harness.env" ] && grep -qF -- "$1" "$WORK/harness.env"; then echo "AFTER_WRITE" >> "$MASKLOG"; else echo "BEFORE_WRITE" >> "$MASKLOG"; fi; }
DC() { echo "DC called: $*" >&2; return 1; }
sleep() { :; }
STAGE=selftest
EOF

# ── e2e_mint ──
mint_run() { # mode: good | empty | short | nogotrue | noenv | mode644 | mode600 | samejwt
  W="$T/w-$1"; rm -rf "$W"; mkdir -p "$W"; ( umask 077; : > "$W/harness.env" ); [ "$1" != noenv ] || rm -f "$W/harness.env"
  ( set -u; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"
    GT_JWT_SECRET="$SEC"; GT_DB_PASS="$(rnd 16)"; JOBS_JWT="$(rnd 32)"; JOBS_M1K="$(rnd 32)"; JOBS_VENDOR="$(rnd 32)"
    [ "$1" != nogotrue ] || GT_JWT_SECRET=""
    case "$1" in
      empty)   openssl() { :; };;
      short)   openssl() { rnd 5; };;
      samejwt) openssl() { printf '%s\n' "$JOBS_JWT"; };;
      *)       openssl() { rnd "$3"; };;
    esac
    case "$1" in
      mode644) e2e_enforces_modes() { return 0; }; e2e_mode_of() { echo 644; };;
      mode600) e2e_enforces_modes() { return 0; }; e2e_mode_of() { echo 600; };;
      *)       e2e_enforces_modes() { return 1; };;
    esac
    e2e_mint; for t in a b c s n; do n="E2E_PW_$t"; printf '%s\n' "${!n}" >> "$WORK/pw.txt"; done; for t in a b nomfa disabled c1 c2 late att; do n="E2E_ADMIN_PW_$t"; printf '%s\n' "${!n}" >> "$WORK/pw.txt"; done
    for t in a b nomfa disabled c1 c2 late att; do n="E2E_ADMIN_CODE_$t"; [ -z "${!n:-}" ] || printf '%s=%s\n' "$t" "${!n}" >> "$WORK/codes.txt"; done
    echo "KEYS: ${#E2E_UNSUB} ${#E2E_ANON} ${#E2E_SERVICE}"; echo "SERVICE-KEY-HASH: $(printf '%s' "$E2E_SERVICE" | command openssl dgst -sha256 -r | cut -c1-16)" ) 2>&1
}
out="$(mint_run good)"; rc=$?
verdict "e2e_mint: a good mint" 0 "masked, none printed" "$out" "$rc"
env="$T/w-good/harness.env"
verdict "e2e_mint: exactly three H_ lines in the env file, one of each name (the unsubscribe secret, the anon key and, since Phase 7, the service-role key the platform is given)" 0 "three" "$([ "$(grep -c '^H_' "$env")" = 3 ] && [ "$(grep -c '^H_E2E_UNSUBSCRIBE_SECRET=' "$env")" = 1 ] && [ "$(grep -c '^H_E2E_ANON_KEY=' "$env")" = 1 ] && [ "$(grep -c '^H_E2E_SERVICE_KEY=' "$env")" = 1 ] && echo three || echo "$(grep -c '^H_' "$env") lines")" 0
usec="$(sed -n 's/^H_E2E_UNSUBSCRIBE_SECRET=//p' "$env")"; anon="$(sed -n 's/^H_E2E_ANON_KEY=//p' "$env")"
verdict "e2e_mint: the unsubscribe secret is 64 hexadecimal characters" 0 "hex64" "$(printf '%s\n' "$usec" | grep -qE '^[0-9a-f]{64}$' && echo hex64 || echo "$usec")" 0
verdict "e2e_mint: the unsubscribe secret is not GoTrue's" 0 "different" "$([ "$usec" != "$SEC" ] && echo different || echo same)" 0
verdict "e2e_mint: the anon key verifies under GoTrue's secret (computed by openssl)" 0 "ok" "$(hs256_ok "$anon" "$SEC")" 0
verdict "e2e_mint: the anon key has the role anon" 0 "anon" "$(claim "$anon" role)" 0
svckey="$(sed -n 's/^H_E2E_SERVICE_KEY=//p' "$env")"
verdict "e2e_mint: the service-role key the platform is given verifies under GoTrue's secret (computed by openssl)" 0 "ok" "$(hs256_ok "$svckey" "$SEC")" 0
verdict "e2e_mint: ... it has the role service_role (what GoTrue's admin routes, the invite among them, ask for) and is not the anon key" 0 "service_role" "$([ "$svckey" != "$anon" ] && claim "$svckey" role || echo same-as-anon)" 0
verdict "e2e_mint: ... and it is the very key the stage keeps for its own calls to GoTrue (one key, two users of it)" 0 "same-key" "$([ "$(printf '%s' "$svckey" | openssl dgst -sha256 -r | cut -c1-16)" = "$(printf '%s\n' "$out" | sed -n 's/^SERVICE-KEY-HASH: //p')" ] && echo same-key || echo different)" 0
verdict "e2e_mint: all twenty-one secrets (three keys, five users' passwords, eight administrators' passwords, five enrolment codes) were masked BEFORE they were written or used" 0 "21 before, 0 after" "$(printf '%s before, %s after' "$(grep -c BEFORE_WRITE "$T/w-good/mask.log")" "$(grep -c AFTER_WRITE "$T/w-good/mask.log" || true)")" 0
verdict "e2e_mint: the two keys and the unsubscribe secret are kept for the leak scans" 0 "KEYS: 64" "$out" "$rc"
verdict "e2e_mint: thirteen distinct 24-character passwords (five users, eight administrators)" 0 "thirteen-distinct" "$([ "$(sort -u "$T/w-good/pw.txt" | wc -l | tr -d ' ')" = 13 ] && [ "$(awk '{ if (length($0) != 24) bad=1 } END { print bad+0 }' "$T/w-good/pw.txt")" = 0 ] && echo thirteen-distinct || echo wrong)" 0
verdict "e2e_mint: an enrolment code for each administrator who has one (a, b, c1, c2 live and late expired) and for nobody else: five codes of 32 lower-case hexadecimal characters, all different, none a password" 0 "five-codes" "$(c="$T/w-good/codes.txt"; [ "$(wc -l < "$c" | tr -d ' ')" = 5 ] && [ "$(cut -d= -f1 "$c" | sort | tr '\n' ' ')" = "a b c1 c2 late " ] && [ "$(cut -d= -f2 "$c" | sort -u | wc -l | tr -d ' ')" = 5 ] && [ "$(cut -d= -f2 "$c" | grep -cE '^[0-9a-f]{32}$')" = 5 ] && ! grep -qxF -f <(cut -d= -f2 "$c") "$T/w-good/pw.txt" && echo five-codes || echo wrong)" 0
verdict "e2e_mint: ... a code is never written to the env file (it is in no container's environment: only its hash reaches the database, at stage 7b)" 0 "none" "$(! grep -qF -f <(cut -d= -f2 "$T/w-good/codes.txt") "$env" && echo none || echo present)" 0
leaked=no; for v in "$usec" "$anon" "$svckey" $(cat "$T/w-good/pw.txt") $(cut -d= -f2 "$T/w-good/codes.txt"); do [ -z "$v" ] || case "$out" in *"$v"*) leaked=yes;; esac; done
verdict "e2e_mint: the output never shows a secret, a key or a password" 0 "no" "$leaked" 0
out="$(mint_run empty)"; rc=$?
verdict "e2e_mint: a tool that printed nothing is refused" 1 "could not mint the e2e scope's unsubscribe secret" "$out" "$rc"
out="$(mint_run short)"; rc=$?
verdict "e2e_mint: a secret of the wrong length is refused" 1 "openssl rand printed 10 characters, want 64" "$out" "$rc"
out="$(mint_run samejwt)"; rc=$?
verdict "e2e_mint: a secret equal to another credential of the run is refused" 1 "equals another secret of this run" "$out" "$rc"
out="$(mint_run nogotrue)"; rc=$?
verdict "e2e_mint: without GoTrue's secret nothing is signed" 1 "GoTrue's JWT secret was not minted" "$out" "$rc"
out="$(mint_run noenv)"; rc=$?
verdict "e2e_mint: no env file" 1 "the env file is missing" "$out" "$rc"
out="$(mint_run mode644)"; rc=$?
verdict "e2e_mint: an env file that is mode 644 (where modes are kept)" 1 "is mode 644, expected 600" "$out" "$rc"
out="$(mint_run mode600)"; rc=$?
verdict "e2e_mint: the same host with a mode-600 env file is green (the control of the case above)" 0 "masked, none printed" "$out" "$rc"

# ── e2e_tls (openssl runs for real) ──
mkcert() { ( cd "$1" && MSYS_NO_PATHCONV=1 openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 2 -keyout key -out crt -subj "/CN=$2" -addext "subjectAltName=$3" >/dev/null 2>&1 ); }   # <dir> <common name> <alt names>: relative names, no path rewriting of /CN= (Git Bash on Windows)
tls_run() { # mode: good | fail | noauth | noapp | expired | mismatch
  W="$T/tls-$1"; rm -rf "$W"; mkdir -p "$W"
  P="$T/prep-$1"; rm -rf "$P"; mkdir -p "$P"
  case "$1" in
    noauth)   mkcert "$P" app.harness.test "DNS:app.harness.test";;
    noapp)    mkcert "$P" auth.harness.test "DNS:auth.harness.test";;
    expired)  mkcert "$P" app.harness.test "DNS:app.harness.test,DNS:auth.harness.test";;   # a good certificate; the stand-in below answers the expiry check as an expiring one would
    mismatch) mkcert "$P" app.harness.test "DNS:app.harness.test,DNS:auth.harness.test"; ( cd "$P" && openssl ecparam -name prime256v1 -genkey -noout -out key >/dev/null 2>&1 );;
  esac
  ( set -u; WORK="$W"; export WORK; . "$T/env.sh"; . "$HERE/stage.sh"
    e2e_enforces_modes() { return 1; }
    case "$1" in
      fail) openssl() { echo "openssl: boom"; return 1; };;
      good) ;;
      *)    MODE="$1"; openssl() { if [ "$1" = req ]; then while [ $# -gt 0 ]; do case "$1" in -keyout) cp "$P/key" "$2";; -out) cp "$P/crt" "$2";; esac; shift; done; return 0; fi
              if [ "$MODE" = expired ]; then case " $* " in *" -checkend "*) return 1;; esac; fi
              command openssl "$@"; };;
    esac
    e2e_tls; echo "RC: $?"; ls "$WORK/e2e/tls" 2>/dev/null | tr '\n' ' ' ) 2>&1
}
out="$(tls_run good)"; rc=$?
verdict "e2e_tls: a good certificate" 0 "TLS: a per-run self-signed certificate (ECDSA P-256, 2 days) for app.harness.test and auth.harness.test" "$out" "$rc"
verdict "e2e_tls: ... the directory holds the key and the certificate" 0 "tls.crt tls.key" "$out" "$rc"
verdict "e2e_tls: ... and the certificate carries both names as subject alternative names (read back by openssl)" 0 "both-names" "$(t="$(openssl x509 -in "$T/tls-good/e2e/tls/tls.crt" -noout -text | grep -A1 'Subject Alternative Name')"; printf '%s' "$t" | grep -q 'DNS:app.harness.test' && printf '%s' "$t" | grep -q 'DNS:auth.harness.test' && echo both-names || echo "$t")" 0
verdict "e2e_tls: ... and it is not a certificate authority (CA:FALSE)" 0 "leaf" "$(openssl x509 -in "$T/tls-good/e2e/tls/tls.crt" -noout -text | grep -q 'CA:FALSE' && echo leaf || echo other)" 0
out="$(tls_run fail)"; rc=$?
verdict "e2e_tls: a tool that fails" 1 "openssl could not make the run's self-signed certificate" "$out" "$rc"
out="$(tls_run noauth)"; rc=$?
verdict "e2e_tls: a certificate without the GoTrue name" 1 "does not carry the name auth.harness.test" "$out" "$rc"
out="$(tls_run noapp)"; rc=$?
verdict "e2e_tls: a certificate without the platform's name" 1 "does not carry the name app.harness.test" "$out" "$rc"
out="$(tls_run expired)"; rc=$?
verdict "e2e_tls: a certificate that expires within the hour" 1 "the certificate expires within the hour" "$out" "$rc"
out="$(tls_run mismatch)"; rc=$?
verdict "e2e_tls: a key that is not the certificate's" 1 "the certificate and its key are not a pair" "$out" "$rc"

# ── check-report.mjs ──
CR="$HERE/check-report.mjs"
report() { # <expected> <unexpected> <flaky> <skipped> -> a Playwright-shaped report on stdout
  node -e 'const [e,u,f,s]=process.argv.slice(1).map(Number);const specs=Array.from({length:e+u+f+s},(_,i)=>({title:"t"+(i+1),tests:[{status:i<e?"expected":i<e+u?"unexpected":i<e+u+f?"flaky":"skipped"}]}));console.log(JSON.stringify({stats:{expected:e,unexpected:u,flaky:f,skipped:s},suites:[{title:"smoke.spec.ts",specs}]}))' "$@"
}
cr() { node "$CR" "$@" 2>&1; }
report 10 0 0 0 > "$T/r-good.json"
out="$(cr "$T/r-good.json" 10 10)"; rc=$?
verdict "check-report: ten listed, ten ran, ten passed" 0 "check-report: OK" "$out" "$rc"
verdict "check-report: ... the counts and the titles are printed" 0 "10 passed, 0 failed, 0 flaky, 0 skipped, 10 test(s) named in the report" "$out" "$rc"
report 9 1 0 0 > "$T/r-fail.json"; out="$(cr "$T/r-fail.json" 10 10)"; rc=$?
verdict "check-report: a failed test" 1 "RED - 1 test(s) failed" "$out" "$rc"
report 9 0 1 0 > "$T/r-flaky.json"; out="$(cr "$T/r-flaky.json" 10 10)"; rc=$?
verdict "check-report: a test that passed only on a retry" 1 "passed only on a retry (flaky)" "$out" "$rc"
report 9 0 0 1 > "$T/r-skip.json"; out="$(cr "$T/r-skip.json" 9 10)"; rc=$?
verdict "check-report: a skipped test" 1 "were skipped: a test that cannot run FAILS, it never skips" "$out" "$rc"
report 4 0 0 0 > "$T/r-few.json"; out="$(cr "$T/r-few.json" 10)"; rc=$?
verdict "check-report: fewer tests than the floor" 1 "only 4 test(s) ran, the floor is 10" "$out" "$rc"
out="$(cr "$T/r-good.json" 10 12)"; rc=$?
verdict "check-report: a listed spec that did not run" 1 "12 test(s) were listed and 10 ran" "$out" "$rc"
: > "$T/r-empty.json"; out="$(cr "$T/r-empty.json" 10)"; rc=$?
verdict "check-report: an empty file" 1 "is empty: the run wrote no report" "$out" "$rc"
out="$(cr "$T/r-missing.json" 10)"; rc=$?
verdict "check-report: a missing file" 1 "cannot be read as a report" "$out" "$rc"
printf '{"hello":"world"}' > "$T/r-foreign.json"; out="$(cr "$T/r-foreign.json" 10)"; rc=$?
verdict "check-report: a JSON file that is not a report" 1 "it is not a Playwright JSON report" "$out" "$rc"
printf 'not json' > "$T/r-garbage.json"; out="$(cr "$T/r-garbage.json" 10)"; rc=$?
verdict "check-report: a file that is not JSON" 1 "cannot be read as a report" "$out" "$rc"
out="$(cr "$T/r-good.json" 0)"; rc=$?
verdict "check-report: a floor of zero is refused" 2 "usage: check-report.mjs" "$out" "$rc"

# the REPEAT MODE (Phase 8, chunk A1b): one test run n times with --retries=0; red unless n executions all passed at their FIRST attempt; a retry attempt is a failure even when it passed
rreport() { # <passed at the first attempt> <failed> <passed only on a retry> [<said expected but holding a second attempt>] -> the report of ONE test run n times, with the per-attempt `results` the repeat mode reads (NORESULTS=1 leaves them out)
  node -e 'const [p,f,r,h]=process.argv.slice(1).map(Number);const strip=process.env.NORESULTS==="1";const mk=(status,results)=>({title:"a verification job has no Pause",tests:[strip?{status}:{status,results}]});const specs=[];for(let i=0;i<p;i++)specs.push(mk("expected",[{retry:0,status:"passed"}]));for(let i=0;i<f;i++)specs.push(mk("unexpected",[{retry:0,status:"failed"}]));for(let i=0;i<r;i++)specs.push(mk("flaky",[{retry:0,status:"failed"},{retry:1,status:"passed"}]));for(let i=0;i<(h||0);i++)specs.push(mk("expected",[{retry:0,status:"failed"},{retry:1,status:"passed"}]));console.log(JSON.stringify({stats:{expected:p+(h||0),unexpected:f,flaky:r,skipped:0},suites:[{title:"job-controls.spec.ts",specs}]}))' "$@"
}
rreport 10 0 0 > "$T/rr-good.json"; out="$(cr "$T/rr-good.json" 10 10 --repeat=10)"; rc=$?
verdict "check-report repeat: ten of ten passed at their first attempt" 0 "check-report: OK" "$out" "$rc"
verdict "check-report repeat: ... and it says so in the one line the dispatch looks for" 0 "E2E-REPEAT: 10 of 10 executions passed (retries 0)" "$out" "$rc"
rreport 9 1 0 > "$T/rr-fail.json"; out="$(cr "$T/rr-fail.json" 10 10 --repeat=10)"; rc=$?
verdict "check-report repeat: nine of ten passed (one failed) is red" 1 "E2E-REPEAT: 9 of 10 executions passed (retries 0)" "$out" "$rc"
verdict "check-report repeat: ... for the failed test, and for the count of passes" 1 "9 of 10 executions passed at the first attempt" "$out" "$rc"
rreport 9 0 1 > "$T/rr-flaky.json"; out="$(cr "$T/rr-flaky.json" 10 10 --repeat=10)"; rc=$?
verdict "check-report repeat: ten passed but one of them only on a retry is red, and the line counts the retry" 1 "E2E-REPEAT: 9 of 10 executions passed (retries 1)" "$out" "$rc"
verdict "check-report repeat: ... a retry attempt is named as a failure of the mode" 1 "retry attempt(s) are in the report: a retry is a failure in the repeat mode" "$out" "$rc"
verdict "check-report repeat: ... and Playwright's own word for it is still reported" 1 "passed only on a retry (flaky)" "$out" "$rc"
rreport 9 0 0 1 > "$T/rr-hidden.json"; out="$(cr "$T/rr-hidden.json" 10 10 --repeat=10)"; rc=$?
verdict "check-report repeat: a test that says expected but holds a SECOND attempt is red on the attempts alone (the check does not trust the status)" 1 "E2E-REPEAT: 9 of 10 executions passed (retries 1)" "$out" "$rc"
verdict "check-report repeat: ... the control above: the same ten tests with no second attempt are green" 0 "check-report: OK" "$(cr "$T/rr-good.json" 10 10 --repeat=10)" 0
rreport 9 0 0 > "$T/rr-few.json"; out="$(cr "$T/rr-few.json" 10 10 --repeat=10)"; rc=$?
verdict "check-report repeat: only nine executions ran (n minus one) is red" 1 "E2E-REPEAT: 9 of 10 executions passed (retries 0)" "$out" "$rc"
verdict "check-report repeat: ... the floor of the repeat is n" 1 "only 9 test(s) ran, the floor is 10" "$out" "$rc"
out="$(NORESULTS=1 rreport 10 0 0 > "$T/rr-nores.json"; cr "$T/rr-nores.json" 10 10 --repeat=10)"; rc=$?
verdict "check-report repeat: a report that carries no per-attempt results cannot show there was no retry, so it is red" 1 "carry no per-attempt results" "$out" "$rc"
rreport 12 0 0 > "$T/rr-many.json"; out="$(cr "$T/rr-many.json" 10 10 --repeat=10)"; rc=$?
verdict "check-report repeat: twelve executions when ten were asked for is red (the list promised ten)" 1 "10 test(s) were listed and 12 ran" "$out" "$rc"
out="$(cr "$T/r-missing.json" 10 10 --repeat=10)"; rc=$?
verdict "check-report repeat: a missing report is red and the line says it does not know the retries" 1 "E2E-REPEAT: 0 of 10 executions passed (retries unknown)" "$out" "$rc"
out="$(cr "$T/rr-good.json" 10 10 --repeat=0)"; rc=$?
verdict "check-report repeat: zero executions is a usage error" 2 "usage: check-report.mjs" "$out" "$rc"
out="$(cr "$T/rr-good.json" 10 10 --repeat=ten)"; rc=$?
verdict "check-report repeat: a number that is not a number is a usage error" 2 "usage: check-report.mjs" "$out" "$rc"
out="$(cr "$T/rr-good.json" 9 10 --repeat=10)"; rc=$?
verdict "check-report repeat: a minimum that is not n is a usage error (the floor of the repeat is n)" 2 "the repeat mode needs the listed count and a minimum equal to the number of executions" "$out" "$rc"
out="$(cr "$T/rr-good.json" 10 --repeat=10)"; rc=$?
verdict "check-report repeat: no listed count is a usage error" 2 "the repeat mode needs the listed count" "$out" "$rc"
out="$(cr "$T/r-good.json" 10 10)"; rc=$?
verdict "check-report repeat: CONTROL: a report with no per-attempt results is still green WITHOUT the flag (the normal mode is unchanged)" 0 "check-report: OK" "$out" "$rc" "E2E-REPEAT"

# ── fixtures.mjs ──
FX="$HERE/fixtures.mjs"
UUID_A="11111111-1111-4111-8111-111111111111"; UUID_B="22222222-2222-4222-8222-222222222222"; UUID_S="33333333-3333-4333-8333-333333333333"
UUID_ADA="aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"; UUID_ADB="bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"; UUID_ADN="cccccccc-cccc-4ccc-8ccc-cccccccccccc"; UUID_ADD="dddddddd-dddd-4ddd-8ddd-dddddddddddd"
UUID_ADC1="eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"; UUID_ADC2="ffffffff-ffff-4fff-8fff-ffffffffffff"; UUID_ADL="99999999-9999-4999-8999-999999999999"; UUID_ADT="88888888-8888-4888-8888-888888888888"
CODE_A="a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"; CODE_B="b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"; CODE_C1="c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"; CODE_C2="d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"; CODE_L="e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
BGC="bgcanary-$(rnd 16)"   # the break-glass canary of the fixtures set: built here, never stored
LINK="https://auth.harness.test/auth/v1/verify?token=a1b2c3&type=invite&redirect_to=https%3A%2F%2Fapp.harness.test"
fx_env() { # prints the variables of a good fixture set, one per line, for a subshell to export
  cat <<EOF
E2E_TAGS=a b s
E2E_APP_URL=https://app.harness.test
E2E_AUTH_URL=https://auth.harness.test/auth/v1
E2E_ISSUER=https://auth.harness.test/auth/v1
E2E_SINK_URL=http://smtp-ctl:8025
E2E_M3_SINK_HOST=10.smtp-ctl.example.test
E2E_SINK_SMTP_PORT=1025
E2E_ID_a=$UUID_A
E2E_EMAIL_a=e2e-a@example.test
E2E_PW_a=aaaaaaaaaaaaaaaaaaaaaaaa
E2E_LINK_a=$LINK
E2E_FUNDED_a=1
E2E_M2ACCOUNT_a=acct-a
E2E_ID_b=$UUID_B
E2E_EMAIL_b=e2e-b@example.test
E2E_PW_b=bbbbbbbbbbbbbbbbbbbbbbbb
E2E_LINK_b=$LINK
E2E_FUNDED_b=1
E2E_M2ACCOUNT_b=acct-b
E2E_ID_s=$UUID_S
E2E_EMAIL_s=e2e-s@example.test
E2E_PW_s=ssssssssssssssssssssssss
E2E_LINK_s=$LINK
E2E_FUNDED_s=0
E2E_M2ACCOUNT_s=
E2E_ADMINS=a b nomfa disabled c1 c2 late att
E2E_ADMIN_CODESTATE_a=live
E2E_ADMIN_CODE_a=$CODE_A
E2E_ADMIN_CODESTATE_b=live
E2E_ADMIN_CODE_b=$CODE_B
E2E_ADMIN_CODESTATE_nomfa=none
E2E_ADMIN_CODE_nomfa=
E2E_ADMIN_CODESTATE_disabled=none
E2E_ADMIN_CODE_disabled=
E2E_ADMIN_ID_c1=$UUID_ADC1
E2E_ADMIN_EMAIL_c1=e2e-admin-c1@example.test
E2E_ADMIN_PW_c1=1eeeeeeeeeeeeeeeeeeeeeee
E2E_ADMIN_NAME_c1=E2E Admin C1
E2E_ADMIN_STATE_c1=active
E2E_ADMIN_MFA_c1=enrol
E2E_ADMIN_CODESTATE_c1=live
E2E_ADMIN_CODE_c1=$CODE_C1
E2E_ADMIN_ID_c2=$UUID_ADC2
E2E_ADMIN_EMAIL_c2=e2e-admin-c2@example.test
E2E_ADMIN_PW_c2=1ffffffffffffffffffffff
E2E_ADMIN_NAME_c2=E2E Admin C2
E2E_ADMIN_STATE_c2=active
E2E_ADMIN_MFA_c2=enrol
E2E_ADMIN_CODESTATE_c2=live
E2E_ADMIN_CODE_c2=$CODE_C2
E2E_ADMIN_ID_late=$UUID_ADL
E2E_ADMIN_EMAIL_late=e2e-admin-late@example.test
E2E_ADMIN_PW_late=1999999999999999999999
E2E_ADMIN_NAME_late=E2E Admin Late
E2E_ADMIN_STATE_late=active
E2E_ADMIN_MFA_late=never
E2E_ADMIN_CODESTATE_late=expired
E2E_ADMIN_CODE_late=$CODE_L
E2E_ADMIN_ID_att=$UUID_ADT
E2E_ADMIN_EMAIL_att=e2e-admin-att@example.test
E2E_ADMIN_PW_att=1888888888888888888888
E2E_ADMIN_NAME_att=E2E Admin Attacker
E2E_ADMIN_STATE_att=active
E2E_ADMIN_MFA_att=never
E2E_ADMIN_CODESTATE_att=none
E2E_ADMIN_CODE_att=
E2E_ADMIN_ID_a=$UUID_ADA
E2E_ADMIN_EMAIL_a=e2e-admin-a@example.test
E2E_ADMIN_PW_a=1aaaaaaaaaaaaaaaaaaaaaaa
E2E_ADMIN_NAME_a=E2E Admin A
E2E_ADMIN_STATE_a=active
E2E_ADMIN_MFA_a=enrol
E2E_ADMIN_ID_b=$UUID_ADB
E2E_ADMIN_EMAIL_b=e2e-admin-b@example.test
E2E_ADMIN_PW_b=1bbbbbbbbbbbbbbbbbbbbbbb
E2E_ADMIN_NAME_b=E2E Admin B
E2E_ADMIN_STATE_b=active
E2E_ADMIN_MFA_b=enrol
E2E_ADMIN_ID_nomfa=$UUID_ADN
E2E_ADMIN_EMAIL_nomfa=e2e-admin-nomfa@example.test
E2E_ADMIN_PW_nomfa=1cccccccccccccccccccccc
E2E_ADMIN_NAME_nomfa=E2E Admin NoMfa
E2E_ADMIN_STATE_nomfa=active
E2E_ADMIN_MFA_nomfa=never
E2E_ADMIN_ID_disabled=$UUID_ADD
E2E_ADMIN_EMAIL_disabled=e2e-admin-disabled@example.test
E2E_ADMIN_PW_disabled=1dddddddddddddddddddddd
E2E_ADMIN_NAME_disabled=E2E Admin Disabled
E2E_ADMIN_STATE_disabled=disabled
E2E_ADMIN_MFA_disabled=enrol
E2E_BREAKGLASS_CANARY=$BGC
EOF
}
fx_run() { # <sed expression applied to the variable lines, or empty> -> output and status of fixtures.mjs
  ( set -u; while IFS= read -r l; do export "${l%%=*}=${l#*=}"; done < <(fx_env | sed "${1:-s/^X//}"); node "$FX" 2>&1 )
}
out="$(fx_run)"; rc=$?
verdict "fixtures.mjs: a good set writes the document" 0 '"version": 1' "$out" "$rc"
verdict "fixtures.mjs: ... valid JSON with the three users, the eight administrators (each with its code state and its code), the urls, the break-glass canary and no stray member" 0 "shape-ok" "$(printf '%s' "$out" | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{const j=JSON.parse(s);const u=Object.keys(j.users).join(",");console.log(Object.keys(j).join(",")==="version,urls,users,admins,breakglassCanary"&&/^bgcanary-[0-9a-f]{32}$/.test(j.breakglassCanary)&&Object.keys(j.admins).join(",")==="a,b,nomfa,disabled,c1,c2,late,att"&&j.admins.a.active===true&&j.admins.a.mfa==="enrol"&&j.admins.nomfa.mfa==="never"&&j.admins.disabled.active===false&&j.admins.a.display_name==="E2E Admin A"&&j.admins.a.code==="live"&&/^[0-9a-f]{32}$/.test(j.admins.a.enrolment_code)&&j.admins.late.code==="expired"&&j.admins.att.code==="none"&&j.admins.att.enrolment_code===""&&j.admins.disabled.code==="none"&&j.admins.a.password.length>=16&&u==="a,b,s"&&j.users.a.funded===true&&j.users.s.funded===false&&j.users.s.m2_account_id===null&&j.users.a.m2_account_id==="acct-a"&&j.urls.sink_smtp_port===1025?"shape-ok":s)})')" 0
out="$(fx_run 's/^E2E_ID_a=.*/E2E_ID_a=not-a-uuid/')"; rc=$?
verdict "fixtures.mjs: an id that is not a uuid" 1 "E2E_ID_a: must be a lower-case uuid" "$out" "$rc"
out="$(fx_run '/^E2E_PW_b=/d')"; rc=$?
verdict "fixtures.mjs: a missing password names the variable" 1 "E2E_PW_b: is not set" "$out" "$rc"
out="$(fx_run 's/^E2E_PW_a=.*/E2E_PW_a=short/')"; rc=$?
verdict "fixtures.mjs: a password under 16 characters" 1 "E2E_PW_a: must be at least 16 characters" "$out" "$rc"
case "$out" in *short*) leaked=yes;; *) leaked=no;; esac
verdict "fixtures.mjs: ... and a refusal never shows the value" 0 "no" "$leaked" 0
out="$(fx_run 's#^E2E_LINK_a=.*#E2E_LINK_a=http://gotrue:9999/verify?token=a1\&type=invite#')"; rc=$?
verdict "fixtures.mjs: an invite link that is not under the public GoTrue address" 1 "E2E_LINK_a: must be an invite link under https://auth.harness.test/auth/v1/verify" "$out" "$rc"
out="$(fx_run 's/type=invite/type=recovery/')"; rc=$?
verdict "fixtures.mjs: a link that is not an invite" 1 "must be an invite link" "$out" "$rc"
out="$(fx_run "s/^E2E_ID_b=.*/E2E_ID_b=$UUID_A/")"; rc=$?
verdict "fixtures.mjs: two users with one id" 1 "equals another user's id" "$out" "$rc"
out="$(fx_run 's/^E2E_PW_b=.*/E2E_PW_b=aaaaaaaaaaaaaaaaaaaaaaaa/')"; rc=$?
verdict "fixtures.mjs: two users with one password" 1 "equals another user's password" "$out" "$rc"
out="$(fx_run 's/^E2E_M2ACCOUNT_a=.*/E2E_M2ACCOUNT_a=/')"; rc=$?
verdict "fixtures.mjs: a funded user with no sending account at module 2" 1 "E2E_M2ACCOUNT_a: is empty for a funded user" "$out" "$rc"
out="$(fx_run 's/^E2E_M2ACCOUNT_s=.*/E2E_M2ACCOUNT_s=acct-s/')"; rc=$?
verdict "fixtures.mjs: an unfunded user with a sending account" 1 "E2E_M2ACCOUNT_s: is set for a user who is not funded" "$out" "$rc"
out="$(fx_run 's/^E2E_FUNDED_s=.*/E2E_FUNDED_s=1/; s/^E2E_M2ACCOUNT_s=.*/E2E_M2ACCOUNT_s=acct-s/')"; rc=$?
verdict "fixtures.mjs: no user without credits (the error-state specs would have nobody to sign in as)" 1 "at least one funded user and one user without credits" "$out" "$rc"
out="$(fx_run 's/^E2E_FUNDED_a=.*/E2E_FUNDED_a=yes/')"; rc=$?
verdict "fixtures.mjs: a funded flag that is not 1 or 0" 1 "E2E_FUNDED_a: must be 1 or 0" "$out" "$rc"
out="$(fx_run 's#^E2E_AUTH_URL=.*#E2E_AUTH_URL=http://auth.harness.test/auth/v1#')"; rc=$?
verdict "fixtures.mjs: a plain-http GoTrue address" 1 "E2E_AUTH_URL: must be a https address" "$out" "$rc"
out="$(fx_run 's/^E2E_TAGS=.*/E2E_TAGS=/')"; rc=$?
verdict "fixtures.mjs: no user at all" 2 "E2E_TAGS names no user" "$out" "$rc"
out="$(fx_run 's/^E2E_TAGS=.*/E2E_TAGS=a B s/')"; rc=$?
verdict "fixtures.mjs: a tag that is not lower case" 1 "the tag 'B' must be lower case letters and digits" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_ID_a=.*/E2E_ADMIN_ID_a=not-a-uuid/')"; rc=$?
verdict "fixtures.mjs: an administrator id that is not a uuid" 1 "E2E_ADMIN_ID_a: must be a lower-case uuid" "$out" "$rc"
out="$(fx_run '/^E2E_ADMIN_PW_b=/d')"; rc=$?
verdict "fixtures.mjs: a missing administrator password names the variable" 1 "E2E_ADMIN_PW_b: is not set" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_PW_a=.*/E2E_ADMIN_PW_a=short/')"; rc=$?
verdict "fixtures.mjs: an administrator password under 16 characters" 1 "E2E_ADMIN_PW_a: must be at least 16 characters" "$out" "$rc"
case "$out" in *short*) leaked=yes;; *) leaked=no;; esac
verdict "fixtures.mjs: ... and a refusal never shows the value" 0 "no" "$leaked" 0
out="$(fx_run 's/^E2E_ADMIN_PW_a=.*/E2E_ADMIN_PW_a=aaaaaaaaaaaaaaaaaaaaaaaa/')"; rc=$?
verdict "fixtures.mjs: an administrator with a user's password" 1 "E2E_ADMIN_PW_a: equals another login's password" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_EMAIL_a=.*/E2E_ADMIN_EMAIL_a=e2e-a@example.test/')"; rc=$?
verdict "fixtures.mjs: an administrator with a user's address" 1 "E2E_ADMIN_EMAIL_a: equals another login's email" "$out" "$rc"
out="$(fx_run "s/^E2E_ADMIN_ID_b=.*/E2E_ADMIN_ID_b=$UUID_ADA/")"; rc=$?
verdict "fixtures.mjs: two administrators with one id" 1 "E2E_ADMIN_ID_b: equals another login's id" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_NAME_b=.*/E2E_ADMIN_NAME_b=E2E Admin A/')"; rc=$?
verdict "fixtures.mjs: two administrators with one display name (the audit log could not tell them apart)" 1 "E2E_ADMIN_NAME_b: equals another administrator's display name" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_NAME_a=.*/E2E_ADMIN_NAME_a= /')"; rc=$?
verdict "fixtures.mjs: a blank display name (platform.admins refuses it)" 1 "E2E_ADMIN_NAME_a: must not be blank" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_STATE_a=.*/E2E_ADMIN_STATE_a=gone/')"; rc=$?
verdict "fixtures.mjs: an administrator state that is neither active nor disabled" 1 "E2E_ADMIN_STATE_a: must be active or disabled" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_MFA_a=.*/E2E_ADMIN_MFA_a=maybe/')"; rc=$?
verdict "fixtures.mjs: a second-step setting that is neither enrol nor never" 1 "E2E_ADMIN_MFA_a: must be enrol or never" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_STATE_disabled=.*/E2E_ADMIN_STATE_disabled=active/')"; rc=$?
verdict "fixtures.mjs: no disabled administrator (nobody to prove a disabled admin is refused)" 1 "the fixtures need a disabled administrator" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_MFA_\(nomfa\|late\|att\)=.*/E2E_ADMIN_MFA_\1=enrol/')"; rc=$?
verdict "fixtures.mjs: no administrator who never enrols (nobody to prove an aal1 session is refused)" 1 "the fixtures need an active administrator who never enrols a second step" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_MFA_\(b\|c1\|c2\)=.*/E2E_ADMIN_MFA_\1=never/')"; rc=$?
verdict "fixtures.mjs: only one administrator who may enrol (the audit log needs a second name)" 1 "at least two active administrators who may enrol a second step" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMINS=.*/E2E_ADMINS=/')"; rc=$?
verdict "fixtures.mjs: no administrator at all" 1 "E2E_ADMINS: names no administrator" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMINS=.*/E2E_ADMINS=a B nomfa disabled/')"; rc=$?
verdict "fixtures.mjs: an administrator tag that is not lower case" 1 "the tag 'B' must be lower case letters and digits" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMINS=.*/E2E_ADMINS=a b b nomfa disabled/')"; rc=$?
verdict "fixtures.mjs: an administrator tag named twice" 1 "the tag 'b' is named twice" "$out" "$rc"
# the enrolment codes (Phase 8, chunk A2)
out="$(fx_run 's/^E2E_ADMIN_CODESTATE_a=.*/E2E_ADMIN_CODESTATE_a=maybe/')"; rc=$?
verdict "fixtures.mjs: a code state that is not live, expired or none" 1 "E2E_ADMIN_CODESTATE_a: must be live, expired or none" "$out" "$rc"
out="$(fx_run '/^E2E_ADMIN_CODESTATE_b=/d')"; rc=$?
verdict "fixtures.mjs: a missing code state names the variable" 1 "E2E_ADMIN_CODESTATE_b: is not set" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_CODE_a=.*/E2E_ADMIN_CODE_a=short/')"; rc=$?
verdict "fixtures.mjs: a code that is not 32 lower-case hexadecimal characters" 1 "E2E_ADMIN_CODE_a: must be 32 lower-case hexadecimal characters" "$out" "$rc"
case "$out" in *short*) leaked=yes;; *) leaked=no;; esac
verdict "fixtures.mjs: ... and a refusal never shows the value" 0 "no" "$leaked" 0
out="$(fx_run "s/^E2E_ADMIN_CODE_a=.*/E2E_ADMIN_CODE_a=A1A1A1A1A1A1A1A1A1A1A1A1A1A1A1A1/")"; rc=$?
verdict "fixtures.mjs: a code in upper case is not the platform's canonical form" 1 "E2E_ADMIN_CODE_a: must be 32 lower-case hexadecimal characters" "$out" "$rc"
out="$(fx_run "s/^E2E_ADMIN_CODE_nomfa=.*/E2E_ADMIN_CODE_nomfa=$CODE_A/")"; rc=$?
verdict "fixtures.mjs: a code for an administrator who has none" 1 "E2E_ADMIN_CODE_nomfa: is set for an administrator who has no code" "$out" "$rc"
out="$(fx_run "s/^E2E_ADMIN_CODE_b=.*/E2E_ADMIN_CODE_b=$CODE_A/")"; rc=$?
verdict "fixtures.mjs: two administrators with one code (a code is for one administrator)" 1 "E2E_ADMIN_CODE_b: equals another administrator's code" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_CODESTATE_disabled=.*/E2E_ADMIN_CODESTATE_disabled=live/; s/^E2E_ADMIN_CODE_disabled=.*/E2E_ADMIN_CODE_disabled=0123456789abcdef0123456789abcdef/')"; rc=$?
verdict "fixtures.mjs: a disabled administrator with a code (the table refuses it)" 1 "E2E_ADMIN_CODESTATE_disabled: a disabled administrator cannot have a code" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_CODESTATE_b=.*/E2E_ADMIN_CODESTATE_b=expired/')"; rc=$?
verdict "fixtures.mjs: an administrator who may enrol with a code that is not live" 1 "E2E_ADMIN_CODESTATE_b: an administrator who may enrol needs a live code" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_CODESTATE_\(c1\|c2\)=.*/E2E_ADMIN_CODESTATE_\1=none/; s/^E2E_ADMIN_CODE_\(c1\|c2\)=.*/E2E_ADMIN_CODE_\1=/; s/^E2E_ADMIN_MFA_\(c1\|c2\)=.*/E2E_ADMIN_MFA_\1=never/')"; rc=$?
verdict "fixtures.mjs: fewer than four administrators with a live code (two for the helpers, two for the proofs)" 1 "at least four active administrators with a live enrolment code" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_CODESTATE_late=.*/E2E_ADMIN_CODESTATE_late=none/; s/^E2E_ADMIN_CODE_late=.*/E2E_ADMIN_CODE_late=/')"; rc=$?
verdict "fixtures.mjs: no administrator whose code has expired" 1 "the fixtures need an active administrator whose enrolment code has expired" "$out" "$rc"
out="$(fx_run 's/^E2E_ADMIN_CODESTATE_att=.*/E2E_ADMIN_CODESTATE_att=live/; s/^E2E_ADMIN_CODE_att=.*/E2E_ADMIN_CODE_att=0123456789abcdef0123456789abcdef/; s/^E2E_ADMIN_MFA_att=.*/E2E_ADMIN_MFA_att=enrol/')"; rc=$?
verdict "fixtures.mjs: fewer than two active administrators with a password and no code" 1 "at least two active administrators with a password and no enrolment code" "$out" "$rc"
out="$(fx_run "s/^E2E_ADMIN_PW_nomfa=.*/E2E_ADMIN_PW_nomfa=$CODE_A/")"; rc=$?
verdict "fixtures.mjs: a code that is also a login's password" 1 "E2E_ADMIN_CODE_a: equals a login's password" "$out" "$rc"
# the break-glass canary (Phase 7, chunk C13, specs part 4)
verdict "fixtures.mjs: the canary is written under the member breakglassCanary, exactly as it was given" 0 "canary-kept" "$([ "$(fx_run | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>process.stdout.write(JSON.parse(s).breakglassCanary))')" = "$BGC" ] && echo canary-kept || echo wrong)" 0
out="$(fx_run '/^E2E_BREAKGLASS_CANARY=/d')"; rc=$?
verdict "fixtures.mjs: no canary" 1 "E2E_BREAKGLASS_CANARY: is not set" "$out" "$rc"
out="$(fx_run 's/^E2E_BREAKGLASS_CANARY=.*/E2E_BREAKGLASS_CANARY=a-password-of-sorts/')"; rc=$?
verdict "fixtures.mjs: a canary that is not of the minted shape ('bgcanary-' and 32 hexadecimal digits)" 1 "E2E_BREAKGLASS_CANARY: must be 'bgcanary-' and 32 lower-case hexadecimal digits" "$out" "$rc"
case "$out" in *"a-password-of-sorts"*) leaked=yes;; *) leaked=no;; esac
verdict "fixtures.mjs: ... and a refusal of the canary never shows its value" 0 "no" "$leaked" 0
out="$(fx_run 's/^E2E_BREAKGLASS_CANARY=.*/E2E_BREAKGLASS_CANARY=BGCANARY-0123456789ABCDEF0123456789ABCDEF/')"; rc=$?
verdict "fixtures.mjs: a canary in upper case is not the shape either" 1 "E2E_BREAKGLASS_CANARY: must be 'bgcanary-'" "$out" "$rc"
out="$(fx_run "s/^E2E_PW_a=.*/E2E_PW_a=$BGC/")"; rc=$?
verdict "fixtures.mjs: a canary that is also a login's password (the two leaks could not be told apart)" 1 "E2E_BREAKGLASS_CANARY: equals a login's password" "$out" "$rc"
out="$(fx_run "s/^E2E_ADMIN_PW_b=.*/E2E_ADMIN_PW_b=$BGC/")"; rc=$?
verdict "fixtures.mjs: ... an administrator's password as well" 1 "E2E_BREAKGLASS_CANARY: equals a login's password" "$out" "$rc"

# ── the stand-ins of the secrets of a run, and of the services ──
SECRETVARS="GT_JWT_SECRET GT_DB_PASS E2E_UNSUB E2E_SERVICE M2_TOKEN M3_TOKEN M3_ADMIN_KEY M2_ADMIN_KEY M2_WORKER_TOKEN M3_WORKER_TOKEN M3_WORKER2_TOKEN M3_WORKER3_TOKEN SINK_PASS JOBS_M1K JOBS_M1OP JOBS_VENDOR PG_PASS PL_PASS E2E_BG_CANARY"
USERPWVARS="E2E_PW_a E2E_PW_b E2E_PW_c E2E_PW_s E2E_PW_n E2E_LINK_a E2E_LINK_b E2E_LINK_c E2E_LINK_s E2E_LINK_n"
ADMINPWVARS="E2E_ADMIN_PW_a E2E_ADMIN_PW_b E2E_ADMIN_PW_nomfa E2E_ADMIN_PW_disabled E2E_ADMIN_PW_c1 E2E_ADMIN_PW_c2 E2E_ADMIN_PW_late E2E_ADMIN_PW_att"
CODEVARS="E2E_ADMIN_CODE_a E2E_ADMIN_CODE_b E2E_ADMIN_CODE_c1 E2E_ADMIN_CODE_c2 E2E_ADMIN_CODE_late"
ADMINVARS="$ADMINPWVARS $CODEVARS"
USERVARS="$USERPWVARS $ADMINVARS"
setsecrets() { local v; for v in $SECRETVARS; do printf -v "$v" '%s' "$(rnd 20)"; done; for v in $USERVARS; do printf -v "$v" '%s' "$(rnd 16)"; done; }

# ── e2e_scan_log: one case per secret ──
cat > "$T/scan-env.sh" <<'EOF'
die() { echo "DIE: $*"; echo "NO_DUMP=${E2E_NO_DUMP:-0}"; exit 1; }
STAGE=selftest
EOF
scan_run() { # <text of the log> [variable to blank out, or "all"] [secret variable whose value is appended to the text]
  W="$T/sl"; rm -rf "$W"; mkdir -p "$W"; : > "$W/used.txt"
  ( set -u; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets
    text="$1"; [ -z "${3:-}" ] || { text="$text ${!3}"; printf '%s' "${!3}" > "$W/used.txt"; }
    printf '%s\n' "$text" > "$W/log.txt"
    case "${2:-}" in ''|none) ;; all) for v in $SECRETVARS $USERVARS; do printf -v "$v" '%s' ""; done;; *) for v in $2; do printf -v "$v" '%s' ""; done;; esac
    e2e_scan_log "$W/log.txt" "the log of x" ) 2>&1
}
out="$(scan_run 'engine started; request served in 3 ms')"; rc=$?
verdict "e2e_scan_log: a clean log" 0 "" "$out" "$rc"
for v in $SECRETVARS $USERVARS; do
  out="$(scan_run 'engine started' none "$v")"; rc=$?
  want="a secret of this run appears in the log of x (the text is not shown: it is public)"
  verdict "e2e_scan_log: $v in a log is red, names the log and never shows the value" 1 "$want" "$out" "$rc" "$(cat "$T/sl/used.txt")"
done
out="$(scan_run "request Authorization: Bearer $FAKE_JWT")"; rc=$?
verdict "e2e_scan_log: a JWT-shaped string is red" 1 "something shaped like a JWT" "$out" "$rc" "$FAKE_JWT"
out="$(scan_run 'a header eyJhbGci on its own, and a.b.c, and eyJ.x.y')"; rc=$?
verdict "e2e_scan_log: strings that only start like a token are not a token (the pattern is not absurdly broad)" 0 "" "$out" "$rc"
out="$(scan_run 'fine' all)"; rc=$?
verdict "e2e_scan_log: with no secret known the scan refuses to run (it would look for nothing)" 1 "of this run are known to the scan of the log of x: it would look for almost nothing" "$out" "$rc"
out="$(scan_run 'fine' "$SECRETVARS $ADMINVARS E2E_PW_n E2E_LINK_n")"; rc=$?
verdict "e2e_scan_log: with only the four users' passwords and their four invite links known it still refuses (eight is under the floor of ten)" 1 "are known to the scan" "$out" "$rc"
out="$(scan_run 'fine' "$SECRETVARS")"; rc=$?
verdict "e2e_scan_log: the administrators' passwords and enrolment codes count among the secrets it looks for (the user-side secrets are over the floor, so the scan runs: the control of the case above)" 0 "" "$out" "$rc" "are known to the scan"
out="$(scan_run 'fine' "$SECRETVARS $USERPWVARS $CODEVARS")"; rc=$?
verdict "e2e_scan_log: with only the administrators' eight passwords known (no user, no code) it refuses too: eight is under the floor of ten" 1 "are known to the scan" "$out" "$rc"

# the values themselves never appear in the output of a red scan (checked for a real value, not a marker)
leak_val() { ( set -u; W="$T/sl2"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets; printf '%s' "$GT_JWT_SECRET" > "$W/secret.txt"; printf 'x %s y\n' "$GT_JWT_SECRET" > "$W/log.txt"; e2e_scan_log "$W/log.txt" "the log of x" ) 2>&1; }
body="$(leak_val)"; sv="$(cat "$T/sl2/secret.txt")"
verdict "e2e_scan_log: the red message is the one for a secret (the control of the next case: the scan did find it)" 1 "a secret of this run appears in the log of x" "$body" 1
case "$body" in *"$sv"*) leaked=yes;; *) leaked=no;; esac
verdict "e2e_scan_log: the red message never contains the secret that was found" 0 "no" "$leaked" 0

# ── e2e_scan_artifacts and e2e_require_shots ──
art_run() { # mode: clean | secret-html | secret-zip | empty | nodir | fewsecrets | nounzip | clean-nounzip-nozip
  W="$T/art-$1"; rm -rf "$W"; mkdir -p "$W/e2e-artifacts/shots" "$W/e2e-artifacts/report" "$W/e2e-artifacts/test-results/t1"
  ( set -u; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets
    unzip() { cat "$2"; }
    printf '<html>report</html>' > "$W/e2e-artifacts/report/index.html"; printf '{"stats":{}}' > "$W/e2e-artifacts/results.json"
    head -c 800 /dev/zero | tr '\0' 'x' > "$W/e2e-artifacts/shots/smoke-root.png"
    printf 'PK\000trace-of-a-failed-test' > "$W/e2e-artifacts/test-results/t1/trace.zip"   # a NUL byte makes it a binary file, which the text scan (grep -I) skips: only the unzip pass can read it, as with a real trace
    case "$1" in
      secret-html) printf '<html>%s</html>' "$M2_TOKEN" > "$W/e2e-artifacts/report/index.html";;
      secret-zip)  printf 'PK\000trace %s end' "$E2E_SERVICE" > "$W/e2e-artifacts/test-results/t1/trace.zip";;
      canary-html) printf '<html>%s</html>' "$E2E_BG_CANARY" > "$W/e2e-artifacts/report/index.html";;
      canary-zip)  printf 'PK\000trace %s end' "$E2E_BG_CANARY" > "$W/e2e-artifacts/test-results/t1/trace.zip";;
      empty)       rm -rf "$W/e2e-artifacts"; mkdir -p "$W/e2e-artifacts";;
      nodir)       rm -rf "$W/e2e-artifacts";;
      fewsecrets)  for v in $SECRETVARS; do case "$v" in GT_JWT_SECRET|E2E_UNSUB|M2_TOKEN) ;; *) printf -v "$v" '%s' "";; esac; done;;
      nounzip)     command() { if [ "$1" = -v ] && [ "$2" = unzip ]; then return 1; fi; builtin command "$@"; };;
    esac
    e2e_scan_artifacts; echo "RC: $?"; echo "FILES-LEFT: $(find "$W/e2e-artifacts" -type f 2>/dev/null | wc -l | tr -d ' ')" ) 2>&1
}
out="$(art_run clean)"; rc=$?
verdict "e2e_scan_artifacts: clean artifacts" 0 "no secret of this run's infrastructure is in any of them" "$out" "$rc"
verdict "e2e_scan_artifacts: ... the files, the zips and the pictures are counted" 0 "artifacts: 4 file(s), 1 zip(s) unpacked and read, 1 screenshot(s)" "$out" "$rc"
out="$(art_run secret-html)"; rc=$?
verdict "e2e_scan_artifacts: a secret in the HTML report" 1 "appears in the artifact report/index.html (not shown; the artifacts directory was emptied" "$out" "$rc"
out="$(art_run secret-zip)"; rc=$?
verdict "e2e_scan_artifacts: a secret inside a trace (a zip)" 1 "appears inside the zip test-results/t1/trace.zip (not shown; the artifacts directory was emptied" "$out" "$rc"
verdict "e2e_scan_artifacts: ... and nothing is left to upload (the directory is emptied)" 0 "FILES-LEFT: 0" "$( cd "$T/art-secret-zip" && echo "FILES-LEFT: $(find e2e-artifacts -type f | wc -l | tr -d ' ')" )" 0
verdict "e2e_scan_artifacts: ... for the text file too" 0 "FILES-LEFT: 0" "$( cd "$T/art-secret-html" && echo "FILES-LEFT: $(find e2e-artifacts -type f | wc -l | tr -d ' ')" )" 0
out="$(art_run canary-html)"; rc=$?
verdict "e2e_scan_artifacts: the break-glass canary in the HTML report is red like any infrastructure secret (CONTROL: the clean run above has the same canary set and is green)" 1 "appears in the artifact report/index.html (not shown; the artifacts directory was emptied" "$out" "$rc"
verdict "e2e_scan_artifacts: ... and nothing is left to upload" 0 "FILES-LEFT: 0" "$( cd "$T/art-canary-html" && echo "FILES-LEFT: $(find e2e-artifacts -type f | wc -l | tr -d ' ')" )" 0
out="$(art_run canary-zip)"; rc=$?
verdict "e2e_scan_artifacts: the break-glass canary inside a trace (a zip: what a failed test's API call would leave)" 1 "appears inside the zip test-results/t1/trace.zip (not shown; the artifacts directory was emptied" "$out" "$rc"
verdict "e2e_scan_artifacts: ... and nothing is left to upload (the zip case too)" 0 "FILES-LEFT: 0" "$( cd "$T/art-canary-zip" && echo "FILES-LEFT: $(find e2e-artifacts -type f | wc -l | tr -d ' ')" )" 0
out="$(art_run empty)"; rc=$?
verdict "e2e_scan_artifacts: an empty directory (the run wrote nothing)" 1 "the artifacts directory is empty after the run" "$out" "$rc"
out="$(art_run nodir)"; rc=$?
verdict "e2e_scan_artifacts: no directory" 1 "the artifacts directory $T/art-nodir/e2e-artifacts does not exist" "$out" "$rc"
out="$(art_run fewsecrets)"; rc=$?
verdict "e2e_scan_artifacts: too few secrets known to the scan" 1 "infrastructure secret(s) are known to the artifact scan: it would look for almost nothing" "$out" "$rc"
out="$(art_run nounzip)"; rc=$?
verdict "e2e_scan_artifacts: a zip and no unzip: an unscanned trace is not uploaded" 1 "unzip is not installed" "$out" "$rc"
shots_run() { # <number of pngs> [floor]
  W="$T/sh"; rm -rf "$W"; mkdir -p "$W/e2e-artifacts/shots"; local i=0; while [ "$i" -lt "$1" ]; do head -c 600 /dev/zero > "$W/e2e-artifacts/shots/s$i.png"; i=$((i+1)); done
  ( set -u; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"; [ -z "${2:-}" ] || E2E_MIN_SHOTS="$2"; e2e_require_shots ) 2>&1
}
out="$(shots_run 1 1)"; rc=$?
verdict "e2e_require_shots: one picture, a floor of one" 0 "1 screenshot(s) in the gallery (floor 1)" "$out" "$rc"
out="$(shots_run 0)"; rc=$?
verdict "e2e_require_shots: no picture" 1 "0 screenshot(s)" "$out" "$rc"
verdict "e2e_require_shots: ... and the sentence says where to look" 1 "the specs took no picture (web/e2e/support/shots.ts), or E2E_SHOTS_DIR is not where the stage reads" "$out" "$rc"
out="$(shots_run 2 5)"; rc=$?
verdict "e2e_require_shots: fewer pictures than a raised floor" 1 "2 screenshot(s)" "$out" "$rc"
out="$(shots_run 5 5)"; rc=$?
verdict "e2e_require_shots: as many as the raised floor is green (the control of the case above)" 0 "5 screenshot(s) in the gallery (floor 5)" "$out" "$rc"

# ── e2e_secret_leak ──
leak_run() { # <service whose log holds the text> <text> [empty: service whose log is empty]
  W="$T/lk"; rm -rf "$W"; mkdir -p "$W"
  ( set -u; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets
    LK_SVC="$1"; LK_TEXT="$2"
    DC() { if [ "$1" = logs ]; then local svc="${@: -1}"; echo "ordinary log line of $svc"; if [ "$svc" = "$LK_SVC" ]; then echo "$LK_TEXT"; fi; else return 1; fi; }
    e2e_secret_leak ) 2>&1
}
out="$(leak_run none 'nothing')"; rc=$?
verdict "e2e_secret_leak: clean logs of sixteen services (GoTrue's mail sink is one of them)" 0 "appears in the logs of 16 services or in the browser run's own output" "$out" "$rc"
out="$(leak_run e2e-platform "dsn password $(rnd 20)")"; rc=$?
verdict "e2e_secret_leak: a harmless line is not a leak" 0 "none of this run's secrets" "$out" "$rc"
out="$(leak_run e2e-platform "token $FAKE_JWT")"; rc=$?
verdict "e2e_secret_leak: a JWT-shaped string in the platform's log" 1 "something shaped like a JWT (an access token, a key) appears in the log of e2e-platform" "$out" "$rc" "$FAKE_JWT"
out="$( W="$T/lk2"; rm -rf "$W"; mkdir -p "$W"; ( set -u; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets; DC() { if [ "$1" = logs ]; then [ "${@: -1}" = gotrue ] || echo "line"; else return 1; fi; }; e2e_secret_leak ) 2>&1 )"; rc=$?
verdict "e2e_secret_leak: an empty log of GoTrue is a scan of nothing" 1 "the log of gotrue, which the leak check must read, is empty" "$out" "$rc"
out="$( W="$T/lk3"; rm -rf "$W"; mkdir -p "$W"; ( set -u; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets; E2E_UNSUB=""; DC() { echo line; }; e2e_secret_leak ) 2>&1 )"; rc=$?
verdict "e2e_secret_leak: no secret of the run known to the shell" 1 "the secrets of this run are empty: the leak scan would look for nothing" "$out" "$rc"

# ── the break-glass canary (Phase 7, chunk C13, specs part 4): minted, scanned for in the logs, in the run's own output and in the artifacts ──
CANARY_SVCS="$( . "$HERE/stage.sh"; echo "${E2E_CANARY_LOGS[*]}" )"
cm_run() { # mode: good | empty | short -> the output of e2e_mint_canary; the canary it made is in $T/cm-<mode>/canary.txt
  W="$T/cm-$1"; rm -rf "$W"; mkdir -p "$W"
  ( set -u; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"
    mask() { printf '%s\n' "$1" >> "$WORK/masked.log"; }
    case "$1" in empty) openssl() { :; };; short) openssl() { rnd 5; };; esac
    e2e_mint_canary; rc=$?; printf '%s' "$E2E_BG_CANARY" > "$WORK/canary.txt"; echo "RC: $rc" ) 2>&1
}
out="$(cm_run good)"; rc=$?
verdict "e2e_mint_canary: a good mint" 0 "minted for the break-glass specs: 1 canary SMTP password" "$out" "$rc"
canary_a="$(cat "$T/cm-good/canary.txt")"
verdict "e2e_mint_canary: ... it is 'bgcanary-' and 32 random hexadecimal digits, 41 characters" 0 "shape" "$(printf '%s\n' "$canary_a" | grep -qE '^bgcanary-[0-9a-f]{32}$' && [ "${#canary_a}" = 41 ] && echo shape || echo "${#canary_a} characters")" 0
verdict "e2e_mint_canary: ... it was masked (once, whole), and the mask came from the very value the shell kept" 0 "masked" "$([ "$(grep -cxF "$canary_a" "$T/cm-good/masked.log")" = 1 ] && [ "$(wc -l < "$T/cm-good/masked.log" | tr -d ' ')" = 1 ] && echo masked || echo wrong)" 0
case "$out" in *"$canary_a"*) leaked=yes;; *) leaked=no;; esac
verdict "e2e_mint_canary: ... and it is never printed" 0 "no" "$leaked" 0
out2="$(cm_run good)"; canary_b="$(cat "$T/cm-good/canary.txt")"
verdict "e2e_mint_canary: ... CONTROL: every run mints its own (two mints are two different values)" 0 "different" "$([ -n "$canary_a" ] && [ -n "$canary_b" ] && [ "$canary_a" != "$canary_b" ] && echo different || echo same)" 0
out="$(cm_run empty)"; rc=$?
verdict "e2e_mint_canary: a tool that printed nothing is refused" 1 "could not mint the break-glass canary (openssl rand did not print 32 hexadecimal digits" "$out" "$rc"
out="$(cm_run short)"; rc=$?
verdict "e2e_mint_canary: a canary of the wrong length is refused" 1 "could not mint the break-glass canary" "$out" "$rc"
verdict "e2e_mint_canary: ... a refused canary is not masked as if it were a secret of the run (nothing was kept)" 0 "unmasked" "$([ ! -s "$T/cm-short/masked.log" ] && echo unmasked || echo masked)" 0
verdict "e2e_mint_canary: it writes no env file, no compose file and no container's environment (the function never names the env file or a docker command)" 0 "nowhere" "$(sed -n '/^e2e_mint_canary() {/,/^}/p' "$HERE/stage.sh" | grep -v '^[[:space:]]*#' | grep -qE 'harness\.env|H_E2E|DC |docker|--env' && echo written || echo nowhere)" 0
verdict "e2e_mint_canary: ... and no compose file of the harness names it (the browser reads it from the fixtures file)" 0 "none" "$(grep -liE 'canary|breakglass_canary|BG_CANARY' "$HARNESS"/docker-compose*.yml | head -1 | grep . || echo none)" 0
verdict "e2e_infra_secrets: the canary is among the secrets every log and artifact is read for" 0 "1" "$( ( set -u; WORK="$T"; . "$T/scan-env.sh"; . "$HERE/stage.sh"; E2E_BG_CANARY=probe-canary-value; e2e_infra_secrets | grep -cxF probe-canary-value ) 2>&1 )" 0
verdict "e2e_infra_secrets: ... and an unminted canary adds no empty line (an empty pattern would match every line)" 0 "0" "$( ( set -u; WORK="$T"; . "$T/scan-env.sh"; . "$HERE/stage.sh"; E2E_BG_CANARY=""; e2e_infra_secrets | grep -cx '' ) 2>&1 )" 0

cs_run() { # <function and its arguments>; the caller's SC_CANARY_SVC (a list of services whose log holds the canary), SC_CANARY_LINES (how many lines), SC_LOGS_FAIL (a service whose log cannot be read), SC_CANARY_EMPTY=1
  W="$T/cs"; rm -rf "$W"; mkdir -p "$W"
  ( set -u; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets
    printf '%s' "$E2E_BG_CANARY" > "$W/canary.txt"
    [ "${SC_CANARY_EMPTY:-0}" != 1 ] || E2E_BG_CANARY=""
    DC() {
      [ "$1" = logs ] || return 1
      local svc="${@: -1}" i=0
      [ "${SC_LOGS_FAIL:-}" != "$svc" ] || return 1
      echo "ordinary line of $svc"
      case " ${SC_CANARY_SVC:-} " in *" $svc "*) while [ "$i" -lt "${SC_CANARY_LINES:-1}" ]; do echo "leaked $(cat "$WORK/canary.txt") here"; i=$((i+1)); done;; esac
      return 0
    }
    "$@"; echo "RC: $?" ) 2>&1
}
out="$(cs_run e2e_canary_scan)"; rc=$?
verdict "e2e_canary_scan: no log holds the canary" 0 "the break-glass canary is in none of the logs of 7 containers (e2e-platform e2e-edge m3 m3-worker m3-worker-2 m3-worker-3 gotrue)" "$out" "$rc"
verdict "e2e_canary_scan: the seven containers are the platform, the TLS edge, module 3, its three workers and GoTrue, all of them services of the scope" 0 "seven" "$( . "$HERE/stage.sh"; [ "${E2E_CANARY_LOGS[*]}" = "e2e-platform e2e-edge m3 m3-worker m3-worker-2 m3-worker-3 gotrue" ] || { echo "the list is ${E2E_CANARY_LOGS[*]}"; exit 0; }; for s in "${E2E_CANARY_LOGS[@]}"; do printf ' %s ' "${E2E_SERVICES[@]}" | grep -q " $s " || { echo "$s is no service of the scope"; exit 0; }; done; echo seven )" 0
for svc in $CANARY_SVCS; do
  out="$(SC_CANARY_SVC="$svc" cs_run e2e_canary_scan)"; rc=$?
  verdict "e2e_canary_scan: the canary in the log of $svc is red, names the container and the number of lines" 1 "appears in the log of: $svc (1 line(s)) (the text is not shown: it is public)" "$out" "$rc" "$(cat "$T/cs/canary.txt")"
done
out="$(SC_CANARY_SVC=e2e-platform SC_CANARY_LINES=3 cs_run e2e_canary_scan)"; rc=$?
verdict "e2e_canary_scan: ... the number is the number of LINES that hold it" 1 "e2e-platform (3 line(s))" "$out" "$rc"
out="$(SC_CANARY_SVC="m3 gotrue" cs_run e2e_canary_scan)"; rc=$?
verdict "e2e_canary_scan: two containers that hold it are both named" 1 "appears in the log of: m3 (1 line(s)) gotrue (1 line(s))" "$out" "$rc"
verdict "e2e_canary_scan: ... a hit tells run.sh not to dump the services' logs (a workflow log is public)" 1 "NO_DUMP=1" "$out" "$rc"
out="$(SC_LOGS_FAIL=e2e-edge cs_run e2e_canary_scan)"; rc=$?
verdict "e2e_canary_scan: a log that cannot be read is red, not a scan of nothing" 1 "could not read the log of e2e-edge for the break-glass canary scan" "$out" "$rc"
out="$(SC_CANARY_EMPTY=1 cs_run e2e_canary_scan)"; rc=$?
verdict "e2e_canary_scan: no canary minted (e2e_mint_canary did not run) is red: it would look for nothing" 1 "the break-glass canary is empty: e2e_mint_canary did not run" "$out" "$rc"
out="$(SC_CANARY_SVC=smtp-ctl cs_run e2e_canary_scan)"; rc=$?
verdict "e2e_canary_scan: a container outside the seven (the sink) is not this scan's business" 0 "none of the logs of 7 containers" "$out" "$rc"
out="$(SC_CANARY_SVC=smtp-ctl cs_run e2e_secret_leak)"; rc=$?
verdict "e2e_secret_leak: ... but the general leak scan reads that log too, and the canary is one of the secrets of the run, so it is red there" 1 "a secret of this run appears in the log of smtp-ctl (the text is not shown: it is public)" "$out" "$rc" "$(cat "$T/cs/canary.txt")"
out="$(SC_CANARY_SVC=e2e-platform SC_CANARY_LINES=2 cs_run e2e_secret_leak)"; rc=$?
verdict "e2e_secret_leak: the canary in the platform's log is judged by the canary scan FIRST: the answer names the container and the 2 lines" 1 "appears in the log of: e2e-platform (2 line(s))" "$out" "$rc" "a secret of this run appears in the log of"
verdict "e2e_secret_leak: ... and never shows it" 0 "no" "$( case "$out" in *"$(cat "$T/cs/canary.txt")"*) echo yes;; *) echo no;; esac )" 0
out="$(cs_run e2e_secret_leak)"; rc=$?
verdict "e2e_secret_leak: CONTROL: with the canary in no log the same function is green and says the canary scan ran" 0 "the break-glass canary is in none of the logs of 7 containers" "$out" "$rc"

cf_run() { # <number of lines that hold the canary> [empty | missing]: the scan of one file, as e2e_run_tests makes it of the run's own output
  W="$T/cf"; rm -rf "$W"; mkdir -p "$W"
  ( set -u; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets
    printf '%s' "$E2E_BG_CANARY" > "$W/canary.txt"
    echo "ordinary line" > "$W/f.log"; i=0; while [ "$i" -lt "$1" ]; do echo "leaked $E2E_BG_CANARY here" >> "$W/f.log"; i=$((i+1)); done
    [ "${2:-}" != empty ] || E2E_BG_CANARY=""
    [ "${2:-}" != missing ] || rm -f "$W/f.log"
    e2e_canary_scan_file "$W/f.log" "the browser run's own output"; echo "RC: $?" ) 2>&1
}
out="$(cf_run 0)"; rc=$?
verdict "e2e_canary_scan_file: a file with no canary is green" 0 "RC: 0" "$out" "$rc" "appears in"
out="$(cf_run 2)"; rc=$?
verdict "e2e_canary_scan_file: a file that holds it is red, names the label and the number of lines" 1 "the break-glass canary (the SMTP password of the account the specs revealed) appears in the browser run's own output: 2 line(s) (the text is not shown: it is public)" "$out" "$rc" "$(cat "$T/cf/canary.txt")"
verdict "e2e_canary_scan_file: ... and tells run.sh not to dump the logs" 1 "NO_DUMP=1" "$out" "$rc"
out="$(cf_run 1 missing)"; rc=$?
verdict "e2e_canary_scan_file: a file that does not exist is red, not green" 1 "the break-glass canary scan could not read the browser run's own output" "$out" "$rc"
out="$(cf_run 1 empty)"; rc=$?
verdict "e2e_canary_scan_file: no canary minted is red" 1 "the break-glass canary is empty: e2e_mint_canary did not run" "$out" "$rc"


# ── the stand-ins of the services (module 2's operator surface, GoTrue's admin route, psql, the compose CLI) ──
INVITE_ID_A="11111111-1111-4111-8111-111111111111"
LINK_OK_A="https://auth.harness.test/auth/v1/verify?token=a1b2c3&type=invite&redirect_to=https://app.harness.test"   # GoTrue writes redirect_to as it holds it (internal/mailer encodeRedirectURL): unencoded here
cat > "$T/user-env.sh" <<'EOF'
die() { echo "DIE: $*"; exit 1; }
banner() { echo "BANNER [$1] $2"; }
mask() { printf '%s\n' "$1" >> "$WORK/masked.log"; }
sleep() { :; }
STAGE=selftest; PROJECT_NET=n
jobs_ip() { echo "${SC_SINK_IP-10.0.0.9}"; }
jobs_cid() { echo "cid-$1"; }
m2w_stage_5c() { echo "5c-called"; }
m3w_stage_5b() { echo "5b-called probe=${M3W_PROBE_SVC:-}"; }
psql_su() {
  printf -- '--CALL--\n%s\n' "$1" >> "$WORK/sql.log"
  case "$1" in
    *"select converged_version"*) echo "${SC_M3:-t}";;
    *"WITH i AS"*) echo "${SC_LEDGER:-1}";;
    *"WITH u AS"*) echo "${SC_DIAL:-1}";;
    *"INSERT INTO platform.admin_enrolment_codes"*) [ "${SC_ADMIN_SQL_FAIL:-}" = code ] && return 1;;
    *"FROM platform.admin_enrolment_codes"*) echo "${SC_CODE_ROWS:-1}";;
    *"INSERT INTO platform.admins"*) [ "${SC_ADMIN_SQL_FAIL:-}" = insert ] && return 1;;
    *"UPDATE platform.admins SET disabled_at"*) [ "${SC_ADMIN_SQL_FAIL:-}" = disable ] && return 1;;
    *"FROM platform.admins a JOIN public.users u"*) echo "${SC_ADMIN_ROWS:-1}";;
    *"INSERT INTO verify.nodes"*) [ "${SC_NODES_FAIL:-0}" = 1 ] && return 1;;
    *"FROM platform.m1_nodes()"*) [ "${SC_NODES_READ_FAIL:-0}" = 1 ] && return 1; echo "${SC_NODES:-2}";;
  esac
  return 0
}
POOL_DEFAULT='{"id":"55555555-5555-4555-8555-555555555555"}'; ACCT_DEFAULT='{"id":"acct-1"}'
admin_uuid_of() { case "$1" in *e2e-admin-a@*) echo aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa;; *e2e-admin-b@*) echo bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb;; *e2e-admin-nomfa@*) echo cccccccc-cccc-4ccc-8ccc-cccccccccccc;; *e2e-admin-disabled@*) echo dddddddd-dddd-4ddd-8ddd-dddddddddddd;; *e2e-admin-c1@*) echo eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee;; *e2e-admin-c2@*) echo ffffffff-ffff-4fff-8fff-ffffffffffff;; *e2e-admin-late@*) echo 99999999-9999-4999-8999-999999999999;; *e2e-admin-att@*) echo 88888888-8888-4888-8888-888888888888;; esac; }
uuid_of() { case "$1" in *e2e-a@*) echo 11111111-1111-4111-8111-111111111111;; *e2e-b@*) echo 22222222-2222-4222-8222-222222222222;; *e2e-c@*) echo 33333333-3333-4333-8333-333333333333;; *e2e-s@*) echo 44444444-4444-4444-8444-444444444444;; *e2e-n@*) echo 77777777-7777-4777-8777-777777777777;; esac; }
DC() {
  printf '%s\n' "$*" >> "$WORK/dc.log"
  case "$*" in
    "exec -T gotrue wget"*)
      case "$*" in
        *"/admin/users"*)
          [ "${SC_ADMIN_FAIL:-0}" = 1 ] && return 1
          case "${SC_ADMIN:-good}" in
            good) printf '{"id":"%s","aud":"authenticated","email":"x"}' "$(admin_uuid_of "$*")";;
            noid) printf '{"aud":"authenticated"}';;
          esac
          return 0;;
        *"/invite?"*)
          [ "${SC_MAIL_INVITE_FAIL:-0}" = 1 ] && return 1
          case "${SC_MAIL_INVITE:-good}" in
            good) printf '{"id":"66666666-6666-4666-8666-666666666666","email":"e2e-mailcheck@example.test"}';;
            noid) printf '{"email":"e2e-mailcheck@example.test"}';;
          esac
          return 0;;
        *"/api/v1/messages"*)
          [ "${SC_MAIL_API_FAIL:-0}" = 1 ] && return 1
          if [ "${SC_MAIL_NONE:-0}" = 1 ]; then printf '{"total":0,"messages":[]}'; else printf '{"total":2,"messages":[{"ID":"OTHER1","To":[{"Name":"","Address":"someone@example.test"}]},{"ID":"MSG1","To":[{"Name":"","Address":"e2e-mailcheck@example.test"}]}]}'; fi
          return 0;;
        *"/api/v1/message/"*)
          case "${SC_MAIL_LINK:-good}" in
            good)        printf '{"ID":"MSG1","HTML":"<h2>You have been invited</h2><p><a href=\\"https://auth.harness.test/auth/v1/verify?token=a1b2c3&amp;type=invite&amp;redirect_to=https://app.harness.test\\">Accept invitation</a></p>"}';;
            defaultpath) printf '{"ID":"MSG1","HTML":"<p><a href=\\"https://auth.harness.test/verify?token=a1b2c3&amp;type=invite&amp;redirect_to=https://app.harness.test\\">Accept invitation</a></p>"}';;
            noanchor)    printf '{"ID":"MSG1","HTML":"<p>No link in this one</p>"}';;
            recovery)    printf '{"ID":"MSG1","HTML":"<p><a href=\\"https://auth.harness.test/auth/v1/verify?token=a1b2c3&amp;type=recovery&amp;redirect_to=https://app.harness.test\\">Reset</a></p>"}';;
            badredirect) printf '{"ID":"MSG1","HTML":"<p><a href=\\"https://auth.harness.test/auth/v1/verify?token=a1b2c3&amp;type=invite&amp;redirect_to=http%%3A%%2F%%2Flocalhost\\">Accept</a></p>"}';;
          esac
          return 0;;
      esac
      [ "${SC_WGET_FAIL:-0}" = 1 ] && return 1
      id="$(uuid_of "$*")"; email="$(printf '%s' "$*" | grep -o 'e2e-[a-z]@example.test' | head -1)"
      case "${SC_INVITE:-good}" in
        good)     printf '{"id":"%s","action_link":"https://auth.harness.test/auth/v1/verify?token=a1b2c3&type=invite&redirect_to=https://app.harness.test","email":"%s"}' "$id" "$email";;
        encoded)  printf '{"id":"%s","action_link":"https://auth.harness.test/auth/v1/verify?token=a1b2c3&type=invite&redirect_to=https%%3A%%2F%%2Fapp.harness.test","email":"%s"}' "$id" "$email";;
        defaultpath) printf '{"id":"%s","action_link":"https://auth.harness.test/verify?token=a1b2c3&type=invite&redirect_to=https://app.harness.test","email":"%s"}' "$id" "$email";;   # what run 46085469192 got: the host is ours, the /auth/v1 is gone
        nested)   printf '{"user":{"id":"%s"},"properties":{"action_link":"https://auth.harness.test/auth/v1/verify?token=a1b2c3&type=invite&redirect_to=https%%3A%%2F%%2Fapp.harness.test"}}' "$id";;
        noid)     printf '{"action_link":"https://auth.harness.test/auth/v1/verify?token=a1b2c3&type=invite&redirect_to=https%%3A%%2F%%2Fapp.harness.test"}';;
        plainhttp) printf '{"id":"%s","action_link":"http://gotrue:9999/verify?token=a1b2c3&type=invite&redirect_to=https%%3A%%2F%%2Fapp.harness.test"}' "$id";;
        recovery) printf '{"id":"%s","action_link":"https://auth.harness.test/auth/v1/verify?token=a1b2c3&type=recovery&redirect_to=https%%3A%%2F%%2Fapp.harness.test"}' "$id";;
        badredirect) printf '{"id":"%s","action_link":"https://auth.harness.test/auth/v1/verify?token=a1b2c3&type=invite&redirect_to=http%%3A%%2F%%2Flocalhost"}' "$id";;
      esac
      return 0;;
    "exec -T m2 curl"*)
      if [ "${SC_CURL_FAIL:-0}" = 1 ]; then echo "curl: (7) Failed to connect to localhost port 8080" >&2; return 7; fi
      case "$*" in
        *"/v1/admin/pools"*)    printf '%s\n%s' "${SC_POOL_BODY-$POOL_DEFAULT}" "${SC_POOL_CODE:-201}";;
        *"/v1/admin/accounts"*) if [ "${SC_ACCT_ECHO:-0}" = 1 ]; then printf '%s\n%s' "{\"error\":\"bad smtp_secret $SINK_PASS\"}" 400; else printf '%s\n%s' "${SC_ACCT_BODY-$ACCT_DEFAULT}" "${SC_ACCT_CODE:-201}"; fi;;
        *"/v1/admin/config/"*)  if [ "${SC_DIAL_ECHO:-0}" = 1 ]; then printf '%s\n%s' "{\"error\":\"bad key $M2_ADMIN_KEY\"}" 500; else printf '%s\n%s' '{"value":1}' "${SC_DIAL_CODE:-200}"; fi;;
      esac
      return 0;;
    "logs "*) echo "LOG-MARKER of ${@: -1}"; return 0;;
    "up "*) [ "${SC_UP_FAIL:-}" = "${@: -1}" ] && return 1; return 0;;
  esac
  return 0
}
EOF
us_run() { # <the function and its arguments>; the SC_* variables are the caller's
  W="$T/us"; rm -rf "$W"; mkdir -p "$W"
  ( set -u; WORK="$W"; export WORK; . "$T/user-env.sh"; . "$HERE/stage.sh"; setsecrets; E2E_SERVICE="$(rnd 30)"
    e2e_enforces_modes() { return 1; }
    "$@"; echo "RC: $?" ) 2>&1
}

# ── e2e_m2_call, e2e_m2 ──
out="$(us_run e2e_m2)"; rc=$?
verdict "e2e_m2: six dials set, after module 2's worker stage" 0 "module 2: 6 global dials set" "$out" "$rc"
verdict "e2e_m2: ... the worker stage ran (5c)" 0 "5c-called" "$out" "$rc"
verdict "e2e_m2: ... each dial is a PUT to the operator surface with {\"value\": ...}" 0 "put-ok" "$(n=$(grep -c 'curl .* -X PUT .*-d {"value":.*/v1/admin/config/' "$T/us/dc.log"); [ "$n" = 6 ] && echo put-ok || echo "$n")" 0
verdict "e2e_m2: ... the retry ladder is the shortened one" 0 "ladder" "$(grep -q '/v1/admin/config/retry_backoff_schedule' "$T/us/dc.log" && grep -q '{"value":{"ladder_seconds":\[1,1,1\],"max_seconds":1}}' "$T/us/dc.log" && echo ladder || echo missing)" 0
verdict "e2e_m2: ... and the dials are the six of the scenario program (job_max_failed_attempts, retry_backoff_schedule, send_delay_min_sec, send_delay_max_sec, concurrency_per_user_default, dispatch_tick_interval_ms)" 0 "six" "$(n=0; for k in job_max_failed_attempts retry_backoff_schedule send_delay_min_sec send_delay_max_sec concurrency_per_user_default dispatch_tick_interval_ms; do grep -q "/v1/admin/config/$k" "$T/us/dc.log" && n=$((n+1)); done; [ "$n" = 6 ] && echo six || echo "$n")" 0
out="$(SC_DIAL_CODE=500 us_run e2e_m2)"; rc=$?
verdict "e2e_m2: a dial that module 2 refuses" 1 "module 2 answered 500 to the dial job_max_failed_attempts (want 200)" "$out" "$rc"
verdict "e2e_m2: ... the log of module 2 is printed first" 1 "LOG-MARKER of m2" "$out" "$rc"
out="$(SC_UP_FAIL=m2 us_run e2e_m2)"; rc=$?
verdict "e2e_m2: module 2 that does not become healthy" 1 "module 2 did not become healthy" "$out" "$rc"
res="$(SC_DIAL_ECHO=1 us_run e2e_m2)"; rc=$?
verdict "e2e_m2: a refusal says its status and the SHAPE of its body, not its text" 1 "answered 500 to the dial job_max_failed_attempts (want 200): HTTP 500, " "$res" "$rc"
verdict "e2e_m2: ... the key names of that body (the only thing it says of it besides its size)" 1 "a JSON object with the keys: error" "$res" "$rc"
adm="$(grep -o 'Bearer [0-9a-f]*' "$T/us/dc.log" | head -1 | sed 's/^Bearer //')"
case "$res" in *"$adm"*) leaked=yes;; *) leaked=no;; esac
verdict "e2e_m2: ... the key is nowhere in the output" 0 "no" "$leaked" 0

# ── e2e_dial_row, e2e_m3 ──
out="$(us_run e2e_m3)"; rc=$?
verdict "e2e_m3: module 3 up, stage 5b with GoTrue's container as the prober, five dials" 0 "5b-called probe=gotrue" "$out" "$rc"
verdict "e2e_m3: ... five dials written to send_byo.config" 0 "module 3: 5 dials written to send_byo.config" "$out" "$rc"
verdict "e2e_m3: ... the From-gate in enforce against the fixture DNS" 0 "gate" "$(grep -q "{\"v\":\"enforce\"}' WHERE key = 'from_gate_mode'" "$T/us/sql.log" && grep -q "{\"v\":\"m3dns:53\"}' WHERE key = 'from_dns_resolver'" "$T/us/sql.log" && echo gate || echo missing)" 0
verdict "e2e_m3: ... the minimum delay is lowered BEFORE the maximum (min <= max at every step)" 0 "ordered" "$(a="$(grep -n "key = 'send_delay_min_sec'" "$T/us/sql.log" | cut -d: -f1)"; b="$(grep -n "key = 'send_delay_max_sec'" "$T/us/sql.log" | cut -d: -f1)"; [ -n "$a" ] && [ -n "$b" ] && [ "$a" -lt "$b" ] && echo ordered || echo "min $a max $b")" 0
verdict "e2e_m3: ... one lane per user" 0 "lane" "$(grep -q "{\"v\":1}' WHERE key = 'concurrency_per_user_default'" "$T/us/sql.log" && echo lane || echo missing)" 0
out="$(SC_DIAL=0 us_run e2e_m3)"; rc=$?
verdict "e2e_m3: a dial that module 3 does not have" 1 "module 3 has no dial from_gate_mode in send_byo.config (0 row(s) updated)" "$out" "$rc"
out="$(SC_UP_FAIL=m3 us_run e2e_m3)"; rc=$?
verdict "e2e_m3: module 3 that does not become healthy" 1 "module 3 did not become healthy" "$out" "$rc"

# ── e2e_user ──
out="$(us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: a funded user" 0 "user a: invited, a platform user, 400000 credits at module 1 and at module 2 (ledger), module 3 enabled" "$out" "$rc"
verdict "e2e_user: ... the invite is asked of GoTrue's admin route with the type invite and the user's address" 0 "invite-asked" "$(grep -q 'exec -T gotrue wget .*--post-data {"type":"invite","email":"e2e-a@example.test"} http://127.0.0.1:9999/admin/generate_link' "$T/us/dc.log" && echo invite-asked || echo missing)" 0
verdict "e2e_user: ... the platform user has the id GoTrue gave, as id and as auth_user_id" 0 "row" "$(grep -q "INSERT INTO public.users (id, auth_user_id, email) VALUES ('$INVITE_ID_A', '$INVITE_ID_A', 'e2e-a@example.test')" "$T/us/sql.log" && echo row || echo missing)" 0
verdict "e2e_user: ... credits at modules 1 and 2 through the ledger, as grants naming the first admin, keyed per module and user" 0 "grants" "$(n=$(grep -c "'grant', 400000, a.id" "$T/us/sql.log"); [ "$n" = 2 ] && grep -q "'m1', 'grant'" "$T/us/sql.log" && grep -q "'m2', 'grant'" "$T/us/sql.log" && grep -q "e2e-grant-m1-$INVITE_ID_A" "$T/us/sql.log" && grep -q "e2e-grant-m2-$INVITE_ID_A" "$T/us/sql.log" && grep -q 'FROM platform.admins a WHERE a.disabled_at IS NULL' "$T/us/sql.log" && echo grants || echo "$n")" 0
verdict "e2e_user: ... module 3 enabled through the ledger" 0 "m3" "$(grep -q "'m3', 'm3_enable', a.id" "$T/us/sql.log" && echo m3 || echo missing)" 0
verdict "e2e_user: ... a dedicated pool of the user at module 2, then an account naming the sink's private address and port" 0 "pool-account" "$(grep -q '"kind":"dedicated","owner_user_id":"'"$INVITE_ID_A"'"' "$T/us/dc.log" && grep -q '"pool_id":"55555555-5555-4555-8555-555555555555","smtp_host":"10.0.0.9","smtp_port":1025' "$T/us/dc.log" && echo pool-account || echo missing)" 0
verdict "e2e_user: ... the invite link was masked and is never printed" 0 "masked-not-printed" "$(grep -qF "$LINK_OK_A" "$T/us/masked.log" && ! printf '%s' "$out" | grep -qF 'token=a1b2c3' && echo masked-not-printed || echo wrong)" 0
verdict "e2e_user: ... and the module 2 account id is kept for the fixtures" 0 "kept" "$( ( set -u; WORK="$T/us"; . "$T/user-env.sh"; . "$HERE/stage.sh"; setsecrets; E2E_SERVICE=x; e2e_user a 1 >/dev/null 2>&1; echo "${E2E_M2ACCOUNT_a}|${E2E_ID_a}|${E2E_FUNDED_a}" ) | grep -q '^acct-1|'"$INVITE_ID_A"'|1$' && echo kept || echo missing)" 0
out="$(us_run e2e_user s 0)"; rc=$?
verdict "e2e_user: a user without credits" 0 "user s: invited, a platform user, no credits, no entitlement, no sending account" "$out" "$rc"
verdict "e2e_user: ... writes no ledger row and calls module 2 not at all" 0 "none" "$(! grep -q 'platform.ledger' "$T/us/sql.log" && ! grep -q 'exec -T m2' "$T/us/dc.log" && echo none || echo some)" 0
out="$(SC_INVITE=nested us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: an id and a link nested the way a newer GoTrue may answer them are read too" 0 "user a: invited" "$out" "$rc"
out="$(SC_WGET_FAIL=1 us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: GoTrue that refuses the invite" 1 "GoTrue refused the invite of the user a at POST /admin/generate_link" "$out" "$rc"
verdict "e2e_user: ... the log of GoTrue is printed first" 1 "LOG-MARKER of gotrue" "$out" "$rc"
out="$(SC_INVITE=noid us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: an answer with no user id" 1 "has no user id" "$out" "$rc"
verdict "e2e_user: ... says what it did get: its size and the key names, never a value" 1 "HTTP 200 (wget exits non-zero on an HTTP error), " "$out" "$rc" "a1b2c3"
verdict "e2e_user: ... the key names of that body" 1 "a JSON object with the keys: action_link" "$out" "$rc"
out="$(SC_INVITE=defaultpath us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: the link of the first runner run (our host, no /auth/v1: the mailer's URL path was the default /verify)" 1 "does not start with https://auth.harness.test/auth/v1/verify? (it starts with 'https://auth.harness.test/verify')" "$out" "$rc"
verdict "e2e_user: ... and the sentence names the variable that is wrong, without the token" 1 "GOTRUE_MAILER_URLPATHS_INVITE=/auth/v1/verify" "$out" "$rc" "a1b2c3"
out="$(SC_INVITE=encoded us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: a redirect_to that GoTrue URL-encoded (it does so when the address holds & = or #) is the same address" 0 "user a: invited" "$out" "$rc"
out="$(SC_INVITE=plainhttp us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: a link under the plain-http name (API_EXTERNAL_URL did not reach GoTrue)" 1 "does not start with https://auth.harness.test/auth/v1/verify? (it starts with 'http://gotrue:9999/verify')" "$out" "$rc"
verdict "e2e_user: ... the sentence shows no token" 1 "GOTRUE_MAILER_URLPATHS_INVITE" "$out" "$rc" "a1b2c3"
out="$(SC_INVITE=recovery us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: a link that is not an invite" 1 "is not an invite link" "$out" "$rc"
out="$(SC_INVITE=badredirect us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: a link that does not send the browser to the app" 1 "does not send the browser to https://app.harness.test after the verification" "$out" "$rc"
out="$(SC_LEDGER=0 us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: a grant that wrote no row (no active admin)" 1 "the grant at m1 to the user a wrote 0 ledger row(s), want 1" "$out" "$rc"
out="$(SC_SINK_IP= us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: the sink's address that cannot be read" 1 "could not read the address of smtp-ctl on n (got '')" "$out" "$rc"
out="$(SC_POOL_CODE=500 us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: a pool that module 2 refuses" 1 "module 2 answered 500 to the pool of the user a (want 201)" "$out" "$rc"
out="$(SC_POOL_BODY='{}' us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: a pool answer with no id" 1 "has no pool id" "$out" "$rc"
out="$(SC_ACCT_CODE=409 us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: a sending account that module 2 refuses" 1 "module 2 answered 409 to the sending account of the user a (want 201)" "$out" "$rc"
out="$(SC_ACCT_BODY='{}' us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: an account answer with no id" 1 "has no account id" "$out" "$rc"
res="$(SC_ACCT_ECHO=1 us_run e2e_user a 1)"; rc=$?
verdict "e2e_user: a refusal that echoes the SMTP secret says its status and the key names of its body, never its text" 1 "answered 400 to the sending account of the user a (want 201): HTTP 400, " "$res" "$rc"
verdict "e2e_user: ... and the key names are all it says of the body" 1 "a JSON object with the keys: error" "$res" "$rc"
sp="$(grep -o '"smtp_secret":"[0-9a-f]*"' "$T/us/dc.log" | head -1 | sed 's/.*:"\(.*\)"/\1/')"
case "$res" in *"$sp"*) leaked=yes;; *) leaked=no;; esac
verdict "e2e_user: ... the secret is nowhere in the output" 0 "no" "$leaked" 0

# ── how the stage reads an answer: the shapes that go wrong (run 46092116199: a body of more than 300 bytes was cut BEFORE it was parsed, and the pool had "no id") ──
POOL_ID="55555555-5555-4555-8555-555555555555"
LONG_POOL="$(node -e 'process.stdout.write(JSON.stringify({id:process.argv[1],kind:"dedicated",owner_user_id:"11111111-1111-4111-8111-111111111111",name:"e2e a",created_at:"2026-11-28T10:00:00.000Z",updated_at:"2026-11-28T10:00:00.000Z",notes:"x".repeat(400)}))' "$POOL_ID")"
LONG_ACCT="$(node -e 'process.stdout.write(JSON.stringify({id:"acct-long",pool_id:process.argv[1],smtp_host:"10.0.0.9",from_address:"a@example.test",notes:"y".repeat(500)}))' "$POOL_ID")"
m2probe() { e2e_m2_call POST /v1/admin/pools '{}'; echo "CODE=$E2E_HTTP_CODE LEN=${#E2E_HTTP_BODY}"; echo "ID=$(printf '%s' "$E2E_HTTP_BODY" | e2e_json_get id)"; echo "WHAT=$(e2e_http_what)"; }
desc() { printf '%s' "$1" | ( set -u; . "$HERE/stage.sh"; e2e_describe_body ); }
verdict "answer parse: CONTROL: the body of the next cases is longer than the 300 bytes the first runner pass cut it to" 0 "longer" "$([ "${#LONG_POOL}" -gt 300 ] && [ "${#LONG_ACCT}" -gt 300 ] && echo longer || echo "${#LONG_POOL}/${#LONG_ACCT}")" 0
out="$(SC_POOL_BODY="$LONG_POOL" us_run m2probe)"; rc=$?
verdict "answer parse: a body of ${#LONG_POOL} bytes is kept WHOLE" 0 "CODE=201 LEN=${#LONG_POOL}" "$out" "$rc"
verdict "answer parse: ... and its id is read" 0 "ID=$POOL_ID" "$out" "$rc"
out="$(SC_POOL_BODY="$LONG_POOL" SC_ACCT_BODY="$LONG_ACCT" us_run e2e_user a 1)"; rc=$?
verdict "answer parse: a pool and an account answer of more than 300 bytes each pass e2e_user (the fault of run 46092116199)" 0 "user a: invited" "$out" "$rc"
out="$(SC_POOL_BODY="{\"id\":\"$POOL_ID\"}"$'\n' us_run m2probe)"; rc=$?
verdict "answer parse: a body with a trailing newline" 0 "ID=$POOL_ID" "$out" "$rc"
verdict "answer parse: ... the newline is part of the body, the status is still the last line" 0 "CODE=201 LEN=$((${#POOL_ID} + 10))" "$out" "$rc"
out="$(SC_POOL_BODY=$'{\n  "id": "'"$POOL_ID"$'",\n  "kind": "dedicated"\n}\n' us_run m2probe)"; rc=$?
verdict "answer parse: a body printed over several lines" 0 "ID=$POOL_ID" "$out" "$rc"
verdict "answer parse: ... with the status of its own after it" 0 "CODE=201" "$out" "$rc"
out="$(SC_POOL_BODY=$'HTTP/1.1 201 Created\r\n\r\n'"{\"id\":\"$POOL_ID\"}" us_run m2probe)"; rc=$?
verdict "answer parse: a body mixed with a status line is not read as JSON (the id is empty)" 0 "ID=" "$out" "$rc" "ID=$POOL_ID"
verdict "answer parse: ... and the description says so, with its size and no text" 0 "HTTP 201, " "$out" "$rc" "Created"
verdict "answer parse: ... NOT JSON, and what it starts with by kind" 0 "NOT JSON (it starts with another character)" "$out" "$rc"
out="$(SC_POOL_BODY=$'HTTP/1.1 201 Created\r\n\r\n'"{\"id\":\"$POOL_ID\"}" us_run e2e_user a 1)"; rc=$?
verdict "answer parse: e2e_user on that body dies naming the pool and what it received" 1 "module 2's answer to the pool of the user a has no pool id (the stage reads a top-level id, as the scenario program does): HTTP 201, " "$out" "$rc"
verdict "answer parse: ... and the log of module 2 is printed first" 1 "LOG-MARKER of m2" "$out" "$rc"
out="$(SC_POOL_BODY= us_run e2e_user a 1)"; rc=$?
verdict "answer parse: an empty body with a 201" 1 "HTTP 201, 0 bytes, empty" "$out" "$rc"
out="$(SC_ACCT_BODY='[]' us_run e2e_user a 1)"; rc=$?
verdict "answer parse: an account answer that is a JSON array" 1 "has no account id (the stage reads a top-level id): HTTP 201, 2 bytes, a JSON array" "$out" "$rc"
out="$(SC_CURL_FAIL=1 us_run m2probe)"; rc=$?
verdict "answer parse: curl that fails: no status, no body" 0 "CODE=000 LEN=0" "$out" "$rc"
verdict "answer parse: ... what curl said (its stderr, kept apart from the body) is in the description" 0 "WHAT=HTTP 000, 0 bytes, empty; curl said: curl: (7) Failed to connect to localhost port 8080" "$out" "$rc"
verdict "e2e_describe_body: a JSON object: its size and its key names, sorted" 0 "$(printf '%s' '{"smtp_secret":"VERYSECRETVALUE","id":"i"}' | wc -c | tr -d ' ') bytes, a JSON object with the keys: id, smtp_secret" "$(desc '{"smtp_secret":"VERYSECRETVALUE","id":"i"}')" 0
verdict "e2e_describe_body: ... and never a value" 0 "no-value" "$(d="$(desc '{"smtp_secret":"VERYSECRETVALUE","id":"i"}')"; case "$d" in *VERYSECRETVALUE*) echo LEAKED;; *) echo no-value;; esac)" 0
verdict "e2e_describe_body: an empty object" 0 "2 bytes, a JSON object with no keys" "$(desc '{}')" 0
verdict "e2e_describe_body: an array" 0 "3 bytes, a JSON array" "$(desc '[1]')" 0
verdict "e2e_describe_body: a scalar" 0 "2 bytes, a JSON number" "$(desc '42')" 0
verdict "e2e_describe_body: null" 0 "4 bytes, a JSON null" "$(desc 'null')" 0
verdict "e2e_describe_body: nothing" 0 "0 bytes, empty" "$(desc '')" 0
verdict "e2e_describe_body: an HTML page" 0 "NOT JSON (it starts with a < character)" "$(desc '<html>nope</html>')" 0
verdict "e2e_describe_body: a truncated JSON document (what a cut body looks like)" 0 "NOT JSON (it starts with a { character)" "$(desc '{"id":"abc","kind":"dedi')" 0

# ── e2e_admin, e2e_admins (Phase 7): the administrators ──
ADMIN_ID_A="aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"; ADMIN_ID_D="dddddddd-dddd-4ddd-8ddd-dddddddddddd"
out="$(us_run e2e_admin a)"; rc=$?
verdict "e2e_admin: an active administrator" 0 "administrator a: a GoTrue login with a password, a platform user, a platform.admins row (E2E Admin A, active), no second step (enrol), enrolment code: live" "$out" "$rc"
verdict "e2e_admin: ... GoTrue's admin route makes the login with the address, a minted password and a confirmed address (no invite, no mail)" 0 "created" "$(grep -q 'exec -T gotrue wget .*--post-data {"email":"e2e-admin-a@example.test","password":"[0-9a-f]\{32\}","email_confirm":true} http://127.0.0.1:9999/admin/users$' "$T/us/dc.log" && echo created || echo missing)" 0
verdict "e2e_admin: ... the platform user has GoTrue's id as id and as auth_user_id, in public.users" 0 "row" "$(grep -q "INSERT INTO public.users (id, auth_user_id, email) VALUES ('$ADMIN_ID_A', '$ADMIN_ID_A', 'e2e-admin-a@example.test')" "$T/us/sql.log" && echo row || echo missing)" 0
verdict "e2e_admin: ... the platform.admins row has the same id and a display name" 0 "admin-row" "$(grep -q "INSERT INTO platform.admins (id, display_name) VALUES ('$ADMIN_ID_A', 'E2E Admin A')" "$T/us/sql.log" && echo admin-row || echo missing)" 0
verdict "e2e_admin: ... an active administrator is never disabled" 0 "none" "$(! grep -q 'UPDATE platform.admins' "$T/us/sql.log" && echo none || echo disabled)" 0
verdict "e2e_admin: ... the read-back asks for an ACTIVE row of that name, an active user and the address" 0 "readback" "$(grep -q "(a.disabled_at IS NOT NULL) = false AND u.is_active AND u.email = 'e2e-admin-a@example.test'" "$T/us/sql.log" && echo readback || echo missing)" 0
verdict "e2e_admin: ... NO TOTP factor is made (the stage calls no factor route and writes no factor)" 0 "none" "$(! grep -qiE 'factor|mfa' "$T/us/dc.log" "$T/us/sql.log" && echo none || echo present)" 0
apw="$(grep -o '"password":"[0-9a-f]*"' "$T/us/dc.log" | head -1 | sed 's/.*:"\(.*\)"/\1/')"
verdict "e2e_admin: ... CONTROL: the password was found in the call (so the leak check below looked for something)" 0 "found" "$([ "${#apw}" = 32 ] && echo found || echo "${#apw}")" 0
case "$out" in *"$apw"*) leaked=yes;; *) leaked=no;; esac
verdict "e2e_admin: ... the password is nowhere in the output" 0 "no" "$leaked" 0
out="$(us_run e2e_admin disabled)"; rc=$?
verdict "e2e_admin: the disabled administrator" 0 "administrator disabled: a GoTrue login with a password, a platform user, a platform.admins row (E2E Admin Disabled, disabled), no second step (enrol)" "$out" "$rc"
verdict "e2e_admin: ... is made ACTIVE first and disabled afterwards by an UPDATE of disabled_at (the order of the log)" 0 "ordered" "$(i="$(grep -n 'INSERT INTO platform.admins' "$T/us/sql.log" | head -1 | cut -d: -f1)"; u="$(grep -n "UPDATE platform.admins SET disabled_at = now() WHERE id = '$ADMIN_ID_D'" "$T/us/sql.log" | head -1 | cut -d: -f1)"; [ -n "$i" ] && [ -n "$u" ] && [ "$i" -lt "$u" ] && echo ordered || echo "insert $i update $u")" 0
verdict "e2e_admin: ... and is read back as disabled" 0 "readback" "$(grep -q '(a.disabled_at IS NOT NULL) = true' "$T/us/sql.log" && echo readback || echo missing)" 0
out="$(us_run e2e_admin nomfa)"; rc=$?
verdict "e2e_admin: the administrator who never enrols" 0 "administrator nomfa: a GoTrue login with a password, a platform user, a platform.admins row (E2E Admin NoMfa, active), no second step (never)" "$out" "$rc"
out="$(SC_ADMIN_FAIL=1 us_run e2e_admin a)"; rc=$?
verdict "e2e_admin: GoTrue that refuses to create the administrator" 1 "GoTrue refused to create the administrator a at POST /admin/users" "$out" "$rc"
verdict "e2e_admin: ... the log of GoTrue is printed first" 1 "LOG-MARKER of gotrue" "$out" "$rc"
out="$(SC_ADMIN=noid us_run e2e_admin a)"; rc=$?
verdict "e2e_admin: an answer with no user id" 1 "GoTrue's answer to the creation of the administrator a has no user id (the stage reads a top-level id): HTTP 200" "$out" "$rc"
verdict "e2e_admin: ... says what it did get: the key names, never a value" 1 "a JSON object with the keys: aud" "$out" "$rc"
out="$(SC_ADMIN_SQL_FAIL=insert us_run e2e_admin a)"; rc=$?
verdict "e2e_admin: a platform.admins row that cannot be made" 1 "could not create the platform.admins row of the administrator a" "$out" "$rc"
out="$(SC_ADMIN_SQL_FAIL=disable us_run e2e_admin disabled)"; rc=$?
verdict "e2e_admin: a disabling that fails" 1 "could not disable the administrator disabled" "$out" "$rc"
out="$(SC_ADMIN_ROWS=0 us_run e2e_admin a)"; rc=$?
verdict "e2e_admin: a read-back that finds no such row" 1 "the administrator a was not stored as made (read back 0 row(s), want 1" "$out" "$rc"
out="$( W="$T/us"; rm -rf "$W"; mkdir -p "$W"; ( set -u; WORK="$W"; export WORK; . "$T/user-env.sh"; . "$HERE/stage.sh"; setsecrets; E2E_SERVICE=x; E2E_ADMIN_PW_a=""; e2e_admin a ) 2>&1 )"; rc=$?
verdict "e2e_admin: no password minted (e2e_mint did not run)" 1 "the administrator a has no password: e2e_mint did not run" "$out" "$rc"
# THE ENROLMENT CODE ROW (Phase 8, chunk A2): made after the administrator, only for the ones who have a code, only its hash, never the code
ac_run() { # <tag>: e2e_admin <tag>, then the code the stage minted for it (to compare the hash with)
  W="$T/us"; rm -rf "$W"; mkdir -p "$W"
  ( set -u; WORK="$W"; export WORK; . "$T/user-env.sh"; . "$HERE/stage.sh"; setsecrets; E2E_SERVICE="$(rnd 30)"; e2e_enforces_modes() { return 1; }
    e2e_admin "$1"; echo "RC: $?"; n="E2E_ADMIN_CODE_$1"; echo "CODE=${!n:-}" ) 2>&1
}
out="$(ac_run a)"; rc=$?; ACODE="$(printf '%s\n' "$out" | sed -n 's/^CODE=//p')"; AHASH="$(printf '%s' "$ACODE" | sha256sum | cut -d' ' -f1)"
verdict "e2e_admin: an administrator with a live code says so" 0 "no second step (enrol), enrolment code: live" "$out" "$rc"
verdict "e2e_admin: ... CONTROL: the code the stage minted for it is 32 hexadecimal characters (so the hash below is of something)" 0 "minted" "$([ "${#ACODE}" = 32 ] && printf '%s' "$ACODE" | grep -qE '^[0-9a-f]{32}$' && echo minted || echo "${#ACODE}")" 0
verdict "e2e_admin: ... its row holds the SHA-256 of the canonical code (computed by the stage, by sha256sum), for this administrator, valid from now for eight hours" 0 "live-row" "$(grep -qF "INSERT INTO platform.admin_enrolment_codes (admin_id, code_hash, created_at, expires_at) VALUES ('$ADMIN_ID_A', '$AHASH', now(), now() + interval '8 hours')" "$T/us/sql.log" && echo live-row || echo missing)" 0
verdict "e2e_admin: ... the row is made AFTER the administrator's row (the table refuses a code for nobody)" 0 "ordered" "$(i="$(grep -n 'INSERT INTO platform.admins' "$T/us/sql.log" | head -1 | cut -d: -f1)"; c="$(grep -n 'INSERT INTO platform.admin_enrolment_codes' "$T/us/sql.log" | head -1 | cut -d: -f1)"; [ -n "$i" ] && [ -n "$c" ] && [ "$i" -lt "$c" ] && echo ordered || echo "admin $i code $c")" 0
verdict "e2e_admin: ... it is read back as unused, not superseded, and live (the database's own clock)" 0 "readback" "$(grep -qF "AND code_hash = '$AHASH' AND used_at IS NULL AND superseded_at IS NULL AND (expires_at > now()) = true" "$T/us/sql.log" && echo readback || echo missing)" 0
verdict "e2e_admin: ... the code itself is on no command line, in no SQL and in none of the output (only its hash reaches the database)" 0 "nowhere" "$([ -n "$ACODE" ] && ! grep -qF "$ACODE" "$T/us/dc.log" && ! grep -qF "$ACODE" "$T/us/sql.log" && ! printf '%s' "$out" | grep -v '^CODE=' | grep -qF "$ACODE" && echo nowhere || echo present)" 0
out="$(ac_run late)"; rc=$?; LCODE="$(printf '%s\n' "$out" | sed -n 's/^CODE=//p')"; LHASH="$(printf '%s' "$LCODE" | sha256sum | cut -d' ' -f1)"
verdict "e2e_admin: an administrator whose code has already expired" 0 "no second step (never), enrolment code: expired" "$out" "$rc"
verdict "e2e_admin: ... its row is made in the past: written two hours ago, ended an hour ago (the table refuses a later change of the end), and is read back as not live" 0 "expired-row" "$(grep -qF "VALUES ('99999999-9999-4999-8999-999999999999', '$LHASH', now() - interval '2 hours', now() - interval '1 hour')" "$T/us/sql.log" && grep -qF "AND (expires_at > now()) = false" "$T/us/sql.log" && echo expired-row || echo missing)" 0
for t in nomfa disabled att; do
  out="$(ac_run $t)"; rc=$?
  verdict "e2e_admin: the administrator $t has no code and no code row is made" 0 "enrolment code: none" "$out" "$rc"
  verdict "e2e_admin: ... $t: nothing is written to platform.admin_enrolment_codes" 0 "none" "$(! grep -q 'admin_enrolment_codes' "$T/us/sql.log" && echo none || echo written)" 0
done
out="$(SC_ADMIN_SQL_FAIL=code us_run e2e_admin a)"; rc=$?
verdict "e2e_admin: a code row that cannot be made" 1 "could not make the enrolment code of the administrator a" "$out" "$rc"
out="$(SC_CODE_ROWS=0 us_run e2e_admin a)"; rc=$?
verdict "e2e_admin: a code row that is not read back as made" 1 "the enrolment code of the administrator a was not stored as made (read back 0 row(s), want 1" "$out" "$rc"
out="$( W="$T/us"; rm -rf "$W"; mkdir -p "$W"; ( set -u; WORK="$W"; export WORK; . "$T/user-env.sh"; . "$HERE/stage.sh"; setsecrets; E2E_SERVICE=x; E2E_ADMIN_CODE_a=""; e2e_admin a ) 2>&1 )"; rc=$?
verdict "e2e_admin: no code minted (e2e_mint did not run)" 1 "the administrator a has no enrolment code: e2e_mint did not run" "$out" "$rc"
out="$(us_run e2e_admins)"; rc=$?
verdict "e2e_admins: the eight administrators" 0 "8 administrators made (a b nomfa disabled c1 c2 late att); none has a TOTP factor" "$out" "$rc"
verdict "e2e_admins: ... eight platform.admins rows, ONE disabling" 0 "eight-one" "$([ "$(grep -c 'INSERT INTO platform.admins' "$T/us/sql.log")" = 8 ] && [ "$(grep -c 'UPDATE platform.admins' "$T/us/sql.log")" = 1 ] && echo eight-one || echo wrong)" 0
verdict "e2e_admins: ... five code rows: a, b, c1 and c2 live, late expired, and none for the other three" 0 "five-rows" "$([ "$(grep -c 'INSERT INTO platform.admin_enrolment_codes' "$T/us/sql.log")" = 5 ] && [ "$(grep -c "now() + interval '8 hours'" "$T/us/sql.log")" = 4 ] && [ "$(grep -c "now() - interval '1 hour'" "$T/us/sql.log")" = 1 ] && echo five-rows || echo wrong)" 0
verdict "e2e_admins: ... eight distinct addresses of the shape e2e-admin-<tag>@example.test, none a user's" 0 "addresses" "$([ "$(grep -o "INSERT INTO public.users (id, auth_user_id, email) VALUES ('[0-9a-f-]*', '[0-9a-f-]*', 'e2e-admin-[a-z0-9]*@example.test')" "$T/us/sql.log" | sort -u | wc -l | tr -d ' ')" = 8 ] && echo addresses || echo wrong)" 0

# ── e2e_mailpit_read: the two readers of Mailpit's answers, run for real ──
rd() { ( set -u; . "$HERE/stage.sh"; e2e_mailpit_read "$@" ); }
LISTJ='{"messages":[{"ID":"OTHER1","To":[{"Address":"someone@example.test"}]},{"ID":"WANT1","To":[{"Name":"x","Address":"E2E-Mailcheck@Example.test"}]}]}'
verdict "e2e_mailpit_read id: the id of the message addressed to the address (case-insensitive), not the first message of the list" 0 "WANT1" "$(printf '%s' "$LISTJ" | rd id e2e-mailcheck@example.test)" 0
verdict "e2e_mailpit_read id: CONTROL: an address nobody wrote to finds nothing" 0 "none" "$(r="$(printf '%s' "$LISTJ" | rd id nobody@example.test)"; [ -z "$r" ] && echo none || echo "$r")" 0
verdict "e2e_mailpit_read id: an empty list finds nothing" 0 "none" "$(r="$(printf '%s' '{"messages":[]}' | rd id e2e-mailcheck@example.test)"; [ -z "$r" ] && echo none || echo "$r")" 0
verdict "e2e_mailpit_read: a document that is not JSON prints nothing and does not fail" 0 "quiet" "$(r="$(printf '%s' 'not json at all' | rd id x@example.test)"; [ -z "$r" ] && echo quiet || echo "$r")" 0
MSGJ='{"HTML":"<p><a href=\"https://app.harness.test/u/abc\">Unsubscribe</a> <a href=\"https://auth.harness.test/auth/v1/verify?token=t0k&amp;type=invite&#43;x&amp;redirect_to=https://app.harness.test\">Accept</a></p>"}'
verdict "e2e_mailpit_read link: the anchor that goes to /verify (the first anchor, to another place, is skipped), its entities decoded" 0 "https://auth.harness.test/auth/v1/verify?token=t0k&type=invite+x&redirect_to=https://app.harness.test" "$(printf '%s' "$MSGJ" | rd link)" 0
verdict "e2e_mailpit_read link: CONTROL: a message with no anchor to /verify has no link" 0 "none" "$(r="$(printf '%s' '{"HTML":"<p><a href=\"https://app.harness.test/u/abc\">Unsubscribe</a></p>"}' | rd link)"; [ -z "$r" ] && echo none || echo "$r")" 0
verdict "e2e_mailpit_read link: a message with no HTML has no link" 0 "none" "$(r="$(printf '%s' '{"Text":"hello"}' | rd link)"; [ -z "$r" ] && echo none || echo "$r")" 0

# ── e2e_mail (Phase 7): GoTrue's mail sink and one real invite through GoTrue ──
out="$(us_run e2e_mail)"; rc=$?
verdict "e2e_mail: the sink starts, an invite sent through GoTrue arrives there, its link is an invite under the GoTrue address of the scope" 0 "the mail sink is up; an invite sent through GoTrue's own POST /invite (the call the platform makes) arrived there" "$out" "$rc"
verdict "e2e_mail: ... the sink is started alone and waited for" 0 "started" "$(grep -q '^up -d --no-deps --wait --wait-timeout 120 e2e-mail$' "$T/us/dc.log" && echo started || echo missing)" 0
mk="$(grep -o 'Bearer [0-9a-f]*' "$T/us/dc.log" | head -1 | sed 's/^Bearer //')"
verdict "e2e_mail: ... the invite is GoTrue's POST /invite on its own loopback, the service-role key as bearer and as apikey, the app as the redirect (the call the platform makes)" 0 "invite-asked" "$(grep -q "exec -T gotrue wget .*Authorization: Bearer $mk --header apikey: $mk .*--post-data {\"email\":\"e2e-mailcheck@example.test\"} http://127.0.0.1:9999/invite?redirect_to=https%3A%2F%2Fapp.harness.test" "$T/us/dc.log" && echo invite-asked || echo missing)" 0
verdict "e2e_mail: ... the mail is read back from the sink's own API from inside GoTrue's container: the list, then the one message" 0 "read-back" "$(grep -q 'exec -T gotrue wget -q -O - http://e2e-mail:8025/api/v1/messages?limit=50' "$T/us/dc.log" && grep -q 'exec -T gotrue wget -q -O - http://e2e-mail:8025/api/v1/message/MSG1' "$T/us/dc.log" && echo read-back || echo missing)" 0
case "$out" in *a1b2c3*) leaked=yes;; *) leaked=no;; esac
verdict "e2e_mail: ... the link and its token are never printed" 0 "no" "$leaked" 0
case "$out" in *"$mk"*) leaked=yes;; *) leaked=no;; esac
verdict "e2e_mail: ... the service-role key is nowhere in the output (CONTROL: it was found on the call: ${#mk} characters)" 0 "no" "$leaked" 0
out="$(SC_UP_FAIL=e2e-mail us_run e2e_mail)"; rc=$?
verdict "e2e_mail: a mail sink that does not start" 1 "the mail sink (service e2e-mail, a Mailpit) did not start" "$out" "$rc"
verdict "e2e_mail: ... its log is printed first" 1 "LOG-MARKER of e2e-mail" "$out" "$rc"
out="$(SC_MAIL_API_FAIL=1 us_run e2e_mail)"; rc=$?
verdict "e2e_mail: a sink whose API does not answer from GoTrue's container" 1 "the mail sink's API does not answer from GoTrue's container" "$out" "$rc"
out="$(SC_MAIL_INVITE_FAIL=1 us_run e2e_mail)"; rc=$?
verdict "e2e_mail: GoTrue that cannot send the invite (it answers 500 when its SMTP client fails)" 1 "GoTrue refused the test invite at POST /invite" "$out" "$rc"
verdict "e2e_mail: ... the sentence names the SMTP settings to look at" 1 "GOTRUE_SMTP_HOST, GOTRUE_SMTP_PORT" "$out" "$rc"
verdict "e2e_mail: ... and the log of GoTrue is printed first" 1 "LOG-MARKER of gotrue" "$out" "$rc"
out="$(SC_MAIL_INVITE=noid us_run e2e_mail)"; rc=$?
verdict "e2e_mail: an invite answer with no user id" 1 "GoTrue's answer to the test invite has no user id: " "$out" "$rc"
out="$(SC_MAIL_NONE=1 us_run e2e_mail)"; rc=$?
verdict "e2e_mail: no mail reaches the sink" 1 "no mail reached the mail sink within 20 s of the test invite" "$out" "$rc"
out="$(SC_MAIL_LINK=noanchor us_run e2e_mail)"; rc=$?
verdict "e2e_mail: a mail that holds no link to GoTrue's /verify" 1 "the mail GoTrue sent holds no link to its /verify" "$out" "$rc"
out="$(SC_MAIL_LINK=defaultpath us_run e2e_mail)"; rc=$?
verdict "e2e_mail: the link of the first runner run (our host, no /auth/v1: the mailer's URL path was the default)" 1 "does not start with https://auth.harness.test/auth/v1/verify? (it starts with 'https://auth.harness.test/verify')" "$out" "$rc" "a1b2c3"
verdict "e2e_mail: ... and the sentence names the variable, not the token" 1 "GOTRUE_MAILER_URLPATHS_INVITE=/auth/v1/verify" "$out" "$rc" "a1b2c3"
out="$(SC_MAIL_LINK=recovery us_run e2e_mail)"; rc=$?
verdict "e2e_mail: a link that is not an invite" 1 "the link in the mail GoTrue sent is not an invite link" "$out" "$rc"
out="$(SC_MAIL_LINK=badredirect us_run e2e_mail)"; rc=$?
verdict "e2e_mail: a link that does not send the browser to the app" 1 "does not send the browser to https://app.harness.test after the verification" "$out" "$rc"
out="$( W="$T/us"; rm -rf "$W"; mkdir -p "$W"; ( set -u; WORK="$W"; export WORK; . "$T/user-env.sh"; . "$HERE/stage.sh"; E2E_SERVICE=""; e2e_mail ) 2>&1 )"; rc=$?
verdict "e2e_mail: no service-role key (e2e_mint did not run)" 1 "the service-role key was not minted" "$out" "$rc"

# ── e2e_m1_nodes (Phase 7): the two node rows of module 1 ──
nd_run() { W="$T/nd"; rm -rf "$W"; mkdir -p "$W"; ( set -u; WORK="$W"; export WORK; . "$T/user-env.sh"; . "$HERE/stage.sh"; setsecrets; "$@"; echo "RC: $?" ) 2>&1; }
out="$(nd_run e2e_m1_nodes)"; rc=$?
verdict "e2e_m1_nodes: two nodes written and read back through platform.m1_nodes()" 0 "module 1: 2 nodes written (e2e-node-active: active, promoted, audit green, warm-up 3 of 50; e2e-node-quarantined: quarantined, audit red with a ptr warning) and platform.m1_nodes() returns them" "$out" "$rc"
nodecall="$(awk '/^--CALL--$/ {n++; next} n==1 {print}' "$T/nd/sql.log")"
verdict "e2e_m1_nodes: ... the three INSERTs are ONE statement string, one call, so one transaction (all of it or none), nodes then audits then warm-up" 0 "one-call" "$(a="$(printf '%s\n' "$nodecall" | grep -n '^INSERT INTO verify.nodes ' | cut -d: -f1)"; b="$(printf '%s\n' "$nodecall" | grep -n '^INSERT INTO verify.node_audits ' | cut -d: -f1)"; c="$(printf '%s\n' "$nodecall" | grep -n '^INSERT INTO verify.node_warmup ' | cut -d: -f1)"; [ "$(grep -c '^--CALL--$' "$T/nd/sql.log")" = 2 ] && [ -n "$a" ] && [ "$a" -lt "$b" ] && [ "$b" -lt "$c" ] && echo one-call || echo "calls $(grep -c '^--CALL--$' "$T/nd/sql.log") a=$a b=$b c=$c")" 0
verdict "e2e_m1_nodes: ... the nodes INSERT names module 1's columns (migrations 0003, 0007, 0008, 0019) and the two rows' values" 0 "nodes-row" "$(f() { printf '%s\n' "$nodecall" | grep -qF -- "$1"; }; f "INSERT INTO verify.nodes (id, label, base_url, enabled, status, port25_open, last_audit_at, audit_status, registered_at, promoted_by_audit_id)" && f "VALUES ('e2e-node-active', 'E2E node (active)', 'http://e2e-node-active.example.test:8080', true, 'active', true, now() - interval '5 minutes', 'green', now() - interval '1 hour', 'e2e00000-0000-4000-8000-000000000001')," && f "('e2e-node-quarantined', 'E2E node (quarantined)', 'http://e2e-node-quarantined.example.test:8080', true, 'quarantined', false, now() - interval '10 minutes', 'red', now() - interval '1 hour', NULL);" && echo nodes-row || echo missing)" 0
verdict "e2e_m1_nodes: ... the audits INSERT: a green audit with no warning and a red one with one ptr warning, each the node's own" 0 "audit-rows" "$(f() { printf '%s\n' "$nodecall" | grep -qF -- "$1"; }; f "INSERT INTO verify.node_audits (id, node_id, audited_at, audit_status, warnings, current_host_ip)" && f "VALUES ('e2e00000-0000-4000-8000-000000000001', 'e2e-node-active', now() - interval '5 minutes', 'green', '{}'::jsonb, NULL)," && f "('e2e00000-0000-4000-8000-000000000002', 'e2e-node-quarantined', now() - interval '10 minutes', 'red', '{\"ptr\": \"reverse DNS does not match\"}'::jsonb, NULL);" && echo audit-rows || echo missing)" 0
verdict "e2e_m1_nodes: ... the warm-up INSERT: today's window (UTC) at 3 of 50 for the active node alone" 0 "warmup-row" "$(f() { printf '%s\n' "$nodecall" | grep -qF -- "$1"; }; f "INSERT INTO verify.node_warmup (node_id, window_start, count, cap)" && f "VALUES ('e2e-node-active', date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', 3, 50);" && [ "$(printf '%s\n' "$nodecall" | grep -c "INTO verify.node_warmup")" = 1 ] && echo warmup-row || echo missing)" 0
verdict "e2e_m1_nodes: ... the audit that promoted the active node is the audit row that is written for it (promoted_by_audit_id = its audit id)" 0 "promoter" "$(a="$(printf '%s\n' "$nodecall" | grep -o "'e2e00000-0000-4000-8000-000000000001'" | wc -l | tr -d ' ')"; [ "$a" = 2 ] && echo promoter || echo "$a")" 0
verdict "e2e_m1_nodes: ... the two base URLs are different (module 1's column is unique) and names under .test that nothing resolves" 0 "unique" "$(u="$(printf '%s\n' "$nodecall" | grep -o "'http://[a-z0-9.-]*:8080'" | sort -u | wc -l | tr -d ' ')"; [ "$u" = 2 ] && ! printf '%s\n' "$nodecall" | grep -o "'http://[a-z0-9.-]*:8080'" | grep -qv '\.example\.test:8080' && echo unique || echo "$u")" 0
verdict "e2e_m1_nodes: ... the read-back asks the install function for the two nodes IN their two states" 0 "readback" "$(grep -q "SELECT count(\*) FROM platform.m1_nodes() WHERE (node_id = 'e2e-node-active' AND status = 'active') OR (node_id = 'e2e-node-quarantined' AND status = 'quarantined')" "$T/nd/sql.log" && echo readback || echo missing)" 0
out="$(SC_NODES_FAIL=1 nd_run e2e_m1_nodes)"; rc=$?
verdict "e2e_m1_nodes: a node row that module 1's tables refuse" 1 "could not write module 1's node fixtures" "$out" "$rc"
out="$(SC_NODES_READ_FAIL=1 nd_run e2e_m1_nodes)"; rc=$?
verdict "e2e_m1_nodes: the install function that does not exist (step 3b not run)" 1 "platform.m1_nodes() could not be read: the install step 3b" "$out" "$rc"
out="$(SC_NODES=1 nd_run e2e_m1_nodes)"; rc=$?
verdict "e2e_m1_nodes: the function returns one of the two" 1 "platform.m1_nodes() returned 1 of the 2 nodes the stage wrote" "$out" "$rc"

# ── what the stage reads every log and artifact for ──
out="$( ( set -u; WORK="$T"; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets; e2e_infra_secrets | grep -cxF -e "$M2_ADMIN_KEY" -e "$E2E_SERVICE" ) 2>&1 )"; rc=$?
verdict "e2e_infra_secrets: module 2's operator key and the service-role key (both are in the platform's container now) are among the secrets every log and artifact is read for" 0 "2" "$out" "$rc"
out="$( ( set -u; WORK="$T"; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets; e2e_infra_secrets | grep -cxF -e "$JOBS_M1OP" ) 2>&1 )"; rc=$?
verdict "e2e_infra_secrets: module 1's operator key (the platform's container holds it) is among the secrets every log and artifact is read for" 0 "1" "$out" "$rc"
out="$( ( set -u; WORK="$T"; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets; e2e_user_secrets | grep -cxF -e "$E2E_ADMIN_PW_a" -e "$E2E_ADMIN_PW_b" -e "$E2E_ADMIN_PW_nomfa" -e "$E2E_ADMIN_PW_disabled" -e "$E2E_ADMIN_PW_c1" -e "$E2E_ADMIN_PW_c2" -e "$E2E_ADMIN_PW_late" -e "$E2E_ADMIN_PW_att" ) 2>&1 )"; rc=$?
verdict "e2e_user_secrets: the eight administrators' passwords are among the user-side secrets the logs are read for" 0 "8" "$out" "$rc"
out="$( ( set -u; WORK="$T"; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets; for t in a b c1 c2 late; do n="E2E_ADMIN_CODE_$t"; c="${!n}"; shown="$(printf '%s' "$c" | tr 'a-f' 'A-F' | sed 's/..../&-/g; s/-$//')"; e2e_user_secrets | grep -cxF -e "$c"; e2e_user_secrets | grep -cxF -e "$shown"; done | tr '\n' ' ' ) 2>&1 )"; rc=$?
verdict "e2e_user_secrets: each of the five enrolment codes is read for in BOTH forms: the canonical one (32 lower-case hexadecimal characters) and the one the platform shows (upper case, eight groups of four set off by hyphens)" 0 "1 1 1 1 1 1 1 1 1 1 " "$out" "$rc"
out="$( ( set -u; W="$T/sl3"; rm -rf "$W"; mkdir -p "$W"; WORK="$W"; export WORK; . "$T/scan-env.sh"; . "$HERE/stage.sh"; setsecrets; shown="$(printf '%s' "$E2E_ADMIN_CODE_c1" | tr 'a-f' 'A-F' | sed 's/..../&-/g; s/-$//')"; printf '%s' "$shown" > "$W/shown.txt"; printf 'enrolled with %s\n' "$shown" > "$W/log.txt"; e2e_scan_log "$W/log.txt" "the log of x" ) 2>&1 )"; rc=$?
verdict "e2e_scan_log: an enrolment code in the form the platform shows (upper case, in groups) in a log is red, names the log and never shows it" 1 "a secret of this run appears in the log of x (the text is not shown: it is public)" "$out" "$rc" "$(cat "$T/sl3/shown.txt")"
verdict "e2e_scan_log: ... CONTROL: the form that was searched for is a real code in groups (so the case above looked for something)" 0 "groups" "$(grep -qE '^[0-9A-F]{4}(-[0-9A-F]{4}){7}$' "$T/sl3/shown.txt" && echo groups || echo wrong)" 0

# ── e2e_users: the users, the administrators and the fixtures file ──
out="$(us_run e2e_users)"; rc=$?
verdict "e2e_users: five users and eight administrators, the entitlements delivered, the fixtures written" 0 "fixtures written: 5 users (a b c s n) and 8 administrators (a b nomfa disabled c1 c2 late att), mode 600" "$out" "$rc"
verdict "e2e_users: ... the administrators are made AFTER the users and the module 3 delivery (the acting admin of the grants stays the one stage 4b made), before the fixtures are written" 0 "ordered" "$(u="$(printf '%s\n' "$out" | grep -n 'user s: invited' | cut -d: -f1)"; m="$(printf '%s\n' "$out" | grep -n "module 3's entitlement is delivered" | cut -d: -f1)"; a="$(printf '%s\n' "$out" | grep -n 'administrator a: a GoTrue login' | cut -d: -f1)"; f="$(printf '%s\n' "$out" | grep -n 'fixtures written' | cut -d: -f1)"; [ -n "$u" ] && [ "$u" -lt "$m" ] && [ "$m" -lt "$a" ] && [ "$a" -lt "$f" ] && echo ordered || echo "user $u m3 $m admin $a fixtures $f")" 0
verdict "e2e_users: ... module 3's entitlement is awaited for the three funded users" 0 "module 3's entitlement is delivered and observed active for every funded user" "$out" "$rc"
verdict "e2e_users: ... the ledger holds three module 3 enables and none for the user without credits" 0 "three" "$([ "$(grep -c "'m3', 'm3_enable'" "$T/us/sql.log")" = 3 ] && ! grep -q "'m3_enable'.*44444444-4444-4444-8444-444444444444" "$T/us/sql.log" && echo three || echo wrong)" 0
fxj="$T/us/e2e-fixtures/fixtures.json"
verdict "e2e_users: ... the document has five users, three funded with a sending account, two without (s, and n whom the administrator specs make an administrator)" 0 "doc-ok" "$(node -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));const u=j.users;console.log(Object.keys(u).join()==="a,b,c,s,n"&&u.a.funded&&u.b.funded&&u.c.funded&&!u.s.funded&&!u.n.funded&&u.n.m2_account_id===null&&u.s.m2_account_id===null&&u.a.m2_account_id==="acct-1"&&j.urls.app==="https://app.harness.test"&&j.urls.auth==="https://auth.harness.test/auth/v1"&&j.urls.sink==="http://smtp-ctl:8025"&&j.urls.m3_sink_host==="10.smtp-ctl.example.test"?"doc-ok":"wrong")' "$fxj")" 0
verdict "e2e_users: ... the document names the eight administrators, each with its own id, display name, state, second-step rule and code, and a password no user has" 0 "admins-ok" "$(node -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));const a=j.admins,u=j.users;const ids=new Set([...Object.values(a),...Object.values(u)].map(x=>x.id));const pw=new Set([...Object.values(a),...Object.values(u)].map(x=>x.password));const codes=Object.values(a).map(x=>x.enrolment_code).filter(Boolean);console.log(codes.length===5&&new Set(codes).size===5&&a.a.code==="live"&&a.late.code==="expired"&&a.nomfa.code==="none"&&a.att.code==="none"&&a.disabled.code==="none"&&a.att.mfa==="never"&&a.c1.mfa==="enrol"&&Object.keys(a).join()==="a,b,nomfa,disabled,c1,c2,late,att"&&a.a.id==="aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"&&a.a.email==="e2e-admin-a@example.test"&&a.a.display_name==="E2E Admin A"&&a.a.active&&a.a.mfa==="enrol"&&a.b.active&&a.b.mfa==="enrol"&&a.nomfa.active&&a.nomfa.mfa==="never"&&!a.disabled.active&&a.disabled.display_name==="E2E Admin Disabled"&&ids.size===13&&pw.size===13?"admins-ok":"wrong")' "$fxj")" 0
verdict "e2e_users: ... every user has its own id, its own password and the invite link GoTrue gave" 0 "distinct" "$(node -e 'const u=Object.values(JSON.parse(require("fs").readFileSync(process.argv[1],"utf8")).users);const d=(k)=>new Set(u.map(x=>x[k])).size===5;console.log(d("id")&&d("password")&&d("email")&&u.every(x=>x.invite_link.startsWith("https://auth.harness.test/auth/v1/verify?"))?"distinct":"wrong")' "$fxj")" 0
canary_doc="$(node -e 'process.stdout.write(JSON.parse(require("fs").readFileSync(process.argv[1],"utf8")).breakglassCanary||"")' "$fxj")"
verdict "e2e_users: ... the document holds the break-glass canary the stage minted ('bgcanary-' and 32 hexadecimal digits), which was masked before it was written" 0 "canary-doc" "$(printf '%s\n' "$canary_doc" | grep -qE '^bgcanary-[0-9a-f]{32}$' && grep -qxF "$canary_doc" "$T/us/masked.log" && echo canary-doc || echo wrong)" 0
verdict "e2e_users: ... the canary is on no command line (no docker call, no SQL), in none of the output, and is no login's password" 0 "nowhere" "$([ -n "$canary_doc" ] && ! grep -qF "$canary_doc" "$T/us/dc.log" && ! grep -qF "$canary_doc" "$T/us/sql.log" && ! printf '%s' "$out" | grep -qF "$canary_doc" && node -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));const pw=[...Object.values(j.users),...Object.values(j.admins)].map(x=>x.password);process.stdout.write(pw.includes(j.breakglassCanary)?"is-a-password":"nowhere")' "$fxj" || echo present)" 0
verdict "e2e_users: ... and the canary is minted once, before the first user" 0 "first" "$(u="$(printf '%s\n' "$out" | grep -n 'minted for the break-glass specs' | cut -d: -f1)"; a="$(printf '%s\n' "$out" | grep -n 'user a: invited' | cut -d: -f1)"; [ "$(printf '%s\n' "$u" | grep -c .)" = 1 ] && [ "$u" -lt "$a" ] && echo first || echo "canary $u user a $a")" 0
out="$(SC_ADMIN_FAIL=1 us_run e2e_users)"; rc=$?
verdict "e2e_users: an administrator that GoTrue refuses stops the stage before the fixtures are written" 1 "GoTrue refused to create the administrator a at POST /admin/users" "$out" "$rc"
out="$(SC_M3=f us_run e2e_users)"; rc=$?
verdict "e2e_users: an entitlement the platform never delivers" 1 "the platform did not deliver module 3's entitlement of the user a within 120 s" "$out" "$rc"
verdict "e2e_users: ... the log of the platform is printed first" 1 "LOG-MARKER of e2e-platform" "$out" "$rc"
out="$( W="$T/us"; rm -rf "$W"; mkdir -p "$W"; ( set -u; WORK="$W"; export WORK; . "$T/user-env.sh"; . "$HERE/stage.sh"; setsecrets; E2E_SERVICE=""; e2e_users ) 2>&1 )"; rc=$?
verdict "e2e_users: no service-role key (e2e_mint did not run)" 1 "the service-role key was not minted" "$out" "$rc"
out="$( W="$T/us"; rm -rf "$W"; mkdir -p "$W"; ( set -u; WORK="$W"; export WORK; . "$T/user-env.sh"; . "$HERE/stage.sh"; setsecrets; E2E_SERVICE="$(rnd 30)"; e2e_enforces_modes() { return 1; }; E2E_PW_a=pw-too-brief; e2e_users ) 2>&1 )"; rc=$?
verdict "e2e_users: a fixtures file that the writer refuses (a password under 16 characters)" 1 "the fixtures file could not be written" "$out" "$rc"
verdict "e2e_users: ... and the writer's own reason names the variable, not the value" 1 "E2E_PW_a: must be at least 16 characters" "$out" "$rc" "pw-too-brief"

# ── e2e_run_tests ──
cat > "$T/run-env.sh" <<'EOF'
die() { echo "DIE: $*"; exit 1; }
banner() { echo "BANNER [$1] $2"; }
STAGE=selftest
DC() {
  printf '%s\n' "$*" >> "$WORK/dc.log"
  case "$*" in
    *"playwright test --list"*)
      [ "${SC_LIST_FAIL:-0}" = 1 ] && { echo "Error: cannot load the config"; return 1; }
      echo "${SC_LISTTEXT-Listing tests:}"; [ -n "${SC_NOTOTAL:-}" ] || echo "Total: ${SC_TOTAL:-10} tests in 1 file"; return 0;;
    *"playwright test"*)
      if [ "${SC_NOARTIFACTS:-0}" != 1 ]; then
        mkdir -p "$WORK/e2e-artifacts/shots" "$WORK/e2e-artifacts/report"
        if [ -n "${SC_RREPORT:-}" ]; then rreport $SC_RREPORT > "$WORK/e2e-artifacts/results.json"; else report ${SC_REPORT:-10 0 0 0} > "$WORK/e2e-artifacts/results.json"; fi
        [ "${SC_NOSHOTS:-0}" = 1 ] || head -c 700 /dev/zero > "$WORK/e2e-artifacts/shots/smoke-root.png"
        [ -z "${SC_ARTIFACT_LEAK:-}" ] || printf '%s' "${!SC_ARTIFACT_LEAK}" > "$WORK/e2e-artifacts/report/index.html"
      fi
      echo "the run printed a line"; [ -z "${SC_RUN_LEAK:-}" ] || echo "and then ${!SC_RUN_LEAK}"
      return "${SC_RUN_RC:-0}";;
    "logs "*) echo "LOG-MARKER of ${@: -1}"; return 0;;
  esac
  return 0
}
EOF
rt_run() { # runs e2e_run_tests with the caller's SC_* variables
  W="$T/rt"; rm -rf "$W"; mkdir -p "$W"
  ( set -u; WORK="$W"; export WORK; . "$T/run-env.sh"; . "$HERE/stage.sh"; setsecrets; E2E_MIN_TESTS=10; E2E_MIN_SHOTS="${SC_MIN_SHOTS:-1}"
    e2e_run_tests; echo "RC: $?" ) 2>&1
}
out="$(rt_run)"; rc=$?
verdict "e2e_run_tests: ten listed, ten ran, a picture taken" 0 "check-report: OK" "$out" "$rc"
verdict "e2e_run_tests: ... the list is read first and its count is reported" 0 "10 test(s) are listed (floor 10)" "$out" "$rc"
verdict "e2e_run_tests: ... the artifacts were read before the verdict" 0 "no secret of this run's infrastructure is in any of them" "$out" "$rc"
verdict "e2e_run_tests: ... the pictures are counted at the end" 0 "1 screenshot(s) in the gallery (floor 1)" "$out" "$rc"
out="$(E2E_RUN_ARGS='--grep smoke' rt_run)"; rc=$?
verdict "e2e_run_tests: extra arguments reach Playwright (a dispatch can narrow a run)" 0 "args" "$(grep -q 'playwright test --grep smoke' "$T/rt/dc.log" && echo args || echo missing)" 0
out="$(SC_TOTAL=8 rt_run)"; rc=$?
verdict "e2e_run_tests: fewer specs listed than the floor" 1 "8 test(s) are listed, the floor of this scope is 10" "$out" "$rc"
out="$(SC_NOTOTAL=1 rt_run)"; rc=$?
verdict "e2e_run_tests: a list with no 'Total: N tests' line" 1 "the list of the specs has no 'Total: N tests' line" "$out" "$rc"
out="$(SC_LIST_FAIL=1 rt_run)"; rc=$?
verdict "e2e_run_tests: a config that does not load" 1 "the specs could not be listed inside the Playwright image" "$out" "$rc"
verdict "e2e_run_tests: ... what the list said is printed" 1 "Error: cannot load the config" "$out" "$rc"
out="$(SC_RUN_RC=1 SC_REPORT='9 1 0 0' rt_run)"; rc=$?
verdict "e2e_run_tests: a failed spec" 1 "the browser specs failed (exit 1)" "$out" "$rc"
verdict "e2e_run_tests: ... the run's own text is printed and the platform's log follows" 1 "LOG-MARKER of e2e-platform" "$out" "$rc"
out="$(SC_RUN_RC=1 SC_NOARTIFACTS=1 rt_run)"; rc=$?
verdict "e2e_run_tests: a run that failed before it wrote anything" 1 "failed (exit 1) before it wrote a single artifact" "$out" "$rc"
out="$(SC_RUN_LEAK=M2_TOKEN rt_run)"; rc=$?
verdict "e2e_run_tests: a secret in the run's own output is red and the output is not printed" 1 "a secret of this run appears in the browser run's own output (the text is not shown: it is public)" "$out" "$rc" "the run printed a line"
out="$(SC_RUN_LEAK=E2E_BG_CANARY rt_run)"; rc=$?
verdict "e2e_run_tests: the break-glass canary in the run's own output is red, says how many lines held it, and the output is not printed" 1 "the break-glass canary (the SMTP password of the account the specs revealed) appears in the browser run's own output: 1 line(s)" "$out" "$rc" "the run printed a line"
verdict "e2e_run_tests: ... it is asked first and by itself (the general scan, which only says that a secret of the run is there, was not the one that spoke)" 1 "appears in the browser run's own output: 1 line(s)" "$out" "$rc" "a secret of this run appears"
out="$(SC_ARTIFACT_LEAK=E2E_BG_CANARY rt_run)"; rc=$?
verdict "e2e_run_tests: the break-glass canary in an artifact is red even when the run passed (the upload must not hold it)" 1 "appears in the artifact report/index.html" "$out" "$rc"
out="$(SC_ARTIFACT_LEAK=E2E_SERVICE rt_run)"; rc=$?
verdict "e2e_run_tests: a secret in an artifact is red even when the run passed" 1 "appears in the artifact report/index.html" "$out" "$rc"
out="$(SC_REPORT='9 0 0 1' rt_run)"; rc=$?
verdict "e2e_run_tests: a skipped test in the report is red although the exit status was 0" 1 "were skipped: a test that cannot run FAILS, it never skips" "$out" "$rc"
out="$(SC_TOTAL=12 rt_run)"; rc=$?
verdict "e2e_run_tests: twelve listed and ten ran" 1 "12 test(s) were listed and 10 ran" "$out" "$rc"
verdict "e2e_run_tests: ... and the stage says the report does not prove the run" 1 "the browser run's own report does not prove the run" "$out" "$rc"
out="$(SC_NOSHOTS=1 rt_run)"; rc=$?
verdict "e2e_run_tests: no picture" 1 "0 screenshot(s)" "$out" "$rc"

# the REPEAT MODE of the stage (Phase 8, chunk A1b): H_E2E_REPEAT and H_E2E_GREP (the dispatch inputs e2e_repeat and e2e_grep) narrow the run to ONE test run n times with --retries=0 --workers=1
REPEAT_PAT='a verification job has no Pause'
rr_run() { H_E2E_REPEAT="${RR_N:-10}" H_E2E_GREP="${RR_GREP-$REPEAT_PAT}" SC_TOTAL="${SC_TOTAL:-1}" SC_RREPORT="${SC_RREPORT-10 0 0}" rt_run; }
out="$(rr_run)"; rc=$?
verdict "e2e_run_tests repeat: ten executions of the one test, every one at its first attempt, is green" 0 "check-report: OK" "$out" "$rc"
verdict "e2e_run_tests repeat: ... and prints the line the dispatch looks for" 0 "E2E-REPEAT: 10 of 10 executions passed (retries 0)" "$out" "$rc"
verdict "e2e_run_tests repeat: ... says it is the repeat mode, which test and how many times" 0 "REPEAT MODE: the one test that matches 'a verification job has no Pause', 10 executions" "$out" "$rc"
verdict "e2e_run_tests repeat: ... one listed test is below the suite's floor (10) and is green: the floor of the repeat is its own, n executions" 0 "1 test is listed for the pattern; the floor of the repeat is 10 executions" "$out" "$rc"
verdict "e2e_run_tests repeat: ... Playwright is asked for n executions, no retry, one worker and the pattern as ONE argument (the suite does not run)" 0 "asked" "$(grep -qxF "run --rm -T --no-deps e2e-runner node_modules/.bin/playwright test --repeat-each=10 --retries=0 --workers=1 --grep $REPEAT_PAT" "$T/rt/dc.log" && echo asked || echo "not asked: $(grep 'playwright test' "$T/rt/dc.log" | tail -1)")" 0
verdict "e2e_run_tests repeat: ... the LIST is narrowed by the same pattern (and carries no repeat: a count of the matching tests, not of the executions)" 0 "listed" "$(grep -qxF "run --rm -T --no-deps e2e-runner node_modules/.bin/playwright test --list --grep $REPEAT_PAT" "$T/rt/dc.log" && echo listed || echo "not listed: $(grep 'test --list' "$T/rt/dc.log" | tail -1)")" 0
out="$(SC_MIN_SHOTS=160 rr_run)"; rc=$?
verdict "e2e_run_tests repeat: the gallery floor of the whole suite (160) does not apply to one test" 0 "1 screenshot(s) in the gallery (floor 1)" "$out" "$rc"
out="$(SC_MIN_SHOTS=160 rt_run)"; rc=$?
verdict "e2e_run_tests repeat: CONTROL: the same gallery floor does apply when the repeat is not asked for" 1 "the floor is 160" "$out" "$rc"
out="$(SC_NOSHOTS=1 rr_run)"; rc=$?
verdict "e2e_run_tests repeat: a repeat that took no picture is red (the gallery of zero is not a gallery)" 1 "0 screenshot(s)" "$out" "$rc"
out="$(SC_RUN_RC=1 SC_RREPORT='9 1 0' rr_run)"; rc=$?
verdict "e2e_run_tests repeat: nine of ten passed (one failed): red, and the line says how many passed" 1 "E2E-REPEAT: 9 of 10 executions passed (retries 0)" "$out" "$rc"
verdict "e2e_run_tests repeat: ... for the failed execution" 1 "the browser specs failed (exit 1)" "$out" "$rc"
out="$(SC_RREPORT='9 0 1' rr_run)"; rc=$?
verdict "e2e_run_tests repeat: ten executions of which one passed only on a retry is red although the exit status was 0" 1 "E2E-REPEAT: 9 of 10 executions passed (retries 1)" "$out" "$rc"
verdict "e2e_run_tests repeat: ... and the stage says the report does not prove the repeat" 1 "the repeat run's own report does not prove it" "$out" "$rc"
out="$(SC_RREPORT='9 0 0' rr_run)"; rc=$?
verdict "e2e_run_tests repeat: only nine executions ran (n minus one) is red" 1 "only 9 test(s) ran, the floor is 10" "$out" "$rc"
out="$(SC_TOTAL=2 rr_run)"; rc=$?
verdict "e2e_run_tests repeat: a pattern that lists two tests is red (the repeat runs exactly one)" 1 "the pattern 'a verification job has no Pause' lists 2 test(s): the repeat mode runs exactly ONE test" "$out" "$rc"
out="$(SC_TOTAL=0 rr_run)"; rc=$?
verdict "e2e_run_tests repeat: a pattern that lists no test is red" 1 "lists 0 test(s)" "$out" "$rc"
out="$(RR_GREP= rr_run)"; rc=$?
verdict "e2e_run_tests repeat: a repeat with no pattern is refused (it would run the whole suite n times)" 1 "H_E2E_REPEAT is set and H_E2E_GREP is empty" "$out" "$rc"
for rn in 0 abc 51 010 1.5; do
  out="$(RR_N=$rn rr_run)"; rc=$?
  verdict "e2e_run_tests repeat: $rn executions is refused" 1 "H_E2E_REPEAT must be a whole number of executions from 1 to 50 (got '$rn')" "$out" "$rc"
done
out="$(RR_N=50 rr_run)"; rc=$?
verdict "e2e_run_tests repeat: CONTROL: fifty executions is the largest number that is not refused (the check is on the number, it got past it and failed at the report: ten were in the report)" 1 "E2E-REPEAT: 10 of 50 executions passed" "$out" "$rc"
for rg in 'smoke; touch x' '$(id)' 'a|b' 'it`s'; do
  out="$(RR_GREP="$rg" rr_run)"; rc=$?
  verdict "e2e_run_tests repeat: a pattern with characters a title never needs is refused: $rg" 1 "H_E2E_GREP may hold only letters, digits, spaces" "$out" "$rc"
done
out="$(E2E_RUN_ARGS='--retries=2' rr_run)"; rc=$?
verdict "e2e_run_tests repeat: extra Playwright arguments are refused (they could undo --retries=0)" 1 "E2E_RUN_ARGS must be empty in the repeat mode" "$out" "$rc"
out="$(H_E2E_GREP=smoke rt_run)"; rc=$?
verdict "e2e_run_tests repeat: a pattern with no repeat is ignored: the whole suite runs as before" 0 "10 test(s) are listed (floor 10)" "$out" "$rc" "REPEAT MODE"
verdict "e2e_run_tests repeat: ... Playwright is given neither --grep nor --repeat-each" 0 "whole-suite" "$(grep -qE -- '--grep|--repeat-each' "$T/rt/dc.log" && echo narrowed || echo whole-suite)" 0

# ── e2e_web ──
cat > "$T/web-env.sh" <<'EOF'
die() { echo "DIE: $*"; exit 1; }
banner() { echo "BANNER [$1] $2"; }
STAGE=selftest
node() { case "$*" in *process.versions*) echo "${SC_NODE_MAJOR-24}";; "--version") echo v24.0.0;; *"@playwright/test/package.json"*) echo "${SC_PW-$(e2e_image_version)}";; *) command node "$@";; esac; }
npm() {
  case "$1" in
    --version) echo 11.0.0;;
    ci) [ "${SC_CI_FAIL:-0}" = 1 ] && { echo "npm error code EUSAGE"; return 1; }; echo "added packages";;
    run) [ "${SC_BUILD_FAIL:-0}" = 1 ] && { echo "error TS2322: type error"; return 1; }
         mkdir -p dist/assets; [ "${SC_NOINDEX:-0}" = 1 ] || echo '<!doctype html>' > dist/index.html; [ "${SC_ONEFILE:-0}" = 1 ] || echo 'x' > dist/assets/index.js; echo built;;
  esac
}
EOF
web_run() {
  W="$T/web"; rm -rf "$W" "$T/pd"; mkdir -p "$W" "$T/pd/web"
  ( set -u; WORK="$W"; PLATFORM_DIR="$T/pd"; export WORK PLATFORM_DIR; . "$T/web-env.sh"; . "$HERE/stage.sh"; e2e_web ) 2>&1
}
want_pw="$( . "$HERE/stage.sh"; e2e_image_version )"
out="$(web_run)"; rc=$?
verdict "e2e_web: the app is built and the Playwright package is the image's version" 0 "@playwright/test $want_pw is the version of the pinned image; no browser was downloaded" "$out" "$rc"
verdict "e2e_web: ... the pinned version was read from the image line (a three-part version)" 0 "versioned" "$(printf '%s' "$want_pw" | grep -qE '^[0-9]+\.[0-9]+\.[0-9]+$' && echo versioned || echo "$want_pw")" 0
out="$(SC_NODE_MAJOR=22 web_run)"; rc=$?
verdict "e2e_web: a node older than web/package.json asks for" 1 "node 22 is too old: web/package.json asks for node 24 or later" "$out" "$rc"
out="$(SC_NODE_MAJOR= web_run)"; rc=$?
verdict "e2e_web: a node version that cannot be read" 1 "could not read the node version" "$out" "$rc"
out="$(SC_CI_FAIL=1 web_run)"; rc=$?
verdict "e2e_web: npm ci that fails" 1 "npm ci failed in web/" "$out" "$rc"
verdict "e2e_web: ... npm's own text is printed" 1 "npm error code EUSAGE" "$out" "$rc"
out="$(SC_BUILD_FAIL=1 web_run)"; rc=$?
verdict "e2e_web: a build that fails" 1 "npm run build failed in web/" "$out" "$rc"
out="$(SC_NOINDEX=1 web_run)"; rc=$?
verdict "e2e_web: a build that leaves no index.html" 1 "web/dist/index.html is missing or empty after the build" "$out" "$rc"
out="$(SC_ONEFILE=1 web_run)"; rc=$?
verdict "e2e_web: a dist of one file" 1 "web/dist holds 1 file(s) after the build" "$out" "$rc"
out="$(SC_PW=1.0.0 web_run)"; rc=$?
verdict "e2e_web: a Playwright package that is not the image's version" 1 "web/node_modules/@playwright/test is version '1.0.0' but the digest-pinned image carries the browsers of $want_pw" "$out" "$rc"

# ── e2e_platform ──
cat > "$T/plat-env.sh" <<'EOF'
die() { echo "DIE: $*"; exit 1; }
banner() { echo "BANNER [$1] $2"; }
STAGE=selftest
jobs_cid() { echo "cid-$1"; }
e2e_tls() { echo "tls-made"; }
docker() {
  case "${@: -1}" in
    cid-e2e-platform)
      printf 'PATH=/bin\nPLATFORM_GOTRUE_URL=http://gotrue:9999\nPLATFORM_IMPERSONATION_MINUTES=%s\nPLATFORM_ADMIN_MFA_FRESH_SECONDS=30\nPLATFORM_PUBLIC_BASE_URL=https://app.harness.test\nPLATFORM_GOTRUE_SERVICE_KEY=%s\nPLATFORM_ADMIN_ENROL_ATTEMPTS=%s\nPLATFORM_M3_ADMIN_TOKEN=m3admin\nPLATFORM_PUBLIC_SUPABASE_ANON_KEY=anon\n' "${SC_IMP:-2}" "${SC_SVC-svckey}" "${SC_ATT:-100}"
      [ "${SC_PL_NOM1:-0}" = 1 ] || printf 'PLATFORM_M1_OPERATOR_KEY=m1operator\n'
      [ "${SC_PL_NOM2:-0}" = 1 ] || printf 'PLATFORM_M2_ADMIN_TOKEN=m2admin\n'
      [ "${SC_PL_OLDDIAL:-0}" != 1 ] || printf 'PLATFORM_PUBLIC_SUPABASE''_URL=https://auth.harness.test/auth/v1\n'
      ;;
    *)
      if [ "${SC_NOGOTRUE_ENV:-0}" = 1 ]; then printf 'API_EXTERNAL_URL=http://gotrue:9999\nGOTRUE_SITE_URL=http://gotrue:9999\nGOTRUE_JWT_ISSUER=http://gotrue:9999/auth/v1\n'
      elif [ "${SC_NOURLPATH:-0}" = 1 ]; then printf 'PATH=/bin\nAPI_EXTERNAL_URL=https://auth.harness.test/auth/v1\nGOTRUE_API_EXTERNAL_URL=https://auth.harness.test/auth/v1\nGOTRUE_SITE_URL=https://app.harness.test\nGOTRUE_JWT_ISSUER=https://auth.harness.test/auth/v1\n'
      else
        printf 'PATH=/bin\nAPI_EXTERNAL_URL=https://auth.harness.test/auth/v1\nGOTRUE_API_EXTERNAL_URL=https://auth.harness.test/auth/v1\nGOTRUE_SITE_URL=https://app.harness.test\nGOTRUE_JWT_ISSUER=https://auth.harness.test/auth/v1\nGOTRUE_MAILER_URLPATHS_INVITE=/auth/v1/verify\nGOTRUE_MAILER_URLPATHS_RECOVERY=/auth/v1/verify\n'
        [ "${SC_NOSMTP:-0}" = 1 ] || printf 'GOTRUE_SMTP_HOST=e2e-mail\nGOTRUE_SMTP_PORT=1025\n'
        [ "${SC_NOMFA:-0}" = 1 ] || printf 'GOTRUE_MFA_TOTP_ENROLL_ENABLED=true\nGOTRUE_MFA_TOTP_VERIFY_ENABLED=true\n'
      fi;;
  esac
}
DC() {
  printf '%s\n' "$*" >> "$WORK/dc.log"
  case "$*" in
    "up -d --no-deps --wait --wait-timeout 240 e2e-platform") [ "${SC_PLAT_FAIL:-0}" = 1 ] && return 1; return 0;;
    "up -d --no-deps --wait --wait-timeout 120 e2e-edge") [ "${SC_EDGE_FAIL:-0}" = 1 ] && return 1; return 0;;
    "logs --no-color e2e-platform") [ "${SC_NOUNSUB:-0}" = 1 ] || echo '{"msg":"unsubscribe link configured","enabled":true}'; return 0;;
    "logs "*) echo "LOG-MARKER of ${@: -1}"; return 0;;
    "run --rm -T --no-deps -e NODE_TLS_REJECT_UNAUTHORIZED=0 --entrypoint node e2e-runner --input-type=module -e "*) [ "${SC_PREFLIGHT_RC:-0}" = 0 ] && { echo "preflight ok: stand-in"; return 0; }; echo "preflight: https://app.harness.test/session/login answered 503 (want 401 invalid_credentials): the platform did not reach GoTrue"; return 1;;
  esac
  return 0
}
EOF
pl_run() {
  W="$T/pl"; rm -rf "$W"; mkdir -p "$W"
  ( set -u; WORK="$W"; export WORK; . "$HERE/stage.sh"; . "$T/plat-env.sh"; e2e_platform; echo "RC: $?" ) 2>&1   # the stand-ins AFTER the stage: e2e_tls here is the stand-in's, not the real one
}
out="$(pl_run)"; rc=$?
verdict "e2e_platform: the certificate, the platform, the edge and the preflight" 0 "preflight ok: stand-in" "$out" "$rc"
verdict "e2e_platform: ... the certificate is made first" 0 "tls-made" "$out" "$rc"
verdict "e2e_platform: ... the preflight runs in the Playwright image with the self-signed chain ignored" 0 "-e NODE_TLS_REJECT_UNAUTHORIZED=0 --entrypoint node e2e-runner --input-type=module" "$(cat "$T/pl/dc.log")" 0
out="$(SC_PLAT_FAIL=1 pl_run)"; rc=$?
verdict "e2e_platform: a platform that does not become healthy" 1 "the platform instance did not become healthy" "$out" "$rc"
verdict "e2e_platform: ... its log is printed first" 1 "LOG-MARKER of e2e-platform" "$out" "$rc"
out="$(SC_NOUNSUB=1 pl_run)"; rc=$?
verdict "e2e_platform: a platform whose unsubscribe link is not configured" 1 "the platform did not log that its unsubscribe link is configured" "$out" "$rc"
out="$(SC_EDGE_FAIL=1 pl_run)"; rc=$?
verdict "e2e_platform: an edge that does not become healthy" 1 "the TLS edge (nginx) did not become healthy" "$out" "$rc"
verdict "e2e_platform: ... the edge's log is printed first" 1 "LOG-MARKER of e2e-edge" "$out" "$rc"
out="$(SC_NOGOTRUE_ENV=1 pl_run)"; rc=$?
verdict "e2e_platform: a GoTrue that kept the plain-http names" 1 "GoTrue's container does not have API_EXTERNAL_URL=https://auth.harness.test/auth/v1" "$out" "$rc"
out="$(SC_NOURLPATH=1 pl_run)"; rc=$?
verdict "e2e_platform: a GoTrue with the right external URL and no mailer URL path (the fault of the first runner run)" 1 "GoTrue's container does not have GOTRUE_MAILER_URLPATHS_INVITE=/auth/v1/verify" "$out" "$rc"
out="$(SC_PREFLIGHT_RC=1 pl_run)"; rc=$?
verdict "e2e_platform: a preflight that fails says which hop" 1 "preflight: https://app.harness.test/session/login answered 503 (want 401 invalid_credentials): the platform did not reach GoTrue" "$out" "$rc"
verdict "e2e_platform: ... and the edge's log follows" 1 "the preflight from the Playwright image failed" "$out" "$rc"
out="$(SC_NOSMTP=1 pl_run)"; rc=$?
verdict "e2e_platform: a GoTrue that still throws its mail away (no SMTP host reached it)" 1 "GoTrue's container does not have GOTRUE_SMTP_HOST=e2e-mail" "$out" "$rc"
out="$(SC_NOMFA=1 pl_run)"; rc=$?
verdict "e2e_platform: a GoTrue whose TOTP factor is not named on" 1 "GoTrue's container does not have GOTRUE_MFA_TOTP_ENROLL_ENABLED=true" "$out" "$rc"
out="$(SC_IMP=30 pl_run)"; rc=$?
verdict "e2e_platform: a platform whose impersonation window is the default 30 minutes (a spec could not wait for the expiry)" 1 "the platform's container does not have PLATFORM_IMPERSONATION_MINUTES=2" "$out" "$rc"
out="$(SC_ATT=5 pl_run)"; rc=$?
verdict "e2e_platform: a platform whose enrolment lock is the default five refused codes (the specs refuse many on purpose from one address, and the first five would shut the correct codes out)" 1 "the platform's container does not have PLATFORM_ADMIN_ENROL_ATTEMPTS=100" "$out" "$rc"
out="$(SC_PL_NOM1=1 pl_run)"; rc=$?
verdict "e2e_platform: a platform without module 1's operator key (the console's module 1 routes would answer 'not configured')" 1 "the platform's container has no value for PLATFORM_M1_OPERATOR_KEY" "$out" "$rc"
verdict "e2e_platform: ... and its refusal does not show the value" 1 "(the value is a secret of this run and is not shown)" "$out" "$rc" "m1operator"
out="$(SC_PL_NOM2=1 pl_run)"; rc=$?
verdict "e2e_platform: a platform without module 2's operator key" 1 "the platform's container has no value for PLATFORM_M2_ADMIN_TOKEN" "$out" "$rc"
out="$(SC_SVC= pl_run)"; rc=$?
verdict "e2e_platform: a platform whose service-role key is empty (it could not send an invite)" 1 "the platform's container has no value for PLATFORM_GOTRUE_SERVICE_KEY" "$out" "$rc"
verdict "e2e_platform: ... a refusal says the NAME of the dial and never its value (the values are secrets of the run)" 1 "(the value is a secret of this run and is not shown)" "$out" "$rc" "m2admin"
out="$(SC_PL_OLDDIAL=1 pl_run)"; rc=$?
verdict "e2e_platform: a platform that still carries the Phase 6 dial the browser needed" 1 "still carries PLATFORM_PUBLIC_SUPABASE""_URL, the Phase 6 dial the browser needed" "$out" "$rc"
verdict "e2e_platform: the preflight script is a valid ES module (top-level await, parsed by node)" 0 "parses" "$( . "$HERE/stage.sh"; printf '%s\n' "$E2E_PREFLIGHT" > "$T/preflight.mjs"; node --check "$T/preflight.mjs" 2>&1 && echo parses )" 0

# ── e2e_fail ──
out="$( ( set -u; WORK="$T"; . "$T/user-env.sh"; . "$HERE/stage.sh"; STAGE=e2e-example; e2e_fail m2 "module 2 broke" ) 2>&1 )"; rc=$?
verdict "e2e_fail: names the stage, prints the failing service's log, then dies with the message" 1 "the log of m2 (the last 80 lines; the stage is [e2e-example])" "$out" "$rc"
verdict "e2e_fail: ... the log itself" 1 "LOG-MARKER of m2" "$out" "$rc"
verdict "e2e_fail: ... and the message" 1 "DIE: module 2 broke" "$out" "$rc"

# ── e2e_not_checked ──
out="$( ( set -u; . "$HERE/stage.sh"; e2e_not_checked ) 2>&1 )"; rc=$?
verdict "e2e_not_checked: says it is one browser engine" 0 "ONE browser engine: Chromium" "$out" "$rc"
verdict "e2e_not_checked: ... a self-signed certificate and no real edge" 0 "SELF-SIGNED certificate" "$out" "$rc"
verdict "e2e_not_checked: ... GoTrue's mail goes to a sink over plain SMTP, never to a provider" 0 "GoTrue's mail goes to a Mailpit of its own (e2e-mail) over PLAIN SMTP" "$out" "$rc"
verdict "e2e_not_checked: ... the second step that is exercised is TOTP, the others are not" 0 "the one second step that is, is TOTP" "$out" "$rc"
verdict "e2e_not_checked: ... the console's fixtures are named: four administrators and two module 1 node rows that module 1 never reads" 0 "module 1 holds two node rows the stage wrote" "$out" "$rc"
verdict "e2e_not_checked: ... what the traces hold" 0 "the traces of a FAILED test hold the test users' passwords and tokens" "$out" "$rc"
verdict "e2e_not_checked: ends with one grep-able line" 0 "line-ok" "$(printf '%s\n' "$out" | tail -1 | grep -q '^NOT CHECKED: any browser but Chromium' && echo line-ok || echo LINE-MISSING)" 0

# ── consistency: the compose file ──
COMPOSE="$HARNESS/docker-compose.e2e.yml"; RUNSH="$HARNESS/run.sh"; NGINX="$HERE/nginx.conf"; GOTRUE_COMPOSE="$HARNESS/docker-compose.gotrue.yml"; STG="$HERE/stage.sh"
blk() { awk -v s="  $1:" '$0==s {p=1; next} p && /^  [a-z0-9]/ {p=0} p' "$COMPOSE"; }
nginx_img="$(sed -n 's/^    image: \(nginx:[A-Za-z0-9._-]*@sha256:[0-9a-f]\{64\}\)$/\1/p' "$COMPOSE")"
pw_img="$(sed -n 's#^    image: \(mcr.microsoft.com/playwright:v[0-9.]*-[a-z]*@sha256:[0-9a-f]\{64\}\)$#\1#p' "$COMPOSE")"
verdict "consistency: the nginx image is pinned name:tag@sha256:<64 hex>" 0 "pinned" "$([ -n "$nginx_img" ] && [ "$(printf '%s\n' "$nginx_img" | wc -l | tr -d ' ')" = 1 ] && echo pinned || echo "none or many")" 0
verdict "consistency: the Playwright image is pinned name:tag@sha256:<64 hex>" 0 "pinned" "$([ -n "$pw_img" ] && [ "$(printf '%s\n' "$pw_img" | wc -l | tr -d ' ')" = 1 ] && echo pinned || echo "none or many")" 0
verdict "consistency: those two and the mail sink's are the only three images the file names" 0 "three" "$([ "$(grep -cE '^[[:space:]]*image:' "$COMPOSE")" = 3 ] && echo three || echo "$(grep -cE '^[[:space:]]*image:' "$COMPOSE")")" 0
mail_img="$(sed -n 's/^    image: \(axllent\/mailpit:v[0-9.]*@sha256:[0-9a-f]\{64\}\)$/\1/p' "$COMPOSE")"
verdict "consistency: the mail sink's image is pinned name:tag@sha256:<64 hex>" 0 "pinned" "$([ -n "$mail_img" ] && [ "$(printf '%s\n' "$mail_img" | wc -l | tr -d ' ')" = 1 ] && echo pinned || echo "none or many")" 0
pkg_pw="$(node -e 'const p=require(process.argv[1]);process.stdout.write(p.devDependencies["@playwright/test"]||"")' "$ROOT/web/package.json")"
lock_pw="$(node -e 'const l=require(process.argv[1]);process.stdout.write((l.packages["node_modules/@playwright/test"]||{}).version||"")' "$ROOT/web/package-lock.json")"
lock_core="$(node -e 'const l=require(process.argv[1]);process.stdout.write((l.packages["node_modules/playwright-core"]||{}).version||"")' "$ROOT/web/package-lock.json")"
tag_pw="$(printf '%s' "$pw_img" | sed -n 's#^mcr.microsoft.com/playwright:v\([0-9.]*\)-.*#\1#p')"
verdict "consistency: web/package.json pins @playwright/test to an EXACT version (no range)" 0 "exact" "$(printf '%s\n' "$pkg_pw" | grep -qE '^[0-9]+\.[0-9]+\.[0-9]+$' && echo exact || echo "'$pkg_pw'")" 0
verdict "consistency: the image tag is the version of @playwright/test in web/package.json" 0 "same" "$([ -n "$tag_pw" ] && [ "$tag_pw" = "$pkg_pw" ] && echo same || echo "image $tag_pw, package $pkg_pw")" 0
verdict "consistency: the lockfile holds that very version of @playwright/test and of playwright-core" 0 "same" "$([ "$lock_pw" = "$pkg_pw" ] && [ "$lock_core" = "$pkg_pw" ] && echo same || echo "lock $lock_pw core $lock_core package $pkg_pw")" 0
verdict "consistency: @axe-core/playwright is pinned to an exact version too" 0 "exact" "$(node -e 'const p=require(process.argv[1]);process.stdout.write(/^[0-9]+\.[0-9]+\.[0-9]+$/.test(p.devDependencies["@axe-core/playwright"]||"")?"exact":"not exact")' "$ROOT/web/package.json")" 0
verdict "consistency: the Playwright version is not in dependencies (a test tool is a devDependency)" 0 "dev-only" "$(node -e 'const p=require(process.argv[1]);process.stdout.write(Object.keys(p.dependencies||{}).some(k=>/playwright|axe/.test(k))?"in dependencies":"dev-only")' "$ROOT/web/package.json")" 0
verdict "consistency: the compose file publishes no port" 0 "none" "$(grep -qE '^[[:space:]]*ports:' "$COMPOSE" && echo "a ports: key" || echo none)" 0
svcs="$(grep -E '^  [a-z0-9-]+:$' "$COMPOSE" | tr -d ' :' | tr '\n' ' ')"
verdict "consistency: the file touches exactly gotrue, e2e-mail, m3, smtp-sink, m1j, e2e-platform, e2e-edge and e2e-runner" 0 "eight" "$([ "$svcs" = "gotrue e2e-mail m3 smtp-sink m1j e2e-platform e2e-edge e2e-runner " ] && echo eight || echo "$svcs")" 0
verdict "consistency: the four services it ADDS are in the profile e2e (they cannot start by accident)" 0 "profiled" "$(n=0; for s in e2e-platform e2e-edge e2e-runner e2e-mail; do blk "$s" | grep -q '^    profiles: \[e2e\]$' && n=$((n+1)); done; [ "$n" = 4 ] && echo profiled || echo "$n of 4")" 0
verdict "consistency: the three added services are no-new-privileges, drop every capability and sit on the private network only" 0 "hardened" "$(n=0; for s in e2e-platform e2e-edge e2e-runner; do b="$(blk "$s")"; printf '%s\n' "$b" | grep -q 'no-new-privileges:true' && printf '%s\n' "$b" | grep -q 'cap_drop: \[ALL\]' && printf '%s\n' "$b" | grep -qE 'networks: \[private\]|^      private:' && n=$((n+1)); done; [ "$n" = 3 ] && echo hardened || echo "$n of 3")" 0
verdict "consistency: the platform and the edge have a read-only file system" 0 "read-only" "$(n=0; for s in e2e-platform e2e-edge; do blk "$s" | grep -q '^    read_only: true$' && n=$((n+1)); done; [ "$n" = 2 ] && echo read-only || echo "$n of 2")" 0
verdict "consistency: no service of the file sets a fault point or the build tag that arms it (the platform here is the production build)" 0 "none" "$(grep -vE '^[[:space:]]*#' "$COMPOSE" | grep -qiE 'faultpoint|GO_TAGS' && echo present || echo none)" 0
rv="$(blk e2e-runner | grep -oE '\$\{H_[A-Z0-9_]+' | sed 's/^\${//' | LC_ALL=C sort -u | tr '\n' ' ')"
verdict "consistency: the browser's container is given only the anon key and the run's own paths and ids (no JWT secret, service key, database or module credential)" 0 "clean" "$([ "$rv" = "H_E2E_ANON_KEY H_HOST_GID H_HOST_UID H_PLATFORM_DIR H_WORK " ] && echo clean || echo "$rv")" 0
verdict "consistency: the browser's container mounts the specs and the fixtures READ-ONLY and the artifacts read-write" 0 "mounts" "$(b="$(blk e2e-runner)"; printf '%s\n' "$b" | grep -q ':/work/web:ro$' && printf '%s\n' "$b" | grep -q ':/fixtures:ro$' && printf '%s\n' "$b" | grep -qE ':/artifacts$' && echo mounts || echo wrong)" 0
verdict "consistency: the platform mounts the built app read-only at the path PLATFORM_WEB_DIR names" 0 "web" "$(b="$(blk e2e-platform)"; printf '%s\n' "$b" | grep -q '^      PLATFORM_WEB_DIR: /web$' && printf '%s\n' "$b" | grep -q '/web/dist:/web:ro$' && echo web || echo wrong)" 0
verdict "consistency: the browser's container runs as the run's user and holds HOME in a tmpfs" 0 "user" "$(b="$(blk e2e-runner)"; printf '%s\n' "$b" | grep -q 'user: "${H_HOST_UID:?}:${H_HOST_GID:?}"' && printf '%s\n' "$b" | grep -q 'tmpfs: \[/tmp\]' && printf '%s\n' "$b" | grep -q '^      HOME: /tmp$' && echo user || echo wrong)" 0
verdict "consistency: Playwright's container is started with an init process and a shared memory of its own" 0 "init-shm" "$(b="$(blk e2e-runner)"; printf '%s\n' "$b" | grep -q '^    init: true$' && printf '%s\n' "$b" | grep -q '^    shm_size: 1gb$' && echo init-shm || echo wrong)" 0

# ── the names, written in four places ──
APP="https://app.harness.test"; AUTHB="https://auth.harness.test/auth/v1"
verdict "names: the stage's constants are the two hosts, the app origin and the GoTrue address" 0 "constants" "$( . "$STG"; [ "$E2E_APP_HOST" = app.harness.test ] && [ "$E2E_AUTH_HOST" = auth.harness.test ] && [ "$E2E_APP_URL" = "$APP" ] && [ "$E2E_AUTH_URL" = "$AUTHB" ] && [ "$E2E_ISSUER" = "$AUTHB" ] && echo constants || echo wrong)" 0
verdict "names: the compose file's two anchors are those addresses" 0 "anchors" "$([ "$(grep -c "^x-e2e-app: &e2e-app \"$APP\"\$" "$COMPOSE")" = 1 ] && [ "$(grep -c "^x-e2e-issuer: &e2e-issuer \"$AUTHB\"\$" "$COMPOSE")" = 1 ] && echo anchors || echo wrong)" 0
verdict "names: the edge answers to both names (aliases), and nginx.conf has a server for each" 0 "aliases" "$(blk e2e-edge | grep -q 'aliases: \[app.harness.test, auth.harness.test\]' && grep -q 'server_name app.harness.test;' "$NGINX" && grep -q 'server_name auth.harness.test;' "$NGINX" && echo aliases || echo wrong)" 0
verdict "names: nginx.conf hands the app name to the platform's service and port, and /auth/v1/ to GoTrue's (the port GoTrue's own compose file listens on)" 0 "upstreams" "$(gp="$(sed -n 's/^      GOTRUE_API_PORT: "\([0-9]*\)"$/\1/p' "$GOTRUE_COMPOSE")"; pp="$(blk e2e-platform | sed -n 's/^      PLATFORM_HTTP_ADDR: ":\([0-9]*\)"$/\1/p')"; grep -q "proxy_pass http://e2e-platform:$pp;" "$NGINX" && grep -q "location /auth/v1/ { proxy_pass http://gotrue:$gp/; }" "$NGINX" && echo upstreams || echo "gotrue $gp platform $pp")" 0
verdict "names: GoTrue is told its public address, its site and its issuer (the platform's names, by the anchors)" 0 "gotrue-names" "$(b="$(blk gotrue)"; printf '%s\n' "$b" | grep -q '^      API_EXTERNAL_URL: \*e2e-issuer$' && printf '%s\n' "$b" | grep -q '^      GOTRUE_SITE_URL: \*e2e-app$' && printf '%s\n' "$b" | grep -q '^      GOTRUE_JWT_ISSUER: \*e2e-issuer$' && echo gotrue-names || echo wrong)" 0
verdict "names: the platform is told the same issuer and the app's own address as its public address (GoTrue's address for the browser is a dial it no longer has)" 0 "platform-names" "$(b="$(blk e2e-platform)"; printf '%s\n' "$b" | grep -q '^      PLATFORM_JWT_ISSUER: \*e2e-issuer$' && printf '%s\n' "$b" | grep -q '^      PLATFORM_PUBLIC_BASE_URL: \*e2e-app$' && echo platform-names || echo wrong)" 0
verdict "names: the browser's container is given the same two addresses" 0 "runner-names" "$(b="$(blk e2e-runner)"; printf '%s\n' "$b" | grep -q '^      E2E_BASE_URL: \*e2e-app$' && printf '%s\n' "$b" | grep -q '^      E2E_GOTRUE_URL: \*e2e-issuer$' && echo runner-names || echo wrong)" 0
verdict "names: the platform's public address is https (a dial the platform refuses otherwise) and the stage's certificate names both hosts" 0 "https-sans" "$(grep -q '^x-e2e-app: &e2e-app "https://' "$COMPOSE" && grep -q 'subjectAltName=DNS:$E2E_APP_HOST,DNS:$E2E_AUTH_HOST' "$STG" && echo https-sans || echo wrong)" 0
verdict "names: the platform's JWT secret and audience are GoTrue's (one variable, one value; the audience GoTrue stamps)" 0 "same-secret" "$(ga="$(sed -n 's/^      GOTRUE_JWT_AUD: //p' "$GOTRUE_COMPOSE")"; grep -q '^      PLATFORM_JWT_SECRET: ${H_JWT_SECRET:?}$' "$COMPOSE" && grep -q '^      GOTRUE_JWT_SECRET: ${H_JWT_SECRET:?}$' "$GOTRUE_COMPOSE" && grep -q "^      PLATFORM_JWT_AUDIENCE: $ga\$" "$COMPOSE" && echo same-secret || echo "audience $ga")" 0
verdict "names: the unsubscribe secret is a variable of its own, never GoTrue's or module 1's" 0 "own" "$(grep -q '^      PLATFORM_UNSUBSCRIBE_SECRET: ${H_E2E_UNSUBSCRIBE_SECRET:?}$' "$COMPOSE" && ! grep -q 'PLATFORM_UNSUBSCRIBE_SECRET: ${H_JWT_SECRET\|PLATFORM_UNSUBSCRIBE_SECRET: ${H_JOBS' "$COMPOSE" && echo own || echo wrong)" 0
verdict "names: the sink alias module 3's accounts name is the one the compose file of the harness gives the sink, and the stage and the runner agree" 0 "alias" "$(grep -q 'aliases: \[smtp.gmail.com, 10.smtp-ctl.example.test\]' "$HARNESS/docker-compose.yml" && . "$STG" && [ "$E2E_M3_SINK_HOST" = 10.smtp-ctl.example.test ] && blk e2e-runner | grep -q '^      E2E_M3_SINK_HOST: 10.smtp-ctl.example.test$' && echo alias || echo wrong)" 0
verdict "names: the sink's control address is the one the stage writes into the fixtures and the runner is given, on the port the sink's compose file serves it on" 0 "sink" "$(blk e2e-runner | grep -q '^      E2E_SINK_URL: http://smtp-ctl:8025$' && grep -q 'E2E_SINK_URL="http://smtp-ctl:8025"' "$STG" && grep -q 'SINK_HTTP_ADDR: ":8025"' "$HARNESS/docker-compose.yml" && echo sink || echo wrong)" 0

# ── Phase 7 (chunk C13): the session, the console, GoTrue's mail and its second step, in the compose file ──
smtp_sink_img="$(awk '$0=="  smtp-sink:" {p=1; next} p && /^  [a-z0-9]/ {p=0} p' "$HARNESS/docker-compose.yml" | sed -n 's/^    image: //p')"
verdict "phase 7 mail sink: it is module 3's smtp-sink image to the digest (copied, so one pin), a service of its own in the profile e2e, on the private network, with no port, no volume and no health check (the image has no shell)" 0 "mail-sink" "$([ -n "$mail_img" ] && [ "$mail_img" = "$smtp_sink_img" ] && b="$(blk e2e-mail)" && printf '%s\n' "$b" | grep -q '^    profiles: \[e2e\]$' && printf '%s\n' "$b" | grep -q '^    networks: \[private\]$' && ! printf '%s\n' "$b" | grep -qE '^    (ports|volumes|healthcheck):' && printf '%s\n' "$b" | grep -q '^      MP_DISABLE_VERSION_CHECK: "true"$' && echo mail-sink || echo "mail [$mail_img] smtp-sink [$smtp_sink_img]")" 0
verdict "phase 7 mail sink: it is NOT module 3's smtp-sink (that one requires STARTTLS with a certificate of module 3's development CA, which GoTrue's SMTP client would refuse): this one sets none of the TLS variables" 0 "plain" "$(blk e2e-mail | grep -v '^[[:space:]]*#' | grep -qE 'MP_SMTP_(TLS|REQUIRE|AUTH)' && echo tls-set || echo plain)" 0
g7="$(blk gotrue)"
verdict "phase 7 gotrue: its SMTP host is the mail sink's service name, on Mailpit's SMTP port, with a minimum of one second between two mails to one user" 0 "smtp" "$(printf '%s\n' "$g7" | grep -q '^      GOTRUE_SMTP_HOST: e2e-mail$' && printf '%s\n' "$g7" | grep -q '^      GOTRUE_SMTP_PORT: "1025"$' && printf '%s\n' "$g7" | grep -q '^      GOTRUE_SMTP_MAX_FREQUENCY: 1s$' && grep -qE '^  e2e-mail:$' "$COMPOSE" && echo smtp || echo wrong)" 0
verdict "phase 7 gotrue: TOTP enrol and verify are named on explicitly, with the challenge-and-verify rate limit lifted" 0 "totp" "$(printf '%s\n' "$g7" | grep -q '^      GOTRUE_MFA_TOTP_ENROLL_ENABLED: "true"$' && printf '%s\n' "$g7" | grep -q '^      GOTRUE_MFA_TOTP_VERIFY_ENABLED: "true"$' && printf '%s\n' "$g7" | grep -q '^      GOTRUE_MFA_RATE_LIMIT_CHALLENGE_AND_VERIFY: "1000"$' && echo totp || echo wrong)" 0
verdict "phase 7 gotrue: the base file's empty SMTP host (the setting this overlay replaces) is still empty there, so every other scope keeps its no-op mailer" 0 "base-empty" "$(grep -q '^      GOTRUE_SMTP_HOST: ""$' "$GOTRUE_COMPOSE" && echo base-empty || echo changed)" 0
p7="$(blk e2e-platform)"
gp="$(sed -n 's/^      GOTRUE_API_PORT: "\([0-9]*\)"$/\1/p' "$GOTRUE_COMPOSE")"
verdict "phase 7 platform: GoTrue's address is its ROOT on the private network, at the port GoTrue's own file listens on (the path of a hosted project is a gateway's, and there is none here)" 0 "root" "$([ -n "$gp" ] && printf '%s\n' "$p7" | grep -q "^      PLATFORM_GOTRUE_URL: http://gotrue:$gp\$" && echo root || echo "port [$gp]")" 0
verdict "phase 7 platform: the service-role key is the env file's, the anon key is kept, module 2's operator key is the env file's plaintext key" 0 "keys" "$(printf '%s\n' "$p7" | grep -q '^      PLATFORM_GOTRUE_SERVICE_KEY: ${H_E2E_SERVICE_KEY:?}$' && printf '%s\n' "$p7" | grep -q '^      PLATFORM_PUBLIC_SUPABASE_ANON_KEY: ${H_E2E_ANON_KEY:?}$' && printf '%s\n' "$p7" | grep -q '^      PLATFORM_M2_ADMIN_TOKEN: ${H_M2_ADMIN_KEY:?}$' && printf '%s\n' "$p7" | grep -q '^      PLATFORM_M3_ADMIN_TOKEN: ${H_M3_ADMIN_KEY:?}$' && echo keys || echo wrong)" 0
verdict "phase 7 platform: an impersonation window of 2 minutes (a spec can wait for the expiry) and an MFA freshness of 30 seconds (the dial's own minimum: a spec waits 35 seconds to be stale)" 0 "short" "$(printf '%s\n' "$p7" | grep -q '^      PLATFORM_IMPERSONATION_MINUTES: "2"$' && printf '%s\n' "$p7" | grep -q '^      PLATFORM_ADMIN_MFA_FRESH_SECONDS: "30"$' && echo short || echo wrong)" 0
verdict "phase 7 platform: the session lifetime and the stuck-job age keep their defaults (no line sets them)" 0 "defaults" "$(printf '%s\n' "$p7" | grep -qE '^      PLATFORM_(SESSION_MAX_DAYS|STUCK_JOB_MINUTES):' && echo set || echo defaults)" 0
verdict "phase 7 platform: the browser's GoTrue address, a dial Phase 6 gave it and Phase 7 removed, is set nowhere in the file (the browser holds no address and no key of GoTrue)" 0 "gone" "$(n="PLATFORM_PUBLIC_SUPABASE""_URL"; grep -q "$n" "$COMPOSE" && echo present || echo gone)" 0
keyhits() { local f="$1" k="$2" hits="" sv; for sv in gotrue e2e-mail m3 smtp-sink m1j e2e-platform e2e-edge e2e-runner; do awk -v s="  $sv:" '$0==s {p=1; next} p && /^  [a-z0-9]/ {p=0} p' "$f" | grep -v '^[[:space:]]*#' | grep -q "$k" && hits="$hits $sv"; done; printf '%s' "$hits"; }
verdict "phase 7 keys: the service-role key and module 2's operator key are given to the PLATFORM and to no other service of this file (comments are not read)" 0 "platform-only" "$(for k in H_E2E_SERVICE_KEY H_M2_ADMIN_KEY; do h="$(keyhits "$COMPOSE" "$k")"; [ "$h" = " e2e-platform" ] || { echo "$k is in:$h"; exit 0; }; done; echo platform-only)" 0
sed '/^      E2E_BASE_URL: \*e2e-app$/a\      LEAKED: ${H_M2_ADMIN_KEY:?}' "$COMPOSE" > "$T/compose-leak.yml"
verdict "phase 7 keys: CONTROL: the same check, run on a copy of the file with module 2's key added to the runner's environment, names the runner" 0 "caught" "$([ "$(keyhits "$T/compose-leak.yml" H_M2_ADMIN_KEY)" = " e2e-platform e2e-runner" ] && echo caught || echo "$(keyhits "$T/compose-leak.yml" H_M2_ADMIN_KEY)")" 0
verdict "phase 7 keys: the browser's container is given the mail sink's API address and neither of those keys, nor module 3's operator key" 0 "runner" "$(b="$(blk e2e-runner | grep -v '^[[:space:]]*#')"; printf '%s\n' "$b" | grep -q '^      E2E_MAIL_URL: http://e2e-mail:8025[[:space:]]' && ! printf '%s\n' "$b" | grep -qE 'H_E2E_SERVICE_KEY|H_M2_ADMIN_KEY|H_M3_ADMIN_KEY|H_JWT_SECRET' && echo runner || echo wrong)" 0
verdict "phase 7 m3: module 3 gets ADMIN_BREAK_GLASS=enabled from this file and from no other (the route is off by default; this file is read only under the scope e2e), and nothing else of module 3's environment is touched here" 0 "break-glass" "$(b="$(blk m3 | grep -v '^[[:space:]]*#')"; [ "$(printf '%s\n' "$b" | grep -c '^      [A-Z_0-9]*:')" = 1 ] && printf '%s\n' "$b" | grep -q '^      ADMIN_BREAK_GLASS: enabled$' && [ "$(grep -l 'ADMIN_BREAK_GLASS' "$HARNESS"/docker-compose*.yml | wc -l | tr -d ' ')" = 1 ] && echo break-glass || echo wrong)" 0
verdict "phase 7 m3: CONTROL: the base file's module 3 does not set it (so every other scope runs with the route off)" 0 "off" "$(awk '$0=="  m3:" {p=1; next} p && /^  [a-z0-9]/ {p=0} p' "$HARNESS/docker-compose.yml" | grep -q 'ADMIN_BREAK_GLASS' && echo on || echo off)" 0
verdict "phase 7 m2: the m2worker overlay, which the scope merges, mounts module 2's admin API with the hash of the key the platform is given (H_M2_ADMIN_KEY_HASH beside H_M2_ADMIN_KEY)" 0 "mounted" "$(grep -q '^      ADMIN_API_KEY_HASHES: ${H_M2_ADMIN_KEY_HASH:?}$' "$HARNESS/docker-compose.m2worker.yml" && grep -q 'echo "H_M2_ADMIN_KEY=' "$HARNESS/m2worker/stage.sh" && grep -q 'echo "H_M2_ADMIN_KEY_HASH=' "$HARNESS/m2worker/stage.sh" && echo mounted || echo wrong)" 0

# ── Phase 7: what the stage does with them, in order ──
sr="$(sed -n '/^e2e_scope_run() {/,/^}/p' "$STG" | grep -E '^  (e2e_[a-z_0-9]+|gotrue_stage)$' | sed 's/^  //' | tr '\n' ' ')"
verdict "phase 7 stage: the scope runs the web build, GoTrue, its mail sink, module 1, module 1's nodes, modules 2 and 3, the platform, the users (the administrators with them), the browser, the leak scan and the exposure check, in that order" 0 "order" "$([ "$sr" = "e2e_web gotrue_stage e2e_mail e2e_m1 e2e_m1_nodes e2e_m2 e2e_m3 e2e_platform e2e_users e2e_run_tests e2e_secret_leak e2e_exposure e2e_not_checked " ] && echo order || echo "$sr")" 0
verdict "phase 7 stage: e2e_users makes the administrators after the module 3 delivery and before it writes the fixtures" 0 "between" "$(b="$(sed -n '/^e2e_users() {/,/^}/p' "$STG")"; m="$(printf '%s\n' "$b" | grep -n "delivered and observed active" | cut -d: -f1)"; a="$(printf '%s\n' "$b" | grep -n '^  e2e_admins$' | cut -d: -f1)"; f="$(printf '%s\n' "$b" | grep -n 'fixtures.mjs' | head -1 | cut -d: -f1)"; [ -n "$m" ] && [ "$m" -lt "$a" ] && [ "$a" -lt "$f" ] && echo between || echo "m3 $m admins $a fixtures $f")" 0
verdict "phase 7 stage: the mail sink is among the services whose logs are read for secrets and whose ports are checked, and its image is pulled with the other two" 0 "listed" "$( . "$STG"; printf ' %s ' "${E2E_SERVICES[@]}" | grep -q ' e2e-mail ' && sed -n '/^e2e_pull() {/,/^}/p' "$STG" | grep -q 'DC pull e2e-edge e2e-runner e2e-mail' && echo listed || echo missing)" 0
verdict "phase 8 stage: the eight administrators, their names, states, second-step rules and code rows (one disabled, three that never enrol, eight distinct display names, four live codes, one expired, three with none)" 0 "cast" "$( . "$STG"; names=""; dis=0; nev=0; for t in "${E2E_ADMIN_TAGS[@]}"; do names="$names|$(e2e_admin_name "$t")"; [ "$(e2e_admin_state "$t")" = disabled ] && dis=$((dis+1)); [ "$(e2e_admin_mfa "$t")" = never ] && nev=$((nev+1)); done; [ "${E2E_ADMIN_TAGS[*]}" = "a b nomfa disabled c1 c2 late att" ] && [ "$dis" = 1 ] && [ "$nev" = 3 ] && [ "$(printf '%s' "$names" | tr '|' '\n' | grep -c .)" = 8 ] && [ "$(printf '%s' "$names" | tr '|' '\n' | sort -u | grep -c .)" = 8 ] && [ "$(e2e_admin_state disabled)" = disabled ] && [ "$(e2e_admin_mfa nomfa)" = never ] && [ "$(e2e_admin_mfa late)" = never ] && [ "$(e2e_admin_mfa att)" = never ] && [ "$(e2e_admin_mfa c1)" = enrol ] && [ "$(e2e_admin_code a)$(e2e_admin_code b)$(e2e_admin_code c1)$(e2e_admin_code c2)" = livelivelivelive ] && [ "$(e2e_admin_code late)" = expired ] && [ "$(e2e_admin_code nomfa)$(e2e_admin_code disabled)$(e2e_admin_code att)" = nonenonenone ] && echo cast || echo "dis $dis never $nev $names")" 0
verdict "phase 7 stage: no helper of the stage creates a TOTP factor or writes the factor table (the specs enrol through the screens)" 0 "none" "$(sed -n '/^e2e_admin() {/,/^}/p;/^e2e_admins() {/,/^}/p' "$STG" | grep -v '^[[:space:]]*#' | grep -qiE '/factors|mfa_factors|mfa_challenges' && echo present || echo none)" 0
pf="$( . "$STG"; printf '%s\n' "$E2E_PREFLIGHT" )"
verdict "phase 7 preflight: it proves the platform's own sign-in route reaches GoTrue (a wrong password answered 401 invalid_credentials), that /config.json hands the browser no key and that the policy is exactly connect-src 'self'" 0 "hops" "$(printf '%s\n' "$pf" | grep -q '/session/login' && printf '%s\n' "$pf" | grep -q 'invalid_credentials' && printf '%s\n' "$pf" | grep -q 'cfg.includes(anon)' && printf '%s\n' "$pf" | grep -q 'connect !== "connect-src \\x27self\\x27"' && echo hops || echo wrong)" 0
verdict "phase 7 preflight: it reads the mail sink's API as the runner will (E2E_MAIL_URL, a Mailpit message list), and no longer asks /config.json for the GoTrue address" 0 "mail-read" "$(printf '%s\n' "$pf" | grep -q 'mail + "/api/v1/messages' && printf '%s\n' "$pf" | grep -q 'process.env.E2E_MAIL_URL' && ! printf '%s\n' "$pf" | grep -q 'c.supabase_url' && echo mail-read || echo wrong)" 0

# ── Phase 7: the support files of the specs, and the install function the node fixture reads ──
P7SPECS="$ROOT/web/e2e"; P7SUP="$P7SPECS/support"
verdict "phase 7 support: totp.ts, admin.ts, audit.ts, mail.ts and the unit tests of the pure parts (totp.test.ts, mail.test.ts) exist" 0 "present" "$(for f in totp.ts totp.test.ts admin.ts audit.ts mail.ts mail.test.ts; do [ -s "$P7SUP/$f" ] || { echo "missing $f"; exit 0; }; done; echo present)" 0
verdict "phase 7 support: the unit tests of the helpers run with the app's tests (vite.config.ts includes e2e/support/**/*.test.ts) and not the browser specs" 0 "included" "$(grep -q "include: \['src/\*\*/\*.test.{ts,tsx}', 'e2e/support/\*\*/\*.test.ts'\]" "$ROOT/web/vite.config.ts" && echo included || echo wrong)" 0
verdict "phase 7 support: the TOTP tests carry the RFC 6238 vectors (the first and the last of appendix B) and the paired controls" 0 "vectors" "$(grep -q "\[59, '94287082'\]" "$P7SUP/totp.test.ts" && grep -q "\[20000000000, '65353130'\]" "$P7SUP/totp.test.ts" && [ "$(grep -c 'CONTROL' "$P7SUP/totp.test.ts")" -ge 4 ] && echo vectors || echo wrong)" 0
verdict "phase 7 support: admin.ts gives the specs signInAs, enrolMfa, signInWithMfa, freshCode, adminToken and api" 0 "exports" "$(for e in 'export async function signInAs' 'export async function enrolMfa' 'export async function signInWithMfa' "export { freshCode } from './totp.ts'" 'export async function adminToken' 'export function api('; do grep -qF -- "$e" "$P7SUP/admin.ts" || { echo "missing: $e"; exit 0; }; done; echo exports)" 0
verdict "phase 7 support: every code admin.ts types or sends comes from freshCode (the replay guard): no helper calls totpAt or codeForStep itself" 0 "guarded" "$(grep -qE 'totpAt|codeForStep|hotp\(' "$P7SUP/admin.ts" && echo bypass || echo guarded)" 0
verdict "phase 7 support: audit.ts reads the log through the admin API as an admin of the cast and gives auditRows, auditMark, expectAudit and expectNoAudit" 0 "audit" "$(for e in 'export async function auditRows' 'export async function auditMark' 'export async function expectAudit' 'export async function expectNoAudit' "'/v1/admin/audit'" 'adminToken(request, AUDITOR)'; do grep -qF -- "$e" "$P7SUP/audit.ts" || { echo "missing: $e"; exit 0; }; done; echo audit)" 0
verdict "phase 7 support: mail.ts reads the mail sink through E2E_MAIL_URL and gives actionLink, waitForMail, mailCount and linkOf" 0 "mail" "$(for e in "need('E2E_MAIL_URL')" 'export async function actionLink' 'export async function waitForMail' 'export async function mailCount' 'export function linkOf'; do grep -qF -- "$e" "$P7SUP/mail.ts" || { echo "missing: $e"; exit 0; }; done; echo mail)" 0
verdict "phase 7 support: the new helpers print nothing (no console.log: a password, a token, a secret or a link must not reach the run's output)" 0 "quiet" "$(grep -lE 'console\.(log|error|warn|info)' "$P7SUP/totp.ts" "$P7SUP/admin.ts" "$P7SUP/audit.ts" "$P7SUP/mail.ts" | head -1 | grep . || echo quiet)" 0
verdict "phase 7 support: the README says how to use the administrators, the second step, the audit log and the mail" 0 "readme" "$(for e in '## The administrators' '## The second step' '## The audit log' '## GoTrue.s mail'; do grep -qE -- "^$e" "$P7SPECS/README.md" || { echo "missing heading: $e"; exit 0; }; done; echo readme)" 0
verdict "phase 7 install: the function the node fixture reads, platform.m1_nodes(), is declared by the install step with the two columns the stage filters on (node_id, status) and reads the three tables the fixture writes" 0 "function" "$(f="$ROOT/db/install/postmodule1.sql"; [ -s "$f" ] && grep -q 'FUNCTION platform.m1_nodes()' "$f" && r="$(sed -n '/FUNCTION platform.m1_nodes()/,/^)/p' "$f")" && printf '%s\n' "$r" | grep -qE '^[[:space:]]+node_id[[:space:]]+text' && printf '%s\n' "$r" | grep -qE '^[[:space:]]+status[[:space:]]+text' && grep -q 'FROM verify.nodes n' "$f" && grep -q 'FROM verify.node_audits' "$f" && grep -q 'FROM verify.node_warmup' "$f" && echo function || echo "function or columns missing in db/install/postmodule1.sql")" 0

# ── GoTrue's variables: the names its image reads, and the link they make (the fault of the first runner run) ──
gblk="$(blk gotrue)"
verdict "gotrue overlay: every variable set on GoTrue is GOTRUE_-prefixed or the one bare name GoTrue's own source names as an alternative (API_EXTERNAL_URL)" 0 "names-ok" "$(bad=""; got=0; for n in $(printf '%s\n' "$gblk" | grep -oE '^      [A-Z0-9_]+' | tr -d ' '); do got=$((got+1)); case "$n" in GOTRUE_*|API_EXTERNAL_URL) ;; *) bad="$bad $n";; esac; done; [ "$got" -ge 8 ] && [ -z "$bad" ] && echo names-ok || echo "read $got, not read by GoTrue:$bad")" 0
verdict "gotrue overlay: CONTROL: a bare name that GoTrue does not read would be named (the check can fail)" 0 "caught" "$(bad=""; for n in SITE_URL API_EXTERNAL_URL MAILER_URLPATHS_INVITE; do case "$n" in GOTRUE_*|API_EXTERNAL_URL) ;; *) bad="$bad $n";; esac; done; [ "$bad" = " SITE_URL MAILER_URLPATHS_INVITE" ] && echo caught || echo "$bad")" 0
verdict "gotrue overlay: the external URL is set under both of its names, to the issuer anchor" 0 "both" "$(printf '%s\n' "$gblk" | grep -q '^      API_EXTERNAL_URL: \*e2e-issuer$' && printf '%s\n' "$gblk" | grep -q '^      GOTRUE_API_EXTERNAL_URL: \*e2e-issuer$' && echo both || echo wrong)" 0
verdict "gotrue overlay: the four mailer URL paths are the one verify-path anchor" 0 "four" "$(n=0; for k in INVITE CONFIRMATION RECOVERY EMAIL_CHANGE; do printf '%s\n' "$gblk" | grep -q "^      GOTRUE_MAILER_URLPATHS_$k: \*e2e-verify\$" && n=$((n+1)); done; [ "$n" = 4 ] && echo four || echo "$n of 4")" 0
resolve() { MSYS_NO_PATHCONV=1 node -e 'process.stdout.write(new URL(process.argv[1], process.argv[2]).href)' "$1" "$2"; }   # RFC 3986 resolution: what Go's URL.ResolveReference does in GoTrue's templatemailer
ext="$(sed -n 's/^x-e2e-issuer: &e2e-issuer "\(.*\)"$/\1/p' "$COMPOSE")"
vp="$(sed -n 's/^x-e2e-verify: &e2e-verify "\([^"]*\)".*$/\1/p' "$COMPOSE")"
verdict "gotrue overlay: the link's prefix (the mailer path resolved against the external URL, as GoTrue does) is the issuer plus /verify" 0 "ok" "$([ -n "$ext" ] && [ -n "$vp" ] && [ "$(resolve "$vp" "$ext")" = "$ext/verify" ] && echo ok || echo "ext [$ext] path [$vp] gives [$(resolve "$vp" "$ext")]")" 0
verdict "gotrue overlay: CONTROL: GoTrue's default mailer path /verify, resolved the same way, LOSES the /auth/v1 (the link of the first runner run), so this check can fail" 0 "lost" "$([ "$(resolve /verify "$ext")" = "https://auth.harness.test/verify" ] && [ "$(resolve /verify "$ext")" != "$ext/verify" ] && echo lost || echo "$(resolve /verify "$ext")")" 0
verdict "gotrue overlay: the stage's verify path is the compose file's, and the stage checks the running container for the variables that make the link" 0 "checked" "$( . "$STG"; [ "$E2E_VERIFY_PATH" = "$vp" ] && b="$(sed -n '/^e2e_platform() {/,/^}/p' "$STG")" && printf '%s\n' "$b" | grep -q 'GOTRUE_MAILER_URLPATHS_INVITE=\$E2E_VERIFY_PATH' && printf '%s\n' "$b" | grep -q 'GOTRUE_API_EXTERNAL_URL=\$E2E_ISSUER' && echo checked || echo wrong)" 0
verdict "gotrue overlay: the app origin, and what is under it, is on the redirect allow list besides GoTrue's own site URL" 0 "allowed" "$(printf '%s\n' "$gblk" | grep -qF '      GOTRUE_URI_ALLOW_LIST: "https://app.harness.test,https://app.harness.test/**"' && echo allowed || echo wrong)" 0
verdict "smtp-sink overlay: Mailpit is told not to look for a newer version (the name v1.33.1 reads), so nothing in the logs depends on api.github.com" 0 "quiet" "$(blk smtp-sink | grep -q '^      MP_DISABLE_VERSION_CHECK: "true"$' && echo quiet || echo wrong)" 0
verdict "nginx.conf: /auth/v1/ is taken off before GoTrue sees the request, and the query (the invite token) is kept: the trailing slash of proxy_pass, no rewrite that drops it" 0 "strip" "$(grep -q 'location /auth/v1/ { proxy_pass http://gotrue:9999/; }' "$NGINX" && ! grep -qE 'rewrite |proxy_pass .*\$' "$NGINX" && echo strip || echo wrong)" 0

# ── the platform's dials against the Go code that reads them ──
gonames="$(for f in "$ROOT"/internal/config/*.go; do case "$f" in *_test.go) ;; *) cat "$f";; esac; done | grep -oE '"PLATFORM_[A-Z0-9_]+"' | tr -d '"' | sort -u)"
mynames="$(blk e2e-platform | grep -oE '^      PLATFORM_[A-Z0-9_]+' | tr -d ' ' | sort -u)"
verdict "dials: the Go code names at least thirty PLATFORM_ dials (the instrument matched something)" 0 "found" "$([ "$(printf '%s\n' "$gonames" | wc -l | tr -d ' ')" -ge 30 ] && echo found || echo "$(printf '%s\n' "$gonames" | wc -l | tr -d ' ')")" 0
verdict "dials: every PLATFORM_ variable of e2e-platform is a dial internal/config reads (a renamed or misspelt dial is red)" 0 "all-known" "$(miss=""; for n in $mynames; do printf '%s\n' "$gonames" | grep -qx "$n" || miss="$miss $n"; done; [ -z "$miss" ] && echo all-known || echo "unknown to the Go code:$miss")" 0
verdict "dials: the dials of the web app and of the session (Phase 6 chunk A2, Phase 7 chunk C1) are among them, and the Go code reads each" 0 "web-dials" "$(for n in PLATFORM_WEB_DIR PLATFORM_GOTRUE_URL PLATFORM_GOTRUE_SERVICE_KEY PLATFORM_PUBLIC_SUPABASE_ANON_KEY; do printf '%s\n' "$mynames" | grep -qx "$n" && printf '%s\n' "$gonames" | grep -qx "$n" || { echo "missing $n"; exit 0; }; done; echo web-dials)" 0
verdict "dials: the dials of the admin console (Phase 7: the impersonation window, the MFA freshness, module 2's operator key) are among them, and the Go code reads each" 0 "console-dials" "$(for n in PLATFORM_IMPERSONATION_MINUTES PLATFORM_ADMIN_MFA_FRESH_SECONDS PLATFORM_M2_ADMIN_TOKEN; do printf '%s\n' "$mynames" | grep -qx "$n" && printf '%s\n' "$gonames" | grep -qx "$n" || { echo "missing $n"; exit 0; }; done; echo console-dials)" 0
verdict "dials: the dial of Phase 6 that gave the browser GoTrue's address is neither set by the file nor read by the Go code any more (internal/config/removed.go alone may still name it, to warn an operator who keeps it)" 0 "removed" "$(n="PLATFORM_PUBLIC_SUPABASE""_URL"; live="$(for f in "$ROOT"/internal/config/*.go; do case "$f" in *_test.go|*/removed.go) ;; *) cat "$f";; esac; done | grep -oE '"PLATFORM_[A-Z0-9_]+"' | tr -d '"' | sort -u)"; if printf '%s\n' "$mynames" | grep -qx "$n"; then echo "still set"; elif printf '%s\n' "$live" | grep -qx "$n"; then echo "still read by internal/config"; else echo removed; fi)" 0
verdict "dials: the dials that make a send job confirmable and the engine run are set" 0 "needed" "$(for n in PLATFORM_JOB_ENGINE_ENABLED PLATFORM_UNSUBSCRIBE_SECRET PLATFORM_PUBLIC_BASE_URL PLATFORM_JWT_SECRET PLATFORM_JWT_ISSUER PLATFORM_JWT_AUDIENCE PLATFORM_M1_URL PLATFORM_M1_KEY_SECRET PLATFORM_M2_URL PLATFORM_M2_SERVICE_TOKEN PLATFORM_M3_URL PLATFORM_M3_SERVICE_TOKEN PLATFORM_M3_ADMIN_TOKEN PLATFORM_M2_ADMIN_TOKEN PLATFORM_DATABASE_URL; do printf '%s\n' "$mynames" | grep -qx "$n" || { echo "missing $n"; exit 0; }; done; echo needed)" 0
verdict "dials: the engine is ON and no fault point is armed" 0 "engine-on" "$(blk e2e-platform | grep -q '^      PLATFORM_JOB_ENGINE_ENABLED: "true"$' && ! blk e2e-platform | grep -q 'FAULTPOINT' && echo engine-on || echo wrong)" 0
missing=""
for v in $(grep -o '\${H_[A-Z0-9_]*' "$COMPOSE" | sed 's/^\${//' | sort -u); do
  grep -q "^$v=" "$RUNSH" || grep -q "echo \"$v=" "$STG" "$HARNESS/gotrue/stage.sh" "$HARNESS/jobs/stage.sh" "$HARNESS/m2worker/stage.sh" || missing="$missing $v"
done
verdict "dials: every H_ variable the compose file needs is written by run.sh or by a stage's mint (H_E2E_UNSUBSCRIBE_SECRET, H_E2E_ANON_KEY and H_E2E_SERVICE_KEY by e2e_mint)" 0 "written" "$([ -z "$missing" ] && echo written || echo "nobody writes:$missing")" 0
verdict "dials: e2e_mint writes exactly the three e2e variables (the unsubscribe secret, the anon key, the service-role key)" 0 "three" "$([ "$(sed -n '/^e2e_mint() {/,/^}/p' "$STG" | grep -o 'echo "H_E2E_[A-Z_]*=' | wc -l | tr -d ' ')" = 3 ] && echo three || echo wrong)" 0

# ── the TLS edge's configuration ──
verdict "nginx.conf: no access log (a request line holds an invite or an unsubscribe token), logs to stderr, every write path under /tmp" 0 "quiet" "$(grep -q '^  access_log off;$' "$NGINX" && grep -q '^error_log /dev/stderr' "$NGINX" && [ "$(grep -cE '^  (client_body|proxy|fastcgi|uwsgi|scgi)_temp_path /tmp/' "$NGINX")" = 5 ] && grep -q '^pid /tmp/nginx.pid;$' "$NGINX" && echo quiet || echo wrong)" 0
verdict "nginx.conf: TLS 1.2 and 1.3 on 443 with the certificate and the key the stage writes" 0 "tls" "$(grep -q 'ssl_certificate /tls/tls.crt;' "$NGINX" && grep -q 'ssl_certificate_key /tls/tls.key;' "$NGINX" && grep -q 'ssl_protocols TLSv1.2 TLSv1.3;' "$NGINX" && [ "$(grep -c 'listen 443 ssl;' "$NGINX")" = 2 ] && grep -q 'tls.key' "$STG" && grep -q 'tls.crt' "$STG" && echo tls || echo wrong)" 0
verdict "nginx.conf: no user directive (it runs as the run's user), and a plain-http health port with no upstream" 0 "unprivileged" "$(! grep -qE '^user ' "$NGINX" && grep -q 'listen 8081;' "$NGINX" && grep -q 'location = /healthz' "$NGINX" && blk e2e-edge | grep -q '8081/healthz' && echo unprivileged || echo wrong)" 0
verdict "nginx.conf: the Host and the forwarded protocol reach the platform" 0 "headers" "$(grep -q 'proxy_set_header Host $http_host;' "$NGINX" && grep -q 'proxy_set_header X-Forwarded-Proto https;' "$NGINX" && echo headers || echo wrong)" 0
verdict "nginx.conf: a CSV upload of tens of megabytes passes (client_max_body_size)" 0 "uploads" "$(grep -q 'client_max_body_size 64m;' "$NGINX" && echo uploads || echo wrong)" 0
verdict "nginx.conf: the edge binds 443 as a non-root user through the namespaced sysctl, as the fixture DNS binds 53" 0 "sysctl" "$(blk e2e-edge | grep -q 'net.ipv4.ip_unprivileged_port_start: "0"' && echo sysctl || echo wrong)" 0

# ── the specs, the config and the floor ──
SPECS="$ROOT/web/e2e"; ntests="$(cat "$SPECS"/*.spec.ts | grep -cE '^[[:space:]]+test\(')"
verdict "specs: the floor of the stage is not above the number of tests the specs declare" 0 "floor-ok" "$(fl="$( . "$STG"; echo "$E2E_MIN_TESTS" )"; [ "$ntests" -ge "$fl" ] && echo floor-ok || echo "$ntests declared, floor $fl")" 0
verdict "specs: the floor is at least the ten tests of the smoke spec" 0 "ten" "$([ "$( . "$STG"; echo "$E2E_MIN_TESTS" )" -ge 10 ] && echo ten || echo lower)" 0
verdict "specs: no spec skips, fixes, restricts or expects to fail a test (a test that cannot run FAILS)" 0 "none" "$(grep -nE 'test\.(skip|fixme|only|fail)\(|describe\.(skip|only|fixme)\(|\.skip\(' "$SPECS"/*.spec.ts "$SPECS"/support/*.ts | head -3 | grep . || echo none)" 0
verdict "specs: every check helper of the support directory has a paired control in the smoke spec (axe and the copy deny-list)" 0 "controls" "$(grep -q 'axe CONTROL' "$SPECS/smoke.spec.ts" && grep -q 'copy CONTROL' "$SPECS/smoke.spec.ts" && echo controls || echo missing)" 0
verdict "specs: the support files and the README exist" 0 "present" "$(for f in support/env.ts support/shots.ts support/axe.ts support/copy.ts support/users.ts support/sink.ts support/data.ts support/csp.ts README.md fixtures/verify-list.csv fixtures/send-list.csv fixtures/suppression-import.csv; do [ -s "$SPECS/$f" ] || { echo "missing $f"; exit 0; }; done; echo present)" 0
verdict "specs: the CSV fixtures start with their header rows" 0 "headers" "$([ "$(head -1 "$SPECS/fixtures/verify-list.csv")" = "email,first_name,company" ] && [ "$(head -1 "$SPECS/fixtures/send-list.csv")" = "email,first_name,topic" ] && [ "$(head -1 "$SPECS/fixtures/suppression-import.csv")" = "email" ] && echo headers || echo wrong)" 0
verdict "specs: the deny-list the copy helper reads exists" 0 "list" "$([ -s "$ROOT/web/src/copy/internal-words.json" ] && node -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));const w=Array.isArray(j)?j:j.words;process.stdout.write(Array.isArray(w)&&w.length>0&&w.every(x=>typeof x==="string")?"list":"bad")' "$ROOT/web/src/copy/internal-words.json" || echo missing)" 0
cfg="$ROOT/web/playwright.config.ts"
verdict "config: Chromium only, one worker, no retry, a test.only refused, trace kept on failure, screenshots on failure, the self-signed chain ignored" 0 "config" "$(grep -q "workers: 1," "$cfg" && grep -q "retries: 0," "$cfg" && grep -q "forbidOnly: true," "$cfg" && grep -q "trace: 'retain-on-failure'" "$cfg" && grep -q "screenshot: 'only-on-failure'" "$cfg" && grep -q "ignoreHTTPSErrors: true" "$cfg" && [ "$(grep -c "name: '" "$cfg")" = 1 ] && grep -q "name: 'chromium'" "$cfg" && echo config || echo wrong)" 0
verdict "config: the base URL comes from E2E_BASE_URL, the artifacts from E2E_ARTIFACTS_DIR, and the JSON report the stage reads is written to results.json" 0 "env" "$(grep -q "process.env\['E2E_BASE_URL'\]" "$cfg" && grep -q "process.env\['E2E_ARTIFACTS_DIR'\]" "$cfg" && grep -q "outputFile: join(artifacts, 'results.json')" "$cfg" && echo env || echo wrong)" 0
verdict "config: the report folder is not inside the run's own output directory (Playwright empties that one)" 0 "separate" "$(grep -q "outputDir: join(artifacts, 'test-results')" "$cfg" && grep -q "outputFolder: join(artifacts, 'report')" "$cfg" && echo separate || echo wrong)" 0
verdict "config: the stage reads the artifacts where the config and the compose file write them" 0 "paths" "$(blk e2e-runner | grep -q '^      E2E_ARTIFACTS_DIR: /artifacts$' && blk e2e-runner | grep -q '^      E2E_SHOTS_DIR: /artifacts/shots$' && grep -q 'e2e-artifacts/shots' "$STG" && grep -q 'e2e-artifacts/results.json' "$STG" && grep -q ':/artifacts$' "$COMPOSE" && echo paths || echo wrong)" 0
verdict "web: the unit tests (vitest) include src/**/*.test and the helpers' own e2e/support/**/*.test.ts (the TOTP vectors), never the browser specs" 0 "separate" "$(grep -q "include: \['src/\*\*/\*.test.{ts,tsx}', 'e2e/support/\*\*/\*.test.ts'\]" "$ROOT/web/vite.config.ts" && ! grep -qE "include:.*spec" "$ROOT/web/vite.config.ts" && echo separate || echo wrong)" 0
verdict "web: npm run typecheck includes the e2e project, and the e2e tsconfig covers the config and the specs" 0 "typechecked" "$(node -e 'const p=require(process.argv[1]);process.stdout.write(p.scripts.typecheck.includes("tsconfig.e2e.json")&&p.scripts["e2e:list"]==="playwright test --list"&&p.scripts.e2e==="playwright test"?"typechecked":"wrong")' "$ROOT/web/package.json")" 0
verdict "web: the e2e tsconfig includes playwright.config.ts and the e2e directory" 0 "include" "$(grep -q '"include": \["playwright.config.ts", "e2e"\]' "$ROOT/web/tsconfig.e2e.json" && echo include || echo wrong)" 0
verdict "web: the artifact directories are git-ignored" 0 "ignored" "$(grep -qx 'e2e-artifacts' "$ROOT/web/.gitignore" && grep -qx 'playwright-report' "$ROOT/web/.gitignore" && echo ignored || echo wrong)" 0

# ── run.sh ──
verdict "run.sh: allows the scope e2e without touching the line the other selftests read" 0 "allowed" "$(grep -q 'case "\$SCOPE" in full|m1node|m2worker|gotrue|jobs) ;; sendjobs|sendjobs-m2|sendjobs-m3) ;; e2e) ;; \*) echo "H_SCOPE must be' "$RUNSH" && echo allowed || echo NOT-ALLOWED)" 0
verdict "run.sh: the scope builds what it starts that has a recipe, and nothing it only pulls" 0 "scoped" "$(want='migrate-platform migrate-m1 migrate-m2 migrate-m3 m1j jobsdns zbstub m2 m2-worker m3 m3-worker m3-worker-2 m3-worker-3 smtp-ctl m3dns e2e-platform'; grep -qE "^  e2e\) +BUILD_ONLY=\"$want\";;" "$RUNSH" && echo scoped || echo missing)" 0
verdict "run.sh: every service the scope builds has a build recipe in one of the compose files" 0 "recipes" "$(list="$(sed -n 's/^  e2e) *BUILD_ONLY="\([^"]*\)";;.*/\1/p' "$RUNSH")"; miss=""; for s in $list; do found=0; for f in "$HARNESS"/docker-compose*.yml; do awk -v s="  $s:" '$0==s {p=1; next} p && /^  [a-z0-9]/ {p=0} p && /^    build:/ {f=1} END {exit !f}' "$f" && found=1; done; [ "$found" = 1 ] || miss="$miss $s"; done; [ -n "$list" ] && [ -z "$miss" ] && echo recipes || echo "no recipe:$miss")" 0
verdict "run.sh: every service the scope builds exists in a file the scope merges (a name in BUILD_ONLY that no merged file defines would fail the build)" 0 "merged" "$(list="$(sed -n 's/^  e2e) *BUILD_ONLY="\([^"]*\)";;.*/\1/p' "$RUNSH")"; miss=""; for s in $list; do n=0; for f in docker-compose.yml docker-compose.m2worker.yml docker-compose.gotrue.yml docker-compose.jobs.yml docker-compose.e2e.yml; do grep -qE "^  $s:\$" "$HARNESS/$f" && n=1; done; [ "$n" = 1 ] || miss="$miss $s"; done; [ -z "$miss" ] && echo merged || echo "in no merged file:$miss")" 0
verdict "run.sh: sources the stage after the three whose helpers it uses" 0 "sourced" "$(e="$(grep -n '^\. "\$HERE/e2e/stage.sh"' "$RUNSH" | cut -d: -f1)"; g="$(grep -n '^\. "\$HERE/gotrue/stage.sh"' "$RUNSH" | cut -d: -f1)"; j="$(grep -n '^\. "\$HERE/jobs/stage.sh"' "$RUNSH" | cut -d: -f1)"; m="$(grep -n '^\. "\$HERE/m2worker/stage.sh"' "$RUNSH" | cut -d: -f1)"; [ -n "$e" ] && [ "$e" -gt "$g" ] && [ "$e" -gt "$j" ] && [ "$e" -gt "$m" ] && echo sourced || echo "e2e $e gotrue $g jobs $j m2worker $m")" 0
unguarded="$(grep -nE '(^|[^_a-z])e2e_(mint|pull|scope_run)( |$)' "$RUNSH" | grep -vE '^[0-9]+:[[:space:]]*#' | grep -vE '\[ "\$E2E_ON" = 1 \] &&|\[ "\$SCOPE" = e2e \] &&' | head -5)"
verdict "run.sh: every call of a stage function is under the E2E_ON or the scope guard" 0 "all-guarded" "$([ -z "$unguarded" ] && echo all-guarded || echo "UNGUARDED: $unguarded")" 0
verdict "run.sh: e2e_mint is called once, after gotrue_mint and jobs_mint and before the build" 0 "minted" "$(m="$(grep -nE '^\[ "\$E2E_ON" = 1 \] && e2e_mint( |$)' "$RUNSH" | cut -d: -f1)"; g="$(grep -nE '^\[ "\$GT_ON" = 1 \] && gotrue_mint( |$)' "$RUNSH" | cut -d: -f1)"; j="$(grep -nE '^\[ "\$JOBS_ON" = 1 \] && jobs_mint( |$)' "$RUNSH" | cut -d: -f1)"; b="$(grep -n '^STAGE=build; banner 3' "$RUNSH" | cut -d: -f1)"; [ "$(printf '%s\n' "$m" | grep -c .)" = 1 ] && [ "$m" -gt "$g" ] && [ "$m" -gt "$j" ] && [ "$m" -lt "$b" ] && echo minted || echo "e2e $m gotrue $g jobs $j build $b")" 0
verdict "run.sh: e2e_pull is called once, in the build stage after the images are built" 0 "pulled" "$(p="$(grep -nE '^\[ "\$E2E_ON" = 1 \] && e2e_pull( |$)' "$RUNSH" | cut -d: -f1)"; b="$(grep -n '^DC build --pull --no-cache' "$RUNSH" | cut -d: -f1)"; d="$(grep -n '^STAGE=database; banner 4' "$RUNSH" | cut -d: -f1)"; [ "$(printf '%s\n' "$p" | grep -c .)" = 1 ] && [ "$p" -gt "$b" ] && [ "$p" -lt "$d" ] && echo pulled || echo "pull $p build $b database $d")" 0
verdict "run.sh: the scope run is called once, after stage 4b (the first admin) and before stage 5" 0 "after-4b" "$(c="$(grep -nE '^\[ "\$SCOPE" = e2e \] && e2e_scope_run' "$RUNSH" | cut -d: -f1)"; a="$(grep -n '^STAGE=first-admin; banner "4b"' "$RUNSH" | cut -d: -f1)"; s="$(grep -n '^STAGE=services; banner 5 ' "$RUNSH" | cut -d: -f1)"; [ "$(printf '%s\n' "$c" | grep -c .)" = 1 ] && [ "$c" -gt "$a" ] && [ "$c" -lt "$s" ] && echo after-4b || echo "call $c 4b $a stage5 $s")" 0
verdict "run.sh: the compose function merges the e2e overlay LAST (after the gotrue, jobs and m2worker files whose services it overrides)" 0 "last" "$(l="$(grep -n '^DC() {' "$RUNSH" | head -1 | cut -d: -f1)"; line="$(sed -n "${l}p" "$RUNSH")"; pos() { printf '%s' "$line" | grep -bo -e "$1" | head -1 | cut -d: -f1; }; e="$(pos 'E2E_DC\[@\]')"; g="$(pos 'GT_DC\[@\]')"; j="$(pos 'JOBS_DC\[@\]')"; m="$(pos 'M2W_DC\[@\]')"; en="$(pos '--env-file')"; [ -n "$e" ] && [ "$e" -gt "$g" ] && [ "$e" -gt "$j" ] && [ "$e" -gt "$m" ] && [ "$e" -lt "$en" ] && echo last || echo "e2e $e gt $g jobs $j m2w $m env $en")" 0
verdict "run.sh: the overlay is merged only through E2E_DC" 0 "merged" "$(grep -q 'E2E_DC=(-f "\$HERE/docker-compose.e2e.yml" --profile e2e)' "$RUNSH" && [ "$(grep -c 'docker-compose.e2e.yml' "$RUNSH" | tr -d ' ')" -ge 1 ] && [ "$(grep -vE '^[[:space:]]*#' "$RUNSH" | grep -c -- '-f "$HERE/docker-compose.e2e.yml"')" = 1 ] && echo merged || echo wrong)" 0
verdict "run.sh: the scope is in the header's stage list" 0 "listed" "$(grep -q '^#   5g e2e ' "$RUNSH" && echo listed || echo missing)" 0

# DORMANCY and E2E_ON, executed on the real text of run.sh
block="$(sed -n '/^E2E_ON=0; E2E_DC=()$/,/^fi$/p' "$RUNSH")"
verdict "dormancy: the guard block of run.sh was found (its subject is not empty)" 0 "found" "$([ "$(printf '%s\n' "$block" | wc -l | tr -d ' ')" = 8 ] && echo found || echo "$(printf '%s\n' "$block" | wc -l) lines")" 0
e2e_state() { # scope full-includes
  ( set -u; HERE=/h; SCOPE="$1"; FULL_INCLUDES="$2"; M2W_ON=0; M2W_DC=(); M2W_EXPOSE=""; GT_ON=0; GT_DC=(); GT_EXPOSE=""; JOBS_ON=0; JOBS_DC=(); eval "$block"
    printf 'E2E_ON=%s e2e=%s m2w=%s/%s gt=%s/%s jobs=%s/%s' "$E2E_ON" "${#E2E_DC[@]}" "$M2W_ON" "${#M2W_DC[@]}" "$GT_ON" "${#GT_DC[@]}" "$JOBS_ON" "${#JOBS_DC[@]}" )
}
verdict "dormancy: the full run is untouched (nothing on, no file merged)" 0 "E2E_ON=0 e2e=0 m2w=0/0 gt=0/0 jobs=0/0" "$(e2e_state full '')" 0
verdict "dormancy: the full run with FULL_INCLUDES as it stands in run.sh" 0 "E2E_ON=0 e2e=0 m2w=0/0 gt=0/0 jobs=0/0" "$(e2e_state full "$(sed -n 's/^FULL_INCLUDES="\([^"]*\)".*/\1/p' "$RUNSH" | head -1)")" 0
verdict "dormancy: the full run with every stage named in FULL_INCLUDES, e2e among them: still off (the scope is not nameable there)" 0 "E2E_ON=0 e2e=0 m2w=0/0 gt=0/0 jobs=0/0" "$(e2e_state full 'm2worker m1node gotrue jobs sendjobs e2e')" 0
verdict "dormancy: the scope gotrue does not switch it on" 0 "E2E_ON=0 e2e=0 m2w=0/0 gt=0/0 jobs=0/0" "$(e2e_state gotrue 'e2e')" 0
verdict "dormancy: the scope sendjobs does not switch it on" 0 "E2E_ON=0 e2e=0 m2w=0/0 gt=0/0 jobs=0/0" "$(e2e_state sendjobs 'e2e')" 0
verdict "dormancy: a scope whose name merely contains e2e does not switch it on" 0 "E2E_ON=0 e2e=0" "$(e2e_state e2e2 '')" 0
verdict "dormancy: the scope e2e switches on itself and the three stages it needs, each with its compose file and profile" 0 "E2E_ON=1 e2e=4 m2w=1/4 gt=1/4 jobs=1/4" "$(e2e_state e2e '')" 0

# ── the workflows ──
HW="$ROOT/.github/workflows/harness.yml"
verdict "workflows: the harness workflow offers the scope e2e" 0 "offered" "$(grep -qE '^          - e2e$' "$HW" && echo offered || echo missing)" 0
# the repeat mode (Phase 8, chunk A1b): two dispatch inputs of type string whose default is empty, handed to the stage as ENVIRONMENT values (never spliced into a script), and read by the stage under those two names
ri="$(sed -n '/^      e2e_repeat:$/,/^  schedule:$/p' "$HW")"
verdict "workflows: the dispatch has the inputs e2e_repeat and e2e_grep, both strings and both empty by default (a push, the weekly schedule and an ordinary dispatch run the whole suite)" 0 "inputs" "$([ "$(printf '%s\n' "$ri" | grep -c '^      e2e_[a-z]*:$')" = 2 ] && [ "$(printf '%s\n' "$ri" | grep -c '^        type: string$')" = 2 ] && [ "$(printf '%s\n' "$ri" | grep -c "^        default: ''$")" = 2 ] && echo inputs || echo wrong)" 0
verdict "workflows: the harness step hands them over as H_E2E_REPEAT and H_E2E_GREP, the names the stage reads" 0 "env" "$(grep -qE '^          H_E2E_REPEAT: \$\{\{ inputs\.e2e_repeat \}\}' "$HW" && grep -qE '^          H_E2E_GREP: \$\{\{ inputs\.e2e_grep \}\}' "$HW" && echo env || echo missing)" 0
verdict "workflows: the two inputs are referenced on those two environment lines and nowhere else (never spliced into a script)" 0 "only-env" "$([ "$(grep -c 'inputs\.e2e_' "$HW")" = 2 ] && [ "$(grep 'inputs\.e2e_' "$HW" | grep -cE '^          H_E2E_(REPEAT|GREP): ')" = 2 ] && echo only-env || echo wrong)" 0
verdict "workflows: the stage reads the repeat from H_E2E_REPEAT and the pattern from H_E2E_GREP" 0 "read" "$(grep -qxF 'E2E_REPEAT="${H_E2E_REPEAT:-}"; E2E_GREP="${H_E2E_GREP:-}"' "$ROOT/tests/harness/e2e/stage.sh" && echo read || echo missing)" 0
up="$(sed -n '/- name: The browser run.s artifacts/,/if-no-files-found/p' "$HW")"
want_if="        if: \${{ always() && inputs.scope == 'e2e' }}"
verdict "workflows: the artifact step runs whatever the harness step ended with, for the scope e2e only" 0 "always" "$(printf '%s\n' "$up" | grep -qxF "$want_if" && echo always || echo wrong)" 0
verdict "workflows: ... it uploads the directory the stage writes, under the name e2e-artifacts, for 14 days" 0 "upload" "$(printf '%s\n' "$up" | grep -q '^          name: e2e-artifacts$' && printf '%s\n' "$up" | grep -q '^          path: ${{ runner.temp }}/harness/e2e-artifacts$' && printf '%s\n' "$up" | grep -q '^          retention-days: 14$' && echo upload || echo wrong)" 0
verdict "workflows: ... and is pinned by a full commit SHA with its tag in a trailing comment, like every other action" 0 "pinned" "$(printf '%s\n' "$up" | grep -qE '^        uses: actions/upload-artifact@[0-9a-f]{40} # v[0-9]+' && echo pinned || echo wrong)" 0
verdict "workflows: every uses: of the harness workflow is pinned by a full commit SHA" 0 "all-pinned" "$([ -z "$(grep -E '^\s*(- )?uses:' "$HW" | grep -vE '@[0-9a-f]{40} # v' )" ] && echo all-pinned || echo unpinned)" 0
verdict "workflows: the harness workflow still asks for no permission beyond contents: read" 0 "read-only" "$([ "$(sed -n '/^permissions:/,/^[a-z]/p' "$HW" | grep -cE '^  [a-z-]+:')" = 1 ] && grep -q '^  contents: read$' "$HW" && echo read-only || echo wider)" 0
verdict "workflows: Node (the version web/ asks for) is set up for the scope e2e only, before the harness step" 0 "node" "$(a="$(grep -n 'actions/setup-node@' "$HW" | cut -d: -f1)"; h="$(grep -n '^      - name: The harness$' "$HW" | cut -d: -f1)"; [ -n "$a" ] && [ "$a" -lt "$h" ] && sed -n "$((a+1)),$((a+4))p" "$HW" | grep -q "if: inputs.scope == 'e2e'" && sed -n "$((a+1)),$((a+4))p" "$HW" | grep -q 'node-version-file: coldmail-platform/web/.node-version' && echo node || echo wrong)" 0
verdict "workflows: the gates workflow runs this selftest" 0 "wired" "$(grep -q 'tests/harness/e2e/stage-selftest.sh' "$ROOT/.github/workflows/gates.yml" && echo wired || echo missing)" 0
verdict "workflows: the web workflow lists the specs (a list of zero is red) and sets PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD" 0 "web-wired" "$(w="$ROOT/.github/workflows/web.yml"; grep -q 'npm run e2e:list' "$w" && grep -q "grep -qE '^Total: \[1-9\]" "$w" && grep -q 'PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD: "1"' "$w" && echo web-wired || echo wrong)" 0

# ── a leak must not be dumped by the run's own failure path ──
nd="$(scan_run 'engine started' none M2_TOKEN)"; rc=$?
verdict "e2e_scan_log: a secret in a log tells run.sh not to dump the services' logs (E2E_NO_DUMP)" 1 "NO_DUMP=1" "$nd" "$rc"
nd="$(scan_run "Bearer $FAKE_JWT")"; rc=$?
verdict "e2e_scan_log: a JWT-shaped string does too" 1 "NO_DUMP=1" "$nd" "$rc"
nd="$(scan_run 'engine started')"; rc=$?
verdict "e2e_scan_log: a clean log dies with nothing and so tells run.sh nothing (the control of the two cases above)" 0 "clean" "$([ -z "$nd" ] && echo clean || echo "$nd")" "$rc" "NO_DUMP=1"
dl="$(grep -m1 '^dump_logs() {' "$RUNSH")"
dump_state() { ( set -u; DC() { echo "DC $*"; }; eval "$dl"; E2E_NO_DUMP="$1"; dump_logs ) 2>&1; }
verdict "run.sh: dump_logs dumps the services' logs as it always did" 0 "DC logs --no-color --tail=120" "$(dump_state 0)" 0
verdict "run.sh: ... and when the variable is empty" 0 "DC logs --no-color --tail=120" "$(dump_state '')" 0
verdict "run.sh: dump_logs does NOT dump them when a stage found a secret in a log" 0 "service logs NOT dumped" "$(dump_state 1)" 0 "DC logs"

# ── the host directories the compose file bind-mounts ──
verdict "consistency: every host directory the compose file bind-mounts under H_WORK is made by the stage as the run's user before a container needs it (Docker would make it as root)" 0 "made" "$(miss=""; mounted="$(grep -oE '\$\{H_WORK:\?\}/[A-Za-z0-9/_-]+' "$COMPOSE" | sed 's#^\${H_WORK:?}/##' | sort -u | tr '\n' ' ')"; for d in e2e-fixtures e2e-artifacts; do grep -q "mkdir -p .*\"\$WORK/$d\"" "$STG" || miss="$miss $d"; done; grep -q 'local d="$WORK/e2e/tls"' "$STG" && grep -q 'mkdir -p "$d"' "$STG" || miss="$miss e2e/tls"; [ "$mounted" = "e2e-artifacts e2e-fixtures e2e/tls " ] && [ -z "$miss" ] && echo made || echo "mounted [$mounted] not made [$miss]")" 0
verdict "consistency: the scope's first lines make those directories before the web app, GoTrue and every container" 0 "first" "$(body="$(sed -n '/^e2e_scope_run() {/,/^}/p' "$STG")"; m="$(printf '%s\n' "$body" | grep -n 'mkdir -p "$WORK/e2e-artifacts" "$WORK/e2e-fixtures"' | head -1 | cut -d: -f1)"; w="$(printf '%s\n' "$body" | grep -n '^  e2e_web$' | head -1 | cut -d: -f1)"; [ -n "$m" ] && [ -n "$w" ] && [ "$m" -lt "$w" ] && echo first || echo "mkdir $m web $w")" 0

# ── Phase 7, chunk C13 (specs part 4): the canary's wiring in the stage, and in the specs that carry it ──
verdict "canary wiring: e2e_users mints it after the service-role key check and before the first user is made, and the fixtures writer is given it through the environment of its own subshell (never an argument)" 0 "wired" "$(b="$(sed -n '/^e2e_users() {/,/^}/p' "$STG")"; m="$(printf '%s\n' "$b" | grep -n '^  e2e_mint_canary ' | cut -d: -f1)"; u="$(printf '%s\n' "$b" | grep -n 'e2e_user "[$]tag" 1' | head -1 | cut -d: -f1)"; k="$(printf '%s\n' "$b" | grep -n 'did not run (stage 2)' | head -1 | cut -d: -f1)"; if ! printf '%s\n' "$b" | grep -qF 'export E2E_BREAKGLASS_CANARY="$E2E_BG_CANARY"'; then echo "no export"; elif printf '%s\n' "$b" | grep -vE '^[[:space:]]*#' | grep -E 'fixtures[.]mjs' | grep -q 'CANARY'; then echo "given as an argument"; elif [ -n "$m" ] && [ -n "$k" ] && [ -n "$u" ] && [ "$k" -lt "$m" ] && [ "$m" -lt "$u" ]; then echo wired; else echo "key $k canary $m users $u"; fi)" 0
verdict "canary wiring: e2e_secret_leak asks the canary scan BEFORE its loop over the services (its refusal names the container and the lines; the general scan after it only says that a secret is there)" 0 "first" "$(b="$(sed -n '/^e2e_secret_leak() {/,/^}/p' "$STG")"; c="$(printf '%s\n' "$b" | grep -n '^  e2e_canary_scan ' | cut -d: -f1)"; l="$(printf '%s\n' "$b" | grep -nF 'for svc in "${E2E_SERVICES[@]}"; do' | cut -d: -f1)"; [ -n "$c" ] && [ -n "$l" ] && [ "$c" -lt "$l" ] && echo first || echo "canary $c loop $l")" 0
verdict "canary wiring: e2e_run_tests asks for the canary in the run's own output BEFORE the general scan of that output" 0 "first" "$(b="$(sed -n '/^e2e_run_tests() {/,/^}/p' "$STG")"; c="$(printf '%s\n' "$b" | grep -nF 'e2e_canary_scan_file "$WORK/e2e-run.log"' | cut -d: -f1)"; g="$(printf '%s\n' "$b" | grep -nF 'e2e_scan_log "$WORK/e2e-run.log"' | cut -d: -f1)"; [ -n "$c" ] && [ -n "$g" ] && [ "$c" -lt "$g" ] && echo first || echo "canary $c general $g")" 0
verdict "canary wiring: the artifact scan reads the infrastructure list, and that list names the canary (so a trace, a report or a text file that holds it empties the directory)" 0 "list" "$(sed -n '/^e2e_scan_artifacts() {/,/^}/p' "$STG" | grep -qF 'e2e_infra_secrets > "$list"' && sed -n '/^e2e_infra_secrets() {/,/^}/p' "$STG" | grep -qF '"${E2E_BG_CANARY:-}"' && echo list || echo wrong)" 0
verdict "canary wiring: e2e_not_checked says what the canary scan does not read (pixels, the database, memory, the clipboard)" 0 "said" "$( . "$STG"; e2e_not_checked | grep -q 'break-glass canary' && e2e_not_checked | grep -q 'pixels of a picture' && echo said || echo missing)" 0
canary_specs="$(grep -l 'canaryPassword()' "$P7SPECS"/*.spec.ts 2>/dev/null | tr '\n' ' ')"
verdict "canary specs: the three specs that carry the canary exist and use it through the one helper (admin-breakglass, admin-modules, admin-modules-a11y)" 0 "three" "$(n=0; for s in admin-breakglass admin-modules admin-modules-a11y; do case " $canary_specs " in *"/$s.spec.ts "*) n=$((n+1));; esac; done; [ "$n" = 3 ] && echo three || echo "$n of 3: $canary_specs")" 0
traces_off() { local f; for f in "$@"; do { grep -q "trace: 'off'" "$f" && grep -q "screenshot: 'off'" "$f"; } || { printf '%s' "${f##*/}"; return 1; }; done; echo all-off; }
verdict "canary specs: each of them switches its traces and its failure pictures off (the request that made the account is in a failed test's trace, and the stage would then empty the whole artifacts directory over it)" 0 "all-off" "$([ -n "$canary_specs" ] && traces_off $canary_specs || echo none)" 0
printf "test.use({ trace: 'on-first-retry' })\n" > "$T/ctl-traces.spec.ts"
verdict "canary specs: CONTROL: a spec that keeps its traces is refused by the same check, and named" 0 "caught ctl-traces.spec.ts" "$(r="$(traces_off "$T/ctl-traces.spec.ts")" && echo "passed $r" || echo "caught $r")" 0
verdict "canary specs: the member of the fixtures file is read in ONE support file; the specs get the value from that helper and no other file names the member" 0 "one-reader" "$([ "$(grep -rl 'breakglassCanary' "$P7SPECS" --include=*.ts | wc -l | tr -d ' ')" = 1 ] && grep -rl 'breakglassCanary' "$P7SPECS" --include=*.ts | grep -q '/support/modules.ts$' && echo one-reader || echo "$(grep -rl 'breakglassCanary' "$P7SPECS" --include=*.ts | tr '\n' ' ')")" 0
verdict "canary specs: nothing prints the canary (no console call in a file that names the helper, and no assertion message is built from it)" 0 "quiet" "$(for f in $canary_specs "$P7SUP/modules.ts"; do grep -nE 'console\.(log|info|warn|error|debug)' "$f" | grep -iE 'canary|secret' && { echo "$f"; exit 0; }; done; echo quiet)" 0

# ── the control: the verdict function itself fails when the substring is wrong (a selftest that cannot fail proves nothing) ──
before_bad=$bad; before_ok=$ok; before_cases=$cases
verdict "CONTROL (expected to MISMATCH): a wrong expectation" 0 "this text is not in the output" "some other output" 0 >/dev/null
if [ "$bad" -eq $((before_bad+1)) ] && [ "$ok" -eq "$before_ok" ]; then bad=$before_bad; cases=$((before_cases+1)); ok=$((before_ok+1)); echo "  ok [control: the verdict function reports a wrong expectation as a mismatch]"
else echo "  MISMATCH [control]: the verdict function did not fail on a wrong expectation"; bad=$((bad+1)); fi

echo "selftest: $cases cases, $ok behaved as expected, $bad did not"
[ "$cases" -ge "$MIN" ] || { echo "selftest: RED — $cases cases ran, floor is $MIN"; exit 1; }
[ "$bad" -eq 0 ]
