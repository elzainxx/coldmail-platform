package jobengine

import (
	"context"
	"testing"
	"time"
)

// Activity is what the admin console's health screen reads of the engine: whether Run is going and when the last pass began. The tests prove each half moves with the engine and only with it.

func TestActivity_BeforeAnyTickNothingRunsAndNoTimeIsClaimed(t *testing.T) {
	r := newRig(t, Config{})
	if a := r.e.Activity(); a.Running || !a.LastTickAt.IsZero() {
		t.Fatalf("a new engine reports %+v, want not running and no tick", a)
	}
}

func TestActivity_TickStampsTheTimeWhetherOrNotItLeads(t *testing.T) {
	r := newRig(t, Config{})
	r.e.Tick(context.Background())
	first := r.e.Activity().LastTickAt
	if !first.Equal(*r.now) {
		t.Fatalf("last tick %v, want the engine's clock %v", first, *r.now)
	}
	if r.e.Activity().Running {
		t.Fatal("a Tick alone is not a running loop: Running is the loop's, not the pass's")
	}
	// the control: a later pass moves the stamp, so the field is not a constant
	*r.now = r.now.Add(90 * time.Second)
	r.e.Tick(context.Background())
	if got := r.e.Activity().LastTickAt; !got.Equal(first.Add(90 * time.Second)) {
		t.Fatalf("after a later pass the stamp is %v, want %v", got, first.Add(90*time.Second))
	}
	// a standby engine (its gate refuses) still ticks: the stamp says the loop is alive, the election says whether it leads
	st := newFstore()
	standby, err := newEngine(st, stubMods{}, gateFn(func() bool { return false }), nil, func() time.Time { return *r.now }, Config{})
	if err != nil {
		t.Fatal(err)
	}
	standby.Tick(context.Background())
	if standby.Activity().LastTickAt.IsZero() || standby.Stats().Standby != 1 || standby.Stats().Ticks != 0 {
		t.Fatalf("a standby engine: activity %+v stats %+v, want a stamped tick that did not lead", standby.Activity(), standby.Stats())
	}
}

func TestActivity_RunningIsTrueExactlyWhileRunGoes(t *testing.T) {
	r := newRig(t, Config{Tick: 5 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = r.e.Run(ctx); close(done) }()
	deadline := time.After(5 * time.Second)
	for !r.e.Activity().Running {
		select {
		case <-deadline:
			t.Fatal("Run never reported Running")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-deadline:
		t.Fatal("Run did not return after its context ended")
	}
	if r.e.Activity().Running {
		t.Fatal("Run returned and Running is still true")
	}
	if r.e.Activity().LastTickAt.IsZero() {
		t.Fatal("Run ticked and the stamp is empty")
	}
}
