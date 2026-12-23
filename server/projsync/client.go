package projsync

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A host's side: pull before a turn, push after it.

// Remote is the 主节点 as a host reaches it.
type Remote interface {
	// Manifest lists the project's files there; ErrNoProject when it has
	// no folder for it.
	Manifest(ctx context.Context, project string) ([]Entry, error)
	// Fetch streams the files at paths as WriteTar does.
	Fetch(ctx context.Context, project string, paths []string) (io.ReadCloser, error)
	// Push sends a push stream (see ApplyPush).
	Push(ctx context.Context, project, holder string, body io.Reader) (PushResult, error)
	Lease(ctx context.Context, project, holder string, ttl time.Duration) error
	Release(ctx context.Context, project, holder string) error
	// Memory is the project's memory files in the 项目名册.
	Memory(ctx context.Context, project string) (map[string]string, error)
	PutMemory(ctx context.Context, project, file string, content []byte) error
}

// ErrNoProject means the 主节点 has no folder for the project.
var ErrNoProject = errors.New("主节点上没有这个项目的文件夹")

// rec is one path as of the last sync: its size, and its modification time
// on the 主节点 (PM) and here (LM), which a file system may round.
type rec struct {
	Dir  bool   `json:"d,omitempty"`
	Size int64  `json:"s,omitempty"`
	PM   int64  `json:"pm,omitempty"`
	LM   int64  `json:"lm,omitempty"`
	Link string `json:"l,omitempty"`
}

type state struct {
	Files map[string]rec `json:"files"`
}

func statePath(dir string) string { return filepath.Join(dir, MetaDir, "state.json") }

// Synced reports whether dir has been synced with the 主节点.
func Synced(dir string) bool {
	_, err := os.Stat(statePath(dir))
	return err == nil
}

func loadState(dir string) (state, error) {
	st := state{Files: map[string]rec{}}
	b, err := os.ReadFile(statePath(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return state{Files: map[string]rec{}}, nil // start over: worst case, conflicts set aside
	}
	if st.Files == nil {
		st.Files = map[string]rec{}
	}
	return st, nil
}

func saveState(dir string, st state) error {
	if err := makeDir(dir, MetaDir); err != nil {
		return err
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = writeFile(dir, MetaDir+"/state.json", strings.NewReader(string(b)), int64(len(b)), time.Now(), 0o644)
	return err
}

// same reports whether e is still what r recorded: on the 主节点 (remote)
// or here.
func same(e Entry, ok bool, r rec, rok bool, remote bool) bool {
	switch {
	case !ok || !rok:
		return ok == rok
	case e.Dir || r.Dir:
		return e.Dir == r.Dir
	case e.Link != "" || r.Link != "":
		return e.Link == r.Link
	}
	t := r.LM
	if remote {
		t = r.PM
	}
	return e.Size == r.Size && e.Mtime == t
}

// alike reports whether a file here and one on the 主节点 are the same as
// far as size and time tell, allowing for file systems that keep time
// coarsely: copies made with their times kept are not set aside.
func alike(l, r Entry) bool {
	switch {
	case l.Dir || r.Dir:
		return l.Dir == r.Dir
	case l.Link != "" || r.Link != "":
		return l.Link == r.Link
	}
	d := l.Mtime - r.Mtime
	return l.Size == r.Size && d < 2e6 && d > -2e6
}

func recOf(r, l Entry) rec {
	return rec{Dir: r.Dir, Size: r.Size, PM: r.Mtime, LM: l.Mtime, Link: r.Link}
}

func index(es []Entry) map[string]Entry {
	m := make(map[string]Entry, len(es))
	for _, e := range es {
		m[e.Path] = e
	}
	return m
}

// Result says what one pull or push did.
type Result struct {
	Files   int // brought in or sent
	Deleted int
	Bytes   int64
	// Conflicts are the paths changed on both sides. The 主节点's version
	// stays; the other is under ConflictDir (here on a pull, on the 主节点
	// on a push).
	Conflicts   []string
	ConflictDir string
	Skipped     int // could not be held here
}

// Changed reports whether anything moved.
func (r Result) Changed() bool {
	return r.Files > 0 || r.Deleted > 0 || len(r.Conflicts) > 0
}

// hasAncestor reports whether a parent folder of rel is in set.
func hasAncestor(set map[string]bool, rel string) bool {
	for p := filepath.ToSlash(filepath.Dir(rel)); p != "." && p != "/"; p = filepath.ToSlash(filepath.Dir(p)) {
		if set[p] {
			return true
		}
	}
	return false
}

// Pull brings what changed on the 主节点 since the last sync into dir.
func Pull(ctx context.Context, rm Remote, project, dir string) (Result, error) {
	var res Result
	remote, err := rm.Manifest(ctx, project)
	if err != nil {
		return res, err
	}
	local, err := Manifest(dir)
	if err != nil {
		return res, err
	}
	st, err := loadState(dir)
	if err != nil {
		return res, err
	}
	R, L := index(remote), index(local)
	var paths []string
	for p := range R {
		paths = append(paths, p)
	}
	for p := range st.Files {
		if _, ok := R[p]; !ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)

	stamp := newStamp(time.Now())
	gone := map[string]bool{} // folders moved or deleted here on the way
	var fetch []string
	var links, rmdirs []Entry
	aside := func(p string) error {
		if err := setAside(dir, p, stamp); err != nil {
			return err
		}
		res.Conflicts = append(res.Conflicts, p)
		res.ConflictDir = ConflictDir(stamp)
		gone[p] = true
		return nil
	}
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		r, rok := R[p]
		s, sok := st.Files[p]
		l, lok := L[p]
		if lok && hasAncestor(gone, p) {
			lok = false
		}
		if same(r, rok, s, sok, true) {
			continue // not changed on the 主节点
		}
		if rok && lok && alike(l, r) {
			st.Files[p] = recOf(r, l)
			continue
		}
		mine := lok && !same(l, lok, s, sok, false) // changed here too
		if !rok {
			switch {
			case !lok:
			case l.Dir:
				rmdirs = append(rmdirs, l)
			case mine:
				if err := aside(p); err != nil {
					return res, err
				}
			default:
				if err := remove(dir, p); err != nil {
					return res, err
				}
				res.Deleted++
			}
			delete(st.Files, p)
			continue
		}
		// Something else is in the way of what the 主节点 has.
		if lok && (l.Dir != r.Dir || mine && !l.Dir) {
			if mine || l.Dir {
				if err := aside(p); err != nil {
					return res, err
				}
			} else {
				if err := remove(dir, p); err != nil {
					return res, err
				}
				gone[p] = true
			}
		}
		switch {
		case r.Dir:
			if err := makeDir(dir, p); err != nil {
				return res, err
			}
			st.Files[p] = rec{Dir: true}
		case r.Link != "":
			links = append(links, r)
		default:
			fetch = append(fetch, p)
		}
	}
	if len(fetch) > 0 {
		if err := pullFiles(ctx, rm, project, dir, fetch, &st, &res); err != nil {
			// What came in is kept and recorded; the rest comes next time.
			_ = saveState(dir, st)
			return res, err
		}
	}
	for _, r := range links {
		e, err := writeLink(dir, r.Path, r.Link)
		if err != nil {
			res.Skipped++
			continue
		}
		st.Files[r.Path] = recOf(r, e)
		res.Files++
	}
	sort.Slice(rmdirs, func(i, j int) bool { return rmdirs[i].Path > rmdirs[j].Path })
	for _, d := range rmdirs {
		if remove(dir, d.Path) == nil {
			res.Deleted++
		}
	}
	return res, saveState(dir, st)
}

func pullFiles(ctx context.Context, rm Remote, project, dir string, paths []string, st *state, res *Result) error {
	want := make(map[string]bool, len(paths))
	for _, p := range paths {
		want[p] = true
	}
	body, err := rm.Fetch(ctx, project, paths)
	if err != nil {
		return err
	}
	defer body.Close()
	tr := tar.NewReader(body)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !want[hdr.Name] {
			return fmt.Errorf("主节点发来了没要的 %q", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if !portable(hdr.Name) {
			res.Skipped++
			continue
		}
		r := Entry{Path: hdr.Name, Size: hdr.Size, Mtime: hdr.ModTime.UnixMicro(), Mode: uint32(hdr.Mode)}
		mode := r.Mode
		if mode == 0 {
			mode = 0o644 // from Windows: no bits worth keeping
		}
		e, err := writeFile(dir, hdr.Name, tr, hdr.Size, hdr.ModTime, mode)
		if err != nil {
			return fmt.Errorf("%s：%w", hdr.Name, err)
		}
		st.Files[hdr.Name] = recOf(r, e)
		res.Files++
		res.Bytes += hdr.Size
	}
}

// Push sends what changed in dir since the last sync back to the 主节点.
func Push(ctx context.Context, rm Remote, project, holder, dir string) (Result, error) {
	var res Result
	local, err := Manifest(dir)
	if err != nil {
		return res, err
	}
	st, err := loadState(dir)
	if err != nil {
		return res, err
	}
	L := index(local)
	var ops []Op
	sent := map[string]Entry{}
	for _, e := range local {
		s, sok := st.Files[e.Path]
		if same(e, true, s, sok, false) {
			continue
		}
		op := Op{Path: e.Path, Expect: expectOf(s, sok)}
		switch {
		case e.Dir:
			op.Do = "mkdir"
		case e.Link != "":
			op.Do, op.Link = "link", e.Link
		default:
			op.Do = "put"
		}
		ops = append(ops, op)
		sent[e.Path] = e
	}
	for p, s := range st.Files {
		if _, ok := L[p]; !ok {
			ops = append(ops, Op{Path: p, Do: "del", Expect: expectOf(s, true)})
		}
	}
	if len(ops) == 0 {
		return res, nil
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i].Path < ops[j].Path })

	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		pw.CloseWithError(writePush(pw, dir, ops, sent))
	}()
	out, err := rm.Push(ctx, project, holder, pr)
	pr.Close()
	<-done
	if err != nil {
		return res, err
	}
	for p, e := range out.Applied {
		if e.Path == "" {
			delete(st.Files, p)
			res.Deleted++
			continue
		}
		l := sent[p]
		st.Files[p] = recOf(e, l)
		if e.file() {
			res.Files++
			res.Bytes += e.Size
		}
	}
	res.Conflicts, res.ConflictDir = out.Conflicts, out.ConflictDir
	return res, saveState(dir, st)
}

func expectOf(s rec, ok bool) Expect {
	if !ok {
		return Expect{}
	}
	return Expect{Exists: true, Dir: s.Dir, Size: s.Size, Mtime: s.PM, Link: s.Link}
}

// writePush streams the plan, then each file put sends. A file that
// changes on the way is sent as it is when read, and recorded so.
func writePush(w io.Writer, dir string, ops []Op, sent map[string]Entry) error {
	tw := tar.NewWriter(w)
	plan, _ := json.Marshal(pushPlan{Ops: ops})
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: pushHeader, Size: int64(len(plan)), Mode: 0o644, Format: tar.FormatPAX}); err != nil {
		return err
	}
	if _, err := tw.Write(plan); err != nil {
		return err
	}
	for _, op := range ops {
		if op.Do != "put" {
			continue
		}
		if err := pushOne(tw, dir, op.Path, sent); err != nil {
			return err
		}
	}
	return tw.Close()
}

func pushOne(tw *tar.Writer, dir, rel string, sent map[string]Entry) error {
	p, err := under(dir, rel, false)
	if err != nil {
		return err
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	e := fileEntry(rel, info)
	sent[rel] = e
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg, Name: rel, Size: e.Size, Mode: int64(e.Mode),
		ModTime: time.UnixMicro(e.Mtime), Format: tar.FormatPAX,
	}); err != nil {
		return err
	}
	if _, err := io.CopyN(tw, f, e.Size); err != nil {
		return fmt.Errorf("%s 读到一半变了：%w", rel, err)
	}
	return nil
}
