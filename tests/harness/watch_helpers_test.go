//go:build harness

package harness

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/entitlements"
	"github.com/coldmail-platform/platform/internal/watch"
)

// Helpers of the alert-watch tests (watch_alerts_test.go; Phase 8, chunk B2). Every name starts with `wch` so that it cannot clash with the helpers of the other files of this package.
//
// THE SHAPE: a migrated scratch database of its own (newJeEnv), the REAL watch over the platform_app pool (watch.PGStore, watch.PGLocks), a REAL leader election (entitlements.NewLeader: a session of the
// database that holds the advisory lock) and the REAL alert webhook (alerts.NewWebhook) delivering to an HTTP server of the test, which verifies the signature of every body the way Docs/alerts.md says a
// receiver should. Nothing here is a fake of what is under test: the conditions are SEEDED in the database (a drift row, a stale event through the engine's own writer, an unconverged module 3 state) and
// the alert is waited for at the receiver.
//
// WAITING WITHOUT SLEEPING: the webhook has one worker that delivers in order. After a pass of the watch the test sends one more alert of its own (the "flush") and waits for IT at the receiver: when it has
// arrived, every alert raised before it has been delivered, so "no alert of this kind arrived" is a fact and not a timeout that passed.

// wchReceived is one body the receiver accepted.
type wchReceived struct {
	Kind     string         `json:"kind"`
	Key      string         `json:"key"`
	Severity string         `json:"severity"`
	Summary  string         `json:"summary"`
	Detail   map[string]any `json:"detail"`
	Instance string         `json:"instance"`
	At       string         `json:"at"`
	raw      string
}

// wchReceiver is the webhook's other end: it verifies HMAC-SHA256(secret, timestamp + "." + body) in constant time and the age of the timestamp, and keeps what it accepted.
type wchReceiver struct {
	srv    *httptest.Server
	secret string

	mu      sync.Mutex
	got     []wchReceived
	badSigs int
	posts   atomic.Int64
}

func newWchReceiver(t *testing.T, secret string) *wchReceiver {
	t.Helper()
	r := &wchReceiver{secret: secret}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.posts.Add(1)
		body, _ := io.ReadAll(io.LimitReader(req.Body, 1<<20))
		ts := req.Header.Get(alerts.HeaderTimestamp)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(ts + "." + string(body)))
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		sec, err := strconv.ParseInt(ts, 10, 64)
		fresh := err == nil && time.Since(time.Unix(sec, 0)) < 5*time.Minute && time.Until(time.Unix(sec, 0)) < 5*time.Minute
		if req.Method != http.MethodPost || !hmac.Equal([]byte(want), []byte(req.Header.Get(alerts.HeaderSignature))) || !fresh {
			r.mu.Lock()
			r.badSigs++
			r.mu.Unlock()
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		var a wchReceived
		if err := json.Unmarshal(body, &a); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		a.raw = string(body)
		r.mu.Lock()
		r.got = append(r.got, a)
		r.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *wchReceiver) all() []wchReceived {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]wchReceived(nil), r.got...)
}

func (r *wchReceiver) ofKind(kind string) []wchReceived {
	var out []wchReceived
	for _, a := range r.all() {
		if a.Kind == kind {
			out = append(out, a)
		}
	}
	return out
}

func (r *wchReceiver) bad() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.badSigs
}

// wchStack is one instance's alerting: its election, its webhook, its watch.
type wchStack struct {
	e      *jeEnv
	w      *watch.Watcher
	hook   *alerts.Webhook
	recv   *wchReceiver
	leader *entitlements.Leader
	name   string
	flushN int
}

// wchElection is the entitlement service's leader as the watch sees it (internal/app's adapter, which the test cannot import).
type wchElection struct{ l *entitlements.Leader }

func (e wchElection) Ensure(ctx context.Context) bool { return e.l.Ensure(ctx) }

func (e wchElection) Standing() watch.Standing {
	s := e.l.Status()
	return watch.Standing{Leading: s.Leading, Losses: s.Losses}
}

// newWchStack builds one instance over the environment's pool. cfg is the watch's configuration (the interval is the minimum: the test calls Tick itself).
func newWchStack(t *testing.T, e *jeEnv, name string, cfg watch.Config, recv *wchReceiver) *wchStack {
	t.Helper()
	if recv == nil {
		recv = newWchReceiver(t, randomHex(t, 32))
	}
	log := slog.New(slog.DiscardHandler)
	hook, err := alerts.NewWebhook(alerts.WebhookConfig{URL: recv.srv.URL + "/alerts", Secret: recv.secret, DedupeWindow: 30 * time.Minute, Timeout: 5 * time.Second, Instance: name, Retries: -1}, log)
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	ctx := testCtx(t)
	hook.Start(ctx)
	t.Cleanup(hook.Close)
	leader, err := entitlements.NewLeader(e.pool, name, log, nil)
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	t.Cleanup(func() { // the session that holds the lock goes back before the pool closes
		rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = leader.Release(rctx)
	})
	if cfg.Interval == 0 {
		cfg.Interval = watch.MinInterval
	}
	w, err := watch.New(cfg, watch.Deps{
		Election: wchElection{l: leader}, Notifier: hook, Store: watch.PGStore{Pool: e.pool}, Locks: watch.PGLocks{Pool: e.pool, Key: entitlements.LeaderLockKey},
		Instance: name, Log: log,
		Disk: func(string) (watch.DiskStat, error) { return watch.DiskStat{Total: 1000, Free: 900, Avail: 900}, nil }, // a disk at 10%: the disk is not what these tests are about
	})
	if err != nil {
		t.Fatalf("watch.New: %v", err)
	}
	return &wchStack{e: e, w: w, hook: hook, recv: recv, leader: leader, name: name}
}

func (s *wchStack) tick(t *testing.T) {
	t.Helper()
	s.w.Tick(testCtx(t))
}

// flush waits until everything the webhook has accepted so far has been delivered: it sends one alert of its own and waits for it at the receiver.
func (s *wchStack) flush(t *testing.T) {
	t.Helper()
	s.flushN++
	key := fmt.Sprintf("test:flush-%s-%d", s.name, s.flushN)
	s.hook.Notify(testCtx(t), alerts.Alert{Key: key, Kind: alerts.KindTest, Severity: alerts.Warning, Summary: "flush"})
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		for _, a := range s.recv.all() {
			if a.Key == key {
				return
			}
		}
	}
	t.Fatalf("the flush alert never arrived: the webhook is stuck (%d posts, %d bad signatures)", s.recv.posts.Load(), s.recv.bad())
}

// requireOne checks that exactly n alerts of the key arrived and returns the first. Every body is signed correctly (the receiver counts the others).
func (s *wchStack) requireN(t *testing.T, key string, n int) wchReceived {
	t.Helper()
	var got []wchReceived
	for _, a := range s.recv.all() {
		if a.Key == key {
			got = append(got, a)
		}
	}
	if len(got) != n {
		t.Fatalf("%d alerts with the key %s arrived, want %d (all: %v)", len(got), key, n, wchKeys(s.recv.all()))
	}
	if s.recv.bad() != 0 {
		t.Fatalf("the receiver refused %d bodies for a bad signature or timestamp", s.recv.bad())
	}
	if n == 0 {
		return wchReceived{}
	}
	return got[0]
}

func wchKeys(all []wchReceived) []string {
	out := make([]string, len(all))
	for i, a := range all {
		out[i] = a.Key
	}
	return out
}

// wchNo is the paired control of every proof below: the same pass over a database that holds nothing to report raises none of the kind.
func (s *wchStack) requireNoKind(t *testing.T, kind string) {
	t.Helper()
	if got := s.recv.ofKind(kind); len(got) != 0 {
		t.Fatalf("%d alerts of kind %s arrived with nothing wrong in the database: %v", len(got), kind, wchKeys(got))
	}
}

// stepDown gives the leader lock up, as a stopped instance does. Only ONE instance of a database leads, and an instance that took the lock in an earlier step of a test keeps it until it steps down: a watch built
// after it is a STANDBY, which judges nothing (that is what the watch is for), so a test that builds a second stack to judge a condition steps the first one down first.
func (s *wchStack) stepDown(t *testing.T) {
	t.Helper()
	rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.leader.Release(rctx); err != nil {
		t.Fatalf("%s could not give the leader lock up: %v", s.name, err)
	}
}

// requireLeading fails, naming the cause, when this stack's watch is not the leader after its pass: a test that expects an alert from it must know that it was the one allowed to raise it.
func (s *wchStack) requireLeading(t *testing.T) {
	t.Helper()
	if st := s.w.Status(); !st.Leading {
		t.Fatalf("%s is a standby: another instance of this database holds the leader lock (an earlier stack of the test that did not step down?), so it judges no condition", s.name)
	}
}
