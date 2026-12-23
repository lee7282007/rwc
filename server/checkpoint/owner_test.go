//go:build !windows

package checkpoint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// As the account the node itself runs as, a folder is snapshotted and put
// back as with Open, and git reads the owner's home.
func TestOpenAsTheNodesOwnAccount(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	r, err := OpenAs(dir, &Owner{Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid()), Home: home})
	if err != nil {
		t.Skip(err)
	}
	ctx := context.Background()
	one, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o644)
	two, err := r.Snapshot(ctx, one.Commit)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, two.Commit, one.Commit); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\n" {
		t.Fatalf("put back: %q", b)
	}
	homes := 0
	for _, kv := range r.env() {
		if strings.HasPrefix(kv, "HOME=") {
			homes++
			if kv != "HOME="+home {
				t.Fatalf("git reads %s", kv)
			}
		}
	}
	if homes != 1 {
		t.Fatalf("%d HOMEs", homes)
	}
}

// Run as root for another account (a server), what the checkpoints make
// and what a rewind writes belong to that account.
func TestOpenAsAnotherAccountGivesItTheFiles(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	const uid, gid = 65534, 65534 // nobody
	// Not t.TempDir: its parent is root's alone, and the owner must reach it.
	dir, err := os.MkdirTemp("", "checkpoint-owner-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	os.Chown(dir, uid, gid)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	os.Chown(filepath.Join(dir, "a.txt"), uid, gid)
	r, err := OpenAs(dir, &Owner{Uid: uid, Gid: gid, Home: dir})
	if err != nil {
		t.Skip(err)
	}
	ctx := context.Background()
	one, err := r.Snapshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(dir, "a.txt"))
	two, err := r.Snapshot(ctx, one.Commit)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, two.Commit, one.Commit); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a.txt", ".rwc", Dir, Dir + "/HEAD", Dir + "/info/exclude", ".rwc/.gitignore"} {
		info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		if st := info.Sys().(*syscall.Stat_t); st.Uid != uid {
			t.Fatalf("%s belongs to %d", p, st.Uid)
		}
	}
}
