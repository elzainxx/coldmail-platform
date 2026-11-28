package adminapi

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"
)

// maxBody is the largest body of an admin route: a small JSON object.
const maxBody int64 = 64 << 10

// bodyWindow is how long a request has to deliver its body.
const bodyWindow = 15 * time.Second

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// readJSON decodes the body into v: it must be application/json, at most 64 KiB, one object, and an unknown member is refused (a body that tries to name something the route does not take is a
// bad request, never silently ignored). It answers the refusal itself and reports whether the handler may go on.
func (a *API) readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		a.reply(w, r, codeUnsupportedMedia)
		return false
	}
	if r.ContentLength > maxBody {
		a.reply(w, r, codePayloadTooLarge)
		return false
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(bodyWindow))
	defer func() { _ = rc.SetReadDeadline(time.Time{}) }()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			a.reply(w, r, codePayloadTooLarge)
		} else {
			a.reply(w, r, codeBadRequest)
		}
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		a.reply(w, r, codeBadRequest)
		return false
	}
	return true
}

// noBody refuses a body on a route that takes none (up to the small cap it is read and dropped, so a megabyte sent to a POST that needs nothing is told so).
func (a *API) noBody(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength > maxBody {
		a.reply(w, r, codePayloadTooLarge)
		return false
	}
	if _, err := io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxBody)); err != nil {
		a.reply(w, r, codeBadRequest)
		return false
	}
	return true
}

// Page limits of every list.
const (
	defaultLimit = 50
	maxLimit     = 200
)

// pageParams reads ?cursor= and ?limit= (1 to 200, default 50). A bad limit is a 400 `validation_failed` naming the field.
func (a *API) pageParams(w http.ResponseWriter, r *http.Request) (cursor string, limit int, ok bool) {
	q := r.URL.Query()
	cursor = q.Get("cursor")
	limit = defaultLimit
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxLimit {
			a.reply(w, r, codeValidationFailed, "field", "limit", "why", "out_of_range")
			return "", 0, false
		}
		limit = n
	}
	return cursor, limit, true
}
