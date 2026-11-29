package jobs

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// The store's half of the panic switch (Phase 8 B1, halt.go) that needs no database: what "halted" is, that a store with no halter halts nothing and asks nothing, and the word a refusal is logged as. The
// refusal of Confirm and of Resume against a real database (nothing held, the job left as it was, a replay still answered, a cancel never refused) is the harness's (tests/harness/switches_halt_test.go).

type haltFake struct {
	halted map[string]bool
	asked  []string
}

func (h *haltFake) Halted(module string) (bool, string) {
	h.asked = append(h.asked, module)
	if h.halted[module] {
		return true, "panic"
	}
	return false, ""
}

func TestHalted_IsTheHalterAnswerForTheModuleOfTheJobAndNeverMore(t *testing.T) {
	h := &haltFake{halted: map[string]bool{ModuleSendManaged: true}}
	s := &Store{halt: h}
	for module, want := range map[string]bool{ModuleVerify: false, ModuleSendManaged: true, ModuleSendBYO: false} {
		if got := s.halted(module); got != want {
			t.Errorf("halted(%s) = %v, want %v", module, got, want)
		}
	}
	if len(h.asked) != 3 {
		t.Errorf("the halter was asked %v, want once per question", h.asked)
	}
}

func TestHalted_AStoreWithNoHalterHaltsNothingAndAsksTheDatabaseNothing(t *testing.T) {
	s := &Store{} // no pool: a statement would panic
	if s.halted(ModuleVerify) {
		t.Error("a store with no halter reported a module halted")
	}
	if err := s.refuseIfHalted(context.Background(), "u", "j"); err != nil {
		t.Errorf("a store with no halter refused a confirm: %v", err)
	}
	// the option sets and clears it
	h := &haltFake{halted: map[string]bool{ModuleVerify: true}}
	opt := WithHalter(h)
	opt(s)
	if !s.halted(ModuleVerify) {
		t.Error("WithHalter did not give the store its halter")
	}
	WithHalter(nil)(s)
	if s.halted(ModuleVerify) {
		t.Error("WithHalter(nil) did not take it away")
	}
}

func TestErrHalted_IsItsOwnRefusalWithItsOwnWordAndHidesInNoOtherSentinel(t *testing.T) {
	err := opErr("confirm", ErrHalted)
	if !errors.Is(err, ErrHalted) || refusalWord(err) != "halted" {
		t.Errorf("a wrapped ErrHalted: is=%v word=%q", errors.Is(err, ErrHalted), refusalWord(err))
	}
	for _, other := range []error{ErrNotAllowed, ErrModuleUnavailable, ErrSlotTaken, ErrNotFound, ErrStalePreview, ErrBadRequest} {
		if errors.Is(ErrHalted, other) || errors.Is(other, ErrHalted) {
			t.Errorf("ErrHalted and %v are not told apart", other)
		}
		if refusalWord(opErr("confirm", other)) == "halted" {
			t.Errorf("%v is logged as halted", other)
		}
	}
	if s := fmt.Sprint(ErrHalted); s == "" {
		t.Error("an empty error text")
	}
}
