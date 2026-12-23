//go:build unix

package parentwatch

import (
	"errors"
	"os"
	"syscall"
)

// probe reports whether pid is still there.
func probe(pid int) func() bool {
	if os.Getppid() == pid {
		// The usual case: pid started this process. When it goes, the system
		// hands this process to launchd (or init), so the parent changes, and a
		// later process that happens to reuse the pid is not mistaken for it.
		return func() bool { return os.Getppid() == pid }
	}
	// pid is not the parent (it is already gone, or something sits in
	// between): ask whether any process has that pid.
	return func() bool {
		err := syscall.Kill(pid, 0)
		return err == nil || errors.Is(err, syscall.EPERM)
	}
}
