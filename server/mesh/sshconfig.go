package mesh

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	sshConfigBegin = "# >>> rwc 主机互联 >>>"
	sshConfigEnd   = "# <<< rwc 主机互联 <<<"
)

// SSHConfigBlock is what `ssh xxx.pb` needs: go through rwc, and
// check host keys against the network map's.
func SSHConfigBlock(exe, sock, knownHosts string) string {
	q := func(s string) string { return `"` + filepath.ToSlash(s) + `"` }
	return strings.Join([]string{
		sshConfigBegin,
		"# Written by rwc when you allowed it; remove these lines to undo.",
		"Host *" + Suffix + " 10.77.*.*",
		fmt.Sprintf("    ProxyCommand %s nc --sock %s %%h %%p", q(exe), q(sock)),
		fmt.Sprintf("    UserKnownHostsFile %s", q(knownHosts)),
		"    StrictHostKeyChecking yes",
		sshConfigEnd,
	}, "\n") + "\n"
}

// SSHConfigInstalled reports whether ~/.ssh/config already has our block.
func SSHConfigInstalled(home string) bool {
	data, err := os.ReadFile(filepath.Join(home, ".ssh", "config"))
	return err == nil && strings.Contains(string(data), sshConfigBegin)
}

// InstallSSHConfig puts the block at the top of ~/.ssh/config (ssh uses
// the first value it finds), replacing an earlier one. The file's other
// lines are kept as they are.
func InstallSSHConfig(home, block string) error {
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "config")
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	rest := removeBlock(string(old))
	content := block
	if strings.TrimSpace(rest) != "" {
		content += "\n" + strings.TrimLeft(rest, "\n")
	}
	if string(old) == content {
		return nil
	}
	if len(old) > 0 {
		if err := os.WriteFile(path+".rwc-backup", old, 0o600); err != nil {
			return err
		}
	}
	tmp := path + ".rwc-tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RemoveSSHConfig takes our block out again.
func RemoveSSHConfig(home string) error {
	path := filepath.Join(home, ".ssh", "config")
	old, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	rest := removeBlock(string(old))
	if rest == string(old) {
		return nil
	}
	return os.WriteFile(path, []byte(strings.TrimLeft(rest, "\n")), 0o600)
}

func removeBlock(s string) string {
	i := strings.Index(s, sshConfigBegin)
	if i < 0 {
		return s
	}
	j := strings.Index(s[i:], sshConfigEnd)
	if j < 0 {
		return s
	}
	end := i + j + len(sshConfigEnd)
	if end < len(s) && s[end] == '\n' {
		end++
	}
	return s[:i] + s[end:]
}
