package modops

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestM1ConfigView_IsAnHonestEmptyListThatSaysWhy: module 1's dials are environment variables read at boot, so the list is [] (never null: a screen must not have to guess), it is not editable, and the note names
// the reason. The paired control is the node note, which must carry the same fact about the missing API but not the dial sentence: a note rewritten to say something else, or the two collapsed into one, is caught.
func TestM1ConfigView_IsAnHonestEmptyListThatSaysWhy(t *testing.T) {
	b, err := json.Marshal(NewM1ConfigView())
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"items":[],"editable":false,"note":"` + M1ConfigNote + `"}`; string(b) != want {
		t.Fatalf("the dial list is %s, want %s", b, want)
	}
	for name, note := range map[string]string{"config note": M1ConfigNote, "node note": M1Note} {
		if !strings.Contains(note, "module 1 has no operator API") {
			t.Errorf("%s = %q: it must say that module 1 has no operator API", name, note)
		}
	}
	if !strings.Contains(M1ConfigNote, "environment") || !strings.Contains(M1ConfigNote, "restart") {
		t.Errorf("the config note %q must say that a change is an environment edit and a restart", M1ConfigNote)
	}
	if M1Note == M1ConfigNote || strings.Contains(M1Note, "environment variables read at boot") {
		t.Error("control: the node note and the config note are the same sentence; the check cannot tell them apart")
	}
}
