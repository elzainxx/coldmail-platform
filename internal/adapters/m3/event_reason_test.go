package m3

import "testing"

// The operator's note of a credential reveal never reaches the platform's account events (Phase 7); every other event keeps its note (the paired control).
func TestEventReason_TheNoteOfACredentialRevealIsDropped(t *testing.T) {
	note := "break-glass by 11111111-1111-4111-8111-111111111111 (Ada): the user asked support to check the password"
	if got := eventReason("credential_revealed", &note); got != nil {
		t.Fatalf("the note of a credential reveal was carried: %q", *got)
	}
	if got := eventReason("quarantined", &note); got == nil || *got == "" {
		t.Fatalf("control: an ordinary event lost its note (got %v)", got)
	}
	if got := eventReason("credential_revealed", nil); got != nil {
		t.Fatalf("a reveal with no note produced %q", *got)
	}
}
