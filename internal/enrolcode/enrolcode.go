// Package enrolcode is the one-time enrolment code of an administrator (Phase 8, chunk A2; Docs/phase-8-spec.md, decision 3): made, shown once, written down as a hash and compared in constant time.
//
// WHAT IT IS. An administrator may enrol their first authenticator only with a code another administrator (or `platform-migrate create-first-admin`) gave them. The code is 128 bits from crypto/rand, written
// for a person as eight groups of four hexadecimal characters (`3F9A-12BC-...`), and kept by the platform only as the SHA-256 of its canonical form, 64 lower-case hexadecimal characters. Nobody, the
// platform included, can read a code back: it is shown once, in the answer that made it.
//
// THE CANONICAL FORM is the code without spaces and hyphens, in lower case: 32 hexadecimal characters. Normalize turns what a person typed (any case, spaces or hyphens between the groups) into it, and says
// no to anything that is not exactly that, so a code with a typing slip never reaches the database.
//
// WHAT THIS PACKAGE NEVER DOES: log, return in an error or keep a code. It is standard library only (the migrator links it), and a test proves that it imports nothing of the platform.
package enrolcode

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
)

// Bits is the strength of a code: 128 bits from crypto/rand.
const Bits = 128

const (
	rawBytes  = Bits / 8 // 16
	hexChars  = rawBytes * 2
	groupSize = 4
)

// ErrNoRandom: the system could not give random bytes. A code is never made from anything else.
var ErrNoRandom = errors.New("enrolcode: no random bytes")

// New makes a code. display is what a person is shown, once; hash is what the platform keeps (Hash of the canonical form).
func New() (display, hash string, err error) {
	var b [rawBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", ErrNoRandom
	}
	canonical := hex.EncodeToString(b[:])
	return Format(canonical), Hash(canonical), nil
}

// Format writes a canonical code for a person: upper case, in groups of four set off by hyphens. A string that is not a canonical code is returned as it is.
func Format(canonical string) string {
	if len(canonical) != hexChars {
		return canonical
	}
	up := strings.ToUpper(canonical)
	var sb strings.Builder
	for i := 0; i < len(up); i += groupSize {
		if i > 0 {
			sb.WriteByte('-')
		}
		sb.WriteString(up[i : i+groupSize])
	}
	return sb.String()
}

// Normalize turns what a person typed into the canonical form: spaces and hyphens are dropped and letters are put in lower case; what is left must be exactly 32 hexadecimal characters. ok is false
// for anything else (empty, too short or long, a character that is not hexadecimal, a control character).
func Normalize(typed string) (canonical string, ok bool) {
	if len(typed) == 0 || len(typed) > 4*hexChars { // the longest honest spelling has a hyphen or space between every group: far below this
		return "", false
	}
	var sb strings.Builder
	for i := 0; i < len(typed); i++ {
		c := typed[i]
		switch {
		case c == '-' || c == ' ':
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
			sb.WriteByte(c)
		case c >= 'A' && c <= 'F':
			sb.WriteByte(c + ('a' - 'A'))
		default:
			return "", false
		}
	}
	if sb.Len() != hexChars {
		return "", false
	}
	return sb.String(), true
}

// Hash is the SHA-256 of a canonical code, as 64 lower-case hexadecimal characters: the only form the platform stores.
func Hash(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

// Equal compares two hashes in constant time (their lengths are public: a stored hash is always 64 characters).
func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Absent is a hash that no code has: what a comparison is made against when there is nothing to compare with, so that a refusal for want of a code takes the same steps as a refusal of a wrong one.
const Absent = "0000000000000000000000000000000000000000000000000000000000000000"
