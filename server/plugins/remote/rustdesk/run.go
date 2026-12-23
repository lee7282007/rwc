package rustdesk

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Elevated runs a setup script with administrator rights the way each
// system asks for them: a UAC prompt on Windows, the administrator
// password box on a Mac, and on Linux nothing, as rwc runs as root
// there or cannot do it.
func Elevated(goos string) func(ctx context.Context, script string) error {
	return func(ctx context.Context, script string) error {
		dir, err := os.MkdirTemp("", "rwc-rustdesk-")
		if err != nil {
			return err
		}
		// The script holds the password; it goes with the folder.
		defer os.RemoveAll(dir)
		name := "setup.sh"
		if goos == "windows" {
			name = "setup.cmd"
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			return err
		}
		var cmd *exec.Cmd
		switch goos {
		case "windows":
			// 1223 is Windows' "the operation was canceled by the user".
			cmd = exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command",
				`try { $p = Start-Process -FilePath $env:ComSpec -ArgumentList ('/c "' + $env:PB_SCRIPT + '"') -Verb RunAs -Wait -PassThru -WindowStyle Hidden; exit $p.ExitCode } catch { exit 1223 }`)
		case "darwin":
			cmd = exec.CommandContext(ctx, "osascript", "-e",
				`do shell script "/bin/sh " & quoted form of (system attribute "PB_SCRIPT") with prompt "rwc 要安装并设置远程桌面组件 RustDesk。" with administrator privileges`)
		default:
			if os.Geteuid() != 0 {
				return ErrNeedsRoot
			}
			cmd = exec.CommandContext(ctx, "/bin/sh", path)
		}
		cmd.Env = append(os.Environ(), "PB_SCRIPT="+path)
		hideWindow(cmd)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return err
		}
		code := ee.ExitCode()
		if goos == "darwin" {
			return osascriptError(string(out))
		}
		if goos == "windows" && code == 1223 {
			return ErrDeclined
		}
		return ScriptError(code)
	}
}

var osascriptCode = regexp.MustCompile(`\((-?\d+)\)\s*$`)

// osascriptError reads what `do shell script` failed with: -128 when
// the password box was cancelled, else the script's own exit code.
func osascriptError(out string) error {
	m := osascriptCode.FindStringSubmatch(strings.TrimSpace(out))
	if m == nil {
		return errors.New(strings.TrimSpace(out))
	}
	code, _ := strconv.Atoi(m[1])
	if code == -128 {
		return ErrDeclined
	}
	return ScriptError(code)
}
