#!/usr/bin/env bash
# lib.sh — helpers shared by the scripts of deploy/backup. SOURCED, never run. It defines functions and sets nothing.
#
# The scripts find their client tools through these environment variables, so that the same script runs on the backup host (where psql, pg_dump and pg_restore are installed) and in the restore drill of
# the harness (where the tools live in a container on the private network and the variable holds the command that runs them there):
#   PSQL        default `psql`        PG_DUMP   default `pg_dump`        PG_RESTORE   default `pg_restore`
#   AGE         default `age`         GPG       default `gpg`            RCLONE       default `rclone`
# A value is split on white space into the command and its leading arguments (so `docker compose exec -T tools psql` works); it is never passed through a shell.
# The connection is the libpq one (PGHOST, PGPORT, PGUSER, PGPASSWORD or PGPASSFILE, PGDATABASE, PGSSLMODE): no connection string is ever put on a command line, where `ps` would show the password.

# bk_log LEVEL MESSAGE...   one line on standard error, UTC time first. Never print a key, a passphrase, a password or an address through this.
bk_log() { local lvl="$1"; shift; printf '%s %-5s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$lvl" "$*" >&2; }
bk_info() { bk_log INFO "$@"; }
bk_warn() { bk_log WARN "$@"; }

# bk_die CODE MESSAGE...    log the reason, run the script's own on-failure hook when it set one (BK_ON_DIE), exit with CODE
bk_die() {
  local code="$1"; shift
  bk_log ERROR "$*"
  if [ -n "${BK_ON_DIE:-}" ]; then "$BK_ON_DIE" "$code" "$*" || true; fi
  exit "$code"
}

# bk_need_cmd NAME...       every one must be on PATH (bk_die 2 names the first that is not)
bk_need_cmd() { local c; for c in "$@"; do command -v "$c" >/dev/null 2>&1 || bk_die 2 "the command '$c' is required and was not found on PATH"; done; }

# bk_words ARRAYNAME STRING  splits STRING on white space into the named array (no globbing, no shell)
bk_words() {
  local -n _arr="$1"; local s="$2"
  set -f; read -r -a _arr <<<"$s"; set +f
  [ "${#_arr[@]}" -ge 1 ] || return 1
}

# bk_tool ARRAYNAME ENVVAR DEFAULT   the command for a tool: the environment variable when set and not blank, else DEFAULT
bk_tool() {
  local name="$1" var="$2" def="$3" val
  val="${!var:-}"; [ -n "${val//[[:space:]]/}" ] || val="$def"
  bk_words "$name" "$val" || bk_die 1 "$var is blank"
}

# bk_safe_path PATH   a path that may be written into a generated script: only letters, digits and _ . / - (no space, quote, $ or backslash). Returns 0 when safe.
bk_safe_path() { case "$1" in ''|*[!A-Za-z0-9_./-]*) return 1;; esac; return 0; }

# bk_stamp   the UTC timestamp a backup is named by
bk_stamp() { date -u +%Y%m%dT%H%M%SZ; }

# the shape of a backup set's name: <prefix>-<UTC stamp>; the prefix is lower-case letters, digits and hyphens
BK_STAMP_RE='[0-9]{8}T[0-9]{6}Z'
bk_valid_prefix() { [[ "$1" =~ ^[a-z][a-z0-9-]{0,29}$ ]]; }
bk_valid_stamp() { [[ "$1" =~ ^[0-9]{8}T[0-9]{6}Z$ ]]; }

# bk_epoch STAMP   seconds since the epoch of a stamp (GNU date); prints nothing and returns 1 for a stamp that is not a real instant
bk_epoch() {
  local s="$1" iso
  bk_valid_stamp "$s" || return 1
  iso="${s:0:4}-${s:4:2}-${s:6:2} ${s:9:2}:${s:11:2}:${s:13:2} UTC"
  date -u -d "$iso" +%s 2>/dev/null
}

# bk_sha256 FILE   the hex digest of a file
bk_sha256() { sha256sum -- "$1" | awk '{print $1}'; }

# bk_file_size FILE   bytes
bk_file_size() { wc -c < "$1" | tr -d ' '; }

# ---- encryption: age (a public recipient; the private key stays off the host) or gpg --symmetric (a passphrase file) ----------------------------------------------------------------------------------------
# The mode is BACKUP_ENCRYPTION=age|gpg (default age). For age the recipient is BACKUP_AGE_RECIPIENT (a public key, or the path of a recipients file with BACKUP_AGE_RECIPIENT_FILE); for gpg the passphrase is read
# from the file named by BACKUP_GPG_PASSPHRASE_FILE. Nothing here ever prints a key or a passphrase.

# bk_enc_suffix   the file suffix of the chosen mode: age or gpg
bk_enc_suffix() { case "${BACKUP_ENCRYPTION:-age}" in age) echo age;; gpg) echo gpg;; *) return 1;; esac; }

# bk_enc_check   returns 0 when the encryption settings are complete, else prints the reason on standard error and returns 1
bk_enc_check() {
  case "${BACKUP_ENCRYPTION:-age}" in
    age)
      if [ -n "${BACKUP_AGE_RECIPIENT:-}" ] && [ -z "${BACKUP_AGE_RECIPIENT_FILE:-}" ]; then
        case "$BACKUP_AGE_RECIPIENT" in age1*) ;; *) echo "BACKUP_AGE_RECIPIENT must be an age PUBLIC key (it starts with age1): a private key must never be on the backup host" >&2; return 1;; esac
      elif [ -n "${BACKUP_AGE_RECIPIENT_FILE:-}" ] && [ -z "${BACKUP_AGE_RECIPIENT:-}" ]; then
        [ -s "$BACKUP_AGE_RECIPIENT_FILE" ] || { echo "BACKUP_AGE_RECIPIENT_FILE is not a readable, non-empty file" >&2; return 1; }
        if grep -q 'AGE-SECRET-KEY' "$BACKUP_AGE_RECIPIENT_FILE"; then echo "BACKUP_AGE_RECIPIENT_FILE holds an age PRIVATE key: a private key must never be on the backup host" >&2; return 1; fi
      else
        echo "set exactly one of BACKUP_AGE_RECIPIENT (an age public key) and BACKUP_AGE_RECIPIENT_FILE (a file of public keys)" >&2; return 1
      fi;;
    gpg)
      [ -n "${BACKUP_GPG_PASSPHRASE_FILE:-}" ] && [ -s "$BACKUP_GPG_PASSPHRASE_FILE" ] || { echo "BACKUP_ENCRYPTION=gpg needs BACKUP_GPG_PASSPHRASE_FILE, a readable non-empty file" >&2; return 1; };;
    *) echo "BACKUP_ENCRYPTION must be age or gpg (got '${BACKUP_ENCRYPTION:-}')" >&2; return 1;;
  esac
  return 0
}

# bk_encrypt   stdin -> stdout, encrypted
bk_encrypt() {
  local age gpg; bk_tool age AGE age; bk_tool gpg GPG gpg
  case "${BACKUP_ENCRYPTION:-age}" in
    age) if [ -n "${BACKUP_AGE_RECIPIENT_FILE:-}" ]; then "${age[@]}" -R "$BACKUP_AGE_RECIPIENT_FILE"; else "${age[@]}" -r "$BACKUP_AGE_RECIPIENT"; fi;;
    gpg) "${gpg[@]}" --batch --yes --quiet --no-tty --pinentry-mode loopback --passphrase-file "$BACKUP_GPG_PASSPHRASE_FILE" --symmetric --cipher-algo AES256 -o -;;
  esac
}

# bk_decrypt FILE   FILE -> stdout, decrypted; a corrupted or foreign file or a wrong key is a non-zero status and no output that can be mistaken for a dump. The key is the age identity file RESTORE_AGE_IDENTITY
# or the passphrase file RESTORE_GPG_PASSPHRASE_FILE.
bk_decrypt() {
  local f="$1" age gpg; bk_tool age AGE age; bk_tool gpg GPG gpg
  case "${BACKUP_ENCRYPTION:-age}" in
    age) "${age[@]}" -d -i "$RESTORE_AGE_IDENTITY" -- "$f";;
    gpg) "${gpg[@]}" --batch --quiet --no-tty --pinentry-mode loopback --passphrase-file "$RESTORE_GPG_PASSPHRASE_FILE" --decrypt "$f";;
  esac
}

# ---- markers: what the metrics and the alerts read -------------------------------------------------------------------------------------------------------------------------------------------------------------
# bk_marker FILE KEY=VALUE...   writes the file atomically (a temporary file in the same directory, then a rename): a reader sees the old file or the new one, never half of one. Mode 644 (it holds no secret).
bk_marker() {
  local f="$1"; shift
  local tmp; tmp="$(mktemp "${f}.XXXXXX")" || return 1
  { printf '%s\n' "$@"; } > "$tmp" && chmod 644 "$tmp" && mv -f "$tmp" "$f" || { rm -f "$tmp"; return 1; }
}

# ---- the manifest's facts --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
# bk_facts_json   reads `key<TAB>value` lines (manifest.sql's output) on standard input and writes the lines of the manifest's "facts" object (`    "key": "value",`, no comma after the last) to standard output.
# A line with no tab is a status line psql printed and is skipped. A key outside letters, digits and _ . $ - is refused, and so is a value with a character that is not printable ASCII or is a backslash (the
# manifest has no other escape than \" and verify-manifest.sh undoes only that one). Returns 1 with the reason on standard error, and writes no line.
bk_facts_json() {
  awk -F '\t' '
    NF < 2 { next }
    $1 !~ /^[A-Za-z0-9_.$-]+$/ { printf "bad fact key at line %d\n", NR > "/dev/stderr"; bad = 1; next }
    { v = $0; sub(/^[^\t]*\t/, "", v); if (v ~ /[^ -~]/ || index(v, "\\") > 0) { printf "fact %s has a character that is not printable ASCII or is a backslash\n", $1 > "/dev/stderr"; bad = 1; next } }
    { n++; key[n] = $1; val[n] = v }
    END { if (bad || n == 0) exit 1; for (i = 1; i <= n; i++) { gsub(/"/, "\\\"", val[i]); printf "    \"%s\": \"%s\"%s\n", key[i], val[i], (i < n ? "," : "") } }'
}

# bk_manifest_facts FILE   the facts of a manifest.json as `key<TAB>value` lines (the lines between `"facts": {` and the closing brace, each `"key": "value"` with an optional comma; \" is undone, it is
# the only escape bk_facts_json writes). Nothing else of the manifest is read.
bk_manifest_facts() {
  tr -d '\r' < "$1" | awk '
    /^[[:space:]]*"facts"[[:space:]]*:[[:space:]]*\{/ { infacts = 1; next }
    infacts && /^[[:space:]]*\}/ { infacts = 0; next }
    infacts {
      line = $0
      if (match(line, /^[[:space:]]*"[^"]+"[[:space:]]*:[[:space:]]*"/)) {
        head = substr(line, 1, RLENGTH); rest = substr(line, RLENGTH + 1)
        key = head; sub(/^[[:space:]]*"/, "", key); sub(/"[[:space:]]*:[[:space:]]*"$/, "", key)
        sub(/"[[:space:]]*,?[[:space:]]*$/, "", rest)
        gsub(/\\"/, "\"", rest)
        printf "%s\t%s\n", key, rest
      }
    }'
}

# bk_manifest_field FILE NAME   one top-level string or number field of manifest.json ("name", "release", "encryption", "dump_file", "dump_sha256", "dump_bytes", "created_at"); empty when absent
bk_manifest_field() {
  tr -d '\r' < "$1" | sed -n "s/^  \"$2\": \"\{0,1\}\([^\",]*\)\"\{0,1\},\{0,1\}\$/\1/p" | head -1
}
