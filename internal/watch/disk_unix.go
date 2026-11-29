//go:build unix

package watch

import "syscall"

// ReadDisk asks the filesystem of path (statfs) how much of it is in use. The block counts and the block size have different integer types on the systems that have statfs, hence the conversions.
func ReadDisk(path string) (DiskStat, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return DiskStat{}, err
	}
	bs := uint64(st.Bsize)
	return DiskStat{Total: uint64(st.Blocks) * bs, Free: uint64(st.Bfree) * bs, Avail: uint64(st.Bavail) * bs}, nil
}
