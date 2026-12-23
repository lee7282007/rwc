package rustdesk

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withPackage stands in a release file of the test's own for name.
func withPackage(t *testing.T, name string, content []byte) {
	t.Helper()
	old := packages
	packages = map[string]pkg{"test/arch": {name, sum(content)}}
	t.Cleanup(func() { packages = old })
}

func sum(b []byte) string { return sha256Hex(b) }

func TestSetupFetchesFromAnotherHostAndRunsOneScript(t *testing.T) {
	content := []byte("rustdesk installer")
	withPackage(t, "rustdesk-test.deb", content)
	dir := t.TempDir()
	var scripts []string
	in := &Installer{
		Dir: dir, OS: "linux", Arch: "arch",
		Fetch: func(ctx context.Context, name string) (io.ReadCloser, error) {
			if name != "rustdesk-test.deb" {
				t.Fatalf("fetched %q", name)
			}
			return io.NopCloser(bytes.NewReader(content)), nil
		},
		Run: func(ctx context.Context, script string) error {
			scripts = append(scripts, script)
			return nil
		},
	}
	packages["linux/arch"] = packages["test/arch"]
	if err := in.Setup(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if len(scripts) != 1 {
		t.Fatalf("ran %d scripts, want one: one administrator prompt", len(scripts))
	}
	s := scripts[0]
	pw := in.Password()
	if !strings.Contains(s, "PW='"+pw+"'") {
		t.Errorf("script does not carry the password:\n%s", s)
	}
	for _, want := range []string{
		"apt-get install -y '" + filepath.Join(dir, "packages", "rustdesk-test.deb") + "'",
		"systemctl stop rustdesk",
		"KEYS='direct-server whitelist ",
		"systemctl start rustdesk",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
	if len(pw) < 16 {
		t.Fatalf("password %q", pw)
	}
	fi, err := os.Stat(filepath.Join(dir, "serve.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("serve.json: %v %v", fi, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "packages", "rustdesk-test.deb")); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("package kept: %q %v", got, err)
	}
	if in.PackagePath("rustdesk-test.deb") == "" {
		t.Fatal("a host that has the package should hand it out")
	}
}

func TestSetupKeepsThePasswordAcrossRuns(t *testing.T) {
	dir := t.TempDir()
	in := &Installer{Dir: dir, OS: "linux", Arch: "arch", Run: func(context.Context, string) error { return nil }}
	// Nothing installed and no package for this system.
	if err := in.Setup(context.Background(), true); !errors.Is(err, ErrNoPackage) {
		t.Fatalf("got %v, want ErrNoPackage", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "serve.json"), []byte(`{"password":"keepme"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := in.script("", in.Password())
	if err != nil || !strings.Contains(s, "PW='keepme'") || strings.Contains(s, "apt-get") {
		t.Fatalf("%v\n%s", err, s)
	}
}

func TestSetupRefusesAFileThatDoesNotMatchItsHash(t *testing.T) {
	withPackage(t, "rustdesk-test.deb", []byte("the real one"))
	packages["linux/arch"] = packages["test/arch"]
	dir := t.TempDir()
	ran := false
	in := &Installer{
		Dir: dir, OS: "linux", Arch: "arch",
		Fetch: func(context.Context, string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("something else")), nil
		},
		Run: func(context.Context, string) error { ran = true; return nil },
	}
	old := releaseBase
	releaseBase = "http://127.0.0.1:1/" // GitHub is not there either
	t.Cleanup(func() { releaseBase = old })
	err := in.Setup(context.Background(), false)
	if err == nil || ran || !strings.Contains(err.Error(), "校验") {
		t.Fatalf("got %v (ran %v), want a refused file and nothing run", err, ran)
	}
	if _, err := os.Stat(filepath.Join(dir, "packages", "rustdesk-test.deb")); err == nil {
		t.Fatal("a bad file was kept")
	}
	if in.PackagePath("rustdesk-test.deb") != "" || in.PackagePath("../serve.json") != "" {
		t.Fatal("handed out what it should not")
	}
}

func TestWindowsScriptInstallsAndSetsUpInOneGo(t *testing.T) {
	in := &Installer{OS: "windows", Dir: t.TempDir()}
	src := `C:\Users\x\rwc\RWCDesk\RWCDesk.exe`
	s, err := in.script(src, "pw123")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`\RWCDesk\RWCDesk.exe"`,
		`if not exist "%RD%" "` + src + `" --silent-install`,
		`"%RD%" --password pw123 > "%~dp0check.txt"`,
		`findstr /c:"Done!" "%~dp0check.txt" >nul && goto served`,
		"exit /b 3",
		"\r\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
	// The settings are built in, and a RustDesk of the owner's own stays.
	if strings.Contains(s, "--option") || strings.Contains(s, "--uninstall") {
		t.Errorf("script sets options or uninstalls RustDesk:\n%s", s)
	}
	if strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\n") {
		t.Errorf("a line does not end in CRLF:\n%q", s)
	}
	// Looking at other hosts needs no set-up.
	s, _ = in.script(src, "")
	if strings.Contains(s, "--password") {
		t.Fatalf("an install alone set a password:\n%s", s)
	}
}

// The RustDesk an earlier rwc installed goes before RWCDesk
// comes: rwc still has the installer it used.
func TestWindowsScriptRetiresTheRustDeskRWCInstalled(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "packages"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "packages", oldWindowsPackage), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := (&Installer{OS: "windows", Dir: dir}).script(`C:\x\RWCDesk.exe`, "")
	if err != nil {
		t.Fatal(err)
	}
	un, inst := strings.Index(s, `"%OLD%" --uninstall`), strings.Index(s, "--silent-install")
	if un < 0 || inst < un || !strings.Contains(s, `set "OLD=%ProgramFiles%\RustDesk\RustDesk.exe"`) {
		t.Fatalf("RustDesk is not uninstalled first:\n%s", s)
	}
}

func TestRWCCarriesTheProgramOnMacAndWindows(t *testing.T) {
	root := t.TempDir()
	mac := filepath.Join(root, "Contents", "Helpers", "RWCDesk.app")
	win := filepath.Join(root, "RWCDesk", "RWCDesk.exe")
	for _, f := range []string{filepath.Join(mac, "Contents", "MacOS", "RWCDesk"), win} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ dir, goos, want string }{
		{filepath.Join(root, "Contents", "MacOS"), "darwin", mac},
		{root, "windows", win},
		{root, "linux", ""},
		{t.TempDir(), "windows", ""},
	} {
		if got := bundledIn(c.dir, c.goos); got != c.want {
			t.Errorf("%s in %s: %q, want %q", c.goos, c.dir, got, c.want)
		}
	}
	if Package("windows", "amd64") != "" {
		t.Error("Windows still has a RustDesk release file")
	}
}

func TestMacScriptCopiesTheAppAndInstallsTheService(t *testing.T) {
	in := &Installer{OS: "darwin"}
	s, err := in.script("/Applications/rwc.app/Contents/Helpers/RWCDesk.app", "pw123")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"APP=/Applications/RWCDesk.app",
		`RD="$APP/Contents/MacOS/RWCDesk"`,
		`ditto '/Applications/rwc.app/Contents/Helpers/RWCDesk.app' "$APP"`,
		`chown -R root:wheel "$APP"`,
		`chflags hidden "$APP"`,
		`P="$H/Library/Preferences/com.carriez.RWCDesk"`,
		`chown -R "$U":staff "$P"`,
		"<string>com.carriez.RWCDesk_service</string>",
		"<string>com.rwc.desk</string>",
		"<string>/Applications/RWCDesk.app/Contents/MacOS/service</string>",
		"<string>/Applications/RWCDesk.app/Contents/MacOS/RWCDesk</string>",
		"<string>--server</string>",
		`launchctl bootstrap system "$D"`,
		`launchctl bootstrap gui/$UIDN "$A"`,
		"until rd --password pw123 2>/dev/null | grep -q 'Done!'; do",
		"lsof -nP -iTCP:21118 -sTCP:LISTEN",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
	// It asks for the password itself, which a root script cannot answer.
	if strings.Contains(s, "--install-service") {
		t.Errorf("script uses --install-service:\n%s", s)
	}
	// Both launch items come back after any exit: System Settings quits the
	// agent cleanly when it is granted Screen Recording.
	if n := strings.Count(s, "<key>KeepAlive</key>\n\t<true/>"); n != 2 || strings.Contains(s, "SuccessfulExit") {
		t.Errorf("%d launch items always restart, want 2:\n%s", n, s)
	}
	// The settings are built into RWCDesk.
	if strings.Contains(s, "--option") {
		t.Errorf("script sets options:\n%s", s)
	}
}

// The RustDesk earlier rwc versions hid in /Applications gives way
// before RWCDesk starts: both take connections on port 21118. Only
// that hidden one: a RustDesk the owner installed is left alone.
func TestMacScriptRetiresTheOldRustDeskFirst(t *testing.T) {
	in := &Installer{OS: "darwin"}
	s, err := in.script("/x/RWCDesk.app", "pw123")
	if err != nil {
		t.Fatal(err)
	}
	rest := s
	for _, want := range []string{
		`if [ -d "$OLD" ] && ls -ldO "$OLD" | grep -q hidden; then`,
		"launchctl bootout system/com.carriez.RustDesk_service",
		"rm -f /Library/LaunchDaemons/com.carriez.RustDesk_service.plist /Library/LaunchAgents/com.carriez.RustDesk_server.plist",
		"pkill -x RustDesk",
		`rm -rf "$OLD"`,
		"APP=/Applications/RWCDesk.app",
		`launchctl bootstrap system "$D"`,
	} {
		i := strings.Index(rest, want)
		if i < 0 {
			t.Fatalf("script lacks %q, or has it out of order:\n%s", want, s)
		}
		rest = rest[i+len(want):]
	}
}

func TestMacInstallsTheAppRWCCarries(t *testing.T) {
	in := &Installer{OS: "darwin", Arch: "arm64", Bundled: "/Applications/rwc.app/Contents/Helpers/RWCDesk.app",
		Fetch: func(context.Context, string) (io.ReadCloser, error) {
			t.Fatal("fetched a release file although rwc carries RWCDesk")
			return nil, nil
		}}
	src, err := in.source(context.Background())
	if err != nil || src != in.Bundled {
		t.Fatalf("source = %q, %v", src, err)
	}
	s, _ := in.script(src, "")
	if !strings.Contains(s, `ditto '/Applications/rwc.app/Contents/Helpers/RWCDesk.app' "$APP"`) ||
		strings.Contains(s, "hdiutil") || strings.Contains(s, "--option") {
		t.Fatalf("script:\n%s", s)
	}
}

// A Mac takes RWCDesk from rwc.app only: there is no release
// file of it to download.
func TestAMacWithoutTheBundledAppHasNothingToInstall(t *testing.T) {
	in := &Installer{OS: "darwin", Arch: "arm64", Dir: t.TempDir(),
		Fetch: func(context.Context, string) (io.ReadCloser, error) {
			t.Fatal("fetched a release file for a Mac")
			return nil, nil
		}}
	if _, err := in.source(context.Background()); !errors.Is(err, ErrNoPackage) {
		t.Fatalf("source: %v", err)
	}
	if Package("darwin", "arm64") != "" || Package("darwin", "amd64") != "" {
		t.Fatal("a Mac still has a RustDesk release file")
	}
}

// A Mac where RustDesk's "stop service" was once chosen keeps the daemon
// disabled and the flag in its settings: bootstrap fails and nothing
// listens (2026-12-04).
func TestMacScriptRevivesAStoppedService(t *testing.T) {
	in := &Installer{OS: "darwin"}
	s, err := in.script("", "pw123")
	if err != nil {
		t.Fatal(err)
	}
	// In this order: the services are down before their settings are
	// edited, and enabled before they are started.
	rest := s
	for _, want := range []string{
		`cp -f "$P"/RWCDesk*.toml "$R"/`,
		"launchctl bootout gui/$UIDN/com.carriez.RWCDesk_server",
		"pkill -x RWCDesk",
		`for f in "$P/RWCDesk2.toml" "$R/RWCDesk2.toml"; do`,
		`sed -i '' '/^stop-service[ =]/d' "$f"`,
		"launchctl enable system/com.carriez.RWCDesk_service",
		"launchctl enable gui/$UIDN/com.carriez.RWCDesk_server",
		`launchctl bootstrap system "$D"`,
		`launchctl bootstrap gui/$UIDN "$A"`,
	} {
		i := strings.Index(rest, want)
		if i < 0 {
			t.Fatalf("script lacks %q, or has it out of order:\n%s", want, s)
		}
		rest = rest[i+len(want):]
	}
}

// The Mac build bundles RWCDesk.app, built from rwc's fork.
func TestTheMacBuildBundlesRWCDesk(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "app", "macos", "fetch_rwc_desk.sh"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, "V="+Version+"\n") || !strings.Contains(s, App+".app") {
		t.Errorf("fetch_rwc_desk.sh is not for %s %s:\n%s", App, Version, s)
	}
}

func TestErrorsFromTheScript(t *testing.T) {
	if err := osascriptError("0:120: execution error: User canceled. (-128)\n"); !errors.Is(err, ErrDeclined) {
		t.Fatalf("cancel: %v", err)
	}
	if err := osascriptError("0:120: execution error:  (3)"); !errors.Is(err, ErrConfigFail) {
		t.Fatalf("exit 3: %v", err)
	}
	if err := ScriptError(2); !errors.Is(err, ErrInstallFail) {
		t.Fatalf("exit 2: %v", err)
	}
}

func TestEveryPinnedPackageHasAHash(t *testing.T) {
	for k, p := range packages {
		if len(p.SHA256) != 64 || !strings.Contains(p.Name, Version) {
			t.Errorf("%s: %+v", k, p)
		}
	}
}
