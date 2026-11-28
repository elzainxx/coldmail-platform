package session

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// maxBody is the largest body of a session route: a small JSON object (the largest member is an access token of a few kilobytes).
const maxBody int64 = 64 << 10

// bodyWindow is how long a request has to deliver its body.
const bodyWindow = 15 * time.Second

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// readJSON decodes the body into v: it must be application/json, at most 64 KiB, one object, and an unknown member is refused (a body that tries to name something the route does not take is a bad
// request, never silently ignored). It answers the refusal itself and reports whether the handler may go on. The same discipline as the admin API's (internal/adminapi/body.go, copied rather than
// imported so that the two surfaces do not depend on each other); a body over the cap is a `bad_request`, like any other body the route cannot read.
func (s *Service) readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		s.reply(w, r, codeUnsupportedMedia)
		return false
	}
	if r.ContentLength > maxBody {
		s.reply(w, r, codeBadRequest)
		return false
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(bodyWindow))
	defer func() { _ = rc.SetReadDeadline(time.Time{}) }()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		s.reply(w, r, codeBadRequest)
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		s.reply(w, r, codeBadRequest)
		return false
	}
	return true
}

// noBody refuses a body that is too large on a route that takes none (up to the cap it is read and dropped, so a megabyte sent to a POST that needs nothing is told so).
func (s *Service) noBody(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength > maxBody {
		s.reply(w, r, codeBadRequest)
		return false
	}
	if _, err := io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxBody)); err != nil {
		s.reply(w, r, codeBadRequest)
		return false
	}
	return true
}

// The limits of the strings a request carries. They are not GoTrue's rules (GoTrue judges an address and a password's strength); they only keep a request that cannot be one out of the call.
const (
	maxEmailBytes    = 320
	maxPasswordBytes = 1024
	maxTokenBytes    = 8192
)

// plainText says whether s is 1 to limit bytes of valid UTF-8 with no control character.
func plainText(s string, limit int) bool {
	if len(s) < 1 || len(s) > limit || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// tokenText says whether s can be a token: 1 to limit bytes of printable ASCII with no space (a JWT, a GoTrue refresh token and a cookie value all are).
func tokenText(s string, limit int) bool {
	if len(s) < 1 || len(s) > limit {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// bearerOf reads the one Authorization header of a request and returns its token. A request with no header, more than one, another scheme or a token that cannot be one has none: the routes that
// need it answer `no_session`. The token is passed to GoTrue unchanged, and nothing else of the request (never the cookie) is looked at.
func bearerOf(r *http.Request) (string, bool) {
	vs := r.Header.Values("Authorization")
	if len(vs) != 1 {
		return "", false
	}
	scheme, tok, ok := strings.Cut(strings.TrimSpace(vs[0]), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	tok = strings.TrimSpace(tok)
	if !tokenText(tok, maxTokenBytes) {
		return "", false
	}
	return tok, true
}

// uuidRe is the shape of an id GoTrue gives (a factor's): it becomes part of a path at GoTrue, so only this shape is passed on.
var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
