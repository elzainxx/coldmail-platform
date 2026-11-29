// Package alerts is how the platform tells the owner that something needs a human: ONE shape of alert, ONE closed list of kinds, and a Notifier every part of the platform is handed.
//
// A Notifier never blocks the caller and never fails it: an alert is a report, not a step (a loop that cannot reach the webhook still runs; the failure is logged). Alerts carry no secret, no
// address and no content of a user: a key, a kind, one line of prose and a small detail map of counts and ids.
package alerts

import "context"

// Severity of an alert.
type Severity string

const (
	Warning  Severity = "warning"
	Critical Severity = "critical"
)

// The closed list of alert kinds (Phase 8, B2 and the chunks before it). A kind is added here first; the webhook payload carries it as `kind`.
const (
	KindJobCancelSlow      = "job_cancel_slow"      // a job has been cancelling longer than PLATFORM_CANCEL_TARGET_SECONDS
	KindJobStale           = "job_stale"            // a running job made no progress for longer than its module's staleness limit
	KindModuleDown         = "module_down"          // a module did not answer its health route for the dial's number of probes
	KindBalanceDrift       = "balance_drift"        // the scheduled drift check found a row
	KindM3SyncStuck        = "m3_sync_stuck"        // an entitlement's wanted state has not converged within the dial
	KindLeaderLost         = "leader_lost"          // this instance lost the leader lock, or no instance has led for the dial
	KindBreakGlassOn       = "break_glass_on"       // the module-3 credential reveal route has been enabled longer than the dial
	KindDiskNearFull       = "disk_near_full"       // the data disk of the host is past the dial
	KindDBConnectionsNear  = "db_connections_near"  // the database connections in use are past the dial's share of the limit
	KindPanicSwitch        = "panic_switch"         // the panic switch (or a module kill switch) was thrown: the owner is told at once
	KindSwitchNotConverged = "switch_not_converged" // a module has not taken the halt (or its restore) a switch asked for within PLATFORM_SWITCH_CONVERGE_ALERT_SECONDS
	KindTest               = "test"                 // the alert an administrator sends to prove the webhook works
)

// Alert is one thing that needs a human.
type Alert struct {
	Key      string // what makes two alerts the same alert (deduplicated within the dedupe window): kind plus the subject, e.g. "job_cancel_slow:<job id>"
	Kind     string // one of the Kind constants
	Severity Severity
	Summary  string         // one line of prose, no secret
	Detail   map[string]any // small: counts, ids, durations; no secret, no address, no content
}

// Notifier delivers an alert. It never blocks the caller, never returns an error and is safe for concurrent use; a nil Notifier is not valid: use Nop.
type Notifier interface {
	Notify(ctx context.Context, a Alert)
}

// Nop is the Notifier that does nothing (a deployment with no webhook still logs through the sender that wraps it; tests that do not look at alerts pass Nop).
var Nop Notifier = nopNotifier{}

type nopNotifier struct{}

func (nopNotifier) Notify(context.Context, Alert) {}

// Kinds is the closed list of alert kinds, in the order of the constants above. A test holds it to the constants (a kind added above and not here is red) and to Docs/alerts.md (a kind with no entry for what raises it
// and what to do is red).
func Kinds() []string {
	return []string{
		KindJobCancelSlow, KindJobStale, KindModuleDown, KindBalanceDrift, KindM3SyncStuck, KindLeaderLost,
		KindBreakGlassOn, KindDiskNearFull, KindDBConnectionsNear, KindPanicSwitch, KindSwitchNotConverged, KindTest,
	}
}

// How a Notifier delivers (Delivery): to a webhook, or only to the log when no webhook address is configured.
const (
	DeliveryWebhook = "webhook"
	DeliveryLogOnly = "log_only"
)

// Outcome says what became of one alert handed to Submit.
type Outcome string

const (
	OutcomeQueued    Outcome = "queued"     // accepted for delivery to the webhook (delivery is asynchronous)
	OutcomeLogged    Outcome = "logged"     // no webhook is configured: the alert was written to the log
	OutcomeDeduped   Outcome = "deduped"    // the same key was accepted within the dedupe window: nothing more is done
	OutcomeQueueFull Outcome = "queue_full" // the delivery queue is full: this alert was dropped (and counted)
	OutcomeClosed    Outcome = "closed"     // the notifier has been closed: this alert was dropped (and counted)
)

// Submitter is a Notifier that can also say what became of an alert and how it delivers. The webhook implements it; the admin API's "send a test alert" route needs the answer, every other caller needs only
// Notify.
type Submitter interface {
	Notifier
	Submit(ctx context.Context, a Alert) Outcome
	// Delivery is DeliveryWebhook or DeliveryLogOnly.
	Delivery() string
}
