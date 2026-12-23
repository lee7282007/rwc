//go:build !windows

package rustdesk

import "os/exec"

func hideWindow(*exec.Cmd) {}
