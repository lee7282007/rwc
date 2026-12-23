package checkpoint

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// files lists the paths in commit's tree.
func files(t *testing.T, r *Repo, commit string) []string {
	t.Helper()
	out, err := r.run(context.Background(), nil, "ls-tree", "-r", "-z", "--name-only", commit)
	if err != nil {
		t.Fatal(err)
	}
	return splitNul(out)
}

func open(t *testing.T, dir string) *Repo {
	t.Helper()
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// bigFile makes a sparse file just over LargeFile.
func bigFile(t *testing.T, root, rel string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(LargeFile + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = cleanEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func TestSnapshotOfAFolderThatIsNoRepository(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", "one")
	write(t, dir, "src/b.go", "package b")
	write(t, dir, "node_modules/x/index.js", "skip me")
	write(t, dir, ".DS_Store", "skip me")
	write(t, dir, ".rwc-sync/state.json", "skip me")
	write(t, dir, "CLAUDE.local.md", "this host only")
	write(t, dir, ".gitignore", "build/\n")
	write(t, dir, "build/out.bin", "ignored")
	bigFile(t, dir, "video.mp4")

	r := open(t, dir)
	s, err := r.Snapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(files(t, r, s.Commit), ",")
	if got != ".gitignore,a.txt,src/b.go" {
		t.Fatalf("snapshot has %s", got)
	}
	if strings.Join(s.SkippedLarge, ",") != "video.mp4" {
		t.Errorf("skipped large = %v", s.SkippedLarge)
	}
	if _, err := os.Stat(filepath.Join(dir, ".rwc", "checkpoints", "HEAD")); err != nil {
		t.Errorf("no repository at .rwc/checkpoints: %v", err)
	}
}

func TestSnapshotLeavesTheProjectsOwnRepositoryAlone(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	write(t, dir, "a.txt", "one")
	gitIn(t, dir, "add", "a.txt")
	write(t, dir, "b.txt", "untracked")
	before := gitIn(t, dir, "status", "--porcelain")

	r := open(t, dir)
	if _, err := r.Snapshot(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if after := gitIn(t, dir, "status", "--porcelain"); after != before {
		t.Fatalf("project status changed:\nbefore %q\nafter  %q", before, after)
	}
	ex := read(t, dir, ".git/info/exclude")
	if strings.Count(ex, "/.rwc/") != 1 {
		t.Fatalf(".git/info/exclude = %q, want /.rwc/ once", ex)
	}
}

func TestAFileThatGrowsLargeLeavesTheNextSnapshot(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "data.bin", "small")
	r := open(t, dir)
	first, err := r.Snapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	bigFile(t, dir, "data.bin")
	second, err := r.Snapshot(context.Background(), first.Commit)
	if err != nil {
		t.Fatal(err)
	}
	if got := files(t, r, second.Commit); len(got) != 0 {
		t.Fatalf("second snapshot still has %v", got)
	}
	parent, err := r.out(context.Background(), "rev-parse", second.Commit+"^")
	if err != nil || parent != first.Commit {
		t.Fatalf("parent = %q, %v; want %s", parent, err, first.Commit)
	}
}

func TestRefs(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", "one")
	r := open(t, dir)
	ctx := context.Background()
	s, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Ref(ctx, "refs/rwc/t1/base"); err != nil || got != "" {
		t.Fatalf("missing ref = %q, %v", got, err)
	}
	for _, name := range []string{"refs/rwc/t1/cp/0", "refs/rwc/t1/cp/1", "refs/rwc/t2/cp/0"} {
		if err := r.SetRef(ctx, name, s.Commit); err != nil {
			t.Fatal(err)
		}
	}
	refs, err := r.Refs(ctx, "refs/rwc/t1/cp/")
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs["refs/rwc/t1/cp/1"] != s.Commit {
		t.Fatalf("refs = %v", refs)
	}
	if got, _ := r.Ref(ctx, "refs/rwc/t2/cp/0"); got != s.Commit {
		t.Fatalf("ref = %q", got)
	}
}

func TestNoGit(t *testing.T) {
	old := lookGit
	lookGit = func() (string, error) { return "", os.ErrNotExist }
	resetGit()
	defer func() { lookGit = old; resetGit() }()
	if _, err := Open(t.TempDir()); err != ErrNoGit {
		t.Fatalf("err = %v, want ErrNoGit", err)
	}
}

// A git that cannot run (the Mac's stand-in without the Command Line
// Tools) is no git, and it is tried once, not before every snapshot.
func TestAGitThatCannotRunIsNone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	stub := filepath.Join(dir, "git")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho x >> "+count+"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := lookGit
	lookGit = func() (string, error) { return stub, nil }
	resetGit()
	defer func() { lookGit = old; resetGit() }()
	for i := 0; i < 3; i++ {
		if _, err := Open(t.TempDir()); err != ErrNoGit {
			t.Fatalf("err = %v, want ErrNoGit", err)
		}
	}
	if b, _ := os.ReadFile(count); strings.Count(string(b), "x") != 1 {
		t.Fatalf("the stand-in ran %d times, want once", strings.Count(string(b), "x"))
	}
}

// A git stopped half way leaves its lock on the snapshot index; the next
// snapshot is not refused for it.
func TestAStaleIndexLockIsCleared(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", "one")
	r := open(t, dir)
	ctx := context.Background()
	if _, err := r.Snapshot(ctx, ""); err != nil {
		t.Fatal(err)
	}
	write(t, dir, ".rwc/checkpoints/rwc-index.lock", "")
	write(t, dir, ".rwc/checkpoints/apply-index-123", "")
	write(t, dir, "a.txt", "two")
	if _, err := r.Snapshot(ctx, ""); err != nil {
		t.Fatalf("a stale lock refused the snapshot: %v", err)
	}
	for _, f := range []string{"rwc-index.lock", "apply-index-123"} {
		if _, err := os.Stat(filepath.Join(dir, ".rwc", "checkpoints", f)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", f, err)
		}
	}
}

// A folder someone ran git init in, with nothing committed yet, and a
// clone with commits are both left out; snapshots go on.
func TestNestedRepositoriesAreLeftOut(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", "one")
	write(t, dir, "fresh/x.txt", "x")
	gitIn(t, filepath.Join(dir, "fresh"), "init", "-q")
	write(t, dir, "clone/y.txt", "y")
	c := filepath.Join(dir, "clone")
	gitIn(t, c, "init", "-q")
	gitIn(t, c, "add", "y.txt")
	gitIn(t, c, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "one")
	r := open(t, dir)
	s, err := r.Snapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(files(t, r, s.Commit), ","); got != "a.txt" {
		t.Fatalf("snapshot has %s", got)
	}
}

// The project is a folder inside another repository (or a worktree, whose
// .git is a file): the checkpoints never show in that repository.
func TestCheckpointsAreHiddenFromAnOuterRepository(t *testing.T) {
	outer := t.TempDir()
	gitIn(t, outer, "init", "-q")
	dir := filepath.Join(outer, "proj")
	write(t, dir, "a.txt", "one")
	if _, err := open(t, dir).Snapshot(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	st := gitIn(t, outer, "status", "--porcelain", "--untracked-files=all")
	if strings.Contains(st, ".rwc") || !strings.Contains(st, "proj/a.txt") {
		t.Fatalf("outer status:\n%s", st)
	}
}

func TestOpenSharesLockAcrossSpellings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	r1, r2 := open(t, dir), open(t, link)
	if r1.mu != r2.mu || r1.gitDir != r2.gitDir {
		t.Fatalf("two spellings of one folder differ: %q vs %q", r1.gitDir, r2.gitDir)
	}
}
