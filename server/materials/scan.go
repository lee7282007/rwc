package materials

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/documents"
	"github.com/lee7282007/rwc/server/model"
)

// ErrScanning: a scan is running already.
var ErrScanning = errors.New("正在扫描")

// scanBatch is how many new files are listed at a time, so that uploads and
// moves get their turn in between, and a scan cut short keeps what it did.
const scanBatch = 500

// ScanResult is what a scan found.
type ScanResult struct {
	Added   int // new files
	Changed int // files with new content
	Moved   int // files found at another place, under their old id
	Gone    int // files that are not there any more
	Skipped int // files that are not materials
}

// found is a file no row has the path of.
type found struct {
	rel  string
	info os.FileInfo
	sum  string // once worked out
	used bool   // it is a moved material
}

func (f *found) size() int64  { return f.info.Size() }
func (f *found) mtime() int64 { return f.info.ModTime().UnixMilli() }

// Rescan checks materials/ against the rows of every user. A file no row
// knows becomes owner's (the node's account), unless it is a material that
// was moved; a changed one is read again in the background; one that is gone
// is taken out of the lists. Files are told apart by path, size and time;
// their content is read only to recognise a moved one.
//
// Nothing is ever taken out while the drive cannot be read: not when
// materials/ is missing, nor below a folder that could not be listed.
func (s *Store) Rescan(owner string) (ScanResult, error) {
	var r ScanResult
	if !s.scanMu.TryLock() {
		return r, ErrScanning
	}
	defer s.scanMu.Unlock()
	s.busy.Store(true)
	defer s.busy.Store(false)
	data, err := s.ready()
	if err != nil {
		return r, err
	}
	root := filepath.Join(data, DirName)
	if err := s.DB.ClaimMaterials(owner); err != nil {
		return r, err
	}
	rows, err := s.DB.LiveMaterials("")
	if err != nil {
		return r, err
	}
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) && len(rows) == 0 {
			return r, nil // never used
		}
		return r, err
	}
	byRel := make(map[string]*model.Material, len(rows))
	for _, m := range rows {
		byRel[m.RelPath] = m
	}

	var fresh []*found
	seen, skipped := map[string]bool{}, map[string]int{}
	var unread []string // could not be read: nothing there counts as gone
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		relFS, relErr := filepath.Rel(data, p)
		if relErr != nil {
			return relErr
		}
		rel := filepath.ToSlash(relFS)
		if err != nil {
			if p == root {
				return err
			}
			unread = append(unread, rel)
			return nil
		}
		if p != root && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if Kind(d.Name()) == "" {
			skipped[folderOf(rel)]++
			r.Skipped++
			return nil
		}
		info, err := d.Info()
		if err != nil {
			unread = append(unread, rel)
			return nil
		}
		seen[rel] = true
		m := byRel[rel]
		if m == nil {
			fresh = append(fresh, &found{rel: rel, info: info})
			return nil
		}
		if m.Size != info.Size() || m.MtimeMS != info.ModTime().UnixMilli() {
			err := s.DB.SetMaterialFile(m.ID, info.Size(), info.ModTime().UnixMilli())
			if errors.Is(err, database.ErrMaterialNotFound) {
				return nil // deleted meanwhile
			}
			if err != nil {
				return err
			}
			s.mirror(p)
			r.Changed++
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	s.skippedMu.Lock()
	s.skipped = skipped
	s.skippedMu.Unlock()

	bySize := map[int64][]*found{}
	for _, f := range fresh {
		bySize[f.size()] = append(bySize[f.size()], f)
	}
	for _, m := range rows {
		if seen[m.RelPath] || under(unread, m.RelPath) {
			continue
		}
		if err := s.settleMissing(data, m, bySize[m.Size], &r); err != nil {
			return r, err
		}
	}
	for len(fresh) > 0 {
		n := min(scanBatch, len(fresh))
		if err := s.addBatch(data, owner, fresh[:n], &r); err != nil {
			return r, err
		}
		fresh = fresh[n:]
	}
	return r, nil
}

// settleMissing deals with a material the walk did not come across at its
// place: it was moved to one of the new files, or it is gone.
func (s *Store) settleMissing(data string, m *model.Material, cands []*found, r *ScanResult) error {
	abs := filepath.Join(data, filepath.FromSlash(m.RelPath))
	hit := renamedInPlace(abs, cands)
	if hit == nil {
		n := 0
		for _, f := range cands {
			if !f.used && Kind(f.rel) == m.Kind && sameFile(data, m, f) {
				hit, n = f, n+1
			}
		}
		if n != 1 {
			hit = nil
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Look again before a row is touched: the drive may have gone away
	// during the walk, which looks just like deleted files.
	if now, err := s.ready(); err != nil {
		return err
	} else if now != data {
		return ErrUnavailable // the data folder was changed meanwhile
	}
	if _, err := os.Stat(filepath.Join(data, DirName)); err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if err == nil && (hit == nil || !os.SameFile(info, hit.info)) {
		return nil // there after all
	}
	if err != nil && !os.IsNotExist(err) {
		return nil // cannot tell
	}
	if hit != nil {
		if _, err := os.Lstat(filepath.Join(data, filepath.FromSlash(hit.rel))); err != nil {
			return nil // moved on already: the next scan finds it
		}
		err = s.DB.MoveMaterial(m.ID, m.RelPath, folderOf(hit.rel), path.Base(hit.rel), hit.rel)
	} else {
		err = s.DB.MarkMaterialDeleted(m.ID, m.RelPath, "")
	}
	if errors.Is(err, database.ErrMaterialNotFound) {
		return nil // moved or deleted in the app meanwhile
	}
	if err != nil {
		return err
	}
	if hit != nil {
		hit.used = true
		s.mirror(filepath.Join(data, filepath.FromSlash(hit.rel)))
		r.Moved++
	} else {
		r.Gone++
	}
	return nil
}

// renamedInPlace finds the new file that is still reached by the old path:
// on a drive that ignores case, a.mp4 renamed to A.mp4 is.
func renamedInPlace(abs string, cands []*found) *found {
	info, err := os.Lstat(abs)
	if err != nil {
		return nil
	}
	for _, f := range cands {
		if !f.used && os.SameFile(info, f.info) {
			return f
		}
	}
	return nil
}

// sameFile reports whether f, which has m's size, is m's file: by checksum
// when m's is known, else by name and time.
func sameFile(data string, m *model.Material, f *found) bool {
	if m.SHA256 == "" {
		return path.Base(f.rel) == m.Name && f.mtime() == m.MtimeMS
	}
	if f.sum == "" {
		sum, err := hashFile(filepath.Join(data, filepath.FromSlash(f.rel)))
		if err != nil {
			return false
		}
		f.sum = sum
	}
	return f.sum == m.SHA256
}

func (s *Store) addBatch(data, owner string, batch []*found, r *ScanResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ms []*model.Material
	for _, f := range batch {
		if f.used {
			continue
		}
		if _, err := os.Lstat(filepath.Join(data, filepath.FromSlash(f.rel))); err != nil {
			continue // moved on since the walk
		}
		name := path.Base(f.rel)
		ms = append(ms, &model.Material{OwnerUserID: owner, Folder: folderOf(f.rel), Name: name, Ext: documents.Ext(name),
			Kind: Kind(name), Size: f.size(), MtimeMS: f.mtime(), RelPath: f.rel})
	}
	n, err := s.DB.InsertMaterials(ms)
	if err != nil {
		return err
	}
	r.Added += n
	for _, m := range ms {
		if m.ID != 0 {
			s.mirror(filepath.Join(data, filepath.FromSlash(m.RelPath)))
		}
	}
	return nil
}

func under(places []string, rel string) bool {
	for _, d := range places {
		if within(rel, d) {
			return true
		}
	}
	return false
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
