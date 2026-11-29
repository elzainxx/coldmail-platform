//go:build unix

package watch

import "testing"

// ReadDisk against the real filesystem (a unix system only: the build for Windows has no statfs, and disk_other.go says so).
func TestReadDisk_ReadsTheRealFilesystemOfADirectory(t *testing.T) {
	d, err := ReadDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if d.Total == 0 || d.Free > d.Total || d.Avail > d.Free {
		t.Fatalf("an implausible reading: %+v", d)
	}
	if p := d.UsedPercent(); p < 0 || p > 100 {
		t.Fatalf("used percent %v", p)
	}
	// the control: a path that is not there is an error, not an empty reading
	if got, err := ReadDisk(t.TempDir() + "/no/such/dir"); err == nil {
		t.Fatalf("a missing path read as %+v", got)
	}
}
