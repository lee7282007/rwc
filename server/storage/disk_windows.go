//go:build windows

package storage

import (
	"syscall"
	"unsafe"
)

// DiskUsage returns total, used, free bytes for the data directory.
func (s *Storage) DiskUsage() (total, used, free uint64, err error) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getDiskFreeSpaceEx := kernel32.NewProc("GetDiskFreeSpaceExW")

	dir, err := syscall.UTF16PtrFromString(s.DataDir())
	if err != nil {
		return
	}

	var freeBytesAvailable, totalBytes, totalFreeBytes uint64
	ret, _, callErr := getDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(dir)),
		uintptr(unsafe.Pointer(&freeBytesAvailable)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFreeBytes)),
	)
	if ret == 0 {
		err = callErr
		return
	}

	total = totalBytes
	free = freeBytesAvailable
	used = total - free
	return
}
