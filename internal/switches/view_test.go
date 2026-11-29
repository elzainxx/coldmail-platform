package switches

import (
	"context"
	"testing"
	"time"
)

// THE VIEW (view.go): what the admin API says of each module, from the state and a live reading of the dial.

func viewState(t *testing.T, engaged ...string) State {
	t.Helper()
	m := newMemState()
	for i, n := range engaged {
		m.engage(n, "a", "Ada", "because of a test", time.Date(2026, 12, 1, 10, i, 0, 0, time.UTC))
	}
	st, _ := m.load(context.Background())
	return st
}

func withPrior(st State, module string, p Prior) State {
	k, _ := KillOf(module)
	for i := range st.Switches {
		if st.Switches[i].Name == k {
			st.Switches[i].Prior = &p
		}
	}
	return st
}

func obsOf(v string) *Observation { return &Observation{Value: v, Source: SourceNone} }

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func TestDescribe_WhatTheConsoleIsToldOfAModule(t *testing.T) {
	for _, c := range []struct {
		name              string
		st                State
		module            string
		configured        bool
		obs               *Observation
		halted, converged bool
		desired, observed string // "<nil>" for null
		hasSince          bool
	}{
		{"nothing engaged: nothing asked, converged, not read", viewState(t), M2, true, nil, false, true, "<nil>", "<nil>", false},
		{"the panic, the module took it", viewState(t, Panic), M2, true, obsOf("accept_and_defer"), true, true, HaltValue, "accept_and_defer", true},
		{"the panic, the module has not taken it", viewState(t, Panic), M2, true, obsOf("serving"), true, false, HaltValue, "serving", true},
		{"the panic, the module could not be read: not converged, observed null", viewState(t, Panic), M2, true, nil, true, false, HaltValue, "<nil>", true},
		{"the panic, the module is at the operator's stricter rung: halted enough", viewState(t, Panic), M3, true, obsOf("stopped"), true, true, HaltValue, "stopped", true},
		{"another module's kill switch asks nothing of this one", viewState(t, KillM1), M2, true, nil, false, true, "<nil>", "<nil>", false},
		{"its own kill switch", viewState(t, KillM2), M2, true, obsOf("serving"), true, false, HaltValue, "serving", true},
		{"a module with no address here has nothing to halt: converged", viewState(t, Panic), M3, false, nil, true, true, HaltValue, "<nil>", true},
		{"released, the prior is being put back: the dial still says the halt", withPrior(viewState(t), M2, Prior{"serving", SourceNone}), M2, true, obsOf("accept_and_defer"), false, false, "serving", "accept_and_defer", true},
		{"released, the prior is back", withPrior(viewState(t), M2, Prior{"serving", SourceNone}), M2, true, obsOf("serving"), false, true, "serving", "serving", true},
		{"released, the dial was changed by hand since: the platform leaves it", withPrior(viewState(t), M2, Prior{"serving", SourceNone}), M2, true, obsOf("refuse_new"), false, true, "serving", "refuse_new", true},
		{"released, the module cannot be read while it is being restored", withPrior(viewState(t), M2, Prior{"serving", SourceNone}), M2, true, nil, false, false, "serving", "<nil>", true},
	} {
		v := Describe(c.st, c.module, c.configured, c.obs)
		if v.Halted != c.halted || v.Converged != c.converged || str(v.Desired) != c.desired || str(v.Observed) != c.observed || (v.Since != nil) != c.hasSince || v.Configured != c.configured || v.Module != c.module {
			t.Errorf("%s: %+v (desired %s, observed %s), want halted %v converged %v desired %s observed %s since %v", c.name, v, str(v.Desired), str(v.Observed), c.halted, c.converged, c.desired, c.observed, c.hasSince)
		}
	}
}

func TestDescribe_SinceIsTheLatestChangeOfTheSwitchesThatConcernTheModule(t *testing.T) {
	st := viewState(t, KillM2, Panic) // the panic was engaged a minute after the kill switch
	v := Describe(st, M2, true, obsOf("accept_and_defer"))
	if v.Since == nil || !v.Since.Equal(time.Date(2026, 12, 1, 10, 1, 0, 0, time.UTC)) {
		t.Errorf("since = %v", v.Since)
	}
}

func TestObserver_ReadsOnlyTheModulesSomethingConcernsAndCostsNothingWhenNothingIs(t *testing.T) {
	jr := &journal{}
	dials := [3]*fakeDial{newDial(M1, jr), newDial(M2, jr), newDial(M3, jr)}
	o := Observer{Dials: Dials{M1: dials[0], M2: dials[1], M3: dials[2]}}
	views := o.Views(context.Background(), viewState(t))
	for i, d := range dials {
		if reads, _, _ := d.counts(); reads != 0 || !views[i].Converged || views[i].Halted {
			t.Errorf("%s: read %d times with nothing engaged: %+v", Modules()[i], reads, views[i])
		}
	}
	views = o.Views(context.Background(), viewState(t, KillM2))
	if reads, _, _ := dials[1].counts(); reads != 1 || views[1].Converged || str(views[1].Observed) != "serving" {
		t.Errorf("module 2 with its kill switch engaged: %d reads, %+v", reads, views[1])
	}
	for _, i := range []int{0, 2} {
		if reads, _, _ := dials[i].counts(); reads != 0 {
			t.Errorf("%s was read for a switch that is not its own", Modules()[i])
		}
	}
	// a dial that cannot be read leaves the module not converged and the others as they are
	dials[2].readErr = closedErr("unavailable")
	views = o.Views(context.Background(), viewState(t, Panic))
	if views[2].Converged || views[2].Observed != nil || !views[2].Halted {
		t.Errorf("a module that cannot be read: %+v", views[2])
	}
	// a module with no dial
	none := Observer{Dials: Dials{M1: dials[0]}}.Views(context.Background(), viewState(t, Panic))
	if none[1].Configured || !none[1].Converged || !none[1].Halted {
		t.Errorf("a module with no address: %+v", none[1])
	}
}
