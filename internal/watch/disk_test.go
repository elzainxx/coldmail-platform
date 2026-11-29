package watch

import (
	"errors"
	"math"
	"testing"
)

func TestDiskStat_UsedPercentIsWhatDfPrints(t *testing.T) {
	for _, c := range []struct {
		d    DiskStat
		want float64
	}{
		{DiskStat{Total: 1000, Free: 500, Avail: 500}, 50},
		{DiskStat{Total: 1000, Free: 0, Avail: 0}, 0}, // all used and nothing available: used 1000 avail 0 -> 100, see below
		{DiskStat{Total: 1000, Free: 100, Avail: 50}, 94.736842},
		{DiskStat{}, 0},
		{DiskStat{Total: 100, Free: 200, Avail: 200}, 0},
	} {
		want := c.want
		if c.d.Total == 1000 && c.d.Free == 0 {
			want = 100
		}
		if got := c.d.UsedPercent(); math.Abs(got-want) > 0.001 {
			t.Errorf("%+v: %v, want %v", c.d, got, want)
		}
	}
	if roundPercent(94.736842) != 94.7 || roundPercent(85) != 85 {
		t.Error("roundPercent")
	}
}

func TestErrDiskUnsupportedIsAnErrorTheLoopKnows(t *testing.T) {
	if !errors.Is(ErrDiskUnsupported, ErrDiskUnsupported) || failureWord(ErrDiskUnsupported) != "disk_unsupported" {
		t.Error("the unsupported error has no word")
	}
}
