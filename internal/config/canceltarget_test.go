package config_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/jobengine"
	"github.com/coldmail-platform/platform/internal/jobs"
)

type cancelTargetMods struct{}

func (cancelTargetMods) For(context.Context, string, string) (jobengine.Module, error) {
	return nil, errors.New("not used")
}

type cancelTargetGate struct{}

func (cancelTargetGate) Ensure(context.Context) bool { return true }

// PLATFORM_CANCEL_TARGET_SECONDS (Phase 8 chunk A1): how long a cancel may take before the engine flags the job and raises the job_cancel_slow alert. Default 60; zero, negative, fractional and
// non-numeric values are refused when the service starts, naming the variable and never echoing the value; the loaded value reaches jobengine.Config.CancelTarget (internal/app's test proves it).

func TestCancelTarget_DefaultEdgesAndRefusals(t *testing.T) {
	load := func(v *string) (config.Config, error) {
		extra := map[string]string{}
		if v != nil {
			extra[config.VarCancelTargetSeconds] = *v
		}
		return config.Load(lockEnv(extra))
	}
	for _, c := range []struct {
		name string
		in   *string
		want time.Duration
	}{
		{"unset", nil, 60 * time.Second}, {"blank", ptr("  "), 60 * time.Second}, {"the lowest", ptr("1"), time.Second}, {"the highest", ptr("3600"), time.Hour},
		{"padded with space", ptr(" 90\t"), 90 * time.Second},
	} {
		cfg, err := load(c.in)
		if err != nil || cfg.CancelTarget != c.want {
			t.Errorf("%s: loaded %v, %v; want %v", c.name, cfg.CancelTarget, err, c.want)
		}
	}
	for _, bad := range []string{"0", "-1", "-60", "3601", "1.5", "1e3", "a-minute-XYZ123", "0x10", "+5x", "60s"} {
		_, err := load(&bad)
		var ce *config.Error
		if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != config.VarCancelTargetSeconds {
			t.Errorf("%s=%q: Load = %v, want exactly one problem naming the variable", config.VarCancelTargetSeconds, bad, err)
			continue
		}
		if len(bad) >= 5 && strings.Contains(err.Error(), bad) {
			t.Errorf("%s=%q: the error echoes the value: %v", config.VarCancelTargetSeconds, bad, err)
		}
	}
}

// The default is the engine's own (one number, two places): the dial's default, the exported seconds and jobengine.DefaultCancelTarget are the same, and the highest value is one the engine accepts.
func TestCancelTarget_TheDefaultIsTheEnginesOwn(t *testing.T) {
	cfg, err := config.Load(lockEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	engineOwn, exported := jobengine.DefaultCancelTarget, time.Duration(config.DefaultCancelTargetSeconds)*time.Second
	if cfg.CancelTarget != engineOwn || engineOwn != exported {
		t.Errorf("the dial defaults to %s, the exported default is %d seconds and the engine's own is %s", cfg.CancelTarget, config.DefaultCancelTargetSeconds, engineOwn)
	}
	var def string
	for _, v := range config.Vars() {
		if v.Name == config.VarCancelTargetSeconds {
			def = v.Default
		}
	}
	if def != strconv.Itoa(config.DefaultCancelTargetSeconds) {
		t.Errorf("Vars() says the default is %q, the exported default is %d", def, config.DefaultCancelTargetSeconds)
	}
	hi, err := config.Load(lockEnv(map[string]string{config.VarCancelTargetSeconds: "3600"}))
	if err != nil {
		t.Fatal(err)
	}
	deps := jobengine.Deps{Store: new(jobs.Store), Modules: cancelTargetMods{}, Leader: cancelTargetGate{}}
	if _, err := jobengine.New(deps, jobengine.Config{CancelTarget: hi.CancelTarget}); err != nil {
		t.Errorf("the engine refused the dial's highest value: %v", err)
	}
	if _, err := jobengine.New(deps, jobengine.Config{CancelTarget: -time.Second}); err == nil {
		t.Error("the engine accepted a negative target: the dial's refusal of zero and below is not its only wall")
	}
}

// A dial the owner reads says what it does, what its range is and where it is consumed.
func cancelTargetDocMissing(doc string) []string {
	var missing []string
	for _, f := range []string{"`cancelling`", "database's clock", "`flag` job event", "`cancel_slow`", "`job_cancel_slow` alert", "at most once per this many seconds", "The job is not touched", "every sixth of this many seconds", "100000 rows",
		"1 to 3600", "Consumed by `internal/app` (`jobengine.Config.CancelTarget`)"} {
		if !strings.Contains(doc, f) {
			missing = append(missing, f)
		}
	}
	return missing
}

func TestCancelTarget_TheMeaningSaysWhatTheOwnerMustKnow(t *testing.T) {
	var doc string
	for _, v := range config.Vars() {
		if v.Name == config.VarCancelTargetSeconds {
			doc = v.Doc
			if v.Secret || v.Required {
				t.Errorf("the dial is declared secret or required: %+v", v)
			}
		}
	}
	if doc == "" {
		t.Fatal("the dial is not in Vars(): the instrument matched nothing")
	}
	if m := cancelTargetDocMissing(doc); len(m) != 0 {
		t.Errorf("the Meaning no longer says %q", m)
	}
	// the control: a Meaning with one fact taken out is reported as missing exactly that fact
	if m := cancelTargetDocMissing(strings.Replace(doc, "The job is not touched", "...", 1)); len(m) != 1 || m[0] != "The job is not touched" {
		t.Errorf("a Meaning without its statement that the job is not touched was reported as missing %q", m)
	}
}
