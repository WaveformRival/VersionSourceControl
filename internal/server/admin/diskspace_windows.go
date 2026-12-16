package admin

import (
	"fmt"
	"syscall"
	"unsafe"
)

var getDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// diskSpace returns the free and the total bytes of the volume of dir.
func diskSpace(dir string) (free, total int64, err error) {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, fmt.Errorf("path %q: %w", dir, err)
	}
	var avail, tot, totalFree uint64
	//nolint:gosec // the arguments of a Win32 call: pointers to local variables that live through the call
	r, _, callErr := getDiskFreeSpaceEx.Call(uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&tot)), uintptr(unsafe.Pointer(&totalFree)))
	if r == 0 {
		return 0, 0, fmt.Errorf("GetDiskFreeSpaceEx %q: %w", dir, callErr)
	}
	return int64(avail), int64(tot), nil //nolint:gosec // a disk is far below 8 EiB
}
