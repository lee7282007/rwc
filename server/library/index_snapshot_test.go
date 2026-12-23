package library

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/sqlitesnap"
)

// The index's snapshot connection is not its one working connection: a
// copy onto the data drive finishes while that connection is busy, so the
// OCR and place workers and MCP photo search never wait for one.
func TestSnapshotConnectionIsSeparateAndReadOnly(t *testing.T) {
	x := testIndex(t)
	if _, err := x.DB().Exec(`INSERT INTO ai_albums VALUES ('a1', 1)`); err != nil {
		t.Fatal(err)
	}
	if x.SnapshotDB() == nil {
		t.Fatal("no snapshot connection")
	}
	if _, err := x.SnapshotDB().Exec(`INSERT INTO ai_albums VALUES ('a2', 2)`); err == nil {
		t.Fatal("the snapshot connection can write")
	}
	conn, err := x.DB().Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	dest := filepath.Join(t.TempDir(), "ai-index", "library_index.db")
	done := make(chan error, 1)
	go func() { done <- sqlitesnap.Snapshot(x.SnapshotDB(), dest) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
	case <-time.After(5 * time.Second):
		conn.Close()
		<-done
		t.Fatal("the snapshot waited for the index's connection")
	}
}

// Closing the index closes its snapshot connection too.
func TestCloseClosesTheSnapshotConnection(t *testing.T) {
	x, err := OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := x.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := x.SnapshotDB().Ping(); err == nil {
		t.Fatal("the snapshot connection is still open after Close")
	}
}
