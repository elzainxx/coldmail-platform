#!/usr/bin/env bash
# check-switch-writers-selftest.sh — proves scripts/check-switch-writers.sh is green on a tree whose only writers of the switch tables are the two database functions, called from their one place each (admin.Store.SetSwitch,
# which begins with actor.RequireWritable, goes through s.Tx, calls platform.switch_set and writes its audit row with WriteAuditIn; and switches.Store.SetPrior), and RED, FOR THE REASON IT NAMES, on each other way a switch
# can be changed: a write statement in Go or in an install script, a write in a later migration, a call of either function from another file, a SetSwitch that lost one of its four steps or has them in the wrong order, a
# sanctioned caller that is gone, and a matcher that cannot read a file. Every case builds a throwaway tree (a stand-in for the repository root) in a temp directory, so it needs no database, no Go toolchain and no checkout.
# Every reject case asserts the printed REASON as well as the exit code (class 10). The selftest has a hard minimum number of cases, and a CONTROL proves it can say "no": a gate that always exits 0, a gate that fails
# without a reason, and two wrong expectations must each be reported as a mismatch.
set -u
export LC_ALL=C
HERE="$(cd "$(dirname "$0")" && pwd)"; GATE="$HERE/check-switch-writers.sh"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
MIN_CASES=40; cases=0; ok=0; bad_expect=0

SETF=internal/admin/switches.go
PRIF=internal/switches/store.go
WTAIL="— the switches are written only by platform.switch_set (admin.Store.SetSwitch: an active administrator, with its audit row in the same transaction) and platform.switch_prior_set (switches.Store.SetPrior), and the history by a trigger"
wr() { printf '%s:%s: write to platform.%s (%s) %s' "$1" "$2" "$3" "$4" "$WTAIL"; }   # wr <path> <line> <table> <kind>
NC_HEAD='NOT CHECKED: test files (*_test.go) and everything under tests/'

put() { mkdir -p "$(dirname "$1/$2")"; cat > "$1/$2"; }
mk() {   # mk <name>: a fresh CLEAN tree; echoes its directory
  d="$T/$1"; rm -rf "$d"
  put "$d" "$SETF" <<'EOF'
package admin

func (s *Store) SetSwitch(ctx context.Context, adminID, name string, engaged bool, reason string) (SwitchChange, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return SwitchChange{}, err
	}
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		if _, err := tx.Exec(ctx, `SELECT platform.switch_set($1::uuid, $2::text, $3::boolean, $4::text)`, a.ID, name, engaged, why); err != nil {
			return err
		}
		return s.WriteAuditIn(ctx, tx, a.ID, Audit{Action: action})
	})
	return out, err
}

func other() {}
EOF
  put "$d" "$PRIF" <<'EOF'
package switches

const read = `SELECT s.name, s.engaged FROM platform.switches s ORDER BY s.name`
const write = `SELECT platform.switch_prior_set($1::text, $2::jsonb)`
EOF
  put "$d" internal/jobs/halt.go <<'EOF'
package jobs

const q = `SELECT module_id FROM platform.jobs WHERE id = $1::uuid`
EOF
  put "$d" cmd/platform/main.go <<'EOF'
package main

func main() {}
EOF
  put "$d" db/install/postmodule1.sql <<'EOF'
SELECT 1;
EOF
  put "$d" db/migrations/platform_0003_x.up.sql <<'EOF'
CREATE TABLE platform.x (id uuid);
EOF
  put "$d" db/migrations/platform_0025_switches.up.sql <<'EOF'
-- the migration that creates the switches may write them: seeds, the two functions and the trigger
INSERT INTO platform.switches (name, engaged, changed_at) VALUES ('panic', false, now());
CREATE FUNCTION platform.switch_set(uuid, text, boolean, text) RETURNS void LANGUAGE sql AS $$ UPDATE platform.switches SET engaged = true $$;
CREATE FUNCTION platform.switches_record_event() RETURNS trigger LANGUAGE sql AS $$ INSERT INTO platform.switch_events (switch_name) VALUES ('panic') $$;
EOF
  put "$d" db/migrations/platform_0025_switches.down.sql <<'EOF'
DELETE FROM platform.switches WHERE false;
DROP TABLE platform.switches;
EOF
  echo "$d"
}
check() {
  local label="$1" rc="$2" want="$3" subs="$4" out="$5" rest part neg more miss=""
  cases=$((cases+1))
  if [ "$rc" -ne "$want" ]; then
    echo "  MISMATCH [$label]: rc=$rc want=$want"; printf '%s\n' "$out" | sed 's/^/      | /'; bad_expect=$((bad_expect+1)); return
  fi
  rest="$subs"
  while :; do
    case "$rest" in *@@*) part="${rest%%@@*}"; rest="${rest#*@@}"; more=1;; *) part="$rest"; more=0;; esac
    neg=0; case "$part" in '!'*) neg=1; part="${part#!}";; esac
    if printf '%s\n' "$out" | grep -q -F -- "$part"; then [ "$neg" -eq 0 ] || miss="$miss [must NOT appear: $part]"
    else [ "$neg" -eq 1 ] || miss="$miss [missing: $part]"; fi
    [ "$more" -eq 1 ] || break
  done
  if [ -n "$miss" ]; then
    echo "  MISMATCH [$label]: rc=$rc as expected, but$miss"; printf '%s\n' "$out" | sed 's/^/      | /'; bad_expect=$((bad_expect+1)); return
  fi
  ok=$((ok+1)); echo "  ok [$label] rc=$rc"
}
expect() {
  local label="$1" want="$2" subs="$3" d="$4" out rc; shift 4
  if [ $# -gt 0 ]; then out="$(bash "$GATE" "$@" 2>&1)"; rc=$?; else out="$(bash "$GATE" --root "$d" 2>&1)"; rc=$?; fi
  check "$label" "$rc" "$want" "$subs" "$out"
}
w() { put "$1" "$2" <<EOF
package app

const q = $3
EOF
}

# ---- clean trees -----------------------------------------------------------------------------------------------------------------------------------------------------------------------
d=$(mk clean); expect "clean: only the two functions write, each called from its one place, SetSwitch has its four steps" 0 "check-switch-writers: OK@@scanned 4 Go file(s) and 1 SQL file(s) outside db/migrations/, and 1 migration file(s) other than the switches' own (1 found)@@0 write(s) to the switch tables, 0 call(s) of a switch function outside its sanctioned file@@!write to platform." "$d"
d=$(mk clean2); expect "a clean run prints its scope and what it did NOT check" 0 "scope: non-test *.go under internal/ and cmd/, *.sql under db/ except db/migrations/@@$NC_HEAD@@shell scripts, the parent repository and Docs@@string concatenation, fmt.Sprintf or a variable@@that SetSwitch's order holds in every branch@@Comments are NOT stripped" "$d"
d=$(mk reads); put "$d" internal/app/r.go <<'EOF'
package app

const a = "SELECT name, engaged FROM platform.switches ORDER BY name"
const b = `SELECT 1 FROM platform.switches FOR UPDATE`
const c = "COPY platform.switch_events TO STDOUT"
const e = "GRANT SELECT ON platform.switches TO platform_app"
const f = "INSERT INTO platform.switches_archive (name) VALUES ($1)"
const g = "UPDATE verify.switches SET x = 1"
EOF
expect "reads, COPY ... TO, FOR UPDATE, a GRANT, a longer table name and another schema's table are not writes" 0 "check-switch-writers: OK" "$d"

# ---- every write form, outside the functions -----------------------------------------------------------------------------------------------------------------------------------------
d=$(mk ins);   w "$d" internal/app/q.go '"INSERT INTO platform.switches (name, engaged) VALUES ($1, true)"'
expect "INSERT INTO platform.switches in the application" 1 "$(wr internal/app/q.go 3 switches 'INSERT INTO')@@check-switch-writers: RED" "$d"
d=$(mk upd);   w "$d" internal/app/q.go '"UPDATE platform.switches SET engaged = false WHERE name = $1"'
expect "UPDATE platform.switches: the way to lift a panic with no administrator and no audit row" 1 "$(wr internal/app/q.go 3 switches 'UPDATE')" "$d"
d=$(mk updonly); w "$d" internal/app/q.go '"UPDATE ONLY platform.switches SET engaged = false"'
expect "UPDATE ONLY" 1 "$(wr internal/app/q.go 3 switches 'UPDATE')" "$d"
d=$(mk del);   w "$d" internal/app/q.go '"DELETE FROM platform.switches WHERE name = $1"'
expect "DELETE FROM platform.switches (a missing row reads as not engaged)" 1 "$(wr internal/app/q.go 3 switches 'DELETE FROM')" "$d"
d=$(mk trunc); w "$d" internal/app/q.go '"TRUNCATE TABLE platform.switches CASCADE"'
expect "TRUNCATE TABLE platform.switches" 1 "$(wr internal/app/q.go 3 switches 'TRUNCATE')" "$d"
d=$(mk trunclist); w "$d" internal/app/q.go '"TRUNCATE platform.jobs, platform.switch_events"'
expect "TRUNCATE of a list that holds the history" 1 "$(wr internal/app/q.go 3 switch_events 'TRUNCATE')" "$d"
d=$(mk copy);  w "$d" internal/app/q.go '"COPY platform.switches (name, engaged) FROM STDIN"'
expect "COPY ... FROM" 1 "$(wr internal/app/q.go 3 switches 'COPY ... FROM')" "$d"
d=$(mk merge); w "$d" internal/app/q.go '"MERGE INTO platform.switches s USING x ON true WHEN MATCHED THEN UPDATE SET engaged = false"'
expect "MERGE INTO" 1 "$(wr internal/app/q.go 3 switches 'MERGE INTO')" "$d"
d=$(mk ident); put "$d" internal/app/q.go <<'EOF'
package app

func f() { _ = tx.CopyFrom(ctx, pgx.Identifier{"platform", "switch_events"}, cols, src) }
EOF
expect "a pgx.Identifier, which CopyFrom writes through" 1 "$(wr internal/app/q.go 3 switch_events 'pgx.Identifier, as CopyFrom writes through it')" "$d"
d=$(mk quoted); w "$d" internal/app/q.go '"INSERT INTO \"platform\".\"switches\" (name) VALUES ($1)"'
expect "quoted and escaped identifiers inside a Go string" 1 "$(wr internal/app/q.go 3 switches 'INSERT INTO')" "$d"
d=$(mk raw); put "$d" internal/app/q.go <<'EOF'
package app

const q = `UPDATE
	platform.switches
	SET engaged = false`
EOF
expect "a raw string that splits the statement over lines: the line of the first keyword" 1 "$(wr internal/app/q.go 3 switches 'UPDATE')" "$d"
d=$(mk cte); w "$d" internal/app/q.go '"WITH x AS (UPDATE platform.switches SET engaged = false RETURNING 1) SELECT 1"'
expect "a write inside a CTE" 1 "$(wr internal/app/q.go 3 switches 'UPDATE')" "$d"
d=$(mk two); w "$d" internal/app/q.go '"UPDATE platform.switches SET engaged = false; DELETE FROM platform.switch_events"'
expect "two writes in one statement text are two findings" 1 "$(wr internal/app/q.go 3 switches 'UPDATE')@@$(wr internal/app/q.go 3 switch_events 'DELETE FROM')@@2 write(s) to platform.switches / platform.switch_events" "$d"
d=$(mk upper); w "$d" internal/app/q.go '"update PLATFORM.SWITCHES set engaged = false"'
expect "case does not matter" 1 "$(wr internal/app/q.go 3 switches 'UPDATE')" "$d"
d=$(mk adminpkg); put "$d" internal/admin/other.go <<'EOF'
package admin

const q = `UPDATE platform.switches SET engaged = false`
EOF
expect "a write in the admin package but not through the function (the sanctioned file is the caller of the function, not a writer)" 1 "$(wr internal/admin/other.go 3 switches 'UPDATE')" "$d"
d=$(mk inswitchpkg); put "$d" internal/switches/other.go <<'EOF'
package switches

const q = `UPDATE platform.switches SET prior = NULL`
EOF
expect "a write in the switches package (its store only reads and calls the prior function)" 1 "$(wr internal/switches/other.go 3 switches 'UPDATE')" "$d"
d=$(mk sqlinst); put "$d" db/install/x.sql <<'EOF'
-- an install script
UPDATE platform.switches SET engaged = false;
EOF
expect "a write in an install script" 1 "$(wr db/install/x.sql 2 switches 'UPDATE')" "$d"
d=$(mk latermig); put "$d" db/migrations/platform_0027_x.up.sql <<'EOF'
UPDATE platform.switches SET engaged = false;
EOF
expect "a LATER migration that writes a switch is a second writer too" 1 "$(wr db/migrations/platform_0027_x.up.sql 1 switches 'UPDATE')" "$d"
d=$(mk own); put "$d" db/migrations/platform_0025_switches.up.sql <<'EOF'
INSERT INTO platform.switches (name, engaged, changed_at) VALUES ('panic', false, now());
CREATE FUNCTION platform.switch_set(uuid, text, boolean, text) RETURNS void LANGUAGE sql AS $$ UPDATE platform.switches SET engaged = true $$;
EOF
expect "the switches' own migration may write them (it creates the tables and the two functions)" 0 "check-switch-writers: OK" "$d"

# ---- the two functions, called from their one place each --------------------------------------------------------------------------------------------------------------------------------
d=$(mk callset); w "$d" internal/app/q.go '"SELECT platform.switch_set($1::uuid, $2::text, true, $3::text)"'
expect "a call of platform.switch_set( from another file" 1 "internal/app/q.go:3: call of platform.switch_set( outside $SETF — a switch is engaged and released by an administrator through admin.Store.SetSwitch, in one transaction with its audit row@@1 call(s) of a switch function outside" "$d"
d=$(mk callprior); w "$d" internal/admin/q.go '"SELECT platform.switch_prior_set($1::text, NULL)"'
expect "a call of platform.switch_prior_set( from the admin package" 1 "internal/admin/q.go:3: call of platform.switch_prior_set( outside $PRIF — a module's prior is recorded and forgotten by the leader's reconcile loop through switches.Store.SetPrior and nowhere else" "$d"
d=$(mk callsetsql); put "$d" db/install/y.sql <<'EOF'
SELECT platform.switch_set('00000000-0000-0000-0000-000000000001', 'panic', false, 'a reason');
EOF
expect "a call of platform.switch_set( from an install script" 1 "db/install/y.sql:1: call of platform.switch_set( outside $SETF" "$d"
d=$(mk callmig); put "$d" db/migrations/platform_0027_y.up.sql <<'EOF'
SELECT platform.switch_prior_set('kill_m2', NULL);
EOF
expect "a call from a later migration" 1 "db/migrations/platform_0027_y.up.sql:1: call of platform.switch_prior_set( outside $PRIF" "$d"
d=$(mk callspaced); w "$d" internal/app/q.go '"SELECT platform . switch_set ($1)"'
expect "a call with spaces around the dot and before the parenthesis" 1 "internal/app/q.go:3: call of platform.switch_set( outside $SETF" "$d"
d=$(mk callnear); w "$d" internal/app/q.go '"SELECT platform.switch_set_all($1), xplatform.switch_set($1), platform.switches_guard_update()"'
expect "a longer function name, a longer word before the schema and a trigger function are not calls" 0 "check-switch-writers: OK" "$d"

# ---- SetSwitch keeps its four steps -------------------------------------------------------------------------------------------------------------------------------------------------------
d=$(mk noaudit); put "$d" "$SETF" <<'EOF'
package admin

func (s *Store) SetSwitch(ctx context.Context, adminID, name string, engaged bool, reason string) (SwitchChange, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return SwitchChange{}, err
	}
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		_, err := tx.Exec(ctx, `SELECT platform.switch_set($1::uuid, $2::text, $3::boolean, $4::text)`, a.ID, name, engaged, why)
		return err
	})
	return out, err
}
EOF
expect "SetSwitch without its audit row: a change with no record" 1 "$SETF:1: SetSwitch does not contain WriteAuditIn( — an administrator's change must begin with actor.RequireWritable(, run in s.Tx(" "$d"
d=$(mk nowritable); put "$d" "$SETF" <<'EOF'
package admin

func (s *Store) SetSwitch(ctx context.Context, adminID, name string, engaged bool, reason string) (SwitchChange, error) {
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		_, _ = tx.Exec(ctx, `SELECT platform.switch_set($1::uuid, $2::text, $3::boolean, $4::text)`, a.ID, name, engaged, why)
		return s.WriteAuditIn(ctx, tx, a.ID, Audit{})
	})
	return out, err
}
EOF
expect "SetSwitch that does not refuse a read-only context" 1 "$SETF:1: SetSwitch does not contain actor.RequireWritable(" "$d"
d=$(mk notx); put "$d" "$SETF" <<'EOF'
package admin

func (s *Store) SetSwitch(ctx context.Context, adminID, name string, engaged bool, reason string) (SwitchChange, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return SwitchChange{}, err
	}
	_, _ = s.pool.Exec(ctx, `SELECT platform.switch_set($1::uuid, $2::text, $3::boolean, $4::text)`, adminID, name, engaged, why)
	return out, s.WriteAuditIn(ctx, nil, adminID, Audit{})
}
EOF
expect "SetSwitch that skips the administrator's transaction" 1 "$SETF:1: SetSwitch does not contain s.Tx(" "$d"
d=$(mk order); put "$d" "$SETF" <<'EOF'
package admin

func (s *Store) SetSwitch(ctx context.Context, adminID, name string, engaged bool, reason string) (SwitchChange, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return SwitchChange{}, err
	}
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		if err := s.WriteAuditIn(ctx, tx, a.ID, Audit{}); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `SELECT platform.switch_set($1::uuid, $2::text, $3::boolean, $4::text)`, a.ID, name, engaged, why)
		return err
	})
	return out, err
}
EOF
expect "SetSwitch with the audit row before the change: a record of a change that may not be made" 1 "$SETF:1: SetSwitch has WriteAuditIn( before an earlier step" "$d"
d=$(mk nofn); put "$d" "$SETF" <<'EOF'
package admin

func (s *Store) Switches() {}
const q = `SELECT platform.switch_set($1)`
EOF
expect "no SetSwitch function in the sanctioned file" 1 "$SETF:1: no function (s *Store) SetSwitch( in the sanctioned file" "$d"
d=$(mk nosanc); rm "$d/$SETF"
expect "the sanctioned caller of switch_set is gone: the instrument matched nothing" 1 "$SETF:1: the sanctioned caller of platform.switch_set( does not exist or does not call it: the instrument matched nothing" "$d"
d=$(mk noprior); put "$d" "$PRIF" <<'EOF'
package switches

const read = `SELECT s.name FROM platform.switches s`
EOF
expect "the store no longer calls switch_prior_set: the instrument matched nothing" 1 "$PRIF:1: the sanctioned caller of platform.switch_prior_set( does not exist or does not call it" "$d"

# ---- the floor ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
d="$T/empty"; mkdir -p "$d/db/migrations"; : > "$d/db/migrations/platform_0025_switches.up.sql"
expect "a root with no Go file: the instrument matched nothing" 1 "found 0 Go files under internal/ and cmd/@@the instrument matched nothing" "$d"
d=$(mk nomig); rm "$d/db/migrations/platform_0025_switches.up.sql"
expect "no switches migration in the root: the subject of the gate is missing" 1 "platform_0025_switches.up.sql is not in" "$d"
expect "a root that is not a directory" 1 "is not a directory: the instrument matched nothing" "x" --root "$T/nowhere"

# ---- a matcher that cannot read a file ----------------------------------------------------------------------------------------------------------------------------------------------------
REAL_GREP="$(command -v grep)"; mkdir -p "$T/shim"
printf '#!/bin/sh\nfor last; do :; done\nif "%s" -q POISON "$last" 2>/dev/null; then exit 3; fi\nexec "%s" "$@"\n' "$REAL_GREP" "$REAL_GREP" > "$T/shim/grep"; chmod +x "$T/shim/grep"
d=$(mk crash); w "$d" internal/app/q.go '"SELECT name FROM platform.switches -- POISON"'
out="$(PATH="$T/shim:$PATH" bash "$GATE" --root "$d" 2>&1)"; rc=$?
check "grep crashing on one file is red and names the file (a crashed matcher prints no match: it must not read as clean)" "$rc" 1 "the matcher failed on internal/app/q.go (grep exit status 3)" "$out"
out="$(PATH="$T/shim:$PATH" bash "$GATE" --root "$(mk crashok)" 2>&1)"; rc=$?
check "the same stub on a tree without POISON behaves like the real grep (the stub is not the cause)" "$rc" 0 "check-switch-writers: OK" "$out"

# ---- the control for THIS file: prove the harness can say "no" -------------------------------------------------------------------------------------------------------------------------------
printf '#!/bin/sh\nexit 0\n' > "$T/stub-pass.sh"; printf '#!/bin/sh\necho boom\nexit 1\n' > "$T/stub-bare-red.sh"
before_bad=$bad_expect; before_ok=$ok; before_cases=$cases; real="$GATE"
d=$(mk ctlv); w "$d" internal/app/q.go '"UPDATE platform.switches SET engaged = false"'
GATE="$T/stub-pass.sh";     expect "CONTROL 1 (wrong on purpose): a gate that is always green" 1 "$(wr internal/app/q.go 3 switches 'UPDATE')" "$d" >/dev/null 2>&1
GATE="$T/stub-bare-red.sh"; expect "CONTROL 2 (wrong on purpose): a gate that is red for no named reason" 1 "$(wr internal/app/q.go 3 switches 'UPDATE')" "$d" >/dev/null 2>&1
GATE="$real"
d=$(mk ctlc); expect "CONTROL 3 (wrong on purpose): a clean tree expected to be RED" 1 "write to platform." "$d" >/dev/null 2>&1
d=$(mk ctlg); w "$d" internal/app/q.go '"UPDATE platform.switches SET engaged = false"'; expect "CONTROL 4 (wrong on purpose): a violating tree expected to be GREEN" 0 "check-switch-writers: OK" "$d" >/dev/null 2>&1
caught=$((bad_expect - before_bad))
bad_expect=$before_bad; ok=$before_ok; cases=$before_cases
if [ "$caught" -eq 4 ]; then cases=$((cases+1)); ok=$((ok+1)); echo "  ok [selftest control] all four deliberately wrong arrangements were reported as mismatches"
else cases=$((cases+1)); bad_expect=$((bad_expect+1)); echo "  MISMATCH [selftest control]: only $caught of 4 wrong arrangements were caught — this selftest cannot fail"; fi

echo "selftest: $cases cases, $ok behaved as expected, $bad_expect did not"
[ "$cases" -ge "$MIN_CASES" ] || { echo "selftest: RED — $cases cases ran, the floor is $MIN_CASES"; exit 1; }
[ "$bad_expect" -eq 0 ]
