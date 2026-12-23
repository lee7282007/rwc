package projsync

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/sharedcfg"
)

// local is a 主节点 in the same process.
type local struct {
	root   string
	leases *Leases
	memory map[string]string
	put    map[string]string
}

func (l *local) Manifest(_ context.Context, _ string) ([]Entry, error) {
	if _, err := os.Stat(l.root); err != nil {
		return nil, ErrNoProject
	}
	return Manifest(l.root)
}

func (l *local) Fetch(_ context.Context, _ string, paths []string) (io.ReadCloser, error) {
	var b bytes.Buffer
	err := WriteTar(&b, l.root, paths)
	return io.NopCloser(&b), err
}

func (l *local) Push(_ context.Context, project, holder string, body io.Reader) (PushResult, error) {
	if cur := l.leases.Holder(project); cur != "" && cur != holder {
		return PushResult{}, &HeldError{Holder: cur}
	}
	return ApplyPush(l.root, body, holder, time.Now())
}

func (l *local) Lease(_ context.Context, project, holder string, ttl time.Duration) error {
	return l.leases.Take(project, holder, ttl)
}

func (l *local) Release(_ context.Context, project, holder string) error {
	l.leases.Release(project, holder)
	return nil
}

func (l *local) Memory(context.Context, string) (map[string]string, error) { return l.memory, nil }

func (l *local) PutMemory(_ context.Context, _, file string, content []byte) error {
	if l.put == nil {
		l.put = map[string]string{}
	}
	l.put[file] = string(content)
	return nil
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return string(b)
}

func gone(t *testing.T, root, rel string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
		t.Fatalf("%s should be gone", rel)
	}
}

// touch makes a later edit look later, as it would be.
func touch(t *testing.T, root, rel string, d time.Duration) {
	t.Helper()
	at := time.Now().Add(d)
	if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(rel)), at, at); err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (*local, string) {
	pri := &local{root: t.TempDir(), leases: NewLeases()}
	write(t, pri.root, "main.go", "package main\n")
	write(t, pri.root, "docs/a.md", "a\n")
	write(t, pri.root, ".git/HEAD", "ref: refs/heads/main\n")
	write(t, pri.root, "node_modules/x/index.js", "big\n")
	write(t, pri.root, "CLAUDE.local.md", "the 主节点's own note\n")
	if err := os.MkdirAll(filepath.Join(pri.root, ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	return pri, t.TempDir()
}

func TestAFirstPullBringsTheProjectButNotWhatEachHostMakes(t *testing.T) {
	pri, here := setup(t)
	res, err := Pull(context.Background(), pri, "p", here)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 3 || len(res.Conflicts) != 0 {
		t.Fatalf("result %+v", res)
	}
	if read(t, here, "main.go") != "package main\n" || read(t, here, ".git/HEAD") == "" {
		t.Fatal("files not brought")
	}
	if st, err := os.Stat(filepath.Join(here, ".git", "refs", "heads")); err != nil || !st.IsDir() {
		t.Fatal("an empty folder git needs was not made")
	}
	gone(t, here, "node_modules")
	gone(t, here, "CLAUDE.local.md")
	if !Synced(here) {
		t.Fatal("no sync state left")
	}
	// Nothing changed: nothing moves.
	res, err = Pull(context.Background(), pri, "p", here)
	if err != nil || res.Changed() {
		t.Fatalf("second pull %+v %v", res, err)
	}
	if res, err := Push(context.Background(), pri, "p", "h", here); err != nil || res.Changed() {
		t.Fatalf("push of nothing %+v %v", res, err)
	}
}

func TestATurnsChangesGoBackToThePrimary(t *testing.T) {
	pri, here := setup(t)
	ctx := context.Background()
	if _, err := Pull(ctx, pri, "p", here); err != nil {
		t.Fatal(err)
	}
	write(t, here, "main.go", "package main // edited\n")
	touch(t, here, "main.go", time.Minute)
	write(t, here, "new/b.go", "package new\n")
	if err := os.Remove(filepath.Join(here, "docs", "a.md")); err != nil {
		t.Fatal(err)
	}
	write(t, here, "node_modules/y/index.js", "mine\n")
	res, err := Push(ctx, pri, "p", "h", here)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 2 || res.Deleted != 1 || len(res.Conflicts) != 0 {
		t.Fatalf("result %+v", res)
	}
	if read(t, pri.root, "main.go") != "package main // edited\n" || read(t, pri.root, "new/b.go") != "package new\n" {
		t.Fatal("changes not on the 主节点")
	}
	gone(t, pri.root, "docs/a.md")
	gone(t, pri.root, "node_modules/y")
	// Both sides agree now.
	if res, err := Pull(ctx, pri, "p", here); err != nil || res.Changed() {
		t.Fatalf("pull after push %+v %v", res, err)
	}
	if res, err := Push(ctx, pri, "p", "h", here); err != nil || res.Changed() {
		t.Fatalf("push after push %+v %v", res, err)
	}
}

func TestAnotherHostsWorkArrivesOnTheNextPull(t *testing.T) {
	pri, a := setup(t)
	b := t.TempDir()
	ctx := context.Background()
	for _, h := range []string{a, b} {
		if _, err := Pull(ctx, pri, "p", h); err != nil {
			t.Fatal(err)
		}
	}
	write(t, a, "main.go", "from a\n")
	touch(t, a, "main.go", time.Minute)
	if err := os.Remove(filepath.Join(a, "docs", "a.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := Push(ctx, pri, "p", "a", a); err != nil {
		t.Fatal(err)
	}
	res, err := Pull(ctx, pri, "p", b)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 || res.Deleted < 1 || len(res.Conflicts) != 0 {
		t.Fatalf("result %+v", res)
	}
	if read(t, b, "main.go") != "from a\n" {
		t.Fatal("a's edit did not reach b")
	}
	gone(t, b, "docs/a.md")
}

func TestWhenBothSidesChangedTheirsWinsAndOursIsKept(t *testing.T) {
	pri, here := setup(t)
	ctx := context.Background()
	if _, err := Pull(ctx, pri, "p", here); err != nil {
		t.Fatal(err)
	}
	write(t, pri.root, "main.go", "edited on the 主节点\n")
	touch(t, pri.root, "main.go", time.Minute)
	write(t, here, "main.go", "edited here\n")
	touch(t, here, "main.go", 2*time.Minute)
	res, err := Pull(ctx, pri, "p", here)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0] != "main.go" {
		t.Fatalf("result %+v", res)
	}
	if read(t, here, "main.go") != "edited on the 主节点\n" {
		t.Fatal("the 主节点's version should win")
	}
	if read(t, here, res.ConflictDir+"/main.go") != "edited here\n" {
		t.Fatal("this host's version is lost")
	}
	if res, err := Push(ctx, pri, "p", "h", here); err != nil || res.Changed() {
		t.Fatalf("the set-aside copy must not be pushed: %+v %v", res, err)
	}
}

func TestAPushOverAChangeOnThePrimaryKeepsThePrimarys(t *testing.T) {
	pri, here := setup(t)
	ctx := context.Background()
	if _, err := Pull(ctx, pri, "p", here); err != nil {
		t.Fatal(err)
	}
	write(t, pri.root, "main.go", "the owner edited it on the Mac\n")
	touch(t, pri.root, "main.go", time.Minute)
	write(t, here, "main.go", "edited here\n")
	touch(t, here, "main.go", 2*time.Minute)
	res, err := Push(ctx, pri, "p", "h", here)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 1 || !strings.Contains(res.ConflictDir, "-h") {
		t.Fatalf("result %+v", res)
	}
	if read(t, pri.root, "main.go") != "the owner edited it on the Mac\n" {
		t.Fatal("the 主节点's edit was overwritten")
	}
	if read(t, pri.root, res.ConflictDir+"/main.go") != "edited here\n" {
		t.Fatal("the pushed version is lost")
	}
}

func TestCopiesMadeEarlierAreRecognisedNotSetAside(t *testing.T) {
	pri, here := setup(t)
	// The same file copied with its time kept, as the move to the projects
	// folder did.
	write(t, here, "main.go", "package main\n")
	info, _ := os.Stat(filepath.Join(pri.root, "main.go"))
	if err := os.Chtimes(filepath.Join(here, "main.go"), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	write(t, here, "docs/a.md", "a different copy\n")
	touch(t, here, "docs/a.md", time.Hour)
	res, err := Pull(context.Background(), pri, "p", here)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0] != "docs/a.md" || res.Files != 2 {
		t.Fatalf("result %+v", res)
	}
}

func TestOnlyOneHostHoldsAProject(t *testing.T) {
	l := NewLeases()
	now := time.Now()
	l.now = func() time.Time { return now }
	if err := l.Take("p", "a", time.Minute); err != nil {
		t.Fatal(err)
	}
	var held *HeldError
	if err := l.Take("p", "b", time.Minute); !errors.As(err, &held) || held.Holder != "a" {
		t.Fatalf("b got it while a has it: %v", err)
	}
	if err := l.Take("q", "b", time.Minute); err != nil {
		t.Fatal("another project is free")
	}
	if err := l.Take("p", "a", time.Minute); err != nil {
		t.Fatal("a renews its own")
	}
	now = now.Add(2 * time.Minute)
	if err := l.Take("p", "b", time.Minute); err != nil {
		t.Fatal("a lapsed lease is free")
	}
	l.Release("p", "a") // not a's any more
	if l.Holder("p") != "b" {
		t.Fatal("a released b's lease")
	}
}

func TestNothingIsWrittenOutsideTheProject(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	for _, rel := range []string{"../x", "/etc/x", "a/../../x", "link/x", ""} {
		if _, err := writeFile(root, rel, strings.NewReader("x"), 1, time.Now(), 0); err == nil {
			t.Errorf("wrote %q", rel)
		}
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Fatal("something landed outside")
	}
}

// TestATurnBorrowsSyncsMemoryOnlyAndGivesBack: since 2026-11-18 a turn on
// another host copies no project files either way: they stay on the
// 主节点's drive. Only the memory comes, and the memory the turn wrote goes
// back; the lease still lets one host at a time work on the project.
func TestATurnBorrowsSyncsMemoryOnlyAndGivesBack(t *testing.T) {
	pri, here := setup(t)
	pri.memory = map[string]string{"MEMORY.md": "- [a](a.md)\n", "a.md": "fact a\n"}
	claude := filepath.Join(t.TempDir(), ".claude", "projects")
	n := &Node{
		Primary:        func() (Remote, bool, bool) { return pri, false, true },
		Self:           func() string { return "linuxbox.pb" },
		Folders:        func() map[string]string { return map[string]string{"p": here} },
		ClaudeProjects: claude,
	}
	ctx := context.Background()
	write(t, here, "CLAUDE.md", "<!-- >>> rwc 项目：这一段由 rwc 自动维护，改了会被覆盖 >>> -->\n# p\n<!-- <<< rwc 项目 <<< -->\n")
	note, err := n.Begin(ctx, here)
	if err != nil || note != "" {
		t.Fatalf("begin %q %v", note, err)
	}
	if ents, _ := os.ReadDir(here); len(ents) != 1 || ents[0].Name() != "CLAUDE.md" {
		t.Fatalf("files came over: %v", ents)
	}
	if pri.leases.Holder("p") != "linuxbox.pb" {
		t.Fatal("the project was not borrowed")
	}
	other := &Node{Primary: n.Primary, Self: func() string { return "win.pb" }, Folders: n.Folders}
	if _, err := other.Begin(ctx, here); err == nil || !strings.Contains(err.Error(), "linuxbox.pb 正在改项目 p") {
		t.Fatalf("a second host got in: %v", err)
	}
	mem := filepath.Join(claude, sharedcfg.ProjectKey(here), "memory")
	if read(t, mem, "a.md") != "fact a\n" {
		t.Fatal("memory not brought")
	}
	write(t, here, "scratch.go", "made here\n")
	write(t, mem, "b.md", "learned in the turn\n")
	note, err = n.End(ctx, here)
	if err != nil || note != "" {
		t.Fatalf("end %q %v", note, err)
	}
	if pri.put["b.md"] != "learned in the turn\n" {
		t.Fatalf("memory not pushed back: %v", pri.put)
	}
	if _, ok := pri.put["a.md"]; ok {
		t.Fatal("memory that came from the 主节点 was pushed back")
	}
	gone(t, pri.root, "scratch.go")
	gone(t, pri.root, "CLAUDE.md")
	if pri.leases.Holder("p") != "" {
		t.Fatal("the project was not given back")
	}
	// Prepare brings the memory and nothing else.
	if note, err := n.Prepare(ctx, here); note != "" || err != nil {
		t.Fatalf("prepare %q %v", note, err)
	}
	gone(t, here, "main.go")
	// Folders that are no project's are left alone.
	if note, err := n.Begin(ctx, t.TempDir()); note != "" || err != nil {
		t.Fatalf("%q %v", note, err)
	}
}

func TestWithThePrimaryAwayATurnStillRuns(t *testing.T) {
	_, here := setup(t)
	n := &Node{
		Primary: func() (Remote, bool, bool) { return nil, false, false },
		Folders: func() map[string]string { return map[string]string{"p": here} },
	}
	note, err := n.Begin(context.Background(), here)
	if err != nil || !strings.Contains(note, "主节点现在连不上") {
		t.Fatalf("%q %v", note, err)
	}
	if note, err := n.End(context.Background(), here); note != "" || err != nil {
		t.Fatalf("%q %v", note, err)
	}
}

func TestSkipLeavesOutTheCheckpointsScratchFiles(t *testing.T) {
	for rel, want := range map[string]bool{
		".rwc/checkpoints/rwc-index.lock":       true,
		".rwc/checkpoints/refs/rwc/t/cp/1.lock": true,
		".rwc/checkpoints/apply-index-1234":     true,
		".rwc/checkpoints/rwc-index":            false,
		".rwc/checkpoints/objects/ab/cdef":      false,
		"src/thing.lock":                        false,
		"apply-index-1":                         false,
		"index.lock":                            true,
	} {
		if got := Skip(rel, false); got != want {
			t.Errorf("Skip(%q) = %v, want %v", rel, got, want)
		}
	}
}
