// Package claudearchive keeps every host's Claude Code records on the 主节点's
// data drive: the transcripts and memory under ~/.claude/projects, including
// the conversations started outside rwc (the Claude desktop app, the
// command line), which the conversation copy (api/convstore.go) does not see.
//
// The owner, 2026-12-18: all memory belongs on the data drive; a host that
// reorganized its ~/.claude lost a project's whole conversation, found again
// only in a one-off snapshot.
//
// Each host scans its folder every few minutes and sends what changed:
//
//	<data_dir>/claude-records/<host>/projects/<relative path>
//
// Nothing is ever deleted from the copy. A file deleted on the host stays;
// a file that shrank (rewritten) keeps its old contents beside it as
// <name>.replaced-<unix>. Transcripts only grow, so usually just the new tail
// goes.
package claudearchive

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// File is one file of a records folder: its path relative to the folder
// (always with "/"), size and change time in Unix milliseconds.
type File struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
}

// CheckLen is how much of a file before an append is compared, so a tail
// is only added to the file it was cut from.
const CheckLen = 4096

var hostRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,127}$`)

// ValidHost reports whether host can name a host's folder.
func ValidHost(host string) bool { return hostRe.MatchString(host) && !strings.Contains(host, "..") }

// CleanRel checks a relative path sent by a host and returns it cleaned, or
// an error when it would leave the folder.
func CleanRel(rel string) (string, error) {
	if rel == "" || strings.ContainsRune(rel, 0) || strings.Contains(rel, "\\") {
		return "", errors.New("路径不对")
	}
	c := path.Clean(rel)
	if c == "." || strings.HasPrefix(c, "/") || c == ".." || strings.HasPrefix(c, "../") || strings.Contains(c, ":") {
		return "", errors.New("路径不对")
	}
	return c, nil
}

// skipName leaves out the store's own leftovers and editor scratch files.
func skipName(name string) bool {
	return strings.HasSuffix(name, ".pbtmp") || name == ".DS_Store"
}

// Scan lists every regular file under root. Links are not followed: on the
// Mac one project often has two folders, one a link to the other.
func Scan(root string) ([]File, error) {
	var out []File
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			return nil // unreadable corner: the rest still goes
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() && !d.IsDir() {
			return nil
		}
		if d.IsDir() || skipName(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		out = append(out, File{Path: filepath.ToSlash(rel), Size: info.Size(), Mtime: info.ModTime().UnixMilli()})
		return nil
	})
	return out, err
}

// TailSum is the checksum of the CheckLen bytes before offset in f.
func TailSum(f io.ReaderAt, offset int64) (string, error) {
	start := offset - CheckLen
	if start < 0 {
		start = 0
	}
	buf := make([]byte, offset-start)
	if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:]), nil
}

// Store is the 主节点's copy, under base/claude-records. base must already
// exist: when the data drive is away the copy waits instead of filling the
// system disk under an empty mount point.
type Store struct {
	base string
	mu   sync.Mutex
}

// OpenStore keeps the copy under base (the node's data folder).
func OpenStore(base string) *Store { return &Store{base: base} }

// Dir is where the copy lives.
func (s *Store) Dir() string { return filepath.Join(s.base, "claude-records") }

func (s *Store) ready() error {
	if s.base == "" {
		return errors.New("主节点没有设数据目录")
	}
	if info, err := os.Stat(s.base); err != nil || !info.IsDir() {
		return fmt.Errorf("数据目录 %s 现在不在", s.base)
	}
	return nil
}

func (s *Store) hostDir(host string) (string, error) {
	if !ValidHost(host) {
		return "", errors.New("主机名不对")
	}
	return filepath.Join(s.Dir(), host, "projects"), nil
}

// Manifest is what the copy holds of host, by relative path.
func (s *Store) Manifest(host string) (map[string]File, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	dir, err := s.hostDir(host)
	if err != nil {
		return nil, err
	}
	files, err := Scan(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]File{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make(map[string]File, len(files))
	for _, f := range files {
		if strings.Contains(path.Base(f.Path), ".replaced-") {
			continue
		}
		out[f.Path] = f
	}
	return out, nil
}

// ErrMismatch means an append does not fit the copy: the host sends the
// whole file instead.
var ErrMismatch = errors.New("副本和主机上的文件对不上，要整份重传")

// Put is one piece of a file from host. With offset 0 it starts the file
// over (the old contents kept beside it when there were any and Final is
// true); otherwise it appends to a copy exactly offset bytes long whose last
// CheckLen bytes have checksum Check. Final sets the change time to Mtime.
type Put struct {
	Host   string
	Path   string
	Offset int64
	Check  string
	Mtime  int64
	Final  bool
	Data   io.Reader
}

// Write applies p and returns the copy's size after it.
func (s *Store) Write(p Put) (int64, error) {
	if err := s.ready(); err != nil {
		return 0, err
	}
	dir, err := s.hostDir(p.Host)
	if err != nil {
		return 0, err
	}
	rel, err := CleanRel(p.Path)
	if err != nil {
		return 0, err
	}
	if skipName(path.Base(rel)) {
		return 0, errors.New("路径不对")
	}
	dst := filepath.Join(dir, filepath.FromSlash(rel))
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return 0, err
	}
	tmp := dst + ".pbtmp"
	var size int64
	if p.Offset == 0 {
		// A whole file comes in pieces into tmp, which replaces dst at the end.
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return 0, err
		}
		n, err := io.Copy(f, p.Data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return 0, err
		}
		size = n
	} else {
		target := tmp // a whole file still coming
		info, err := os.Stat(tmp)
		if err != nil {
			target = dst // a tail to the finished copy
			info, err = os.Stat(dst)
		}
		if err != nil || info.Size() != p.Offset {
			return 0, ErrMismatch
		}
		f, err := os.OpenFile(target, os.O_RDWR, 0o600)
		if err != nil {
			return 0, err
		}
		sum, err := TailSum(f, p.Offset)
		if err != nil || sum != p.Check {
			f.Close()
			return 0, ErrMismatch
		}
		if _, err := f.Seek(p.Offset, io.SeekStart); err != nil {
			f.Close()
			return 0, err
		}
		n, err := io.Copy(f, p.Data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return 0, err
		}
		size = p.Offset + n
		if target == dst {
			return size, s.finishTail(dst, p)
		}
	}
	if !p.Final {
		return size, nil
	}
	if old, err := os.Stat(dst); err == nil && old.Size() > size {
		// Shrunk on the host: keep what the copy had.
		keep := fmt.Sprintf("%s.replaced-%d", dst, time.Now().Unix())
		if err := os.Rename(dst, keep); err != nil {
			return 0, err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		return 0, err
	}
	return size, setMtime(dst, p.Mtime)
}

func (s *Store) finishTail(dst string, p Put) error {
	if !p.Final {
		return nil
	}
	return setMtime(dst, p.Mtime)
}

func setMtime(p string, ms int64) error {
	if ms <= 0 {
		return nil
	}
	t := time.UnixMilli(ms)
	return os.Chtimes(p, t, t)
}
