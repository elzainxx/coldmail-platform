package admin

import (
	"context"
	"regexp"
	"strings"
)

// THE SESSION OF A CALL (Phase 8, A3). The administrator's session is not a parameter of every method: it rides in the context, put there once by the layer that verified the access token (the admin API's
// middleware, the user API's impersonation middleware), and read in ONE place, Store.Tx, which asks the database for a live platform.admin_sessions row of that session for that administrator in the same
// statement as the administrator check. A context with no session is a call with no session: Tx refuses it (ErrNoSession), so a caller that forgets to put one in gets nothing.

type sessionKey struct{}

// sessionIDRe is the shape of a login-service session id: a canonical lower-case uuid. Anything else is no session.
var sessionIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidSessionID says whether s can be a session id (a canonical lower-case uuid).
func ValidSessionID(s string) bool { return sessionIDRe.MatchString(s) }

// WithSession returns a context that carries the login-service session of the verified token (its `session_id` claim). A value that is not a canonical uuid is carried as "no session", so that a claim of the
// wrong shape is refused like a missing one and never reaches the database as a cast error.
func WithSession(ctx context.Context, sessionID string) context.Context {
	id := strings.ToLower(strings.TrimSpace(sessionID))
	if !sessionIDRe.MatchString(id) {
		id = ""
	}
	return context.WithValue(ctx, sessionKey{}, id)
}

// SessionFrom is the session id the context carries ("" when it carries none).
func SessionFrom(ctx context.Context) string {
	id, _ := ctx.Value(sessionKey{}).(string)
	return id
}

// sessionArg is the parameter of the session check: the id, or nil (SQL NULL, which no session matches).
func sessionArg(ctx context.Context) any {
	if id := SessionFrom(ctx); id != "" {
		return id
	}
	return nil
}
