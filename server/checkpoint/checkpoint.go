// Package checkpoint keeps snapshots of a project folder, one per turn of
// an AI conversation, in a git repository of its own inside the folder
// (.rwc/checkpoints), apart from the project's own .git. It goes
// wherever the project goes: projsync carries it to the 主节点 with the
// files.
//
// The way snapshots are taken and put back follows T3 Code's
// GitVcsDriver (github.com/pingdotgg/t3code, MIT): git plumbing on an
// index of its own, so the project's own staging area is never touched.
//
// Left out of every snapshot, and never written or removed when one is put
// back: what the project's .gitignore lists, what projsync skips, files
// over LargeFile, and git repositories nested in the folder (a clone, or a
// folder someone ran git init in).
package checkpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/projsync"
)

const (
	// Dir is the repository, relative to the project folder.
	Dir = ".rwc/checkpoints"
	// LargeFile is the biggest file a snapshot keeps.
	LargeFile = 50 << 20
	// emptyTree is git's tree with nothing in it.
	emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	// projectExclude hides Dir from the project's own git.
	projectExclude = "/.rwc/"
)

// ErrNoGit says this computer has no git to keep checkpoints with.
var ErrNoGit = errors.New("这台电脑上没有找到 git，存不了检查点")

var lookGit = func() (string, error) { return exec.LookPath("git") }

// The git found and tried once per process (findGit).
var (
	gitOnce sync.Once
	gitPath string
	gitErr  error
)

// findGit is the git to run, looked for and tried once: on a Mac without
// the Command Line Tools /usr/bin/git is a stand-in that asks to install
// them every time it runs, so it is never run there, and a git that cannot
// say its version is taken for none.
func findGit() (string, error) {
	gitOnce.Do(func() {
		p, err := lookGit()
		if err != nil {
			gitErr = err
			return
		}
		if runtime.GOOS == "darwin" && p == "/usr/bin/git" {
			if err := exec.Command("/usr/bin/xcode-select", "-p").Run(); err != nil {
				gitErr = err
				return
			}
		}
		cmd := exec.Command(p, "--version")
		cmd.Env = cleanEnv()
		if err := cmd.Run(); err != nil {
			gitErr = err
			return
		}
		gitPath = p
	})
	return gitPath, gitErr
}

// resetGit forgets what findGit found; for tests.
func resetGit() {
	gitOnce = sync.Once{}
	gitPath, gitErr = "", nil
}

// locks holds one mutex per repository: snapshots and restores of one
// folder take turns.
var locks sync.Map

// Repo is a project folder's checkpoint repository.
type Repo struct {
	work   string // the project folder
	gitDir string
	git    string
	mu     *sync.Mutex
	// owner is whose the folder is, when not the node's (OpenAs).
	owner *Owner
}

// Open is project's checkpoint repository; it is made on first use.
func Open(project string) (*Repo, error) {
	git, err := findGit()
	if err != nil {
		return nil, ErrNoGit
	}
	work := filepath.Clean(project)
	if real, err := filepath.EvalSymlinks(work); err == nil {
		work = real
	}
	r := &Repo{work: work, gitDir: filepath.Join(work, filepath.FromSlash(Dir)), git: git}
	l, _ := locks.LoadOrStore(r.gitDir, &sync.Mutex{})
	r.mu = l.(*sync.Mutex)
	return r, nil
}

// Snapshot stores the folder as it is now as a commit whose parent is
// parent (none when empty). Nothing points at it until SetRef.
func (r *Repo) Snapshot(ctx context.Context, parent string) (Snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ensure(ctx); err != nil {
		return Snapshot{}, err
	}
	large, nested, err := r.untracked(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	out := append(append([]string{}, large...), nested...)
	spec := []byte(".\x00")
	for _, p := range out {
		spec = append(spec, ":(exclude,literal)"+p+"\x00"...)
	}
	if _, err := r.run(ctx, spec, "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
		return Snapshot{}, err
	}
	// What the index still has at or under a path left out (a file that
	// grew too big since the last snapshot, the files of a folder a large
	// file or a nested repository now stands in for) goes, and so does a
	// nested repository an older snapshot kept as a gitlink.
	drop, err := r.stale(ctx, out)
	if err != nil {
		return Snapshot{}, err
	}
	if len(drop) > 0 {
		if _, err := r.run(ctx, nulJoin(drop), "update-index", "--force-remove", "-z", "--stdin"); err != nil {
			return Snapshot{}, err
		}
	}
	tree, err := r.out(ctx, "write-tree")
	if err != nil {
		return Snapshot{}, err
	}
	args := []string{"commit-tree", tree, "-m", "rwc checkpoint"}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	commit, err := r.out(ctx, args...)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Commit: commit, Tree: tree, SkippedLarge: large}, nil
}

// Snapshot is one stored state of the folder.
type Snapshot struct {
	Commit string
	Tree   string
	// SkippedLarge are the files left out for being over LargeFile.
	SkippedLarge []string
}

// SetRef points name at commit.
func (r *Repo) SetRef(ctx context.Context, name, commit string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ensure(ctx); err != nil {
		return err
	}
	_, err := r.run(ctx, nil, "update-ref", name, commit)
	return err
}

// Ref is the commit name points at; "" when there is no such ref.
func (r *Repo) Ref(ctx context.Context, name string) (string, error) {
	refs, err := r.Refs(ctx, name)
	if err != nil {
		return "", err
	}
	return refs[name], nil
}

// Refs maps every ref under prefix to its commit.
func (r *Repo) Refs(ctx context.Context, prefix string) (map[string]string, error) {
	out := map[string]string{}
	if _, err := os.Stat(filepath.Join(r.gitDir, "HEAD")); errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	b, err := r.run(ctx, nil, "for-each-ref", "--format=%(refname) %(objectname)", prefix)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		name, sha, ok := strings.Cut(line, " ")
		if ok {
			out[name] = sha
		}
	}
	return out, nil
}

// ensure makes the repository on first use and rewrites what it leaves out.
func (r *Repo) ensure(ctx context.Context) error {
	_, err := os.Stat(filepath.Join(r.gitDir, "HEAD"))
	if errors.Is(err, fs.ErrNotExist) {
		if err := r.mkdirAll(r.gitDir); err != nil {
			return err
		}
		cmd := gitCommand(ctx, r.git, "init", "--bare", "-q", r.gitDir)
		cmd.Env = r.env()
		runAs(cmd, r.owner)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git init: %v: %s", err, bytes.TrimSpace(out))
		}
		// Bare to be made where no work tree is; the work tree is the project.
		if _, err := r.run(ctx, nil, "config", "core.bare", "false"); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := r.mkdirAll(filepath.Join(r.gitDir, "info")); err != nil {
		return err
	}
	if err := r.writeFile(filepath.Join(r.gitDir, "info", "exclude"), []byte(excludeText())); err != nil {
		return err
	}
	r.removeStale()
	if err := r.ignoreSelf(); err != nil {
		return err
	}
	return r.hideFromProject()
}

// removeStale removes what a git that was stopped half way left behind: a
// lock on the snapshot index, which would fail every snapshot after it,
// and Apply's own indexes. The caller holds r.mu, so none is in use.
func (r *Repo) removeStale() {
	os.Remove(r.indexPath() + ".lock")
	if old, err := filepath.Glob(filepath.Join(r.gitDir, "apply-index-*")); err == nil {
		for _, p := range old {
			os.Remove(p)
		}
	}
}

// ignoreSelf writes .rwc/.gitignore with "*", so no git around the
// folder (a worktree's, or that of a repository the project is a
// subfolder of) ever picks up the checkpoints.
func (r *Repo) ignoreSelf() error {
	p := filepath.Join(r.work, ".rwc", ".gitignore")
	old, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, l := range strings.Split(string(old), "\n") {
		if strings.TrimSpace(l) == "*" {
			return nil
		}
	}
	text := "# rwc's checkpoints: never part of any git repository\n*\n"
	if len(old) > 0 {
		text = string(old)
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += "*\n"
	}
	return r.writeFile(p, []byte(text))
}

func excludeText() string {
	var b strings.Builder
	b.WriteString("# What rwc's checkpoints leave out. Rewritten before every snapshot.\n")
	for _, l := range []string{"/.git/", projectExclude, "/" + projsync.MetaDir + "/", "/CLAUDE.local.md"} {
		b.WriteString(l + "\n")
	}
	for _, d := range projsync.SkipDirNames() {
		b.WriteString(d + "/\n")
	}
	for _, f := range projsync.SkipFileNames() {
		b.WriteString(f + "\n")
	}
	for _, p := range projsync.SkipPatterns() {
		b.WriteString(p + "\n")
	}
	return b.String()
}

// hideFromProject keeps Dir out of the project's own git status.
func (r *Repo) hideFromProject() error {
	info, err := os.Stat(filepath.Join(r.work, ".git"))
	if err != nil || !info.IsDir() {
		return nil // not a repository, or a worktree whose .git is a file
	}
	p := filepath.Join(r.work, ".git", "info", "exclude")
	old, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, l := range strings.Split(string(old), "\n") {
		if strings.TrimSpace(l) == projectExclude {
			return nil
		}
	}
	if err := r.mkdirAll(filepath.Dir(p)); err != nil {
		return err
	}
	text := string(old)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += "# rwc's checkpoints\n" + projectExclude + "\n"
	return r.writeFile(p, []byte(text))
}

// untracked are the new or changed files over LargeFile, and the nested
// git repositories (git lists those as "dir/", without what is in them).
func (r *Repo) untracked(ctx context.Context) (large, nested []string, err error) {
	out, err := r.run(ctx, nil, "ls-files", "-z", "--others", "--modified", "--exclude-standard")
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	for _, p := range splitNul(out) {
		if seen[p] {
			continue
		}
		seen[p] = true
		if strings.HasSuffix(p, "/") {
			nested = append(nested, strings.TrimSuffix(p, "/"))
			continue
		}
		if info, err := os.Lstat(r.abs(p)); err == nil && info.Mode().IsRegular() && info.Size() > LargeFile {
			large = append(large, p)
		}
	}
	sort.Strings(large)
	sort.Strings(nested)
	return large, nested, nil
}

// stale are the index entries to drop after git add: those at or under a
// path left out, and the nested repositories in it as gitlinks (mode
// 160000), the way an older snapshot or git add itself stored them.
func (r *Repo) stale(ctx context.Context, out []string) ([]string, error) {
	b, err := r.run(ctx, nil, "ls-files", "-z", "--stage")
	if err != nil {
		return nil, err
	}
	left := map[string]bool{}
	for _, p := range out {
		left[p] = true
	}
	var drop []string
	for _, e := range splitNul(b) {
		meta, p, ok := strings.Cut(e, "\t")
		if !ok {
			continue
		}
		if strings.HasPrefix(meta, "160000 ") || left[p] {
			drop = append(drop, p)
			continue
		}
		for q := path.Dir(p); q != "."; q = path.Dir(q) {
			if left[q] {
				drop = append(drop, p)
				break
			}
		}
	}
	return drop, nil
}

// gitConfig keeps git from changing what it stores or refusing the folder.
var gitConfig = []string{
	"-c", "core.autocrlf=false", "-c", "core.safecrlf=false", "-c", "core.quotepath=off",
	"-c", "core.longpaths=true", "-c", "core.fsmonitor=false", "-c", "safe.directory=*",
	"-c", "commit.gpgsign=false", "-c", "filter.lfs.required=false",
	"-c", "advice.addEmbeddedRepo=false",
}

func (r *Repo) indexPath() string { return filepath.Join(r.gitDir, "rwc-index") }

func (r *Repo) run(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	return r.runIndex(ctx, r.indexPath(), stdin, args...)
}

// runIndex runs git on this repository with index as its staging area.
func (r *Repo) runIndex(ctx context.Context, index string, stdin []byte, args ...string) ([]byte, error) {
	cmd := gitCommand(ctx, r.git, append(append([]string{}, gitConfig...), args...)...)
	cmd.Dir = r.work
	runAs(cmd, r.owner)
	cmd.Env = append(r.env(),
		"GIT_DIR="+r.gitDir, "GIT_WORK_TREE="+r.work, "GIT_INDEX_FILE="+index,
		"GIT_AUTHOR_NAME=rwc", "GIT_AUTHOR_EMAIL=rwc@localhost",
		"GIT_COMMITTER_NAME=rwc", "GIT_COMMITTER_EMAIL=rwc@localhost",
		"GIT_TERMINAL_PROMPT=0")
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("git %s 超时了", args[0])
		}
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// gitCommand is git with args, stopped when ctx ends the way git can clean
// up after itself: an interrupt (git then removes its lock files), killed
// only if it is still there 5 seconds later. Windows has no interrupt for
// another process, so there it is killed.
func gitCommand(ctx context.Context, git string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, git, args...)
	if runtime.GOOS != "windows" {
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

func (r *Repo) out(ctx context.Context, args ...string) (string, error) {
	b, err := r.run(ctx, nil, args...)
	return strings.TrimSpace(string(b)), err
}

func (r *Repo) abs(rel string) string { return filepath.Join(r.work, filepath.FromSlash(rel)) }

// cleanEnv is the node's environment without git's own variables, which
// would point git elsewhere.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return env
}

func splitNul(b []byte) []string {
	var out []string
	for _, s := range strings.Split(string(b), "\x00") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func nulJoin(paths []string) []byte {
	var b []byte
	for _, p := range paths {
		b = append(b, p...)
		b = append(b, 0)
	}
	return b
}
