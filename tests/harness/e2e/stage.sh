#!/usr/bin/env bash
# stage.sh — the browser end-to-end scope (Phase 6, chunk A9; Docs/phase-6-spec.md decisions 1, 2 and 9, chunks A10 and A11). SOURCED by tests/harness/run.sh (it only defines functions; it runs nothing by itself)
# AFTER tests/harness/gotrue/stage.sh, tests/harness/jobs/stage.sh and tests/harness/m2worker/stage.sh, whose helpers it uses (gotrue_stage, jobs_ip, jobs_cid, m2w_stage_5c), and it uses what run.sh defines:
# DC, die, banner, mask, STAGE, WORK, HERE, PLATFORM_DIR, PROJECT_NET, psql_su, m3w_stage_5b, and the credentials of stage 2 (M2_TOKEN, M3_TOKEN, M3_ADMIN_KEY, M2_ADMIN_KEY, M2_WORKER_TOKEN, M3_WORKER*_TOKEN,
# SINK_PASS, PG_PASS, PL_PASS, GT_JWT_SECRET, GT_DB_PASS, JOBS_M1K, JOBS_VENDOR).
#
# WHAT THE SCOPE IS. A real browser (Playwright's Chromium, from a digest-pinned image) INSIDE the harness's private network, driving the built web app against the real stack: Postgres, a real GoTrue, module 1
# (with its fixture DNS and its vendor stand-in), modules 2 and 3 with their workers, the controllable sink and the From-gate's fixture DNS, and ONE platform instance with the job engine on that serves the app and
# the API from one origin. Nothing is published to the host. The screens' specs (web/e2e/*.spec.ts) run in the browser against this stack; the stage makes everything they rely on and checks that it is what it says.
#
# DORMANT BY DEFAULT. run.sh calls these functions only when E2E_ON=1: under H_SCOPE=e2e and nowhere else. It is NOT nameable in FULL_INCLUDES: the scope runs its own stack (module 1 as m1j, one platform instance
# with a different configuration) and ends with its own `exit`. With E2E_ON=0 nothing here runs, docker-compose.e2e.yml is not merged, no secret is minted and no container exists; the scope adds no test to
# tests/floors-harness.txt (its floor is E2E_MIN_TESTS below, asserted by this stage on the report the run itself wrote).
#
# What is here, in the order run.sh calls it:
#   e2e_mint          stage 2: the unsubscribe secret, the anon key and the service-role key (HS256, signed with GoTrue's secret by tests/harness/e2e/jwt.mjs) and the passwords of the test users and of the administrators,
#                     minted, masked BEFORE anything uses them; three lines appended mode 600 to the env file (H_E2E_UNSUBSCRIBE_SECRET, H_E2E_ANON_KEY and, since Phase 7, H_E2E_SERVICE_KEY: the platform is given the
#                     service-role key for the console's invite); the passwords stay in shell variables; none printed
#   e2e_mint_canary   (Phase 7, chunk C13, specs part 4) called by e2e_users: the ONE canary SMTP password of the break-glass specs, masked, given to no container, written to the fixtures file as `breakglassCanary`;
#                     after the run e2e_run_tests (the run's own output), e2e_secret_leak (e2e_canary_scan: the logs of the platform, the edge, module 3, its workers and GoTrue) and the artifact scan look for it
#   e2e_pull          stage 3: the two digest-pinned images (nginx, Playwright) are pulled, so a runner that cannot pull THAT digest is red before the migrations spend minutes
#   e2e_scope_run     H_SCOPE=e2e, after stage 4b: E1 the web app built, E2 GoTrue and its mail sink (e2e_mail: a real invite sent through GoTrue and read back), E3 module 1 (and its two node rows, e2e_m1_nodes), E4 module 2,
#                     E5 module 3, E6 the platform and the TLS edge, E7 the users and the administrators (e2e_admins), E8 the browser, E9 the evidence; ends the run
# Nothing here prints a credential: no `set -x`, no environment dump; a failing check names a file, a status and a number, never a value; the minted values are never on a command line but a container's own.

E2E_STAGE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
E2E_COMPOSE="$E2E_STAGE_DIR/../docker-compose.e2e.yml"
E2E_APP_HOST="app.harness.test"; E2E_AUTH_HOST="auth.harness.test"
E2E_VERIFY_PATH="/auth/v1/verify"   # the mailer's URL path: GoTrue resolves it against its external URL and an absolute path REPLACES that URL's own, so the /auth/v1 is written here (docker-compose.e2e.yml says why)
E2E_APP_URL="https://$E2E_APP_HOST"; E2E_AUTH_ORIGIN="https://$E2E_AUTH_HOST"; E2E_AUTH_URL="$E2E_AUTH_ORIGIN/auth/v1"; E2E_ISSUER="$E2E_AUTH_URL"   # the public Supabase URL is the whole address the browser calls GoTrue at (web/src/auth/gotrue.ts uses it as given), and it is the issuer GoTrue stamps
E2E_SINK_SMTP_PORT=1025
E2E_M3_SINK_HOST="10.smtp-ctl.example.test"      # the sink's alias module 3's accounts name (docker-compose.yml): private-looking, below the From domain example.test of tests/harness/m3adapter/m3dns.json
E2E_USER_TAGS=(a b c s n)                        # a, b: signed-in users (b is the other user of the cross-user specs); c: the invitee of the browser's invite flow; s: a user with no credits, no entitlement, no sending account; n (Phase 8): the same kind of user as s, whom web/e2e/admin-enrolment.spec.ts makes an administrator through the console and deactivates again
E2E_FUNDED_TAGS="a b c"                          # the users who hold credits at modules 1 and 2, an entitlement at module 3 and a sending account at module 2
# THE ADMINISTRATORS (Phase 7; web/e2e/support/admin.ts describes how a spec uses each): a, b: active, they enrol the second step (a through the screen, b through the platform's route, as the reader of the audit log);
# nomfa: active and NEVER enrols a factor (an aal1 session must be refused); disabled: its platform.admins row carries disabled_at (it is refused everywhere as a non-admin). NO TOTP factor is made by the stage.
# PHASE 8 (chunk A2): the web enrols NOBODY but an administrator with a one-time code (Docs/session-api.md), so the stage gives each administrator who may enrol a LIVE code row of platform.admin_enrolment_codes (the platform
# keeps only its SHA-256), and the cast grew by four: c1 and c2 (a live code each: the proofs of what a code does and does not do, web/e2e/admin-enrolment.spec.ts), late (a code that EXPIRED before the run began: it must be
# refused as a wrong one is) and att (a password and no code: the person who knows an administrator's password and enrols an authenticator at the login service directly, which the platform must not honour).
E2E_ADMIN_TAGS=(a b nomfa disabled c1 c2 late att)
e2e_admin_name() { case "$1" in a) echo "E2E Admin A";; b) echo "E2E Admin B";; nomfa) echo "E2E Admin NoMfa";; disabled) echo "E2E Admin Disabled";; c1) echo "E2E Admin C1";; c2) echo "E2E Admin C2";; late) echo "E2E Admin Late";; att) echo "E2E Admin Attacker";; *) echo "E2E Admin $1";; esac; }
e2e_admin_state() { if [ "$1" = disabled ]; then echo disabled; else echo active; fi; }
e2e_admin_mfa() { case "$1" in nomfa|late|att) echo never;; *) echo enrol;; esac; }
# the enrolment code row each administrator is made with: live (valid for eight hours: a run is far shorter, and the table refuses more than a day), expired (made two hours ago, ended an hour ago: the table's own
# CHECKs refuse a code whose end is not after its start, so the past is written at insert, never updated) or none (the administrator has a password and nothing else)
e2e_admin_code() { case "$1" in a|b|c1|c2) echo live;; late) echo expired;; *) echo none;; esac; }
# module 1's two node rows (the console's read-only view reads them through platform.m1_nodes(), db/install/postmodule1.sql): ids and the audit rows' uuids are fixed so that the selftest and the specs can name them
E2E_M1_NODE_ACTIVE="e2e-node-active"; E2E_M1_NODE_QUARANTINED="e2e-node-quarantined"
E2E_CREDITS=400000                               # per metered module and funded user, through the ledger
E2E_MIN_TESTS="${E2E_MIN_TESTS:-165}"             # the floor of this scope: the lead raises it as the screens' specs land (web/e2e/README.md); the smoke spec holds ten tests (165 = 126 + the eight of admin-switches.spec.ts, the eight of admin-m1-console.spec.ts, the thirteen of admin-enrolment.spec.ts, the three of admin-breakglass-banner.spec.ts and the seven of reskin-tour.spec.ts: the number of `test(` the specs declare, which the selftest holds the floor under)
E2E_MIN_SHOTS="${E2E_MIN_SHOTS:-160}"              # pictures the run must have left in E2E_SHOTS_DIR (the smoke spec takes one: the helper is proven; the screens' specs take one per main screen)
# THE REPEAT MODE (Phase 8, chunk A1b; the dispatch inputs e2e_repeat and e2e_grep of .github/workflows/harness.yml arrive as H_E2E_REPEAT and H_E2E_GREP): when H_E2E_REPEAT is n, the stage runs ONLY the one test the
# pattern names, n times, with `--repeat-each=n --retries=0 --workers=1`, instead of the suite; its floor is n (not E2E_MIN_TESTS) and check-report.mjs --repeat=n is red unless all n passed at their first attempt
# (a retry is a failure) and says `E2E-REPEAT: k of n executions passed (retries 0)`. It is how a test that is accused of flaking is proved not to (n of n), and it proves nothing about the rest of the suite.
E2E_REPEAT="${H_E2E_REPEAT:-}"; E2E_GREP="${H_E2E_GREP:-}"
E2E_REPEAT_MIN_SHOTS="${E2E_REPEAT_MIN_SHOTS:-1}"  # pictures the repeat mode must have left (a gallery of zero is not a gallery; the repeated test overwrites its own pictures, so this is the number of different names)
E2E_UNSUB=""; E2E_ANON=""; E2E_SERVICE=""        # set by e2e_mint (only the shell's copies: the leak scans look for them)
E2E_BG_CANARY=""                                 # set by e2e_mint_canary (Phase 7, chunk C13, specs part 4): the one canary SMTP password of the break-glass specs; the leak scans look for it too
# the logs the canary scan reads after the run (the brief of the break-glass specs: the platform, the TLS edge, module 3 with its three workers and GoTrue); the browser run's own output is read by e2e_run_tests
E2E_CANARY_LOGS=(e2e-platform e2e-edge m3 m3-worker m3-worker-2 m3-worker-3 gotrue)
# the global dials of module 2 for the scope (tests/harness/jobscenario/send.go m2Dials, and why): two failed attempts end a job, a one-second retry ladder, no pause between sends, one lane per user, a 250 ms tick
E2E_M2_DIALS=(
  'job_max_failed_attempts|2'
  'retry_backoff_schedule|{"ladder_seconds":[1,1,1],"max_seconds":1}'
  'send_delay_min_sec|0'
  'send_delay_max_sec|0'
  'concurrency_per_user_default|1'
  'dispatch_tick_interval_ms|250'
)
# the dials of module 3 for the scope, written to send_byo.config like the From-gate's (tests/harness/jobscenario/send.go cmdSendPrepare): the gate in ENFORCE against the fixture DNS, a user's sends at most a second
# apart on one lane (module 3's defaults are three to ten seconds and three lanes). The minimum is lowered before the maximum so that min <= max holds at every step.
E2E_M3_DIALS=(
  'from_gate_mode|"enforce"'
  'from_dns_resolver|"m3dns:53"'
  'send_delay_min_sec|0'
  'send_delay_max_sec|1'
  'concurrency_per_user_default|1'
)
# a compact JWT (both of the first two segments are JSON objects, so both start with eyJ): the service logs and the runner's own log hold none
E2E_JWT_SHAPE='eyJ[A-Za-z0-9_-]{5,}\.eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}'
# the services of the scope, for the exposure check and the leak scan (every one that has a log worth reading; e2e-runner is a one-off container and is removed when it ends)
E2E_SERVICES=(postgres gotrue e2e-mail m1j jobsdns zbstub m2 m2-worker m3 m3-worker m3-worker-2 m3-worker-3 smtp-ctl smtp-sink m3dns e2e-platform e2e-edge)

e2e_enforces_modes() { [ "$(uname -s)" = Linux ]; }       # a Windows or macOS bind mount does not keep file modes: only Linux is asked
e2e_mode_of() { stat -c '%a' "$1" 2>/dev/null; }

# e2e_fail <service> <message>: the log of the service that failed, then the run's own RED line (which names the stage and prints the tail of every service). The message names no value.
e2e_fail() {
  local svc="$1"; shift
  echo "  ---- the log of $svc (the last 80 lines; the stage is [$STAGE]) ----"
  DC logs --no-color --tail=80 "$svc" 2>&1 | sed 's/^/     | /'
  # The last 80 lines of a busy platform are all requests: the lines that say WHY (the engine, the loops, a module that could not be asked) are the ones that are not requests. They hold no secret (the platform logs
  # none) and no address; the last 60 of them, from the whole run.
  if [ "$svc" = e2e-platform ]; then
    echo "  ---- ... and the last 60 lines of $svc that are not a request (the whole run) ----"
    DC logs --no-color "$svc" 2>&1 | grep -v '"msg":"http_request"' | tail -60 | cut -c1-600 | sed 's/^/     | /' || true
  fi
  die "$*"
}

# e2e_jobs_state: when the browser specs failed, WHERE the jobs stand: counts and statuses only (no address, no user, no content), from the platform's jobs and module 1's own tables, and the last events of a job that
# is still running or cancelling at module 1. A job that never ends (the first runner runs of Phase 7 left a verification job "cancelling") says nothing in a log of requests; this does.
e2e_jobs_state() {
  echo "  ---- where the jobs stand at the end (counts and statuses only) ----"
  local q
  for q in \
    "SELECT 'platform.jobs ' || module_id || ' ' || status || ' ' || count(*) FROM platform.jobs GROUP BY module_id, status ORDER BY 1" \
    "SELECT 'verify.work_items ' || status || ' ' || count(*) FROM verify.work_items GROUP BY status ORDER BY 1" \
    "SELECT 'verify.jobs ' || id || ' cancelled=' || (cancelled_at IS NOT NULL) || ' created=' || created_at FROM verify.jobs ORDER BY created_at DESC LIMIT 8" \
    "SELECT 'event ' || e.job_id || ' ' || e.kind || ' ' || coalesce(e.from_status,'') || '>' || coalesce(e.to_status,'') || ' ' || e.created_at FROM platform.job_events e WHERE e.job_id IN (SELECT id FROM platform.jobs WHERE module_id = 'm1' AND status IN ('running','cancelling','completing')) ORDER BY e.created_at DESC LIMIT 24"; do
    psql_su "$q" 2>&1 | cut -c1-300 | sed 's/^/     | /' || true
  done
}

# e2e_json_get <member>: stdin is a JSON document, prints the member (a dotted path reaches into objects: user.id) when it is a string and nothing otherwise (the document is never echoed: it may hold a token)
e2e_json_get() {
  node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{try{const v=process.argv[1].split(".").reduce((o,k)=>o[k],JSON.parse(s));process.stdout.write(typeof v==="string"?v:"")}catch{}})' "$1"
}

# ── stage 2: secrets ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# Called right AFTER gotrue_mint (the anon and service-role keys are signed with GoTrue's secret): it mints, masks, then appends three lines to the env file (written under umask 077, so mode 600, checked where the
# host keeps modes). The anon key reaches the platform (public by design: since Phase 7 only the service uses it, as the apikey of its calls to GoTrue) and the runner; the service-role key is called GoTrue's admin routes
# with by the stage, and is given to the PLATFORM (PLATFORM_GOTRUE_SERVICE_KEY: the console's invite) and to nothing else; the passwords stay in the stage and in the fixtures file (mode 600).
# e2e_mint_pw <variable> <whose>: one 24-character hexadecimal password, different from every other this mint made (`seen` is e2e_mint's: bash scopes dynamically), masked BEFORE it is stored in the variable
e2e_mint_pw() {
  local p
  p="$(openssl rand -hex 12)"
  [ "${#p}" = 24 ] || die "could not mint the password of $2 (openssl rand printed ${#p} characters, want 24)"
  case " $seen " in *" $p "*) die "two of the e2e logins were given the same password";; esac
  seen="$seen $p"
  mask "$p"
  printf -v "$1" '%s' "$p"
}

# e2e_mint_code <variable> <whose>: one enrolment code as the platform writes it before it is shown (128 bits: 32 lower-case hexadecimal characters), different from every other secret this mint made, masked BEFORE it is
# stored in the variable. The platform's own display form has upper-case letters in groups of four set off by hyphens (internal/enrolcode Format); the web accepts any case and the groups (the platform ignores both).
e2e_mint_code() {
  local c
  c="$(openssl rand -hex 16)"
  [ "${#c}" = 32 ] || die "could not mint the enrolment code of $2 (openssl rand printed ${#c} characters, want 32)"
  case " $seen " in *" $c "*) die "two of the e2e secrets were given the same value (the enrolment code of $2)";; esac
  seen="$seen $c"
  mask "$c"
  printf -v "$1" '%s' "$c"
}

e2e_mint() {
  local u m other tag anon svc seen=""
  [ -n "${GT_JWT_SECRET:-}" ] || die "GoTrue's JWT secret was not minted: e2e_mint runs after gotrue_mint (the anon key and the service-role key are signed with it)"
  u="$(openssl rand -hex 32)"
  [ "${#u}" = 64 ] || die "could not mint the e2e scope's unsubscribe secret (openssl rand printed ${#u} characters, want 64)"
  for other in "$GT_JWT_SECRET" "${GT_DB_PASS:-}" "${JOBS_JWT:-}" "${JOBS_M1K:-}" "${JOBS_VENDOR:-}"; do
    [ "$u" != "$other" ] || die "the e2e scope's unsubscribe secret equals another secret of this run: they must be different credentials"
  done
  mask "$u"                                                              # masked BEFORE it is written anywhere or handed to any command
  anon="$(E2E_JWT_SECRET="$GT_JWT_SECRET" node "$E2E_STAGE_DIR/jwt.mjs" anon 31536000)" || die "could not mint the anon key (tests/harness/e2e/jwt.mjs failed)"
  svc="$(E2E_JWT_SECRET="$GT_JWT_SECRET" node "$E2E_STAGE_DIR/jwt.mjs" service_role 14400)" || die "could not mint the service-role key (tests/harness/e2e/jwt.mjs failed)"
  mask "$anon"; mask "$svc"
  printf '%s\n' "$anon" | grep -qE "^$E2E_JWT_SHAPE\$" || die "the anon key is not a compact token of three segments"
  printf '%s\n' "$svc" | grep -qE "^$E2E_JWT_SHAPE\$" || die "the service-role key is not a compact token of three segments"
  [ "$anon" != "$svc" ] || die "the anon key and the service-role key are the same token"
  for tag in "${E2E_USER_TAGS[@]}"; do e2e_mint_pw "E2E_PW_$tag" "the e2e user $tag"; done
  for tag in "${E2E_ADMIN_TAGS[@]}"; do e2e_mint_pw "E2E_ADMIN_PW_$tag" "the e2e administrator $tag"; done
  for tag in "${E2E_ADMIN_TAGS[@]}"; do [ "$(e2e_admin_code "$tag")" = none ] || e2e_mint_code "E2E_ADMIN_CODE_$tag" "the e2e administrator $tag"; done
  [ -f "$WORK/harness.env" ] || die "the env file is missing: e2e_mint runs after run.sh wrote it"
  if e2e_enforces_modes; then
    m="$(e2e_mode_of "$WORK/harness.env")"
    [ "$m" = 600 ] || die "the env file $WORK/harness.env is mode ${m:-unknown}, expected 600: it holds this run's secrets"
  fi
  ( umask 077; { echo "H_E2E_UNSUBSCRIBE_SECRET=$u"; echo "H_E2E_ANON_KEY=$anon"; echo "H_E2E_SERVICE_KEY=$svc"; } >> "$WORK/harness.env" ) || die "could not append the e2e scope's secrets to the env file"
  E2E_UNSUB="$u"; E2E_ANON="$anon"; E2E_SERVICE="$svc"
  echo "  minted for the e2e scope: 1 unsubscribe secret (32 random bytes in hex), the anon key and the service-role key (HS256, signed with GoTrue's secret; the platform is given the second, the browser's container only the first), ${#E2E_USER_TAGS[@]} test-user and ${#E2E_ADMIN_TAGS[@]} administrator passwords and one enrolment code (128 bits) for each administrator who has one — masked, none printed"
}

# ── stage 2b: the break-glass canary ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# Phase 7, chunk C13 (specs part 4). ONE canary per run: the SMTP password of the module 3 account(s) that web/e2e/admin-breakglass.spec.ts, admin-modules.spec.ts and admin-modules-a11y.spec.ts create through the user API
# and that the break-glass screen then reveals. The property the specs prove is that the secret travels in ONE response and rests nowhere else, so the stage looks for exactly this string everywhere it could rest: the logs
# of the platform, the TLS edge, module 3, its workers and GoTrue, the browser run's own output and every artifact (e2e_canary_scan, e2e_canary_scan_file, e2e_infra_secrets). It is minted like the other secrets
# (masked BEFORE anything holds it) but it is given to NO container: it is not in the env file, not in a compose file and not in any service's environment. The only places it is written are this shell's variable and
# the fixtures file (mode 600, mounted read-only into the browser's container as `breakglassCanary`). It is minted when the users are made (e2e_users), which is before the first spec and after every service is up.
# Not printed. 'bgcanary-' and 32 hexadecimal digits: long enough that a log line cannot hold it by chance, and a prefix that says what it is to a person who finds one.
e2e_mint_canary() {
  local c
  c="bgcanary-$(openssl rand -hex 16)"
  printf '%s\n' "$c" | grep -qE '^bgcanary-[0-9a-f]{32}$' || die "could not mint the break-glass canary (openssl rand did not print 32 hexadecimal digits: the canary is ${#c} characters, want 41)"
  mask "$c"                                                              # masked BEFORE it is stored anywhere
  E2E_BG_CANARY="$c"
  echo "  minted for the break-glass specs: 1 canary SMTP password ('bgcanary-' and 32 random hexadecimal digits) — masked, given to no container, written only to the fixtures file, not printed"
}

# ── stage 3: the images ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
e2e_pull() {
  STAGE=build
  DC pull e2e-edge e2e-runner e2e-mail > "$WORK/e2e-pull.log" 2>&1 || { tail -15 "$WORK/e2e-pull.log" | sed 's/^/     | /'; die "the runner could not pull a digest-pinned image of docker-compose.e2e.yml (the nginx edge, the Playwright image or the mail sink): the pin is NOT changed from the runner's side, report it"; }
  echo "  the digest-pinned images are pulled: $(DC config --images 2>/dev/null | grep -E '^(nginx|axllent/mailpit|mcr\.microsoft\.com/playwright)' | sort -u | tr '\n' ' ')"
}

# ── E1: the web app, built on the runner ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# The built app (web/dist) is what the platform serves (PLATFORM_WEB_DIR): `npm ci` from the lockfile, then the same build the `web` workflow runs. `npm ci` downloads no browser (@playwright/test has no install
# script; PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD is set anyway). The Playwright the specs run with (node_modules/@playwright/test) must be the version of the image that carries the browsers, or Chromium would not start.
e2e_image_version() { sed -n 's#^[[:space:]]*image: mcr\.microsoft\.com/playwright:v\([0-9][0-9.]*\)-.*#\1#p' "$E2E_COMPOSE" | head -1; }

e2e_web() {
  STAGE=e2e-web; banner E1 "the web app: npm ci and npm run build on the runner, the Playwright package equal to the image's"
  local web="$PLATFORM_DIR/web" major want got n
  command -v node >/dev/null 2>&1 && command -v npm >/dev/null 2>&1 || die "node and npm are not on the runner's PATH: the web app cannot be built (the harness workflow sets Node up for this scope)"
  major="$(node -p 'process.versions.node.split(".")[0]' 2>/dev/null)"
  case "$major" in ''|*[!0-9]*) die "could not read the node version";; esac
  [ "$major" -ge 24 ] || die "node $major is too old: web/package.json asks for node 24 or later (engines)"
  echo "  node $(node --version), npm $(npm --version)"
  ( cd "$web" && PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 npm ci --no-audit --no-fund ) > "$WORK/e2e-npm-ci.log" 2>&1 || { tail -25 "$WORK/e2e-npm-ci.log" | sed 's/^/     | /'; die "npm ci failed in web/ (the lockfile and package.json disagree, or the registry did not answer)"; }
  ( cd "$web" && npm run build ) > "$WORK/e2e-npm-build.log" 2>&1 || { tail -40 "$WORK/e2e-npm-build.log" | sed 's/^/     | /'; die "npm run build failed in web/"; }
  [ -s "$web/dist/index.html" ] || die "web/dist/index.html is missing or empty after the build: the platform has nothing to serve"
  n="$(find "$web/dist" -type f | wc -l | tr -d ' ')"
  [ "$n" -ge 2 ] || die "web/dist holds $n file(s) after the build: an index and its assets are expected (the instrument matched nothing)"
  want="$(e2e_image_version)"; [ -n "$want" ] || die "could not read the Playwright version from the image line of docker-compose.e2e.yml"
  got="$(cd "$web" && node -p "require('./node_modules/@playwright/test/package.json').version" 2>/dev/null)"
  [ "$got" = "$want" ] || die "web/node_modules/@playwright/test is version '${got:-none}' but the digest-pinned image carries the browsers of $want: a runner and its image must be the same version (bump web/package.json, the lockfile and the image line together)"
  echo "  web/dist built: $n file(s); @playwright/test $got is the version of the pinned image; no browser was downloaded (npm ci runs no install script of Playwright)"
}

# ── E6a: the certificate ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# A self-signed certificate for the run, ECDSA P-256, valid two days, with the two names of the scope as subject alternative names (Chromium ignores the common name). The key is mode 600 in a directory
# of mode 700 owned by the run's user, which is the user the nginx container runs as. Both are thrown away with the run's temporary directory. The TLS choice and its reasons are in tests/harness/e2e/nginx.conf.
e2e_tls() {
  local d="$WORK/e2e/tls" text pub1 pub2 m
  ( umask 077; mkdir -p "$d" ) || die "could not make the certificate directory $d"
  # relative file names from inside the directory, and no path conversion for the one argument that starts with a slash: Git Bash on a Windows machine (a rehearsal) rewrites /CN=... as a drive path, a Linux runner never does
  ( umask 077; cd "$d" && export MSYS_NO_PATHCONV=1 && openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 2 -keyout tls.key -out tls.crt -subj "/CN=$E2E_APP_HOST" \
    -addext "subjectAltName=DNS:$E2E_APP_HOST,DNS:$E2E_AUTH_HOST" -addext "basicConstraints=critical,CA:FALSE" -addext "extendedKeyUsage=serverAuth" ) > "$WORK/e2e-tls.log" 2>&1 \
    || { tail -5 "$WORK/e2e-tls.log" | sed 's/^/     | /'; die "openssl could not make the run's self-signed certificate"; }
  chmod 600 "$d/tls.key"; chmod 644 "$d/tls.crt"
  [ -s "$d/tls.key" ] && [ -s "$d/tls.crt" ] || die "the certificate or its key is empty"
  text="$(openssl x509 -in "$d/tls.crt" -noout -text 2>/dev/null)"
  printf '%s\n' "$text" | grep -A1 'Subject Alternative Name' | grep -q "DNS:$E2E_APP_HOST" || die "the certificate does not carry the name $E2E_APP_HOST as a subject alternative name: Chromium would refuse it for that name"
  printf '%s\n' "$text" | grep -A1 'Subject Alternative Name' | grep -q "DNS:$E2E_AUTH_HOST" || die "the certificate does not carry the name $E2E_AUTH_HOST as a subject alternative name: Chromium would refuse it for that name"
  openssl x509 -in "$d/tls.crt" -noout -checkend 3600 >/dev/null 2>&1 || die "the certificate expires within the hour"
  pub1="$(openssl x509 -in "$d/tls.crt" -noout -pubkey 2>/dev/null | openssl sha256 2>/dev/null)"; pub2="$(openssl pkey -in "$d/tls.key" -pubout 2>/dev/null | openssl sha256 2>/dev/null)"
  [ -n "$pub1" ] && [ "$pub1" = "$pub2" ] || die "the certificate and its key are not a pair"
  if e2e_enforces_modes; then
    m="$(e2e_mode_of "$d/tls.key")"; [ "$m" = 600 ] || die "the certificate's key is mode ${m:-unknown}, expected 600"
  fi
  echo "  TLS: a per-run self-signed certificate (ECDSA P-256, 2 days) for $E2E_APP_HOST and $E2E_AUTH_HOST, its key mode 600; the browser is told to ignore the self-signed chain (ignoreHTTPSErrors), nothing else trusts it"
}

# ── E2b: GoTrue's mail sink, and one real invite through GoTrue read back from it ──────────────────────────────────────────────────────────────────────────────────────────
# Phase 7: the admin console's invite is a MAIL (GoTrue's admin POST /invite creates the login and mails the link; a mail that cannot be sent fails the invite), so the scope needs a mail server GoTrue can send to and a
# way for a spec to read what arrived (web/e2e/support/mail.ts, through E2E_MAIL_URL). e2e-mail is a Mailpit of the scope's own (docker-compose.e2e.yml: plain SMTP, no TLS, no credential: GoTrue's SMTP client
# verifies a certificate against the system roots and would refuse the development CA of module 3's smtp-sink). This function starts it and PROVES THE WHOLE PATH once, before any spec depends on it: it asks GoTrue,
# from inside GoTrue's container, to invite a throw-away address with the same call the platform makes (the service-role key as bearer and apikey, redirect_to the app), then reads the mail back from the sink's API
# and checks the link in it is under the GoTrue address of the scope and an invite. The throw-away address stays a never-confirmed login of GoTrue (busybox wget cannot DELETE, and nothing else needs it gone); it has
# no platform user, so it can never sign in. What is checked is the SHAPE of the answers: no link, token or body is printed.
E2E_MAILCHECK_ADDRESS="e2e-mailcheck@example.test"

# e2e_mailpit_read id <address> | link: stdin is one of Mailpit's answers (the list, or one message); prints the id of the first message addressed to <address>, or the first anchor of the message that goes to
# GoTrue's /verify (its entities decoded), and nothing at all when there is none or the document is not what it should be. The document is never echoed: it holds a link.
e2e_mailpit_read() {
  node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{try{const j=JSON.parse(s);if(process.argv[1]==="id"){const a=String(process.argv[2]).toLowerCase();const m=(j.messages||[]).find(m=>(m.To||[]).some(t=>String(t.Address).toLowerCase()===a));process.stdout.write(m&&typeof m.ID==="string"?m.ID:"")}else{const ent=(x)=>x.replace(/&#x([0-9a-f]+);/gi,(_,h)=>String.fromCodePoint(parseInt(h,16))).replace(/&#(\d+);/g,(_,d)=>String.fromCodePoint(Number(d))).replace(/&amp;/g,"&");const h=[...String(j.HTML||"").matchAll(/href\s*=\s*"([^"]+)"/gi)].map(x=>ent(x[1])).find(u=>u.includes("/verify?"));process.stdout.write(h||"")}}catch{}})' "$@"
}

e2e_mail() {
  STAGE=e2e-mail; banner E2b "the mail sink of GoTrue (e2e-mail) and one real invite through GoTrue, read back from it"
  local addr="$E2E_MAILCHECK_ADDRESS" body shape redirect id i mid link
  [ -n "$E2E_SERVICE" ] || die "the service-role key was not minted: e2e_mint did not run (stage 2)"
  DC up -d --no-deps --wait --wait-timeout 120 e2e-mail > "$WORK/e2e-up-mail.log" 2>&1 || e2e_fail e2e-mail "the mail sink (service e2e-mail, a Mailpit) did not start"
  DC exec -T gotrue wget -q -O /dev/null "http://e2e-mail:8025/api/v1/messages?limit=1" || e2e_fail e2e-mail "the mail sink's API does not answer from GoTrue's container (http://e2e-mail:8025/api/v1/messages): the name does not resolve on the private network, or the process is not Mailpit"
  redirect="https%3A%2F%2F$E2E_APP_HOST"
  body="$(DC exec -T gotrue wget -q -O - --header "Authorization: Bearer $E2E_SERVICE" --header "apikey: $E2E_SERVICE" --header 'Content-Type: application/json' --post-data "{\"email\":\"$addr\"}" "http://127.0.0.1:9999/invite?redirect_to=$redirect" 2>/dev/null)" \
    || e2e_fail gotrue "GoTrue refused the test invite at POST /invite: the service-role key is not accepted, or GoTrue could not SEND the mail (it answers 500 'Error sending invite email' when its SMTP client fails: GOTRUE_SMTP_HOST, GOTRUE_SMTP_PORT, the mail sink's name)"
  id="$(printf '%s' "$body" | e2e_json_get id)"; shape="$(printf '%s' "$body" | e2e_describe_body)"; body=""
  case "$id" in ????????-????-????-????-????????????) ;; *) die "GoTrue's answer to the test invite has no user id: $shape";; esac
  mid=""; i=0
  while [ "$i" -lt 20 ]; do
    mid="$(DC exec -T gotrue wget -q -O - "http://e2e-mail:8025/api/v1/messages?limit=50" 2>/dev/null | e2e_mailpit_read id "$addr")" || true
    [ -n "$mid" ] && break
    i=$((i+1)); sleep 1
  done
  [ -n "$mid" ] || e2e_fail gotrue "no mail reached the mail sink within 20 s of the test invite (GoTrue said it sent one): its SMTP settings point somewhere that does not take plain SMTP, or the sink is not the one GoTrue dials (GOTRUE_SMTP_HOST=e2e-mail, GOTRUE_SMTP_PORT=1025)"
  link="$(DC exec -T gotrue wget -q -O - "http://e2e-mail:8025/api/v1/message/$mid" 2>/dev/null | e2e_mailpit_read link)" || true
  [ -n "$link" ] || die "the mail GoTrue sent holds no link to its /verify: its default invite template changed, or the mail is not an invite"
  case "$link" in
    "$E2E_ISSUER/verify?"*) ;;
    *) die "the link in the mail GoTrue sent does not start with $E2E_ISSUER/verify? (it starts with '${link%%\?*}'): the mailer's URL path (GOTRUE_MAILER_URLPATHS_INVITE=$E2E_VERIFY_PATH) or the external URL did not reach it, and the browser could not open the link";;
  esac
  case "$link" in *"type=invite"*) ;; *) die "the link in the mail GoTrue sent is not an invite link";; esac
  case "$link" in *"redirect_to=https%3A%2F%2F$E2E_APP_HOST"*|*"redirect_to=https://$E2E_APP_HOST"*) ;; *) die "the link in the mail GoTrue sent does not send the browser to $E2E_APP_URL after the verification (the redirect GoTrue was asked for was not accepted: GOTRUE_URI_ALLOW_LIST)";; esac
  link=""
  echo "  the mail sink is up; an invite sent through GoTrue's own POST /invite (the call the platform makes) arrived there, and its link is an invite under $E2E_ISSUER/verify that sends the browser to the app (the link is not shown)"
}

# ── E3: module 1 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
e2e_m1() {
  STAGE=e2e-module1; banner E3 "module 1 (m1j) asking the fixture DNS, its vendor fallback ON and wired to its own stand-in (zbstub)"
  local ip got env_out
  mkdir -p "$WORK/jobs"
  DC up -d --no-deps --wait --wait-timeout 180 jobsdns > "$WORK/e2e-up-jobsdns.log" 2>&1 || e2e_fail jobsdns "the fixture DNS (service jobsdns: tests/harness/fx, tests/harness/jobs/dns.json) did not become healthy"
  ip="$(jobs_ip jobsdns)"
  case "$ip" in [0-9]*.[0-9]*.[0-9]*.[0-9]*) ;; *) die "could not read the address of jobsdns on $PROJECT_NET (got '$ip')";; esac
  printf 'nameserver %s\noptions timeout:2 attempts:1\n' "$ip" > "$WORK/jobs/resolv.conf"; chmod 644 "$WORK/jobs/resolv.conf"
  DC up -d --no-deps --wait --wait-timeout 180 zbstub > "$WORK/e2e-up-zbstub.log" 2>&1 || e2e_fail zbstub "module 1's own ZeroBounce stand-in (service zbstub) did not become healthy"
  DC up -d --no-deps --wait --wait-timeout 240 m1j > "$WORK/e2e-up-m1j.log" 2>&1 || e2e_fail m1j "module 1 (service m1j) did not become healthy asking the fixture DNS"
  got="$(DC exec -T m1j cat /etc/resolv.conf 2>&1)"
  printf '%s\n' "$got" | grep -qx "nameserver $ip" || die "module 1's resolv.conf does not name the fixture ($ip) as its nameserver: its answers would be the runner's"
  env_out="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$(jobs_cid m1j)" 2>/dev/null)"
  printf '%s\n' "$env_out" | grep -qx 'TM_FALLBACK_MODE=enabled' || die "module 1's container does not have TM_FALLBACK_MODE=enabled: docker-compose.e2e.yml's override did not reach it"
  printf '%s\n' "$env_out" | grep -qx 'TM_EXTERNAL_ZEROBOUNCE_BASE_URL=http://zbstub:8080' || die "module 1's container does not have the stand-in as its vendor (TM_EXTERNAL_ZEROBOUNCE_BASE_URL): its vendor would be the real one, which the network cannot reach"
  # Phase 8 (A5): module 1's OPERATOR API is mounted only when this names the SHA-256 of an operator key (docker-compose.jobs.yml, minted by jobs_mint; the platform holds the key itself, PLATFORM_M1_OPERATOR_KEY): the console's module 1 routes answer from it
  printf '%s\n' "$env_out" | grep -q '^TM_OPERATOR_KEY_HASHES=.' || die "module 1's container has no TM_OPERATOR_KEY_HASHES: its operator API is not mounted, and the console's module 1 routes would answer 'not configured' (docker-compose.jobs.yml's m1j block did not reach it)"
  echo "  fixture DNS $ip answers; module 1 (m1j) is healthy, its resolv.conf is the fixture's, its vendor fallback is ON and its vendor is the stand-in (the key is present, not shown), and its operator API is mounted (the hash of the operator key is present, not shown)"
}

# ── E3b: module 1's nodes, for the console's read-only view ──────────────────────────────────────────────────────────────────────────────────────────────────────────────
# Phase 7, chunk C8: module 1 has NO operator API, so the console shows its nodes through a read-only SECURITY DEFINER function of the install step 3b (db/install/postmodule1.sql: platform.m1_nodes()), which reads
# verify.nodes, verify.node_audits and verify.node_warmup. In this scope module 1 is configured with no node at all, so those tables are empty and the screen would show nothing real. The stage writes TWO nodes,
# as the superuser (module 1 grants its runtime role no more than it needs, and this is a fixture), with the columns of module 1's migrations 0003, 0007, 0008 and 0019:
#   e2e-node-active        status active, enabled, port25_open, promoted by its audit (e2e00000-0000-4000-8000-000000000001, green, no warning), registered an hour ago, an audit five minutes old and today's warm-up
#                          window at 3 of 50
#   e2e-node-quarantined   status quarantined, enabled, port25_open false, never promoted, its audit (e2e00000-0000-4000-8000-000000000002) red with ONE warning, ptr, ten minutes old: the quarantine list
# Module 1 never reads these rows (every statement of its control plane that touches verify.nodes names a node id from ITS configuration, and there is none: its store reads and upserts by id, never lists the
# table), so nothing here changes what module 1 does. base_url is NOT NULL and unique, a name under .test that nothing resolves; the function never returns it. The two audit rows are written with a
# statement of their own because verify.node_audits has no foreign key to the node (it must outlive it) and the order does not matter; one statement, so one transaction: all of it or none. The stage then asks the
# function itself (as the superuser: it is executable by platform_app and nobody else) and is red when it does not return these two nodes in these two states, which also proves that step 3b ran.
E2E_M1_NODES_SQL="
INSERT INTO verify.nodes (id, label, base_url, enabled, status, port25_open, last_audit_at, audit_status, registered_at, promoted_by_audit_id)
VALUES ('$E2E_M1_NODE_ACTIVE', 'E2E node (active)', 'http://$E2E_M1_NODE_ACTIVE.example.test:8080', true, 'active', true, now() - interval '5 minutes', 'green', now() - interval '1 hour', 'e2e00000-0000-4000-8000-000000000001'),
       ('$E2E_M1_NODE_QUARANTINED', 'E2E node (quarantined)', 'http://$E2E_M1_NODE_QUARANTINED.example.test:8080', true, 'quarantined', false, now() - interval '10 minutes', 'red', now() - interval '1 hour', NULL);
INSERT INTO verify.node_audits (id, node_id, audited_at, audit_status, warnings, current_host_ip)
VALUES ('e2e00000-0000-4000-8000-000000000001', '$E2E_M1_NODE_ACTIVE', now() - interval '5 minutes', 'green', '{}'::jsonb, NULL),
       ('e2e00000-0000-4000-8000-000000000002', '$E2E_M1_NODE_QUARANTINED', now() - interval '10 minutes', 'red', '{\"ptr\": \"reverse DNS does not match\"}'::jsonb, NULL);
INSERT INTO verify.node_warmup (node_id, window_start, count, cap)
VALUES ('$E2E_M1_NODE_ACTIVE', date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', 3, 50);"
E2E_M1_NODES_CHECK="SELECT count(*) FROM platform.m1_nodes() WHERE (node_id = '$E2E_M1_NODE_ACTIVE' AND status = 'active') OR (node_id = '$E2E_M1_NODE_QUARANTINED' AND status = 'quarantined')"

e2e_m1_nodes() {
  STAGE=e2e-module1-nodes; banner E3b "module 1's two nodes (one active, one quarantined, each with an audit; the active one with a warm-up window), for the console's read-only view"
  local n
  psql_su "$E2E_M1_NODES_SQL" >/dev/null || die "could not write module 1's node fixtures (verify.nodes, verify.node_audits, verify.node_warmup: the columns of module 1's migrations 0003, 0007, 0008 and 0019; a refusal here means the pinned module 1 is not the one these rows were written against)"
  n="$(psql_su "$E2E_M1_NODES_CHECK")" || die "platform.m1_nodes() could not be read: the install step 3b (db/install/postmodule1.sql, the function of Phase 7 chunk C8) has not run on this database"
  [ "$n" = 2 ] || die "platform.m1_nodes() returned $n of the 2 nodes the stage wrote, in the states it wrote them in (want 2): the function reads module 1's tables differently from the fixture, or step 3b is older than the function"
  echo "  module 1: 2 nodes written ($E2E_M1_NODE_ACTIVE: active, promoted, audit green, warm-up 3 of 50; $E2E_M1_NODE_QUARANTINED: quarantined, audit red with a ptr warning) and platform.m1_nodes() returns them"
}

# ── E4: module 2 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# e2e_describe_body: stdin is an answer's body; prints what SHAPE it has and nothing it SAYS: its size in bytes and, for a JSON object, the NAMES of its top-level keys (never a value: a body may hold a token, a
# link or a credential), or that it is empty, a JSON array or scalar, or not JSON at all (with the kind of character it starts with). This is what a red run prints when it could not read an answer.
e2e_describe_body() {
  node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{const n=Buffer.byteLength(s);if(n===0){process.stdout.write("0 bytes, empty");return}try{const j=JSON.parse(s);if(j!==null&&typeof j==="object"&&!Array.isArray(j)){const k=Object.keys(j).sort();process.stdout.write(n+" bytes, a JSON object with "+(k.length?"the keys: "+k.join(", "):"no keys"))}else{process.stdout.write(n+" bytes, a JSON "+(Array.isArray(j)?"array":j===null?"null":typeof j))}}catch{const c=s.trimStart().charAt(0);process.stdout.write(n+" bytes, NOT JSON (it starts with "+("{[<\"".includes(c)&&c!==""?"a "+c+" character":"another character")+")")}})'
}

# e2e_http_what: one phrase for the last answer of e2e_m2_call, for a message: the HTTP status, and the shape of the body (e2e_describe_body); when no status came (curl failed) what curl said.
e2e_http_what() {
  local w="HTTP $E2E_HTTP_CODE, $(printf '%s' "$E2E_HTTP_BODY" | e2e_describe_body)"
  [ "$E2E_HTTP_CODE" != 000 ] || w="$w; curl said: ${E2E_HTTP_ERR:-nothing}"
  printf '%s' "$w"
}

# e2e_m2_call <method> <path> <json body>: one request to module 2's operator surface from INSIDE module 2's container (curl, as its own health check uses). Sets E2E_HTTP_CODE (three digits, 000 when none came),
# E2E_HTTP_BODY (the WHOLE body, with every credential of the request taken out of it: it is parsed, so it is never cut) and E2E_HTTP_ERR (what curl said on its stderr, cut to 200 characters). curl's stderr is kept
# apart from the body (a warning must not become part of it) and its status is the last line, after a newline of its own (-w): the body is everything before that line, however many newlines it has. The operator
# key and the request body are on the container's command line only, never on the runner's output; a message about the answer carries its SHAPE (e2e_http_what), never its text.
e2e_m2_call() {
  local out rc
  out="$(DC exec -T m2 curl -sS -m 30 -X "$1" -H "Authorization: Bearer $M2_ADMIN_KEY" -H 'Content-Type: application/json' -d "$3" -w '\n%{http_code}' "http://127.0.0.1:8080$2" 2> "$WORK/e2e-curl.err")"; rc=$?
  E2E_HTTP_ERR="$(head -c 200 "$WORK/e2e-curl.err" 2>/dev/null | tr '\r\n' '  ')"
  E2E_HTTP_CODE="${out##*$'\n'}"
  case "$out" in *$'\n'*) E2E_HTTP_BODY="${out%$'\n'*}";; *) E2E_HTTP_BODY="";; esac
  [ -z "${SINK_PASS:-}" ] || E2E_HTTP_BODY="${E2E_HTTP_BODY//$SINK_PASS/[redacted]}"
  [ -z "${M2_ADMIN_KEY:-}" ] || E2E_HTTP_BODY="${E2E_HTTP_BODY//$M2_ADMIN_KEY/[redacted]}"
  case "$E2E_HTTP_CODE" in [0-9][0-9][0-9]) ;; *) E2E_HTTP_CODE="000";; esac
  return "$rc"
}

e2e_m2() {
  STAGE=e2e-module2; banner E4 "module 2 with its real worker and the controllable sink; its global dials set for a run of seconds"
  local d key val
  DC up -d --wait --wait-timeout 240 m2 > "$WORK/e2e-up-m2.log" 2>&1 || e2e_fail m2 "module 2 did not become healthy"
  m2w_stage_5c
  STAGE=e2e-module2
  for d in "${E2E_M2_DIALS[@]}"; do
    key="${d%%|*}"; val="${d#*|}"
    e2e_m2_call PUT "/v1/admin/config/$key" "{\"value\":$val}" || true
    [ "$E2E_HTTP_CODE" = 200 ] || e2e_fail m2 "module 2 answered $E2E_HTTP_CODE to the dial $key (want 200): $(e2e_http_what)"
  done
  echo "  module 2: ${#E2E_M2_DIALS[@]} global dials set (two failed attempts end a job, a one-second retry ladder, no pause between sends, one lane per user, a 250 ms tick)"
}

# ── E5: module 3 ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# Stage 5b of the full run, the same function (module 3's three workers, the sink, Mailpit and the From-gate's fixture DNS m3dns; its probes are made from the container GoTrue runs in). Stage 5b switches the
# From-gate OFF for the raw module 3 tests: this scope puts it back to ENFORCE against m3dns, which is what the screens' From-gate result is made of (tests/harness/m3adapter/m3dns.json answers example.test).
e2e_dial_row() {   # <config key> <jsonb value text>: the row is updated and exactly one row was
  local n
  n="$(psql_su "WITH u AS (UPDATE send_byo.config SET value = '{\"v\":$2}' WHERE key = '$1' RETURNING 1) SELECT count(*) FROM u")" || die "could not write module 3's dial $1"
  [ "$n" = 1 ] || die "module 3 has no dial $1 in send_byo.config ($n row(s) updated): the pinned module is not the one these dials were written against"
}
e2e_m3() {
  STAGE=e2e-module3; banner E5 "module 3 with its three workers and both sinks; the From-gate in ENFORCE against the fixture DNS; one lane per user, at most a second between two sends"
  local d
  DC up -d --wait --wait-timeout 240 m3 > "$WORK/e2e-up-m3.log" 2>&1 || e2e_fail m3 "module 3 did not become healthy"
  M3W_PROBE_SVC=gotrue m3w_stage_5b
  STAGE=e2e-module3
  for d in "${E2E_M3_DIALS[@]}"; do e2e_dial_row "${d%%|*}" "${d#*|}"; done
  echo "  module 3: ${#E2E_M3_DIALS[@]} dials written to send_byo.config (From-gate enforce, resolver m3dns:53, a user's sends at most a second apart on one lane)"
}

# ── E6: the platform and the TLS edge ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# The preflight, run from the Playwright image on the private network (node's fetch, the self-signed chain ignored): the platform answers through the edge; since Phase 7 THE BROWSER IS GIVEN NO KEY (no /config.json
# that carries the anon key or a GoTrue address, a policy of connect-src 'self' and nothing else); the platform's own sign-in route reaches GoTrue (a wrong password is answered 401 invalid_credentials, which the
# platform says only when GoTrue itself refused the login: the hop platform to GoTrue, its address and its anon key, is proved by a refusal); GoTrue still answers at its hosted path (the links of its mail open
# there); and the mail sink's API answers (what web/e2e/support/mail.ts reads). A red here names which hop is wrong before a spec has to.
E2E_PREFLIGHT='
const base = process.env.E2E_BASE_URL, auth = process.env.E2E_GOTRUE_URL, anon = process.env.E2E_ANON_KEY, mail = process.env.E2E_MAIL_URL
const fail = (m) => { console.error("preflight: " + m); process.exit(1) }
const call = async (u, init) => { try { return await fetch(u, { ...init, signal: AbortSignal.timeout(15000) }) } catch (e) { return fail(u + " did not answer: " + (e.cause?.code ?? e.message)) } }
const get = (u) => call(u, {})
let r = await get(base + "/readyz"); if (r.status !== 200) fail(base + "/readyz answered " + r.status + " (want 200)")
r = await get(base + "/config.json"); const cfg = await r.text()
if (cfg.includes(anon) || cfg.includes("supabase_url")) fail("/config.json still hands the browser a key or a GoTrue address: the browser must hold none (Phase 7, decision 1)")
r = await call(base + "/session/login", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ email: "preflight@example.test", password: "a-password-nobody-has" }) })
const refusal = await r.json().catch(() => null)
if (r.status !== 401 || refusal?.error?.code !== "invalid_credentials") fail(base + "/session/login answered " + r.status + (refusal?.error?.code ? " " + refusal.error.code : "") + " to a wrong password (want 401 invalid_credentials): the platform did not reach GoTrue (PLATFORM_GOTRUE_URL, PLATFORM_PUBLIC_SUPABASE_ANON_KEY) or the session routes are not served")
r = await get(auth + "/health"); if (r.status !== 200) fail(auth + "/health answered " + r.status + " (want 200): the edge does not hand /auth/v1/ to GoTrue")
r = await get(base + "/"); const csp = r.headers.get("content-security-policy") ?? ""
if (r.status !== 200) fail(base + "/ answered " + r.status + " (want 200)")
const connect = csp.split(";").map((d) => d.trim()).find((d) => d === "connect-src" || d.startsWith("connect-src "))
if (!csp.includes("default-src \x27none\x27") || connect !== "connect-src \x27self\x27") fail("the policy of / does not carry default-src none and exactly connect-src self (the browser no longer connects to GoTrue)")
if (!(r.headers.get("cache-control") ?? "").includes("no-store")) fail("/ is not Cache-Control no-store")
r = await get(mail + "/api/v1/messages?limit=1"); const box = await r.json().catch(() => null)
if (r.status !== 200 || !box || !Array.isArray(box.messages)) fail(mail + "/api/v1/messages did not answer a Mailpit list (status " + r.status + "): e2e-mail is not the mail sink the specs read")
console.log("preflight ok: " + base + " (readyz 200, no key in /config.json, a wrong password refused by GoTrue through the platform, / with its policy: connect-src self), " + auth + " (health 200) and the mail sink (a Mailpit list), reached through the TLS edge from the browser image")
'

e2e_platform() {
  STAGE=e2e-platform; banner E6 "the platform (the engine on, the app and the API from one origin) behind the TLS edge, and the hops proved from the browser's image"
  local env_out want
  e2e_tls
  DC up -d --no-deps --wait --wait-timeout 240 e2e-platform > "$WORK/e2e-up-platform.log" 2>&1 || e2e_fail e2e-platform "the platform instance did not become healthy (a dial it refuses, PLATFORM_WEB_DIR without an index.html, or a refused connection to its database; its log is above)"
  DC logs --no-color e2e-platform 2>&1 | grep -q 'unsubscribe link configured' || e2e_fail e2e-platform "the platform did not log that its unsubscribe link is configured: PLATFORM_UNSUBSCRIBE_SECRET and PLATFORM_PUBLIC_BASE_URL did not both reach it, and a send job could not be confirmed"
  DC up -d --no-deps --wait --wait-timeout 120 e2e-edge > "$WORK/e2e-up-edge.log" 2>&1 || e2e_fail e2e-edge "the TLS edge (nginx) did not become healthy (its configuration, its certificate or an upstream name that does not resolve; its log is above)"
  env_out="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$(jobs_cid gotrue)" 2>/dev/null)"
  for want in "API_EXTERNAL_URL=$E2E_ISSUER" "GOTRUE_API_EXTERNAL_URL=$E2E_ISSUER" "GOTRUE_SITE_URL=$E2E_APP_URL" "GOTRUE_JWT_ISSUER=$E2E_ISSUER" "GOTRUE_MAILER_URLPATHS_INVITE=$E2E_VERIFY_PATH" "GOTRUE_MAILER_URLPATHS_RECOVERY=$E2E_VERIFY_PATH"; do
    printf '%s\n' "$env_out" | grep -qx "$want" || die "GoTrue's container does not have ${want%%=*}=${want#*=}: docker-compose.e2e.yml's override did not reach it, so the invite links and the tokens' issuer would be the harness's plain-http names"
  done
  # Phase 7: GoTrue's mail goes to the mail sink (an empty SMTP host is a client that throws every mail away) and its TOTP factor is on
  for want in "GOTRUE_SMTP_HOST=e2e-mail" "GOTRUE_SMTP_PORT=1025" "GOTRUE_MFA_TOTP_ENROLL_ENABLED=true" "GOTRUE_MFA_TOTP_VERIFY_ENABLED=true"; do
    printf '%s\n' "$env_out" | grep -qx "$want" || die "GoTrue's container does not have ${want%%=*}=${want#*=}: docker-compose.e2e.yml's override did not reach it, so the console's invite and the recovery mail would go nowhere or the second step would not be on"
  done
  # the platform's own container: the dials of the session and the console are in it (their NAMES are said, never a value: three of them are secrets), and the dial of Phase 6 that the browser needed is gone
  env_out="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$(jobs_cid e2e-platform)" 2>/dev/null)"
  for want in "PLATFORM_GOTRUE_URL=http://gotrue:9999" "PLATFORM_IMPERSONATION_MINUTES=2" "PLATFORM_ADMIN_MFA_FRESH_SECONDS=30" "PLATFORM_ADMIN_ENROL_ATTEMPTS=100" "PLATFORM_PUBLIC_BASE_URL=$E2E_APP_URL"; do
    printf '%s\n' "$env_out" | grep -qx "$want" || die "the platform's container does not have ${want%%=*}=${want#*=}: docker-compose.e2e.yml's e2e-platform block did not reach it"
  done
  for want in PLATFORM_GOTRUE_SERVICE_KEY PLATFORM_M1_OPERATOR_KEY PLATFORM_M2_ADMIN_TOKEN PLATFORM_M3_ADMIN_TOKEN PLATFORM_PUBLIC_SUPABASE_ANON_KEY; do
    printf '%s\n' "$env_out" | grep -q "^$want=." || die "the platform's container has no value for $want (the value is a secret of this run and is not shown): docker-compose.e2e.yml's e2e-platform block did not reach it"
  done
  want="PLATFORM_PUBLIC_SUPABASE""_URL"
  if printf '%s\n' "$env_out" | grep -q "^$want="; then die "the platform's container still carries $want, the Phase 6 dial the browser needed: the browser is given no GoTrue address any more and the dial was removed"; fi
  mkdir -p "$WORK/e2e-artifacts"
  DC run --rm -T --no-deps -e NODE_TLS_REJECT_UNAUTHORIZED=0 --entrypoint node e2e-runner --input-type=module -e "$E2E_PREFLIGHT" > "$WORK/e2e-preflight.log" 2>&1 \
    || { sed 's/^/     | /' "$WORK/e2e-preflight.log" | tail -12; e2e_fail e2e-edge "the preflight from the Playwright image failed (what it says is above; the log of the edge follows)"; }
  sed 's/^/  | /' "$WORK/e2e-preflight.log" | tail -3
}

# ── E7: the users ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# One user = an invite minted by GoTrue's admin route (POST /admin/generate_link, the per-run service-role key; the returned action_link is what a spec opens in the browser) + the matching public.users row
# (as the harness's superuser, like tests/harness/jobscenario/db.go newUser) + for a funded user: credits at modules 1 and 2 through the LEDGER (kind grant, naming the first admin, the way jobscenario grants),
# an m3_enable ledger row that the platform's own reconcile loop delivers to module 3 (waited for: converged and observed active), and a dedicated pool and one account at module 2 naming the controllable
# sink's private address (module 2's operator surface; the credential is write-only). The module 3 account is NOT made: the specs add it through the screens. Nothing here prints a link, a token or a password.
e2e_user() {   # <tag> <funded: 1|0>
  local tag="$1" funded="$2" email id link body shape n m pool acct sink_ip
  email="e2e-$tag@example.test"
  body="$(DC exec -T gotrue wget -q -O - --header "Authorization: Bearer $E2E_SERVICE" --header 'Content-Type: application/json' --post-data "{\"type\":\"invite\",\"email\":\"$email\"}" http://127.0.0.1:9999/admin/generate_link 2>/dev/null)" \
    || e2e_fail gotrue "GoTrue refused the invite of the user $tag at POST /admin/generate_link (the service-role key is not accepted, or the route answered an error)"
  id="$(printf '%s' "$body" | e2e_json_get id)"; [ -n "$id" ] || id="$(printf '%s' "$body" | e2e_json_get user.id)"
  link="$(printf '%s' "$body" | e2e_json_get action_link)"; [ -n "$link" ] || link="$(printf '%s' "$body" | e2e_json_get properties.action_link)"
  shape="HTTP 200 (wget exits non-zero on an HTTP error), $(printf '%s' "$body" | e2e_describe_body)"; body=""
  case "$id" in ????????-????-????-????-????????????) ;; *) die "GoTrue's answer to the invite of the user $tag has no user id (the stage reads a top-level id, or user.id): $shape";; esac
  case "$link" in
    "$E2E_ISSUER/verify?"*) ;;
    *) die "the invite link of the user $tag does not start with $E2E_ISSUER/verify? (it starts with '${link%%\?*}'): GoTrue built the link from its external URL and the mailer's URL path (GOTRUE_MAILER_URLPATHS_INVITE=$E2E_VERIFY_PATH: an absolute path replaces the path of the external URL, so /auth/v1 must be IN it), and the browser could not open this one; the answer was: $shape";;
  esac
  case "$link" in *"type=invite"*) ;; *) die "the link GoTrue made for the user $tag is not an invite link";; esac
  # GoTrue writes redirect_to as it holds it: unencoded when it has no & = or # (internal/mailer encodeRedirectURL), so both spellings are the app's own address
  case "$link" in *"redirect_to=https%3A%2F%2F$E2E_APP_HOST"*|*"redirect_to=https://$E2E_APP_HOST"*) ;; *) die "the invite link of the user $tag does not send the browser to $E2E_APP_URL after the verification (GOTRUE_SITE_URL did not reach GoTrue)";; esac
  mask "$link"
  printf -v "E2E_ID_$tag" '%s' "$id"; printf -v "E2E_EMAIL_$tag" '%s' "$email"; printf -v "E2E_LINK_$tag" '%s' "$link"; printf -v "E2E_FUNDED_$tag" '%s' "$funded"; printf -v "E2E_M2ACCOUNT_$tag" '%s' ''
  psql_su "INSERT INTO public.users (id, auth_user_id, email) VALUES ('$id', '$id', '$email')" >/dev/null || die "could not create the platform user of $tag in public.users"
  [ "$funded" = 1 ] || { echo "  user $tag: invited, a platform user, no credits, no entitlement, no sending account"; return 0; }
  for m in m1 m2; do
    n="$(psql_su "WITH i AS (INSERT INTO platform.ledger (user_id, module_id, kind, available_delta, acting_admin_id, reason, idempotency_key) SELECT '$id'::uuid, '$m', 'grant', $E2E_CREDITS, a.id, 'the e2e scope funds its user', 'e2e-grant-$m-$id' FROM platform.admins a WHERE a.disabled_at IS NULL ORDER BY a.created_at, a.id LIMIT 1 RETURNING 1) SELECT count(*) FROM i")" || die "could not grant credits at $m to the user $tag through the ledger"
    [ "$n" = 1 ] || die "the grant at $m to the user $tag wrote $n ledger row(s), want 1 (platform.admins holds no active admin: stage 4b did not run)"
  done
  n="$(psql_su "WITH i AS (INSERT INTO platform.ledger (user_id, module_id, kind, acting_admin_id, reason, idempotency_key) SELECT '$id'::uuid, 'm3', 'm3_enable', a.id, 'the e2e scope entitles its user', 'e2e-enable-m3-$id' FROM platform.admins a WHERE a.disabled_at IS NULL ORDER BY a.created_at, a.id LIMIT 1 RETURNING 1) SELECT count(*) FROM i")" || die "could not enable module 3 for the user $tag through the ledger"
  [ "$n" = 1 ] || die "the module 3 entitlement of the user $tag wrote $n ledger row(s), want 1"
  sink_ip="$(jobs_ip smtp-ctl)"
  case "$sink_ip" in [0-9]*.[0-9]*.[0-9]*.[0-9]*) ;; *) die "could not read the address of smtp-ctl on $PROJECT_NET (got '$sink_ip'): module 2's account names the sink's private address";; esac
  e2e_m2_call POST /v1/admin/pools "{\"kind\":\"dedicated\",\"owner_user_id\":\"$id\",\"name\":\"e2e $tag\"}" || true
  [ "$E2E_HTTP_CODE" = 201 ] || e2e_fail m2 "module 2 answered $E2E_HTTP_CODE to the pool of the user $tag (want 201): $(e2e_http_what)"
  pool="$(printf '%s' "$E2E_HTTP_BODY" | e2e_json_get id)"
  case "$pool" in ????????-????-????-????-????????????) ;; *) e2e_fail m2 "module 2's answer to the pool of the user $tag has no pool id (the stage reads a top-level id, as the scenario program does): $(e2e_http_what)";; esac
  e2e_m2_call POST /v1/admin/accounts "{\"pool_id\":\"$pool\",\"smtp_host\":\"$sink_ip\",\"smtp_port\":$E2E_SINK_SMTP_PORT,\"smtp_username\":\"e2e-$tag\",\"smtp_secret\":\"$SINK_PASS\",\"from_address\":\"sender-e2e-$tag@example.test\",\"from_name\":\"Harness\",\"daily_limit\":1000}" || true
  [ "$E2E_HTTP_CODE" = 201 ] || e2e_fail m2 "module 2 answered $E2E_HTTP_CODE to the sending account of the user $tag (want 201): $(e2e_http_what)"
  acct="$(printf '%s' "$E2E_HTTP_BODY" | e2e_json_get id)"
  [ -n "$acct" ] || e2e_fail m2 "module 2's answer to the sending account of the user $tag has no account id (the stage reads a top-level id): $(e2e_http_what)"
  printf -v "E2E_M2ACCOUNT_$tag" '%s' "$acct"
  echo "  user $tag: invited, a platform user, $E2E_CREDITS credits at module 1 and at module 2 (ledger), module 3 enabled (ledger row written, delivery awaited below), module 2 pool and sending account at the sink"
}

# ── E7b: the administrators ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# Phase 7 (web/e2e/support/admin.ts describes the cast and how a spec uses each). One administrator = a GoTrue login with a password and a confirmed address (GoTrue's admin POST /admin/users: unlike the users above,
# who are INVITED and set their password through the invite, an administrator signs in at once: the specs are about the second step, not about the invite) + the matching public.users row (as the harness's
# superuser, the same INSERT as a plain user's, with GoTrue's id as id and as auth_user_id) + a row in platform.admins with a display name, made by the superuser (platform_app holds SELECT only on that table: admins
# are made out of band, platform_0002) + for the one whose state is `disabled`: the UPDATE that sets disabled_at (the row is made ACTIVE first, then disabled: nothing in the schema forbids inserting it disabled, but
# the order is the one an owner follows, and an update is what the database's own trigger on the audit log judges). NO TOTP FACTOR is made: the specs enrol one through the screen (a) or the platform's route (b).
# The rows are made AFTER the users', so the first active admin by creation time (whom the stage names as the acting admin of every credit grant, e2e_user) stays the one stage 4b made. Nothing here prints a password or a body.
e2e_admin() {   # <tag>
  local tag="$1" email id body shape name state mfa pwn pw dis n codestate cn code hash window live
  email="e2e-admin-$tag@example.test"; name="$(e2e_admin_name "$tag")"; state="$(e2e_admin_state "$tag")"; mfa="$(e2e_admin_mfa "$tag")"
  pwn="E2E_ADMIN_PW_$tag"; pw="${!pwn:-}"
  [ -n "$pw" ] || die "the administrator $tag has no password: e2e_mint did not run (stage 2)"
  body="$(DC exec -T gotrue wget -q -O - --header "Authorization: Bearer $E2E_SERVICE" --header 'Content-Type: application/json' --post-data "{\"email\":\"$email\",\"password\":\"$pw\",\"email_confirm\":true}" http://127.0.0.1:9999/admin/users 2>/dev/null)" \
    || e2e_fail gotrue "GoTrue refused to create the administrator $tag at POST /admin/users (the service-role key is not accepted, the address exists already, or the route answered an error)"
  id="$(printf '%s' "$body" | e2e_json_get id)"
  shape="HTTP 200 (wget exits non-zero on an HTTP error), $(printf '%s' "$body" | e2e_describe_body)"; body=""
  case "$id" in ????????-????-????-????-????????????) ;; *) die "GoTrue's answer to the creation of the administrator $tag has no user id (the stage reads a top-level id): $shape";; esac
  psql_su "INSERT INTO public.users (id, auth_user_id, email) VALUES ('$id', '$id', '$email')" >/dev/null || die "could not create the platform user of the administrator $tag in public.users"
  psql_su "INSERT INTO platform.admins (id, display_name) VALUES ('$id', '$name')" >/dev/null || die "could not create the platform.admins row of the administrator $tag"
  dis=false
  if [ "$state" = disabled ]; then
    psql_su "UPDATE platform.admins SET disabled_at = now() WHERE id = '$id'" >/dev/null || die "could not disable the administrator $tag (platform.admins.disabled_at)"
    dis=true
  fi
  n="$(psql_su "SELECT count(*) FROM platform.admins a JOIN public.users u ON u.id = a.id WHERE a.id = '$id' AND a.display_name = '$name' AND (a.disabled_at IS NOT NULL) = $dis AND u.is_active AND u.email = '$email'")" || die "could not read back the administrator $tag"
  [ "$n" = 1 ] || die "the administrator $tag was not stored as made (read back $n row(s), want 1: an active user with a platform.admins row of that name, $state)"
  # THE ENROLMENT CODE (Phase 8): a row for the administrators who have one, made AFTER the administrator (the table refuses a code for an administrator who is not active, and the disabled one has none). Only the SHA-256 of the
  # canonical code goes to the database (the platform compares hashes), and it is computed HERE, so that the code itself is on no command line. A live code lasts eight hours from now; an expired one was made two hours ago and
  # ended an hour ago (the table's CHECK demands an end after the start and refuses a change of the end, so the past is written at the insert). It has no issuer: nobody issued it, as for the first administrator.
  codestate="$(e2e_admin_code "$tag")"
  if [ "$codestate" != none ]; then
    cn="E2E_ADMIN_CODE_$tag"; code="${!cn:-}"
    [ -n "$code" ] || die "the administrator $tag has no enrolment code: e2e_mint did not run (stage 2)"
    hash="$(printf '%s' "$code" | sha256sum | cut -d' ' -f1)"
    printf '%s\n' "$hash" | grep -qE '^[0-9a-f]{64}$' || die "could not hash the enrolment code of the administrator $tag (sha256sum printed ${#hash} characters, want 64 hexadecimal ones)"
    if [ "$codestate" = live ]; then window="now(), now() + interval '8 hours'"; live=true; else window="now() - interval '2 hours', now() - interval '1 hour'"; live=false; fi
    psql_su "INSERT INTO platform.admin_enrolment_codes (admin_id, code_hash, created_at, expires_at) VALUES ('$id', '$hash', $window)" >/dev/null || die "could not make the enrolment code of the administrator $tag (platform.admin_enrolment_codes: the table of platform_0024, or the administrator is not active)"
    n="$(psql_su "SELECT count(*) FROM platform.admin_enrolment_codes WHERE admin_id = '$id' AND code_hash = '$hash' AND used_at IS NULL AND superseded_at IS NULL AND (expires_at > now()) = $live")" || die "could not read back the enrolment code of the administrator $tag"
    [ "$n" = 1 ] || die "the enrolment code of the administrator $tag was not stored as made (read back $n row(s), want 1: unused, not superseded, $codestate)"
  fi
  printf -v "E2E_ADMIN_ID_$tag" '%s' "$id"; printf -v "E2E_ADMIN_EMAIL_$tag" '%s' "$email"; printf -v "E2E_ADMIN_NAME_$tag" '%s' "$name"; printf -v "E2E_ADMIN_STATE_$tag" '%s' "$state"; printf -v "E2E_ADMIN_MFA_$tag" '%s' "$mfa"; printf -v "E2E_ADMIN_CODESTATE_$tag" '%s' "$codestate"
  echo "  administrator $tag: a GoTrue login with a password, a platform user, a platform.admins row ($name, $state), no second step ($mfa), enrolment code: $codestate"
}

e2e_admins() {
  local tag
  for tag in "${E2E_ADMIN_TAGS[@]}"; do e2e_admin "$tag"; done
  echo "  ${#E2E_ADMIN_TAGS[@]} administrators made (${E2E_ADMIN_TAGS[*]}); none has a TOTP factor: the specs enrol through the screens, with the one-time codes the stage wrote (a live one, or one that has already expired, for each who has one)"
}

e2e_users() {
  STAGE=e2e-users; banner E7 "the users of the specs: an invite each (GoTrue's admin route), a platform user, credits at modules 1 and 2, module 3 enabled, a sending account at module 2; then the administrators"
  local tag i ok id k n
  [ -n "$E2E_SERVICE" ] || die "the service-role key was not minted: e2e_mint did not run (stage 2)"
  e2e_mint_canary                                      # the break-glass specs' canary: minted and masked here, written to the fixtures file below, given to no container
  for tag in "${E2E_USER_TAGS[@]}"; do
    case " $E2E_FUNDED_TAGS " in *" $tag "*) e2e_user "$tag" 1;; *) e2e_user "$tag" 0;; esac
  done
  # module 3: the platform's reconcile loop (the leading instance) delivers each entitlement and reads it back from module 3's suspension route (rule 21): converged at the wanted version, observed active
  for tag in $E2E_FUNDED_TAGS; do
    id="E2E_ID_$tag"; id="${!id}"; i=0; ok=""
    while [ "$i" -lt 120 ]; do
      ok="$(psql_su "select converged_version = want_version and observed = 'active' and not want_suspended from platform.m3_sync where user_id = '$id'")" || true
      [ "$ok" = t ] && break
      i=$((i+1)); sleep 1
    done
    [ "$ok" = t ] || e2e_fail e2e-platform "the platform did not deliver module 3's entitlement of the user $tag within 120 s (platform.m3_sync is not converged and observed active): the leading instance's reconcile loop did not converge"
  done
  echo "  module 3's entitlement is delivered and observed active for every funded user"
  e2e_admins
  mkdir -p "$WORK/e2e-fixtures"; chmod 700 "$WORK/e2e-fixtures"
  # the values reach fixtures.mjs through the ENVIRONMENT of that one process (a subshell exports them; an argument would be visible to every process of the host)
  ( umask 077
    export E2E_TAGS="${E2E_USER_TAGS[*]}" E2E_APP_URL E2E_AUTH_URL E2E_ISSUER E2E_M3_SINK_HOST E2E_SINK_SMTP_PORT E2E_SINK_URL="http://smtp-ctl:8025"
    for tag in "${E2E_USER_TAGS[@]}"; do for k in ID EMAIL PW LINK FUNDED M2ACCOUNT; do n="E2E_${k}_$tag"; export "$n=${!n-}"; done; done
    export E2E_BREAKGLASS_CANARY="$E2E_BG_CANARY"   # the break-glass specs' canary: the fixtures file is the one place it is written (never a compose file, never the env file)
    export E2E_ADMINS="${E2E_ADMIN_TAGS[*]}"   # a name of its own: E2E_ADMIN_TAGS is an array, and bash does not put an array in the environment
    for tag in "${E2E_ADMIN_TAGS[@]}"; do for k in ID EMAIL PW NAME STATE MFA CODE CODESTATE; do n="E2E_ADMIN_${k}_$tag"; export "$n=${!n-}"; done; done
    node "$E2E_STAGE_DIR/fixtures.mjs" > "$WORK/e2e-fixtures/fixtures.json" 2> "$WORK/e2e-fixtures.err" ) \
    || { sed 's/^/     | /' "$WORK/e2e-fixtures.err" | head -12; die "the fixtures file could not be written (tests/harness/e2e/fixtures.mjs refused what the stage made; it names the variable, never a value)"; }
  [ -s "$WORK/e2e-fixtures/fixtures.json" ] || die "the fixtures file is empty"
  e2e_enforces_modes && { [ "$(e2e_mode_of "$WORK/e2e-fixtures/fixtures.json")" = 600 ] || die "the fixtures file is not mode 600: it holds the users' and the administrators' passwords and the users' invite links"; }
  echo "  fixtures written: ${#E2E_USER_TAGS[@]} users (${E2E_USER_TAGS[*]}) and ${#E2E_ADMIN_TAGS[@]} administrators (${E2E_ADMIN_TAGS[*]}), mode 600, mounted read-only at /fixtures in the browser's container"
}

# ── E8: the browser ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# The secrets of this run in the services' logs and in the runner's own log: the infrastructure's (minted per run: GoTrue's secret and database password, the unsubscribe secret, the service-role key, the modules'
# credentials, the database passwords) never; the users' passwords and invite links never in a LOG (they are in the traces of the artifacts, of a stack that is torn down: web/e2e/README.md says so). One value per
# line, empty ones left out (an empty pattern matches every line). Since chunk C13 (specs part 4) the list holds the BREAK-GLASS CANARY too: unlike a user's password it is in NO artifact, trace included (the specs that
# carry it switch their traces and failure pictures off and make their contexts by hand), so a hit in a file of the artifacts directory is a leak and the directory is emptied like for any infrastructure secret.
e2e_infra_secrets() {
  local v
  for v in "${GT_JWT_SECRET:-}" "${GT_DB_PASS:-}" "${E2E_UNSUB:-}" "${E2E_SERVICE:-}" "${M2_TOKEN:-}" "${M3_TOKEN:-}" "${M3_ADMIN_KEY:-}" "${M2_ADMIN_KEY:-}" "${M2_WORKER_TOKEN:-}" "${M3_WORKER_TOKEN:-}" "${M3_WORKER2_TOKEN:-}" "${M3_WORKER3_TOKEN:-}" "${SINK_PASS:-}" "${JOBS_M1K:-}" "${JOBS_M1OP:-}" "${JOBS_VENDOR:-}" "${PG_PASS:-}" "${PL_PASS:-}" "${E2E_BG_CANARY:-}"; do
    if [ -n "$v" ]; then printf '%s\n' "$v"; fi
  done
}
e2e_user_secrets() {
  local tag n v
  for tag in "${E2E_USER_TAGS[@]}"; do
    for n in "E2E_PW_$tag" "E2E_LINK_$tag"; do v="${!n:-}"; if [ -n "$v" ]; then printf '%s\n' "$v"; fi; done
  done
  for tag in "${E2E_ADMIN_TAGS[@]}"; do
    n="E2E_ADMIN_PW_$tag"; v="${!n:-}"; if [ -n "$v" ]; then printf '%s\n' "$v"; fi
    # Phase 8: the enrolment codes, in the canonical form (32 lower-case hexadecimal characters) and in the form the platform shows (upper case, eight groups of four set off by hyphens). A code is single use and the
    # stack is thrown away, so a code may be in a TRACE like a password (it is not in the infrastructure's list above), but it is in no LOG and not in the run's own output.
    n="E2E_ADMIN_CODE_$tag"; v="${!n:-}"
    if [ -n "$v" ]; then printf '%s\n' "$v"; printf '%s\n' "$v" | tr 'a-f' 'A-F' | sed 's/..../&-/g; s/-$//'; fi
  done
}

# e2e_scan_log <file> <label>: red, naming the label and never showing the file, when one of this run's secrets (infrastructure or users') or anything shaped like a JWT is in it
e2e_scan_log() {
  local f="$1" label="$2" list="$WORK/e2e-scan-list.txt"
  ( umask 077; { e2e_infra_secrets; e2e_user_secrets; } > "$list" )
  [ "$(wc -l < "$list" | tr -d ' ')" -ge 10 ] || { rm -f "$list"; die "only $(wc -l < "$list" | tr -d ' ') secret(s) of this run are known to the scan of $label: it would look for almost nothing"; }
  # a hit sets E2E_NO_DUMP: run.sh's die then does not dump the services' logs (the line that holds the secret may be in one of them, and a workflow log is public)
  if grep -qFf "$list" "$f"; then rm -f "$list"; E2E_NO_DUMP=1; die "a secret of this run appears in $label (the text is not shown: it is public)"; fi
  rm -f "$list"
  if grep -qE "$E2E_JWT_SHAPE" "$f"; then E2E_NO_DUMP=1; die "something shaped like a JWT (an access token, a key) appears in $label (the text is not shown: it is public)"; fi
}

# e2e_canary_lines <file>: prints how many LINES of the file hold the break-glass canary, and nothing else (a number: the canary is never printed). The pattern is read from a file of mode 600, never from a command
# line (a process list is readable by every process of the host). Returns non-zero, printing nothing, when the canary is not minted, the file is missing or grep printed no number: the caller says so and dies (a
# `die` inside this command substitution would end only the substitution).
e2e_canary_lines() {
  local f="$1" list="$WORK/e2e-canary.txt" n
  [ -n "${E2E_BG_CANARY:-}" ] || return 1
  [ -f "$f" ] || return 1
  ( umask 077; printf '%s\n' "$E2E_BG_CANARY" > "$list" ) || return 1
  n="$(grep -cFf "$list" "$f" 2>/dev/null)" || true       # grep -c prints the count and exits 1 when it is 0
  rm -f "$list"
  case "$n" in ''|*[!0-9]*) return 1;; esac
  printf '%s' "$n"
}

# e2e_canary_scan_file <file> <label>: red, naming the label and the NUMBER of lines and never the canary, when the file holds it. A hit sets E2E_NO_DUMP: run.sh's die then does not dump the services' logs.
e2e_canary_scan_file() {
  local n
  [ -n "${E2E_BG_CANARY:-}" ] || die "the break-glass canary is empty: e2e_mint_canary did not run (it runs when the users are made), so the scan of $2 would look for nothing"
  n="$(e2e_canary_lines "$1")" || die "the break-glass canary scan could not read $2"
  if [ "$n" != 0 ]; then E2E_NO_DUMP=1; die "the break-glass canary (the SMTP password of the account the specs revealed) appears in $2: $n line(s) (the text is not shown: it is public)"; fi
}

# e2e_canary_scan: the logs of the containers a secret could rest in (E2E_CANARY_LOGS) are read for the break-glass canary AFTER the specs ran. Red, naming only each container and the number of lines, when one holds
# it; green only when every log was read. A log that is empty has no line that holds it (the leak scan that follows asks the logs it must read to be non-empty: that is not this scan's question).
e2e_canary_scan() {
  local svc n hits="" f
  [ -n "${E2E_BG_CANARY:-}" ] || die "the break-glass canary is empty: e2e_mint_canary did not run (it runs when the users are made), so the scan of the logs would look for nothing"
  for svc in "${E2E_CANARY_LOGS[@]}"; do
    f="$WORK/e2e-canary-$svc.log"
    DC logs --no-color "$svc" > "$f" 2>&1 || { rm -f "$f"; die "could not read the log of $svc for the break-glass canary scan"; }
    n="$(e2e_canary_lines "$f")" || { rm -f "$f"; die "the break-glass canary scan could not read the log of $svc"; }
    rm -f "$f"
    if [ "$n" != 0 ]; then hits="$hits $svc ($n line(s))"; fi
  done
  if [ -n "$hits" ]; then E2E_NO_DUMP=1; die "the break-glass canary (the SMTP password of the account the specs revealed) appears in the log of:$hits (the text is not shown: it is public)"; fi
  echo "  the break-glass canary is in none of the logs of ${#E2E_CANARY_LOGS[@]} containers (${E2E_CANARY_LOGS[*]})"
}

e2e_run_tests() {
  STAGE=e2e-browser; banner E8 "the specs, in Playwright's Chromium inside the private network (one worker, no retry; screenshots, traces and the reports under \$H_WORK/e2e-artifacts)"
  local listed rc keep pick=() rep=()
  if [ -n "$E2E_REPEAT" ]; then   # the repeat mode: ONE named test, n times, no retry, one worker (the arguments are arrays: the pattern is ONE argument, never text a shell reads)
    e2e_repeat_check
    pick=(--grep "$E2E_GREP"); rep=("--repeat-each=$E2E_REPEAT" --retries=0 --workers=1)
    echo "  REPEAT MODE: the one test that matches '$E2E_GREP', $E2E_REPEAT executions, --retries=0 --workers=1 (the rest of the suite does not run)"
  fi
  mkdir -p "$WORK/e2e-artifacts"
  DC run --rm -T --no-deps e2e-runner node_modules/.bin/playwright test --list ${pick[@]+"${pick[@]}"} > "$WORK/e2e-list.log" 2>&1 || { sed 's/^/     | /' "$WORK/e2e-list.log" | tail -30; die "the specs could not be listed inside the Playwright image (web/playwright.config.ts or a spec does not load)"; }
  listed="$(sed -n 's/^Total: \([0-9][0-9]*\) test.*/\1/p' "$WORK/e2e-list.log" | tail -1)"
  case "$listed" in ''|*[!0-9]*) sed 's/^/     | /' "$WORK/e2e-list.log" | tail -10; die "the list of the specs has no 'Total: N tests' line: the instrument matched nothing";; esac
  if [ -n "$E2E_REPEAT" ]; then
    [ "$listed" = 1 ] || { sed 's/^/     | /' "$WORK/e2e-list.log" | tail -30; die "the pattern '$E2E_GREP' lists $listed test(s): the repeat mode runs exactly ONE test (narrow H_E2E_GREP to a part of its title that no other test has)"; }
    echo "  1 test is listed for the pattern; the floor of the repeat is $E2E_REPEAT executions"
  else
    [ "$listed" -ge "$E2E_MIN_TESTS" ] || die "$listed test(s) are listed, the floor of this scope is $E2E_MIN_TESTS (E2E_MIN_TESTS in tests/harness/e2e/stage.sh): a spec was lost, or the floor was raised before its specs landed"
    echo "  $listed test(s) are listed (floor $E2E_MIN_TESTS)"
  fi
  DC run --rm -T --no-deps e2e-runner node_modules/.bin/playwright test ${rep[@]+"${rep[@]}"} ${pick[@]+"${pick[@]}"} ${E2E_RUN_ARGS:-} > "$WORK/e2e-run.log" 2>&1; rc=$?
  # the runner's own text is read for secrets BEFORE it is printed (a workflow log is public), and so are the artifacts BEFORE the workflow uploads them (a hit empties the directory); the break-glass canary is asked
  # first and by itself, so that its refusal says how many lines held it (the general scan after it says only that a secret of the run is there)
  e2e_canary_scan_file "$WORK/e2e-run.log" "the browser run's own output"
  e2e_scan_log "$WORK/e2e-run.log" "the browser run's own output"
  if [ "$rc" = 0 ]; then keep=60; else keep=300; fi
  sed 's/^/  | /' "$WORK/e2e-run.log" | tail -"$keep"
  [ "$rc" = 0 ] || [ -n "$(find "$WORK/e2e-artifacts" -type f 2>/dev/null | head -1)" ] || die "the browser run failed (exit $rc) before it wrote a single artifact (the output above says why: the browser did not start, or the config did not load)"
  e2e_scan_artifacts
  if [ "$rc" != 0 ]; then e2e_jobs_state; fi
  if [ "$rc" != 0 ] && [ -n "$E2E_REPEAT" ]; then node "$E2E_STAGE_DIR/check-report.mjs" "$WORK/e2e-artifacts/results.json" "$E2E_REPEAT" "$E2E_REPEAT" --repeat="$E2E_REPEAT" || true; fi   # a failed repeat still says how many executions passed
  [ "$rc" = 0 ] || e2e_fail e2e-platform "the browser specs failed (exit $rc): what failed is above; the platform's log follows, the traces and screenshots are in the e2e-artifacts artifact"
  if [ -n "$E2E_REPEAT" ]; then
    node "$E2E_STAGE_DIR/check-report.mjs" "$WORK/e2e-artifacts/results.json" "$E2E_REPEAT" "$E2E_REPEAT" --repeat="$E2E_REPEAT" || die "the repeat run's own report does not prove it (not $E2E_REPEAT executions that all passed at their first attempt: a retry is a failure here)"
  else
    node "$E2E_STAGE_DIR/check-report.mjs" "$WORK/e2e-artifacts/results.json" "$E2E_MIN_TESTS" "$listed" || die "the browser run's own report does not prove the run (it is not the counts the list promised, or a test did not run)"
  fi
  e2e_require_shots
}

# e2e_repeat_check: the inputs of the repeat mode (they come from a dispatch form): a whole number of executions from 1 to 50, a pattern that is a part of one test's title (letters, digits, spaces and . _ , : - only), and
# no extra Playwright arguments (E2E_RUN_ARGS could undo --retries=0 or --workers=1). A repeat with no pattern would run the whole suite n times and is refused.
e2e_repeat_check() {
  case "$E2E_REPEAT" in ''|*[!0-9]*|0*) die "H_E2E_REPEAT must be a whole number of executions from 1 to 50 (got '$E2E_REPEAT')";; esac
  [ "$E2E_REPEAT" -le 50 ] || die "H_E2E_REPEAT must be a whole number of executions from 1 to 50 (got '$E2E_REPEAT')"
  [ -n "$E2E_GREP" ] || die "H_E2E_REPEAT is set and H_E2E_GREP is empty: the repeat mode runs ONE named test n times, never the whole suite n times (give the pattern, a part of the test's title)"
  case "$E2E_GREP" in *[!A-Za-z0-9\ ._,:-]*) die "H_E2E_GREP may hold only letters, digits, spaces and . _ , : - (a part of one test's title: it is handed to Playwright as one argument)";; esac
  [ -z "${E2E_RUN_ARGS:-}" ] || die "E2E_RUN_ARGS must be empty in the repeat mode: an extra argument could undo --retries=0 or --workers=1"
}

# e2e_scan_artifacts: the infrastructure's secrets are in no file of the artifacts directory, the unpacked traces and report data included; on a hit the directory is EMPTIED (the workflow uploads it whatever happens)
e2e_scan_artifacts() {
  local d="$WORK/e2e-artifacts" list="$WORK/e2e-artifacts-secrets.txt" n z=0 f hit shots
  [ -d "$d" ] || die "the artifacts directory $d does not exist"
  n="$(find "$d" -type f | wc -l | tr -d ' ')"
  [ "$n" -ge 1 ] || die "the artifacts directory is empty after the run: neither a report, a screenshot nor a trace was written (the instrument matched nothing)"
  ( umask 077; e2e_infra_secrets > "$list" )
  [ "$(wc -l < "$list" | tr -d ' ')" -ge 10 ] || { rm -f "$list"; die "only $(wc -l < "$list" | tr -d ' ') infrastructure secret(s) are known to the artifact scan: it would look for almost nothing"; }
  hit="$(grep -rIlFf "$list" "$d" 2>/dev/null | head -1)"
  if [ -n "$hit" ]; then rm -f "$list"; find "$d" -mindepth 1 -delete 2>/dev/null; die "a secret of this run's infrastructure appears in the artifact ${hit#"$d"/} (not shown; the artifacts directory was emptied so that nothing is uploaded)"; fi
  while IFS= read -r f; do
    z=$((z+1))
    command -v unzip >/dev/null 2>&1 || { rm -f "$list"; die "unzip is not installed: the traces (zip files) cannot be scanned for secrets, and an unscanned trace is not uploaded"; }
    if unzip -p "$f" 2>/dev/null | grep -qFf "$list"; then rm -f "$list"; find "$d" -mindepth 1 -delete 2>/dev/null; die "a secret of this run's infrastructure appears inside the zip ${f#"$d"/} (not shown; the artifacts directory was emptied so that nothing is uploaded)"; fi
  done < <(find "$d" -type f -name '*.zip')
  rm -f "$list"
  shots="$(find "$d/shots" -type f -name '*.png' 2>/dev/null | wc -l | tr -d ' ')"
  echo "  artifacts: $n file(s), $z zip(s) unpacked and read, $shots screenshot(s); no secret of this run's infrastructure is in any of them (the test users' passwords and tokens are, by design, in a trace of a stack that is torn down)"
}

# e2e_require_shots: the pictures the specs took (web/e2e/support/shots.ts writes one PNG per main screen into E2E_SHOTS_DIR) are at least the floor: a helper that wrote nothing is red, a gallery of zero is not a gallery
e2e_require_shots() {
  local shots floor="$E2E_MIN_SHOTS"
  [ -z "$E2E_REPEAT" ] || floor="$E2E_REPEAT_MIN_SHOTS"   # the repeat mode runs one test: its own, small floor
  shots="$(find "$WORK/e2e-artifacts/shots" -type f -name '*.png' 2>/dev/null | wc -l | tr -d ' ')"
  [ "$shots" -ge "$floor" ] || die "$shots screenshot(s) in $WORK/e2e-artifacts/shots, the floor is $floor: the specs took no picture (web/e2e/support/shots.ts), or E2E_SHOTS_DIR is not where the stage reads"
  echo "  $shots screenshot(s) in the gallery (floor $floor)"
}

# ── E9: the evidence ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# the logs of every service of the scope (the containers that are running now), read for this run's secrets and for anything shaped like a JWT; the run's own output was read at E8
e2e_secret_leak() {
  STAGE=e2e-leak
  local svc f=0
  [ -n "$E2E_UNSUB" ] && [ -n "$GT_JWT_SECRET" ] || die "the secrets of this run are empty: the leak scan would look for nothing"
  e2e_canary_scan                                  # the break-glass canary first: its refusal names the container and the number of lines (the general scan below says only that a secret is there)
  for svc in "${E2E_SERVICES[@]}"; do
    [ "$svc" = postgres ] && continue
    DC logs --no-color "$svc" > "$WORK/e2e-leak-$svc.log" 2>&1 || die "could not read the log of $svc"
    case "$svc" in gotrue|e2e-platform|m1j|m2|m3) [ -s "$WORK/e2e-leak-$svc.log" ] || die "the log of $svc, which the leak check must read, is empty: the instrument matched nothing";; esac
    e2e_scan_log "$WORK/e2e-leak-$svc.log" "the log of $svc"
    f=$((f+1)); rm -f "$WORK/e2e-leak-$svc.log"
  done
  echo "  none of this run's secrets (the infrastructure's and the users'), nor anything shaped like a JWT, appears in the logs of $f services or in the browser run's own output"
}

e2e_exposure() {
  STAGE=exposure; banner 8 "scope e2e: no service publishes a port; the network is internal"
  local ids id pb cnt=0
  DC ps --all --format json > "$WORK/ps.json" || die "docker compose ps failed"
  bash "$HERE/check-exposure.sh" "$WORK/ps.json" "${E2E_SERVICES[@]}" || die "a service is reachable from outside the network"
  [ "$(docker network inspect "$PROJECT_NET" -f '{{.Internal}}')" = true ] || die "$PROJECT_NET is not an internal network"
  ids="$(DC ps -q)"; [ -n "$ids" ] || die "no running containers to inspect"
  for id in $ids; do
    pb="$(docker inspect -f '{{json .HostConfig.PortBindings}}' "$id")"; cnt=$((cnt+1))
    case "$pb" in '{}'|'null') ;; *) die "container $(docker inspect -f '{{.Name}}' "$id") has host port bindings: $pb";; esac
  done
  echo "  second instrument: $cnt containers inspected, none has a host port binding; network $PROJECT_NET internal=true"
}

# ── the scope ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# H_SCOPE=e2e: Postgres, the four migration chains, the install step after module 1's and the first admin (stages 1-4b ran), then the stages above and nothing else. It never returns (it exits with the run's own
# status; the EXIT trap tears the stack down).
e2e_scope_run() {
  STAGE=services; banner E0 "scope e2e: a real browser, a real GoTrue, modules 1, 2 and 3 with their workers, the sink and ONE platform instance serving the app and the API from one origin (nothing is published)"
  # the host directories the compose file bind-mounts are made HERE, by the run's user, before any container is started: a bind mount of a path that does not exist is created by Docker as a directory of root,
  # which the run's user could neither fill (the fixtures) nor chmod (the first runner container is the preflight, long before the users exist)
  mkdir -p "$WORK/e2e-artifacts" "$WORK/e2e-fixtures"; chmod 700 "$WORK/e2e-fixtures"
  e2e_web
  gotrue_stage
  e2e_mail
  e2e_m1
  e2e_m1_nodes
  e2e_m2
  e2e_m3
  e2e_platform
  e2e_users
  e2e_run_tests
  e2e_secret_leak
  e2e_exposure
  STAGE=done
  echo
  echo "================ NOT CHECKED (scope e2e: what this run did not and could not vouch for)"
  e2e_not_checked
  echo
  local ran; ran="$(sed -n 's/^Total: \([0-9][0-9]*\) test.*/\1/p' "$WORK/e2e-list.log" | tail -1) browser tests passed"; [ -z "$E2E_REPEAT" ] || ran="the one test that matches '$E2E_GREP' passed $E2E_REPEAT of $E2E_REPEAT executions with no retry (REPEAT MODE: the rest of the suite did not run)"
  echo "HARNESS RESULT: GREEN (scope e2e: $ran in Chromium against the real stack; $(find "$WORK/e2e-artifacts/shots" -type f -name '*.png' 2>/dev/null | wc -l | tr -d ' ') screenshot(s) in the e2e-artifacts artifact)"
  exit 0
}

e2e_not_checked() {
  cat <<'EOF'
  - ONE browser engine: Chromium, the build the pinned Playwright image carries. Firefox, WebKit, Safari, mobile browsers and any other Chromium version are not exercised, and neither is a viewport other than Playwright's desktop default.
  - TLS is a per-run SELF-SIGNED certificate on an nginx sidecar, and the browser is told to ignore the chain (ignoreHTTPSErrors): the public edge, a real certificate chain, HSTS, HTTP/2 and the client address behind a real proxy are Phase 8's.
    The platform's own code serves plain http behind it (it has no TLS of its own), as it will in production behind the edge.
  - GoTrue's mail goes to a Mailpit of its own (e2e-mail) over PLAIN SMTP with no TLS and no credential: a real mail provider, SMTP over TLS or with authentication, a bounce, a spam folder and the delivery of an invite or a recovery
    mail to a real inbox are not exercised (the owner's smoke test, Docs/phase-7-spec.md "Not checked"). The stage's own users and administrators are made by GoTrue's admin routes, which send no mail (their invite links are minted, not mailed).
    GoTrue's asymmetric keys and JWKS endpoint, SSO, social logins, phone and WebAuthn factors and recovery codes are not exercised; the one second step that is, is TOTP (tests/harness/gotrue/stage.sh says the rest).
  - the administrators are eight (a, b, nomfa, disabled, c1, c2, late, att) and module 1 holds two node rows the stage wrote: the console's screens are exercised against them, not against a fleet; module 1's nodes are read, never acted on (it has no operator API),
    and its two rows are fixtures of the stage (module 1 never reads them, as its configuration names no node).
  - the fixtures are a handful of users (four) with large balances: a user with a low balance is made by a spec, not by the stage; a real customer's volume (lists near the engine's limit, hundreds of jobs, hours-long runs) is not exercised.
  - module 1 answers from a FIXTURE DNS and an unwired SMTP stage (names under .test: NXDOMAIN is invalid/no_mx, free.example.test has an MX and is risky/plausible, provider.example.test is routed to the vendor stand-in): a valid, a catch-all,
    a greylisted or a cached answer never occurs. The vendor is module 1's own ZeroBounce STAND-IN, never the real service.
  - modules 2 and 3 send to the CONTROLLABLE SINK (and Mailpit): never a real mailbox provider, never a bounce that comes back later, a spam folder, a reply or an open; the From-gate answers from a fixture DNS (tests/harness/m3adapter/m3dns.json:
    example.test is aligned, a name outside the fixture is not).
  - the unsubscribe link is opened by the browser at the platform's https name behind the edge: how a recipient's mail client, a provider's one-click POST or a link scanner reaches it is not exercised.
  - the traces of a FAILED test hold the test users' passwords and tokens (Playwright records every request and every typed value): they belong to a stack that is torn down when the run ends, and the stage reads every artifact for the
    infrastructure's secrets (the JWT secret, the service-role key, the unsubscribe secret, the modules' credentials, the database passwords) and empties the directory on a hit; it cannot read a PNG's pixels.
  - the break-glass canary (the SMTP password the specs reveal) is looked for as TEXT: in the logs of the platform, the TLS edge, module 3 and its three workers and GoTrue, in the run's own output and in every file of the
    artifacts (the traces unpacked). It is not looked for in the pixels of a picture (the specs mask the field and switch their failure pictures off), in any ENCODED form (the base64 of an SMTP AUTH line, a
    URL-encoded copy), in module 3's database (where it is stored encrypted, by design), in the memory of a process, in the browser's memory or in the clipboard of a person who presses Copy; that the screen
    removes it from the page after 60 seconds is proved in the DOM, not in the browser's heap.
  - the specs run with ONE worker and no retry: a race that only two browsers at once would show is not exercised; accessibility is checked by axe-core (WCAG 2 A and AA rules, contrast included) on the screens the specs open, which is an automated
    subset of what a person with assistive technology would find.
  - the REPEAT MODE (H_E2E_REPEAT, Phase 8 chunk A1b) runs ONE named test n times, one after the other, in one worker, on one stack that the earlier executions have already used: it shows that this test passes n times in a row
    there, not that the rest of the suite is green in that run, and not that the test passes on a stack that has never run anything else; a test whose first run alone is its race is not caught by a repeat that starts it again on a warm stack.
EOF
  echo "NOT CHECKED: any browser but Chromium, a real certificate and the public edge, a real mail provider (GoTrue's mail goes to a plain-SMTP sink), a real mailbox provider, real DNS, a large account, a second worker, what automated accessibility rules cannot see"
}
