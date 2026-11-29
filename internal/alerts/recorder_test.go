package alerts

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestRecorder_KeepsAlertsInOrderAndFindsThemByKind(t *testing.T) {
	r := NewRecorder()
	if r.Len() != 0 || len(r.All()) != 0 {
		t.Fatal("a new recorder is not empty")
	}
	detail := map[string]any{"n": 1}
	r.Notify(context.Background(), Alert{Kind: KindJobStale, Key: "a", Detail: detail})
	r.Notify(context.Background(), Alert{Kind: KindModuleDown, Key: "b"})
	r.Notify(context.Background(), Alert{Kind: KindJobStale, Key: "c"})
	detail["n"] = 2 // the caller reuses its map: what was recorded does not change
	all := r.All()
	if len(all) != 3 || all[0].Key != "a" || all[1].Key != "b" || all[2].Key != "c" {
		t.Fatalf("All() = %v", all)
	}
	if all[0].Detail["n"] != 1 {
		t.Errorf("the recorded detail followed the caller's map: %v", all[0].Detail)
	}
	if got := r.ByKind(KindJobStale); len(got) != 2 || got[0].Key != "a" || got[1].Key != "c" {
		t.Errorf("ByKind(job_stale) = %v", got)
	}
	// the control: a kind nobody raised is empty, and All is a copy
	if got := r.ByKind(KindBalanceDrift); len(got) != 0 {
		t.Errorf("ByKind(balance_drift) = %v", got)
	}
	all[0].Key = "changed"
	if r.All()[0].Key != "a" {
		t.Error("All() returned the recorder's own slice")
	}
	if r.Len() != 3 {
		t.Errorf("Len = %d", r.Len())
	}
}

func TestRecorder_WaitReturnsAnAlertThatArrivesLateAndTimesOutWhenNoneDoes(t *testing.T) {
	r := NewRecorder()
	if _, ok := r.Wait(KindLeaderLost, 30*time.Millisecond); ok {
		t.Fatal("Wait found an alert in an empty recorder")
	}
	go func() {
		time.Sleep(40 * time.Millisecond)
		r.Notify(context.Background(), Alert{Kind: KindJobStale, Key: "other kind"})
		time.Sleep(20 * time.Millisecond)
		r.Notify(context.Background(), Alert{Kind: KindLeaderLost, Key: "late", Severity: Critical})
	}()
	a, ok := r.Wait(KindLeaderLost, 5*time.Second)
	if !ok || a.Key != "late" || a.Severity != Critical {
		t.Fatalf("Wait = %v, %v", a, ok)
	}
	// an alert already there is returned at once, and is not consumed
	if a, ok := r.Wait(KindLeaderLost, time.Millisecond); !ok || a.Key != "late" {
		t.Errorf("a second Wait = %v, %v", a, ok)
	}
	// the control: the other kind, which did arrive, does not answer for this one
	if _, ok := r.Wait(KindDiskNearFull, 20*time.Millisecond); ok {
		t.Error("Wait answered for a kind nobody raised")
	}
}

func TestRecorder_IsSafeForConcurrentUseAndANilOneIsHarmless(t *testing.T) {
	r := NewRecorder()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.Notify(context.Background(), Alert{Kind: KindTest, Key: "k"})
			_ = r.All()
			_ = r.ByKind(KindTest)
		}()
	}
	wg.Wait()
	if r.Len() != 50 {
		t.Errorf("%d alerts recorded, want 50 (no dedupe, no loss)", r.Len())
	}
	var none *Recorder
	none.Notify(context.Background(), Alert{Kind: KindTest}) // must not panic
}
