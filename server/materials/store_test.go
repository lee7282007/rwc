package materials

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
)

const owner = "u1"

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	data := t.TempDir()
	return &Store{DB: db, DataDir: func() string { return data }, NodeOwner: func() string { return owner }}, data
}

func write(t *testing.T, data, rel, body string) string {
	t.Helper()
	p := filepath.Join(data, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func exists(data, rel string) bool {
	_, err := os.Lstat(filepath.Join(data, filepath.FromSlash(rel)))
	return err == nil
}

func TestKind(t *testing.T) {
	for name, want := range map[string]string{"a.MP4": "video", "a.weba": "audio", "a.HEIC": "image", "a.ts": "", "a.pdf": "", "a": ""} {
		if got := Kind(name); got != want {
			t.Errorf("Kind(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestPutMoveDeleteUndelete(t *testing.T) {
	s, data := newStore(t)
	a, err := s.Put(owner, "惯导/实拍", "a.mp4", strings.NewReader("one"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Put(owner, "惯导/实拍", "a.mp4", strings.NewReader("two"))
	if err != nil || b.Name != "a (2).mp4" {
		t.Fatalf("same name = %+v, %v", b, err)
	}
	if _, err := s.Put(owner, "", "a.exe", strings.NewReader("x")); !errors.Is(err, ErrNotMedia) {
		t.Fatalf("not media = %v", err)
	}
	if _, err := s.Move(owner, a.ID, a.Folder, b.Name); !errors.Is(err, ErrExists) {
		t.Fatalf("move onto another = %v", err)
	}
	m, err := s.Move(owner, a.ID, "惯导/成片", "开场")
	if err != nil || m.ID != a.ID || m.RelPath != "materials/惯导/成片/开场.mp4" {
		t.Fatalf("move = %+v, %v", m, err)
	}
	// Only the case changes: the same file on a Mac's drive, not a clash.
	if m, err = s.Move(owner, a.ID, m.Folder, "开场A.mp4"); err != nil {
		t.Fatal(err)
	}
	if m, err = s.Move(owner, a.ID, m.Folder, "开场a.mp4"); err != nil || m.Name != "开场a.mp4" {
		t.Fatalf("case only = %+v, %v", m, err)
	}
	if err := s.Delete(owner, a.ID); err != nil {
		t.Fatal(err)
	}
	if exists(data, "materials/惯导/成片/开场a.mp4") {
		t.Fatal("deleted file still in place")
	}
	m, err = s.Undelete(owner, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(data, filepath.FromSlash(m.RelPath)))
	if string(got) != "one" {
		t.Fatalf("content after undelete = %q", got)
	}
	if err := s.MoveFolder(owner, "惯导", "惯导/里面"); err == nil {
		t.Fatal("a folder was moved into itself")
	}
	if err := s.MoveFolder(owner, "惯导", "惯性导航"); err != nil {
		t.Fatal(err)
	}
	m, _ = s.DB.GetMaterial(owner, a.ID)
	if m.Folder != "惯性导航/成片" || !exists(data, m.RelPath) {
		t.Fatalf("folder after rename = %+v", m)
	}
	s.MakeFolder("空的")
	if err := s.MoveFolder(owner, "空的", "惯性导航"); !errors.Is(err, ErrExists) {
		t.Fatalf("onto a folder that is there = %v", err)
	}
}

func TestEmptyTrash(t *testing.T) {
	s, data := newStore(t)
	a, _ := s.Put(owner, "", "a.mp4", strings.NewReader("one"))
	b, _ := s.Put(owner, "", "b.mp4", strings.NewReader("two"))
	s.Delete(owner, a.ID)
	// Taken out in Finder, then something else put at that place.
	if err := s.DB.MarkMaterialDeleted(b.ID, b.RelPath, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undelete(owner, b.ID); !errors.Is(err, ErrFileGone) {
		t.Fatalf("undelete of a file deleted in Finder = %v", err)
	}
	if n, err := s.EmptyTrash(time.Now().AddDate(0, 0, TrashDays-1)); n != 0 || err != nil {
		t.Fatalf("too early = %d, %v", n, err)
	}
	if n, err := s.EmptyTrash(time.Now().AddDate(0, 0, TrashDays+1)); n != 2 || err != nil {
		t.Fatalf("emptied = %d, %v", n, err)
	}
	if exists(data, trashRel(a)) || !exists(data, "materials/b.mp4") {
		t.Fatal("the trash keeps its file, or a file in materials/ was removed")
	}
}

// Folders put there by hand keep names CleanFolder would change, and must
// still be usable.
func TestHandMadeFolderNames(t *testing.T) {
	s, data := newStore(t)
	write(t, data, "materials/实拍  2026./a.mp4", "a")
	scan(t, s)
	m, err := s.Put(owner, "实拍  2026.", "b.mp4", strings.NewReader("b"))
	if err != nil || m.Folder != "实拍  2026." {
		t.Fatalf("put = %+v, %v", m, err)
	}
	if err := s.MoveFolder(owner, "实拍  2026.", "实拍"); err != nil {
		t.Fatal(err)
	}
	if ms, _ := s.DB.ListMaterials(database.MaterialFilter{Owner: owner, Folder: "实拍"}); len(ms) != 2 {
		t.Fatalf("%d after rename", len(ms))
	}
}

func TestOtherUsersFolders(t *testing.T) {
	s, _ := newStore(t)
	s.Put(owner, "共用", "a.mp4", strings.NewReader("a"))
	s.Put("u2", "共用", "b.mp4", strings.NewReader("b"))
	s.Put(owner, "我的", "c.mp4", strings.NewReader("c"))
	s.MakeFolder("空的")
	if err := s.MoveFolder("u2", "共用", "x"); !errors.Is(err, ErrShared) {
		t.Fatalf("a folder with someone else's = %v", err)
	}
	if err := s.MoveFolder("u2", "空的", "x"); !errors.Is(err, ErrNoFolder) {
		t.Fatalf("a folder not listed for them = %v", err)
	}
	if fs, _ := s.Folders("u2"); len(fs) != 1 || fs[0].Folder != "共用" || fs[0].Count != 1 {
		t.Fatalf("u2 sees %+v", fs)
	}
	if fs, _ := s.Folders(owner); len(fs) != 3 {
		t.Fatalf("the owner sees %+v", fs)
	}
}

func TestAbsStaysInside(t *testing.T) {
	s, data := newStore(t)
	outside := t.TempDir()
	secret := write(t, outside, "secret.png", "s")
	if err := os.MkdirAll(filepath.Join(data, "materials"), 0o755); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{"link.png": secret, "dir": outside, "nowhere.png": filepath.Join(outside, "new.png")} {
		if err := os.Symlink(to, filepath.Join(data, "materials", link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"", "../x.png", "/etc/passwd", "materials/../documents/a.png", "materials/link.png",
		"materials/dir/secret.png", "materials/dir/a/b/new.png", "materials/nowhere.png", "documents/a.png"} {
		if _, err := s.Abs(rel); !errors.Is(err, ErrOutside) {
			t.Errorf("Abs(%q) = %v", rel, err)
		}
	}
	if m, err := s.Put(owner, "dir", "x.png", strings.NewReader("x")); err == nil {
		t.Errorf("wrote through a link: %+v", m)
	}
	if exists(outside, "x.png") {
		t.Error("a file was written outside materials/")
	}
}

func TestNothingIsWrittenWhileTheDriveIsAway(t *testing.T) {
	s, data := newStore(t)
	a, _ := s.Put(owner, "", "a.mp4", strings.NewReader("a"))
	s.Usable = func() bool { return false }
	_, putErr := s.Put(owner, "", "b.mp4", strings.NewReader("b"))
	_, moveErr := s.Move(owner, a.ID, "x", "a.mp4")
	for what, err := range map[string]error{"put": putErr, "move": moveErr, "delete": s.Delete(owner, a.ID), "folder": s.MakeFolder("x")} {
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s = %v", what, err)
		}
	}
	s.Usable = nil
	os.RemoveAll(data) // the drive and its mount point are gone
	if _, err := s.Put(owner, "", "b.mp4", strings.NewReader("b")); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no data folder = %v", err)
	}
	if exists(data, "") {
		t.Error("the data folder was made again on the bare mount point")
	}
}
