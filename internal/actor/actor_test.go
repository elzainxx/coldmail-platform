package actor

import (
	"context"
	"errors"
	"testing"
)

func TestRequireWritable_NormalContextIsWritable(t *testing.T) {
	if err := RequireWritable(context.Background()); err != nil {
		t.Fatalf("a request with no actor info must be writable, got %v", err)
	}
	if err := RequireWritable(With(context.Background(), Info{AdminID: "a"})); err != nil {
		t.Fatalf("a context with info that is not read-only must be writable, got %v", err)
	}
}

func TestRequireWritable_ReadOnlyIsRefused(t *testing.T) {
	ctx := With(context.Background(), Info{ReadOnly: true, ImpersonationID: "i", AdminID: "a"})
	if err := RequireWritable(ctx); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("a read-only context must be refused with ErrReadOnly, got %v", err)
	}
	if got := From(ctx); got.ImpersonationID != "i" || got.AdminID != "a" || !got.ReadOnly {
		t.Fatalf("From must return what With stored, got %+v", got)
	}
}
