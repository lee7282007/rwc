//go:build !windows

package agents

import (
	"os"
	"syscall"
)

// chownLike gives path the owner of ref: a server's node runs as root and
// writes Claude Code's files for the account it runs as.
func chownLike(path, ref string) error {
	if os.Geteuid() != 0 {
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
