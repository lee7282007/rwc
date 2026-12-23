//go:build !windows

package sharedcfg

import (
	"os"
	"syscall"
)

func isRoot() bool { return os.Geteuid() == 0 }

// chownLike gives path the owner of ref. Only root can, and only root needs
// to: a node running as the user already writes the user's files.
func chownLike(path, ref string) error {
	if !isRoot() {
		return nil
	}
	st, err := os.Stat(ref)
	if err != nil {
		return err
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return os.Lchown(path, int(s.Uid), int(s.Gid))
}
