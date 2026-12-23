//go:build !windows

package storagehealth

import (
	"errors"
	"syscall"
)

func isReadOnly(err error) bool { return errors.Is(err, syscall.EROFS) }

func isNoSpace(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// isGone: macOS answers ENXIO ("Device not configured") on a yanked disk.
func isGone(err error) bool {
	return errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.ENODEV)
}

func isIO(err error) bool { return errors.Is(err, syscall.EIO) }

func isNotDir(err error) bool { return errors.Is(err, syscall.ENOTDIR) }

// isUnsupported is a Sync the file system cannot do (the probe ignores it).
func isUnsupported(err error) bool {
	return errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS)
}
