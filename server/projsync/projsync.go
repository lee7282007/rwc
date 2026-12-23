// Package projsync keeps a project's folder on every host the same as the
// 主节点's, which holds the one copy all hosts work from.
//
// Around each turn of a conversation, the host it runs on takes the
// project's lease on the 主节点 (so only one host writes a project at a
// time), pulls what changed there, and after the turn pushes back what the
// turn changed. Files are told apart by size and modification time, as rsync
// does: a state file remembers both sides' times as of the last sync, so a
// change on either side since then shows. When both sides changed a file,
// the 主节点's version wins and the other goes under
// .rwc-sync/conflicts, so nothing is lost.
package projsync

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// MetaDir holds a host's sync state and the versions set aside in
// conflicts. It is never synced itself.
const MetaDir = ".rwc-sync"

// MaxFile is the largest file synced; bigger ones stay where they are.
const MaxFile = 1 << 30

// Entry is one file, folder or symlink of a project.
type Entry struct {
	Path  string `json:"p"` // relative, with "/"
	Dir   bool   `json:"d,omitempty"`
	Size  int64  `json:"s,omitempty"`
	Mtime int64  `json:"m,omitempty"` // Unix microseconds
	Mode  uint32 `json:"x,omitempty"` // permission bits; 0 when the host has none worth keeping
	Link  string `json:"l,omitempty"` // a symlink's target
}

func (e Entry) file() bool { return !e.Dir && e.Link == "" }

// Folders every host makes for itself: installed packages, caches.
var skipDirs = map[string]bool{
	"node_modules": true, ".venv": true, "venv": true, "__pycache__": true,
	".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true,
	".dart_tool": true, ".gradle": true, ".next": true, ".nuxt": true,
	".turbo": true, ".parcel-cache": true, MetaDir: true,
}

var skipFiles = map[string]bool{
	".DS_Store": true, "Thumbs.db": true, "desktop.ini": true,
	"index.lock": true, // git is in the middle of something
}

// tmpPrefix starts the names of files being written.
const tmpPrefix = ".pbsync-"

// Skip reports whether rel is left out of syncing. CLAUDE.local.md at the
// top is rwc's note for this one host.
func Skip(rel string, dir bool) bool {
	base := path.Base(rel)
	if dir {
		return skipDirs[base]
	}
	return skipFiles[base] || strings.HasPrefix(base, "._") ||
		strings.HasPrefix(base, tmpPrefix) || rel == "CLAUDE.local.md" ||
		checkpointScratch(rel, base)
}

// checkpointsDir is package checkpoint's repository (checkpoint.Dir).
const checkpointsDir = ".rwc/checkpoints/"

// checkpointScratch reports whether rel is a file git keeps only while it
// works in the checkpoint repository: a lock (rwc-index.lock, a ref's
// lock) or an index of Apply's. Synced, a lock left by a git stopped half
// way would refuse every snapshot on the other host too.
func checkpointScratch(rel, base string) bool {
	return strings.HasPrefix(rel, checkpointsDir) &&
		(strings.HasSuffix(base, ".lock") || strings.HasPrefix(base, "apply-index-"))
}

// SkipDirNames are the folder names Skip leaves out, for others that walk
// a project the same way (package checkpoint).
func SkipDirNames() []string { return sortedKeys(skipDirs) }

// SkipFileNames are the file names Skip leaves out.
func SkipFileNames() []string { return sortedKeys(skipFiles) }

// SkipPatterns are the name patterns Skip leaves out, in .gitignore form.
func SkipPatterns() []string { return []string{"._*", tmpPrefix + "*"} }

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ValidRel reports whether rel is a relative path inside a project.
func ValidRel(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.ContainsAny(rel, "\\\x00") {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// portable reports whether this computer can hold rel: Windows refuses some
// characters and names.
func portable(rel string) bool {
	if runtime.GOOS != "windows" {
		return true
	}
	for _, part := range strings.Split(rel, "/") {
		if strings.ContainsAny(part, `<>:"|?*`) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
		for _, r := range part {
			if r < 32 {
				return false
			}
		}
		stem := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		switch stem {
		case "CON", "PRN", "AUX", "NUL":
			return false
		}
		if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
			return false
		}
	}
	return true
}

// Manifest lists what of root is synced, sorted by path.
func Manifest(root string) ([]Entry, error) {
	if st, err := os.Stat(root); err != nil {
		return nil, err
	} else if !st.IsDir() {
		return nil, fmt.Errorf("%s 不是文件夹", root)
	}
	var out []Entry
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if p == root {
			return err
		}
		if err != nil {
			return nil // unreadable: leave it where it is
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if Skip(rel, d.IsDir()) || !ValidRel(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if e, ok := entryOf(rel, p, d.Type()); ok {
			out = append(out, e)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, err
}

func entryOf(rel, p string, t fs.FileMode) (Entry, bool) {
	switch {
	case t.IsDir():
		return Entry{Path: rel, Dir: true}, true
	case t&fs.ModeSymlink != 0:
		target, err := os.Readlink(p)
		if err != nil {
			return Entry{}, false
		}
		return Entry{Path: rel, Link: filepath.ToSlash(target)}, true
	case t.IsRegular():
		info, err := os.Lstat(p)
		if err != nil || info.Size() > MaxFile {
			return Entry{}, false
		}
		return fileEntry(rel, info), true
	}
	return Entry{}, false // sockets, devices
}

func fileEntry(rel string, info fs.FileInfo) Entry {
	e := Entry{Path: rel, Size: info.Size(), Mtime: info.ModTime().UnixMicro()}
	if runtime.GOOS != "windows" {
		e.Mode = uint32(info.Mode().Perm())
	}
	return e
}

// stat is rel under root as Manifest would list it.
func stat(root, rel string) (Entry, bool) {
	p := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(p)
	if err != nil {
		return Entry{}, false
	}
	return entryOf(rel, p, info.Mode().Type())
}

// under is rel inside root. With mkdirs it makes the folders on the way,
// owned like root. It never passes through a symlink, so nothing written
// there can land outside root.
func under(root, rel string, mkdirs bool) (string, error) {
	if !ValidRel(rel) || !portable(rel) {
		return "", fmt.Errorf("这台电脑放不下路径 %q", rel)
	}
	parts := strings.Split(rel, "/")
	cur := root
	for _, part := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		switch {
		case err == nil && st.IsDir():
		case err == nil:
			return "", fmt.Errorf("%s 不是文件夹", cur)
		case errors.Is(err, fs.ErrNotExist) && mkdirs:
			if err := os.Mkdir(cur, 0o755); err != nil {
				return "", err
			}
			_ = chownLike(cur, root)
		default:
			return "", err
		}
	}
	return filepath.Join(root, filepath.FromSlash(rel)), nil
}

// writeFile puts size bytes from r at rel under root with the given time
// and permission bits (0: keep the old file's, or 0644), replacing what was
// there, and returns it as it now is.
func writeFile(root, rel string, r io.Reader, size int64, mtime time.Time, mode uint32) (Entry, error) {
	p, err := under(root, rel, true)
	if err != nil {
		return Entry{}, err
	}
	if mode == 0 {
		mode = 0o644
		if st, err := os.Lstat(p); err == nil && st.Mode().IsRegular() {
			mode = uint32(st.Mode().Perm())
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), tmpPrefix+"*")
	if err != nil {
		return Entry{}, err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op after the rename
	if _, err := io.CopyN(tmp, r, size); err != nil {
		tmp.Close()
		return Entry{}, err
	}
	if err := tmp.Close(); err != nil {
		return Entry{}, err
	}
	_ = os.Chmod(name, fs.FileMode(mode&0o777))
	_ = chownLike(name, root)
	if err := os.Chtimes(name, mtime, mtime); err != nil {
		return Entry{}, err
	}
	if err := os.Rename(name, p); err != nil {
		return Entry{}, err
	}
	e, ok := stat(root, rel)
	if !ok {
		return Entry{}, fmt.Errorf("%s 写完不见了", rel)
	}
	return e, nil
}

// writeLink makes rel a symlink to target.
func writeLink(root, rel, target string) (Entry, error) {
	if runtime.GOOS == "windows" {
		return Entry{}, errors.New("Windows 上不建符号链接")
	}
	p, err := under(root, rel, true)
	if err != nil {
		return Entry{}, err
	}
	tmp := filepath.Join(filepath.Dir(p), tmpPrefix+filepath.Base(p))
	_ = os.Remove(tmp)
	if err := os.Symlink(filepath.FromSlash(target), tmp); err != nil {
		return Entry{}, err
	}
	_ = chownLike(tmp, root)
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return Entry{}, err
	}
	return Entry{Path: rel, Link: target}, nil
}

// makeDir makes rel a folder.
func makeDir(root, rel string) error {
	p, err := under(root, rel, true)
	if err != nil {
		return err
	}
	if st, err := os.Lstat(p); err == nil && st.IsDir() {
		return nil
	}
	if err := os.Mkdir(p, 0o755); err != nil {
		return err
	}
	_ = chownLike(p, root)
	return nil
}

// remove deletes the file or symlink at rel, or the folder when it is empty.
func remove(root, rel string) error {
	p, err := under(root, rel, false)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// setAside moves rel, with all it holds, to MetaDir/conflicts/stamp/rel.
func setAside(root, rel, stamp string) error {
	src, err := under(root, rel, false)
	if err != nil {
		return err
	}
	dst, err := under(root, ConflictDir(stamp)+"/"+rel, true)
	if err != nil {
		return err
	}
	return os.Rename(src, dst)
}

// ConflictDir is where one sync sets aside the versions it did not keep.
func ConflictDir(stamp string) string { return MetaDir + "/conflicts/" + stamp }

func newStamp(now time.Time) string { return now.Format("20060102-150405") }
