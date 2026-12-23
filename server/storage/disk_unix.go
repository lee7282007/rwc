//go:build !windows

package storage

import "golang.org/x/sys/unix"

// DiskUsage returns total, used, free bytes for the data directory.
func (s *Storage) DiskUsage() (total, used, free uint64, err error) {
	var stat unix.Statfs_t
	if err = unix.Statfs(s.DataDir(), &stat); err != nil {
		return
	}
	total = stat.Blocks * uint64(stat.Bsize)
	free = stat.Bavail * uint64(stat.Bsize)
	used = total - free
	return
}
