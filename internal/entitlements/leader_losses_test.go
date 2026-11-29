package entitlements

import (
	"context"
	"testing"
)

// LeaderStatus.Losses (Phase 8, chunk B2): how many times this instance LOST a lock it held. The alert watch reads it, because a loss that the next tick makes good (the engine asks every second and a half) is gone
// from Leading by the time a slower loop looks. A standby that never held the lock, a standby's failed tries and a release at shutdown are NOT losses; a session that fails and a lock that is another holder's are.
func TestLeader_LossesCountsTheLocksThatWereHeldAndLostAndNothingElse(t *testing.T) {
	table := &lockTable{holder: "other"}
	f := newFakeTaker("me", table)
	l := newLeader(f, "me", debugLogger(&lockedBuf{}), fixedClock)
	ctx := context.Background()

	// a standby: three tries refused, one try that fails, none is a loss
	for i := 0; i < 3; i++ {
		l.Ensure(ctx)
	}
	f.setTryErr(context.DeadlineExceeded)
	l.Ensure(ctx)
	f.setTryErr(nil)
	if st := l.Status(); st.Losses != 0 {
		t.Fatalf("a standby has %d losses", st.Losses)
	}

	// leading, then the session is terminated: one loss, and the next tick makes it good (the status is back to leading, the count stays)
	table.set("")
	if !l.Ensure(ctx) {
		t.Fatal("could not take the free lock")
	}
	f.crash()
	if l.Ensure(ctx) {
		t.Fatal("a terminated session still led")
	}
	if !l.Ensure(ctx) {
		t.Fatal("the lock was not taken again")
	}
	if st := l.Status(); !st.Leading || st.Losses != 1 {
		t.Fatalf("after one loss made good the status is %+v, want leading with 1 loss", st)
	}

	// the lock becomes another holder's: a second loss
	table.set("other")
	if l.Ensure(ctx) {
		t.Fatal("led with another holder")
	}
	if st := l.Status(); st.Losses != 2 {
		t.Fatalf("losses = %d, want 2", st.Losses)
	}
	// ticks of a standby that go on failing are not more losses
	l.Ensure(ctx)
	l.Ensure(ctx)
	if st := l.Status(); st.Losses != 2 {
		t.Fatalf("a standby's ticks raised the losses to %d", st.Losses)
	}

	// a release at shutdown is not a loss
	table.set("")
	if !l.Ensure(ctx) {
		t.Fatal("could not lead again")
	}
	if err := l.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if st := l.Status(); st.Leading || st.Losses != 2 {
		t.Fatalf("after the release the status is %+v, want not leading and still 2 losses", st)
	}
}
