package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNew_AvailableWhenCreatable(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !s.Available() {
		t.Fatal("expected Available() true for creatable dir")
	}
}

func TestNew_UnavailableWhenUncreatable(t *testing.T) {
	// A path under a file (not a dir) cannot be created.
	f := filepath.Join(t.TempDir(), "afile")
	if err := writeFileHelper(f); err != nil {
		t.Fatal(err)
	}
	s, err := New(filepath.Join(f, "data"))
	if err != nil {
		t.Fatalf("New should not error on uncreatable dir, got %v", err)
	}
	if s.Available() {
		t.Fatal("expected Available() false when dir cannot be created")
	}
}

func writeFileHelper(path string) error {
	return os.WriteFile(path, []byte("x"), 0644)
}
