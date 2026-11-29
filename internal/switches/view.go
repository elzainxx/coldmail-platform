package switches

import (
	"context"
	"sync"
	"time"
)

// ModuleView is one module as the admin API shows it: whether it is halted, what its dial should hold, what it holds, and whether the two agree. It is built from the state of the switches and, for a module
// something concerns, a LIVE reading of its dial, by any instance (not only the leader), so it is the truth of the moment and not a memory of the loop.
type ModuleView struct {
	Module string
	// Halted: the panic or the module's kill switch is engaged.
	Halted bool
	// Configured: this platform has an address for the module. A module it has none for has nothing to halt and counts as converged.
	Configured bool
	// Desired is the value the module's dial should hold: accept_and_defer while halted, the module's prior while the platform is putting it back, else nil (nothing is asked of it).
	Desired *string
	// Observed is what the dial was read to say just now; nil when it was not read (nothing concerns the module) or could not be.
	Observed *string
	// Converged: the module is as asked. Nothing asked is converged; a module that could not be read, when something is asked, is not.
	Converged bool
	// Since is when the arrangement began (the latest change of the switches that concern the module); nil when nothing is asked.
	Since *time.Time
}

// Concerned says whether anything is asked of the module: a switch concerning it is engaged, or the platform holds a prior it has not yet put back.
func Concerned(st State, module string) bool {
	halted, _ := st.Halted(module)
	return halted || st.Prior(module) != nil
}

// Describe builds a module's view from the state and the reading of its dial (nil when it was not read or could not be).
func Describe(st State, module string, configured bool, obs *Observation) ModuleView {
	halted, _ := st.Halted(module)
	prior := st.Prior(module)
	v := ModuleView{Module: module, Halted: halted, Configured: configured, Converged: true}
	if !halted && prior == nil {
		return v
	}
	since := st.Since(module)
	if !since.IsZero() {
		v.Since = &since
	}
	want := HaltValue
	if !halted {
		want = prior.Value
	}
	v.Desired = &want
	if !configured {
		return v // nothing to halt here
	}
	if obs == nil {
		v.Converged = false
		return v
	}
	seen := obs.Value
	v.Observed = &seen
	if halted {
		v.Converged = Severity(module, obs.Value) >= Severity(module, HaltValue)
	} else {
		v.Converged = obs.Value != HaltValue // the dial no longer says what the platform pushed: restored, or changed by hand (which the platform leaves alone)
	}
	return v
}

// Observer reads the dials of the modules something concerns, for the admin API: the three at once, each within the budget. It never writes.
type Observer struct {
	Dials  Dials
	Budget time.Duration // default 5 seconds
}

// Views describes the three modules from the state, reading live the dials of the modules something concerns (a module nothing concerns is not read: it is converged by definition, and the answer costs no
// call to it).
func (o Observer) Views(ctx context.Context, st State) []ModuleView {
	budget := o.Budget
	if budget <= 0 {
		budget = 5 * time.Second
	}
	mods := Modules()
	out := make([]ModuleView, len(mods))
	var wg sync.WaitGroup
	for i, m := range mods {
		wg.Go(func() {
			dial := o.Dials.For(m)
			var obs *Observation
			if dial != nil && Concerned(st, m) {
				cctx, cancel := context.WithTimeout(ctx, budget)
				defer cancel()
				if got, err := dial.Read(cctx); err == nil {
					obs = &got
				}
			}
			out[i] = Describe(st, m, dial != nil, obs)
		})
	}
	wg.Wait()
	return out
}
