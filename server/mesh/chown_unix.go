//go:build !windows

package mesh

import "os"

// chownTo gives path to uid:gid.
func chownTo(path string, uid, gid int) error { return os.Chown(path, uid, gid) }
