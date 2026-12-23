package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// mirrorFixture is a storage whose secondary backup points at sec.
func mirrorFixture(t *testing.T) (s *Storage, data, sec string) {
	t.Helper()
	data, sec = t.TempDir(), t.TempDir()
	s, err := New(data)
	if err != nil {
		t.Fatal(err)
	}
	s.SetSecondaryBackup(sec, true, SecondaryModeIdle)
	return s, data, sec
}

func writeAt(t *testing.T, path, body string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestSecondarySyncIncludesWechatMedia(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	past := time.Now().Add(-time.Hour)
	writeAt(t, filepath.Join(data, WechatMediaDirName, "ab", "abc.pdf"), "file", past)
	writeAt(t, filepath.Join(data, WechatMediaDirName, "index", "wechat.db"), "snapshot", past)

	s.SyncToSecondary()
	for _, rel := range []string{"ab/abc.pdf", "index/wechat.db"} {
		if b, err := os.ReadFile(filepath.Join(sec, WechatMediaDirName, rel)); err != nil || len(b) == 0 {
			t.Fatalf("secondary copy of %s = %q, %v", rel, b, err)
		}
	}
}

// A database snapshot is rewritten in place, often at the same size; the
// mirror must notice it is newer and copy it again.
func TestSecondarySyncRecopiesFileRewrittenAtSameSize(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	snap := filepath.Join(data, WechatMediaDirName, "index", "wechat.db")
	writeAt(t, snap, "AAAA", time.Now().Add(-time.Hour))
	s.SyncToSecondary()
	if !s.secondaryUpToDate(sec) {
		t.Fatal("secondary should be up to date right after a sync")
	}

	writeAt(t, snap, "BBBB", time.Now().Add(time.Hour))
	if s.secondaryUpToDate(sec) {
		t.Fatal("a newer same-size file must make the secondary out of date")
	}
	s.SyncToSecondary()
	if b, err := os.ReadFile(filepath.Join(sec, WechatMediaDirName, "index", "wechat.db")); err != nil || string(b) != "BBBB" {
		t.Fatalf("secondary snapshot = %q, %v; want the rewritten content", b, err)
	}
}

// Files still being written are hidden (".media-*", ".wechat.db.tmp"); the
// mirror must neither copy them nor count them as missing.
func TestSecondarySyncSkipsHiddenTempFiles(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	past := time.Now().Add(-time.Hour)
	writeAt(t, filepath.Join(data, WechatMediaDirName, "ab", ".media-123"), "partial", past)
	writeAt(t, filepath.Join(data, WechatMediaDirName, "index", ".wechat.db.tmp"), "partial", past)
	if !s.secondaryUpToDate(sec) {
		t.Fatal("hidden temp files must not make the secondary out of date")
	}
	s.SyncToSecondary()
	for _, rel := range []string{"ab/.media-123", "index/.wechat.db.tmp"} {
		if _, err := os.Stat(filepath.Join(sec, WechatMediaDirName, rel)); !os.IsNotExist(err) {
			t.Fatalf("temp file %s was mirrored (err %v)", rel, err)
		}
	}
}

// The main database's snapshot lives in <data_dir>/databases; the secondary
// backup keeps a copy of it and leaves its hidden temp file alone.
func TestSecondarySyncIncludesDatabases(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	past := time.Now().Add(-time.Hour)
	writeAt(t, filepath.Join(data, DatabasesDirName, "rwc.db"), "SQLite format 3\x00", past)
	writeAt(t, filepath.Join(data, DatabasesDirName, ".rwc.db.tmp"), "partial", past)
	if s.secondaryUpToDate(sec) {
		t.Fatal("a snapshot missing from the secondary must make it out of date")
	}

	s.SyncToSecondary()
	if b, err := os.ReadFile(filepath.Join(sec, "databases", "rwc.db")); err != nil || string(b) != "SQLite format 3\x00" {
		t.Fatalf("secondary copy of databases/rwc.db = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(sec, "databases", ".rwc.db.tmp")); !os.IsNotExist(err) {
		t.Fatalf("temp file databases/.rwc.db.tmp was mirrored (err %v)", err)
	}
	if !s.secondaryUpToDate(sec) {
		t.Fatal("secondary should be up to date right after a sync")
	}
}

// A hidden folder is a working folder: older nodes kept plaintext copies of
// WeChat's voice database in wechat-media/.voice-tmp. The files inside it
// have ordinary names, yet the mirror must neither copy them nor count them
// as missing.
func TestSecondarySyncSkipsHiddenFolders(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	past := time.Now().Add(-time.Hour)
	writeAt(t, filepath.Join(data, WechatMediaDirName, ".voice-tmp", "media-1.plain"), "plaintext", past)
	writeAt(t, filepath.Join(data, WechatMediaDirName, ".voice-tmp", "shard-1", "plain.db"), "plaintext", past)
	writeAt(t, filepath.Join(data, "originals", "2024", ".work", "a.jpg"), "partial", past)
	if !s.secondaryUpToDate(sec) {
		t.Fatal("files inside hidden folders must not make the secondary out of date")
	}
	writeAt(t, filepath.Join(data, WechatMediaDirName, "ab", "abc.silk"), "voice", past)
	if s.secondaryUpToDate(sec) {
		t.Fatal("a regular file missing from the secondary must make it out of date")
	}

	s.SyncToSecondary()
	if b, err := os.ReadFile(filepath.Join(sec, WechatMediaDirName, "ab", "abc.silk")); err != nil || string(b) != "voice" {
		t.Fatalf("secondary copy of ab/abc.silk = %q, %v", b, err)
	}
	for _, rel := range []string{filepath.Join(WechatMediaDirName, ".voice-tmp"), filepath.Join("originals", "2024", ".work")} {
		if _, err := os.Stat(filepath.Join(sec, rel)); !os.IsNotExist(err) {
			t.Fatalf("hidden folder %s was mirrored (err %v)", rel, err)
		}
	}
	if !s.secondaryUpToDate(sec) {
		t.Fatal("secondary should be up to date right after a sync")
	}
}

// Older nodes kept plaintext copies of WeChat's voice database in
// wechat-media/.voice-tmp, mirrored that folder, and the mirror never
// deletes, so the copies stayed on the secondary. A sync removes exactly that
// folder there, and nothing else: other hidden folders (a user's, a tool's or
// a NAS's, at any depth, even one with the same name elsewhere), regular files
// (even ones the source no longer has), hidden files, anything outside the
// mirrored trees, the source's own folder, and whatever a symlink points at
// all stay.
func TestSecondarySyncRemovesTheVoiceTempFolderAnOlderMirrorCopied(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	past := time.Now().Add(-time.Hour)
	source := filepath.Join(data, WechatMediaDirName, ".voice-tmp", "media-1.plain")
	writeAt(t, source, "plaintext", past)
	stale := filepath.Join(sec, WechatMediaDirName, ".voice-tmp")
	for _, f := range []string{
		"media-1550741967.plain", "media-1550741967.plain-wal", "media-1550741967.plain-shm",
		"media-1550741967.plain-journal", "media-1550741967.plain.enc",
		"._media-1550741967.plain", "._media-1550741967.plain-shm", "._media-1550741967.plain-wal",
		"media-3383016394.plain.tmp", // a copy the mirror was cut off writing
		".DS_Store",
	} {
		writeAt(t, filepath.Join(stale, f), "plaintext", past)
	}
	kept := []string{
		filepath.Join("originals", "2024", "05", ".work", "x.jpg"),
		filepath.Join(WechatMediaDirName, ".audit", "note.txt"),
		filepath.Join(WechatMediaDirName, "ab", ".voice-tmp", "media-2.plain"),
		filepath.Join(WechatMediaDirName, "ab", "old.silk"), // gone from the source; the mirror keeps it
		filepath.Join(WechatMediaDirName, "ab", ".DS_Store"),
		filepath.Join("originals", "2024", "05", "._a.jpg"),
		filepath.Join(".voice-tmp", "media-3.plain"), // outside the mirrored trees
		filepath.Join(".hidden-outside-trees", "keep.txt"),
	}
	for _, rel := range kept {
		writeAt(t, filepath.Join(sec, rel), "keep", past)
	}
	emptyHidden := filepath.Join(sec, RecordingsDirName, ".tmp")
	if err := os.MkdirAll(emptyHidden, 0755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	writeAt(t, filepath.Join(outside, "keep.txt"), "keep", past)
	link := filepath.Join(sec, WechatMediaDirName, ".linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	s.SyncToSecondary()
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale %s is still on the secondary (err %v)", stale, err)
	}
	if _, err := os.Stat(filepath.Join(sec, WechatMediaDirName)); err != nil {
		t.Fatalf("the tree holding the stale folder was removed: %v", err)
	}
	for _, rel := range kept {
		if _, err := os.Stat(filepath.Join(sec, rel)); err != nil {
			t.Fatalf("%s was removed: %v", rel, err)
		}
	}
	if _, err := os.Stat(emptyHidden); err != nil {
		t.Fatalf("empty hidden folder was removed: %v", err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("hidden symlink was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Fatalf("symlink target was removed: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("the source's own hidden folder was touched: %v", err)
	}
}

// The stale folder is removed only when it holds nothing but what the old
// voice export made: its plaintext copies, their sidecars, macOS metadata, and
// the mirror's own partial copies of them. Anything else in it (a file, a
// folder, even one named like a plaintext) means someone else uses the folder,
// so all of it stays. A .voice-tmp that is a symlink stays with its target.
func TestSecondarySyncKeepsAVoiceTempFolderHoldingAnythingElse(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	for _, extra := range []string{
		"notes.txt",
		"media-1.plain.bak",
		"media-x.plain",
		"amedia-1.plain",
		filepath.Join("shard-1", "plain.db"),
		filepath.Join("media-2.plain", "inside"),
	} {
		s, _, sec := mirrorFixture(t)
		folder := filepath.Join(sec, WechatMediaDirName, ".voice-tmp")
		plain := filepath.Join(folder, "media-1.plain")
		writeAt(t, plain, "plaintext", past)
		writeAt(t, filepath.Join(folder, extra), "keep", past)
		s.SyncToSecondary()
		for _, path := range []string{plain, filepath.Join(folder, extra)} {
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("with %s in the folder, %s was removed: %v", extra, path, err)
			}
		}
	}

	s, _, sec := mirrorFixture(t)
	outside := t.TempDir()
	target := filepath.Join(outside, "media-1.plain")
	writeAt(t, target, "plaintext", past)
	link := filepath.Join(sec, WechatMediaDirName, ".voice-tmp")
	if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	s.SyncToSecondary()
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("symlinked .voice-tmp was removed: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("what the symlinked .voice-tmp points at was removed: %v", err)
	}
}

// When the secondary folder is the data folder, sits inside it, or points at
// it through a symlink, its .voice-tmp may be the data folder's own: the sync
// removes nothing.
func TestSecondarySyncKeepsHiddenFoldersWhenSecondaryOverlapsData(t *testing.T) {
	data := t.TempDir()
	s, err := New(data)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	live := filepath.Join(data, WechatMediaDirName, ".voice-tmp", "media-1.plain")
	writeAt(t, live, "plaintext", past)
	inside := filepath.Join(data, "mirror")
	nested := filepath.Join(inside, WechatMediaDirName, ".voice-tmp", "media-1.plain")
	writeAt(t, nested, "plaintext", past)
	link := filepath.Join(t.TempDir(), "secondary")
	if err := os.Symlink(data, link); err != nil {
		t.Fatal(err)
	}

	for _, sec := range []string{data, inside, link} {
		s.SetSecondaryBackup(sec, true, SecondaryModeIdle)
		s.SyncToSecondary()
		for _, path := range []string{live, nested} {
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("secondary %s: %s was removed: %v", sec, path, err)
			}
		}
	}
}

// On a case-insensitive file system (APFS and exFAT as macOS formats them) a
// secondary spelled …/data is the data folder …/Data, although the two paths
// differ as strings. The overlap check compares the folders themselves, so
// the sync removes nothing there either.
func TestSecondarySyncKeepsHiddenFoldersWhenSecondaryIsTheDataFolderInAnotherCase(t *testing.T) {
	parent := t.TempDir()
	data := filepath.Join(parent, "Data")
	s, err := New(data)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "data")
	if _, err := os.Stat(alias); err != nil {
		t.Skip("case-sensitive file system: no other spelling of the data folder")
	}
	past := time.Now().Add(-time.Hour)
	live := filepath.Join(data, WechatMediaDirName, ".voice-tmp", "media-1.plain")
	writeAt(t, live, "plaintext", past)
	nested := filepath.Join(data, "mirror", WechatMediaDirName, ".voice-tmp", "media-1.plain")
	writeAt(t, nested, "plaintext", past)

	for _, sec := range []string{alias, filepath.Join(parent, "DATA", "mirror")} {
		s.SetSecondaryBackup(sec, true, SecondaryModeIdle)
		s.SyncToSecondary()
		for _, path := range []string{live, nested} {
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("secondary %s: %s was removed: %v", sec, path, err)
			}
		}
	}
}

// The stale folder is removed once per secondary folder: once a sync has
// checked a secondary, the mirror cannot have made a new one there. Pointing
// the backup at another folder checks that one. A secondary that is not there
// (its drive unplugged) has not been checked, so a later sync checks it.
func TestSecondarySyncRemovesTheVoiceTempFolderOncePerSecondary(t *testing.T) {
	s, _, sec := mirrorFixture(t)
	past := time.Now().Add(-time.Hour)
	first := filepath.Join(sec, WechatMediaDirName, ".voice-tmp", "media-1.plain")
	writeAt(t, first, "plaintext", past)
	s.SyncToSecondary()
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("stale copy survived the first sync (err %v)", err)
	}
	writeAt(t, first, "plaintext", past)
	s.SyncToSecondary()
	if _, err := os.Stat(first); err != nil {
		t.Fatalf("a later sync checked the secondary again: %v", err)
	}

	unplugged := filepath.Join(t.TempDir(), "renwocun")
	s.SetSecondaryBackup(unplugged, true, SecondaryModeIdle)
	s.SyncToSecondary()
	second := filepath.Join(unplugged, WechatMediaDirName, ".voice-tmp", "media-2.plain")
	writeAt(t, second, "plaintext", past)
	s.SyncToSecondary()
	if _, err := os.Stat(second); !os.IsNotExist(err) {
		t.Fatalf("stale copy on a secondary that was missing at the first sync survived (err %v)", err)
	}
}
