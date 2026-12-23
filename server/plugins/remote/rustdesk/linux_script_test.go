//go:build !windows

package rustdesk

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runLinuxScript runs the real setup script against stand-in homes, with the
// system commands it calls replaced. The machine sits at its login screen:
// RustDesk's own command line reaches nothing there and keeps nothing.
func runLinuxScript(t *testing.T, root, greeter string, listening bool) error {
	t.Helper()
	bin := t.TempDir()
	port := "exit 0"
	if listening {
		port = "echo 'LISTEN 0 128 *:21118 *:*'"
	}
	for name, body := range map[string]string{
		"rustdesk":  "exit 0",
		"systemctl": "exit 0",
		"sleep":     "exit 0",
		"chown":     "exit 0",
		"ss":        port,
		"loginctl":  `case "$1" in show-seat) echo c9;; show-session) echo lightdm;; esac`,
		"getent":    "echo 'lightdm:x:113:119::" + greeter + ":/bin/false'",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script, err := (&Installer{OS: "linux"}).script("", "Secret23Secret23abcd")
	if err != nil {
		t.Fatal(err)
	}
	script = strings.Replace(script, "RD="+shellQuote(Binary("linux")), "RD="+shellQuote(filepath.Join(bin, "rustdesk")), 1)
	script = strings.Replace(script, "ROOT_HOME=/root", "ROOT_HOME="+shellQuote(root), 1)
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
	out, err := cmd.CombinedOutput()
	if len(out) > 0 {
		t.Logf("script: %s", out)
	}
	return err
}

func TestLinuxSetupKeepsSettingsAtTheLoginScreen(t *testing.T) {
	root, greeter := t.TempDir(), t.TempDir()
	conf := filepath.Join(root, ".config", "rustdesk")
	if err := os.MkdirAll(conf, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(conf, "RustDesk.toml"), []byte("enc_id = 'abc'\npassword = ''\n\n[keys_confirmed]\n"), 0o600)
	os.WriteFile(filepath.Join(conf, "RustDesk2.toml"), []byte("serial = 0\n\n[options]\nav1-test = 'Y'\ndirect-server = 'N'\n"), 0o600)

	// Twice: setting up again must not write anything twice over.
	for range 2 {
		if err := runLinuxScript(t, root, greeter, true); err != nil {
			t.Fatal(err)
		}
	}
	for _, home := range []string{root, greeter} {
		d := filepath.Join(home, ".config", "rustdesk")
		id, _ := os.ReadFile(filepath.Join(d, "RustDesk.toml"))
		if strings.Count(string(id), "password = ") != 1 || !strings.HasPrefix(string(id), "password = 'Secret23Secret23abcd'\n") {
			t.Errorf("%s RustDesk.toml:\n%s", home, id)
		}
		opts, _ := os.ReadFile(filepath.Join(d, "RustDesk2.toml"))
		for _, o := range options {
			if strings.Count(string(opts), "\n"+o[0]+" = ") != 1 || !strings.Contains(string(opts), o[0]+" = '"+o[1]+"'") {
				t.Errorf("%s option %s:\n%s", home, o[0], opts)
			}
		}
		if strings.Count(string(opts), "[options]") != 1 {
			t.Errorf("%s sections:\n%s", home, opts)
		}
	}
	id, _ := os.ReadFile(filepath.Join(conf, "RustDesk.toml"))
	opts, _ := os.ReadFile(filepath.Join(conf, "RustDesk2.toml"))
	if !strings.Contains(string(id), "enc_id = 'abc'") || !strings.Contains(string(opts), "av1-test = 'Y'") {
		t.Errorf("what was there is gone:\n%s\n%s", id, opts)
	}
}

func TestLinuxSetupFailsWhenNothingListens(t *testing.T) {
	err := runLinuxScript(t, t.TempDir(), t.TempDir(), false)
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Fatalf("got %v, want exit 3: setup must not say it worked", err)
	}
}
