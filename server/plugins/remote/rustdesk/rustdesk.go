// Package rustdesk puts RustDesk on a computer for 远程桌面. rwc
// carries no picture of its own: RustDesk does, the way ToDesk would, and
// only over 主机互联. A computer the other hosts may look at has RustDesk
// take connections from 127.0.0.1 alone, which is where 主机互联 delivers
// them, with a password rwc makes and hands only to the account's
// own hosts. RustDesk's public servers are never used.
package rustdesk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// App is rwc's own build of RustDesk, 任我存远程桌面: the same
// program renamed, with rwc's settings built in and the screens that
// could undo them hidden. Macs and Windows get it with rwc itself;
// Linux still installs RustDesk's release files.
const App = "RWCDesk"

const (
	Version = "1.5.3"
	// Port is RustDesk's direct access port.
	Port = 21118
)

type pkg struct{ Name, SHA256 string }

// packages are the release files rwc installs, pinned by hash.
var packages = map[string]pkg{
	"linux/arm64": {"rustdesk-1.5.3-aarch64.deb", "fa85e8d3ccd45e2e303c2d1359af5dc51aa93d880e39ba47c9b04bfabd82ae19"},
	"linux/amd64": {"rustdesk-1.5.3-x86_64.deb", "81096d2f65fd43352540c351bca15bb0712a2a6f9efa4c95e9fff25cb97b3b81"},
}

// Package names the release file for a system, "" when there is none.
func Package(goos, arch string) string {
	return packages[goos+"/"+arch].Name
}

// KnownPackage reports whether name is one of the pinned release files,
// the only files a host hands out to the others.
func KnownPackage(name string) bool {
	for _, p := range packages {
		if p.Name == name {
			return true
		}
	}
	return false
}

func packageHash(name string) string {
	for _, p := range packages {
		if p.Name == name {
			return p.SHA256
		}
	}
	return ""
}

// releaseBase is where GitHub serves the release files.
var releaseBase = "https://github.com/rustdesk/rustdesk/releases/download/"

// ReleaseURL is where GitHub serves a release file.
func ReleaseURL(name string) string {
	return releaseBase + Version + "/" + name
}

// Binary is where RustDesk is once installed.
func Binary(goos string) string {
	switch goos {
	case "windows":
		dir := os.Getenv("ProgramFiles")
		if dir == "" {
			dir = `C:\Program Files`
		}
		return dir + `\` + App + `\` + App + `.exe`
	case "darwin":
		return "/Applications/" + App + ".app/Contents/MacOS/" + App
	}
	return "/usr/bin/rustdesk"
}

// options make RustDesk take connections only through 主机互联. Its
// direct access port listens on every address; the whitelist turns away
// all but 127.0.0.1, which is where 主机互联 hands them over.
var options = [][2]string{
	{"direct-server", "Y"},
	{"whitelist", "127.0.0.1,::1,::ffff:127.0.0.1"},
	{"verification-method", "use-permanent-password"},
	{"approve-mode", "password"},
	{"custom-rendezvous-server", "127.0.0.1"},
	{"relay-server", "127.0.0.1"},
	{"enable-lan-discovery", "N"},
}

var (
	ErrDeclined    = errors.New("没有允许：系统的授权框点了取消")
	ErrNoPackage   = errors.New("这种系统还没有 RustDesk 安装包")
	ErrNeedsRoot   = errors.New("要用 root 运行：sudo rwc-server mesh desktop setup")
	ErrInstallFail = errors.New("RustDesk 没装上")
	ErrConfigFail  = errors.New("RustDesk 装好了，但设置没写进去：等它启动后再试一次")
)

// Status is RustDesk on this computer.
type Status struct {
	Version   string `json:"version"`   // what rwc installs
	Installed bool   `json:"installed"` // RustDesk is on this computer
	Path      string `json:"path"`
	Serving   bool   `json:"serving"`   // set up for the other hosts to connect
	Listening bool   `json:"listening"` // its direct access port answers
	// Permissions is what the owner still has to allow by hand on this
	// system (the screen and the keyboard on a Mac); "" elsewhere.
	Permissions string `json:"permissions,omitempty"`
}

// Installer installs and sets up RustDesk on this computer.
type Installer struct {
	Dir      string // packages, and the password once set up
	OS, Arch string
	// Fetch gets a release file from the account's other hosts, which
	// is quicker than GitHub where GitHub is slow. Optional.
	Fetch func(ctx context.Context, name string) (io.ReadCloser, error)
	// Bundled is a RustDesk.app this computer already has, copied into
	// place instead of downloading: the one rwc.app carries on a
	// Mac (see BundledApp). Optional.
	Bundled string
	// Run runs a script with administrator rights: a UAC prompt on
	// Windows, the password box on a Mac, nothing as root on Linux.
	Run  func(ctx context.Context, script string) error
	Logf func(string, ...any)
}

type served struct {
	Password string `json:"password"`
	Version  string `json:"version"`
}

func (in *Installer) servedPath() string { return filepath.Join(in.Dir, "serve.json") }

func (in *Installer) loadServed() served {
	var s served
	if b, err := os.ReadFile(in.servedPath()); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// Password is what the other hosts connect with, "" until Setup with
// serve has run here.
func (in *Installer) Password() string { return in.loadServed().Password }

// Status looks at RustDesk on this computer.
func (in *Installer) Status() Status {
	bin := Binary(in.OS)
	st := Status{Version: Version, Path: bin}
	if _, err := os.Stat(bin); err == nil {
		st.Installed = true
	}
	st.Serving = st.Installed && in.Password() != ""
	if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(Port)), 500*time.Millisecond); err == nil {
		c.Close()
		st.Listening = true
	}
	if in.OS == "darwin" && st.Serving {
		st.Permissions = "在「系统设置 › 隐私与安全性」里，给「任我存远程桌面」打开「录屏与系统录音」和「辅助功能」"
	}
	return st
}

// Setup installs RustDesk if it is not here yet. With serve it also lets
// the account's other hosts connect, through 主机互联 only. Everything
// that needs administrator rights runs in one script, so the owner is
// asked once.
func (in *Installer) Setup(ctx context.Context, serve bool) error {
	st := in.Status()
	if st.Installed && (!serve || st.Serving && st.Listening) {
		return nil
	}
	var pkgPath string
	if !st.Installed {
		p, err := in.source(ctx)
		if err != nil {
			return err
		}
		pkgPath = p
	}
	password := ""
	if serve {
		password = in.Password()
		if password == "" {
			password = newPassword()
		}
	}
	script, err := in.script(pkgPath, password)
	if err != nil {
		return err
	}
	if err := in.Run(ctx, script); err != nil {
		return err
	}
	if !serve {
		return nil
	}
	if err := os.MkdirAll(in.Dir, 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(served{Password: password, Version: Version})
	return os.WriteFile(in.servedPath(), b, 0o600)
}

// source is what RustDesk is installed from: the app rwc carries
// when there is one, else the release file.
func (in *Installer) source(ctx context.Context) (string, error) {
	if in.Bundled != "" {
		return in.Bundled, nil
	}
	return in.obtain(ctx)
}

// BundledApp is the 任我存远程桌面 that rwc carries: on a Mac
// RWCDesk.app in rwc.app's Contents/Helpers, on Windows
// RWCDesk\RWCDesk.exe next to the node. "" elsewhere, or when
// the node does not run from the app.
func BundledApp(goos string) string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if e, err := filepath.EvalSymlinks(exe); err == nil {
		exe = e
	}
	return bundledIn(filepath.Dir(exe), goos)
}

// bundledIn is BundledApp for a node in dir.
func bundledIn(dir, goos string) string {
	var app, bin string
	switch goos {
	case "darwin":
		app = filepath.Join(dir, "..", "Helpers", App+".app")
		bin = filepath.Join(app, "Contents", "MacOS", App)
	case "windows":
		app = filepath.Join(dir, App, App+".exe")
		bin = app
	default:
		return ""
	}
	if _, err := os.Stat(bin); err != nil {
		return ""
	}
	return app
}

// script is what Setup runs with administrator rights: install from
// pkgPath when it is not "" (a release file, or on a Mac the app
// rwc carries), then with a password set RustDesk up for the other
// hosts.
func (in *Installer) script(pkgPath, password string) (string, error) {
	bin := Binary(in.OS)
	var b strings.Builder
	switch in.OS {
	case "windows":
		b.WriteString("@echo off\r\nsetlocal\r\n")
		fmt.Fprintf(&b, "set \"RD=%s\"\r\n", bin)
		if in.retireRustDesk() {
			b.WriteString(windowsRetireRustDesk)
		}
		if pkgPath != "" {
			fmt.Fprintf(&b, "if not exist \"%%RD%%\" \"%s\" --silent-install\r\n", pkgPath)
		}
		// The installer returns before the files are all in place.
		b.WriteString("set /a n=0\r\n:installed\r\nif exist \"%RD%\" goto done_install\r\n" +
			"set /a n+=1\r\nif %n% geq 90 exit /b 2\r\nping -n 2 127.0.0.1 >nul\r\ngoto installed\r\n:done_install\r\n")
		if password != "" {
			// The settings are built in. The password goes to the
			// service, which needs a moment after the install to start:
			// until then the program does not say "Done!".
			fmt.Fprintf(&b, "set /a n=0\r\n:service\r\n\"%%RD%%\" --password %s > \"%%~dp0check.txt\" 2>nul\r\n"+
				"findstr /c:\"Done!\" \"%%~dp0check.txt\" >nul && goto served\r\n"+
				"set /a n+=1\r\nif %%n%% geq 40 exit /b 3\r\nping -n 3 127.0.0.1 >nul\r\ngoto service\r\n:served\r\n", password)
		}
		b.WriteString("exit /b 0\r\n")
	case "darwin":
		return macScript(pkgPath, password), nil
	case "linux":
		b.WriteString("#!/bin/sh\n")
		fmt.Fprintf(&b, "RD=%s\n", shellQuote(bin))
		if pkgPath != "" {
			fmt.Fprintf(&b, "if [ ! -x \"$RD\" ]; then\n"+
				"  DEBIAN_FRONTEND=noninteractive apt-get install -y %s >/dev/null || exit 2\n"+
				"fi\n", shellQuote(pkgPath))
		}
		b.WriteString("[ -x \"$RD\" ] || exit 2\n")
		if password != "" {
			b.WriteString(linuxServe(password))
		}
		b.WriteString("exit 0\n")
	default:
		return "", ErrNoPackage
	}
	return b.String(), nil
}

// oldWindowsPackage is the RustDesk installer earlier rwc versions
// fetched on Windows. Finding it in Dir means rwc installed RustDesk
// here, not the owner.
const oldWindowsPackage = "rustdesk-1.5.3-x86_64.exe"

func (in *Installer) retireRustDesk() bool {
	_, err := os.Stat(filepath.Join(in.Dir, "packages", oldWindowsPackage))
	return err == nil
}

// windowsRetireRustDesk uninstalls the RustDesk rwc installed before
// it had its own build: the two would take connections on the same port.
const windowsRetireRustDesk = "set \"OLD=%ProgramFiles%\\RustDesk\\RustDesk.exe\"\r\n" +
	"if not exist \"%OLD%\" goto retired\r\n" +
	"\"%OLD%\" --uninstall\r\nset /a n=0\r\n:retiring\r\n" +
	"if not exist \"%OLD%\" goto retired\r\nset /a n+=1\r\nif %n% geq 30 goto retired\r\n" +
	"ping -n 2 127.0.0.1 >nul\r\ngoto retiring\r\n:retired\r\n"

// linuxServe is the Linux script's part that lets other hosts connect. It
// writes RustDesk's two files with the service stopped, not through
// RustDesk's command line: on a computer at its login screen the running
// server belongs to the display manager's account, root's command line
// does not reach it, and it drops settings and password without a word
// (2026-12-04). The files go to root and to whoever holds the screen.
func linuxServe(password string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "PW=%s\nROOT_HOME=/root\n", shellQuote(password))
	var keys, lines []string
	for _, o := range options {
		keys = append(keys, o[0])
		lines = append(lines, o[0]+" = '"+o[1]+"'")
	}
	fmt.Fprintf(&b, "KEYS=%s\nLINES=%s\n", shellQuote(strings.Join(keys, " ")), shellQuote(strings.Join(lines, "\n")))
	b.WriteString(linuxServeScript)
	fmt.Fprintf(&b, "n=0\nuntil ss -ltn 2>/dev/null | grep -q ':%d '; do\n"+
		"  n=$((n+1)); [ $n -ge 40 ] && exit 3; sleep 3\ndone\n", Port)
	return b.String()
}

const linuxServeScript = `umask 077
# configure HOME [OWNER]
configure() {
  d="$1/.config/rustdesk"
  made=""
  [ -d "$1/.config" ] || made="$1/.config"
  mkdir -p "$d" || return 1
  f="$d/RustDesk.toml"
  [ -f "$f" ] || : > "$f"
  { printf "password = '%s'\n" "$PW"; grep -v '^password = ' "$f"; } > "$f.new"
  mv "$f.new" "$f" || return 1
  f="$d/RustDesk2.toml"
  [ -f "$f" ] || : > "$f"
  PB_KEYS="$KEYS" PB_LINES="$LINES" awk '
    BEGIN { n = split(ENVIRON["PB_KEYS"], k, " "); for (i = 1; i <= n; i++) ours[k[i]] = 1 }
    /^\[/ { inopt = ($0 == "[options]"); print; if (inopt) { print ENVIRON["PB_LINES"]; done = 1 }; next }
    inopt { split($0, kv, " "); if (kv[1] in ours) next }
    { print }
    END { if (!done) { print "[options]"; print ENVIRON["PB_LINES"] } }
  ' "$f" > "$f.new"
  mv "$f.new" "$f" || return 1
  if [ -n "$2" ]; then
    [ -n "$made" ] && chown "$2" "$made"
    chown -R "$2" "$d"
  fi
}
systemctl enable rustdesk >/dev/null 2>&1
systemctl stop rustdesk >/dev/null 2>&1
configure "$ROOT_HOME" || exit 3
session=$(loginctl show-seat seat0 -p ActiveSession --value 2>/dev/null)
if [ -n "$session" ]; then
  user=$(loginctl show-session "$session" -p Name --value 2>/dev/null)
  if [ -n "$user" ] && [ "$user" != root ]; then
    home=$(getent passwd "$user" | cut -d: -f6)
    if [ -d "$home" ]; then configure "$home" "$user" || exit 3; fi
  fi
fi
systemctl start rustdesk >/dev/null 2>&1 || exit 3
`

// ScriptError maps a setup script's exit code to what went wrong.
func ScriptError(code int) error {
	switch code {
	case 2:
		return ErrInstallFail
	case 3:
		return ErrConfigFail
	}
	return fmt.Errorf("RustDesk 安装脚本退出码 %d", code)
}

// obtain puts the release file for this system in Dir/packages, checked
// against its pinned hash: from there if it already is, else from the
// other hosts, else from GitHub.
func (in *Installer) obtain(ctx context.Context) (string, error) {
	name := Package(in.OS, in.Arch)
	if name == "" {
		return "", ErrNoPackage
	}
	path := filepath.Join(in.Dir, "packages", name)
	if checkFile(path, name) == nil {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	var errs []string
	if in.Fetch != nil {
		r, err := in.Fetch(ctx, name)
		if err == nil {
			err = save(r, path, name)
		}
		if err == nil {
			return path, nil
		}
		errs = append(errs, "其他主机："+err.Error())
	}
	r, err := download(ctx, ReleaseURL(name))
	if err == nil {
		err = save(r, path, name)
	}
	if err == nil {
		return path, nil
	}
	errs = append(errs, "GitHub："+err.Error())
	return "", fmt.Errorf("下载不到 RustDesk 安装包（%s）", strings.Join(errs, "；"))
}

// PackagePath is a release file this host can hand to the others, ""
// when it has none.
func (in *Installer) PackagePath(name string) string {
	if !KnownPackage(name) {
		return ""
	}
	path := filepath.Join(in.Dir, "packages", name)
	if checkFile(path, name) != nil {
		return ""
	}
	return path
}

func download(ctx context.Context, url string) (io.ReadCloser, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return &cancelBody{resp.Body, cancel}, nil
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// save writes r to path, keeping it only when it matches name's hash.
func save(r io.ReadCloser, path, name string) error {
	defer r.Close()
	tmp := path + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != packageHash(name) {
		err = errors.New("文件校验不对")
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func checkFile(path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != packageHash(name) {
		return errors.New("文件校验不对")
	}
	return nil
}

// newPassword is long and plain enough to pass on any command line.
func newPassword() string {
	const chars = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 20)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		if err != nil {
			panic(err)
		}
		b[i] = chars[n.Int64()]
	}
	return string(b)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// macScript is the Mac's setup script, run as root through osascript.
//
// The program counts itself installed only at /Applications/<name>.app
// (its launch items name that path, and `--option` refuses to run from
// anywhere else), so that is where it goes, hidden from Finder: it is
// rwc's part, opened from rwc. It comes from src, the
// RWCDesk.app rwc carries. The hidden RustDesk earlier rwc
// versions put there gives way first: the two would take connections on
// the same port.
//
// RustDesk's own `--install-service` asks for the password itself, which
// a script already run as root cannot answer, so it put nothing in
// (2026-11-19). The launch items are written here the way its installer
// writes them: a daemon for the service, and an agent that takes the
// connections in the session of whoever is at the screen. Settings take
// only as root, and the service hands them to that agent.
//
// The agent is always started again, also after a clean exit, which
// RustDesk's own agent is not: granting it Screen Recording makes System
// Settings quit it and open the program as a window instead, and once that
// window is closed nothing takes connections (2026-12-21). A restarted
// agent takes over from such a window by itself.
func macScript(src, password string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n" + macRetireRustDesk)
	fmt.Fprintf(&b, "APP=/Applications/%s.app\nRD=\"$APP/Contents/MacOS/%s\"\n", App, App)
	if src != "" {
		b.WriteString("if [ ! -x \"$RD\" ]; then\n")
		fmt.Fprintf(&b, "  ditto %s \"$APP\" || exit 2\n", shellQuote(src))
		b.WriteString("  xattr -dr com.apple.quarantine \"$APP\" 2>/dev/null\nfi\n")
	}
	// Copied out of rwc, it keeps the owner the build gave it. Root
	// owns it, as anything in /Applications that runs as root should.
	b.WriteString("[ -x \"$RD\" ] || exit 2\nchown -R root:wheel \"$APP\"\nchflags hidden \"$APP\"\n")
	if password == "" {
		b.WriteString("exit 0\n")
		return b.String()
	}
	// RustDesk's names in its launch items and folders, renamed the way
	// the program renames them itself (correct_app_name in its macos.rs).
	var r strings.Builder
	r.WriteString(`# Whoever is at the screen: the agent runs in their session.
U=$(stat -f %Su /dev/console)
[ -n "$U" ] && [ "$U" != root ] || exit 3
UIDN=$(id -u "$U") || exit 3
H=$(dscl . -read "/Users/$U" NFSHomeDirectory | awk '{print $2}')
P="$H/Library/Preferences/com.carriez.RustDesk"
R=/var/root/Library/Preferences/com.carriez.RustDesk
mkdir -p "$P" "$R"
# Earlier setups wrote these as root, and the agent could not read them.
chown -R "$U":staff "$P"
[ -d "$H/Library/Logs/RustDesk" ] && chown -R "$U":staff "$H/Library/Logs/RustDesk"
D=/Library/LaunchDaemons/com.carriez.RustDesk_service.plist
A=/Library/LaunchAgents/com.carriez.RustDesk_server.plist
cat > "$D" <<'EOF'
` + macDaemon + `EOF
cat > "$A" <<'EOF'
` + macAgent + `EOF
chown root:wheel "$D" "$A"
chmod 644 "$D" "$A"
cp -f "$P"/RustDesk*.toml "$R"/ 2>/dev/null
launchctl bootout system/com.carriez.RustDesk_service 2>/dev/null
launchctl bootout gui/$UIDN/com.carriez.RustDesk_server 2>/dev/null
# "Stop service" in RustDesk leaves the daemon disabled and a flag in its
# settings. An open RustDesk would write the flag back.
pkill -x RustDesk 2>/dev/null && sleep 1
for f in "$P/RustDesk2.toml" "$R/RustDesk2.toml"; do
  [ -f "$f" ] && sed -i '' '/^stop-service[ =]/d' "$f"
done
chown -R "$U":staff "$P"
launchctl enable system/com.carriez.RustDesk_service
launchctl enable gui/$UIDN/com.carriez.RustDesk_server
launchctl bootstrap system "$D" || exit 3
launchctl bootstrap gui/$UIDN "$A" 2>/dev/null
rd() { HOME=/var/root "$RD" "$@"; }
`)
	b.WriteString(macName(r.String()))
	// The settings are built into RWCDesk. The password goes to its
	// service, which needs a moment to start: until then the program says
	// so instead of "Done!", and the password is not set.
	fmt.Fprintf(&b, "n=0\nuntil rd --password %s 2>/dev/null | grep -q 'Done!'; do\n"+
		"  n=$((n+1)); [ $n -ge 40 ] && exit 3; sleep 3\ndone\n", password)
	fmt.Fprintf(&b, "launchctl asuser $UIDN sudo -u \"$U\" HOME=\"$H\" \"$RD\" --password %s >/dev/null 2>&1\n", password)
	fmt.Fprintf(&b, "n=0\nuntil /usr/sbin/lsof -nP -iTCP:%d -sTCP:LISTEN >/dev/null 2>&1; do\n"+
		"  n=$((n+1)); [ $n -ge 40 ] && exit 3; sleep 3\ndone\nexit 0\n", Port)
	return b.String()
}

// macName renames RustDesk's names to RWCDesk's, as the program
// does for its own launch items: the bundle id first, then the name.
func macName(s string) string {
	s = strings.ReplaceAll(s, "com.carriez.rustdesk", "com.rwc.desk")
	s = strings.ReplaceAll(s, "rustdesk", strings.ToLower(App))
	return strings.ReplaceAll(s, "RustDesk", App)
}

// macRetireRustDesk stops and removes the RustDesk that rwc put in
// /Applications before it had its own build: only that one, which it
// hid from Finder, not one the owner installed themselves.
const macRetireRustDesk = `OLD=/Applications/RustDesk.app
if [ -d "$OLD" ] && ls -ldO "$OLD" | grep -q hidden; then
  launchctl bootout system/com.carriez.RustDesk_service 2>/dev/null
  CU=$(stat -f %Su /dev/console)
  [ -n "$CU" ] && [ "$CU" != root ] && launchctl bootout gui/$(id -u "$CU")/com.carriez.RustDesk_server 2>/dev/null
  rm -f /Library/LaunchDaemons/com.carriez.RustDesk_service.plist /Library/LaunchAgents/com.carriez.RustDesk_server.plist
  pkill -x RustDesk 2>/dev/null
  rm -rf "$OLD"
fi
`

// macDaemon and macAgent are RustDesk 1.5.3's own launch items, as its
// installer writes them.
const macDaemon = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>com.carriez.RustDesk_service</string>
	<key>AssociatedBundleIdentifiers</key>
	<string>com.carriez.rustdesk</string>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>1</integer>
	<key>ProgramArguments</key>
	<array>
		<string>/Applications/RustDesk.app/Contents/MacOS/service</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>WorkingDirectory</key>
	<string>/Applications/RustDesk.app/Contents/MacOS/</string>
	<key>StandardErrorPath</key>
	<string>/var/log/rustdesk_service.err</string>
	<key>StandardOutPath</key>
	<string>/var/log/rustdesk_service.out</string>
</dict>
</plist>
`

const macAgent = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>com.carriez.RustDesk_server</string>
	<key>AssociatedBundleIdentifiers</key>
	<string>com.carriez.rustdesk</string>
	<key>LimitLoadToSessionType</key>
	<array>
		<string>LoginWindow</string>
		<string>Aqua</string>
	</array>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>1</integer>
	<key>RunAtLoad</key>
	<true/>
	<key>ProgramArguments</key>
	<array>
		<string>/Applications/RustDesk.app/Contents/MacOS/RustDesk</string>
		<string>--server</string>
	</array>
	<key>WorkingDirectory</key>
	<string>/Applications/RustDesk.app/Contents/MacOS/</string>
	<key>ProcessType</key>
	<string>Interactive</string>
</dict>
</plist>
`
