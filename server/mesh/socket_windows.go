//go:build windows

package mesh

import (
	"os"

	"golang.org/x/sys/windows"
)

// removeStaleSocket clears a socket file left by a node that did not
// shut down cleanly. On Windows an AF_UNIX socket file is a reparse
// point that DeleteFile (os.Remove) cannot open ("the file cannot be
// accessed by the system"), so it is opened as the reparse point itself
// and deleted on close.
func removeStaleSocket(path string) {
	if err := os.Remove(path); err == nil || os.IsNotExist(err) {
		return
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	h, err := windows.CreateFile(p, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if err == nil {
		_ = windows.CloseHandle(h)
	}
}
