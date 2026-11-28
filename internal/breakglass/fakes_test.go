package breakglass

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// ids used by the tests
const (
	adminID   = "11111111-1111-4111-8111-111111111111"
	adminName = "Ada Admin"
	acctID    = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	ownerID   = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	smtpHost  = "smtp.canary-host.example.test"
	smtpUser  = "canary-user@example.test"
	smtpPort  = 587
)

// newCanary makes a secret that exists only for this test run (so no real-looking credential is stored in the repository, and a leak of it is a leak of THIS run's value).
func newCanary(t testing.TB) string {
	t.Helper()
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "CANARY-" + hex.EncodeToString(b)
}

// moduleBody is module 3's 200 body for the break-glass route.
func moduleBody(account, owner, secret string) []byte {
	b, _ := json.Marshal(map[string]any{"account_id": account, "user_id": owner, "smtp_host": smtpHost, "smtp_port": smtpPort, "smtp_username": smtpUser, "smtp_secret": secret})
	return b
}

// recorder is the shared order of the events of a test: the fake module and the fake audit writer append to the same one.
type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) add(e string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *recorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func (r *recorder) count(prefix string) int {
	n := 0
	for _, e := range r.got() {
		if strings.HasPrefix(e, prefix) {
			n++
		}
	}
	return n
}

// fakeModule is module 3 as the Service sees it.
type fakeModule struct {
	rec          *recorder
	canary       string
	account      Account
	accountErr   error
	revealErr    error
	badReveal    func() *Revealed // when set, the answer of Reveal instead of the good one
	last         RevealIn
	issued       []*Revealed // every Revealed the fake handed out
	beforeReturn func()      // runs after the answer was made and before it is returned (a test cancels the caller here)
	views        [][]byte    // the backing bytes of each issued secret (a copy of the slice header taken before any Wipe), so a test can prove they were overwritten
}

func newFakeModule(rec *recorder, canary string) *fakeModule {
	return &fakeModule{rec: rec, canary: canary, account: Account{ID: acctID, UserID: ownerID}}
}

func (f *fakeModule) Account(_ context.Context, id string) (Account, error) {
	f.rec.add("module:lookup")
	if f.accountErr != nil {
		return Account{}, f.accountErr
	}
	a := f.account
	return a, nil
}

func (f *fakeModule) Reveal(_ context.Context, id string, in RevealIn) (*Revealed, error) {
	f.rec.add("module:reveal")
	f.last = in
	if f.revealErr != nil {
		return nil, f.revealErr
	}
	var rev *Revealed
	if f.badReveal != nil {
		rev = f.badReveal()
	} else {
		var ok bool
		rev, ok = parseRevealed(moduleBody(id, f.account.UserID, f.canary))
		if !ok {
			panic("the fake's own body does not parse")
		}
	}
	if f.beforeReturn != nil {
		f.beforeReturn()
	}
	f.issued = append(f.issued, rev)
	if rev != nil {
		f.views = append(f.views, rev.secret)
	}
	return rev, nil
}

// allZero reports whether every byte of b is zero (and b is not empty: an empty view proves nothing).
func allZero(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// fakeAudit is the audit writer: it records every row and can be told to refuse some.
type fakeAudit struct {
	rec  *recorder
	rows []admin.BreakGlassAudit
	ids  []string
	fail func(e admin.BreakGlassAudit) error
}

func (f *fakeAudit) AuditBreakGlass(_ context.Context, adminID string, e admin.BreakGlassAudit) error {
	if f.fail != nil {
		if err := f.fail(e); err != nil {
			f.rec.add("audit:" + e.Outcome + ":refused")
			return err
		}
	}
	f.rec.add("audit:" + e.Outcome)
	f.rows = append(f.rows, e)
	f.ids = append(f.ids, adminID)
	return nil
}

// clock is a movable clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// logBuf is a log handler writing into a buffer at the lowest level, so a test can read every line the code under test wrote.
type logBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *logBuf) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(l, &slog.HandlerOptions{Level: slog.Level(-8)}))
}

// rig is a Service over the fakes, with the clock and the log captured.
type rig struct {
	t      *testing.T
	svc    *Service
	mod    *fakeModule
	aud    *fakeAudit
	rec    *recorder
	clk    *clock
	logs   *logBuf
	canary string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	rec := &recorder{}
	r := &rig{t: t, rec: rec, clk: newClock(), logs: &logBuf{}, canary: newCanary(t)}
	r.mod = newFakeModule(rec, r.canary)
	r.aud = &fakeAudit{rec: rec}
	svc, err := New(Config{Module: r.mod, Audit: r.aud, MFAFresh: 120 * time.Second, Now: r.clk.now, Log: r.logs.logger()})
	if err != nil {
		t.Fatal(err)
	}
	r.svc = svc
	return r
}

// good is a request that passes every gate: a code entered ten seconds ago.
func (r *rig) good() Request {
	return Request{AdminID: adminID, AdminName: adminName, AccountID: acctID, Confirm: acctID, Reason: "customer lost the password of the mailbox", TOTPAt: r.clk.now().Add(-10 * time.Second)}
}
