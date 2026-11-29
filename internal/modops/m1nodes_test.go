package modops

import (
	"strings"
	"testing"
)

// TestM1Note_SaysWhatTheDatabaseViewIsAndWhereTheActionsAre: the legacy node view is read-only and says it is the database's, and says where the actions are; it no longer claims that module 1 has no operator
// API (it has one since Phase 8). The paired control is the sentence it replaced, which must fail the same check.
func TestM1Note_SaysWhatTheDatabaseViewIsAndWhereTheActionsAre(t *testing.T) {
	check := func(note string) []string {
		var bad []string
		for _, want := range []string{"read-only", "database view", "operator API"} {
			if !strings.Contains(note, want) {
				bad = append(bad, "lacks "+want)
			}
		}
		if strings.Contains(note, "no operator API") {
			bad = append(bad, "still says module 1 has no operator API")
		}
		return bad
	}
	if bad := check(M1Note); len(bad) != 0 {
		t.Fatalf("the note %q: %v", M1Note, bad)
	}
	old := "module 1 has no operator API: node actions and dial changes are configuration and restart operations"
	if bad := check(old); len(bad) < 2 {
		t.Fatalf("control: the Phase 7 sentence passed the check (%v): the check cannot fail", bad)
	}
}
