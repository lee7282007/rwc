package documents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

const owner = "u1"

func newStore(t *testing.T) (*Store, string, *[]string) {
	t.Helper()
	data := t.TempDir()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var mirrored []string
	s := &Store{DB: db, DataDir: func() string { return data }, Mirror: func(abs string) { mirrored = append(mirrored, abs) }}
	return s, data, &mirrored
}

func put(t *testing.T, s *Store, folder, name, body string) (*model.Document, string) {
	t.Helper()
	d, outcome, err := s.Put(PutInput{Owner: owner, Folder: folder, Name: name, Author: "test", Body: strings.NewReader(body)})
	if err != nil {
		t.Fatalf("put %s/%s: %v", folder, name, err)
	}
	return d, outcome
}

func read(t *testing.T, data, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(data, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPutCreatesVersionsAndDedups(t *testing.T) {
	s, data, mirrored := newStore(t)

	d, outcome := put(t, s, "合同/2026", "方案.docx", "v1")
	if outcome != Created || d.RelPath != "documents/合同/2026/方案.docx" || d.Rev != 1 || d.Ext != "docx" {
		t.Fatalf("created = %s %+v", outcome, d)
	}
	if read(t, data, d.RelPath) != "v1" || len(*mirrored) != 1 {
		t.Fatalf("file or mirror wrong: %v", *mirrored)
	}

	if _, outcome := put(t, s, "合同/2026", "方案.docx", "v1"); outcome != Unchanged {
		t.Fatalf("same content again = %s", outcome)
	}

	d2, outcome := put(t, s, "合同/2026", "方案.docx", "v2")
	if outcome != Versioned || d2.ID != d.ID || d2.Rev != 2 || d2.TextStatus != model.DocTextPending {
		t.Fatalf("new content = %s %+v", outcome, d2)
	}
	if read(t, data, d.RelPath) != "v2" {
		t.Fatal("current file not replaced")
	}
	vs, err := s.DB.DocumentVersions(d.ID)
	if err != nil || len(vs) != 1 || vs[0].Rev != 1 || read(t, data, vs[0].RelPath) != "v1" || vs[0].Author != "test" {
		t.Fatalf("versions = %+v %v", vs, err)
	}

	dup, outcome := put(t, s, "别处", "副本.docx", "v2")
	if outcome != Duplicate || dup.ID != d.ID || len(dup.Sources) != 1 {
		// the same source (upload, no ref) is recorded once
		t.Fatalf("duplicate = %s %+v", outcome, dup)
	}
	if _, err := os.Stat(filepath.Join(data, "documents", "别处", "副本.docx")); !os.IsNotExist(err) {
		t.Fatal("a duplicate must not be stored twice")
	}

	back, err := s.RestoreVersion(owner, d.ID, 1, "test")
	if err != nil || back.Rev != 3 || read(t, data, back.RelPath) != "v1" {
		t.Fatalf("restore = %+v %v", back, err)
	}
	if vs, _ := s.DB.DocumentVersions(d.ID); len(vs) != 2 {
		t.Fatalf("restoring keeps what it replaced: %d versions", len(vs))
	}
}

func TestPutSourcesAndNames(t *testing.T) {
	s, data, _ := newStore(t)
	if _, _, err := s.Put(PutInput{Owner: owner, Name: "  ..  ", Body: strings.NewReader("x")}); err != ErrBadName {
		t.Fatalf("empty name: %v", err)
	}
	// A file documents/ holds that the rows do not know keeps its place.
	os.MkdirAll(filepath.Join(data, "documents"), 0o755)
	os.WriteFile(filepath.Join(data, "documents", "a.txt"), []byte("stray"), 0o644)
	d, _ := put(t, s, "", "../a.txt", "mine")
	if d.Name != "a (2).txt" || d.Folder != "" {
		t.Fatalf("name = %q folder %q", d.Name, d.Folder)
	}
	d, _, err := s.Put(PutInput{Owner: owner, Folder: "项目归档/rwc", Name: "r.pdf", Source: model.DocSourceProject,
		SourceRef: "rwc:docs/r.pdf", Body: strings.NewReader("pdf")})
	if err != nil {
		t.Fatal(err)
	}
	dup, outcome, _ := s.Put(PutInput{Owner: owner, Name: "r copy.pdf", Source: model.DocSourceUpload, Body: strings.NewReader("pdf")})
	if outcome != Duplicate || dup.ID != d.ID || len(dup.Sources) != 2 {
		t.Fatalf("second source = %s %+v", outcome, dup.Sources)
	}
	list, err := s.DB.ListDocuments(database.DocumentFilter{Owner: owner, SourceRef: "rwc:"})
	if err != nil || len(list) != 1 || list[0].ID != d.ID {
		t.Fatalf("by project = %v %v", list, err)
	}
}

func TestDeleteUndeleteAndEmptyTrash(t *testing.T) {
	s, data, _ := newStore(t)
	d, _ := put(t, s, "f", "a.txt", "one")
	put(t, s, "f", "a.txt", "two") // a version, to see it purged
	if err := s.Delete(owner, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "documents", "f", "a.txt")); !os.IsNotExist(err) {
		t.Fatal("file still in place after delete")
	}
	list, _ := s.DB.ListDocuments(database.DocumentFilter{Owner: owner})
	trash, _ := s.DB.ListDocuments(database.DocumentFilter{Owner: owner, Deleted: true})
	if len(list) != 0 || len(trash) != 1 {
		t.Fatalf("lists after delete: %d live, %d trash", len(list), len(trash))
	}
	// Something else took the name meanwhile.
	put(t, s, "f", "a.txt", "other")
	back, err := s.Undelete(owner, d.ID)
	if err != nil || back.Name != "a (恢复).txt" || read(t, data, back.RelPath) != "two" {
		t.Fatalf("undelete = %+v %v", back, err)
	}

	if err := s.Delete(owner, d.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.EmptyTrash(time.Now()); n != 0 {
		t.Fatal("emptied a fresh deletion")
	}
	if n, err := s.EmptyTrash(time.Now().AddDate(0, 0, TrashDays+1)); err != nil || n != 1 {
		t.Fatalf("empty trash = %d %v", n, err)
	}
	if _, err := s.DB.GetDocument(owner, d.ID); err != database.ErrDocumentNotFound {
		t.Fatalf("purged row still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, VersionsDirName, "1")); !os.IsNotExist(err) {
		t.Fatal("versions of a purged document left behind")
	}
}

func TestRescan(t *testing.T) {
	s, data, _ := newStore(t)
	d, _ := put(t, s, "", "kept.txt", "kept")
	gone, _ := put(t, s, "", "gone.txt", "gone")
	os.Remove(filepath.Join(data, "documents", "gone.txt"))
	os.MkdirAll(filepath.Join(data, "documents", "手放", ".hidden"), 0o755)
	os.WriteFile(filepath.Join(data, "documents", "手放", "新.md"), []byte("by hand"), 0o644)
	os.WriteFile(filepath.Join(data, "documents", "手放", ".hidden", "x.md"), []byte("no"), 0o644)
	later := time.Now().Add(time.Hour)
	os.WriteFile(filepath.Join(data, "documents", "kept.txt"), []byte("edited in place"), 0o644)
	os.Chtimes(filepath.Join(data, "documents", "kept.txt"), later, later)

	added, changed, removed, err := s.Rescan(owner)
	if err != nil || added != 1 || changed != 1 || removed != 1 {
		t.Fatalf("rescan = %d %d %d %v", added, changed, removed, err)
	}
	if got, _ := s.DB.GetDocument(owner, d.ID); got.Rev != 2 || got.Size != int64(len("edited in place")) {
		t.Fatalf("edited = %+v", got)
	}
	if got, _ := s.DB.GetDocument(owner, gone.ID); got.DeletedAt == nil {
		t.Fatal("missing file still listed")
	}
	hand, _ := s.DB.DocumentAt(owner, "手放", "新.md")
	if hand == nil || hand.Source != model.DocSourceDisk {
		t.Fatalf("by hand = %+v", hand)
	}
	if a, c, r, _ := s.Rescan(owner); a+c+r != 0 {
		t.Fatalf("second rescan changed things: %d %d %d", a, c, r)
	}
}

func TestSyncWechat(t *testing.T) {
	s, _, _ := newStore(t)
	sent := time.Date(2026, 5, 3, 10, 0, 0, 0, time.UTC)
	files := []WechatFile{
		{SHA256: "aa", RelPath: "aa/aa.pdf", Name: "通知.pdf", Size: 3, ChatID: "c1@chatroom", ChatName: "工作群", SentAt: sent},
		{SHA256: "bb", RelPath: "bb/bb.docx", Name: "", Size: 4, ChatID: "wxid_x"},
		{SHA256: "aa", RelPath: "aa/aa.pdf", Name: "again.pdf", ChatID: "c2"},
	}
	n, err := s.SyncWechat(owner, files)
	if err != nil || n != 2 {
		t.Fatalf("sync = %d %v", n, err)
	}
	// Newest first: the unnamed one has no send time, so it counts from now.
	list, _ := s.DB.ListDocuments(database.DocumentFilter{Owner: owner, Source: model.DocSourceWechat})
	if len(list) != 2 || list[0].Name != "bb.docx" {
		t.Fatalf("listed = %d, first %q", len(list), list[0].Name)
	}
	list = list[1:]
	if list[0].Name != "通知.pdf" || list[0].RelPath != "wechat-media/aa/aa.pdf" || list[0].SourceName != "工作群" ||
		list[0].SentAt == nil || !list[0].SentAt.Equal(sent) {
		t.Fatalf("listed = %+v", list[0])
	}
	// Hidden by the owner: never listed again, file untouched.
	if err := s.Delete(owner, list[0].ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.SyncWechat(owner, files); n != 0 {
		t.Fatalf("relisted %d", n)
	}
	chats, _ := s.DB.DocumentChats(owner)
	if len(chats) != 1 || chats[0].ChatID != "wxid_x" {
		t.Fatalf("chats = %+v", chats)
	}
}

func TestSearchText(t *testing.T) {
	s, _, _ := newStore(t)
	a, _ := put(t, s, "", "古籍方案.docx", "a")
	b, _ := put(t, s, "", "合同.pdf", "b")
	if err := s.DB.SetDocumentText(b.ID, "甲方：国家图书馆。本合同约定古籍数字化 OCR 服务。", model.DocTextOK); err != nil {
		t.Fatal(err)
	}
	got, err := s.DB.ListDocuments(database.DocumentFilter{Owner: owner, Query: "古籍"})
	if err != nil || len(got) != 2 || got[0].ID != a.ID {
		t.Fatalf("name hit first: %+v %v", got, err)
	}
	if !strings.Contains(got[1].Snippet, "古籍数字化") {
		t.Fatalf("snippet = %q", got[1].Snippet)
	}
	got, _ = s.DB.ListDocuments(database.DocumentFilter{Owner: owner, Query: "OCR 图书馆"})
	if len(got) != 1 || got[0].ID != b.ID {
		t.Fatalf("two words = %+v", got)
	}
	got, _ = s.DB.ListDocuments(database.DocumentFilter{Owner: owner, Query: "100%"})
	if len(got) != 0 {
		t.Fatal("% must be literal")
	}
	if pending, _ := s.DB.DocumentsNeedingText(10); len(pending) != 1 || pending[0].ID != a.ID {
		t.Fatalf("pending = %+v", pending)
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"a/b:c*.docx":   "abc.docx",
		"  .hidden.md ": "hidden.md",
		"报告\t 终稿.pdf":   "报告 终稿.pdf",
		"x.":            "x",
	} {
		if got := CleanName(in); got != want {
			t.Errorf("CleanName(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("长", 200) + ".docx"
	if got := CleanName(long); len([]rune(got)) != maxNameRunes || !strings.HasSuffix(got, ".docx") {
		t.Errorf("long name = %d runes", len([]rune(got)))
	}
	if got := CleanFolder(`/合同\\2026//../x/`); got != "合同/2026/x" {
		t.Errorf("CleanFolder = %q", got)
	}
}

// A scan reading a large file must not hold up the 文档区: uploads and moves
// go on, and what they did is not undone by what the scan saw before.
func TestRescanDoesNotBlockUploads(t *testing.T) {
	s, data, _ := newStore(t)
	moved, _ := put(t, s, "", "old.txt", "stays")
	if err := os.WriteFile(filepath.Join(data, DirName, "big.zip"), []byte("big"), 0o644); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	old := hashFileFn
	hashFileFn = func(p string) (string, int64, error) {
		if filepath.Base(p) == "big.zip" {
			close(started)
			<-release
		}
		return old(p)
	}
	defer func() { hashFileFn = old }()

	scanned := make(chan error, 1)
	go func() { _, _, _, err := s.Rescan(owner); scanned <- err }()
	<-started
	worked := make(chan error, 1)
	go func() {
		_, _, err := s.Put(PutInput{Owner: owner, Name: "a.txt", Body: strings.NewReader("a")})
		if err == nil {
			_, err = s.Move(owner, moved.ID, "新位置", "old.txt")
		}
		worked <- err
	}()
	select {
	case err := <-worked:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("an upload waits for the scan")
	}
	if a, c, g, err := s.Rescan(owner); a+c+g != 0 || err != nil {
		t.Errorf("a second scan meanwhile = %d %d %d, %v", a, c, g, err)
	}
	close(release)
	if err := <-scanned; err != nil {
		t.Fatal(err)
	}
	docs, _ := s.DB.LiveDiskDocuments(owner)
	if len(docs) != 3 {
		t.Fatalf("%d documents, want 3", len(docs))
	}
	if d, err := s.DB.GetDocument(owner, moved.ID); err != nil || d.DeletedAt != nil || d.Folder != "新位置" {
		t.Fatalf("the moved one = %+v, %v", d, err)
	}
}

// A file still being written when it is read is left for the next round.
func TestRescanLeavesAChangingFile(t *testing.T) {
	s, data, _ := newStore(t)
	p := filepath.Join(data, DirName, "a.txt")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("half"), 0o644)
	old := hashFileFn
	defer func() { hashFileFn = old }()
	hashFileFn = func(p string) (string, int64, error) {
		sum, n, err := old(p)
		os.WriteFile(p, []byte("half and more"), 0o644)
		return sum, n, err
	}
	if a, _, _, err := s.Rescan(owner); a != 0 || err != nil {
		t.Fatalf("listed half a file: %d, %v", a, err)
	}
	hashFileFn = old
	if a, _, _, err := s.Rescan(owner); a != 1 || err != nil {
		t.Fatalf("next round = %d, %v", a, err)
	}
}
