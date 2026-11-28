package adminapi

import (
	"context"
	"regexp"
	"time"

	"github.com/coldmail-platform/platform/internal/entitlements"
	"github.com/coldmail-platform/platform/internal/jobengine"
)

// The platform's OWN loops, as the health screen shows them: who holds the leader lock, whether the job engine is going and when it last looked, and how far the entitlement sync has got. Every
// number here is read from state the loops already keep (entitlements.Service.Health, jobengine.Engine.Stats and Activity): reading it asks the database and the modules nothing.

// Loops is the snapshot the health route answers beside the modules.
type Loops struct {
	Leader          LeaderState `json:"leader"`
	Engine          EngineState `json:"engine"`
	EntitlementSync SyncState   `json:"entitlement_sync"`
}

// LeaderState is this instance's part in the election of the leader-only loops.
type LeaderState struct {
	// Held is true while this instance holds the leader lock and so runs the loops.
	Held bool `json:"held"`
	// Since is when it took the lock; absent while it does not hold it.
	Since *time.Time `json:"since,omitempty"`
	// Decided is false before the first election answer: nothing is known about the role yet.
	Decided bool `json:"decided"`
}

// EngineState is the job engine of this instance.
type EngineState struct {
	// Enabled is false when this instance was configured not to run the engine (PLATFORM_JOB_ENGINE_ENABLED=false).
	Enabled bool `json:"enabled"`
	// Running is true while the engine's loop goes (a standby instance's loop runs and its passes do nothing).
	Running bool `json:"running"`
	// LastTickAt is when the last pass began, by this instance's clock; absent before the first.
	LastTickAt *time.Time `json:"last_tick_at,omitempty"`
	// The counters since this process started (jobengine.Stats).
	Ticks        int64 `json:"ticks"`
	StandbyTicks int64 `json:"standby_ticks"`
	Steps        int64 `json:"steps"`
	Waits        int64 `json:"waits"`
	Conflicts    int64 `json:"conflicts"`
	Unexpected   int64 `json:"unexpected"`
	Panics       int64 `json:"panics"`
	Refused      int64 `json:"refused"`
}

// SyncState is the entitlement loops (the expiry and the reconcile of module 3's suspensions).
type SyncState struct {
	// Unconverged is how many users module 3 has not been seen in the wanted state for, as of the last reconcile pass; null before the first pass or when it could not be read.
	Unconverged *int `json:"unconverged"`
	// LastRunAt is the later of the last expiry pass and the last reconcile pass; absent before the first (a standby instance runs none).
	LastRunAt       *time.Time `json:"last_run_at,omitempty"`
	LastExpiryAt    *time.Time `json:"last_expiry_at,omitempty"`
	LastReconcileAt *time.Time `json:"last_reconcile_at,omitempty"`
	// LastError is the failure class of the last pass that failed to complete ("" when the last pass of each loop succeeded): a fixed word, never a driver's text.
	LastError string `json:"last_error,omitempty"`
	// ConfigFault is true while module 3 refuses the platform's operator key.
	ConfigFault bool `json:"config_fault"`
}

// LoopStatus is what the health route asks for the platform's own loops. NewLoopStatus builds the production one; a test gives a fake.
type LoopStatus interface {
	Loops(ctx context.Context) Loops
}

// EntitlementHealth is the part of *entitlements.Service the snapshot reads.
type EntitlementHealth interface {
	Health() entitlements.Health
}

// EngineProbe is the part of *jobengine.Engine the snapshot reads.
type EngineProbe interface {
	Stats() jobengine.Stats
	Activity() jobengine.Activity
}

var (
	_ EntitlementHealth = (*entitlements.Service)(nil)
	_ EngineProbe       = (*jobengine.Engine)(nil)
)

// LoopSources are what NewLoopStatus reads. Engine is nil when this instance does not run the engine (PLATFORM_JOB_ENGINE_ENABLED=false): pass a nil interface, not a nil *jobengine.Engine
// inside one (NewLoopStatus catches that too).
type LoopSources struct {
	Entitlements EntitlementHealth
	Engine       EngineProbe
}

type loopStatus struct{ src LoopSources }

// NewLoopStatus builds the LoopStatus over the running loops.
func NewLoopStatus(src LoopSources) LoopStatus {
	if e, ok := src.Engine.(*jobengine.Engine); ok && e == nil {
		src.Engine = nil
	}
	if e, ok := src.Entitlements.(*entitlements.Service); ok && e == nil {
		src.Entitlements = nil
	}
	return loopStatus{src}
}

// loopFailClass is what a failure class must look like to be shown: a short lower-case word, as internal/entitlements writes them.
var loopFailClass = regexp.MustCompile(`^[a-z][a-z0-9_ -]{0,39}$`)

func (l loopStatus) Loops(context.Context) Loops {
	var out Loops
	if l.src.Entitlements != nil {
		h := l.src.Entitlements.Health()
		out.Leader = LeaderState{Held: h.Leader, Decided: h.Leader || h.Standby}
		out.Leader.Since = modTimePtr(h.LeaderSince)
		out.EntitlementSync.ConfigFault = h.ConfigFault
		if h.Unconverged >= 0 {
			n := h.Unconverged
			out.EntitlementSync.Unconverged = &n
		}
		out.EntitlementSync.LastExpiryAt = modTimePtr(h.LastExpiry)
		out.EntitlementSync.LastReconcileAt = modTimePtr(h.LastReconcile)
		out.EntitlementSync.LastRunAt = modTimePtr(modLater(h.LastExpiry, h.LastReconcile))
		for _, c := range []string{h.LastExpiryError, h.LastReconcileError} {
			if c != "" {
				if loopFailClass.MatchString(c) {
					out.EntitlementSync.LastError = c
				} else {
					out.EntitlementSync.LastError = "failed"
				}
				break
			}
		}
	}
	if l.src.Engine != nil {
		st, act := l.src.Engine.Stats(), l.src.Engine.Activity()
		out.Engine = EngineState{
			Enabled: true, Running: act.Running, LastTickAt: modTimePtr(act.LastTickAt),
			Ticks: st.Ticks, StandbyTicks: st.Standby, Steps: st.Steps, Waits: st.Waits, Conflicts: st.Conflicts, Unexpected: st.Unexpected, Panics: st.Panics, Refused: st.Refused,
		}
	}
	return out
}

func modTimePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func modLater(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
