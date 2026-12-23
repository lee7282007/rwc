package agents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/mesh"
)

// Spec is one tool process to start.
type Spec struct {
	Path string
	Args []string
	Dir  string
	Env  []string // full environment; nil inherits the node's
}

// Process is a running tool.
type Process interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	Stderr() io.Reader // may be nil
	Wait() error
	Kill() error
}

// Install is where a tool lives on this computer.
type Install struct {
	Path    string
	Version string
	Env     []string
	Home    string // of the account it runs as
}

// Launcher finds and starts tools; tests replace it.
type Launcher interface {
	Find(provider string) (Install, error)
	Launch(spec Spec) (Process, error)
}

// ExecLauncher runs the real tools: as User when set, which a server's
// node running as root uses to run Claude Code as the owner's account.
type ExecLauncher struct{ User *User }

// User is an account on this computer to run the tools as.
type User struct {
	Name     string
	Uid, Gid uint32
	Groups   []uint32
	Home     string
}

// Find locates Claude Code. The desktop app starts the node from the
// Finder or Explorer, whose PATH lacks the directories npm and Homebrew
// install into, so the usual places are searched too and added to the
// tool's PATH (an npm install is a script that needs node beside it).
func (l ExecLauncher) Find(provider string) (Install, error) {
	if provider != ProviderClaude {
		return Install{}, fmt.Errorf("unknown provider %s", provider)
	}
	home, _ := os.UserHomeDir()
	base := os.Environ()
	if l.User != nil {
		home, base = l.User.Home, userEnv(base, l.User)
	}
	extra := searchDirs(home)
	path := os.Getenv("RWC_CLAUDE")
	if path == "" {
		path = lookPath(claudeNames(), extra)
	}
	if path == "" {
		path = bundledClaude(home)
	}
	if path == "" {
		return Install{}, ErrProviderMissing
	}
	env := toolEnv(base, append([]string{filepath.Dir(path)}, extra...))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := command(ctx, path, "--version")
	cmd.Env = env
	runAs(cmd, l.User)
	out, err := cmd.Output()
	if err != nil {
		return Install{}, fmt.Errorf("Claude Code 在 %s，但运行不了：%v", path, err)
	}
	version := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	return Install{Path: path, Version: version, Env: env, Home: home}, nil
}

// bundledClaude is the newest Claude Code the Claude desktop app keeps for
// itself: a computer with only the desktop app has no other.
func bundledClaude(home string) string {
	return bundledClaudeOn(runtime.GOOS, home, os.Getenv("LOCALAPPDATA"))
}

// bundledClaudeOn looks where the desktop app keeps it on goos, as
// <version>/<build>/<binary>:
//   - Linux: ~/.config/Claude/claude-code/
//   - Windows, the app from the Microsoft Store (2026-11-19):
//     %LOCALAPPDATA%\Claude-Data\claude_<publisher>\claude-code\
//
// localAppData is %LOCALAPPDATA%, home\AppData\Local when empty.
func bundledClaudeOn(goos, home, localAppData string) string {
	var pattern string
	switch goos {
	case "linux":
		pattern = filepath.Join(home, ".config", "Claude", "claude-code", "*", "*", "claude")
	case "windows":
		if localAppData == "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		pattern = filepath.Join(localAppData, "Claude-Data", "claude_*", "claude-code", "*", "*", "claude.exe")
	default:
		return ""
	}
	matches, _ := filepath.Glob(pattern)
	best, bestVer := "", ""
	for _, p := range matches {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() || (goos != "windows" && st.Mode()&0o111 == 0) {
			continue
		}
		v := filepath.Base(filepath.Dir(filepath.Dir(p)))
		if best == "" || newerVersion(v, bestVer) {
			best, bestVer = p, v
		}
	}
	return best
}

// newerVersion compares dotted versions number by number.
func newerVersion(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// userEnv is the node's environment as u would have it: u's home and name,
// none of the node's own per-user directories.
func userEnv(base []string, u *User) []string {
	out := make([]string, 0, len(base)+3)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "HOME", "USER", "LOGNAME", "MAIL", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "HOME="+u.Home, "USER="+u.Name, "LOGNAME="+u.Name)
}

func claudeNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"claude.exe", "claude.cmd"}
	}
	return []string{"claude"}
}

func searchDirs(home string) []string {
	if runtime.GOOS == "windows" {
		dirs := []string{filepath.Join(home, ".local", "bin")}
		if appData := os.Getenv("APPDATA"); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "npm"))
		}
		return dirs
	}
	return []string{
		"/opt/homebrew/bin",
		"/usr/local/bin",
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".claude", "local"),
		filepath.Join(home, ".npm-global", "bin"),
		filepath.Join(home, ".bun", "bin"),
		"/usr/bin",
	}
}

func lookPath(names, extra []string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				return abs
			}
			return p
		}
	}
	for _, d := range extra {
		for _, n := range names {
			p := filepath.Join(d, n)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	return ""
}

// toolEnv is the node's environment with dirs added to PATH, minus what
// would make Claude Code think it runs inside another Claude Code.
func toolEnv(base []string, dirs []string) []string {
	out := make([]string, 0, len(base)+1)
	pathKey := "PATH"
	cur := ""
	for _, kv := range base {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case strings.EqualFold(k, "PATH"):
			pathKey, cur = k, v
			continue
		case k == "CLAUDECODE", k == "CLAUDE_CODE_ENTRYPOINT", k == "RWC_LOCAL_TOKEN":
			continue
		}
		out = append(out, kv)
	}
	seen := map[string]bool{}
	var parts []string
	for _, p := range append(dirs, filepath.SplitList(cur)...) {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		parts = append(parts, p)
	}
	return append(out, pathKey+"="+strings.Join(parts, string(os.PathListSeparator)))
}

// command runs a .cmd through cmd.exe, which Windows needs for scripts.
func command(ctx context.Context, path string, args ...string) *exec.Cmd {
	if runtime.GOOS == "windows" && strings.HasSuffix(strings.ToLower(path), ".cmd") {
		return exec.CommandContext(ctx, "cmd.exe", append([]string{"/c", path}, args...)...)
	}
	return exec.CommandContext(ctx, path, args...)
}

// Launch starts the tool with its stdio piped.
func (l ExecLauncher) Launch(spec Spec) (Process, error) {
	cmd := command(context.Background(), spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	configureProc(cmd)
	runAs(cmd, l.User)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &execProc{cmd: cmd, stdin: stdin, stdout: stdout, stderr: stderr}, nil
}

type execProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Reader
	stderr io.Reader
}

func (p *execProc) Stdin() io.WriteCloser { return p.stdin }
func (p *execProc) Stdout() io.Reader     { return p.stdout }
func (p *execProc) Stderr() io.Reader     { return p.stderr }
func (p *execProc) Wait() error           { return p.cmd.Wait() }

// Term runs a program in a terminal (see TermRunner).
func (l ExecLauncher) Term(ctx context.Context, spec Spec, in io.Reader, out io.Writer) error {
	cmd := command(context.Background(), spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	runAs(cmd, l.User)
	_, err := mesh.RunInTerminal(cmd, in, out, termCols, termRows, ctx.Done())
	return err
}

func (p *execProc) Kill() error {
	if p.cmd.Process == nil {
		return errors.New("not started")
	}
	return killTree(p.cmd)
}
