// Package materials keeps the 素材区's files: pictures, videos and sounds
// used for making things, apart from the personal photo library
// (docs/superpowers/specs/2026-12-23-materials-library-design.md):
//
//	<data>/materials/<folder>/<name>       the originals, never changed
//	<data>/material-cache/thumbs/<id>.jpg  covers, can be made again
//	<data>/material-cache/play/...         playback copies, can be made again
//	<data>/.material-trash/<id>-<name>     deleted, emptied after 30 days
//
// A folder is the owner's own sorting, so the same content may be in two of
// them. Files put into materials/ by hand are listed by Rescan.
package materials

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/documents"
	"github.com/lee7282007/rwc/server/model"
)

const (
	// DirName holds the originals, by folder and name.
	DirName = "materials"
	// CacheDirName holds covers and playback copies.
	CacheDirName   = "material-cache"
	trashDirName   = ".material-trash"
	stagingDirName = ".material-tmp"
	// TrashDays is how long a deleted material can be brought back.
	TrashDays = 30
)

var (
	ErrBadName     = errors.New("名字不能为空")
	ErrNotMedia    = errors.New("素材区只放图片、视频和音频")
	ErrOutside     = errors.New("不在素材区里")
	ErrExists      = errors.New("这个位置已经有同名的了")
	ErrUnavailable = errors.New("数据盘现在读不到")
	ErrFileGone    = errors.New("文件不在了")
	// ErrShared: the folder also holds another user's materials.
	ErrShared = errors.New("文件夹里有其他用户的素材，不能整个移动")
	// ErrNoFolder: there is no such folder.
	ErrNoFolder = errors.New("没有这个文件夹")
)

// Store puts files into the 素材区 and takes them out.
type Store struct {
	DB *database.DB
	// DataDir is the node's data folder now (it can be moved).
	DataDir func() string
	// NodeOwner is the node's account: files put into materials/ by hand
	// are its. nil = whoever asks.
	NodeOwner func() string
	// Mirror, when set, queues a written file for the secondary backup.
	Mirror func(abs string)
	// Usable reports whether the data drive can be read and written now;
	// nil = always.
	Usable func() bool
	// Wake (capacity 1) tells the upkeep that there are covers to make.
	Wake chan struct{}

	// mu holds a change of a file and of its row together. It is never held
	// while a file's content is read or written.
	mu     sync.Mutex
	scanMu sync.Mutex
	// busy is on while a scan runs, for Scanning.
	busy atomic.Bool

	skippedMu sync.Mutex
	skipped   map[string]int // by folder: files that are not materials, from the last scan
}

// ready is the data folder, when the drive it is on is there.
func (s *Store) ready() (string, error) {
	data := s.DataDir()
	if data == "" || (s.Usable != nil && !s.Usable()) {
		return "", ErrUnavailable
	}
	if info, err := os.Stat(data); err != nil || !info.IsDir() {
		return "", ErrUnavailable
	}
	return data, nil
}

// Available reports whether the data drive can be used now.
func (s *Store) Available() bool {
	_, err := s.ready()
	return err == nil
}

func (s *Store) wake() {
	select {
	case s.Wake <- struct{}{}: // a nil channel never takes it
	default:
	}
}

// Scanning reports whether materials/ is being looked through right now.
func (s *Store) Scanning() bool { return s.busy.Load() }

// WakeUpkeep has the covers of new materials made soon.
func (s *Store) WakeUpkeep() { s.wake() }

func (s *Store) mirror(abs string) {
	if s.Mirror != nil {
		s.Mirror(abs)
	}
}

func (s *Store) isNodeOwner(owner string) bool {
	return s.NodeOwner == nil || owner == "" || owner == s.NodeOwner()
}

// Abs is where rel is on disk. rel must name something in materials/ or the
// trash, and no link on the way may lead out of there.
func (s *Store) Abs(rel string) (string, error) {
	data := s.DataDir()
	if data == "" {
		return "", ErrUnavailable
	}
	return absIn(data, rel)
}

func absIn(data, rel string) (string, error) {
	clean := path.Clean("/" + rel)[1:]
	top, _, _ := strings.Cut(clean, "/")
	if clean != rel || (top != DirName && top != trashDirName) || strings.ContainsRune(rel, 0) {
		return "", ErrOutside
	}
	abs := filepath.Join(data, filepath.FromSlash(clean))
	base, err := filepath.EvalSymlinks(filepath.Join(data, top))
	if err != nil {
		if os.IsNotExist(err) {
			return abs, nil // nothing there yet
		}
		return "", err
	}
	// The nearest part that exists says where the path really leads.
	for p := abs; ; p = filepath.Dir(p) {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			if real != base && !strings.HasPrefix(real, base+string(filepath.Separator)) {
				return "", ErrOutside
			}
			return abs, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		if _, lerr := os.Lstat(p); lerr == nil {
			return "", ErrOutside // a link to nowhere: writing through it could land anywhere
		}
	}
}

// File is where m's file is on disk, ErrFileGone when it is not there. One
// deleted in Finder has no file: what is at its old place is another's.
func (s *Store) File(m *model.Material) (string, error) {
	data, err := s.ready()
	if err != nil {
		return "", err
	}
	if m.DeletedAt != nil && !inTrash(m) {
		return "", ErrFileGone
	}
	abs, err := absIn(data, m.RelPath)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(abs); err != nil {
		if os.IsNotExist(err) {
			return "", ErrFileGone
		}
		return "", err
	}
	return abs, nil
}

func relOf(folder, name string) string {
	if folder == "" {
		return DirName + "/" + name
	}
	return DirName + "/" + folder + "/" + name
}

func folderOf(rel string) string {
	return strings.TrimPrefix(strings.TrimPrefix(path.Dir(rel), DirName), "/")
}

// place is the folder a person means: one that is on disk under exactly that
// name (put there by hand, it may have a name CleanFolder would change), or
// else a clean new one.
func place(data, folder string) string {
	f := strings.Trim(folder, "/")
	if f == "" {
		return ""
	}
	hidden := false
	for _, p := range strings.Split(f, "/") {
		hidden = hidden || strings.HasPrefix(p, ".")
	}
	if !hidden && path.Clean(f) == f {
		if abs, err := absIn(data, DirName+"/"+f); err == nil {
			if info, err := os.Stat(abs); err == nil && info.IsDir() {
				return f
			}
		}
	}
	return documents.CleanFolder(folder)
}

// Stage copies body onto the data drive, to be put in place by Commit. The
// caller removes tmp when it does not get that far.
func (s *Store) Stage(body io.Reader) (tmp string, err error) {
	data, err := s.ready()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(data, stagingDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "mat-*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644) // CreateTemp makes it private
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// CheckName is the name a file would get, or why it cannot be a material.
func CheckName(name string) (string, error) {
	clean := documents.CleanName(name)
	if clean == "" {
		return "", ErrBadName
	}
	if Kind(clean) == "" {
		return "", ErrNotMedia
	}
	return clean, nil
}

// Commit puts a staged file into folder, under a free name.
func (s *Store) Commit(owner, folder, name, tmp string) (*model.Material, error) {
	name, err := CheckName(name)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := s.ready()
	if err != nil {
		return nil, err
	}
	folder = place(data, folder)
	name, abs, err := freeName(data, folder, name, nil)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, abs); err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	m := &model.Material{OwnerUserID: owner, Folder: folder, Name: name, Ext: documents.Ext(name), Kind: Kind(name),
		Size: info.Size(), MtimeMS: info.ModTime().UnixMilli(), RelPath: relOf(folder, name)}
	n, err := s.DB.InsertMaterials([]*model.Material{m})
	if err == nil && n == 0 {
		err = ErrExists // a row whose file is gone still has that place; the next scan settles it
	}
	if err != nil {
		os.Rename(abs, tmp)
		return nil, err
	}
	s.mirror(abs)
	s.wake()
	return m, nil
}

// Put stores body as a new material. A name that is taken gets " (2)".
func (s *Store) Put(owner, folder, name string, body io.Reader) (*model.Material, error) {
	if _, err := CheckName(name); err != nil {
		return nil, err
	}
	tmp, err := s.Stage(body)
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp) // a no-op once it was moved into place
	return s.Commit(owner, folder, name, tmp)
}

// freeName is name, or "name (2).ext" and so on when that place is taken,
// and where it is. self, when set, is the file being renamed: on a drive that
// ignores case, "A.mp4" is taken by "a.mp4" itself.
func freeName(data, folder, name string, self os.FileInfo) (string, string, error) {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; i < 10000; i++ {
		n := name
		if i > 1 {
			n = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		abs, err := absIn(data, relOf(folder, n))
		if err != nil {
			return "", "", err
		}
		info, err := os.Lstat(abs)
		if os.IsNotExist(err) || (err == nil && self != nil && os.SameFile(info, self)) {
			return n, abs, nil
		}
		if err != nil {
			return "", "", err
		}
	}
	return "", "", ErrExists
}

func (s *Store) live(owner string, id int64) (*model.Material, error) {
	m, err := s.DB.GetMaterial(owner, id)
	if err != nil {
		return nil, err
	}
	if m.DeletedAt != nil {
		return nil, database.ErrMaterialNotFound
	}
	return m, nil
}

// Move gives a material another folder or name. A name without an extension
// keeps the old one.
func (s *Store) Move(owner string, id int64, folder, name string) (*model.Material, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := s.ready()
	if err != nil {
		return nil, err
	}
	m, err := s.live(owner, id)
	if err != nil {
		return nil, err
	}
	if folder != m.Folder {
		folder = place(data, folder)
	}
	if name != m.Name {
		if name = documents.CleanName(name); name == "" {
			return nil, ErrBadName
		}
		if Kind(name) != m.Kind {
			name += "." + m.Ext
		}
	}
	if folder == m.Folder && name == m.Name {
		return m, nil
	}
	old, err := absIn(data, m.RelPath)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(old)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrFileGone
		}
		return nil, err
	}
	want := name
	name, abs, err := freeName(data, folder, name, info)
	if err != nil {
		return nil, err
	}
	if name != want {
		return nil, ErrExists // a person chose this name: do not make up another
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, err
	}
	if err := os.Rename(old, abs); err != nil {
		return nil, err
	}
	if err := s.DB.MoveMaterial(id, m.RelPath, folder, name, relOf(folder, name)); err != nil {
		os.Rename(abs, old)
		return nil, err
	}
	s.mirror(abs)
	return s.DB.GetMaterial(owner, id)
}

// trashRel is a deleted material's place in the trash. A name so long that
// the id would not fit in front of it is left out.
func trashRel(m *model.Material) string {
	name := m.Name
	if len(name) > 200 {
		name = "x." + m.Ext
	}
	return fmt.Sprintf("%s/%d-%s", trashDirName, m.ID, name)
}

// Delete moves a material to the trash, where it stays TrashDays days.
func (s *Store) Delete(owner string, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := s.ready()
	if err != nil {
		return err
	}
	m, err := s.live(owner, id)
	if err != nil {
		return err
	}
	abs, err := absIn(data, m.RelPath)
	if err != nil {
		return err
	}
	to := trashRel(m)
	trashAbs := filepath.Join(data, filepath.FromSlash(to))
	if err := os.MkdirAll(filepath.Dir(trashAbs), 0o755); err != nil {
		return err
	}
	if err := os.Rename(abs, trashAbs); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		if _, err := os.Stat(filepath.Join(data, DirName)); err != nil {
			return ErrUnavailable // the whole tree is away, not this file
		}
		to = ""
	}
	if err := s.DB.MarkMaterialDeleted(id, m.RelPath, to); err != nil {
		if to != "" {
			os.Rename(trashAbs, abs)
		}
		return err
	}
	return nil
}

func inTrash(m *model.Material) bool { return strings.HasPrefix(m.RelPath, trashDirName+"/") }

// Undelete brings a material back from the trash to its folder, under a free
// name if its old one was taken meanwhile.
func (s *Store) Undelete(owner string, id int64) (*model.Material, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := s.ready()
	if err != nil {
		return nil, err
	}
	m, err := s.DB.GetMaterial(owner, id)
	if err != nil || m.DeletedAt == nil {
		return m, err
	}
	if !inTrash(m) {
		return nil, ErrFileGone // deleted in Finder: rwc never had it
	}
	from, err := absIn(data, m.RelPath)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(from); err != nil {
		if os.IsNotExist(err) {
			return nil, ErrFileGone
		}
		return nil, err
	}
	name, abs, err := freeName(data, m.Folder, m.Name, nil)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, err
	}
	if err := os.Rename(from, abs); err != nil {
		return nil, err
	}
	if err := s.DB.UndeleteMaterial(id, m.Folder, name, relOf(m.Folder, name)); err != nil {
		os.Rename(abs, from)
		return nil, err
	}
	s.mirror(abs)
	s.wake()
	return s.DB.GetMaterial(owner, id)
}

// EmptyTrash forgets what was deleted more than TrashDays days ago and
// removes its file and what was made from it. Only files in the trash and the
// cache are ever removed.
func (s *Store) EmptyTrash(now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := s.ready()
	if err != nil {
		return 0, err
	}
	old, err := s.DB.DeletedMaterialsBefore(now.AddDate(0, 0, -TrashDays))
	if err != nil {
		return 0, err
	}
	n := 0
	for _, m := range old {
		if inTrash(m) {
			if err := os.Remove(filepath.Join(data, filepath.FromSlash(m.RelPath))); err != nil && !os.IsNotExist(err) {
				return n, err // keep the row, or the file would never be removed
			}
		}
		os.Remove(thumbPath(data, m.ID))
		removePlay(data, m.ID, "")
		if err := s.DB.PurgeMaterial(m.ID); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// MakeFolder makes an empty folder; one that is there already is fine.
func (s *Store) MakeFolder(folder string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := s.ready()
	if err != nil {
		return err
	}
	if folder = place(data, folder); folder == "" {
		return ErrBadName
	}
	abs, err := absIn(data, DirName+"/"+folder)
	if err != nil {
		return err
	}
	return os.MkdirAll(abs, 0o755)
}

func within(folder, parent string) bool {
	return folder == parent || strings.HasPrefix(folder, parent+"/")
}

// MoveFolder renames a folder or puts it elsewhere, with everything in it.
func (s *Store) MoveFolder(owner, from, to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := s.ready()
	if err != nil {
		return err
	}
	from = strings.Trim(from, "/")
	// The part of to that is there keeps its name as it is on disk.
	parent, last := path.Split(strings.Trim(to, "/"))
	if last = documents.CleanName(last); last == "" || from == "" {
		return ErrBadName
	}
	if to = last; strings.Trim(parent, "/") != "" {
		to = place(data, parent) + "/" + last
	}
	if from == to {
		return nil
	}
	if within(to, from) {
		return fmt.Errorf("%w：不能移到自己里面", ErrBadName)
	}
	src, err := absIn(data, DirName+"/"+from)
	if err != nil {
		return err
	}
	dst, err := absIn(data, DirName+"/"+to)
	if err != nil {
		return err
	}
	info, err := os.Lstat(src)
	if err != nil || !info.IsDir() {
		return ErrNoFolder
	}
	if there, err := os.Lstat(dst); err == nil && !os.SameFile(there, info) {
		return ErrExists
	}
	rows, err := s.DB.LiveMaterials("")
	if err != nil {
		return err
	}
	var moves []database.MaterialMove
	for _, m := range rows {
		if !within(m.Folder, from) {
			continue
		}
		if owner != "" && m.OwnerUserID != owner {
			return ErrShared
		}
		folder := to + strings.TrimPrefix(m.Folder, from)
		moves = append(moves, database.MaterialMove{ID: m.ID, OldRel: m.RelPath, Folder: folder, Name: m.Name, Rel: relOf(folder, m.Name)})
	}
	if len(moves) == 0 && !s.isNodeOwner(owner) {
		return ErrNoFolder // what is not listed for this user is not theirs to move
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	if err := s.DB.MoveMaterials(moves); err != nil {
		os.Rename(dst, src)
		return err
	}
	for _, m := range moves {
		s.mirror(filepath.Join(data, filepath.FromSlash(m.Rel)))
	}
	return nil
}

// Folders lists the folders with owner's materials. The node's owner also
// sees the empty ones, and how many files in each are not materials.
func (s *Store) Folders(owner string) ([]model.MaterialFolder, error) {
	list, err := s.DB.MaterialFolders(owner)
	if err != nil || !s.isNodeOwner(owner) {
		return list, err
	}
	data, err := s.ready()
	if err != nil {
		return list, nil // the counts are still right
	}
	at := map[string]int{}
	for i, f := range list {
		at[f.Folder] = i
	}
	root := filepath.Join(data, DirName)
	s.skippedMu.Lock()
	defer s.skippedMu.Unlock()
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if p != root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		folder := filepath.ToSlash(rel)
		if p == root {
			if s.skipped[""] == 0 {
				return nil
			}
			folder = ""
		}
		i, ok := at[folder]
		if !ok {
			i = len(list)
			at[folder] = i
			list = append(list, model.MaterialFolder{Folder: folder})
		}
		list[i].Skipped = s.skipped[folder]
		return nil
	})
	sort.Slice(list, func(i, j int) bool { return list[i].Folder < list[j].Folder })
	return list, nil
}
