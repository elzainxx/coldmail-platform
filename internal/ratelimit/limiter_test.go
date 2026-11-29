package ratelimit

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Unix(1_700_000_000, 0)} }

func (c *fakeClock) now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) advance(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.t = c.t.Add(d) }

func newLimiter(t *testing.T, c *fakeClock, perMin, maxKeys int) *Limiter {
	t.Helper()
	l, err := New(Config{PerMinute: perMin, MaxKeys: maxKeys, Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestLimiter_BitesAtNPlusOneAndNPasses(t *testing.T) {
	clk := newClock()
	l := newLimiter(t, clk, 5, 100)
	for i := 1; i <= 5; i++ { // the control: N requests all pass
		if d := l.Allow("k"); !d.Allowed {
			t.Fatalf("request %d of 5 was refused", i)
		}
	}
	d := l.Allow("k") // N+1
	if d.Allowed {
		t.Fatal("the 6th request of a limit of 5 was allowed")
	}
	if d.Shared {
		t.Fatal("a key with a bucket of its own was decided by the overflow bucket")
	}
	// 5 a minute refills one token every 12 seconds: the wait is what is left of that
	if d.RetryAfter <= 0 || d.RetryAfter > 12*time.Second {
		t.Fatalf("RetryAfter = %v, want a positive wait of at most 12s", d.RetryAfter)
	}
	if RetryAfterSeconds(d.RetryAfter) != 12 {
		t.Fatalf("RetryAfterSeconds = %d, want 12 for an empty bucket", RetryAfterSeconds(d.RetryAfter))
	}
}

func TestLimiter_RetryAfterIsTheTrueWaitAndTheBucketRefillsEvenly(t *testing.T) {
	clk := newClock()
	l := newLimiter(t, clk, 6, 100) // one token every 10 seconds
	for i := 0; i < 6; i++ {
		l.Allow("k")
	}
	clk.advance(4 * time.Second)
	d := l.Allow("k")
	if d.Allowed {
		t.Fatal("4 seconds after the bucket emptied it already has a token")
	}
	if got := RetryAfterSeconds(d.RetryAfter); got != 6 {
		t.Fatalf("after 4 of 10 seconds the wait is %d seconds, want 6", got)
	}
	clk.advance(5 * time.Second) // 9 seconds: still short of the token
	if l.Allow("k").Allowed {
		t.Fatal("9 seconds after the bucket emptied it already has a token")
	}
	clk.advance(1100 * time.Millisecond) // just past 10 seconds
	if !l.Allow("k").Allowed {
		t.Fatal("the token did not come back after the wait the answer named")
	}
	if l.Allow("k").Allowed {
		t.Fatal("only one token came back, two requests passed")
	}
	// a long silence does not bank requests: a bucket never holds more than its size
	clk.advance(48 * time.Hour)
	got := 0
	for i := 0; i < 20; i++ {
		if l.Allow("k").Allowed {
			got++
		}
	}
	if got != 6 {
		t.Fatalf("after two days of silence %d of 20 requests passed, want exactly the size 6", got)
	}
}

func TestLimiter_BucketsAreIndependent(t *testing.T) {
	clk := newClock()
	l := newLimiter(t, clk, 3, 100)
	for i := 0; i < 3; i++ {
		l.Allow("noisy")
	}
	if l.Allow("noisy").Allowed {
		t.Fatal("the control failed: the noisy key is not limited")
	}
	for _, k := range []string{"quiet", "another", "a third"} {
		for i := 0; i < 3; i++ {
			if !l.Allow(k).Allowed {
				t.Fatalf("key %q was limited by another key's traffic", k)
			}
		}
	}
}

func TestLimiter_PeekTakesNothingAndRefundGivesOneBackButNeverMoreThanTheSize(t *testing.T) {
	clk := newClock()
	l := newLimiter(t, clk, 2, 100)
	for i := 0; i < 10; i++ { // a peek, however often, is not a request
		if !l.Peek("k").Allowed {
			t.Fatal("a peek of a fresh key was refused")
		}
	}
	if l.Size() != 0 {
		t.Fatalf("a peek made %d buckets", l.Size())
	}
	l.Allow("k")
	l.Allow("k")
	if l.Peek("k").Allowed {
		t.Fatal("a peek of an empty bucket was allowed")
	}
	if l.Allow("k").Allowed {
		t.Fatal("the control failed: the bucket is not empty")
	}
	l.Refund("k")
	if !l.Allow("k").Allowed {
		t.Fatal("a refunded token was not usable")
	}
	if l.Allow("k").Allowed {
		t.Fatal("one refund gave two tokens")
	}
	// a refund of a key that has nothing taken does not lift the bucket above its size
	l.Refund("fresh")
	l.Refund("fresh")
	l.Refund("fresh")
	if l.Size() != 1 {
		t.Fatalf("refunding unknown keys created buckets: %d", l.Size())
	}
	got := 0
	for i := 0; i < 5; i++ {
		if l.Allow("k2").Allowed {
			got++
		}
		l.Refund("k2")
		l.Refund("k2")
	}
	if got != 5 { // each request took one and the refunds gave back; the size is 2, so none was ever limited
		t.Fatalf("with refunds %d of 5 passed", got)
	}
	l.Refund("k2")
	l.Refund("k2")
	l.Refund("k2")
	pass := 0
	for i := 0; i < 5; i++ {
		if l.Allow("k2").Allowed {
			pass++
		}
	}
	if pass != 2 {
		t.Fatalf("after extra refunds %d of 5 passed, want the size 2", pass)
	}
}

func TestLimiter_MemoryIsBoundedUnderAFloodOfDistinctKeys(t *testing.T) {
	clk := newClock()
	const bound = 200
	l := newLimiter(t, clk, 2, bound)
	// two keys that are already known and in good standing
	l.Allow("known-a")
	l.Allow("known-b")
	for i := 0; i < 50000; i++ {
		l.Allow(fmt.Sprintf("flood-%d", i))
		if n := l.Size(); n > bound {
			t.Fatalf("the table holds %d buckets after %d distinct keys, past its bound of %d", n, i+1, bound)
		}
	}
	if n := l.Size(); n != bound {
		t.Fatalf("the table holds %d buckets after the flood, want its bound %d (the flood fills it)", n, bound)
	}
	// the keys that had a bucket before the flood still have their own: the flood did not push them out
	if d := l.Allow("known-a"); !d.Allowed || d.Shared {
		t.Fatalf("a key that had a bucket lost it in the flood: %+v", d)
	}
	// the control: a limiter whose bound is far above the keys it sees holds every one of them
	big := newLimiter(t, clk, 2, 1_000_000)
	for i := 0; i < 5000; i++ {
		big.Allow(fmt.Sprintf("k-%d", i))
	}
	if big.Size() != 5000 {
		t.Fatalf("a limiter below its bound holds %d of 5000 keys", big.Size())
	}
}

func TestLimiter_AKeyThatHasNoRoomSharesOneOverflowBucketAndTheFloodCannotTakeMoreThanItsShare(t *testing.T) {
	clk := newClock()
	l := newLimiter(t, clk, 2, 3)
	for _, k := range []string{"a", "b", "c"} { // fill the table
		l.Allow(k)
	}
	if l.Size() != 3 {
		t.Fatalf("table of %d, want 3", l.Size())
	}
	// the overflow bucket is OverflowMultiple times an ordinary bucket: 20 tokens for 2 a minute
	shared := 0
	for i := 0; i < 100; i++ {
		d := l.Allow(fmt.Sprintf("new-%d", i))
		if !d.Shared {
			t.Fatalf("a key with no room got a bucket of its own (%+v)", d)
		}
		if d.Allowed {
			shared++
		}
	}
	if shared != 2*OverflowMultiple {
		t.Fatalf("the overflow bucket let %d requests through, want exactly its size %d", shared, 2*OverflowMultiple)
	}
	if l.Size() != 3 {
		t.Fatalf("the table grew to %d", l.Size())
	}
	// the keys that already had a bucket are untouched by the flood of strangers
	if d := l.Allow("a"); !d.Allowed || d.Shared {
		t.Fatalf("a known key was affected by the overflow: %+v", d)
	}
	// the overflow refills at OverflowMultiple times the rate: 20 a minute is one every 3 seconds
	clk.advance(3100 * time.Millisecond)
	if d := l.Allow("stranger"); !d.Allowed || !d.Shared {
		t.Fatalf("the overflow bucket did not refill: %+v", d)
	}
	// the control: the same flood into a table with room gives every key its own bucket and nothing is shared
	roomy := newLimiter(t, clk, 2, 1000)
	for i := 0; i < 100; i++ {
		if d := roomy.Allow(fmt.Sprintf("new-%d", i)); d.Shared || !d.Allowed {
			t.Fatalf("a key was shared in a table with room: %+v", d)
		}
	}
}

func TestLimiter_AnIdleBucketIsForgottenWithoutLossAndMakesRoomAgain(t *testing.T) {
	clk := newClock()
	l := newLimiter(t, clk, 4, 3) // a bucket is full again 60 seconds after its last use
	for _, k := range []string{"a", "b", "c"} {
		l.Allow(k)
	}
	if d := l.Allow("d"); !d.Shared {
		t.Fatal("the table is full and a fourth key was given a bucket")
	}
	clk.advance(2 * time.Minute) // every bucket is full again: dropping them forgets nothing
	d := l.Allow("d")
	if d.Shared || !d.Allowed {
		t.Fatalf("after the idle buckets were swept a new key still shared the overflow: %+v", d)
	}
	if l.Size() > 3 {
		t.Fatalf("the table is %d", l.Size())
	}
	// a bucket that is NOT yet full is kept (losing it would forgive what the key took)
	l2 := newLimiter(t, clk, 4, 2)
	for i := 0; i < 4; i++ {
		l2.Allow("busy")
	}
	l2.Allow("other")
	clk.advance(10 * time.Second) // 'busy' has 0.67 of a token: not full
	l2.Allow("third")
	if d := l2.Allow("busy"); d.Allowed {
		t.Fatalf("a key with an emptied bucket was forgiven by a sweep: %+v", d)
	}
}

func TestLimiter_AClockThatGoesBackwardsGivesNothingAway(t *testing.T) {
	clk := newClock()
	l := newLimiter(t, clk, 2, 10)
	l.Allow("k")
	l.Allow("k")
	clk.advance(-time.Hour)
	if l.Allow("k").Allowed {
		t.Fatal("a clock that stepped back refilled a bucket")
	}
}

func TestLimiter_NewRefusesWhatCannotWork(t *testing.T) {
	for name, c := range map[string]Config{"no rate": {}, "negative burst": {PerMinute: 1, Burst: -1}, "negative bound": {PerMinute: 1, MaxKeys: -1}} {
		if _, err := New(c); err == nil {
			t.Errorf("%s: New accepted it", name)
		}
	}
	if _, err := New(Config{PerMinute: 1}); err != nil {
		t.Errorf("the control failed: %v", err)
	}
}

func TestLimiter_ConcurrentRequestsNeverTakeMoreThanTheSize(t *testing.T) {
	clk := newClock()
	l := newLimiter(t, clk, 50, 100)
	var wg sync.WaitGroup
	var mu sync.Mutex
	passed := 0
	start := make(chan struct{})
	for g := 0; g < 40; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < 10; i++ {
				if l.Allow("one-key").Allowed {
					mu.Lock()
					passed++
					mu.Unlock()
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	if passed != 50 {
		t.Fatalf("400 concurrent requests on a bucket of 50 let %d through", passed)
	}
}
