package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lee7282007/rwc/server/config"
)

func TestASymlinkedFolderInTheRootIsAProject(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(t.TempDir(), "rwc")
	os.Mkdir(real, 0o755)
	os.Mkdir(filepath.Join(root, "plain"), 0o755)
	if err := os.Symlink(real, filepath.Join(root, "rwc")); err != nil {
		t.Skip(err)
	}
	os.WriteFile(filepath.Join(root, "file"), []byte("x"), 0o644)
	os.Symlink(filepath.Join(root, "file"), filepath.Join(root, "filelink"))
	saved := meshSelfName
	meshSelfName = func() string { return "" }
	defer func() { meshSelfName = saved }()
	h := &AgentsHandler{cfg: &config.Config{}, projectRoot: root}
	_, folders, err := h.folders()
	if err != nil {
		t.Fatal(err)
	}
	if folders["rwc"] != filepath.Join(root, "rwc") || folders["plain"] == "" {
		t.Fatalf("folders %v", folders)
	}
	if _, ok := folders["filelink"]; ok {
		t.Fatal("a symlink to a file counted as a project")
	}
}
