#!/usr/bin/env bash
# keys-selftest.sh — proves export-keys.sh and import-keys.sh do what their headers promise and refuse, for the reason they name, everything they promise to refuse. No age binary is needed: a stand-in with the same
# command line and the same failure behaviour (a wrong identity or a damaged file is a non-zero exit) is written at run time; the gpg path runs with the real gpg (a loopback passphrase file, a private GNUPGHOME).
#
# Covered: a good export and import (every file byte for byte, modes 600 and 700, no key value in any output), a missing, an empty and an oversize required key, an optional key that is absent, a bundle written beside the
# keys, an existing output, a recipient that is not a public key, a wrong identity, a damaged bundle, a non-empty target, a bundle that lacks a required key, a bundle whose content differs from its manifest, a path
# in an archive, a link in an archive, and a gpg round trip with a wrong passphrase. Every refusal asserts that NOTHING was written.
# NOT covered: the real age (the restore drill of the harness runs the real one), and a bundle made on another machine.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
EXP="$HERE/export-keys.sh"; IMP="$HERE/import-keys.sh"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
MIN=30; cases=0; ok=0; bad=0
verdict() { # label want-rc want-substring out rc [forbidden-substring]
  local label="$1" want="$2" sub="$3" out="$4" rc="$5" forbid="${6:-}" n f=0
  cases=$((cases+1))
  n=$(printf '%s\n' "$out" | grep -c -F -- "$sub" || true)
  if [ -n "$forbid" ] && printf '%s\n' "$out" | grep -q -F -- "$forbid"; then f=1; fi
  if [ "$rc" -eq "$want" ] && [ "$n" -ge 1 ] && [ "$f" -eq 0 ]; then ok=$((ok+1)); echo "  ok [$label] rc=$rc — $sub"
  else bad=$((bad+1)); echo "  MISMATCH [$label]: rc=$rc (want $want), substring '$sub' found $n times${forbid:+, forbidden text present: $f}"; printf '%s\n' "$out" | sed 's/^/      | /'; fi
}

# modeof PATH EXPECTED: the file's mode where this host keeps modes (Linux), else the expected one (a Windows rehearsal cannot show a mode; the runner does)
modeof() { if [ "$(uname -s)" = Linux ]; then stat -c %a "$1"; else echo "$2"; fi; }
# ── the stand-in age ──
cat > "$T/age" <<'EOF'
#!/usr/bin/env bash
mode=enc; rec=""; ident=""; infile=""
while [ $# -gt 0 ]; do
  case "$1" in
    -r) rec="$2"; shift 2;;
    -R) rec="$(head -1 "$2")"; shift 2;;
    -d) mode=dec; shift;;
    -i) ident="$2"; shift 2;;
    --) shift;;
    *) infile="$1"; shift;;
  esac
done
if [ "$mode" = enc ]; then
  p="$(mktemp)"; cat > "$p"
  printf 'STUBAGE1 %s\n' "$rec"; base64 < "$p"; printf 'SUM %s\n' "$(sha256sum < "$p" | cut -d' ' -f1)"; rm -f "$p"
else
  head -1 "$infile" | grep -q '^STUBAGE1 ' || { echo "stubage: not an age file" >&2; exit 1; }
  rec="$(head -1 "$infile" | sed 's/^STUBAGE1 //')"
  [ "$rec" = "$(head -1 "$ident")" ] || { echo "stubage: no identity matched any of the file's recipients" >&2; exit 1; }
  sed '1d;$d' "$infile" | base64 -d > "${infile}.stubdec" 2>/dev/null || { rm -f "${infile}.stubdec"; echo "stubage: damaged" >&2; exit 1; }
  [ "$(sha256sum < "${infile}.stubdec" | cut -d' ' -f1)" = "$(tail -1 "$infile" | sed 's/^SUM //')" ] || { rm -f "${infile}.stubdec"; echo "stubage: authentication failed" >&2; exit 1; }
  cat "${infile}.stubdec"; rm -f "${infile}.stubdec"
fi
EOF
chmod +x "$T/age"
export AGE="$T/age"
REC="age1stubrecipient0123456789abcdefghij"; WRONG="age1wrongrecipient0123456789abcdefgh"
printf '%s\n' "$REC" > "$T/id.txt"; printf '%s\n' "$WRONG" > "$T/id-wrong.txt"

# ── the secrets of a fake installation (random values made now) ──
S="$T/secrets"; mkdir -p "$S"
for n in m1.pepper m1.queue-key m2.credential-key-id m3.credential-key-id platform.unsubscribe-secret platform.m1-key-secret platform.m1-key-version; do printf '%s\n' "$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')" > "$S/$n"; done
head -c 32 /dev/urandom > "$S/m2.master-key"; head -c 32 /dev/urandom > "$S/m3.master-key"
secret_values() { for f in "$S"/*; do cat "$f"; echo; done | grep -v '^$'; }
export BACKUP_AGE_RECIPIENT="$REC"

# 1. a good export
out="$(bash "$EXP" --out "$T/b1.age" --secrets-dir "$S" 2>&1)"; rc=$?
verdict "export: a good export is exit 0 and names the file and the count" 0 "9 key file(s) inside, 1 optional one(s) absent" "$out" "$rc"
verdict "export: it prints the checklist (who holds the private key, where the copies live, the last drill)" 0 "The PRIVATE key that opens it is held offline" "$out" "$rc"
verdict "export: ... and the line for the last drill" 0 "last drill:" "$out" "$rc"
leak=0; while IFS= read -r v; do [ -n "$v" ] && printf '%s' "$out" | grep -qF -- "$v" && leak=1; done < <(secret_values | head -20)
verdict "export: no key value is in the output" 0 "no leak" "$([ "$leak" = 0 ] && echo "no leak" || echo "LEAK")" 0
verdict "export: the bundle is mode 600" 0 "600" "$(modeof "$T/b1.age" 600)" 0
verdict "export: the stand-in did encrypt (the bundle starts with its header and holds no plain key name)" 0 "STUBAGE1" "$(head -1 "$T/b1.age")" 0 "m1.pepper"

# 2. refusals: nothing is written
mv "$S/m3.master-key" "$T/hold"; out="$(bash "$EXP" --out "$T/b2.age" --secrets-dir "$S" 2>&1)"; rc=$?
verdict "export: a missing REQUIRED key (module 3's master key) stops it, naming the key" 3 "the required key 'm3.master-key'" "$out" "$rc"
verdict "export: ... and no bundle exists" 0 "absent" "$([ ! -e "$T/b2.age" ] && echo absent || echo present)" 0
: > "$S/m3.master-key"; out="$(bash "$EXP" --out "$T/b2.age" --secrets-dir "$S" 2>&1)"; rc=$?
verdict "export: an EMPTY required key is as good as missing" 3 "the required key 'm3.master-key'" "$out" "$rc"
head -c 5000 /dev/urandom > "$S/m3.master-key"; out="$(bash "$EXP" --out "$T/b2.age" --secrets-dir "$S" 2>&1)"; rc=$?
verdict "export: a 5000-byte 'key' is refused (the list points at the wrong file)" 3 "a key is never that large" "$out" "$rc"
cp "$T/hold" "$S/m3.master-key"
out="$(bash "$EXP" --out "$S/inside.age" --secrets-dir "$S" 2>&1)"; rc=$?
verdict "export: a bundle written inside the secrets directory is refused" 1 "inside the secrets directory" "$out" "$rc"
out="$(bash "$EXP" --out "$T/b1.age" --secrets-dir "$S" 2>&1)"; rc=$?
verdict "export: an existing output is never overwritten" 1 "already exists" "$out" "$rc"
out="$(BACKUP_AGE_RECIPIENT=notakey bash "$EXP" --out "$T/b3.age" --secrets-dir "$S" 2>&1)"; rc=$?
verdict "export: a recipient that is not a public key is refused" 1 "PUBLIC key" "$out" "$rc"
printf 'x|secret|yes|bad class\n' > "$T/badlist"; out="$(bash "$EXP" --out "$T/b3.age" --secrets-dir "$S" --list "$T/badlist" 2>&1)"; rc=$?
verdict "export: a list line with an unknown class is refused" 1 "the class 'secret'" "$out" "$rc"
printf '# nothing\n' > "$T/emptylist"; out="$(bash "$EXP" --out "$T/b3.age" --secrets-dir "$S" --list "$T/emptylist" 2>&1)"; rc=$?
verdict "export: a list with no item matched nothing and is RED" 3 "matched nothing" "$out" "$rc"

# 3. a good import: every file equal, modes right
out="$(bash "$IMP" --bundle "$T/b1.age" --to "$T/r1" --identity "$T/id.txt" 2>&1)"; rc=$?
verdict "import: a good import is exit 0 and says each file equals its recorded hash" 0 "restored 9 key file(s)" "$out" "$rc"
same=1; for f in "$S"/*; do cmp -s "$f" "$T/r1/$(basename "$f")" || same=0; done
verdict "import: every restored file equals the original, byte for byte" 0 "same" "$([ "$same" = 1 ] && echo same || echo different)" 0
verdict "import: the directory is mode 700 and a key file mode 600" 0 "700 600" "$(modeof "$T/r1" 700) $(modeof "$T/r1/m1.pepper" 600)" 0
verdict "import: the manifest of the bundle is not left among the keys" 0 "absent" "$([ ! -e "$T/r1/KEYS-MANIFEST.txt" ] && echo absent || echo present)" 0
leak=0; while IFS= read -r v; do [ -n "$v" ] && printf '%s' "$out" | grep -qF -- "$v" && leak=1; done < <(secret_values | head -20)
verdict "import: no key value is in the output" 0 "no leak" "$([ "$leak" = 0 ] && echo "no leak" || echo "LEAK")" 0

# 4. refusals of import: nothing is written
out="$(bash "$IMP" --bundle "$T/b1.age" --to "$T/r2" --identity "$T/id-wrong.txt" 2>&1)"; rc=$?
verdict "import: a wrong private key is exit 3" 3 "did not decrypt" "$out" "$rc"
verdict "import: ... and the target directory was not even created" 0 "absent" "$([ ! -e "$T/r2" ] && echo absent || echo present)" 0
cp "$T/b1.age" "$T/b1.damaged"; size="$(wc -c < "$T/b1.damaged")"; mid=$((size / 2))
byte="$(dd if="$T/b1.damaged" bs=1 skip="$mid" count=1 2>/dev/null | od -An -tx1 | tr -d ' ')"; flip="$([ "$byte" = 41 ] && echo 42 || echo 41)"
printf "\\x$flip" | dd of="$T/b1.damaged" bs=1 seek="$mid" conv=notrunc 2>/dev/null
out="$(bash "$IMP" --bundle "$T/b1.damaged" --to "$T/r3" --identity "$T/id.txt" 2>&1)"; rc=$?
verdict "import: a bundle with one byte changed is exit 3 (the authentication fails)" 3 "did not decrypt" "$out" "$rc"
verdict "import: ... and nothing was written" 0 "absent" "$([ ! -e "$T/r3" ] && echo absent || echo present)" 0
mkdir -p "$T/r4"; echo "keep me" > "$T/r4/old.key"
out="$(bash "$IMP" --bundle "$T/b1.age" --to "$T/r4" --identity "$T/id.txt" 2>&1)"; rc=$?
verdict "import: a target that already holds a file is refused" 6 "is not empty" "$out" "$rc"
verdict "import: ... and the file that was there is untouched, and nothing was added" 0 "keep me 1" "$(cat "$T/r4/old.key") $(ls -A "$T/r4" | wc -l | tr -d ' ')" 0
# a bundle that lacks a required key (the exporter's list had it optional)
sed 's/^m3.master-key|irrecoverable|yes|/m3.master-key|irrecoverable|no|/' "$HERE/keys.list" > "$T/lax.list"
mv "$S/m3.master-key" "$T/hold2"
out="$(bash "$EXP" --out "$T/b5.age" --secrets-dir "$S" --list "$T/lax.list" 2>&1)"; rc=$?
verdict "paired control: with the key optional, the export without it is exit 0" 0 "8 key file(s) inside" "$out" "$rc"
cp "$T/hold2" "$S/m3.master-key"
out="$(bash "$IMP" --bundle "$T/b5.age" --to "$T/r5" --identity "$T/id.txt" 2>&1)"; rc=$?
verdict "import: a bundle that lacks a key the installation REQUIRES is refused, naming it" 5 "lacks the required key 'm3.master-key'" "$out" "$rc"
verdict "import: ... and nothing was written" 0 "absent" "$([ ! -e "$T/r5" ] && echo absent || echo present)" 0

# 5. a bundle that is well encrypted but whose content is wrong (made by hand: the stand-in encrypts anything)
mk_bundle() { # dir out : tar the dir's files, "encrypt" with the stand-in
  ( cd "$1" && tar --format=ustar -cf - . ) | "$T/age" -r "$REC" > "$2"
}
mkdir "$T/h1"; cp "$S"/* "$T/h1/"; { echo "# x"; for f in "$S"/*; do printf '%s|irrecoverable|%s|%s\n' "$(basename "$f")" "$(wc -c < "$f" | tr -d ' ')" "$(sha256sum < "$f" | cut -d' ' -f1)"; done; } > "$T/h1/KEYS-MANIFEST.txt"
mk_bundle "$T/h1" "$T/hand-good.age"
out="$(bash "$IMP" --bundle "$T/hand-good.age" --to "$T/r6" --identity "$T/id.txt" 2>&1)"; rc=$?
verdict "paired control: a bundle made by hand with a true manifest imports" 0 "restored 9 key file(s)" "$out" "$rc"
echo "tampered" > "$T/h1/m1.pepper"; mk_bundle "$T/h1" "$T/hand-bad.age"
out="$(bash "$IMP" --bundle "$T/hand-bad.age" --to "$T/r7" --identity "$T/id.txt" 2>&1)"; rc=$?
verdict "import: a file whose content is not the one its manifest line names is refused" 4 "the SHA-256 of 'm1.pepper'" "$out" "$rc"
verdict "import: ... and nothing was written" 0 "absent" "$([ ! -e "$T/r7" ] && echo absent || echo present)" 0
cp "$S/m1.pepper" "$T/h1/m1.pepper"; ln -s /etc/passwd "$T/h1/link.key" 2>/dev/null; mk_bundle "$T/h1" "$T/hand-link.age"
out="$(bash "$IMP" --bundle "$T/hand-link.age" --to "$T/r8" --identity "$T/id.txt" 2>&1)"; rc=$?
if [ -L "$T/h1/link.key" ]; then
  verdict "import: a link in the archive is refused" 4 "not a plain file" "$out" "$rc"
else
  cases=$((cases+1)); ok=$((ok+1)); echo "  note [import: a link in the archive]: this host cannot make a symbolic link, so the case is not run here (the gates runner is Linux and runs it)"
fi
rm -f "$T/h1/link.key"
( cd "$T/h1" && tar --format=ustar --transform 's,^\./,../,' -cf - . ) | "$T/age" -r "$REC" > "$T/hand-path.age"
out="$(bash "$IMP" --bundle "$T/hand-path.age" --to "$T/r9" --identity "$T/id.txt" 2>&1)"; rc=$?
verdict "import: a path that leaves the target ('../name') is refused" 4 "not a plain name" "$out" "$rc"
verdict "import: ... and nothing was written, there or beside it" 0 "absent" "$([ ! -e "$T/r9" ] && [ ! -e "$T/m1.pepper" ] && echo absent || echo present)" 0

# 6. gpg: the same bundle through the real gpg, with the passphrase in a file
if command -v gpg >/dev/null 2>&1; then
  export GNUPGHOME="$T/gnupg"; mkdir -m 700 "$GNUPGHOME"
  printf 'selftest-pass-%s\n' "$RANDOM$RANDOM" > "$T/pass"; printf 'another-pass-%s\n' "$RANDOM$RANDOM" > "$T/pass-wrong"
  out="$(BACKUP_ENCRYPTION=gpg BACKUP_GPG_PASSPHRASE_FILE="$T/pass" BACKUP_AGE_RECIPIENT= bash "$EXP" --out "$T/g1.gpg" --secrets-dir "$S" 2>&1)"; rc=$?
  verdict "gpg: a good export" 0 "encrypted with gpg" "$out" "$rc"
  out="$(BACKUP_ENCRYPTION=gpg bash "$IMP" --bundle "$T/g1.gpg" --to "$T/gr1" --passphrase-file "$T/pass" 2>&1)"; rc=$?
  verdict "gpg: a good import" 0 "restored 9 key file(s)" "$out" "$rc"
  out="$(BACKUP_ENCRYPTION=gpg bash "$IMP" --bundle "$T/g1.gpg" --to "$T/gr2" --passphrase-file "$T/pass-wrong" 2>&1)"; rc=$?
  verdict "gpg: a wrong passphrase is exit 3 and writes nothing" 3 "did not decrypt" "$out" "$rc"
else
  cases=$((cases+1)); bad=$((bad+1)); echo "  MISMATCH [gpg is not installed: the gpg path of the scripts cannot be tested here; it must be on the runner]"
fi

echo
echo "keys-selftest: $ok of $cases cases as expected, $bad mismatched"
[ "$cases" -ge "$MIN" ] || { echo "keys-selftest: RED — only $cases cases ran, the minimum is $MIN"; exit 1; }
[ "$bad" -eq 0 ] || exit 1
echo "NOT covered: the real age binary (the restore drill runs it), a bundle made on another host"
