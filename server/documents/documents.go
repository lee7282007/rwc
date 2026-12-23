// Package documents keeps the 文档区's files (rwc 文档区与 LLM Wiki 设计,
// 2026-12-08): finished documents, one copy each, under names a person can
// read in Finder:
//
//	<data>/documents/<folder>/<name>               the current version
//	<data>/document-versions/<id>/<rev>-<name>     older versions
//	<data>/.document-trash/<id>-<name>             deleted, emptied after 30 days
//
// documents/ and document-versions/ are trees the secondary backup can keep;
// the hidden trash and the upload staging folder are not. A file received in
// WeChat stays where the WeChat sync put it (wechat-media/); the 文档区 only
// lists it. Rows are kept by package database.
package documents

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

const (
	// DirName holds the current versions, by folder and name.
	DirName = "documents"
	// VersionsDirName holds older versions, by document id.
	VersionsDirName = "document-versions"
	trashDirName    = ".document-trash"
	stagingDirName  = ".document-tmp"
	wechatDirName   = "wechat-media"
	// TrashDays is how long a deleted document can be brought back.
	TrashDays    = 30
	maxNameRunes = 120
)

// What Put did.
const (
	Created   = "created"   // a new document
	Versioned = "version"   // new content for the document at that place; the old one is a version now
	Unchanged = "unchanged" // the same content was already there
	Duplicate = "duplicate" // the same content is already a document elsewhere; this source was added to it
)

var (
	// ErrBadName: a name or folder that is empty or not allowed.
	ErrBadName = errors.New("文件名不能为空")
	// ErrNoDataDir: the node has no data folder.
	ErrNoDataDir = errors.New("没有设置备份目录")
)

// Store puts files into the 文档区 and takes them out.
type Store struct {
	DB *database.DB
	// DataDir is the node's data folder now (it can be moved).
	DataDir func() string
	// Mirror, when set, queues a written file for the secondary backup.
	Mirror func(abs string)

	mu sync.Mutex
	// scanMu keeps scans from overlapping. A scan holds mu only for each
	// file's row, never while it reads a file.
	scanMu sync.Mutex
}

func (s *Store) dataDir() (string, error) {
	if s.DataDir == nil {
		return "", ErrNoDataDir
	}
	d := s.DataDir()
	if d == "" {
		return "", ErrNoDataDir
	}
	return d, nil
}

// Abs is where a document's file (or a version's) is on disk.
func (s *Store) Abs(relPath string) (string, error) {
	d, err := s.dataDir()
	if err != nil {
		return "", err
	}
	clean := path.Clean("/" + filepath.ToSlash(relPath))[1:]
	if clean == "" || clean != filepath.ToSlash(relPath) {
		return "", fmt.Errorf("bad path %q", relPath)
	}
	return filepath.Join(d, filepath.FromSlash(clean)), nil
}

func (s *Store) mirror(abs string) {
	if s.Mirror != nil {
		s.Mirror(abs)
	}
}

// CleanName makes a file name safe on every file system the node may run on
// and keeps a person's name readable: path separators, the characters
// Windows forbids and control characters are dropped, white space runs become
// one space, leading dots go (a hidden file is never mirrored), and long
// names are cut, keeping the extension.
func CleanName(name string) string {
	var b strings.Builder
	space := false
	for _, r := range name {
		switch {
		case strings.ContainsRune(`/\:*?"<>|`, r):
			continue
		case unicode.IsSpace(r) || unicode.IsControl(r):
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	s := strings.TrimLeft(strings.TrimSpace(b.String()), ". ")
	s = strings.TrimRight(s, ". ")
	if r := []rune(s); len(r) > maxNameRunes {
		ext := filepath.Ext(s)
		if len([]rune(ext)) > 16 {
			ext = ""
		}
		keep := maxNameRunes - len([]rune(ext))
		s = strings.TrimSpace(string(r[:keep])) + ext
	}
	return s
}

// CleanFolder makes a folder path ("合同/2026") from what a person typed: each
// part as CleanName, empty parts dropped, "/" between them.
func CleanFolder(folder string) string {
	var parts []string
	for _, p := range strings.FieldsFunc(folder, func(r rune) bool { return r == '/' || r == '\\' }) {
		if c := CleanName(p); c != "" {
			parts = append(parts, c)
		}
	}
	return strings.Join(parts, "/")
}

// Ext is a name's extension, lower case, no dot.
func Ext(name string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
}

func docRel(folder, name string) string {
	if folder == "" {
		return DirName + "/" + name
	}
	return DirName + "/" + folder + "/" + name
}

// PutInput is a file coming into the 文档区.
type PutInput struct {
	Owner     string
	Folder    string
	Name      string
	Source    string
	SourceRef string
	// Author is who wrote it, kept on the version it replaces.
	Author string
	Body   io.Reader
}

// Put stores a file: a new document; or, when a document already has that
// folder and name, its new version (the old content becomes a version); or,
// when the same content is already a document, nothing but one more source
// on that one.
func (s *Store) Put(in PutInput) (*model.Document, string, error) {
	name := CleanName(in.Name)
	if name == "" {
		return nil, "", ErrBadName
	}
	folder := CleanFolder(in.Folder)
	if in.Source == "" {
		in.Source = model.DocSourceUpload
	}
	data, err := s.dataDir()
	if err != nil {
		return nil, "", err
	}
	tmp, sum, size, err := stage(data, in.Body)
	if err != nil {
		return nil, "", err
	}
	defer os.Remove(tmp) // a no-op once it was moved into place

	s.mu.Lock()
	defer s.mu.Unlock()

	if cur, err := s.DB.DocumentAt(in.Owner, folder, name); err != nil {
		return nil, "", err
	} else if cur != nil {
		if cur.SHA256 == sum {
			return cur, Unchanged, nil
		}
		return s.replace(cur, tmp, sum, size, in)
	}
	if dup, err := s.DB.DocumentBySHA(in.Owner, sum); err != nil {
		return nil, "", err
	} else if dup != nil {
		if err := s.DB.AddDocumentSource(dup.ID, in.Source, in.SourceRef); err != nil {
			return nil, "", err
		}
		d, err := s.DB.GetDocument(in.Owner, dup.ID)
		return d, Duplicate, err
	}
	name, err = freeName(data, folder, name)
	if err != nil {
		return nil, "", err
	}
	rel := docRel(folder, name)
	abs := filepath.Join(data, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, "", err
	}
	if err := os.Rename(tmp, abs); err != nil {
		return nil, "", err
	}
	d := &model.Document{OwnerUserID: in.Owner, Folder: folder, Name: name, Ext: Ext(name), Size: size,
		SHA256: sum, Source: in.Source, SourceRef: in.SourceRef, RelPath: rel}
	if err := s.DB.CreateDocument(d); err != nil {
		os.Remove(abs)
		return nil, "", err
	}
	s.mirror(abs)
	d, err = s.DB.GetDocument(in.Owner, d.ID)
	return d, Created, err
}

// replace makes the staged file cur's new content, keeping the old one as a
// version.
func (s *Store) replace(cur *model.Document, tmp, sum string, size int64, in PutInput) (*model.Document, string, error) {
	data, err := s.dataDir()
	if err != nil {
		return nil, "", err
	}
	abs := filepath.Join(data, filepath.FromSlash(cur.RelPath))
	verRel := fmt.Sprintf("%s/%d/%d-%s", VersionsDirName, cur.ID, cur.Rev, cur.Name)
	verAbs := filepath.Join(data, filepath.FromSlash(verRel))
	if err := os.MkdirAll(filepath.Dir(verAbs), 0o755); err != nil {
		return nil, "", err
	}
	if err := os.Rename(abs, verAbs); err != nil {
		if !os.IsNotExist(err) {
			return nil, "", err
		}
		verRel = "" // the old file was already gone: nothing to keep
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, "", err
	}
	if err := os.Rename(tmp, abs); err != nil {
		if verRel != "" {
			os.Rename(verAbs, abs)
		}
		return nil, "", err
	}
	if _, err := s.DB.ReplaceDocumentContent(cur.ID, sum, size, verRel, in.Author); err != nil {
		return nil, "", err
	}
	if in.Source != cur.Source || in.SourceRef != cur.SourceRef {
		if err := s.DB.AddDocumentSource(cur.ID, in.Source, in.SourceRef); err != nil {
			return nil, "", err
		}
	}
	s.mirror(abs)
	if verRel != "" {
		s.mirror(verAbs)
	}
	d, err := s.DB.GetDocument(in.Owner, cur.ID)
	return d, Versioned, err
}

// stage copies body into the staging folder, hashing it on the way.
func stage(data string, body io.Reader) (tmp, sum string, size int64, err error) {
	dir := filepath.Join(data, stagingDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", 0, err
	}
	f, err := os.CreateTemp(dir, "doc-*")
	if err != nil {
		return "", "", 0, err
	}
	h := sha256.New()
	size, err = io.Copy(io.MultiWriter(f, h), body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", "", 0, err
	}
	return f.Name(), hex.EncodeToString(h.Sum(nil)), size, nil
}

// freeName is name, or "name (2).ext" and so on when a file the 文档区 does
// not know is already at that place.
func freeName(data, folder, name string) (string, error) {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		n := name
		if i > 1 {
			n = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		_, err := os.Lstat(filepath.Join(data, filepath.FromSlash(docRel(folder, n))))
		if os.IsNotExist(err) {
			return n, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%s: too many files with this name", name)
}

// Delete moves a document to the trash, where it stays TrashDays days. A
// WeChat file is only hidden: the file belongs to the WeChat sync.
func (s *Store) Delete(owner string, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.DB.GetDocument(owner, id)
	if err != nil {
		return err
	}
	if d.DeletedAt != nil {
		return database.ErrDocumentNotFound
	}
	if d.Source == model.DocSourceWechat {
		return s.DB.MarkDocumentDeleted(id, "")
	}
	data, err := s.dataDir()
	if err != nil {
		return err
	}
	trashRel := fmt.Sprintf("%s/%d-%s", trashDirName, d.ID, d.Name)
	abs := filepath.Join(data, filepath.FromSlash(d.RelPath))
	trashAbs := filepath.Join(data, filepath.FromSlash(trashRel))
	if err := os.MkdirAll(filepath.Dir(trashAbs), 0o755); err != nil {
		return err
	}
	if err := os.Rename(abs, trashAbs); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		trashRel = ""
	}
	return s.DB.MarkDocumentDeleted(id, trashRel)
}

// Undelete brings a document back from the trash, to its folder (under a
// free name if its old one was taken meanwhile).
func (s *Store) Undelete(owner string, id int64) (*model.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.DB.GetDocument(owner, id)
	if err != nil {
		return nil, err
	}
	if d.DeletedAt == nil {
		return d, nil
	}
	if d.Source == model.DocSourceWechat {
		if err := s.DB.UndeleteDocument(id, d.Folder, d.Name, ""); err != nil {
			return nil, err
		}
		return s.DB.GetDocument(owner, id)
	}
	data, err := s.dataDir()
	if err != nil {
		return nil, err
	}
	if cur, err := s.DB.DocumentAt(owner, d.Folder, d.Name); err != nil {
		return nil, err
	} else if cur != nil {
		ext := filepath.Ext(d.Name)
		d.Name = strings.TrimSuffix(d.Name, ext) + " (恢复)" + ext
	}
	name, err := freeName(data, d.Folder, d.Name)
	if err != nil {
		return nil, err
	}
	rel := docRel(d.Folder, name)
	abs := filepath.Join(data, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, err
	}
	if err := os.Rename(filepath.Join(data, filepath.FromSlash(d.RelPath)), abs); err != nil {
		return nil, fmt.Errorf("废纸篓里找不到这个文件：%w", err)
	}
	if err := s.DB.UndeleteDocument(id, d.Folder, name, rel); err != nil {
		return nil, err
	}
	s.mirror(abs)
	return s.DB.GetDocument(owner, id)
}

// RestoreVersion makes an older version the current one again; the content
// it replaces becomes a version in turn, so nothing is lost.
func (s *Store) RestoreVersion(owner string, id int64, rev int, author string) (*model.Document, error) {
	d, err := s.DB.GetDocument(owner, id)
	if err != nil {
		return nil, err
	}
	if d.DeletedAt != nil || d.Source == model.DocSourceWechat {
		return nil, database.ErrDocumentNotFound
	}
	v, err := s.DB.DocumentVersion(id, rev)
	if err != nil {
		return nil, err
	}
	abs, err := s.Abs(v.RelPath)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out, _, err := s.Put(PutInput{Owner: owner, Folder: d.Folder, Name: d.Name, Source: d.Source,
		SourceRef: d.SourceRef, Author: author, Body: f})
	return out, err
}

// Move gives a document another folder or name.
func (s *Store) Move(owner string, id int64, folder, name string) (*model.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.DB.GetDocument(owner, id)
	if err != nil {
		return nil, err
	}
	if d.DeletedAt != nil || d.Source == model.DocSourceWechat {
		return nil, database.ErrDocumentNotFound
	}
	folder = CleanFolder(folder)
	if name = CleanName(name); name == "" {
		name = d.Name
	}
	if folder == d.Folder && name == d.Name {
		return d, nil
	}
	if cur, err := s.DB.DocumentAt(owner, folder, name); err != nil {
		return nil, err
	} else if cur != nil {
		return nil, fmt.Errorf("「%s」里已经有「%s」", folder, name)
	}
	data, err := s.dataDir()
	if err != nil {
		return nil, err
	}
	name, err = freeName(data, folder, name)
	if err != nil {
		return nil, err
	}
	rel := docRel(folder, name)
	abs := filepath.Join(data, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, err
	}
	if err := os.Rename(filepath.Join(data, filepath.FromSlash(d.RelPath)), abs); err != nil {
		return nil, err
	}
	if err := s.DB.MoveDocument(id, folder, name, rel); err != nil {
		return nil, err
	}
	s.mirror(abs)
	return s.DB.GetDocument(owner, id)
}

// EmptyTrash forgets documents deleted more than TrashDays days ago and
// removes their files and older versions.
func (s *Store) EmptyTrash(now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := s.dataDir()
	if err != nil {
		return 0, err
	}
	old, err := s.DB.DeletedDocumentsBefore(now.AddDate(0, 0, -TrashDays))
	if err != nil {
		return 0, err
	}
	n := 0
	for _, d := range old {
		if d.Source == model.DocSourceWechat {
			continue // hidden, not ours to remove; the row stays so it is not listed again
		}
		if strings.HasPrefix(d.RelPath, trashDirName+"/") {
			os.Remove(filepath.Join(data, filepath.FromSlash(d.RelPath)))
		}
		os.RemoveAll(filepath.Join(data, VersionsDirName, fmt.Sprint(d.ID)))
		if err := s.DB.PurgeDocument(d.ID); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Rescan checks documents/ against the rows: a file put there by hand
// becomes a document (source disk), a file edited in place gets its new
// content counted, and a document whose file is gone is taken out of the
// lists. Hidden files and folders are left alone. Uploads and moves go on
// while it reads; a second scan meanwhile does nothing.
func (s *Store) Rescan(owner string) (added, changed, gone int, err error) {
	if !s.scanMu.TryLock() {
		return 0, 0, 0, nil
	}
	defer s.scanMu.Unlock()
	data, err := s.dataDir()
	if err != nil {
		return 0, 0, 0, err
	}
	root := filepath.Join(data, DirName)
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return 0, 0, 0, nil
	}
	docs, err := s.DB.LiveDiskDocuments(owner)
	if err != nil {
		return 0, 0, 0, err
	}
	byRel := make(map[string]*model.Document, len(docs))
	for _, d := range docs {
		byRel[d.RelPath] = d
	}
	seen := map[string]bool{}
	walkErr := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if strings.HasPrefix(info.Name(), ".") && p != root {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return nil
		}
		relFS, err := filepath.Rel(data, p)
		if err != nil {
			return nil
		}
		rel := filepath.ToSlash(relFS)
		seen[rel] = true
		if d := byRel[rel]; d != nil && info.Size() == d.Size && !info.ModTime().After(d.UpdatedAt.Add(2*time.Second)) {
			return nil
		}
		sum, size, err := hashFileFn(p)
		if err != nil {
			log.Printf("documents: rescan %s: %v", rel, err)
			return nil
		}
		a, c, err := s.commitScanned(owner, rel, p, sum, size, info)
		if a {
			added++
		}
		if c {
			changed++
		}
		return err
	})
	if walkErr != nil {
		return added, changed, gone, walkErr
	}
	for rel, d := range byRel {
		if seen[rel] {
			continue
		}
		g, err := s.commitGone(owner, d.ID, rel, filepath.Join(data, filepath.FromSlash(rel)))
		if err != nil {
			return added, changed, gone, err
		}
		if g {
			gone++
		}
	}
	return added, changed, gone, nil
}

// commitScanned records what a scan read of one file, unless the file has
// changed since read was taken (before its content was): then the next round
// takes it. The row is looked up again, for it may have come or changed
// meanwhile.
func (s *Store) commitScanned(owner, rel, p, sum string, size int64, read os.FileInfo) (added, changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, err := os.Lstat(p)
	if err != nil || size != read.Size() || now.Size() != read.Size() || !now.ModTime().Equal(read.ModTime()) {
		return false, false, nil
	}
	folder := strings.TrimPrefix(strings.TrimPrefix(path.Dir(rel), DirName), "/")
	name := path.Base(rel)
	cur, err := s.DB.DocumentAt(owner, folder, name)
	if err != nil {
		return false, false, err
	}
	if cur == nil {
		err := s.DB.CreateDocument(&model.Document{OwnerUserID: owner, Folder: folder, Name: name, Ext: Ext(name),
			Size: size, SHA256: sum, Source: model.DocSourceDisk, RelPath: rel})
		return err == nil, false, err
	}
	if cur.SHA256 == sum {
		return false, false, nil
	}
	if err := s.DB.SetDocumentFileState(cur.ID, sum, size); err != nil {
		return false, false, err
	}
	s.mirror(p)
	return false, true, nil
}

// commitGone takes a document out of the lists whose file the scan did not
// come across, unless it was moved or deleted meanwhile, or is there after
// all (a hidden part, a walk error).
func (s *Store) commitGone(owner string, id int64, rel, abs string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.DB.GetDocument(owner, id)
	if errors.Is(err, database.ErrDocumentNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if d.DeletedAt != nil || d.RelPath != rel {
		return false, nil
	}
	if _, err := os.Lstat(abs); !os.IsNotExist(err) {
		return false, nil
	}
	if err := s.DB.MarkDocumentDeleted(id, ""); err != nil {
		if errors.Is(err, database.ErrDocumentNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// hashFileFn is hashFile; tests make it wait.
var hashFileFn = hashFile

func hashFile(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// WechatFile is a file received in WeChat, as the WeChat sync stored it.
type WechatFile struct {
	SHA256   string
	RelPath  string // under wechat-media/
	Name     string // the name it was sent under
	Size     int64
	ChatID   string
	ChatName string
	SentAt   time.Time
}

// SyncWechat lists every WeChat file not listed yet (nor hidden before) as a
// document. The file is not copied: it stays in wechat-media/.
func (s *Store) SyncWechat(owner string, files []WechatFile) (int, error) {
	if len(files) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	known, err := s.DB.DocumentSHAs(owner)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, f := range files {
		if f.SHA256 == "" || known[f.SHA256] {
			continue
		}
		known[f.SHA256] = true
		name := CleanName(f.Name)
		if name == "" {
			name = path.Base(f.RelPath)
		}
		d := &model.Document{OwnerUserID: owner, Name: name, Ext: Ext(name), Size: f.Size, SHA256: f.SHA256,
			Source: model.DocSourceWechat, SourceRef: f.ChatID, SourceName: f.ChatName,
			RelPath: wechatDirName + "/" + strings.TrimPrefix(filepath.ToSlash(f.RelPath), "/")}
		if !f.SentAt.IsZero() {
			t := f.SentAt.UTC()
			d.SentAt = &t
		}
		if err := s.DB.CreateDocument(d); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
