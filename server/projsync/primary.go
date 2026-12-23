package projsync

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"time"
)

// The 主节点's side: it lends a project to one host at a time, lists and
// sends its files, and takes back what a turn changed.

// LeaseTTL is how long a lease lasts unless renewed: a host that dies
// mid-turn holds the project no longer than this.
const LeaseTTL = 10 * time.Minute

// Leases are the 主节点's record of which host is working on which project.
type Leases struct {
	mu   sync.Mutex
	held map[string]lease
	now  func() time.Time
}

type lease struct {
	holder string
	until  time.Time
}

// NewLeases starts with no project lent out.
func NewLeases() *Leases { return &Leases{held: map[string]lease{}, now: time.Now} }

// HeldError means another host is working on the project.
type HeldError struct{ Holder string }

func (e *HeldError) Error() string { return e.Holder + " 正在改这个项目" }

// Take lends project to holder for ttl, or renews its lease. It is refused
// while another host holds it.
func (l *Leases) Take(project, holder string, ttl time.Duration) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if cur, ok := l.held[project]; ok && cur.holder != holder && now.Before(cur.until) {
		return &HeldError{Holder: cur.holder}
	}
	l.held[project] = lease{holder: holder, until: now.Add(ttl)}
	return nil
}

// Release ends holder's lease on project.
func (l *Leases) Release(project, holder string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held[project].holder == holder {
		delete(l.held, project)
	}
}

// Holder is who holds project now, "" when no one does.
func (l *Leases) Holder(project string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cur, ok := l.held[project]; ok && l.now().Before(cur.until) {
		return cur.holder
	}
	return ""
}

// WriteTar sends the files and symlinks at paths under root as a tar
// stream, each with its modification time. Paths that are gone or are not
// synced are left out.
func WriteTar(w io.Writer, root string, paths []string) error {
	tw := tar.NewWriter(w)
	for _, rel := range paths {
		if !ValidRel(rel) || Skip(rel, false) {
			continue
		}
		if err := tarOne(tw, root, rel); err != nil {
			return err
		}
	}
	return tw.Close()
}

func tarOne(tw *tar.Writer, root, rel string) error {
	p, err := under(root, rel, false)
	if err != nil {
		return nil
	}
	e, ok := stat(root, rel)
	switch {
	case !ok || e.Dir:
		return nil
	case e.Link != "":
		return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: rel, Linkname: e.Link, Format: tar.FormatPAX})
	}
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxFile {
		return nil
	}
	e = fileEntry(rel, info)
	hdr := &tar.Header{
		Typeflag: tar.TypeReg, Name: rel, Size: e.Size, Mode: int64(e.Mode),
		ModTime: time.UnixMicro(e.Mtime), Format: tar.FormatPAX,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	// A file that shrinks while it is read would leave the stream short.
	if _, err := io.CopyN(tw, f, e.Size); err != nil {
		return fmt.Errorf("%s 读到一半变了：%w", rel, err)
	}
	return nil
}

// Op is one change a host pushes back.
type Op struct {
	Path string `json:"p"`
	// Do is put (the file follows in the stream), link, mkdir or del.
	Do   string `json:"do"`
	Link string `json:"l,omitempty"`
	// Expect is the 主节点's entry as the host last synced it; Exists false
	// when it had none. Anything else there now was changed on the 主节点
	// meanwhile, and the 主节点's version stays.
	Expect Expect `json:"expect"`
}

// Expect is what a host believes the 主节点 has at a path.
type Expect struct {
	Exists bool   `json:"e,omitempty"`
	Dir    bool   `json:"d,omitempty"`
	Size   int64  `json:"s,omitempty"`
	Mtime  int64  `json:"m,omitempty"`
	Link   string `json:"l,omitempty"`
}

func (x Expect) matches(e Entry, ok bool) bool {
	switch {
	case !x.Exists || !ok:
		return x.Exists == ok
	case x.Dir || e.Dir:
		return x.Dir == e.Dir
	case x.Link != "" || e.Link != "":
		return x.Link == e.Link
	}
	return x.Size == e.Size && x.Mtime == e.Mtime
}

// pushHeader is the stream's first entry: what the host is pushing.
const pushHeader = MetaDir + "/push.json"

type pushPlan struct {
	Ops []Op `json:"ops"`
}

// PushResult is what the 主节点 did with a push.
type PushResult struct {
	// Applied is each path the 主节点 took, as it now has it; a deleted
	// path maps to an entry with an empty Path.
	Applied map[string]Entry `json:"applied"`
	// Conflicts are paths changed on the 主节点 meanwhile: its version stays,
	// and the pushed one goes under ConflictDir.
	Conflicts   []string `json:"conflicts,omitempty"`
	ConflictDir string   `json:"conflict_dir,omitempty"`
}

// ApplyPush takes a host's push (see Push) into root. from names the host,
// for where its conflicting versions go.
func ApplyPush(root string, r io.Reader, from string, now time.Time) (PushResult, error) {
	res := PushResult{Applied: map[string]Entry{}}
	tr := tar.NewReader(r)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != pushHeader {
		return res, errors.New("推送开头缺了清单")
	}
	var plan pushPlan
	if err := json.NewDecoder(io.LimitReader(tr, 64<<20)).Decode(&plan); err != nil {
		return res, fmt.Errorf("推送清单读不懂：%w", err)
	}
	stamp := newStamp(now) + "-" + safeName(from)
	conflict := func(rel string) {
		res.Conflicts = append(res.Conflicts, rel)
		res.ConflictDir = ConflictDir(stamp)
	}
	var dirDels []Op
	for _, op := range plan.Ops {
		if !ValidRel(op.Path) || Skip(op.Path, op.Do == "mkdir") {
			if op.Do == "put" {
				return res, fmt.Errorf("推送里有不同步的路径 %q", op.Path)
			}
			continue
		}
		cur, ok := stat(root, op.Path)
		switch op.Do {
		case "put":
			th, err := tr.Next()
			if err != nil || th.Name != op.Path || th.Typeflag != tar.TypeReg {
				return res, fmt.Errorf("推送里 %s 的内容没跟上", op.Path)
			}
			if th.Size > MaxFile {
				return res, fmt.Errorf("%s 太大", op.Path)
			}
			target := op.Path
			if !op.Expect.matches(cur, ok) || ok && cur.Dir {
				target = ConflictDir(stamp) + "/" + op.Path
				conflict(op.Path)
			}
			e, err := writeFile(root, target, tr, th.Size, th.ModTime, uint32(th.Mode))
			if err != nil {
				return res, fmt.Errorf("%s：%w", op.Path, err)
			}
			if target == op.Path {
				res.Applied[op.Path] = e
			}
		case "link":
			if !op.Expect.matches(cur, ok) || ok && cur.Dir {
				conflict(op.Path)
				continue
			}
			e, err := writeLink(root, op.Path, op.Link)
			if err != nil {
				continue // this computer cannot hold it
			}
			res.Applied[op.Path] = e
		case "mkdir":
			if ok && !cur.Dir {
				conflict(op.Path)
				continue
			}
			if err := makeDir(root, op.Path); err != nil {
				return res, fmt.Errorf("%s：%w", op.Path, err)
			}
			res.Applied[op.Path] = Entry{Path: op.Path, Dir: true}
		case "del":
			switch {
			case !ok:
				res.Applied[op.Path] = Entry{}
			case !op.Expect.matches(cur, ok):
				conflict(op.Path) // changed here meanwhile: it stays
			case cur.Dir:
				dirDels = append(dirDels, op)
			default:
				if err := remove(root, op.Path); err != nil {
					return res, fmt.Errorf("%s：%w", op.Path, err)
				}
				res.Applied[op.Path] = Entry{}
			}
		}
	}
	// Folders last, deepest first, and only once empty.
	sort.Slice(dirDels, func(i, j int) bool { return dirDels[i].Path > dirDels[j].Path })
	for _, op := range dirDels {
		if remove(root, op.Path) == nil {
			res.Applied[op.Path] = Entry{}
		}
	}
	return res, nil
}

// safeName keeps a host name usable as part of a folder name.
func safeName(s string) string {
	out := []rune{}
	for _, r := range s {
		if r == '.' || r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return "host"
	}
	return string(out)
}
