package checkpoint

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestApplyPutsTheFolderBack(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	write(t, dir, ".gitignore", "*.log\n")
	write(t, dir, "a.txt", "one")
	write(t, dir, "sub/b.txt", "two")
	r := open(t, dir)
	old, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}

	write(t, dir, "a.txt", "changed")
	os.Remove(filepath.Join(dir, "sub", "b.txt"))
	write(t, dir, "new/deep/c.txt", "added")
	write(t, dir, "run.log", "ignored, stays")
	bigFile(t, dir, "big.bin")
	now, err := r.Snapshot(ctx, old.Commit)
	if err != nil {
		t.Fatal(err)
	}

	if err := r.Apply(ctx, now.Commit, old.Commit); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, "a.txt"); got != "one" {
		t.Errorf("a.txt = %q", got)
	}
	if got := read(t, dir, "sub/b.txt"); got != "two" {
		t.Errorf("sub/b.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "new")); !os.IsNotExist(err) {
		t.Errorf("new/ is still there: %v", err)
	}
	if got := read(t, dir, "run.log"); got != "ignored, stays" {
		t.Errorf("an ignored file was touched: %q", got)
	}
	if info, err := os.Stat(filepath.Join(dir, "big.bin")); err != nil || info.Size() != LargeFile+1 {
		t.Errorf("the large file was touched: %v", err)
	}

	// And forward again.
	if err := r.Apply(ctx, old.Commit, now.Commit); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, "new/deep/c.txt"); got != "added" {
		t.Errorf("c.txt = %q", got)
	}
}

func TestApplyLeavesALargeFileThatWasSmallInTheTarget(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	write(t, dir, "data.bin", "small")
	r := open(t, dir)
	old, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	bigFile(t, dir, "data.bin")
	now, err := r.Snapshot(ctx, old.Commit)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, now.Commit, old.Commit); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(filepath.Join(dir, "data.bin")); info.Size() != LargeFile+1 {
		t.Fatalf("data.bin was written back: %d bytes", info.Size())
	}
}

func TestApplyFailsOnAFileItCannotWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits")
	}
	dir := t.TempDir()
	ctx := context.Background()
	write(t, dir, "locked/a.txt", "one")
	r := open(t, dir)
	old, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "locked/a.txt", "two")
	now, err := r.Snapshot(ctx, old.Commit)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "locked"), 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Join(dir, "locked"), 0o755)
	if err := r.Apply(ctx, now.Commit, old.Commit); err == nil {
		t.Fatal("Apply wrote into a folder it may not write")
	}
}

// Where the old snapshot has a file, the folder now holds only an ignored
// file: putting the file back would delete the folder and the ignored file
// with it, so Apply refuses and touches nothing.
func TestApplyKeepsAFolderOfIgnoredFilesWhereAFileWas(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	write(t, dir, ".gitignore", ".env\n")
	write(t, dir, "foo", "a file")
	r := open(t, dir)
	old, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(dir, "foo"))
	write(t, dir, "foo/.env", "secret")
	now, err := r.Snapshot(ctx, old.Commit)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, now.Commit, old.Commit); err == nil {
		t.Fatal("Apply put the file back over a folder with an ignored file")
	}
	if got := read(t, dir, "foo/.env"); got != "secret" {
		t.Fatalf("foo/.env = %q", got)
	}
}

// A large file sits where the old snapshot has a folder: it is never
// unlinked to make the folder.
func TestApplyKeepsALargeFileWhereAFolderWas(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	write(t, dir, "d/x.txt", "x")
	r := open(t, dir)
	old, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(dir, "d"))
	bigFile(t, dir, "d")
	now, err := r.Snapshot(ctx, old.Commit)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, now.Commit, old.Commit); err == nil {
		t.Fatal("Apply made a folder where a large file is")
	}
	if info, err := os.Lstat(filepath.Join(dir, "d")); err != nil || info.Size() != LargeFile+1 {
		t.Fatalf("the large file was touched: %v", err)
	}
}

// A folder replaced by a symlink to somewhere outside the project: Apply
// never deletes or writes through it.
func TestApplyNeverGoesThroughASymlinkedFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir, outside := t.TempDir(), t.TempDir()
	ctx := context.Background()
	write(t, dir, "a.txt", "one")
	r := open(t, dir)
	old, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "sub/b.txt", "added")
	now, err := r.Snapshot(ctx, old.Commit)
	if err != nil {
		t.Fatal(err)
	}
	// sub is now a link to a folder outside with a b.txt of its own.
	os.RemoveAll(filepath.Join(dir, "sub"))
	write(t, outside, "b.txt", "not the project's")
	if err := os.Symlink(outside, filepath.Join(dir, "sub")); err != nil {
		t.Skip(err)
	}
	if err := r.Apply(ctx, now.Commit, old.Commit); err == nil {
		t.Fatal("Apply deleted through a symlink")
	}
	if got := read(t, outside, "b.txt"); got != "not the project's" {
		t.Fatalf("outside b.txt = %q", got)
	}
}

// A clone recorded as a gitlink by an older snapshot is never written or
// removed when the folder goes back past it.
func TestApplySkipsGitlinks(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	write(t, dir, "a.txt", "one")
	r := open(t, dir)
	old, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "clone/y.txt", "y")
	c := filepath.Join(dir, "clone")
	gitIn(t, c, "init", "-q")
	gitIn(t, c, "add", "y.txt")
	gitIn(t, c, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "one")
	// As an older version of Snapshot stored it: git add takes it as a gitlink.
	if _, err := r.run(ctx, nil, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	tree, err := r.out(ctx, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	withLink, err := r.out(ctx, "commit-tree", tree, "-m", "old style")
	if err != nil {
		t.Fatal(err)
	}
	changes, err := r.Diff(ctx, old.Commit, withLink)
	if err != nil || len(changes) != 1 || !changes[0].Gitlink {
		t.Fatalf("changes = %+v, %v", changes, err)
	}
	if err := r.Apply(ctx, withLink, old.Commit); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, "clone/y.txt"); got != "y" {
		t.Fatalf("clone/y.txt = %q", got)
	}
	// And forward again: nothing is written over the clone.
	if err := r.Apply(ctx, old.Commit, withLink); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, "clone/y.txt"); got != "y" {
		t.Fatalf("clone/y.txt = %q", got)
	}
}
