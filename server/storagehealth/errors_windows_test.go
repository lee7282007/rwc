//go:build windows

package storagehealth

import (
	"io/fs"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// The errnos the shared tests use, as this platform reports them.
var (
	errnoAccess  = windows.ERROR_ACCESS_DENIED
	errnoIO      = windows.ERROR_IO_DEVICE
	errnoNoSpace = windows.ERROR_DISK_FULL
)

func TestClassifyWriteErrorOnWindows(t *testing.T) {
	for _, tc := range []struct {
		errno         syscall.Errno
		state, detail string
	}{
		{windows.ERROR_NOT_READY, StateMissing, ""},
		{windows.ERROR_DEVICE_NOT_CONNECTED, StateMissing, ""},
		{windows.ERROR_DEV_NOT_EXIST, StateMissing, ""},
		{windows.ERROR_INVALID_DRIVE, StateMissing, ""},
		{windows.ERROR_WRITE_PROTECT, StateReadOnly, ""},
		{windows.ERROR_DISK_FULL, StateFull, ""},
		{windows.ERROR_HANDLE_DISK_FULL, StateFull, ""},
		{windows.ERROR_CRC, StateUnwritable, ErrIO},
		{windows.ERROR_IO_DEVICE, StateUnwritable, ErrIO},
		{windows.ERROR_ACCESS_DENIED, StateUnwritable, ErrPermission},
	} {
		err := &fs.PathError{Op: "open", Path: `E:\rwc`, Err: tc.errno}
		if st, cat := ClassifyWriteError(err); st != tc.state || cat != tc.detail {
			t.Errorf("ClassifyWriteError(%d) = %s/%s, want %s/%s", tc.errno, st, cat, tc.state, tc.detail)
		}
	}
}
