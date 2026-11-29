//go:build !unix

package watch

// ReadDisk is not available here: the package builds on a platform with no statfs (Windows), and the disk alert says so in the log and raises nothing. The service runs on Linux.
func ReadDisk(string) (DiskStat, error) { return DiskStat{}, ErrDiskUnsupported }
