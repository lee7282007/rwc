package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The staging janitor must be able to ask where staging lives without making
// the folder: on an unplugged drive whose mount point stays behind as an
// empty directory, creating it would put .uploads on the boot disk.
func TestStagingPathNeverCreatesTheFolder(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	s, err := New(data)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(data, ".uploads")
	if got := s.StagingPath(); got != want {
		t.Fatalf("StagingPath() = %q, want %q", got, want)
	}
	if _, err := os.Stat(want); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("StagingPath() created the folder (stat err = %v)", err)
	}
	dir, err := s.StagingDir()
	if err != nil || dir != want {
		t.Fatalf("StagingDir() = %q, %v; want %q", dir, err, want)
	}
	if fi, err := os.Stat(want); err != nil || !fi.IsDir() {
		t.Fatalf("StagingDir() did not create the folder: %v", err)
	}
}
