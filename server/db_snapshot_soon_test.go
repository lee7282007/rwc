package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/personal"
)

// A people edit asks for a copy soon, but Soon never copies by itself:
// before the start delay nothing is written, clear of node startup's calls
// on the database's single connection.
func TestMainDBSnapshotSoonWaitsForTheStartDelay(t *testing.T) {
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := startMainDBSnapshot(ctx, cfg, db)
	s.Soon()
	s.Soon()
	time.Sleep(300 * time.Millisecond)
	if at := s.LastAt(); !at.IsZero() {
		t.Fatalf("a copy was written at %v, before the start delay", at)
	}
	if _, err := os.Stat(mainDBSnapshotPath(cfg.DataDir)); !os.IsNotExist(err) {
		t.Fatalf("snapshot exists before the start delay (err %v)", err)
	}
}

// Hooked as main hooks it, a committed people edit reaches the data drive's
// copy within seconds, not at the next hourly pass.
func TestMainDBSnapshotCopiesAPeopleEditSoon(t *testing.T) {
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	users, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	s := newMainDBSnapshotter(cfg, db)
	// The last copy was a minute ago, so the 30 s gap has passed.
	first := time.Now().Add(-time.Minute)
	if wrote, err := s.MaybeSnapshot(first); err != nil || !wrote {
		t.Fatalf("first copy wrote=%v err=%v", wrote, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx, time.Hour)
	}()
	defer func() {
		cancel()
		<-done
	}()
	users.SetOnPeopleChange(s.Soon)
	time.Sleep(100 * time.Millisecond) // Run's first pass finds nothing new

	const person = "0b6f3c1e-8d2a-4f5b-9c7e-3a1d2e4f5a6b"
	if _, err := users.ApplyPeopleChange(cfg.UserID, time.Now(), personal.PeopleChange{Kind: "name", Summary: "起名：何伟",
		Upsert: []personal.Person{{ID: person, Name: "何伟"}}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for s.LastAt().Equal(first) {
		if time.Now().After(deadline) {
			t.Fatal("the people edit was not copied within 2 s")
		}
		time.Sleep(10 * time.Millisecond)
	}

	copied, err := database.Open(filepath.Join(cfg.DataDir, "databases"))
	if err != nil {
		t.Fatalf("open the copy: %v", err)
	}
	defer copied.Close()
	var name string
	if err := copied.SQL().QueryRow(`SELECT name FROM people WHERE id = ?`, person).Scan(&name); err != nil || name != "何伟" {
		t.Fatalf("person in the copy = %q, %v; want 何伟", name, err)
	}
}
