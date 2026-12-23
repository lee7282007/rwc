package api

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInsideThroughASymlink(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "backup"), 0o755)
	link := filepath.Join(t.TempDir(), "project")
	if err := os.Symlink(root, link); err != nil {
		t.Skip(err)
	}
	if !inside(root, filepath.Join(link, "backup")) {
		t.Fatal("a folder reached through a symlink to the root is in it")
	}
	if inside(root, t.TempDir()) || inside(root, root) || inside(root, link) {
		t.Fatal("outside or the root itself counted as inside")
	}
}
