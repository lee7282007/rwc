package rustdesk

import (
	"os/exec"
	"syscall"
)

// hideWindow keeps the PowerShell that asks for the UAC prompt from
// flashing a console window.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
