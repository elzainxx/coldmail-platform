package app

import (
	"reflect"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/jobengine"
)

// PLATFORM_CANCEL_TARGET_SECONDS (Phase 8 chunk A1) has its consumer here: the engine's CancelTarget. The dial's own range is internal/config's test; what the engine does with it is internal/jobengine's.

func TestEngineConfig_TheCancelTargetReachesTheEngine_AndChangesNothingElse(t *testing.T) {
	def := engineConfig(loadEngineCfg(t, nil))
	engineOwn := jobengine.DefaultCancelTarget
	if def.CancelTarget != engineOwn || engineOwn != time.Minute {
		t.Fatalf("the default cancel target reached the engine as %s, want a minute, the engine's own default %s", def.CancelTarget, engineOwn)
	}
	alt := engineConfig(loadEngineCfg(t, map[string]string{config.VarCancelTargetSeconds: "45"}))
	want := def
	want.CancelTarget = 45 * time.Second
	if !reflect.DeepEqual(alt, want) {
		t.Errorf("the dial reached the engine as\n  %+v\nwant only the cancel target changed (\n  %+v)", alt, want)
	}
	// the control: a dial that is not the cancel target does not move it
	other := engineConfig(loadEngineCfg(t, map[string]string{config.VarJobBackoffCapSec: "90"}))
	if other.CancelTarget != def.CancelTarget {
		t.Errorf("the backoff cap moved the cancel target to %s", other.CancelTarget)
	}
}
