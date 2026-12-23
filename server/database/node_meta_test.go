package database

import (
	"path/filepath"
	"testing"
)

// A node_meta value is "" until set, then what was last set, and it
// survives closing and reopening the database.
func TestNodeMetaRoundTrip(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if v, err := db.Meta("thumbnail.orientation_repair"); err != nil || v != "" {
		t.Fatalf("Meta(unset) = %q, %v; want \"\", nil", v, err)
	}
	if err := db.SetMeta("thumbnail.orientation_repair", "first"); err != nil {
		t.Fatalf("SetMeta() error = %v", err)
	}
	if err := db.SetMeta("thumbnail.orientation_repair", `{"done":true}`); err != nil {
		t.Fatalf("SetMeta(again) error = %v", err)
	}
	if err := db.SetMeta("other", "x"); err != nil {
		t.Fatalf("SetMeta(other) error = %v", err)
	}
	db.Close()

	db, err = Open(dir)
	if err != nil {
		t.Fatalf("reopen error = %v", err)
	}
	defer db.Close()
	if v, err := db.Meta("thumbnail.orientation_repair"); err != nil || v != `{"done":true}` {
		t.Errorf("Meta() after reopen = %q, %v; want the last value", v, err)
	}
	if v, _ := db.Meta("other"); v != "x" {
		t.Errorf("Meta(other) = %q, want x", v)
	}
}

// A read-only handle (developer tools) reads node_meta and cannot write it.
func TestNodeMetaReadOnly(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if err := db.SetMeta("k", "v"); err != nil {
		t.Fatalf("SetMeta() error = %v", err)
	}
	db.Close()
	ro, err := OpenReadOnly(filepath.Join(dir, "rwc.db"))
	if err != nil {
		t.Fatalf("OpenReadOnly() error = %v", err)
	}
	defer ro.Close()
	if v, err := ro.Meta("k"); err != nil || v != "v" {
		t.Errorf("read-only Meta() = %q, %v; want v", v, err)
	}
	if err := ro.SetMeta("k", "w"); err == nil {
		t.Error("read-only SetMeta() error = nil, want a write error")
	}
}
