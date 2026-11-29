package session

import (
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// THE ATTEMPT LIMIT OF THE ENROLMENT CODE (Phase 8, A2). The code is 128 bits, so it cannot be guessed at any rate, but the route that takes it is open to anybody who knows an administrator's password, and a
// limit costs nothing: each refused code counts one failure against the administrator and against the address the request came from; Attempts failures within Window lock BOTH keys for Window, and while a key
// is locked every request of it is answered `429 rate_limited` without the code being looked at (a correct code is refused too, so a lock tells an attacker nothing about the guess). A correct code starts
// the administrator's own count again (the address's keeps running: it is the one the attacker cannot reset).
//
// WHAT IT IS NOT. It lives in this process's memory: with several instances each has its own count (the limit per administrator is Attempts times the instances in the worst case, which a 128-bit code does not
// notice), and a restart forgets it. It is the limiter of this one route; platform-wide limiters are internal/ratelimit (Phase 8, chunk B4). It remembers at most maxKeys keys (a key with no live failure and no lock is dropped
// first, then the oldest).

// AttemptWindow is the span in which failures are counted and for which a lock lasts: fifteen minutes.
const AttemptWindow = 15 * time.Minute

// The bounds of PLATFORM_ADMIN_ENROL_ATTEMPTS (config reads the same).
const (
	MinEnrolAttempts = 1
	MaxEnrolAttempts = 100
)

const maxKeys = 10000

type attemptState struct {
	fails  []time.Time // failures inside the window, oldest first
	locked time.Time   // locked until (zero: not locked)
}

type attempts struct {
	mu     sync.Mutex
	now    func() time.Time
	max    int
	window time.Duration
	keys   map[string]*attemptState
}

func newAttempts(max int, window time.Duration, now func() time.Time) *attempts {
	if now == nil {
		now = time.Now
	}
	return &attempts{now: now, max: max, window: window, keys: map[string]*attemptState{}}
}

// allow says whether none of the keys is locked; when one is, wait is how long until the last lock ends.
func (a *attempts) allow(keys ...string) (ok bool, wait time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	ok = true
	for _, k := range keys {
		st := a.keys[k]
		if st == nil || !st.locked.After(now) {
			continue
		}
		ok = false
		if d := st.locked.Sub(now); d > wait {
			wait = d
		}
	}
	return ok, wait
}

// fail counts one failure against every key; a key that reaches max failures inside the window is locked for the window and starts from nothing.
func (a *attempts) fail(keys ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.makeRoom(now, len(keys))
	for _, k := range keys {
		st := a.keys[k]
		if st == nil {
			st = &attemptState{}
			a.keys[k] = st
		}
		kept := st.fails[:0]
		for _, f := range st.fails {
			if now.Sub(f) < a.window {
				kept = append(kept, f)
			}
		}
		st.fails = append(kept, now)
		if len(st.fails) >= a.max {
			st.locked = now.Add(a.window)
			st.fails = nil
		}
	}
}

// reset forgets one key (a correct code: the administrator's own count starts again).
func (a *attempts) reset(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.keys, key)
}

// makeRoom drops what no longer counts when the table is full: first every key with no live failure and no lock, then, if that is not enough, the keys with the oldest last failure that are not locked.
func (a *attempts) makeRoom(now time.Time, adding int) {
	if len(a.keys)+adding <= maxKeys {
		return
	}
	for k, st := range a.keys {
		if st.locked.After(now) {
			continue
		}
		live := false
		for _, f := range st.fails {
			if now.Sub(f) < a.window {
				live = true
				break
			}
		}
		if !live {
			delete(a.keys, k)
		}
	}
	for len(a.keys)+adding > maxKeys {
		var oldest string
		var at time.Time
		for k, st := range a.keys {
			if st.locked.After(now) || len(st.fails) == 0 {
				continue
			}
			if last := st.fails[len(st.fails)-1]; oldest == "" || last.Before(at) {
				oldest, at = k, last
			}
		}
		if oldest == "" {
			return // everything left is locked: those keys stay
		}
		delete(a.keys, oldest)
	}
}

// defaultClientIP is the address a request came from, as the connection says: the host of RemoteAddr, an IPv6 address as its /64. It is the fallback of a service built with no rate limiter (no Config.Limits): with one, Config.ClientIP is the
// trusted-proxy-aware reader of internal/clientip (Phase 8, B4), which believes X-Forwarded-For only from the proxies the operator names, so behind a proxy the count is the real client's.
func defaultClientIP(r *http.Request) string {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return "unknown"
	}
	addr := ap.Addr().Unmap()
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}
