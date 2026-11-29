#!/usr/bin/env bash
# check-runbook-selftest.sh — proves scripts/check-runbook.sh goes red, FOR THE REASON IT NAMES, on every way the four operational documents can be wrong, and green on a right set.
# Every case builds a throwaway tree, runs the real gate on it and asserts the exit code AND a fragment of the printed reason (class 10: a reject case that fails for another reason is no proof). Paired controls (a
# thing that looks like a fault and is not one) must stay green. The last case runs a reject case against a gate that always passes: it must register as misbehaving, so the cases above can fail.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; GATE="$HERE/check-runbook.sh"
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
n=0; bad=0
t() { n=$((n+1)); }
# strings that a public repository must never hold are built at run time (the personal-details gate reads this file too)
PUBIP="$(printf '%s.%s.%s.%s' 8 8 4 4)"; DRV="$(printf '%s%s' D :)"; HEX40="$(printf 'abcdef%.0s' 1 2 3 4 5 6 7 | cut -c1-40)"

# good_tree DIR: a minimal tree the gate accepts
good_tree() {
  d="$1"; rm -rf "$d"; mkdir -p "$d/Docs" "$d/internal/alerts" "$d/internal/migrate" "$d/cmd/platform-migrate" "$d/deploy"
  cat > "$d/Docs/runbook.md" <<'EOF'
# Runbook

**Status:** a test fixture.

See [the checklist](go-live-checklist.md), [the onboarding](onboarding-runbook.md) and [the terms](terms-disclosures-draft.md#section-two).
The dial PLATFORM_HTTP_ADDR is in the service reference, PLATFORM_MIGRATE_ALLOW_DOWN is the migrator's and PLATFORM_DOMAIN is the bundle's.
Example addresses 192.0.2.10 and 127.0.0.1 are allowed.

## Incidents

### `job_stale`

What it means.

### `module_down`

What it means.

### `test`

What it means.

## Commands

```
# a comment that names platform-migrate frobnicate is not a command
docker compose --profile setup run --rm setup-platform status
docker compose --profile setup run --rm setup-platform create-first-admin --auth-user-id X --display-name Y
platform-migrate up
```
EOF
  cat > "$d/Docs/go-live-checklist.md" <<'EOF'
# Go-live checklist

**Status:** a test fixture. See [the runbook](runbook.md).

1. [ ] **One.** Who: owner. Do it. Evidence: somewhere.
2. [ ] **Two.** Who: operator. Do it at L+14 with retention_mode. Evidence: somewhere.
3. [ ] **Three.** Who: owner. The shadow safeguards at L+28 with account_purge_mode. Evidence: somewhere.
EOF
  cat > "$d/Docs/onboarding-runbook.md" <<'EOF'
# Onboarding

**Status:** a test fixture. See [the runbook](runbook.md).
EOF
  cat > "$d/Docs/terms-disclosures-draft.md" <<'EOF'
# Terms

**DRAFT, legal review recommended; not legal advice**

**Status:** a test fixture.

## Section two

Text.
EOF
  cat > "$d/internal/alerts/alerts.go" <<'EOF'
package alerts

type Alert struct {
	Kind string
}

const (
	KindJobStale   = "job_stale"
	KindModuleDown = "module_down"
	KindTest       = "test"
)
EOF
  printf '| `PLATFORM_HTTP_ADDR` | :8080 |\n| `PLATFORM_LOG_LEVEL` | info |\n' > "$d/Docs/config-reference.md"
  printf '| `PLATFORM_MIGRATE_ALLOW_DOWN` | false |\n' > "$d/Docs/migrator-reference.md"
  printf 'PLATFORM_DOMAIN=\n' > "$d/deploy/.env.example"
  printf 'package main\n\nfunc usage() {\n\t`usage:\n  platform-migrate up                    apply\n  platform-migrate create-first-admin --auth-user-id X\n  platform-migrate status                show`\n}\n' > "$d/cmd/platform-migrate/main.go"
  printf 'package migrate\n\nconst (\n\tCmdUp = "up"\n\tCmdStatus = "status"\n\tCmdCreateFirstAdmin = "create-first-admin"\n)\n' > "$d/internal/migrate/config.go"
}

# expect NAME DIR WANT_RC FRAGMENT [gate arguments...]
expect() {
  t; name="$1"; d="$2"; want="$3"; frag="$4"; shift 4
  out="$(bash "$GATE" --root "$d" "$@" 2>&1)"; rc=$?
  if [ "$rc" != "$want" ]; then echo "  FAIL $name: exit $rc, want $want"; echo "$out" | sed 's/^/     | /'; bad=$((bad+1)); return; fi
  if [ -n "$frag" ] && ! printf '%s\n' "$out" | grep -qF -- "$frag"; then echo "  FAIL $name: exit $rc but the output lacks '$frag'"; echo "$out" | sed 's/^/     | /'; bad=$((bad+1)); return; fi
  echo "  ok   $name"
}

D="$TMP/t"

# ---- green, and what it prints -------------------------------------------------------------------------------------------------------------------------------------------------------------------
good_tree "$D"; expect "a right tree is green" "$D" 0 "check-runbook: OK"
good_tree "$D"; expect "the green run states its counts" "$D" 0 "3 alert kind(s) held to subsections"
good_tree "$D"; expect "the green run counts the anchors it resolved" "$D" 0 "(1 anchor(s))"
good_tree "$D"; expect "the green run counts the migrator command lines" "$D" 0 "3 migrator command line(s)"
good_tree "$D"; expect "the green run prints what it did not check" "$D" 0 "NOT CHECKED: that the prose is true"

# ---- 0. subjects and status lines ------------------------------------------------------------------------------------------------------------------------------------------------------------
for f in runbook go-live-checklist onboarding-runbook terms-disclosures-draft; do
  good_tree "$D"; rm "$D/Docs/$f.md"; expect "Docs/$f.md is missing" "$D" 1 "Docs/$f.md does not exist"
done
good_tree "$D"; : > "$D/Docs/runbook.md"; expect "the runbook is empty (the subject is empty)" "$D" 1 "is empty: the gate matched nothing"
for f in runbook go-live-checklist onboarding-runbook; do
  good_tree "$D"; sed -i '/^\*\*Status:/d' "$D/Docs/$f.md"; expect "Docs/$f.md has no status line" "$D" 1 "Docs/$f.md has no status line"
done
good_tree "$D"; mkdir -p "$TMP/nodir"; rm -rf "$TMP/nodir"; expect "the root is not a directory" "$TMP/nodir" 1 "is not a directory"

# ---- a. alert kinds ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
good_tree "$D"; sed -i '/^### `module_down`/d' "$D/Docs/runbook.md"; expect "a kind has no subsection" "$D" 1 "has no subsection (a heading that names \`module_down\`"
good_tree "$D"; sed -i 's/^### `module_down`/The kind `module_down` is described in prose only./' "$D/Docs/runbook.md"; expect "a kind named only in prose, not in a heading, is not a subsection" "$D" 1 "has no subsection (a heading that names \`module_down\`"
good_tree "$D"; sed -i 's/^### `module_down`/### module_down (no backticks)/' "$D/Docs/runbook.md"; expect "a heading that names the kind without backticks does not count" "$D" 1 "has no subsection (a heading that names \`module_down\`"
good_tree "$D"; sed -i 's/^\tKindTest .*/&\n\tKindDiskNew = "disk_new"/' "$D/internal/alerts/alerts.go"; expect "a kind added to the code and not to the runbook" "$D" 1 "names \`disk_new\` in backticks) for the alert kind disk_new"
good_tree "$D"; printf 'package alerts\n' > "$D/internal/alerts/alerts.go"; expect "alerts.go yields no kind (the instrument matched nothing)" "$D" 1 "found 0 Kind constant(s)"
good_tree "$D"; expect "the kind floor can be raised" "$D" 1 "fewer than the floor of 5" --min-kinds 5
good_tree "$D"; rm "$D/internal/alerts/alerts.go"; expect "alerts.go is missing" "$D" 1 "internal/alerts/alerts.go does not exist"

# ---- b. dials --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
good_tree "$D"; printf '\nSet PLATFORM_NOT_A_DIAL to taste.\n' >> "$D/Docs/runbook.md"; expect "an unknown dial in the runbook" "$D" 1 "PLATFORM_NOT_A_DIAL is named in none of"
good_tree "$D"; printf '\nSet PLATFORM_ALSO_NOT_A_DIAL.\n' >> "$D/Docs/go-live-checklist.md"; expect "an unknown dial in the checklist" "$D" 1 "Docs/go-live-checklist.md:"
good_tree "$D"; printf '\nSet PLATFORM_ALSO_NOT_A_DIAL.\n' >> "$D/Docs/terms-disclosures-draft.md"; expect "an unknown dial in the terms draft" "$D" 1 "Docs/terms-disclosures-draft.md:"
good_tree "$D"; : > "$D/Docs/migrator-reference.md"; expect "a dial defined only in the migrator reference is red once that reference stops defining it" "$D" 1 "PLATFORM_MIGRATE_ALLOW_DOWN is named in none of"
good_tree "$D"; : > "$D/deploy/.env.example"; expect "a dial defined only in the bundle's example is red once the example stops defining it" "$D" 1 "PLATFORM_DOMAIN is named in none of"
good_tree "$D"; : > "$D/Docs/config-reference.md"; : > "$D/Docs/migrator-reference.md"; : > "$D/deploy/.env.example"; expect "no dial source names any dial (the list the documents are held to is empty)" "$D" 1 "together name no PLATFORM_* dial"

# ---- c. migrator subcommands ----------------------------------------------------------------------------------------------------------------------------------------------------------------------
good_tree "$D"; printf '\n```\nplatform-migrate frobnicate\n```\n' >> "$D/Docs/runbook.md"; expect "a bogus platform-migrate subcommand in a fenced block" "$D" 1 "names the platform-migrate subcommand 'frobnicate'"
good_tree "$D"; printf '\n```\ndocker compose --profile setup run --rm setup-platform frobnicate --x\n```\n' >> "$D/Docs/go-live-checklist.md"; expect "a bogus setup-platform subcommand in a fenced block" "$D" 1 "names the platform-migrate subcommand 'frobnicate'"
good_tree "$D"; printf '\nIn prose, platform-migrate frobnicate is not a command line.\n' >> "$D/Docs/runbook.md"; expect "(control) the same word in prose, outside a fence, is not read" "$D" 0 "check-runbook: OK"
good_tree "$D"; printf '\n```\n  platform-migrate   status\n```\n' >> "$D/Docs/runbook.md"; expect "(control) a real subcommand with odd spacing is green" "$D" 0 "check-runbook: OK"
good_tree "$D"; rm "$D/cmd/platform-migrate/main.go"; expect "the migrator source is missing" "$D" 1 "cmd/platform-migrate/main.go does not exist"
good_tree "$D"; printf 'package main\n' > "$D/cmd/platform-migrate/main.go"; printf 'package migrate\n' > "$D/internal/migrate/config.go"; expect "the migrator source yields no subcommand" "$D" 1 "found 1 platform-migrate subcommand(s)"
good_tree "$D"; sed -i '/setup-platform\|platform-migrate up/d' "$D/Docs/runbook.md"; expect "no migrator command line anywhere (the instrument matched nothing)" "$D" 1 "no command line of a fenced block names platform-migrate or setup-platform"

# ---- d. the checklist --------------------------------------------------------------------------------------------------------------------------------------------------------------------------
for s in 'L+14' 'L+28' 'retention_mode' 'account_purge_mode'; do
  good_tree "$D"; sed -i "s/$s/REMOVED/g" "$D/Docs/go-live-checklist.md"; expect "the checklist lacks '$s'" "$D" 1 "lacks the dated promotion string '$s'"
done
good_tree "$D"; sed -i 's/The shadow safeguards/The safeties/' "$D/Docs/go-live-checklist.md"; expect "the checklist lacks the shadow safeguards item" "$D" 1 "lacks the item for the shadow safeguards"
good_tree "$D"; sed -i 's/^2\. \[ \] /2. /' "$D/Docs/go-live-checklist.md"; expect "an item has no box" "$D" 1 "item 2 has no checkbox"
good_tree "$D"; sed -i 's/Who: operator\./By somebody./' "$D/Docs/go-live-checklist.md"; expect "an item does not say who" "$D" 1 "item 2 does not say who does it"
good_tree "$D"; sed -i 's/Who: owner\./Who: nobody./' "$D/Docs/go-live-checklist.md"; expect "an item names a who that is neither owner nor operator" "$D" 1 "does not say who does it"
good_tree "$D"; sed -i '2s/ Evidence: somewhere\.//' "$D/Docs/go-live-checklist.md"; sed -i 's/^\(2\. .*\) Evidence: somewhere\.$/\1/' "$D/Docs/go-live-checklist.md"; expect "an item does not say where the evidence is" "$D" 1 "item 2 does not say where the evidence is"
good_tree "$D"; sed -i 's/^3\. /4. /' "$D/Docs/go-live-checklist.md"; expect "the numbering has a gap" "$D" 1 "item number 4 follows 2"
good_tree "$D"; sed -i 's/^3\. /2. /' "$D/Docs/go-live-checklist.md"; expect "the numbering repeats a number" "$D" 1 "item number 2 follows 2"
good_tree "$D"; expect "the item floor can be raised" "$D" 1 "fewer than the floor of 5" --min-items 5
good_tree "$D"; sed -i '/^[0-9]\. /d' "$D/Docs/go-live-checklist.md"; expect "the checklist holds no item (the instrument matched nothing)" "$D" 1 "has 0 numbered item(s)"

# ---- e. the draft banner ---------------------------------------------------------------------------------------------------------------------------------------------------------------------
good_tree "$D"; sed -i '/^\*\*DRAFT/d' "$D/Docs/terms-disclosures-draft.md"; expect "the terms draft lacks its banner" "$D" 1 "lacks the banner"
good_tree "$D"; sed -i 's/^\*\*DRAFT, legal review recommended; not legal advice\*\*/DRAFT, legal review recommended; not legal advice/' "$D/Docs/terms-disclosures-draft.md"; expect "the banner is not in bold" "$D" 1 "lacks the banner"
good_tree "$D"; { printf '# Terms\n\n**Status:** x\n\n\n\n\n\n'; printf '**DRAFT, legal review recommended; not legal advice**\n'; } > "$D/Docs/terms-disclosures-draft.md"; expect "the banner stands below the first 6 lines" "$D" 1 "lacks the banner"

# ---- f. links ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
good_tree "$D"; printf '\nSee [gone](no-such-page.md).\n' >> "$D/Docs/runbook.md"; expect "a link to a file that does not exist" "$D" 1 "the link 'no-such-page.md' does not resolve"
good_tree "$D"; printf '\nSee [gone](terms-disclosures-draft.md#no-such-heading).\n' >> "$D/Docs/runbook.md"; expect "a link to an anchor that does not exist" "$D" 1 "names an anchor that no heading of"
good_tree "$D"; printf '\nSee [here](#nowhere-in-this-file).\n' >> "$D/Docs/runbook.md"; expect "a same-file anchor that does not exist" "$D" 1 "names an anchor that no heading of"
good_tree "$D"; printf '\nSee [incidents](#incidents).\n' >> "$D/Docs/runbook.md"; expect "(control) a same-file anchor that exists is green" "$D" 0 "check-runbook: OK"
good_tree "$D"; printf '\nSee [module](../coldmail-verify/Docs/operator-runbook.md).\n' >> "$D/Docs/runbook.md"; expect "a link into another repository" "$D" 1 "points into another repository"
good_tree "$D"; printf '\nSee [site](https://example.test/x#frag) and a fenced link:\n```\n[x](no-such.md)\n```\n' >> "$D/Docs/runbook.md"; expect "(control) an https link, and a link-shaped text inside a fence, are not read" "$D" 0 "check-runbook: OK"
good_tree "$D"; sed -i 's/\[the checklist\](go-live-checklist.md), \[the onboarding\](onboarding-runbook.md) and \[the terms\](terms-disclosures-draft.md#section-two)/no links/' "$D/Docs/runbook.md"; sed -i 's/\[the runbook\](runbook.md)/the runbook/' "$D/Docs/go-live-checklist.md" "$D/Docs/onboarding-runbook.md"; expect "no link at all (the instrument matched nothing)" "$D" 1 "no relative link found"

# ---- g. nothing real ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------
good_tree "$D"; printf '\nThe host is %s today.\n' "$PUBIP" >> "$D/Docs/runbook.md"; expect "a public IPv4 address" "$D" 1 "the IPv4 address $PUBIP is outside the documentation ranges"
good_tree "$D"; printf '\nThe host is %s.\n' "$PUBIP" >>"$D/Docs/onboarding-runbook.md"; expect "a public IPv4 address at the end of a sentence" "$D" 1 "Docs/onboarding-runbook.md:"
good_tree "$D"; printf '\nUse 198.51.100.7 and 203.0.113.9 and 192.0.2.200 and 0.0.0.0.\n' >> "$D/Docs/runbook.md"; expect "(control) the three documentation ranges, loopback and 0.0.0.0 are green" "$D" 0 "check-runbook: OK"
good_tree "$D"; printf '\nVersion 1.2.3.4.5 and 999.1.1.1 and v1.2.3.4 are not addresses.\n' >> "$D/Docs/runbook.md"; expect "(control) a five-part version, an octet over 255 and a v-prefixed version are not read as addresses" "$D" 0 "check-runbook: OK"
good_tree "$D"; printf '\nLook in 10.1.2.3 for it.\n' >> "$D/Docs/runbook.md"; expect "a private address is not a documentation address either" "$D" 1 "the IPv4 address 10.1.2.3 is outside"
good_tree "$D"; printf '\nThe file is at %s\\work\\project\\x.\n' "$DRV" >> "$D/Docs/runbook.md"; expect "a drive-letter path" "$D" 1 "a drive-letter or Windows path"
good_tree "$D"; printf '\nSee https://example.test/path and the label x:y.\n' >> "$D/Docs/runbook.md"; expect "(control) a URL and a label with a colon are not a drive path" "$D" 0 "check-runbook: OK"
good_tree "$D"; printf '\nSee commit `abcdef1234567` here.\n' >> "$D/Docs/runbook.md"; expect "a backticked hexadecimal string" "$D" 1 "looks like a commit"
good_tree "$D"; printf '\nThe number `2592000` is read as one by platform-check.\n' >> "$D/Docs/go-live-checklist.md"; expect "a backticked number of 7 digits is hexadecimal-shaped too" "$D" 1 "looks like a commit"
good_tree "$D"; printf '\nThe key is %s today.\n' "$HEX40" >>"$D/Docs/runbook.md"; expect "a bare 40-character hexadecimal string" "$D" 1 "a bare 40-character hexadecimal string"
good_tree "$D"; printf '\nNames `retention_mode` and `abcdefgz` and `L+14` are not hexadecimal.\n' >> "$D/Docs/runbook.md"; expect "(control) backticked words that are not hexadecimal are green" "$D" 0 "check-runbook: OK"

# ---- usage ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
t; out="$(bash "$GATE" --bogus 2>&1)"; rc=$?
if [ "$rc" = 2 ] && printf '%s' "$out" | grep -qF "unknown argument"; then echo "  ok   an unknown argument is a usage error (exit 2)"; else echo "  FAIL unknown argument: exit $rc"; bad=$((bad+1)); fi
t; out="$(bash "$GATE" --min-kinds x 2>&1)"; rc=$?
if [ "$rc" = 2 ] && printf '%s' "$out" | grep -qF "are numbers"; then echo "  ok   a non-numeric floor is a usage error (exit 2)"; else echo "  FAIL non-numeric floor: exit $rc"; bad=$((bad+1)); fi

# ---- the control: the selftest itself must be able to fail ---------------------------------------------------------------------------------------------------------------------------
t; good_tree "$D"; rm "$D/Docs/runbook.md"
fake="$TMP/always-ok.sh"; printf '#!/usr/bin/env bash\necho "check-runbook: OK"\nexit 0\n' > "$fake"
REAL_GATE="$GATE"; GATE="$fake"; before=$bad
expect "(control) a missing runbook, against a gate that always passes" "$D" 1 "Docs/runbook.md does not exist" > /dev/null
GATE="$REAL_GATE"
if [ "$bad" -gt "$before" ]; then bad="$before"; echo "  ok   control: a gate that always passes makes the 'missing runbook' case misbehave, so the cases above can fail"; else echo "  FAIL control: the selftest did not notice a gate that always passes"; bad=$((bad+1)); fi

echo "selftest: $n cases"
[ "$n" -ge 60 ] || { echo "check-runbook-selftest: RED — only $n cases ran (minimum 60)"; exit 1; }
[ "$bad" -eq 0 ] || { echo "check-runbook-selftest: RED — $bad case(s) misbehaved"; exit 1; }
echo "check-runbook-selftest: OK"
