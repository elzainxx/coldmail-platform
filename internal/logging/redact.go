package logging

import (
	"log/slog"
	"strings"
	"unicode"
)

// RedactedText is what the value of a secret-shaped attribute is replaced with.
const RedactedText = "[redacted]"

// THE REDACTION SAFETY NET (Phase 8, chunk B2). The rule of this platform is that a log line never holds a token, a key, a password, an address or a message body, and the way that rule is kept is that no call
// site passes one. This is the second wall, for the day a call site does: the handler replaces the VALUE of an attribute whose KEY looks like a secret, whatever the value is. It is a net and not a filter:
// it judges names, never values, so it cannot catch a secret logged under an innocent name or inside a message or an error's text (the log scan of internal/app and the e2e stage's canary scan are what look for
// those).
//
// A key is split into words at every character that is not a letter or a digit and at every lower-to-upper change (`refreshToken`, `refresh_token` and `refresh-token` are `refresh`, `token`), in lower case. The
// value is replaced when ANY word is one of secretWords, or when the whole key, with no separator, is one of secretJoined (`apikey`, `setcookie`). A key whose LAST word is one of benignLast (`key_id`,
// `token_count`, `secret_length`) says what it holds is a number, a size, a time or an id OF the thing and not the thing, and is kept. Attributes inside a group are judged by their own key and by the names of the
// groups around them (`credentials.a` is redacted whatever `a` is).
//
// A bare `key` is the one name this platform uses for something that is not a secret: the key of an alert (`job_stale:<id>`, internal/alerts logs it so that a log-only deployment can tell which job).
// Options.SafeKey says which values of a bare `key` are of that kind; with no SafeKey a bare `key` is always redacted.
var secretWords = map[string]bool{
	"password": true, "passwords": true, "passwd": true, "pwd": true, "passphrase": true,
	"token": true, "tokens": true, "bearer": true,
	"secret": true, "secrets": true,
	"key": true, "keys": true,
	"authorization": true,
	"cookie":        true, "cookies": true,
	"credential": true, "credentials": true,
	"code": true, "codes": true,
	"email": true, "emails": true,
	"otp": true, "totp": true,
}

var secretJoined = map[string]bool{
	"apikey": true, "setcookie": true, "accesstoken": true, "refreshtoken": true, "authtoken": true, "bearertoken": true, "privatekey": true, "secretkey": true,
}

var benignLast = map[string]bool{
	"id": true, "ids": true, "count": true, "counts": true, "len": true, "length": true, "size": true, "bytes": true,
	"ms": true, "seconds": true, "secs": true, "minutes": true, "hours": true, "days": true,
	"version": true, "at": true, "age": true, "ttl": true, "state": true, "set": true, "present": true,
	"configured": true, "enabled": true,
}

// words splits a key into its lower-case words.
func words(key string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	var prev rune
	for _, r := range key {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	return out
}

// IsSecretKey says whether the value of an attribute with this key is replaced by the redaction net (see the comment above). It is exported for the tests and for the documentation of the rule.
func IsSecretKey(key string) bool {
	ws := words(key)
	if len(ws) == 0 {
		return false
	}
	if secretJoined[strings.Join(ws, "")] {
		return true
	}
	if benignLast[ws[len(ws)-1]] && len(ws) > 1 {
		return false
	}
	for _, w := range ws {
		if secretWords[w] || secretJoined[w] {
			return true
		}
	}
	return false
}

// redact is the ReplaceAttr of every logger this package builds: the UTC timestamp of the time key, and the net.
func redact(safeKey func(string) bool) func([]string, slog.Attr) slog.Attr {
	return func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
			a.Value = slog.TimeValue(a.Value.Time().UTC())
			return a
		}
		if len(groups) == 0 && (a.Key == slog.LevelKey || a.Key == slog.MessageKey || a.Key == slog.SourceKey) {
			return a // the three built-in keys of the handler are the handler's own
		}
		if a.Value.Kind() == slog.KindGroup {
			return a // its members are judged one by one
		}
		secret := IsSecretKey(a.Key)
		if !secret {
			for _, g := range groups {
				if IsSecretKey(g) {
					secret = true
					break
				}
			}
		}
		if !secret {
			return a
		}
		if safeKey != nil && strings.EqualFold(a.Key, "key") && len(groups) == 0 && a.Value.Kind() == slog.KindString && safeKey(a.Value.String()) {
			return a
		}
		a.Value = slog.StringValue(RedactedText)
		return a
	}
}
