package checkpoint

import "os/exec"

// Windows nodes run as the owner's own account.
func runAs(*exec.Cmd, *Owner) {}

func lchown(string, *Owner) error { return nil }
