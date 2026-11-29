package config_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/migrate"
	"github.com/coldmail-platform/platform/internal/session"
)

// The three dials of the administrators' second factor (Phase 8, A2 and A3): PLATFORM_ADMIN_SESSION_HOURS (12), PLATFORM_ADMIN_ENROL_CODE_MINUTES (30) and PLATFORM_ADMIN_ENROL_ATTEMPTS (5). What is proved here is what
// each variable may say, that its default and bounds are its consumer's own (the session service, the admin store, the migrator), and that its Meaning says what the owner must know.

func TestAdminEnrolDials_DefaultEdgesAndRefusalsAreAsDocumented(t *testing.T) {
	type dial struct {
		name   string
		read   func(config.Config) int64
		def    int64
		lo, hi int64
	}
	dials := []dial{
		{config.VarAdminSessionHours, func(c config.Config) int64 { return int64(c.AdminSessionTTL / time.Hour) }, 12, 1, 168},
		{config.VarAdminEnrolCodeMinutes, func(c config.Config) int64 { return int64(c.AdminEnrolCodeTTL / time.Minute) }, 30, 1, 1440},
		{config.VarAdminEnrolAttempts, func(c config.Config) int64 { return int64(c.AdminEnrolAttempts) }, 5, 1, 100},
	}
	for _, d := range dials {
		load := func(v *string) (config.Config, error) {
			extra := map[string]string{}
			if v != nil {
				extra[d.name] = *v
			}
			return config.Load(lockEnv(extra))
		}
		for _, c := range []struct {
			name string
			in   *string
			want int64
		}{
			{"unset", nil, d.def}, {"blank", ptr("  "), d.def}, {"the lowest", ptr(itoa(d.lo)), d.lo}, {"the highest", ptr(itoa(d.hi)), d.hi}, {"padded", ptr(" " + itoa(d.lo+1) + "\t"), d.lo + 1},
		} {
			cfg, err := load(c.in)
			if err != nil || d.read(cfg) != c.want {
				t.Errorf("%s %s: loaded %d, %v; want %d", d.name, c.name, d.read(cfg), err, c.want)
			}
		}
		for _, bad := range []string{itoa(d.lo - 1), itoa(d.hi + 1), "-1", "1.5", "1e2", "twelve-XYZ123", "0x40", "12h"} {
			_, err := load(&bad)
			var ce *config.Error
			if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != d.name {
				t.Errorf("%s=%q: Load = %v, want exactly one problem naming the variable", d.name, bad, err)
				continue
			}
			if len(bad) >= 5 && strings.Contains(err.Error(), bad) {
				t.Errorf("%s=%q: the error echoes the value: %v", d.name, bad, err)
			}
		}
	}
}

func itoa(n int64) string {
	if n < 0 {
		return "-" + itoa(-n)
	}
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// The bounds and defaults are one number in two places: the dial's and its consumer's. A value the dial accepts is never one the consumer refuses, and one beyond either edge is refused by both.
func TestAdminEnrolDials_TheBoundsAreTheirConsumersOwn(t *testing.T) {
	if config.MinAdminSessionHours != session.MinAdminSessionHours || config.MaxAdminSessionHours != session.MaxAdminSessionHours {
		t.Errorf("PLATFORM_ADMIN_SESSION_HOURS is %d to %d, the session service's %d to %d", config.MinAdminSessionHours, config.MaxAdminSessionHours, session.MinAdminSessionHours, session.MaxAdminSessionHours)
	}
	if config.MinAdminEnrolAttempts != session.MinEnrolAttempts || config.MaxAdminEnrolAttempts != session.MaxEnrolAttempts {
		t.Errorf("PLATFORM_ADMIN_ENROL_ATTEMPTS is %d to %d, the session service's %d to %d", config.MinAdminEnrolAttempts, config.MaxAdminEnrolAttempts, session.MinEnrolAttempts, session.MaxEnrolAttempts)
	}
	if time.Duration(config.MinAdminEnrolCodeMinutes)*time.Minute != admin.MinEnrolCodeTTL || time.Duration(config.MaxAdminEnrolCodeMinutes)*time.Minute != admin.MaxEnrolCodeTTL {
		t.Errorf("PLATFORM_ADMIN_ENROL_CODE_MINUTES is %d to %d, the admin store's %v to %v (and the table's 24 hours)", config.MinAdminEnrolCodeMinutes, config.MaxAdminEnrolCodeMinutes, admin.MinEnrolCodeTTL, admin.MaxEnrolCodeTTL)
	}
	if config.DefaultAdminEnrolCodeMinutes != migrate.DefaultEnrolCodeMinutes {
		t.Errorf("the platform's code life defaults to %d minutes, the migrator's to %d", config.DefaultAdminEnrolCodeMinutes, migrate.DefaultEnrolCodeMinutes)
	}
	// the migrator reads the same variable with the same bounds
	for _, v := range migrate.Vars() {
		if v.Name == migrate.EnvEnrolCodeMinutes && v.Name != config.VarAdminEnrolCodeMinutes {
			t.Errorf("the migrator reads %s, the platform %s: one variable, two names", v.Name, config.VarAdminEnrolCodeMinutes)
		}
	}
	cfg, err := config.Load(lockEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	// the defaults reach the consumers' constructors without a refusal
	if _, err := session.New(session.Config{Auth: nil}); err == nil {
		t.Fatal("control: session.New with no client was accepted")
	}
	if cfg.AdminSessionTTL != time.Duration(config.DefaultAdminSessionHours)*time.Hour || cfg.AdminEnrolAttempts != config.DefaultAdminEnrolAttempts ||
		cfg.AdminEnrolCodeTTL != time.Duration(config.DefaultAdminEnrolCodeMinutes)*time.Minute {
		t.Errorf("the defaults loaded are %v %v %d", cfg.AdminSessionTTL, cfg.AdminEnrolCodeTTL, cfg.AdminEnrolAttempts)
	}
}

// A dial the owner reads says what it does, what its range is and where it is consumed.
func TestAdminEnrolDials_TheMeaningSaysWhatTheOwnerMustKnow(t *testing.T) {
	want := map[string][]string{
		config.VarAdminSessionHours:     {"platform.admin_sessions", "Integer, 1 to 168", "session.Config.AdminSessionTTL", "15 minutes", "signed-out"},
		config.VarAdminEnrolCodeMinutes: {"128 bits", "shown once", "used once", "Integer, 1 to 1440", "adminapi.Deps.EnrolCodeTTL", "platform-migrate", "create-first-admin"},
		config.VarAdminEnrolAttempts:    {"fifteen minutes", "429 rate_limited", "Integer, 1 to 100", "session.Config.EnrolAttempts", "memory of the process", "correct code"},
	}
	seen := map[string]int{}
	for _, v := range config.Vars() {
		fs, ok := want[v.Name]
		if !ok {
			continue
		}
		seen[v.Name]++
		if v.Secret || v.Required {
			t.Errorf("%s is declared secret or required: %+v", v.Name, v)
		}
		for _, f := range fs {
			if !strings.Contains(v.Doc, f) {
				t.Errorf("the Meaning of %s does not mention %q", v.Name, f)
			}
		}
	}
	for name := range want {
		if seen[name] != 1 {
			t.Errorf("found %d declarations of %s in Vars(), want 1", seen[name], name)
		}
	}
}
