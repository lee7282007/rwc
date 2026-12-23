package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// projectsFixture is a mirror that keeps only the project root proj.
func projectsFixture(t *testing.T) (s *Storage, data, proj, sec string) {
	t.Helper()
	s, data, sec = mirrorFixture(t)
	proj = t.TempDir()
	s.SetProjectsDir(proj)
	s.SetSecondaryTrees([]string{ProjectsTree})
	return s, data, proj, sec
}

func TestSecondaryTreesDefaultAndChoice(t *testing.T) {
	s, _, _ := mirrorFixture(t)
	if got := s.SecondaryTrees(); !sameTrees(got, mirroredTrees) {
		t.Fatalf("default trees = %v, want %v", got, mirroredTrees)
	}
	s.SetSecondaryTrees([]string{ProjectsTree, "bogus", originalsTree, ProjectsTree})
	if got, want := s.SecondaryTrees(), []string{originalsTree, ProjectsTree}; !sameTrees(got, want) {
		t.Fatalf("trees = %v, want %v (choice order, known only, no duplicates)", got, want)
	}
	s.SetSecondaryTrees(nil)
	if got := s.SecondaryTrees(); !sameTrees(got, mirroredTrees) {
		t.Fatalf("nil trees = %v, want the default", got)
	}
}

func TestSecondaryChangedTreesSyncAgain(t *testing.T) {
	s, _, _ := mirrorFixture(t)
	s.lastFullSync.Store(1)
	s.SetSecondaryTrees([]string{ProjectsTree})
	if s.lastFullSync.Load() != 0 {
		t.Fatal("a changed choice must be synced in full")
	}
	s.lastFullSync.Store(1)
	s.SetSecondaryTrees([]string{ProjectsTree})
	if s.lastFullSync.Load() != 1 {
		t.Fatal("the same choice again must not force a sync")
	}
}

// Only the chosen trees are copied: with projects alone, originals and
// WeChat media stay out of the secondary folder, uploads too.
func TestSecondaryProjectsOnlySkipsDataTrees(t *testing.T) {
	s, data, proj, sec := projectsFixture(t)
	past := time.Now().Add(-time.Hour)
	writeAt(t, filepath.Join(data, "originals", "2024", "05", "a.jpg"), "photo", past)
	writeAt(t, filepath.Join(data, WechatMediaDirName, "ab", "x.pdf"), "pdf", past)
	writeAt(t, filepath.Join(proj, "app", "main.go"), "package main", past)

	s.SyncToSecondary()
	for _, tree := range []string{"originals", WechatMediaDirName} {
		if _, err := os.Stat(filepath.Join(sec, tree)); !os.IsNotExist(err) {
			t.Fatalf("%s copied although not chosen (err=%v)", tree, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(sec, ProjectsTree, "app", "main.go")); err != nil || string(b) != "package main" {
		t.Fatalf("project file = %q, %v", b, err)
	}
	if _, ok := s.mirrorRel(filepath.Join(data, WechatMediaDirName, "ab", "x.pdf")); ok {
		t.Fatal("a WeChat media file must not be queued when wechat-media is not chosen")
	}
}

// The project copy is exact: hidden files (.git), symlinks as symlinks,
// modes and times kept, and what is gone from the source removed.
func TestSecondaryProjectsExactCopy(t *testing.T) {
	s, _, proj, sec := projectsFixture(t)
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeAt(t, filepath.Join(proj, "repo", ".git", "HEAD"), "ref: refs/heads/main", past)
	writeAt(t, filepath.Join(proj, "repo", "run.sh"), "#!/bin/sh", past)
	if err := os.Chmod(filepath.Join(proj, "repo", "run.sh"), 0755); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(proj, "repo", "old.txt"), "old", past)
	writeAt(t, filepath.Join(proj, "web", "index.html"), "<p>", past)
	if err := os.Symlink(filepath.Join(proj, "web"), filepath.Join(proj, "repo", "web-link")); err != nil {
		t.Fatal(err)
	}

	s.SyncToSecondary()
	dst := filepath.Join(sec, ProjectsTree)
	if b, err := os.ReadFile(filepath.Join(dst, "repo", ".git", "HEAD")); err != nil || len(b) == 0 {
		t.Fatalf(".git/HEAD not copied: %q, %v", b, err)
	}
	info, err := os.Stat(filepath.Join(dst, "repo", "run.sh"))
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("run.sh mode = %v, %v; want 0755", info.Mode(), err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("run.sh mtime = %v, want %v", info.ModTime(), past)
	}
	if link, err := os.Readlink(filepath.Join(dst, "repo", "web-link")); err != nil || link != filepath.Join(proj, "web") {
		t.Fatalf("symlink = %q, %v", link, err)
	}

	// Gone from the source: gone from the copy. Changed: copied again.
	os.Remove(filepath.Join(proj, "repo", "old.txt"))
	os.RemoveAll(filepath.Join(proj, "web"))
	writeAt(t, filepath.Join(proj, "repo", "run.sh"), "#!/bin/sh\necho hi", past.Add(time.Minute))
	s.SyncToSecondary()
	for _, rel := range []string{"repo/old.txt", "web"} {
		if _, err := os.Lstat(filepath.Join(dst, rel)); !os.IsNotExist(err) {
			t.Fatalf("%s should be removed from the copy (err=%v)", rel, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "repo", "run.sh")); string(b) != "#!/bin/sh\necho hi" {
		t.Fatalf("changed run.sh not copied again: %q", b)
	}
}

// An unreadable project root (its drive unplugged) leaves the copy alone.
func TestSecondaryProjectsMissingRootKeepsCopy(t *testing.T) {
	s, _, proj, sec := projectsFixture(t)
	writeAt(t, filepath.Join(proj, "a", "keep.txt"), "keep", time.Now().Add(-time.Hour))
	s.SyncToSecondary()
	kept := filepath.Join(sec, ProjectsTree, "a", "keep.txt")
	if _, err := os.Stat(kept); err != nil {
		t.Fatal(err)
	}
	s.SetProjectsDir(filepath.Join(proj, "unplugged"))
	s.SyncToSecondary()
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("copy emptied while the project root was missing: %v", err)
	}
}

// Project folders are never queued file by file, so in immediate mode the
// nightly pass still runs when projects are chosen.
func TestSecondaryProjectsNightlyInImmediateMode(t *testing.T) {
	s, _, _, sec := projectsFixture(t)
	s.SetSecondaryBackup(sec, true, SecondaryModeImmediate)
	s.SetHomeLocation(func() *time.Location { return time.UTC })
	night := time.Date(2026, 11, 21, 3, 0, 0, 0, time.UTC)
	s.lastFullSync.Store(night.Add(-24 * time.Hour).UnixNano())
	if !s.idleSyncDue(night) {
		t.Fatal("nightly pass should run in immediate mode when projects are kept")
	}
	s.SetSecondaryTrees([]string{originalsTree})
	s.lastFullSync.Store(night.Add(-24 * time.Hour).UnixNano())
	if s.idleSyncDue(night) {
		t.Fatal("immediate mode without projects keeps its old behavior: no nightly pass")
	}
}

// The 素材区 is mirrored only when its owner asks for it: a node that never
// chose anything ("everything") must not start copying it.
func TestMaterialsAreMirroredOnlyWhenChosen(t *testing.T) {
	s, data, _ := mirrorFixture(t)
	if !ValidSecondaryTree(MaterialsDirName) {
		t.Fatal("materials cannot be chosen")
	}
	p := filepath.Join(data, MaterialsDirName, "惯导", "a.mp4")
	if _, ok := s.mirrorRel(p); ok {
		t.Fatal("materials are in the default choice")
	}
	s.SetSecondaryTrees([]string{MaterialsDirName})
	if _, ok := s.mirrorRel(p); !ok {
		t.Fatal("chosen, and still not mirrored")
	}
	if _, ok := s.mirrorRel(filepath.Join(data, "material-cache", "thumbs", "1.jpg")); ok {
		t.Fatal("covers are mirrored; they can be made again")
	}
}
