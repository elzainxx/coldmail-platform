// Package switches is the platform's PANIC SWITCH and the three per-module KILL SWITCHES (Phase 8, chunk B1; Docs/admin-api.md, "Panic switch and kill switches").
//
// FOUR SWITCHES, FOUR ROWS (platform.switches, platform_0025): `panic` halts new work in every module, `kill_m1`, `kill_m2` and `kill_m3` halt one module. A module is HALTED when the panic or its own kill switch
// is engaged. Halting is lossless: nothing is cancelled, nothing is failed, nothing is invented. Three things follow from "halted", and each is in one place:
//
//  1. the PLATFORM stops feeding the module: the job engine submits no further row of a job of that module and starts no confirmed job of it, and the job store refuses a confirm or a resume of one (jobengine,
//     jobs; both ask Store.Halted). What is already in flight is still observed, recorded and settled, and a cancel, a completion and an expiry are never held back.
//  2. the MODULE stops claiming: the reconcile loop (Reconciler, run by the leader) drives each module's own dial to the value that halts new work while accepting what is sent and finishing what is claimed
//     (module 1: frontdoor_mode accept_and_defer; modules 2 and 3: dispatch_mode accept_and_defer), remembers what the dial held before (the switch row's `prior`), reads every push back, repeats until the module
//     says it holds the value, puts the old value back after a release, and tells the owner (alerts.KindSwitchNotConverged) when a module has not converged within the time it is given.
//  3. the USER is told: GET /v1/me carries `halted` and `halted_modules` (internal/api).
//
// WHAT THIS PACKAGE NEVER DOES: write an administrator's engage or release (internal/admin does, in one transaction with its audit row), decide a job's fate, or touch a module while no switch concerns it and the
// platform holds no prior for it. A read error is NEVER "not engaged": the last known state stands, and with none known the answer is "halted" (Store.Halted).
package switches

import (
	"sort"
	"time"
)

// The four switches.
const (
	Panic  = "panic"
	KillM1 = "kill_m1"
	KillM2 = "kill_m2"
	KillM3 = "kill_m3"
)

// The three modules, in the words the platform uses everywhere (jobs.ModuleVerify, ModuleSendManaged, ModuleSendBYO).
const (
	M1 = "m1"
	M2 = "m2"
	M3 = "m3"
)

// Names are the four switches, panic first.
func Names() []string { return []string{Panic, KillM1, KillM2, KillM3} }

// Modules are the three modules, in order.
func Modules() []string { return []string{M1, M2, M3} }

// ValidName reports whether name is one of the four switches.
func ValidName(name string) bool {
	for _, n := range Names() {
		if n == name {
			return true
		}
	}
	return false
}

// KillOf is the kill switch of a module ("m2" -> "kill_m2"); ok is false for a word that is not a module.
func KillOf(module string) (name string, ok bool) {
	switch module {
	case M1:
		return KillM1, true
	case M2:
		return KillM2, true
	case M3:
		return KillM3, true
	}
	return "", false
}

// ModuleOf is the module a kill switch halts ("kill_m2" -> "m2"); ok is false for the panic and for a word that is not a switch.
func ModuleOf(name string) (module string, ok bool) {
	switch name {
	case KillM1:
		return M1, true
	case KillM2:
		return M2, true
	case KillM3:
		return M3, true
	}
	return "", false
}

// Prior is what a module's own dial held before the platform pushed the halt: Value is a word of the module's own vocabulary and Source says where it came from (SourceEnv and SourceOverride are module 1's: an
// override is an operator's live setting, `env` is the process's own configuration, which a release puts back by clearing the override; SourceNone is modules 2 and 3's, whose dial is one stored value).
type Prior struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

// The sources of a Prior.
const (
	SourceEnv      = "env"
	SourceOverride = "override"
	SourceNone     = "none"
)

// Switch is one row of platform.switches as the platform reads it.
type Switch struct {
	Name          string
	Engaged       bool
	Reason        string // the reason of the last change (the engage's while engaged, the release's after)
	ChangedBy     string // the administrator's id; "" for a switch nobody ever touched
	ChangedByName string // their display name; "" when ChangedBy is
	ChangedAt     time.Time
	Prior         *Prior // kill_m* rows only
}

// State is the four switches at one reading.
type State struct {
	Switches []Switch // in the order of Names()
	// Unreadable is true for the state the Store answers when it has never been able to read the table: every module is then HALTED (a switch that cannot be read is not a switch that is off).
	Unreadable bool
}

// Get returns the switch of that name (a zero Switch with just the name when the state holds none).
func (s State) Get(name string) Switch {
	for _, sw := range s.Switches {
		if sw.Name == name {
			return sw
		}
	}
	return Switch{Name: name}
}

// ByUnreadable is the reason Halted gives for the state it answers when it could not read the table.
const ByUnreadable = "unreadable"

// Halted says whether the module is halted and by which switch: the panic when it is engaged, else the module's own kill switch; "" when it is not halted. An unreadable state halts every module.
func (s State) Halted(module string) (halted bool, by string) {
	if s.Unreadable {
		return true, ByUnreadable
	}
	if s.Get(Panic).Engaged {
		return true, Panic
	}
	if kill, ok := KillOf(module); ok && s.Get(kill).Engaged {
		return true, kill
	}
	return false, ""
}

// HaltedModules lists the halted modules in order ("m1", "m2", "m3"): all three when the panic is engaged.
func (s State) HaltedModules() []string {
	var out []string
	for _, m := range Modules() {
		if h, _ := s.Halted(m); h {
			out = append(out, m)
		}
	}
	return out
}

// Prior is the prior the platform holds for a module (nil when it holds none).
func (s State) Prior(module string) *Prior {
	kill, ok := KillOf(module)
	if !ok {
		return nil
	}
	return s.Get(kill).Prior
}

// Since is when the module's present arrangement began: the latest change of the switches that concern it (the panic and its own kill switch), judged by the database's clock. The zero time when neither was
// ever changed.
func (s State) Since(module string) time.Time {
	var at time.Time
	names := []string{Panic}
	if kill, ok := KillOf(module); ok {
		names = append(names, kill)
	}
	for _, n := range names {
		if c := s.Get(n).ChangedAt; c.After(at) {
			at = c
		}
	}
	return at
}

// sortedByName returns the switches in the order of Names().
func sortedByName(in []Switch) []Switch {
	order := map[string]int{}
	for i, n := range Names() {
		order[n] = i
	}
	out := append([]Switch(nil), in...)
	sort.SliceStable(out, func(i, j int) bool { return order[out[i].Name] < order[out[j].Name] })
	return out
}
