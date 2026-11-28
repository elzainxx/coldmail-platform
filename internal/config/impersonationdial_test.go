package config_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/config"
)

// PLATFORM_IMPERSONATION_MINUTES (Phase 7 C7): the length of an administrator's read-only view as a user, default 30, 1 to 240. Load reads it into Config.ImpersonationTTL; internal/app hands it to
// adminapi.Deps.ImpersonationTTL, which passes it to admin.Store.StartImpersonation. What is proved here is what the variable may say, that its default is the one the spec names, and that its top is a
// window the store takes (the table's own bound is 24 hours: a value the dial accepts is never one the store refuses).

func TestImpersonationDial_DefaultEdgesAndRefusalsAreAsDocumented(t *testing.T) {
	load := func(v *string) (config.Config, error) {
		extra := map[string]string{}
		if v != nil {
			extra[config.VarImpersonationMinutes] = *v
		}
		return config.Load(lockEnv(extra))
	}
	mins := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	for _, c := range []struct {
		name string
		in   *string
		want time.Duration
	}{
		{"unset", nil, mins(30)}, {"blank", ptr("  "), mins(30)}, {"the lowest", ptr("1"), mins(1)}, {"the highest", ptr("240"), mins(240)}, {"padded with space", ptr(" 45\t"), mins(45)},
	} {
		cfg, err := load(c.in)
		if err != nil || cfg.ImpersonationTTL != c.want {
			t.Errorf("%s: loaded %v, %v; want %v", c.name, cfg.ImpersonationTTL, err, c.want)
		}
	}
	for _, bad := range []string{"0", "241", "-1", "1.5", "1e3", "half-an-hour-XYZ123", "0x10", "30m", "+5x"} {
		_, err := load(&bad)
		var ce *config.Error
		if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != config.VarImpersonationMinutes {
			t.Errorf("%s=%q: Load = %v, want exactly one problem naming the variable", config.VarImpersonationMinutes, bad, err)
			continue
		}
		if len(bad) >= 5 && strings.Contains(err.Error(), bad) {
			t.Errorf("%s=%q: the error echoes the value: %v", config.VarImpersonationMinutes, bad, err)
		}
	}
	// the bounds in the message are the documented ones
	if _, err := load(ptr("0")); err == nil || !strings.Contains(err.Error(), "between 1 and 240") {
		t.Errorf("%s=0: %v, want a refusal that says `between 1 and 240`", config.VarImpersonationMinutes, err)
	}
	// the control: the instrument sees a value change (a dial Load ignored would leave the default in place)
	cfg, err := load(ptr("90"))
	if err != nil || cfg.ImpersonationTTL != mins(90) || cfg.ImpersonationTTL == mins(30) {
		t.Errorf("control: 90 loaded as %v, %v", cfg.ImpersonationTTL, err)
	}
}

func TestImpersonationDial_TheTopIsAWindowTheStoreTakes(t *testing.T) {
	top, err := config.Load(lockEnv(map[string]string{config.VarImpersonationMinutes: strconv.Itoa(240)}))
	if err != nil {
		t.Fatal(err)
	}
	if top.ImpersonationTTL > admin.MaxImpersonationTTL {
		t.Errorf("the dial accepts %s, the store takes at most %s", top.ImpersonationTTL, admin.MaxImpersonationTTL)
	}
	// the control: the store's own bound is above the dial's top, so the comparison can fail if either moves
	if admin.MaxImpersonationTTL <= 0 || admin.MaxImpersonationTTL == top.ImpersonationTTL {
		t.Errorf("control: the store's bound %s and the dial's top %s are not two different numbers", admin.MaxImpersonationTTL, top.ImpersonationTTL)
	}
}
