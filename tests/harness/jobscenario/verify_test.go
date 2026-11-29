//go:build harness

package main

import (
	"strings"
	"testing"
)

// THE PATH A JOB TOOK (check.go: normalPath and scheduledPath; verify.go: --path). A job confirmed at once takes previewed>confirmed>running; a job confirmed with a start time (`setup --scheduled-in`) takes
// previewed>scheduled>running, and both are CORRECT for the job that took them. Stage J9's first full run failed its last verify on exactly this: the job that was scheduled 70 s ahead was judged against the confirmed path.
// verify is told which path the job is on and never derives it from the events it judges, so each of the two must pass for its own job and fail for the other's. These tests need no database.

var jobTransitionsTable = map[string][]string{
	"draft>previewed":      {"user"},
	"previewed>confirmed":  {"user"},
	"previewed>scheduled":  {"user"},
	"confirmed>running":    {"engine"},
	"scheduled>running":    {"engine"},
	"running>completing":   {"engine"},
	"completing>succeeded": {"engine"},
}

func eventsOf(hops ...string) []event {
	evs := []event{{ID: 1, Kind: "created"}}
	for i, h := range hops {
		from, to, _ := strings.Cut(h, ">")
		actor := "engine"
		if i < 2 {
			actor = "user"
		}
		evs = append(evs, event{ID: int64(i + 2), Kind: "transition", From: from, To: to, Actor: actor})
	}
	return evs
}

func TestPaths_EachOfTheTwoPassesForItsOwnJobAndFailsForTheOthers(t *testing.T) {
	confirmed, scheduled := eventsOf(normalPath...), eventsOf(scheduledPath...)
	for _, c := range []struct {
		name    string
		evs     []event
		path    string
		problem string // "" = none, else a part of the one problem
	}{
		{"a job confirmed at once, told it is normal", confirmed, pathNormal, ""},
		{"a job scheduled, told it is scheduled", scheduled, pathScheduled, ""},
		{"a job scheduled, told it is normal (the failure of the first run)", scheduled, pathNormal, "the job's path is [draft>previewed previewed>scheduled scheduled>running running>completing completing>succeeded], want [draft>previewed previewed>confirmed confirmed>running running>completing completing>succeeded]"},
		{"a job confirmed at once, told it is scheduled", confirmed, pathScheduled, "the job's path is [draft>previewed previewed>confirmed confirmed>running running>completing completing>succeeded], want [draft>previewed previewed>scheduled scheduled>running running>completing completing>succeeded]"},
	} {
		got := eventsFollowPath(c.evs, jobTransitionsTable, "succeeded", sendPaths[c.path].hops)
		switch {
		case c.problem == "" && len(got) != 0:
			t.Errorf("%s: %v", c.name, got)
		case c.problem != "" && (len(got) != 1 || !strings.Contains(got[0], c.problem)):
			t.Errorf("%s: %v, want the one problem %q", c.name, got, c.problem)
		}
	}
	// the path is exact, not "one of the two": a job that took BOTH confirmed and scheduled hops (a hop that appears twice, or two ways to running) is red on either path
	both := eventsOf("draft>previewed", "previewed>scheduled", "scheduled>running", "running>completing", "completing>succeeded")
	both = append(both, event{ID: 99, Kind: "transition", From: "previewed", To: "confirmed", Actor: "user"})
	for _, p := range []string{pathNormal, pathScheduled} {
		if got := eventsFollowPath(both, jobTransitionsTable, "succeeded", sendPaths[p].hops); len(got) == 0 {
			t.Errorf("a job with an extra hop passed the path %s", p)
		}
	}
	// a hop in the wrong order, and an unlawful actor, are still caught on the scheduled path
	wrong := eventsOf("draft>previewed", "previewed>scheduled", "scheduled>running", "running>completing", "completing>succeeded")
	wrong[3].Actor = "user" // scheduled>running taken by the user: the table says the engine
	if got := eventsFollowPath(wrong, jobTransitionsTable, "succeeded", scheduledPath); len(got) == 0 || !strings.Contains(strings.Join(got, ";"), "taken by user, the table allows engine") {
		t.Errorf("an actor the table does not allow was accepted on the scheduled path: %v", got)
	}
}

func TestPaths_VerifyAcceptsTheTwoPathsForAModule1JobAndNoOtherWordsAndTheListsAreTheSame(t *testing.T) {
	if p := sendPaths[pathScheduled]; p.end != "succeeded" || strings.Join(p.hops, " ") != strings.Join(scheduledPath, " ") {
		t.Errorf("sendPaths[scheduled] = %+v: the table and scheduledPath must be one list", p)
	}
	err := cmdVerify([]string{"--job", "00000000-0000-4000-8000-000000000001", "--path", "paused-ish"})
	if err == nil || !strings.Contains(err.Error(), "--path is normal, scheduled, pause or cancel") {
		t.Errorf("an unknown path: %v, want the usage error naming the four", err)
	}
	if strings.Join(normalPath, " ") == strings.Join(scheduledPath, " ") {
		t.Error("the two paths are the same list: the check cannot tell a scheduled job from a confirmed one")
	}
}
