package watch

import (
	"errors"
	"math"
)

// ErrDiskUnsupported is what ReadDisk answers on a platform that has no statfs (the build for Windows exists so the package compiles there; the service runs on Linux).
var ErrDiskUnsupported = errors.New("watch: the disk cannot be measured on this platform")

// DiskStat is what the filesystem of a path says about its space, in bytes. Free is what the superuser may still write, Avail what an ordinary user may (the two differ by the reserved blocks).
type DiskStat struct {
	Total uint64
	Free  uint64
	Avail uint64
}

// used is the space in use as `df` counts it: the total less what is free.
func (d DiskStat) used() uint64 {
	if d.Free > d.Total {
		return 0
	}
	return d.Total - d.Free
}

// avail is what a user may still write.
func (d DiskStat) avail() uint64 { return d.Avail }

// UsedPercent is the share of the filesystem in use, as `df` prints it: used over used plus what a user may still write (so a filesystem whose reserved blocks are all that is left reads 100). 0 for a filesystem
// that reports no space.
func (d DiskStat) UsedPercent() float64 {
	u, a := d.used(), d.avail()
	if u+a == 0 {
		return 0
	}
	return float64(u) * 100 / float64(u+a)
}

// DiskReader reads the DiskStat of the filesystem a path is on. ReadDisk is the real one; a test supplies a fake.
type DiskReader func(path string) (DiskStat, error)

func roundPercent(p float64) float64 { return math.Round(p*10) / 10 }
