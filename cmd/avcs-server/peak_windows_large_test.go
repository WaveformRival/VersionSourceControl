//go:build large && windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

const (
	processQueryInformation = 0x0400
	processVMRead           = 0x0010
)

// processMemoryCounters is PROCESS_MEMORY_COUNTERS of psapi.h.
type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

var getProcessMemoryInfo = syscall.NewLazyDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

// peakMemory returns the peak working set of the process in bytes.
func peakMemory(pid int) (int64, error) {
	h, err := syscall.OpenProcess(processQueryInformation|processVMRead, false, uint32(pid)) //nolint:gosec // G115: a process id fits in 32 bits
	if err != nil {
		return 0, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer func() { _ = syscall.CloseHandle(h) }() // a read-only handle
	var c processMemoryCounters
	c.cb = uint32(unsafe.Sizeof(c))
	r, _, callErr := getProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.cb)) //nolint:gosec // G103: the Win32 call needs the address of the structure
	if r == 0 {
		return 0, fmt.Errorf("GetProcessMemoryInfo: %w", callErr)
	}
	return int64(c.peakWorkingSetSize), nil
}
