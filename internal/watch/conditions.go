package watch

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/coldmail-platform/platform/internal/alerts"
)

// THE CONDITIONS (Phase 8, chunk B2; Docs/alerts.md says for each what raises it and what to do). Every condition here is a small PURE function from what was observed to the alerts it raises: nothing in this
// file reads a clock, a database or a disk, so each is proved by a table (it fires AT its threshold and not below; its key does not change from one pass to the next; its detail holds a count, a module id or a
// percentage and never a user, an address or an amount). The loop (watch.go) is what observes and what hands the result to the alerts.Notifier, which keeps one alert per key per window.
//
// A KEY IS STABLE: it is the kind and, where a condition has several subjects, the closed word of the subject (a module id, `server` or `pool`), never a number that changes between passes (a count, a percentage, a
// time): the notifier's dedupe works on the key, and an alert whose key changed every pass would never be deduplicated.

// Keys of the alerts of this package, as functions of their closed subject.
func keyModuleDown(module string) string { return alerts.KindModuleDown + ":" + module }
func keyDrift(check, module string) string {
	return alerts.KindBalanceDrift + ":" + check + ":" + module
}
func keyStale(eventID int64) string {
	return alerts.KindJobStale + ":" + strconv.FormatInt(eventID, 10)
}

const (
	keyM3Stuck    = alerts.KindM3SyncStuck
	keyDisk       = alerts.KindDiskNearFull
	keyNoLeader   = alerts.KindLeaderLost + ":none"
	keyDBServer   = alerts.KindDBConnectionsNear + ":server"
	keyDBPool     = alerts.KindDBConnectionsNear + ":pool"
	keyLeaderLost = alerts.KindLeaderLost // + ":" + the instance
)

// A module id is the word the platform gives a module (m1, m2, m3); a value from the database is held to that shape before it goes into a key or a detail.
var moduleIDRE = regexp.MustCompile(`^m[0-9]{1,2}$`)

func closedModule(s string) string {
	if moduleIDRE.MatchString(s) {
		return s
	}
	return "unknown"
}

// ---- a module's health -----------------------------------------------------------------------------------------------------------------------------------------------------------------

// ModuleResult is one probe of one module's health.
type ModuleResult struct {
	Module     string // m1, m2 or m3
	Configured bool   // the platform has an address for it; a module that is not configured is never probed, never down
	Up         bool   // its liveness AND readiness answered healthy
}

// moduleCounter counts the probes of each module that failed in a row.
type moduleCounter map[string]int

// observe records one round of probes and returns, in module order, the modules whose count of failures in a row has reached the threshold. A module that answered resets its count; one that is not configured has
// none; one that is not in the round keeps what it had (a probe that did not happen is not an answer).
func (c moduleCounter) observe(results []ModuleResult, threshold int) []moduleFailure {
	var down []moduleFailure
	for _, r := range results {
		m := closedModule(r.Module)
		switch {
		case !r.Configured || r.Up:
			delete(c, m)
		default:
			c[m]++
			if c[m] >= threshold {
				down = append(down, moduleFailure{Module: m, Probes: c[m]})
			}
		}
	}
	return down
}

type moduleFailure struct {
	Module string
	Probes int
}

// moduleDownAlert is the critical alert of a module whose health failed for the threshold's number of probes in a row. Key `module_down:<module>`.
func moduleDownAlert(f moduleFailure, threshold int) alerts.Alert {
	return alerts.Alert{
		Key:      keyModuleDown(f.Module),
		Kind:     alerts.KindModuleDown,
		Severity: alerts.Critical,
		Summary:  fmt.Sprintf("module %s has not answered its health route for %d probes in a row", f.Module, f.Probes),
		Detail:   map[string]any{"module": f.Module, "failed_probes": f.Probes, "threshold": threshold},
	}
}

// ---- stale jobs ------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// StaleEvent is one `stale` job event the engine wrote (platform.job_events): the job it names, the module and status the engine saw it in and the limit it was judged by.
type StaleEvent struct {
	ID                int64
	JobID             string
	Module            string
	Status            string
	StaleAfterSeconds int64
}

var (
	uuidRE   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	statusRE = regexp.MustCompile(`^[a-z_]{1,24}$`)
)

// staleAlert is the warning for ONE stale event: the same condition the engine already wrote into the job's history, sent once, with the event's id in the key (a job that goes stale again after its limit is a new
// event and a new alert). The job id is the platform's own, as the cancel-slow alert carries it; a module or a status that is not one of the closed words is `unknown`.
func staleAlert(e StaleEvent) alerts.Alert {
	job := ""
	if uuidRE.MatchString(e.JobID) {
		job = e.JobID
	}
	status := e.Status
	if !statusRE.MatchString(status) {
		status = "unknown"
	}
	module := closedModule(e.Module)
	return alerts.Alert{
		Key:      keyStale(e.ID),
		Kind:     alerts.KindJobStale,
		Severity: alerts.Warning,
		Summary:  fmt.Sprintf("a %s job made no progress for longer than its limit of %d minutes", module, e.StaleAfterSeconds/60),
		Detail:   map[string]any{"job": job, "module": module, "status": status, "stale_after_seconds": e.StaleAfterSeconds, "event": e.ID},
	}
}

// ---- the books -------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// The two checks of the live balance check, as the alert names them: the recompute of every balance (`platform.balance_drift`) and of every reserve (`platform.reserve_overdrawn`).
const (
	CheckBalanceDrift    = "balance_drift"
	CheckReserveOverdraw = "reserve_overdrawn"
)

// DriftCount is how many rows one check found for one module.
type DriftCount struct {
	Check  string
	Module string
	Rows   int64
}

// driftAlerts is the critical alert of every (check, module) that has a row: ANY row is an alert, with the count and the module and nothing of the rows (never a user, never an amount). Key
// `balance_drift:<check>:<module>`. A count of zero or less raises nothing.
func driftAlerts(rows []DriftCount) []alerts.Alert {
	var out []alerts.Alert
	for _, r := range rows {
		if r.Rows <= 0 {
			continue
		}
		check := CheckBalanceDrift
		if r.Check == CheckReserveOverdraw {
			check = CheckReserveOverdraw
		}
		module := closedModule(r.Module)
		out = append(out, alerts.Alert{
			Key:      keyDrift(check, module),
			Kind:     alerts.KindBalanceDrift,
			Severity: alerts.Critical,
			Summary:  fmt.Sprintf("the live check %s found %d row(s) for module %s: the books do not add up", check, r.Rows, module),
			Detail:   map[string]any{"check": check, "module": module, "rows": r.Rows},
		})
	}
	return out
}

// ---- module 3's wanted state -----------------------------------------------------------------------------------------------------------------------------------------------------------

// M3Stuck is what the database says about the wanted module 3 states that did not converge: how many users, and for how many minutes the oldest has been waiting (counted from the change of the entitlement).
type M3Stuck struct {
	Users         int64
	OldestMinutes int64
}

// m3StuckAlert is the warning for module 3 states that have been unconverged for at least afterMinutes. Key `m3_sync_stuck` (one alert whatever the number of users: the console lists them).
func m3StuckAlert(s M3Stuck, afterMinutes int) *alerts.Alert {
	if s.Users <= 0 {
		return nil
	}
	return &alerts.Alert{
		Key:      keyM3Stuck,
		Kind:     alerts.KindM3SyncStuck,
		Severity: alerts.Warning,
		Summary:  fmt.Sprintf("module 3 has not been seen in the wanted state for %d user(s), the oldest for %d minutes", s.Users, s.OldestMinutes),
		Detail:   map[string]any{"users": s.Users, "oldest_minutes": s.OldestMinutes, "after_minutes": afterMinutes},
	}
}

// ---- the leader ------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// leaderLostAlert is the warning an instance raises when it LOST the leader lock it held (not by shutting down). Key `leader_lost:<instance>`.
func leaderLostAlert(instance string, losses uint64, leadingNow bool) alerts.Alert {
	return alerts.Alert{
		Key:      keyLeaderLost + ":" + instance,
		Kind:     alerts.KindLeaderLost,
		Severity: alerts.Warning,
		Summary:  "this instance lost the leader lock it held; its loops idled until the lock was taken again",
		Detail:   map[string]any{"instance": instance, "losses": int64(losses), "leading_now": leadingNow},
	}
}

// noLeaderAlert is the critical alert of a platform in which no instance has been seen leading for the dial's time. Key `leader_lost:none`.
func noLeaderAlert(seconds, afterSeconds int64, databaseAnswered bool) alerts.Alert {
	return alerts.Alert{
		Key:      keyNoLeader,
		Kind:     alerts.KindLeaderLost,
		Severity: alerts.Critical,
		Summary:  fmt.Sprintf("no platform instance has been seen holding the leader lock for %d seconds", seconds),
		Detail:   map[string]any{"seconds": seconds, "after_seconds": afterSeconds, "database_answered": databaseAnswered},
	}
}

// ---- the disk --------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// diskAlert is the warning for a filesystem that is used at percent or more. It compares integers (used*100 >= percent*(used+available)), so a filesystem exactly at the threshold fires and one byte under does not.
// Key `disk_near_full`.
func diskAlert(d DiskStat, percent int) *alerts.Alert {
	used, avail := d.used(), d.avail()
	if used+avail == 0 || used*100 < uint64(percent)*(used+avail) {
		return nil
	}
	return &alerts.Alert{
		Key:      keyDisk,
		Kind:     alerts.KindDiskNearFull,
		Severity: alerts.Warning,
		Summary:  fmt.Sprintf("the data disk is %.0f%% full (the threshold is %d%%)", d.UsedPercent(), percent),
		Detail:   map[string]any{"used_percent": roundPercent(d.UsedPercent()), "threshold_percent": percent},
	}
}

// ---- the database connections ----------------------------------------------------------------------------------------------------------------------------------------------------------

// DBConns is the database's own account of its connections: those in use by every database of the server, and the limit.
type DBConns struct {
	Used int64
	Max  int64
}

// PoolStat is this instance's own pool: connections in use and the most it may open.
type PoolStat struct {
	InUse int64
	Max   int64
}

// dbConnAlerts is the warnings for the connections at percent or more of their limit: of the server's (key `db_connections_near:server`) and of this instance's pool (key `db_connections_near:pool`). A limit that
// is not known (zero or less) judges nothing.
func dbConnAlerts(c DBConns, p PoolStat, percent int) []alerts.Alert {
	var out []alerts.Alert
	if c.Max > 0 && c.Used*100 >= int64(percent)*c.Max {
		out = append(out, alerts.Alert{
			Key:      keyDBServer,
			Kind:     alerts.KindDBConnectionsNear,
			Severity: alerts.Warning,
			Summary:  fmt.Sprintf("the database has %d of its %d connections in use (the threshold is %d%%)", c.Used, c.Max, percent),
			Detail:   map[string]any{"scope": "server", "in_use": c.Used, "max": c.Max, "threshold_percent": percent},
		})
	}
	if p.Max > 0 && p.InUse*100 >= int64(percent)*p.Max {
		out = append(out, alerts.Alert{
			Key:      keyDBPool,
			Kind:     alerts.KindDBConnectionsNear,
			Severity: alerts.Warning,
			Summary:  fmt.Sprintf("this instance's connection pool has %d of its %d connections in use (the threshold is %d%%)", p.InUse, p.Max, percent),
			Detail:   map[string]any{"scope": "pool", "in_use": p.InUse, "max": p.Max, "threshold_percent": percent},
		})
	}
	return out
}
