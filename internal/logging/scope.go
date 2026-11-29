package logging

import (
	"context"
	"sync"
)

// THE REQUEST SCOPE (Phase 8, chunk B2). The access log is written by the outermost middleware, after the handler has run, and it names the authenticated user, which only the handlers further in know. The scope is
// the one mutable thing in the request's context that carries it back out: the middleware (internal/httpapi) puts a Scope in the context before anything runs, a handler that has authenticated the request calls
// SetUser, and the middleware reads it when it writes the line. What is kept is the platform's OWN id of the user (a UUID, public.users.id) and nothing else: SetUser refuses any other text, so an address, a name or a
// token cannot reach the access log through it.

// Scope is what a request's middleware and its handlers share. The zero value is empty; it is safe for concurrent use.
type Scope struct {
	mu   sync.Mutex
	user string
}

type scopeKey struct{}

// WithScope returns a context carrying a new, empty Scope, and the Scope.
func WithScope(ctx context.Context) (context.Context, *Scope) {
	s := &Scope{}
	return context.WithValue(ctx, scopeKey{}, s), s
}

// ScopeFrom returns the Scope of ctx, or nil when it has none (a nil Scope reads as empty and refuses writes).
func ScopeFrom(ctx context.Context) *Scope {
	s, _ := ctx.Value(scopeKey{}).(*Scope)
	return s
}

// IsUUID says whether s is the textual form of a UUID (8-4-4-4-12 hexadecimal digits, either case): the shape of every id the platform gives a user.
func IsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// SetUser records the platform's own id of the authenticated user in the request's scope. It does nothing when the context has no scope or id is not a UUID. The last call wins.
func SetUser(ctx context.Context, id string) {
	s := ScopeFrom(ctx)
	if s == nil || !IsUUID(id) {
		return
	}
	s.mu.Lock()
	s.user = id
	s.mu.Unlock()
}

// User is the user id the request recorded, or "" when it recorded none.
func (s *Scope) User() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.user
}
