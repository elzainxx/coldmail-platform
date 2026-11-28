package breakglass

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strconv"
)

// Revealed is what module 3 handed over for ONE reveal: the account's SMTP connection details and its secret. It exists for the length of one request and is meant to be used exactly once:
//
//	rev, err := svc.Reveal(ctx, req) ...
//	defer rev.Wipe()
//	buf := rev.JSON()          // the response body, in a slice the caller overwrites with Wipe(buf)
//
// HOW THE SECRET IS HELD. The secret is never converted to a Go string. It is read out of module 3's response as the raw JSON token (json.RawMessage: the bytes between and including the quotes, copied
// once), kept in a byte slice that only this package can reach, copied straight into the response body (JSON), and overwritten with zeros by Wipe. A struct that prints, logs or marshals itself prints
// "[redacted]" for every verb (Format, GoString, LogValue, MarshalJSON, MarshalText), so an accidental `log.Printf("%v", rev)` or `slog.Any("x", rev)` cannot carry it.
//
// WHAT GO CANNOT GUARANTEE (said here so nobody believes the overwrite is more than it is): Wipe zeroes the bytes this package holds, and the caller zeroes the response buffer, but the runtime may have
// made copies this code never sees and cannot reach: the buffers net/http used to read module 3's response (io.ReadAll grows by copying), the bufio buffer of the HTTP connection the response is written
// through, the kernel's socket buffers, and a garbage collector that moves nothing but also zeroes nothing. The overwrite shortens the life of the secret in the memory of THIS process; it does not make
// the process memory free of it. The protections that do hold are the ones that keep it out of every place a person or a tool could read later: no log line, no error text, no audit row, no metric, no
// cache header (the response says no-store), no struct that outlives the request.
type Revealed struct {
	AccountID    string
	UserID       string
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string

	secret json.RawMessage // the JSON string token of smtp_secret, quotes included, exactly as module 3 wrote it
}

// Wipe overwrites the secret with zeros and forgets the other fields. It is safe to call twice and on a nil Revealed.
func (r *Revealed) Wipe() {
	if r == nil {
		return
	}
	Wipe(r.secret)
	r.secret = nil
	r.AccountID, r.UserID, r.SMTPHost, r.SMTPUsername, r.SMTPPort = "", "", "", "", 0
}

// Wipe overwrites b with zeros (the response buffer the caller built with JSON).
func Wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// HasSecret says whether a secret is held (false after Wipe).
func (r *Revealed) HasSecret() bool { return r != nil && len(r.secret) > 0 }

// JSON is the response body of the route: `{"account_id","smtp_host","smtp_port","smtp_username","smtp_secret"}` and a newline. The slice is allocated at exactly the size it needs (so no append
// reallocates and leaves an unwiped copy of a half-built body behind) and the CALLER must overwrite it with Wipe when the response is written. The non-secret strings are encoded by encoding/json; the
// secret is copied as the raw JSON string token module 3 sent, which is valid JSON by construction (it was part of a document that parsed, and New refuses anything but a string token).
func (r *Revealed) JSON() []byte {
	if !r.HasSecret() {
		return nil
	}
	id, _ := json.Marshal(r.AccountID)
	host, _ := json.Marshal(r.SMTPHost)
	user, _ := json.Marshal(r.SMTPUsername)
	port := strconv.Itoa(r.SMTPPort)
	const frame = `{"account_id":,"smtp_host":,"smtp_port":,"smtp_username":,"smtp_secret":}` + "\n"
	out := make([]byte, 0, len(frame)+len(id)+len(host)+len(port)+len(user)+len(r.secret))
	out = append(out, `{"account_id":`...)
	out = append(out, id...)
	out = append(out, `,"smtp_host":`...)
	out = append(out, host...)
	out = append(out, `,"smtp_port":`...)
	out = append(out, port...)
	out = append(out, `,"smtp_username":`...)
	out = append(out, user...)
	out = append(out, `,"smtp_secret":`...)
	out = append(out, r.secret...)
	out = append(out, '}', '\n')
	return out
}

// parseRevealed reads module 3's 200 body. body is the response's byte slice: the caller overwrites it after this returns, whatever it returns. The body must be one JSON object with account_id,
// user_id, smtp_host, smtp_username (strings), smtp_port (an integer from 1 to 65535) and smtp_secret (a non-empty JSON string). A key that is missing, of another type or out of range, or a body that is
// not one JSON object, is refused with a fixed reason (never a snippet: a decoding error can quote a character of the body, so none is kept).
func parseRevealed(body []byte) (*Revealed, bool) {
	var w struct {
		AccountID    *string         `json:"account_id"`
		UserID       *string         `json:"user_id"`
		SMTPHost     *string         `json:"smtp_host"`
		SMTPPort     *int            `json:"smtp_port"`
		SMTPUsername *string         `json:"smtp_username"`
		SMTPSecret   json.RawMessage `json:"smtp_secret"`
	}
	// Unmarshal validates the whole document before it fills anything, and copies a RawMessage's bytes: the secret is never a Go string on this path.
	if json.Unmarshal(body, &w) != nil {
		Wipe(w.SMTPSecret)
		return nil, false
	}
	secret := w.SMTPSecret
	if w.AccountID == nil || w.UserID == nil || w.SMTPHost == nil || w.SMTPPort == nil || w.SMTPUsername == nil ||
		len(secret) < 3 || secret[0] != '"' || secret[len(secret)-1] != '"' || *w.SMTPPort < 1 || *w.SMTPPort > 65535 {
		Wipe(secret)
		return nil, false
	}
	return &Revealed{AccountID: *w.AccountID, UserID: *w.UserID, SMTPHost: *w.SMTPHost, SMTPPort: *w.SMTPPort, SMTPUsername: *w.SMTPUsername, secret: secret}, true
}

// The redacted renderings. Every verb prints the same thing, and nothing about the content.
const redacted = "breakglass.Revealed{[redacted]}"

// Format renders the value without any of its content, for every verb.
func (r Revealed) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// String is the redacted rendering.
func (r Revealed) String() string { return redacted }

// GoString is what %#v prints.
func (r Revealed) GoString() string { return redacted }

// LogValue implements slog.LogValuer: a JSON log handler would otherwise marshal the exported fields.
func (r Revealed) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON refuses to render the content: the only way to get a body out of a Revealed is JSON(), whose bytes the caller owns and wipes.
func (r Revealed) MarshalJSON() ([]byte, error) { return json.Marshal(redacted) }

// MarshalText is the same for encoders that ask for text.
func (r Revealed) MarshalText() ([]byte, error) { return []byte(redacted), nil }
