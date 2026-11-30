//go:build unix

package diskhealth

import (
	"fmt"
	"syscall"
)

// Statfs reads the filesystem that holds path, the way df does: total and used count the blocks a regular user can
// ever use (used + avail), avail is what a non-root process can still write. It needs search permission on the
// parent directories of path but no permission on path itself, so a 0700 data directory can be measured.
func Statfs(path string) (FSStat, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return FSStat{}, err
	}
	bs := uint64(st.Bsize)
	used := (uint64(st.Blocks) - uint64(st.Bfree)) * bs
	avail := uint64(st.Bavail) * bs
	return FSStat{TotalBytes: used + avail, UsedBytes: used, AvailBytes: avail, FSID: fmt.Sprintf("%v", st.Fsid)}, nil
}
