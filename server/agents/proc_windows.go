//go:build windows

package agents

import (
	"os/exec"
	"strconv"
	"syscall"
)

// configureProc keeps the tool from opening a console window.
func configureProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// runAs is for a Unix server's node running as root; Windows has none.
func runAs(*exec.Cmd, *User) {}

// killTree ends the tool and the commands it started.
func killTree(cmd *exec.Cmd) error {
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err := kill.Run(); err == nil {
		return nil
	}
	return cmd.Process.Kill()
}
