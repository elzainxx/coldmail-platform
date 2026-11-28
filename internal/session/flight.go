package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"

	"github.com/coldmail-platform/platform/internal/gotrue"
)

// flight is a single flight per refresh token: while one call that exchanges a token is in progress, every other caller with the SAME token waits for it and gets its answer instead of making a call
// of its own. GoTrue rotates a refresh token at each use and treats a second use of a spent token (outside its short reuse window) as theft, ending the whole session; two tabs, or a reload during a
// silent refresh, send the same cookie at the same moment, so without this one of them could sign the user out. A tiny map, a mutex and a channel per call: nothing outside the standard library.
//
// The key is the SHA-256 of the token, so a refresh token is never a key of a long-lived structure (an entry lives only as long as its call). The call runs on a context that is not the request's
// (the first caller leaving must not fail the others), bounded by the client's own timeout; a caller that stops waiting leaves with its own context's error.
type flight struct {
	mu     sync.Mutex
	calls  map[string]*flightCall
	joined int // how many callers have ever waited for another's call (the tests read it to know a second request has arrived)
}

type flightCall struct {
	done chan struct{}
	ts   gotrue.TokenSet
	err  error
}

func keyOf(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// do runs fn once for every caller that arrives with the same token while it is running, and gives each of them its result. shared says whether this caller waited for another's call.
func (f *flight) do(ctx context.Context, token string, fn func() (gotrue.TokenSet, error)) (gotrue.TokenSet, bool, error) {
	key := keyOf(token)
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]*flightCall{}
	}
	if c, ok := f.calls[key]; ok {
		f.joined++
		f.mu.Unlock()
		select {
		case <-c.done:
			return c.ts, true, c.err
		case <-ctx.Done():
			return gotrue.TokenSet{}, true, ctx.Err()
		}
	}
	c := &flightCall{done: make(chan struct{}), err: gotrue.ErrUnavailable} // what a waiter gets if fn panics
	f.calls[key] = c
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		delete(f.calls, key)
		f.mu.Unlock()
		close(c.done)
	}()
	c.ts, c.err = fn()
	return c.ts, false, c.err
}

// pending is the number of calls in flight (for the tests).
func (f *flight) pending() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// joins is how many callers have waited for another's call so far (for the tests).
func (f *flight) joins() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.joined
}
