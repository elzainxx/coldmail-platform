package logging

import (
	"context"
	"sync"
	"testing"
)

const someUser = "a1a1a1a1-0000-4000-8000-000000000001"

func TestScope_TheUserIsOnlyEverThePlatformsOwnUUID(t *testing.T) {
	ctx, s := WithScope(context.Background())
	if s.User() != "" {
		t.Fatal("a new scope holds a user")
	}
	for _, bad := range []string{"", "someone@example.test", "CANARY-token-1", someUser + "x", someUser[:35], "a1a1a1a1_0000_4000_8000_000000000001", "g1a1a1a1-0000-4000-8000-000000000001", " " + someUser} {
		SetUser(ctx, bad)
		if s.User() != "" {
			t.Fatalf("SetUser(%q) was accepted: the scope holds %q", bad, s.User())
		}
	}
	SetUser(ctx, someUser)
	if s.User() != someUser {
		t.Fatalf("the scope holds %q, want the UUID", s.User())
	}
	// the control: a context with no scope refuses quietly, and a nil scope reads as empty
	SetUser(context.Background(), someUser)
	if (*Scope)(nil).User() != "" || ScopeFrom(context.Background()) != nil {
		t.Fatal("a missing scope is not empty")
	}
	// a derived context shares the scope: that is how a handler's request reaches the middleware's line
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	SetUser(child, "b2b2b2b2-0000-4000-8000-000000000002")
	if s.User() != "b2b2b2b2-0000-4000-8000-000000000002" {
		t.Fatalf("a write through a derived context was not seen: %q", s.User())
	}
}

func TestScope_ConcurrentWritersAndReaders(t *testing.T) {
	ctx, s := WithScope(context.Background())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); SetUser(ctx, someUser) }()
		go func() { defer wg.Done(); _ = s.User() }()
	}
	wg.Wait()
	if s.User() != someUser {
		t.Fatalf("user = %q", s.User())
	}
}

func TestIsUUID_Shape(t *testing.T) {
	for _, ok := range []string{someUser, "0B9E1C1E-5D3A-4C53-9F6E-2A1D7C4B8E90", "00000000-0000-0000-0000-000000000000"} {
		if !IsUUID(ok) {
			t.Errorf("IsUUID(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "x", someUser + "0", "a1a1a1a10000400080000000000000010000"} {
		if IsUUID(bad) {
			t.Errorf("IsUUID(%q) = true", bad)
		}
	}
}
