package modops

import (
	"errors"
	"strings"
	"testing"
)

func TestPools_ListGetAndSwitch(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	page, err := ops.ListPools(bg, PoolFilter{}, "", 0)
	if err != nil || len(page.Items) != 2 || page.NextCursor != "" {
		t.Fatalf("pools: %+v, %v", page, err)
	}
	by := map[string]Pool{}
	for _, p := range page.Items {
		by[p.ID] = p
	}
	if p := by[poolA]; p.Kind != "dedicated" || p.OwnerUserID != userA || p.Name != "Pool A" || !p.Enabled || p.AccountCount != 2 || p.FallbackPoolID != "" {
		t.Errorf("pool A is %+v", p)
	}
	if p := by[poolB]; p.Kind != "shared" || p.OwnerUserID != "" || p.FallbackPoolID != poolA {
		t.Errorf("pool B is %+v", p)
	}
	yes := true
	if got, _ := ops.ListPools(bg, PoolFilter{Enabled: &yes}, "", 0); len(got.Items) != 2 {
		t.Errorf("enabled filter: %d pools, want 2", len(got.Items))
	}

	p, err := ops.SetPoolEnabled(bg, poolA, false)
	if err != nil || p.Enabled || p.ID != poolA {
		t.Fatalf("switch off: %+v, %v", p, err)
	}
	if string(f.bodies[len(f.bodies)-1]) != `{"enabled":false}` {
		t.Errorf("the module was sent %s, want {enabled} and nothing else", f.bodies[len(f.bodies)-1])
	}
	no := false
	if got, _ := ops.ListPools(bg, PoolFilter{Enabled: &no}, "", 0); len(got.Items) != 1 || got.Items[0].ID != poolA {
		t.Errorf("after the switch the disabled pools are %+v", got.Items)
	}
	if p, err := ops.SetPoolEnabled(bg, poolA, true); err != nil || !p.Enabled {
		t.Fatalf("switch on: %+v, %v", p, err)
	}
	// the PATCH is followed by a GET of the pool (the read back)
	f.mu.Lock()
	calls := strings.Join(f.calls, "\n")
	f.mu.Unlock()
	if !strings.Contains(calls, "PATCH /v1/admin/pools/"+poolA+"\nGET /v1/admin/pools/"+poolA) {
		t.Errorf("the switch is not followed by a read of the pool:\n%s", calls)
	}
}

func TestPools_ASwitchTheReadBackDoesNotShowIsUnverified(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	f.patchLies = true
	_, err := ops.SetPoolEnabled(bg, poolA, false)
	var me *Error
	if !errors.As(err, &me) || me.Reason != ReasonFailed || !me.Unverified {
		t.Fatalf("a switch the module acknowledged and did not make: %v, want failed and unverified", err)
	}
	f.patchLies = false
	if _, err := ops.SetPoolEnabled(bg, poolA, false); err != nil {
		t.Fatalf("control: %v", err)
	}
}

func TestPools_RefusalsAndModule3HasNone(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	if _, err := ops.SetPoolEnabled(bg, missing, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown pool: %v, want not_found", err)
	}
	if _, err := ops.GetPool(bg, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a malformed pool id: %v, want not_found", err)
	}
	if _, err := ops.ListPools(bg, PoolFilter{Kind: "Shared Pool"}, "", 0); !errors.Is(err, ErrInvalid) {
		t.Errorf("a kind that is not a word: %v, want invalid", err)
	}
	if _, err := ops.ListPools(bg, PoolFilter{OwnerUserID: "x"}, "", 0); !errors.Is(err, ErrInvalid) {
		t.Errorf("an owner that is not a uuid: %v, want invalid", err)
	}
	f3 := newFakeModule(t, "m3")
	_, ops3 := opsFor(t, f3)
	for name, err := range map[string]error{
		"list": func() error { _, e := ops3.ListPools(bg, PoolFilter{}, "", 0); return e }(),
		"get":  func() error { _, e := ops3.GetPool(bg, poolA); return e }(),
		"set":  func() error { _, e := ops3.SetPoolEnabled(bg, poolA, true); return e }(),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("module 3 %s: %v, want not_found (it has no pools)", name, err)
		}
	}
	if n := f3.callCount("GET /v1/admin/pools") + f3.callCount("PATCH"); n != 0 {
		t.Errorf("a pool call reached module 3 (%d)", n)
	}
}
