//go:build windows

package parentwatch

import (
	"errors"
	"syscall"
)

// probe reports whether pid is still there. A process handle keeps its own
// process, so a later process that reuses the pid is not mistaken for it.
func probe(pid int) func() bool {
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
			// It exists but can't be watched; never stop the node over that.
			return func() bool { return true }
		}
		return func() bool { return false }
	}
	return func() bool {
		ev, err := syscall.WaitForSingleObject(h, 0)
		return err == nil && ev == syscall.WAIT_TIMEOUT
	}
}
