package jobengine

import (
	"testing"
	"time"
)

// The memory of a walk that was cut off (walkmemory.go): used once, forgotten when old, forgotten when it cannot be used, bounded.

func TestWalkMemory_IsUsedOnceAndForgottenWhenOldOrUnusable(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	w := newWalkMemory()
	w.now = func() time.Time { return now }
	w.put("job-1", walkResume{cursor: "c1", read: 2000, skipped: 3})
	r, ok := w.take("job-1")
	if !ok || r.cursor != "c1" || r.read != 2000 || r.skipped != 3 {
		t.Fatalf("take = %+v, %v; want what was put", r, ok)
	}
	if _, ok := w.take("job-1"); ok {
		t.Error("a memory was used twice: it is taken out when a walk begins")
	}
	if _, ok := w.take("job-2"); ok {
		t.Error("a memory of a job that was never put")
	}
	// too old
	w.put("job-1", walkResume{cursor: "c1"})
	now = now.Add(walkMemoryMaxAge + time.Second)
	if _, ok := w.take("job-1"); ok {
		t.Error("a memory older than the limit was used")
	}
	// the control: not yet too old
	w.put("job-1", walkResume{cursor: "c1"})
	now = now.Add(walkMemoryMaxAge - time.Second)
	if _, ok := w.take("job-1"); !ok {
		t.Error("a memory inside the limit was forgotten")
	}
	// a memory whose walks read no page twice in a row is not kept; one miss is
	w.put("job-3", walkResume{cursor: "c", misses: walkMemoryMaxMiss - 1})
	if _, ok := w.take("job-3"); !ok {
		t.Error("a memory with one miss less than the limit was forgotten")
	}
	w.put("job-3", walkResume{cursor: "c", misses: walkMemoryMaxMiss})
	if _, ok := w.take("job-3"); ok {
		t.Error("a memory that missed as often as the limit was kept")
	}
	// a nil memory (a Registry built by hand) remembers nothing and does not panic
	var none *walkMemory
	none.put("x", walkResume{cursor: "c"})
	if _, ok := none.take("x"); ok {
		t.Error("a nil memory remembered")
	}
}

func TestWalkMemory_IsBounded_ByTheNumberOfJobsAndForgetsTheOldFirst(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	w := newWalkMemory()
	w.now = func() time.Time { return now }
	for i := 0; i < walkMemoryMaxJobs; i++ {
		w.put(string(rune('a'+i%26))+string(rune('A'+i/26)), walkResume{cursor: "c"})
	}
	if w.size() != walkMemoryMaxJobs {
		t.Fatalf("%d remembered, want %d", w.size(), walkMemoryMaxJobs)
	}
	w.put("one-too-many", walkResume{cursor: "c"})
	if w.size() != walkMemoryMaxJobs {
		t.Errorf("a full memory grew to %d", w.size())
	}
	if _, ok := w.take("one-too-many"); ok {
		t.Error("a full memory of fresh entries made room for another")
	}
	// when the entries are old, a new one takes the room
	now = now.Add(walkMemoryMaxAge + time.Minute)
	w.put("fresh", walkResume{cursor: "c"})
	if r, ok := w.take("fresh"); !ok || r.cursor != "c" {
		t.Error("a full memory of old entries did not make room")
	}
}
