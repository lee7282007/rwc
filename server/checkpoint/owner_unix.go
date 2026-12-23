//go:build !windows

package checkpoint

import (
	"os"
	"os/exec"
	"syscall"
)

// runAs has git run as owner (nil: as the node).
func runAs(cmd *exec.Cmd, owner *Owner) {
	if owner == nil || uint32(os.Getuid()) == owner.Uid {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: owner.Uid, Gid: owner.Gid, Groups: owner.Groups}
}

func lchown(p string, owner *Owner) error {
	if uint32(os.Getuid()) == owner.Uid {
		return nil
	}
	return os.Lchown(p, int(owner.Uid), int(owner.Gid))
}
