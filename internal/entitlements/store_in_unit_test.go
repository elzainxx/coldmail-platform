package entitlements

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// EnableIn and DisableIn (Phase 7: the admin store runs them inside its own transaction). They take the same requests as Enable and Disable and refuse the same malformed ones BEFORE the transaction is touched:
// the transaction given here is nil, so a request that reached it would panic, which is how this test knows a refusal was made first. The control is a good request, which does reach the transaction.

func reachesTheTransaction(f func()) (reached bool) {
	defer func() {
		if recover() != nil {
			reached = true
		}
	}()
	f()
	return false
}

func TestEnableInDisableIn_RefuseWhatEnableAndDisableRefuseBeforeTheTransactionIsTouched(t *testing.T) {
	s := &Store{} // no pool: the In twins need none
	ctx := context.Background()
	until := time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)
	long := strings.Repeat("r", MaxReasonBytes+1)

	enable := func(mut func(*EnableReq)) func() error {
		return func() error {
			r := goodEnable()
			mut(&r)
			_, err := s.EnableIn(ctx, nil, r)
			return err
		}
	}
	disable := func(mut func(*DisableReq)) func() error {
		return func() error {
			r := goodDisable()
			mut(&r)
			_, err := s.DisableIn(ctx, nil, r)
			return err
		}
	}
	for name, c := range map[string]struct {
		do   func() error
		want error
	}{
		"enable: user not a uuid":      {enable(func(r *EnableReq) { r.UserID = "not-a-uuid" }), ErrInvalid},
		"enable: the system user":      {enable(func(r *EnableReq) { r.UserID = zeroUUID }), ErrSystemUser},
		"enable: admin not a uuid":     {enable(func(r *EnableReq) { r.AdminID = "x" }), ErrInvalid},
		"enable: the system as admin":  {enable(func(r *EnableReq) { r.AdminID = zeroUUID }), ErrInvalid},
		"enable: a blank key":          {enable(func(r *EnableReq) { r.Key = "  " }), ErrInvalid},
		"enable: a reason too long":    {enable(func(r *EnableReq) { r.Reason = long }), ErrReasonTooLong},
		"enable: a zero end date":      {enable(func(r *EnableReq) { r.Until = &time.Time{} }), ErrInvalid},
		"disable: user not a uuid":     {disable(func(r *DisableReq) { r.UserID = "x" }), ErrInvalid},
		"disable: the system user":     {disable(func(r *DisableReq) { r.UserID = zeroUUID }), ErrSystemUser},
		"disable: a blank key":         {disable(func(r *DisableReq) { r.Key = "" }), ErrInvalid},
		"disable: a reason too long":   {disable(func(r *DisableReq) { r.Reason = long }), ErrReasonTooLong},
		"disable: a NUL in the reason": {disable(func(r *DisableReq) { r.Reason = "a\x00b" }), ErrInvalid},
	} {
		var err error
		if reachesTheTransaction(func() { err = c.do() }) {
			t.Errorf("%s: the request reached the transaction", name)
			continue
		}
		if !errors.Is(err, c.want) || !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want %v (under ErrInvalid)", name, err, c.want)
		}
	}
	// THE CONTROLS: good requests are not refused, so they reach the (nil) transaction
	if !reachesTheTransaction(func() { _, _ = s.EnableIn(ctx, nil, goodEnable()) }) {
		t.Error("control: a good EnableIn did not reach the transaction")
	}
	if !reachesTheTransaction(func() { _, _ = s.DisableIn(ctx, nil, goodDisable()) }) {
		t.Error("control: a good DisableIn did not reach the transaction")
	}
	if !reachesTheTransaction(func() { r := goodEnable(); r.Until = &until; _, _ = s.EnableIn(ctx, nil, r) }) {
		t.Error("control: a good EnableIn with an end date did not reach the transaction")
	}
}
