package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/switches"
)

// THE SWITCHES IN THE SERVICE (switches.go): what is wired, and that the reconcile loop stops WITH the job engine, before the entitlement loops give the leader lock back (it asks the same lock). The loop itself, the
// store and the routes have their own tests (internal/switches, internal/adminapi); the database half is the harness's.

func TestSwitchDials_OnlyAModuleWithAnAddressHasADial(t *testing.T) {
	d := switchDials(config.Config{M1URL: "http://m1.invalid:8080", M3URL: "http://m3.invalid:8080"}, nil)
	if d.M1 == nil || d.M2 != nil || d.M3 == nil {
		t.Errorf("dials for modules 1 and 3 only: %v %v %v", d.M1, d.M2, d.M3)
	}
	if all := switchDials(config.Config{M1URL: "http://a.invalid", M2URL: "http://b.invalid", M3URL: "http://c.invalid"}, nil); all.M1 == nil || all.M2 == nil || all.M3 == nil {
		t.Errorf("every module with an address has a dial: %+v", all)
	}
	if none := switchDials(config.Config{}, nil); none.M1 != nil || none.M2 != nil || none.M3 != nil {
		t.Errorf("a platform with no module has no dial: %+v", none)
	}
}

// A NIL *switches.Store must never become a non-nil interface in the engine's, the job store's or the admin API's hands: its first question would be a nil dereference.
func TestApiDeps_HalterAndSwitchCacheAreNilInterfacesWhenThereIsNoStore(t *testing.T) {
	var none apiDeps
	if none.halter() != nil || none.switchCache() != nil {
		t.Error("a service built with no switch store handed out a non-nil interface")
	}
	with := apiDeps{Switches: switches.NewStoreFunc(func(context.Context) (switches.State, error) { return switches.State{}, errors.New("x") }, nil)}
	if with.halter() == nil || with.switchCache() == nil {
		t.Error("a service built with a switch store handed out nil")
	}
	if h, by := with.halter().Halted("m1"); !h || by != switches.ByUnreadable {
		t.Errorf("a store that cannot read the table is halted as unreadable, got (%v, %q)", h, by)
	}
}

func TestNewSwitchReconciler_IsNilWithNoElectionOrNoStoreAndBuiltOtherwise(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{SwitchReconcile: time.Second, SwitchConvergeAlert: time.Minute}
	if rec, closeMods, err := newSwitchReconciler(cfg, apiDeps{}, nil, nil, log); rec != nil || err != nil || closeMods == nil {
		t.Errorf("no election, no store: %v %v", rec, err)
	}
	deps := apiDeps{Switches: switches.NewStoreFunc(func(context.Context) (switches.State, error) { return switches.State{}, nil }, nil)}
	if rec, _, err := newSwitchReconciler(cfg, deps, nil, nil, log); rec != nil || err != nil {
		t.Errorf("a store but no election (an engine with no gate would run in every instance): %v %v", rec, err)
	}
}

type orderRunner struct {
	name string
	j    *journal
	wind time.Duration
	err  error
	run  chan struct{}
}

func (o *orderRunner) Run(ctx context.Context) error {
	close(o.run)
	<-ctx.Done()
	time.Sleep(o.wind)
	o.j.add(o.name + " stopped")
	return o.err
}

func TestCombineLoops_NilOneAndTwoAndAnErrorOfOneIsNotLost(t *testing.T) {
	if combineLoops() != nil || combineLoops(nil, nil) != nil {
		t.Error("no loop must be a nil interface (runLoops starts nothing for it)")
	}
	j := &journal{}
	a := &orderRunner{name: "a", j: j, run: make(chan struct{})}
	if got := combineLoops(nil, a, nil); got != loopRunner(a) {
		t.Errorf("one loop must be that loop, got %T", got)
	}
	b := &orderRunner{name: "b", j: j, wind: 30 * time.Millisecond, err: errors.New("b failed"), run: make(chan struct{})}
	a2 := &orderRunner{name: "a", j: j, run: make(chan struct{})}
	both := combineLoops(a2, b)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- both.Run(ctx) }()
	<-a2.run
	<-b.run
	cancel()
	select {
	case err := <-done:
		if err == nil || err.Error() != "b failed" {
			t.Errorf("Run = %v, want the error of the loop that failed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the combined runner did not return")
	}
	if j.index("a stopped") < 0 || j.index("b stopped") < 0 {
		t.Errorf("both must have stopped before Run returned: %v", j.list())
	}
}

// The reconcile loop is one of the loops that stop FIRST: runLoops waits for it before it stops the entitlement loops, so a pass is never asking a leader lock that has been given back.
func TestRunLoops_TheSwitchLoopStopsWithTheEngineAndBeforeTheLeaderLockIsGivenBack(t *testing.T) {
	j := &journal{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ready := make(chan net.Addr, 1)
	loops := newFakeRunner("loops", j, 10*time.Millisecond, true)
	eng := newFakeRunner("engine", j, 20*time.Millisecond, false)
	sw := newFakeRunner("switches", j, 70*time.Millisecond, false) // a pass in flight takes the longest to end
	stop := runLoops(ctx, loops, combineLoops(eng, sw), ready)
	ready <- &net.TCPAddr{}
	<-eng.started
	<-sw.started
	<-loops.started
	stop()
	if j.index("switches stopped") < 0 || j.index("engine stopped") < 0 || j.index("loops stopped") < 0 || j.index("leader released") < 0 {
		t.Fatalf("something never stopped: %v", j.list())
	}
	if j.index("loops stopped") < j.index("switches stopped") || j.index("leader released") < j.index("switches stopped") {
		t.Errorf("the entitlement loops stopped, or the lock was given back, before the switch loop had ended: %v", j.list())
	}
}
