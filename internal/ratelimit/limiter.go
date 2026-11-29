// Package ratelimit is the platform's rate limiter (Phase 8, chunk B4; Docs/security-review.md says where each class is applied and why the numbers are what they are).
//
// THE LIMITER. A token bucket per key: it holds up to Burst tokens and refills at PerMinute/60 a second; a request takes one token or is refused with the wait until one is back. It is in the memory
// of the process (several instances each count, so the limit of a user is at worst the limit times the instances; a restart forgets: both are the price of needing no shared store, and neither
// matters at the size of the limits, which are there to stop floods and guessing, not to meter).
//
// MEMORY IS BOUNDED, BY CONSTRUCTION, WHATEVER KEYS ARE SENT. A limiter holds at most MaxKeys buckets. A bucket that has been idle for as long as it takes to refill is a full bucket, which is what a new key
// gets, so dropping it forgets nothing: those are dropped first (a sweep, at most once a second while the table is full and otherwise about once per refill time). If the table is still full after that,
// a key that has no bucket of its own SHARES one OVERFLOW bucket (OverflowMultiple times the size and the refill of an ordinary one): a flood of distinct keys (a client rotating addresses, an attacker
// feeding account names) cannot grow the table, and cannot push out the buckets of the keys that already have one; the price is that, while the flood lasts, new keys compete for the overflow bucket. The
// Set counts those decisions apart (`shared_allowed`, `shared_limited`) so an operator sees it.
//
// WHAT IT NEVER DOES. It never reads a request: the key is the caller's (internal/clientip for an address; Set.AccountKey for an account name, hashed with a key the process makes at start so that
// the names in memory cannot be matched against a list of addresses). It never blocks and never sleeps; the clock is injected.
package ratelimit

import (
	"errors"
	"math"
	"sync"
	"time"
)

// DefaultMaxKeys is how many buckets one limiter holds unless told otherwise.
const DefaultMaxKeys = 20000

// OverflowMultiple is how much larger (in size and refill) the one shared overflow bucket is than an ordinary bucket.
const OverflowMultiple = 10

// minSweepGap is the least time between two sweeps while the table is full.
const minSweepGap = time.Second

// Config is what New builds a Limiter from.
type Config struct {
	// PerMinute is the refill of a bucket, in tokens a minute, and its size unless Burst says otherwise. At least 1.
	PerMinute int
	// Burst is the size of a bucket: how many requests a key may make at once. 0 means PerMinute.
	Burst int
	// MaxKeys is the most buckets held; 0 means DefaultMaxKeys.
	MaxKeys int
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Decision is the answer to one request.
type Decision struct {
	// Allowed is true when the request may go on (a token was taken).
	Allowed bool
	// Shared is true when the key had no bucket of its own (the table was full) and the shared overflow bucket decided.
	Shared bool
	// RetryAfter is, for a refusal, how long until a token is back (at least a nanosecond; callers round it up to whole seconds).
	RetryAfter time.Duration
}

type bucket struct {
	tokens float64
	last   time.Time
}

// Limiter is a set of token buckets keyed by string. It is safe for concurrent use.
type Limiter struct {
	mu        sync.Mutex
	now       func() time.Time
	burst     float64
	perMin    float64 // tokens a minute (whole numbers only, so the waits below are exact)
	max       int
	m         map[string]*bucket
	overflow  bucket
	fullAfter time.Duration // how long an untouched bucket takes to be full again
	sweepGap  time.Duration // the least time between two sweeps when the table is not full
	lastSweep time.Time
}

// New builds a Limiter. A rate below one a minute, a burst below one or a negative bound is an error.
func New(c Config) (*Limiter, error) {
	switch {
	case c.PerMinute < 1:
		return nil, errors.New("ratelimit.New: the rate must be at least one request a minute")
	case c.Burst < 0:
		return nil, errors.New("ratelimit.New: the burst cannot be negative")
	case c.MaxKeys < 0:
		return nil, errors.New("ratelimit.New: the number of keys cannot be negative")
	}
	l := &Limiter{now: c.Now, burst: float64(c.Burst), perMin: float64(c.PerMinute), max: c.MaxKeys, m: map[string]*bucket{}}
	if l.now == nil {
		l.now = time.Now
	}
	if c.Burst == 0 {
		l.burst = float64(c.PerMinute)
	}
	if l.max == 0 {
		l.max = DefaultMaxKeys
	}
	l.fullAfter = time.Duration(l.burst * 60 * float64(time.Second) / l.perMin)
	l.sweepGap = max(l.fullAfter, minSweepGap)
	l.overflow = bucket{tokens: l.burst * OverflowMultiple, last: l.now()}
	l.lastSweep = l.now()
	return l, nil
}

// Allow takes one token from the key's bucket. A key the table has no room for is decided by the shared overflow bucket.
func (l *Limiter) Allow(key string) Decision {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, shared := l.find(key, now)
	return l.take(b, now, shared, 1)
}

// Peek answers what Allow would, and takes nothing. A key that has no bucket yet is not given one.
func (l *Limiter) Peek(key string) Decision {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.m[key]
	shared := false
	switch {
	case ok:
	case len(l.m) < l.max:
		b = &bucket{tokens: l.burst, last: now} // what a new key would be given; not stored
	default:
		b, shared = &l.overflow, true
	}
	c := *b // a copy: nothing of the real bucket moves
	return l.take(&c, now, shared, 1)
}

// Refund gives a token back to the key's bucket (a request that turned out not to count: a sign-in that succeeded). It never takes a bucket above its size, never creates one and never touches the
// overflow bucket.
func (l *Limiter) Refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if b, ok := l.m[key]; ok {
		l.refill(b, l.now(), 1, l.burst)
		b.tokens = min(l.burst, b.tokens+1)
	}
}

// Size is how many buckets are held (a test and the metrics read it); it never exceeds MaxKeys.
func (l *Limiter) Size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.m)
}

// find returns the key's bucket: its own, a new one when there is room (after sweeping what no longer counts), or the shared overflow bucket.
func (l *Limiter) find(key string, now time.Time) (b *bucket, shared bool) {
	if b, ok := l.m[key]; ok {
		return b, false
	}
	if gap := now.Sub(l.lastSweep); gap >= l.sweepGap || (len(l.m) >= l.max && gap >= minSweepGap) {
		l.sweep(now)
	}
	if len(l.m) >= l.max {
		return &l.overflow, true
	}
	b = &bucket{tokens: l.burst, last: now}
	l.m[key] = b
	return b, false
}

// sweep drops every bucket that has been idle long enough to be full again.
func (l *Limiter) sweep(now time.Time) {
	l.lastSweep = now
	for k, b := range l.m {
		if now.Sub(b.last) >= l.fullAfter {
			delete(l.m, k)
		}
	}
}

// refill brings a bucket up to date with the clock. size is the bucket's capacity and mult the refill multiple (OverflowMultiple for the overflow bucket).
func (l *Limiter) refill(b *bucket, now time.Time, mult float64, size float64) {
	if dt := now.Sub(b.last).Seconds(); dt > 0 {
		b.tokens = min(size, b.tokens+dt*l.perMin*mult/60)
		b.last = now
	} else if dt < 0 { // the clock went backwards: start again from here, keeping the tokens
		b.last = now
	}
}

func (l *Limiter) take(b *bucket, now time.Time, shared bool, n float64) Decision {
	mult, size := 1.0, l.burst
	if shared {
		mult, size = OverflowMultiple, l.burst*OverflowMultiple
	}
	l.refill(b, now, mult, size)
	if b.tokens >= n {
		b.tokens -= n
		return Decision{Allowed: true, Shared: shared}
	}
	wait := time.Duration(math.Ceil((n - b.tokens) * 60 * float64(time.Second) / (l.perMin * mult)))
	return Decision{Shared: shared, RetryAfter: max(wait, time.Nanosecond)}
}
