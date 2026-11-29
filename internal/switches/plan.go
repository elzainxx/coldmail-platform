package switches

// THE PLAN: what the platform asks of a module's own dial, as pure functions (no clock, no network, no database), so that the reconcile loop, the admin API's live view and the tests all judge a module the same way.
//
// THE VALUES. Every module has one dial that halts NEW work and nothing else: module 1's `frontdoor_mode` (serving, accept_and_defer, reject) and modules 2 and 3's `dispatch_mode` (serving, accept_and_defer,
// refuse_new, stopped). The platform pushes `accept_and_defer` and nothing stricter: the module still accepts what is sent to it (so nothing the platform or a user already handed over is refused or lost), claims
// nothing new, and finishes and reports what it has claimed. A stricter rung (module 1's reject, modules 2 and 3's refuse_new and stopped) is the operator's own choice and the platform never loosens it: a module that
// already holds one counts as halted, nothing is pushed, nothing is remembered, and a release leaves it alone. Where each is documented: module 1's Docs/operator-api.md (section 6.1) and operator-runbook.md (10.3),
// modules 2 and 3's Docs/config-reference.md (`dispatch_mode`, ADR-0013 and ADR-0017 of each module).
//
// THE PRIOR. Before the platform pushes the halt it records what the dial held (Prior), so that a release puts the same thing back: module 1's dial may be an override (put back as one) or the process's own
// environment value (put back by clearing the override). The prior is the MODULE's, not the switch's: it stays while any switch concerning the module is engaged and is forgotten once the module is restored (or was
// changed by hand, which the platform then leaves alone).

// HaltValue is what the platform pushes to halt a module's new work; ServingValue is the value of a module that runs normally, and what a release restores when the platform holds no better.
const (
	HaltValue    = "accept_and_defer"
	ServingValue = "serving"
)

// DialKey is the name of the module's own dial the switches drive.
func DialKey(module string) string {
	if module == M1 {
		return "frontdoor_mode"
	}
	return "dispatch_mode"
}

// severities are the rungs of each module's dial, least severe first. A value that is not in the list is unknown (severity -1): the platform does not trust it to halt anything.
func severities(module string) []string {
	if module == M1 {
		return []string{ServingValue, HaltValue, "reject"}
	}
	return []string{ServingValue, HaltValue, "refuse_new", "stopped"}
}

// Severity is the rung of a value on the module's dial: 0 for serving, 1 for accept_and_defer and up; -1 for a word the dial does not have.
func Severity(module, value string) int {
	for i, v := range severities(module) {
		if v == value {
			return i
		}
	}
	return -1
}

// Observation is what a module's dial says now: its value and where it comes from (SourceEnv, SourceOverride, or SourceNone for the dials that have only one stored value).
type Observation struct {
	Value  string
	Source string
}

// Decision is what to do about one module, from the switches' state and what its dial says.
type Decision struct {
	// Desired is the value the module's dial should hold; "" when nothing is asked of it (no switch concerns it and the platform holds no prior).
	Desired string
	// Converged says the module already is as asked, before anything is done.
	Converged bool
	// RecordPrior is the prior to write before the push (non-nil only on the first push of an engagement).
	RecordPrior *Prior
	// Push is the value to set; Clear says to remove module 1's override instead (the dial's own environment value is back).
	Push  string
	Clear bool
	// ForgetPrior says the platform holds a prior it has no more use for: the module was changed by hand, so there is nothing of the platform's to put back.
	ForgetPrior bool
	// ForgetAfter says the prior is forgotten once the restoring push is verified.
	ForgetAfter bool
}

// Decide is the whole policy. engaged says a switch concerning the module (the panic or its own kill switch) is engaged; prior is the prior the platform holds for it; obs is what the dial says now.
//
//   - engaged: a dial already at or above accept_and_defer is converged and untouched (the operator's stricter rung stays). Otherwise the prior is recorded first (unless one is held already), then
//     accept_and_defer is pushed.
//   - not engaged and no prior: nothing is asked and nothing is touched.
//   - not engaged with a prior: if the dial still says accept_and_defer, it is the platform's halt and it is put back (module 1 whose prior was its environment value: the override is cleared); the prior is forgotten
//     once that is verified. If the dial says anything else, somebody has changed it since (by hand), the platform leaves it as it is and forgets the prior.
func Decide(module string, engaged bool, prior *Prior, obs Observation) Decision {
	if engaged {
		d := Decision{Desired: HaltValue}
		if Severity(module, obs.Value) >= Severity(module, HaltValue) {
			d.Converged = true
			return d
		}
		d.Push = HaltValue
		if prior == nil {
			value, source := obs.Value, obs.Source
			if Severity(module, value) < 0 {
				value = ServingValue // a word the dial does not have cannot be recorded (the table refuses it) and cannot be put back; the module's normal value is the best the platform can say
			}
			if source != SourceEnv && source != SourceOverride {
				source = SourceNone
			}
			d.RecordPrior = &Prior{Value: value, Source: source}
		}
		return d
	}
	if prior == nil {
		return Decision{Converged: true}
	}
	if obs.Value != HaltValue {
		return Decision{Converged: true, ForgetPrior: true}
	}
	d := Decision{Desired: prior.Value, ForgetAfter: true}
	if prior.Source == SourceEnv {
		d.Clear = true
	} else {
		d.Push = prior.Value
	}
	return d
}

// Restored says whether a dial read after a restoring push shows what the prior asked for: module 1's environment value is back (no override) when the prior was one, else the dial holds the prior's value.
func Restored(prior Prior, obs Observation) bool {
	if prior.Source == SourceEnv {
		return obs.Source == SourceEnv
	}
	return obs.Value == prior.Value
}
