package storage

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"
)

// What the secondary backup keeps is chosen per tree (二级备份 → 备份内容):
// the data folder's trees (mirroredTrees, the default, and materials), and the
// project root.

// originalsTree holds photo and video originals under the data dir.
const originalsTree = "originals"

// ProjectsTree is the choice that copies the project root (config
// ProjectRoot) to projects/ in the secondary folder.
const ProjectsTree = "projects"

// SecondaryTreeChoices is every tree the secondary backup can keep, in the
// order the settings page lists them.
var SecondaryTreeChoices = append(append([]string{}, mirroredTrees...), MaterialsDirName, ProjectsTree)

// ValidSecondaryTree reports whether tree is one of SecondaryTreeChoices.
func ValidSecondaryTree(tree string) bool {
	for _, t := range SecondaryTreeChoices {
		if t == tree {
			return true
		}
	}
	return false
}

// SetSecondaryTrees sets what the mirror keeps. Unknown names are dropped;
// nil or nothing left means the default, mirroredTrees. A changed choice is
// synced in full by the worker. Trees no longer chosen keep what the
// secondary folder already holds: nothing is deleted for them.
func (s *Storage) SetSecondaryTrees(trees []string) {
	var keep []string
	seen := map[string]bool{}
	for _, t := range SecondaryTreeChoices { // choice order, no duplicates
		for _, want := range trees {
			if want == t && !seen[t] {
				seen[t] = true
				keep = append(keep, t)
			}
		}
	}
	s.secondaryMu.Lock()
	defer s.secondaryMu.Unlock()
	if !sameTrees(keep, s.secondaryTrees) {
		s.lastFullSync.Store(0)
	}
	s.secondaryTrees = keep
}

// SecondaryTrees is what the mirror keeps now, in choice order.
func (s *Storage) SecondaryTrees() []string {
	s.secondaryMu.RLock()
	defer s.secondaryMu.RUnlock()
	return append([]string{}, s.chosenLocked()...)
}

// SetProjectsDir sets the project root the projects choice copies; "" =
// projects/ in the data dir.
func (s *Storage) SetProjectsDir(dir string) {
	s.secondaryMu.Lock()
	defer s.secondaryMu.Unlock()
	s.projectsDir = dir
}

func (s *Storage) chosenLocked() []string {
	if len(s.secondaryTrees) == 0 {
		return mirroredTrees
	}
	return s.secondaryTrees
}

// mirroredDataTrees are the chosen trees under the data dir (all but
// projects), which uploads, snapshots and WeChat media are copied into.
func (s *Storage) mirroredDataTrees() []string {
	s.secondaryMu.RLock()
	defer s.secondaryMu.RUnlock()
	var out []string
	for _, t := range s.chosenLocked() {
		if t != ProjectsTree {
			out = append(out, t)
		}
	}
	return out
}

func (s *Storage) mirrorsTree(tree string) bool {
	s.secondaryMu.RLock()
	defer s.secondaryMu.RUnlock()
	for _, t := range s.chosenLocked() {
		if t == tree {
			return true
		}
	}
	return false
}

func (s *Storage) mirrorsProjects() bool { return s.mirrorsTree(ProjectsTree) }

func (s *Storage) projectRoot() string {
	s.secondaryMu.RLock()
	dir := s.projectsDir
	s.secondaryMu.RUnlock()
	if dir != "" {
		return dir
	}
	if d := s.DataDir(); d != "" {
		return filepath.Join(d, ProjectsTree)
	}
	return ""
}

func isSourceChanged(err error) bool { return errors.Is(err, errSourceChanged) }

func sameTrees(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// syncProjects makes <dir>/projects a copy of the project root. Unlike the
// data trees it is an exact copy: hidden files and folders (.git, .claude,
// .env) are kept, symlinks are copied as symlinks, file modes and times are
// kept, and what is gone from the project root is removed from the copy.
// A folder's leftovers are removed only after that folder was listed in
// full, and nothing at all while the project root cannot be read (its drive
// unplugged), so an unreadable source never empties the copy.
func (s *Storage) syncProjects(dir string) (copied, skipped, failed int) {
	src := s.projectRoot()
	if src == "" {
		return 0, 0, 0
	}
	// The root itself may be a symlink (~/Documents/project): follow it once.
	if real, err := filepath.EvalSymlinks(src); err == nil {
		src = real
	}
	if info, err := os.Stat(src); err != nil || !info.IsDir() {
		log.Printf("[secondary-backup] project root %s not readable, skipping projects: %v", src, err)
		return 0, 0, 0
	}
	dst := filepath.Join(dir, ProjectsTree)
	// The secondary folder must lie neither in nor around the project root,
	// or the copy would copy (and prune) itself.
	if overlap, err := overlaps(dir, src); err != nil || overlap {
		log.Printf("[secondary-backup] not copying projects: %s overlaps %s (%v)", dir, src, err)
		return 0, 0, 0
	}
	if err := os.MkdirAll(dst, 0755); err != nil {
		log.Printf("[secondary-backup] mkdir failed %s: %v", dst, err)
		return 0, 0, 1
	}
	removed := 0
	filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // unreadable entry: left as it is in the copy
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return nil
		}
		c, sk, f, r := s.mirrorProjectEntry(path, filepath.Join(dst, rel), info)
		copied, skipped, failed, removed = copied+c, skipped+sk, failed+f, removed+r
		return nil
	})
	log.Printf("[secondary-backup] projects: %d copied, %d skipped, %d failed, %d removed", copied, skipped, failed, removed)
	return copied, skipped, failed
}

// mirrorProjectEntry brings one entry of the project root over to target.
func (s *Storage) mirrorProjectEntry(path, target string, info os.FileInfo) (copied, skipped, failed, removed int) {
	have, haveErr := os.Lstat(target)
	sameKind := haveErr == nil && have.Mode().Type() == info.Mode().Type()
	if haveErr == nil && !sameKind {
		if err := os.RemoveAll(target); err != nil {
			log.Printf("[secondary-backup] cannot replace %s: %v", target, err)
			return 0, 0, 1, 0
		}
		have, haveErr = nil, os.ErrNotExist
	}
	switch mode := info.Mode(); {
	case mode.IsDir():
		if haveErr != nil {
			if err := os.MkdirAll(target, mode.Perm()|0700); err != nil {
				log.Printf("[secondary-backup] mkdir failed %s: %v", target, err)
				return 0, 0, 1, 0
			}
		}
		return 0, 0, 0, pruneProjectDir(path, target)
	case mode&os.ModeSymlink != 0:
		link, err := os.Readlink(path)
		if err != nil {
			return 0, 0, 0, 0
		}
		if haveErr == nil {
			if cur, err := os.Readlink(target); err == nil && cur == link {
				return 0, 1, 0, 0
			}
			os.Remove(target)
		}
		if err := os.Symlink(link, target); err != nil {
			log.Printf("[secondary-backup] symlink failed %s: %v", target, err)
			return 0, 0, 1, 0
		}
		return 1, 0, 0, 0
	case mode.IsRegular():
		if haveErr == nil && have.Size() == info.Size() && have.ModTime().Equal(info.ModTime()) {
			return 0, 1, 0, 0
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return 0, 0, 1, 0
		}
		if err := s.copyToMirror(path, target); err != nil {
			if os.IsNotExist(err) || isSourceChanged(err) {
				return 0, 0, 0, 0 // gone or being written: the next pass gets it
			}
			log.Printf("[secondary-backup] copy failed %s: %v", target, err)
			return 0, 0, 1, 0
		}
		os.Chmod(target, mode.Perm())
		os.Chtimes(target, time.Now(), info.ModTime())
		return 1, 0, 0, 0
	default:
		return 0, 0, 0, 0 // sockets, pipes, devices: not copied
	}
}

// pruneProjectDir removes from target what srcDir no longer holds. It does
// nothing unless srcDir could be listed.
func pruneProjectDir(srcDir, target string) int {
	want, err := os.ReadDir(srcDir)
	if err != nil {
		return 0
	}
	keep := make(map[string]bool, len(want))
	for _, e := range want {
		keep[e.Name()] = true
	}
	have, err := os.ReadDir(target)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range have {
		if keep[e.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(target, e.Name())); err == nil {
			n++
		}
	}
	return n
}
