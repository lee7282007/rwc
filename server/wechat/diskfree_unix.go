//go:build !windows

package wechat

import "golang.org/x/sys/unix"

// diskFree returns the bytes this user may still write on the volume that
// holds path.
func diskFree(path string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}
