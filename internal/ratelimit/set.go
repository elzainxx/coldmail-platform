package ratelimit

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coldmail-platform/platform/internal/clientip"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/metrics"
)

// Class names a kind of traffic that has its own limiter. The set is closed: it is the label of the metrics and the column "rate limit class" of the route inventory in Docs/security-review.md (a test
// holds the document to Classes), so a client can never make a new one.
type Class string

// The classes. Each says what the bucket is keyed by and what it protects.
const (
	// ClassLoginIP: POST /session/login, per client address. A sign-in that succeeds gives its token back, so the limit is on failures.
	ClassLoginIP Class = "login_ip"
	// ClassLoginAccount: the same route, per account name (hashed). It answers the same way whether or not the account exists, and takes the token back on a success too.
	ClassLoginAccount Class = "login_account"
	// ClassRefreshIP: POST /session/refresh, per client address.
	ClassRefreshIP Class = "refresh_ip"
	// ClassSessionIP: every other /session/ route (forgot, set-password, password, mfa/enroll, mfa/verify, me), per client address.
	ClassSessionIP Class = "session_ip"
	// ClassForgotAccount: POST /session/forgot, per account name (hashed): keeps the recovery mail from being a way to flood an inbox.
	ClassForgotAccount Class = "forgot_account"
	// ClassMFAUser: POST /session/mfa/verify, per signed-in user (the user the platform itself verified, whatever address the guesses come from): a six-digit code is guessable, so the guesses at one user's second factor are counted whoever sends them. A right code gives its token back.
	ClassMFAUser Class = "mfa_user"
	// ClassAPIUser: every /v1/ route of the job API, per signed-in user.
	ClassAPIUser Class = "api_user"
	// ClassAPIAnon: a request to /v1/ that authentication refused, per client address.
	ClassAPIAnon Class = "api_anon"
	// ClassAdmin: every /v1/admin/ route, per administrator.
	ClassAdmin Class = "admin"
	// ClassUnsubscribe: GET and POST /u/{token}, per client address.
	ClassUnsubscribe Class = "unsubscribe_ip"
)

// numClasses is len(classes); a test holds the two to each other.
const numClasses = 10

var classes = []Class{ClassLoginIP, ClassLoginAccount, ClassRefreshIP, ClassSessionIP, ClassForgotAccount, ClassMFAUser, ClassAPIUser, ClassAPIAnon, ClassAdmin, ClassUnsubscribe}

// Classes lists every class, in the order the documents name them.
func Classes() []Class { return append([]Class(nil), classes...) }

// The decisions the metrics count, a closed set: a request is allowed or limited by its key's own bucket, or by the shared overflow bucket when the table had no room for its key.
const (
	DecisionAllowed       = "allowed"
	DecisionLimited       = "limited"
	DecisionSharedAllowed = "shared_allowed"
	DecisionSharedLimited = "shared_limited"
)

var decisions = []string{DecisionAllowed, DecisionLimited, DecisionSharedAllowed, DecisionSharedLimited}

func decisionIndex(d Decision) int {
	switch {
	case d.Allowed && !d.Shared:
		return 0
	case !d.Allowed && !d.Shared:
		return 1
	case d.Allowed:
		return 2
	}
	return 3
}

// SetConfig is what NewSet builds the limiters from: one rate per class (requests a minute; also the size of the bucket), the one bound on the keys of a limiter, the clock and the way a client's
// address is read.
type SetConfig struct {
	// Enabled is PLATFORM_RATE_LIMIT_ENABLED. False builds no limiter: every Allow is allowed and nothing is counted.
	Enabled bool

	LoginPerMinuteIP       int
	LoginPerMinuteAccount  int
	RefreshPerMinuteIP     int
	SessionPerMinuteIP     int
	APIPerMinuteUser       int
	APIAnonPerMinuteIP     int
	AdminPerMinute         int
	UnsubscribePerMinuteIP int

	// MaxKeys bounds every limiter (see Limiter); 0 means DefaultMaxKeys.
	MaxKeys int
	// Now is the clock of every limiter; nil means time.Now.
	Now func() time.Time
	// Client reads the client's address of a request; nil trusts no proxy (the connection's own address).
	Client *clientip.Resolver
}

// Set is every limiter of the platform, the count of their decisions and the one way a 429 is written. It is safe for concurrent use. A nil *Set limits nothing.
type Set struct {
	enabled    bool
	limiters   map[Class]*Limiter
	client     *clientip.Resolver
	accountKey [32]byte
	counts     [numClasses][4]atomic.Uint64
}

// NewSet builds the limiters. With Enabled false it builds none; with it true every rate must be at least 1.
func NewSet(c SetConfig) (*Set, error) {
	s := &Set{enabled: c.Enabled, client: c.Client, limiters: map[Class]*Limiter{}}
	if _, err := rand.Read(s.accountKey[:]); err != nil {
		return nil, fmt.Errorf("ratelimit.NewSet: %w", err)
	}
	if !c.Enabled {
		return s, nil
	}
	rates := map[Class]int{
		ClassLoginIP: c.LoginPerMinuteIP, ClassLoginAccount: c.LoginPerMinuteAccount, ClassRefreshIP: c.RefreshPerMinuteIP, ClassSessionIP: c.SessionPerMinuteIP,
		ClassForgotAccount: c.LoginPerMinuteAccount, ClassMFAUser: c.LoginPerMinuteAccount, ClassAPIUser: c.APIPerMinuteUser, ClassAPIAnon: c.APIAnonPerMinuteIP, ClassAdmin: c.AdminPerMinute, ClassUnsubscribe: c.UnsubscribePerMinuteIP,
	}
	for _, cl := range classes {
		l, err := New(Config{PerMinute: rates[cl], MaxKeys: c.MaxKeys, Now: c.Now})
		if err != nil {
			return nil, fmt.Errorf("ratelimit.NewSet: class %s: %w", cl, err)
		}
		s.limiters[cl] = l
	}
	return s, nil
}

// Enabled says whether the set limits anything.
func (s *Set) Enabled() bool { return s != nil && s.enabled }

// ClientKey is the client's address of a request as a bucket key (internal/clientip: the connection's own address, or the forwarded one when the peer is a trusted proxy).
func (s *Set) ClientKey(r *http.Request) string {
	if s == nil {
		return clientip.PeerKey(r.RemoteAddr)
	}
	return s.client.Key(r)
}

// AccountKey is the key of an account name: the name trimmed and lower-cased, then an HMAC-SHA-256 under a key made at start and kept in memory only, cut to 16 bytes. It is the same for every
// spelling of one name, differs between names, and is not a hash anybody can check a list of addresses against.
func (s *Set) AccountKey(identifier string) string {
	var k [32]byte
	if s != nil {
		k = s.accountKey
	}
	m := hmac.New(sha256.New, k[:])
	m.Write([]byte("account|v1|" + strings.ToLower(strings.TrimSpace(identifier))))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// Allow takes one token of the class's bucket for the key and counts the decision. A set that is nil or disabled allows everything.
func (s *Set) Allow(c Class, key string) Decision {
	l := s.limiter(c)
	if l == nil {
		return Decision{Allowed: true}
	}
	d := l.Allow(key)
	s.count(c, d)
	return d
}

// Refund gives the token back (a request that did not count after all).
func (s *Set) Refund(c Class, key string) {
	if l := s.limiter(c); l != nil {
		l.Refund(key)
	}
}

// Gate is Allow plus the answer: it writes the 429 for a refusal and returns false (the caller stops), and returns true for a request that may go on.
func (s *Set) Gate(c Class, w http.ResponseWriter, r *http.Request, key string) bool {
	d := s.Allow(c, key)
	if !d.Allowed {
		Reject(w, r, d)
		return false
	}
	return true
}

// Limiter returns the class's limiter as the unsubscribe endpoint uses it (a view that counts), or nil for a nil or disabled set.
func (s *Set) Limiter(c Class) *Counted {
	if s.limiter(c) == nil {
		return nil
	}
	return &Counted{s: s, c: c}
}

// Counted is one class of a Set as an Allow(key) function that counts its decisions.
type Counted struct {
	s *Set
	c Class
}

// Allow takes a token for the key.
func (c *Counted) Allow(key string) Decision { return c.s.Allow(c.c, key) }

func (s *Set) limiter(c Class) *Limiter {
	if s == nil || !s.enabled {
		return nil
	}
	return s.limiters[c]
}

func (s *Set) count(c Class, d Decision) {
	for i, cl := range classes {
		if cl == c {
			s.counts[i][decisionIndex(d)].Add(1)
			return
		}
	}
}

// Stat is what the metrics read of one class.
type Stat struct {
	Class     Class
	Decisions map[string]uint64
	Keys      int
}

// Stats reads every class's counters and table size.
func (s *Set) Stats() []Stat {
	out := make([]Stat, 0, len(classes))
	for i, cl := range classes {
		st := Stat{Class: cl, Decisions: map[string]uint64{}}
		if s != nil {
			for j, d := range decisions {
				st.Decisions[d] = s.counts[i][j].Load()
			}
			if l := s.limiter(cl); l != nil {
				st.Keys = l.Size()
			}
		} else {
			for _, d := range decisions {
				st.Decisions[d] = 0
			}
		}
		out = append(out, st)
	}
	return out
}

// Register adds the two metrics of the limiter to the registry, read at scrape time: `coldmail_ratelimit_decisions_total{class,decision}` and `coldmail_ratelimit_keys{class}`. Every label value
// comes from a closed set (Classes and the four decisions); every combination has a series, at 0 until it happens.
func (s *Set) Register(reg *metrics.Registry) {
	reg.Collect(func(c *metrics.Collector) {
		for _, st := range s.Stats() {
			for _, d := range decisions {
				c.Counter("coldmail_ratelimit_decisions_total", "Requests the rate limiter decided, by class (what it limits) and decision: allowed or limited by the key's own bucket, shared_allowed or shared_limited by the shared overflow bucket that keys without a bucket of their own use when the table is full.", float64(st.Decisions[d]), "class", string(st.Class), "decision", d)
			}
			c.Gauge("coldmail_ratelimit_keys", "Buckets a class's limiter holds right now (bounded; a table at its bound sends new keys to the shared overflow bucket).", float64(st.Keys), "class", string(st.Class))
		}
	})
}

// Message is the one text of a 429: nothing of the request, the key or the limit.
const Message = "Too many requests. Wait a moment and try again."

// Code is the machine code of a 429, the same word the session routes and the modules use.
const Code = "rate_limited"

// MaxRetryAfter caps the header: a client is never told to wait longer than an hour.
const MaxRetryAfter = time.Hour

// Reject writes the 429 of a refused request: the platform's error envelope with the fixed message and no detail, `Retry-After` in whole seconds (at least one), `Cache-Control: no-store`. It tells
// the caller how long to wait and nothing else: not which key, which class or how many requests it made.
func Reject(w http.ResponseWriter, r *http.Request, d Decision) {
	w.Header().Set("Retry-After", strconv.Itoa(RetryAfterSeconds(d.RetryAfter)))
	w.Header().Set("Cache-Control", "no-store")
	httpapi.WriteError(w, r, http.StatusTooManyRequests, Code, Message)
}

// RetryAfterSeconds is a wait rounded UP to whole seconds, at least one and at most MaxRetryAfter.
func RetryAfterSeconds(d time.Duration) int {
	d = min(max(d, 0), MaxRetryAfter)
	s := int((d + time.Second - 1) / time.Second)
	return max(s, 1)
}

// Gate is what an authenticated API (the job API, the admin API) asks of the limiter. A nil Gate limits nothing.
type Gate interface {
	// Authenticated is called once per request whose login has been verified, with the platform's own id of the user (the administrator's, for the admin API). It returns false after writing the 429.
	Authenticated(w http.ResponseWriter, r *http.Request, id string) bool
	// Refused is called when authentication refused a request, before the refusal is written. It returns true when the refusal may be sent as planned, and false after writing a 429 INSTEAD of it
	// (the client address has been refused too often in a minute).
	Refused(w http.ResponseWriter, r *http.Request) bool
}

// APIGate is the Gate of the job API: a bucket per user, and a bucket per client address for the requests authentication refused.
func (s *Set) APIGate() Gate { return setGate{s: s, user: ClassAPIUser} }

// AdminGate is the Gate of the admin API: a bucket per administrator, and the same per-address bucket for what authentication refused.
func (s *Set) AdminGate() Gate { return setGate{s: s, user: ClassAdmin} }

type setGate struct {
	s    *Set
	user Class
}

func (g setGate) Authenticated(w http.ResponseWriter, r *http.Request, id string) bool {
	if id == "" {
		return true // never a bucket for nobody; the caller's own checks refuse such a request
	}
	return g.s.Gate(g.user, w, r, id)
}

func (g setGate) Refused(w http.ResponseWriter, r *http.Request) bool {
	return g.s.Gate(ClassAPIAnon, w, r, g.s.ClientKey(r))
}
