package config_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/breakglass"
	"github.com/coldmail-platform/platform/internal/config"
)

// The dial of the module 3 credential break-glass (Phase 7, chunk C9): PLATFORM_ADMIN_MFA_FRESH_SECONDS, default 120, 30 to 600. Load reads it into Config.AdminMFAFresh; internal/app hands that to
// breakglass.Config.MFAFresh (internal/app's wiring is the lead's; THIS file proves the dial reaches the Service and decides what it refuses). What is proved here is what the variable may say, that its
// default and bounds are the Service's own, that the value changes what the route refuses, and that its meaning says what the owner must know.

func TestAdminMFAFreshDial_DefaultEdgesAndRefusalsAreAsDocumented(t *testing.T) {
	load := func(v *string) (config.Config, error) {
		extra := map[string]string{}
		if v != nil {
			extra[config.VarAdminMFAFreshSeconds] = *v
		}
		return config.Load(lockEnv(extra))
	}
	for _, c := range []struct {
		name string
		in   *string
		want time.Duration
	}{
		{"unset", nil, 120 * time.Second}, {"blank", ptr("  "), 120 * time.Second}, {"the lowest", ptr("30"), 30 * time.Second}, {"the highest", ptr("600"), 600 * time.Second},
		{"padded", ptr(" 90\t"), 90 * time.Second},
	} {
		cfg, err := load(c.in)
		if err != nil || cfg.AdminMFAFresh != c.want {
			t.Errorf("%s: loaded %v, %v; want %v", c.name, cfg.AdminMFAFresh, err, c.want)
		}
	}
	for _, bad := range []string{"29", "601", "0", "-1", "1.5", "1e2", "two-minutes-XYZ123", "0x40", "120s"} {
		_, err := load(&bad)
		var ce *config.Error
		if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != config.VarAdminMFAFreshSeconds {
			t.Errorf("%s=%q: Load = %v, want exactly one problem naming the variable", config.VarAdminMFAFreshSeconds, bad, err)
			continue
		}
		if len(bad) >= 5 && strings.Contains(err.Error(), bad) {
			t.Errorf("%s=%q: the error echoes the value: %v", config.VarAdminMFAFreshSeconds, bad, err)
		}
	}
	if _, err := load(ptr("29")); err == nil || !strings.Contains(err.Error(), "between 30 and 600") {
		t.Errorf("29: %v, want a refusal that says `between 30 and 600`", err)
	}
}

// The defaults and the bounds are one number in two places: the dial's and the Service's. A value the dial accepts is never one breakglass.New refuses, and one second beyond either edge is refused by both.
func TestAdminMFAFreshDial_TheBoundsAreTheServicesOwn(t *testing.T) {
	if time.Duration(config.MinAdminMFAFreshSeconds)*time.Second != breakglass.MinMFAFresh || time.Duration(config.MaxAdminMFAFreshSeconds)*time.Second != breakglass.MaxMFAFresh {
		t.Fatalf("the dial's bounds are %d to %d seconds, the Service's %s to %s", config.MinAdminMFAFreshSeconds, config.MaxAdminMFAFreshSeconds, breakglass.MinMFAFresh, breakglass.MaxMFAFresh)
	}
	cfg, err := config.Load(lockEnv(nil))
	if err != nil || cfg.AdminMFAFresh != breakglass.DefaultMFAFresh {
		t.Fatalf("the dial defaults to %v (%v), the Service's default is %v", cfg.AdminMFAFresh, err, breakglass.DefaultMFAFresh)
	}
	build := func(d time.Duration) error {
		_, err := breakglass.New(breakglass.Config{Module: noModule{}, Audit: noAudit{}, MFAFresh: d})
		return err
	}
	for _, v := range []int{config.MinAdminMFAFreshSeconds, 120, config.MaxAdminMFAFreshSeconds} {
		got, err := config.Load(lockEnv(map[string]string{config.VarAdminMFAFreshSeconds: strconv.Itoa(v)}))
		if err != nil {
			t.Fatal(err)
		}
		if err := build(got.AdminMFAFresh); err != nil {
			t.Errorf("the Service refused the dial's value of %d seconds: %v", v, err)
		}
	}
	// the control: one second beyond either edge is refused by the Service as well, so the check above can fail
	if build(time.Duration(config.MinAdminMFAFreshSeconds-1)*time.Second) == nil || build(time.Duration(config.MaxAdminMFAFreshSeconds+1)*time.Second) == nil {
		t.Error("the Service accepted a window beyond the dial's bounds: the control cannot fail")
	}
}

// The dial has a consumer: its value is the window the break-glass judges a verification by. The same request, a code entered 100 seconds ago, is served under 120 and refused under 90.
func TestAdminMFAFreshDial_TheValueIsTheWindowOfTheService(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	serve := func(value string) error {
		cfg, err := config.Load(lockEnv(map[string]string{config.VarAdminMFAFreshSeconds: value}))
		if err != nil {
			t.Fatal(err)
		}
		svc, err := breakglass.New(breakglass.Config{Module: noModule{}, Audit: noAudit{}, MFAFresh: cfg.AdminMFAFresh, Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		if svc.MFAFresh() != time.Duration(mustAtoi(t, value))*time.Second {
			t.Fatalf("the Service's window is %v, the dial said %s seconds", svc.MFAFresh(), value)
		}
		// an empty reason makes the request stop at the gate after the freshness one, so a fresh code is "reason_required" and a stale one "stale"
		_, err = svc.Reveal(context.Background(), breakglass.Request{AdminID: "a", AccountID: "x", Confirm: "x", Reason: "", TOTPAt: now.Add(-100 * time.Second)})
		return err
	}
	if err := serve("120"); !errors.Is(err, admin.ErrReasonRequired) {
		t.Errorf("under 120 seconds a code 100 seconds old passed the freshness gate: got %v, want the next gate's refusal (reason_required)", err)
	}
	if err := serve("90"); !errors.Is(err, breakglass.ErrMFAStale) {
		t.Errorf("under 90 seconds a code 100 seconds old is stale: got %v", err)
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

type noModule struct{}

func (noModule) Account(context.Context, string) (breakglass.Account, error) {
	return breakglass.Account{}, errors.New("not called")
}

func (noModule) Reveal(context.Context, string, breakglass.RevealIn) (*breakglass.Revealed, error) {
	return nil, errors.New("not called")
}

type noAudit struct{}

func (noAudit) AuditBreakGlass(context.Context, string, admin.BreakGlassAudit) error {
	return errors.New("not called")
}

// A dial the owner reads says what it does, what its range is and where it is consumed.
func TestAdminMFAFreshDial_TheMeaningSaysWhatTheOwnerMustKnow(t *testing.T) {
	seen := 0
	for _, v := range config.Vars() {
		if v.Name != config.VarAdminMFAFreshSeconds {
			continue
		}
		seen++
		if v.Secret || v.Required || v.Default != "120" {
			t.Errorf("%s is declared secret or required or with another default: %+v", v.Name, v)
		}
		for _, f := range []string{"amr", "totp", "mfa_stale", "/session/mfa/verify", "30 to 600", "Consumed by", "breakglass.Config.MFAFresh", "own fresh code", "POST /v1/admin/m3/break-glass"} {
			if !strings.Contains(v.Doc, f) {
				t.Errorf("the Meaning of %s does not mention %q", v.Name, f)
			}
		}
	}
	if seen != 1 {
		t.Fatalf("found %d declarations of %s in Vars(), want 1", seen, config.VarAdminMFAFreshSeconds)
	}
}
