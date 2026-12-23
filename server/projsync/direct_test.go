package projsync

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lee7282007/rwc/server/sharedcfg"
)

// TestDirectSessionPushesOnlyWhatItWrote: Claude Code opened outside
// rwc pushes its memory through SyncMemory (its Stop hook). With
// nothing new it does not even borrow the project; with something new it
// borrows, pushes and gives back. A folder reached through a symlink is the
// project's folder all the same.
func TestDirectSessionPushesOnlyWhatItWrote(t *testing.T) {
	pri, here := setup(t)
	pri.memory = map[string]string{"a.md": "fact a\n"}
	link := filepath.Join(t.TempDir(), "project")
	if err := os.Symlink(here, link); err != nil {
		t.Skip(err)
	}
	claude := filepath.Join(t.TempDir(), ".claude", "projects")
	leases := 0
	n := &Node{
		Primary: func() (Remote, bool, bool) {
			leases++
			return pri, false, true
		},
		Self:           func() string { return "win.pb" },
		Folders:        func() map[string]string { return map[string]string{"p": link} },
		ClaudeProjects: claude,
	}
	ctx := context.Background()
	// The session opens in the real folder: the memory comes.
	if _, err := n.Prepare(ctx, here); err != nil {
		t.Fatal(err)
	}
	mem := filepath.Join(claude, sharedcfg.ProjectKey(here), "memory")
	if read(t, mem, "a.md") != "fact a\n" {
		t.Fatal("memory not brought at the start")
	}
	leases = 0
	if note, err := n.SyncMemory(ctx, here); note != "" || err != nil || leases != 0 {
		t.Fatalf("nothing new: %q %v, %d lease(s)", note, err, leases)
	}
	write(t, mem, "b.md", "learned directly\n")
	if note, err := n.SyncMemory(ctx, here); note != "" || err != nil {
		t.Fatalf("%q %v", note, err)
	}
	if pri.put["b.md"] != "learned directly\n" {
		t.Fatalf("not pushed: %v", pri.put)
	}
	if _, ok := pri.put["a.md"]; ok {
		t.Fatal("pushed back what came from the 主节点")
	}
	if pri.leases.Holder("p") != "" {
		t.Fatal("the project was not given back")
	}
	// Pushed once: the next turn sends nothing.
	delete(pri.put, "b.md")
	if _, err := n.SyncMemory(ctx, here); err != nil || len(pri.put) != 0 {
		t.Fatalf("pushed again: %v %v", pri.put, err)
	}
	// Another folder is no project's.
	if note, err := n.SyncMemory(ctx, t.TempDir()); note != "" || err != nil {
		t.Fatalf("%q %v", note, err)
	}
}

// TestPrepareOnThePrimaryBringsTheRegistrysMemory: on the 主节点 the
// memory other hosts pushed is in its 项目名册; a session opening there gets it.
func TestPrepareOnThePrimaryBringsTheRegistrysMemory(t *testing.T) {
	_, here := setup(t)
	store := sharedcfg.OpenStore(t.TempDir())
	if err := store.Put(sharedcfg.Project{Name: "p"}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutMemory("p", "w.md", []byte("from windows\n")); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(t.TempDir(), ".claude", "projects")
	n := &Node{
		Primary:        func() (Remote, bool, bool) { return nil, true, true },
		Leases:         NewLeases(),
		Store:          func() *sharedcfg.Store { return store },
		Folders:        func() map[string]string { return map[string]string{"p": here} },
		ClaudeProjects: claude,
	}
	if _, err := n.Prepare(context.Background(), here); err != nil {
		t.Fatal(err)
	}
	mem := filepath.Join(claude, sharedcfg.ProjectKey(here), "memory")
	if read(t, mem, "w.md") != "from windows\n" {
		t.Fatal("the registry's memory did not come")
	}
}
