package watch

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/coldmail-platform/platform/internal/alerts"
)

// The conditions are pure: what was observed in, the alerts out. Each table below holds the threshold from both sides (fires AT it, not under it), the key (the same from one pass to the next: the notifier's dedupe
// works on it) and the detail (counts, closed words and the platform's own ids, never a user, an address or an amount).

// hygiene is what every alert of this package must satisfy before it is handed to the notifier.
func hygiene(t *testing.T, a alerts.Alert) {
	t.Helper()
	if !isKind(a.Kind) {
		t.Errorf("%s: the kind is not on the closed list", a.Key)
	}
	if a.Key == "" || len(a.Key) > 200 || !strings.HasPrefix(a.Key, a.Kind) {
		t.Errorf("the key %q does not start with its kind %q", a.Key, a.Kind)
	}
	if a.Severity != alerts.Warning && a.Severity != alerts.Critical {
		t.Errorf("%s: severity %q", a.Key, a.Severity)
	}
	if a.Summary == "" || len(a.Summary) > 300 || strings.ContainsAny(a.Summary, "\r\n") {
		t.Errorf("%s: the summary %q is empty, long or has a line break", a.Key, a.Summary)
	}
	for k, v := range a.Detail {
		switch x := v.(type) {
		case int, int64, bool, float64:
		case string:
			if len(x) > 200 {
				t.Errorf("%s: detail %s is a long string", a.Key, k)
			}
		default:
			t.Errorf("%s: detail %s has the type %T, which the alert filter drops", a.Key, k, v)
		}
		for _, banned := range []string{"user", "email", "address", "amount", "balance", "credits", "password", "token", "secret"} {
			if strings.Contains(strings.ToLower(k), banned) {
				if _, isCount := v.(int64); isCount && k == "users" { // a COUNT of users names nobody
					continue
				}
				t.Errorf("%s: the detail key %q names something an alert must not carry", a.Key, k)
			}
		}
	}
}

func isKind(k string) bool {
	for _, x := range alerts.Kinds() {
		if x == k {
			return true
		}
	}
	return false
}

func TestModuleDown_FiresAtTheThresholdAndNotBelowAndResetsOnAnAnswer(t *testing.T) {
	const threshold = 3
	c := moduleCounter{}
	down := func(m string) ModuleResult { return ModuleResult{Module: m, Configured: true, Up: false} }
	up := func(m string) ModuleResult { return ModuleResult{Module: m, Configured: true, Up: true} }
	round := func(rs ...ModuleResult) []moduleFailure { return c.observe(rs, threshold) }

	if f := round(down("m1"), up("m2"), up("m3")); len(f) != 0 {
		t.Fatalf("after 1 failed probe: %v", f)
	}
	if f := round(down("m1"), up("m2"), up("m3")); len(f) != 0 {
		t.Fatalf("after 2 failed probes: %v", f)
	}
	f := round(down("m1"), up("m2"), up("m3"))
	if len(f) != 1 || f[0].Module != "m1" || f[0].Probes != 3 {
		t.Fatalf("after 3 failed probes: %v, want module m1 at 3", f)
	}
	a := moduleDownAlert(f[0], threshold)
	hygiene(t, a)
	if a.Key != "module_down:m1" || a.Kind != alerts.KindModuleDown || a.Severity != alerts.Critical || a.Detail["module"] != "m1" || a.Detail["failed_probes"] != 3 {
		t.Errorf("the alert is %+v", a)
	}
	// still down: the same key at the next pass (the notifier deduplicates), with a higher count in the detail only
	f = round(down("m1"), up("m2"), up("m3"))
	if len(f) != 1 || moduleDownAlert(f[0], threshold).Key != a.Key || f[0].Probes != 4 {
		t.Errorf("a fourth failed probe: %v", f)
	}
	// ONE answer resets it: the count starts again from nothing
	if f := round(up("m1"), up("m2"), up("m3")); len(f) != 0 {
		t.Fatalf("after an answer: %v", f)
	}
	if f := round(down("m1"), up("m2"), up("m3")); len(f) != 0 {
		t.Fatalf("one failure after an answer is not %d in a row: %v", threshold, f)
	}
	// two modules down at once are two alerts with two keys
	round(down("m2"), down("m3"))
	f = round(down("m2"), down("m3"))
	f = append(f, round(down("m2"), down("m3"))...)
	if len(f) < 2 {
		t.Fatalf("two modules down: %v", f)
	}
	keys := map[string]bool{}
	for _, x := range f {
		keys[moduleDownAlert(x, threshold).Key] = true
	}
	if !keys["module_down:m2"] || !keys["module_down:m3"] {
		t.Errorf("keys %v", keys)
	}
	// a module with no address is never down, and loses what it had; a module that is not in the round keeps its count
	c2 := moduleCounter{}
	c2.observe([]ModuleResult{down("m1"), down("m1")}, 3)
	if f := c2.observe([]ModuleResult{{Module: "m1", Configured: false}}, 3); len(f) != 0 || len(c2) != 0 {
		t.Errorf("a module that is not configured was counted: %v %v", f, c2)
	}
	c2.observe([]ModuleResult{down("m2"), down("m2")}, 3)
	c2.observe([]ModuleResult{up("m3")}, 3)
	if f := c2.observe([]ModuleResult{down("m2")}, 3); len(f) != 1 {
		t.Errorf("a probe round without m2 reset its count: %v", f)
	}
	// a module id from outside the closed shape is `unknown`, never a key of its own
	c3 := moduleCounter{}
	if f := c3.observe([]ModuleResult{{Module: "m1; DROP", Configured: true}}, 1); len(f) != 1 || f[0].Module != "unknown" {
		t.Errorf("a strange module id: %v", f)
	}
	// the threshold of one fires at the first failed probe
	if f := (moduleCounter{}).observe([]ModuleResult{down("m1")}, 1); len(f) != 1 {
		t.Errorf("threshold 1: %v", f)
	}
}

func TestDisk_FiresAtTheThresholdAndOneByteUnderDoesNot(t *testing.T) {
	// 1000 bytes in all, nothing reserved: used + available = 1000
	at := func(used, avail uint64) DiskStat { return DiskStat{Total: used + avail, Free: avail, Avail: avail} }
	for _, c := range []struct {
		name    string
		d       DiskStat
		percent int
		fires   bool
	}{
		{"exactly at 85", at(850, 150), 85, true},
		{"one byte under 85", at(849, 151), 85, false},
		{"above", at(990, 10), 85, true},
		{"empty", at(0, 1000), 85, false},
		{"full", at(1000, 0), 85, true},
		{"at 1", at(10, 990), 1, true},
		{"at 100 and full", at(1000, 0), 100, true},
		{"at 100 and not full", at(999, 1), 100, false},
		// the reserved blocks: free is 200 but a user may write only 50, so the disk is 85% full as df counts it (used 850, avail 50 -> 94%)
		{"reserved blocks count as used for a user", DiskStat{Total: 1000, Free: 150, Avail: 50}, 90, true},
		{"a filesystem that reports no space judges nothing", DiskStat{}, 85, false},
		{"free above total is not negative use", DiskStat{Total: 10, Free: 20, Avail: 20}, 85, false},
	} {
		a := diskAlert(c.d, c.percent)
		if (a != nil) != c.fires {
			t.Errorf("%s: fires = %v, want %v (used %.1f%%)", c.name, a != nil, c.fires, c.d.UsedPercent())
			continue
		}
		if a != nil {
			hygiene(t, *a)
			if a.Key != "disk_near_full" || a.Severity != alerts.Warning || a.Detail["threshold_percent"] != c.percent {
				t.Errorf("%s: the alert is %+v", c.name, *a)
			}
		}
	}
	// the key does not change with the use: a disk at 86% and at 99% is the same alert
	a1, a2 := diskAlert(at(860, 140), 85), diskAlert(at(990, 10), 85)
	if a1 == nil || a2 == nil || a1.Key != a2.Key {
		t.Errorf("the key changes with the use: %v %v", a1, a2)
	}
	if got := (DiskStat{Total: 1000, Free: 300, Avail: 300}).UsedPercent(); got < 69.9 || got > 70.1 {
		t.Errorf("UsedPercent = %v, want 70", got)
	}
}

func TestDBConnections_ServerAndPoolFireAtTheirThresholdAndNotBelow(t *testing.T) {
	for _, c := range []struct {
		name          string
		conns         DBConns
		pool          PoolStat
		percent       int
		wantServer    bool
		wantPool      bool
		keysInOrder   []string
		severityIsAll alerts.Severity
	}{
		{"both under", DBConns{Used: 79, Max: 100}, PoolStat{InUse: 7, Max: 10}, 80, false, false, nil, alerts.Warning},
		{"the server at 80", DBConns{Used: 80, Max: 100}, PoolStat{InUse: 1, Max: 10}, 80, true, false, []string{"db_connections_near:server"}, alerts.Warning},
		{"the pool at 80", DBConns{Used: 10, Max: 100}, PoolStat{InUse: 8, Max: 10}, 80, false, true, []string{"db_connections_near:pool"}, alerts.Warning},
		{"both", DBConns{Used: 95, Max: 100}, PoolStat{InUse: 10, Max: 10}, 80, true, true, []string{"db_connections_near:server", "db_connections_near:pool"}, alerts.Warning},
		{"a limit that is not known judges nothing", DBConns{Used: 50, Max: 0}, PoolStat{InUse: 5, Max: 0}, 80, false, false, nil, alerts.Warning},
		{"at 100 percent the limit itself", DBConns{Used: 100, Max: 100}, PoolStat{}, 100, true, false, []string{"db_connections_near:server"}, alerts.Warning},
		{"one connection under 100 percent", DBConns{Used: 99, Max: 100}, PoolStat{}, 100, false, false, nil, alerts.Warning},
		{"a limit of 3 at 67", DBConns{Used: 2, Max: 3}, PoolStat{}, 67, false, false, nil, alerts.Warning}, // 2/3 is 66.7: under 67
		{"a limit of 3 at 66", DBConns{Used: 2, Max: 3}, PoolStat{}, 66, true, false, []string{"db_connections_near:server"}, alerts.Warning},
	} {
		got := dbConnAlerts(c.conns, c.pool, c.percent)
		var keys []string
		for _, a := range got {
			hygiene(t, a)
			keys = append(keys, a.Key)
			if a.Severity != c.severityIsAll || a.Kind != alerts.KindDBConnectionsNear || a.Detail["threshold_percent"] != c.percent {
				t.Errorf("%s: the alert is %+v", c.name, a)
			}
		}
		if !reflect.DeepEqual(keys, c.keysInOrder) {
			t.Errorf("%s: keys %v, want %v", c.name, keys, c.keysInOrder)
		}
	}
}

func TestDrift_AnyRowIsACriticalAlertWithTheCountAndTheModuleAndNothingMore(t *testing.T) {
	if got := driftAlerts(nil); len(got) != 0 {
		t.Fatalf("no rows: %v", got)
	}
	if got := driftAlerts([]DriftCount{{CheckBalanceDrift, "m1", 0}, {CheckReserveOverdraw, "m2", -1}}); len(got) != 0 {
		t.Fatalf("a count of zero raised %v", got)
	}
	got := driftAlerts([]DriftCount{{CheckBalanceDrift, "m1", 1}, {CheckReserveOverdraw, "m2", 7}, {CheckBalanceDrift, "m2", 2}})
	if len(got) != 3 {
		t.Fatalf("%d alerts, want 3", len(got))
	}
	want := []string{"balance_drift:balance_drift:m1", "balance_drift:reserve_overdrawn:m2", "balance_drift:balance_drift:m2"}
	for i, a := range got {
		hygiene(t, a)
		if a.Key != want[i] || a.Severity != alerts.Critical || a.Kind != alerts.KindBalanceDrift {
			t.Errorf("alert %d is %+v, want key %s critical", i, a, want[i])
		}
	}
	if got[1].Detail["rows"] != int64(7) || got[1].Detail["module"] != "m2" || got[1].Detail["check"] != CheckReserveOverdraw || len(got[1].Detail) != 3 {
		t.Errorf("the detail is %v, want exactly check, module and rows", got[1].Detail)
	}
	// the key does not depend on the count; a check or a module from outside the closed words is a closed word
	again := driftAlerts([]DriftCount{{CheckBalanceDrift, "m1", 99}})
	if again[0].Key != got[0].Key {
		t.Errorf("the key depends on the count: %q %q", again[0].Key, got[0].Key)
	}
	odd := driftAlerts([]DriftCount{{"anything", "m1'--", 1}})
	if odd[0].Key != "balance_drift:balance_drift:unknown" {
		t.Errorf("an odd check and module: %q", odd[0].Key)
	}
}

func TestM3Stuck_OneAlertForAnyUnconvergedState(t *testing.T) {
	if a := m3StuckAlert(M3Stuck{}, 15); a != nil {
		t.Fatalf("no users raised %v", a)
	}
	a := m3StuckAlert(M3Stuck{Users: 1, OldestMinutes: 15}, 15)
	if a == nil {
		t.Fatal("one user raised nothing")
	}
	hygiene(t, *a)
	b := m3StuckAlert(M3Stuck{Users: 40, OldestMinutes: 600}, 15)
	if a.Key != "m3_sync_stuck" || b.Key != a.Key || a.Severity != alerts.Warning || a.Detail["users"] != int64(1) || a.Detail["after_minutes"] != 15 {
		t.Errorf("alerts %+v %+v", *a, *b)
	}
}

func TestStale_OneAlertPerEventWithTheEventInTheKey(t *testing.T) {
	e := StaleEvent{ID: 42, JobID: "0b000000-0000-4000-8000-000000000001", Module: "m2", Status: "running", StaleAfterSeconds: 900}
	a := staleAlert(e)
	hygiene(t, a)
	if a.Key != "job_stale:42" || a.Severity != alerts.Warning || a.Detail["job"] != e.JobID || a.Detail["module"] != "m2" || a.Detail["status"] != "running" || a.Detail["event"] != int64(42) {
		t.Errorf("alert %+v", a)
	}
	if b := staleAlert(StaleEvent{ID: 43, JobID: e.JobID, Module: "m2", Status: "running"}); b.Key == a.Key {
		t.Error("two events of one job share a key")
	}
	if c := staleAlert(e); c.Key != a.Key {
		t.Error("one event has two keys")
	}
	// what comes from the database is held to its shape
	odd := staleAlert(StaleEvent{ID: 1, JobID: "not-a-uuid <script>", Module: "weird module", Status: "Running; DROP"})
	hygiene(t, odd)
	if odd.Detail["job"] != "" || odd.Detail["module"] != "unknown" || odd.Detail["status"] != "unknown" {
		t.Errorf("an odd event: %v", odd.Detail)
	}
}

func TestLeaderAlerts_KeysAreStable(t *testing.T) {
	a := leaderLostAlert("platform-1", 1, false)
	b := leaderLostAlert("platform-1", 7, true)
	hygiene(t, a)
	if a.Key != "leader_lost:platform-1" || b.Key != a.Key || a.Severity != alerts.Warning || a.Detail["instance"] != "platform-1" {
		t.Errorf("lost alerts %+v %+v", a, b)
	}
	if leaderLostAlert("platform-2", 1, false).Key == a.Key {
		t.Error("two instances share a key")
	}
	n := noLeaderAlert(130, 120, true)
	hygiene(t, n)
	if n.Key != "leader_lost:none" || noLeaderAlert(9000, 120, false).Key != n.Key || n.Severity != alerts.Critical {
		t.Errorf("no-leader alert %+v", n)
	}
}

func TestEveryKeyIsBuiltFromItsKindAndAClosedSubject(t *testing.T) {
	keys := []string{keyModuleDown("m1"), keyDrift("balance_drift", "m1"), keyStale(5), keyM3Stuck, keyDisk, keyNoLeader, keyDBServer, keyDBPool, keyLeaderLost + ":x"}
	for _, k := range keys {
		kind, _, _ := strings.Cut(k, ":")
		if !isKind(kind) {
			t.Errorf("the key %q does not start with a kind of the closed list", k)
		}
		if strings.ContainsAny(k, " \n\t") {
			t.Errorf("the key %q has white space", k)
		}
	}
	// the control: a key that starts with a word of its own is caught by the same check
	if kind, _, _ := strings.Cut("made_up:1", ":"); isKind(kind) {
		t.Error("control failed: made_up is a kind")
	}
	_ = fmt.Sprint()
}
