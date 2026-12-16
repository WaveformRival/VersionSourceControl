//go:build !windows

package admin

import (
	"fmt"
	"syscall"
)

// diskSpace returns the free and the total bytes of the volume of dir.
func diskSpace(dir string) (free, total int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %q: %w", dir, err)
	}
	bs := uint64(st.Bsize)                                                   //nolint:gosec // a block size is positive
	return int64(uint64(st.Bavail) * bs), int64(uint64(st.Blocks) * bs), nil //nolint:gosec // a disk is far below 8 EiB
}
