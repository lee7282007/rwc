package materials

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func scan(t *testing.T, s *Store) ScanResult {
	t.Helper()
	r, err := s.Rescan(owner)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func onlyLive(t *testing.T, s *Store) *model.Material {
	t.Helper()
	ms, err := s.DB.LiveMaterials("")
	if err != nil || len(ms) != 1 {
		t.Fatalf("%d live, %v", len(ms), err)
	}
	return ms[0]
}

func TestRescanAddsOnceAndSkipsOthers(t *testing.T) {
	s, data := newStore(t)
	if r := scan(t, s); r != (ScanResult{}) {
		t.Fatalf("no materials folder yet = %+v", r)
	}
	write(t, data, "materials/惯导/a.mp4", "a")
	write(t, data, "materials/惯导/实拍/b.png", "b")
	write(t, data, "materials/惯导/copy/b.png", "b") // 同样内容，两份都要
	write(t, data, "materials/惯导/说明.txt", "x")
	write(t, data, "materials/.incoming/c.png", "c")
	write(t, data, "materials/惯导/._a.mp4", "x")
	if r := scan(t, s); r.Added != 3 || r.Skipped != 1 {
		t.Fatalf("first = %+v", r)
	}
	if r := scan(t, s); r != (ScanResult{Skipped: 1}) {
		t.Fatalf("second = %+v", r)
	}
	fs, err := s.Folders(owner)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]model.MaterialFolder{}
	for _, f := range fs {
		got[f.Folder] = f
	}
	if len(fs) != 3 || got["惯导"].Count != 1 || got["惯导"].Skipped != 1 || got["惯导/实拍"].Count != 1 {
		t.Fatalf("folders = %+v", fs)
	}
}

func TestRescanAddsMoreThanOneBatch(t *testing.T) {
	s, data := newStore(t)
	for i := range scanBatch + 3 {
		write(t, data, fmt.Sprintf("materials/%04d.png", i), "x")
	}
	if r := scan(t, s); r.Added != scanBatch+3 {
		t.Fatalf("added = %+v", r)
	}
}

func TestRescanKeepsIDWhenMoved(t *testing.T) {
	for _, hashed := range []bool{false, true} {
		s, data := newStore(t)
		p := write(t, data, "materials/a/x.mp4", "same size 1")
		write(t, data, "materials/a/y.mp4", "same size 2")
		scan(t, s)
		before, _ := s.DB.LiveMaterials(owner)
		name := "x.mp4"
		if hashed { // then even a new name and time are recognised
			sum, _ := hashFile(p)
			if err := s.DB.SetMaterialSHA(before[0].ID, sum, before[0].Size, before[0].MtimeMS); err != nil {
				t.Fatal(err)
			}
			name = "z.mp4"
			later := time.Now().Add(time.Hour)
			os.Chtimes(p, later, later)
		}
		os.MkdirAll(filepath.Join(data, "materials/b"), 0o755)
		if err := os.Rename(p, filepath.Join(data, "materials/b", name)); err != nil {
			t.Fatal(err)
		}
		if r := scan(t, s); r.Moved != 1 || r.Added != 0 || r.Gone != 0 {
			t.Fatalf("hashed %v: move = %+v", hashed, r)
		}
		m, err := s.DB.GetMaterial(owner, before[0].ID)
		if err != nil || m.Folder != "b" || m.Name != name {
			t.Fatalf("moved = %+v, %v", m, err)
		}
	}
}

// On a Mac's drive the old path still opens the renamed file.
func TestRescanCaseOnlyRename(t *testing.T) {
	s, data := newStore(t)
	p := write(t, data, "materials/a.mp4", "a")
	scan(t, s)
	id := onlyLive(t, s).ID
	if err := os.Rename(p, filepath.Join(data, "materials/A.mp4")); err != nil {
		t.Fatal(err)
	}
	scan(t, s)
	if m := onlyLive(t, s); m.Name != "A.mp4" {
		t.Fatalf("after rename = %+v (was #%d)", m, id)
	}
}

func TestRescanNeverDeletesWhenDriveIsAway(t *testing.T) {
	s, data := newStore(t)
	write(t, data, "materials/sub/a.mp4", "a")
	scan(t, s)
	root := filepath.Join(data, "materials")
	os.Rename(root, root+"-away") // 盘掉了：整个文件夹不见
	if _, err := s.Rescan(owner); err == nil {
		t.Fatal("scan of a missing folder succeeded")
	}
	onlyLive(t, s)
	os.Mkdir(root, 0o755) // 空的挂载点
	s.Usable = func() bool { return false }
	if _, err := s.Rescan(owner); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("drive not usable = %v", err)
	}
	onlyLive(t, s)
	// The drive goes away after the walk began: still there at the first
	// look, away at the one before a row is touched.
	looks := 0
	s.Usable = func() bool { looks++; return looks == 1 }
	if _, err := s.Rescan(owner); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("drive away during the scan = %v", err)
	}
	onlyLive(t, s)
}

func TestRescanLeavesAFolderItCannotReadAlone(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	s, data := newStore(t)
	write(t, data, "materials/sub/a.mp4", "a")
	scan(t, s)
	sub := filepath.Join(data, "materials/sub")
	os.Chmod(sub, 0)
	defer os.Chmod(sub, 0o755)
	if r := scan(t, s); r.Gone != 0 {
		t.Fatalf("unreadable folder = %+v", r)
	}
	onlyLive(t, s)
}

func TestRescanSeesDeletedAndChangedFiles(t *testing.T) {
	s, data := newStore(t)
	p := write(t, data, "materials/a.mp4", "a")
	write(t, data, "materials/b.mp4", "bb")
	scan(t, s)
	os.Remove(p)
	write(t, data, "materials/b.mp4", "bbb")
	if r := scan(t, s); r.Gone != 1 || r.Changed != 1 {
		t.Fatalf("scan = %+v", r)
	}
	if m := onlyLive(t, s); m.Size != 3 {
		t.Fatalf("changed = %+v", m)
	}
}

// Another user's materials are theirs after a scan too, moved or not.
func TestRescanKeepsOtherUsersMaterials(t *testing.T) {
	s, data := newStore(t)
	p := write(t, data, "materials/a.mp4", "a")
	if _, err := s.Rescan("u2"); err != nil {
		t.Fatal(err)
	}
	if r := scan(t, s); r != (ScanResult{}) {
		t.Fatalf("scan for the owner = %+v", r)
	}
	os.Rename(p, filepath.Join(data, "materials/c.mp4"))
	if err := os.Chtimes(filepath.Join(data, "materials/c.mp4"), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	sum, _ := hashFile(filepath.Join(data, "materials/c.mp4"))
	m := onlyLive(t, s)
	s.DB.SetMaterialSHA(m.ID, sum, m.Size, m.MtimeMS)
	scan(t, s)
	if m := onlyLive(t, s); m.OwnerUserID != "u2" || m.Name != "c.mp4" {
		t.Fatalf("after a move = %+v", m)
	}
}

func TestScanningOnlyWhileItScans(t *testing.T) {
	s, _ := newStore(t)
	during := false
	s.Usable = func() bool { during = during || s.Scanning(); return true }
	scan(t, s)
	if !during || s.Scanning() {
		t.Fatalf("during = %v, after = %v", during, s.Scanning())
	}
}
