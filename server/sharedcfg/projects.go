package sharedcfg

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// The 项目名册: which projects the owner works on, where each one's code
// lives, and each one's Claude Code memory. The 主节点 keeps the one copy;
// every other host gets a folder per project under its project root, with a
// CLAUDE.md that says where the code is and how to reach it from there, and
// the project's memory where Claude Code looks for that folder.

// Project is one entry of the 项目名册.
type Project struct {
	Name  string         `json:"name"`
	Title string         `json:"title,omitempty"`
	Code  []CodeLocation `json:"code,omitempty"`
	// Notes say how to work on it from a host: keyed by host name (xxx.pb),
	// "*" for every host.
	Notes map[string]string `json:"notes,omitempty"`
	// Archived projects are left out of the 项目 list until brought back;
	// their folders, conversations and memory stay.
	Archived bool `json:"archived,omitempty"`
	// Memory is file name → content. Only the served registry carries it;
	// the store keeps the files apart.
	Memory map[string]string `json:"memory,omitempty"`
}

// CodeLocation is where a project's code lives.
type CodeLocation struct {
	Host string `json:"host"`
	Path string `json:"path"`
}

// Registry is the whole 项目名册 as the 主节点 serves it.
type Registry struct {
	Projects []Project `json:"projects"`
}

var (
	projectNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	memoryFileRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\.md$`)
	keyRe         = regexp.MustCompile(`[^A-Za-z0-9]`)
)

// ValidProjectName reports whether name can name a project (and its folder).
func ValidProjectName(name string) bool { return projectNameRe.MatchString(name) }

// ValidMemoryFile reports whether file can name a memory file.
func ValidMemoryFile(file string) bool {
	return memoryFileRe.MatchString(file) && !strings.Contains(file, "..")
}

// ProjectKey is the folder name Claude Code keeps a project's sessions and
// memory under in ~/.claude/projects: the path with every character that is
// not a letter or digit turned into "-".
func ProjectKey(path string) string { return keyRe.ReplaceAllString(path, "-") }

// Store is the 主节点's copy of the 项目名册: registry.json for the entries
// and memory/<project>/<file> for their memory.
type Store struct {
	dir string
	mu  sync.Mutex
}

// OpenStore keeps the registry under dir.
func OpenStore(dir string) *Store { return &Store{dir: dir} }

func (s *Store) metaPath() string { return filepath.Join(s.dir, "registry.json") }

func (s *Store) memDir(name string) string { return filepath.Join(s.dir, "memory", name) }

func (s *Store) loadMeta() ([]Project, error) {
	data, err := os.ReadFile(s.metaPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var reg Registry
	if err := json.Unmarshal(data, &reg); err != nil {
		return nil, err
	}
	return reg.Projects, nil
}

// Entries returns every project without its memory.
func (s *Store) Entries() ([]Project, error) { return s.loadMeta() }

// Load returns every project with its memory.
func (s *Store) Load() (Registry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ps, err := s.loadMeta()
	if err != nil {
		return Registry{}, err
	}
	for i := range ps {
		ps[i].Memory = map[string]string{}
		ents, err := os.ReadDir(s.memDir(ps[i].Name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Registry{}, err
		}
		for _, e := range ents {
			if e.IsDir() || !ValidMemoryFile(e.Name()) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(s.memDir(ps[i].Name), e.Name()))
			if err != nil {
				return Registry{}, err
			}
			ps[i].Memory[e.Name()] = string(b)
		}
	}
	if ps == nil {
		ps = []Project{}
	}
	return Registry{Projects: ps}, nil
}

// Put adds a project or replaces its entry. Its memory is left as it is.
func (s *Store) Put(p Project) error {
	if !ValidProjectName(p.Name) {
		return fmt.Errorf("项目名 %q 只能用小写字母、数字和短横线", p.Name)
	}
	p.Memory = nil
	s.mu.Lock()
	defer s.mu.Unlock()
	ps, err := s.loadMeta()
	if err != nil {
		return err
	}
	replaced := false
	for i := range ps {
		if ps[i].Name == p.Name {
			ps[i], replaced = p, true
		}
	}
	if !replaced {
		ps = append(ps, p)
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].Name < ps[j].Name })
	data, err := json.MarshalIndent(Registry{Projects: ps}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	return writeFile(s.metaPath(), append(data, '\n'), s.dir)
}

func (s *Store) known(name string) (bool, error) {
	ps, err := s.loadMeta()
	if err != nil {
		return false, err
	}
	for _, p := range ps {
		if p.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// ErrUnknownProject means the project is not in the registry.
var ErrUnknownProject = errors.New("项目名册里没有这个项目")

// PutMemory writes one memory file of a project.
func (s *Store) PutMemory(name, file string, content []byte) error {
	if !ValidMemoryFile(file) {
		return fmt.Errorf("记忆文件名 %q 不合规", file)
	}
	if len(content) > MaxSize {
		return errors.New("记忆文件太大")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok, err := s.known(name); err != nil {
		return err
	} else if !ok {
		return ErrUnknownProject
	}
	dir := s.memDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, file), content, dir)
}

// DeleteMemory removes one memory file of a project from the registry. Hosts
// that already have it keep their copy.
func (s *Store) DeleteMemory(name, file string) error {
	if !ValidMemoryFile(file) {
		return fmt.Errorf("记忆文件名 %q 不合规", file)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(filepath.Join(s.memDir(name), file))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// --- on each host ---------------------------------------------------------

const (
	blockStart = "<!-- >>> rwc 项目：这一段由 rwc 自动维护，改了会被覆盖 >>> -->"
	blockEnd   = "<!-- <<< rwc 项目 <<< -->"
	// syncState records, per memory file, what rwc last did there (see
	// fileState), so an edit made on this host is never overwritten.
	syncState = ".rwc-sync.json"
)

// ApplyProjects gives every project a folder under root, owned like home's
// ~/.claude, with its CLAUDE.md block and its memory. self is this host's
// name (xxx.pb). It returns what it changed, for the log.
func ApplyProjects(home, root, self string, reg Registry) ([]string, error) {
	var changed []string
	var firstErr error
	keep := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	ref := filepath.Join(home, ".claude")
	if _, err := os.Stat(ref); err != nil {
		ref = home
	}
	for _, p := range reg.Projects {
		if !ValidProjectName(p.Name) {
			continue
		}
		dir := filepath.Join(root, p.Name)
		created, err := mkdirOwned(dir, ref)
		if err != nil {
			keep(fmt.Errorf("%s: %w", p.Name, err))
			continue
		}
		if created {
			changed = append(changed, dir)
		}
		file := "CLAUDE.md"
		synced := isSynced(dir)
		if synced || holdsCode(p, self, home, dir) {
			// The folder is the project's code: its CLAUDE.md belongs to the
			// project, so rwc's part goes in the uncommitted
			// CLAUDE.local.md, which Claude Code reads too.
			file = "CLAUDE.local.md"
			if ok, err := dropBlock(filepath.Join(dir, "CLAUDE.md"), ref); err != nil {
				keep(fmt.Errorf("%s: %w", p.Name, err))
			} else if ok {
				changed = append(changed, filepath.Join(dir, "CLAUDE.md"))
			}
		}
		if ok, err := ensureBlock(filepath.Join(dir, file), projectBlock(p, self, synced), ref); err != nil {
			keep(fmt.Errorf("%s: %w", p.Name, err))
		} else if ok {
			changed = append(changed, filepath.Join(dir, file))
		}
		if len(p.Memory) == 0 {
			continue
		}
		mem := filepath.Join(home, ".claude", "projects", ProjectKey(dir), "memory")
		if _, err := mkdirOwned(mem, ref); err != nil {
			keep(fmt.Errorf("%s: %w", p.Name, err))
			continue
		}
		files, err := applyMemory(mem, p.Memory, ref)
		keep(err)
		changed = append(changed, files...)
	}
	return changed, firstErr
}

// isSynced reports whether dir is kept the same as the 主节点's copy of the
// project (package projsync), which makes it the project's code here.
func isSynced(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".rwc-sync", "state.json"))
	return err == nil
}

// projectBlock is what rwc writes into a project's CLAUDE.md.
func projectBlock(p Project, self string, synced bool) string {
	var b strings.Builder
	title := p.Name
	if p.Title != "" {
		title = p.Title + "（" + p.Name + "）"
	}
	fmt.Fprintf(&b, "%s\n# %s\n\n", blockStart, title)
	here := false
	if len(p.Code) > 0 {
		b.WriteString("项目文件在：\n")
		for _, c := range p.Code {
			where := c.Host + ":" + c.Path
			if strings.EqualFold(CodeHost(c.Host), self) {
				where += "（就是这台）"
				here = true
			}
			fmt.Fprintf(&b, "- %s\n", where)
		}
		b.WriteString("\n")
		if !here {
			b.WriteString("这台主机上只有项目记忆，没有项目文件。要用文件就经主机互联到上面那台主机上取：" +
				"用 `ssh 主机 'ls \"路径\"'` 看有什么，用 `scp` 或 `rsync` 把这次要用的文件取到这台的临时目录，" +
				"改过的再用 `scp` 或 `rsync` 写回原处。素材只取这次要用的，不要把整个项目复制过来。" +
				"那台主机或它的硬盘不在线时拿不到文件，先说明情况，不要拿旧文件凑合。\n\n")
		}
	}
	if n := p.Notes[self]; n != "" {
		fmt.Fprintf(&b, "在这台主机（%s）上：%s\n\n", self, n)
	}
	if n := p.Notes["*"]; n != "" {
		fmt.Fprintf(&b, "%s\n\n", n)
	}
	if synced && !here {
		b.WriteString("这个文件夹里还留着一份以前同步过来的项目文件，现在已经不再同步，可能是旧的：不要在这里改，以上面写的位置为准。\n\n")
	}
	b.WriteString("这个文件夹由 rwc 按项目名册建好；项目记忆由 rwc 从主节点同步过来。记忆里写的“本机”如果指的是别的主机，以上面写的为准。\n")
	b.WriteString(blockEnd + "\n")
	return b.String()
}

// CodeHost is the host of a code location without its login: the 项目名册
// writes "alice@xxx.pb" where ssh needs the account, and the host alone is
// what this host's name is compared with.
func CodeHost(h string) string {
	if i := strings.LastIndex(h, "@"); i >= 0 {
		return h[i+1:]
	}
	return h
}

// holdsCode reports whether dir is where the 项目名册 places p's code on
// this host (self).
func holdsCode(p Project, self, home, dir string) bool {
	for _, c := range p.Code {
		if !strings.EqualFold(CodeHost(c.Host), self) {
			continue
		}
		path := c.Path
		if path == "~" || strings.HasPrefix(path, "~/") {
			path = filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
		a, b := filepath.Clean(path), filepath.Clean(dir)
		if a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b) {
			return true
		}
	}
	return false
}

// DropBlock takes rwc's block out of a synced project's CLAUDE.md
// (path), so the host's note is not pushed into the 主节点's copy; it lives
// in CLAUDE.local.md there.
func DropBlock(path, ref string) (bool, error) { return dropBlock(path, ref) }

// dropBlock takes rwc's block out of path, and the file with it when
// nothing else is left.
func dropBlock(path, ref string) (bool, error) {
	old, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	s := string(old)
	i := strings.Index(s, blockStart)
	if i < 0 {
		return false, nil
	}
	j := strings.Index(s[i:], blockEnd)
	if j < 0 {
		return false, fmt.Errorf("%s: rwc 那一段没有结尾标记，不敢改", path)
	}
	end := i + j + len(blockEnd)
	for end < len(s) && s[end] == '\n' {
		end++
	}
	next := s[:i] + s[end:]
	if strings.TrimSpace(next) == "" {
		return true, os.Remove(path)
	}
	return true, writeFile(path, []byte(next), ref)
}

// ensureBlock puts block into CLAUDE.md in place of the old block, or at the
// top when there is none, and keeps everything else the file has.
func ensureBlock(path, block, ref string) (bool, error) {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	s := string(old)
	var next string
	if i := strings.Index(s, blockStart); i >= 0 {
		j := strings.Index(s[i:], blockEnd)
		if j < 0 {
			return false, fmt.Errorf("%s: rwc 那一段没有结尾标记，不敢改", path)
		}
		end := i + j + len(blockEnd)
		if end < len(s) && s[end] == '\n' {
			end++
		}
		next = s[:i] + block + s[end:]
	} else if s == "" {
		next = block
	} else {
		next = block + "\n" + s
	}
	if next == s {
		return false, nil
	}
	return true, writeFile(path, []byte(next), ref)
}

// fileState is what rwc last did to one memory file on this host: the
// registry version it applied, and the file as it left it.
type fileState struct {
	Up    string `json:"up"`
	Local string `json:"local"`
}

// applyMemory brings the registry's memory files into dir. Only a registry
// version newer than the one last applied is brought in, and only over a
// file this host has not changed since: a changed file is kept and the new
// version goes next to it as <name>.upstream.md, except MEMORY.md, which
// gains the index lines it is missing. Files only this host has are left
// alone.
func applyMemory(dir string, files map[string]string, ref string) ([]string, error) {
	state := map[string]fileState{}
	if b, err := os.ReadFile(filepath.Join(dir, syncState)); err == nil {
		_ = json.Unmarshal(b, &state)
	}
	names := make([]string, 0, len(files))
	for f := range files {
		names = append(names, f)
	}
	sort.Strings(names)
	var changed []string
	var firstErr error
	keep := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	dirty := false
	for _, f := range names {
		if !ValidMemoryFile(f) || strings.HasSuffix(f, ".upstream.md") {
			continue
		}
		up := []byte(files[f])
		upSum := Sum(up)
		st := state[f]
		if st.Up == upSum {
			continue // nothing new from the registry
		}
		path := filepath.Join(dir, f)
		local, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			keep(err)
			continue
		}
		out := up
		if err == nil && Sum(local) != upSum && Sum(local) != st.Local {
			// changed here since rwc last wrote it, or there before
			// rwc ever did: this host's version stays
			if f != "MEMORY.md" {
				side := strings.TrimSuffix(path, ".md") + ".upstream.md"
				if e := writeFile(side, up, ref); e != nil {
					keep(e)
					continue
				}
				state[f], dirty = fileState{Up: upSum, Local: st.Local}, true
				changed = append(changed, side)
				continue
			}
			out = mergeIndex(local, up)
		}
		if err != nil || !bytes.Equal(local, out) {
			if e := writeFile(path, out, ref); e != nil {
				keep(e)
				continue
			}
			changed = append(changed, path)
		}
		state[f], dirty = fileState{Up: upSum, Local: Sum(out)}, true
	}
	if dirty {
		b, _ := json.MarshalIndent(state, "", "  ")
		keep(writeFile(filepath.Join(dir, syncState), append(b, '\n'), ref))
	}
	return changed, firstErr
}

// ApplyMemory brings one project's memory files from the registry into dir,
// Claude Code's memory folder for the project here, as the hourly pull
// does (see applyMemory).
func ApplyMemory(dir string, files map[string]string, ref string) ([]string, error) {
	if _, err := mkdirOwned(dir, ref); err != nil {
		return nil, err
	}
	return applyMemory(dir, files, ref)
}

// ChangedMemory returns the memory files in dir written here since rwc
// last synced them, new ones too, to push to the registry. A file whose
// newer registry version waits beside it as .upstream.md is left for the
// owner to sort out.
func ChangedMemory(dir string) (map[string][]byte, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	state := map[string]fileState{}
	if b, err := os.ReadFile(filepath.Join(dir, syncState)); err == nil {
		_ = json.Unmarshal(b, &state)
	}
	out := map[string][]byte{}
	for _, e := range ents {
		f := e.Name()
		if e.IsDir() || !ValidMemoryFile(f) || strings.HasSuffix(f, ".upstream.md") {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, strings.TrimSuffix(f, ".md")+".upstream.md")); err == nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil || len(b) > MaxSize {
			continue
		}
		st, ok := state[f]
		if sum := Sum(b); ok && (sum == st.Local || sum == st.Up) {
			continue
		}
		out[f] = b
	}
	return out, nil
}

// MarkMemory records that the registry now has these files as dir has them.
func MarkMemory(dir string, files map[string][]byte, ref string) error {
	if len(files) == 0 {
		return nil
	}
	state := map[string]fileState{}
	if b, err := os.ReadFile(filepath.Join(dir, syncState)); err == nil {
		_ = json.Unmarshal(b, &state)
	}
	for f, b := range files {
		sum := Sum(b)
		state[f] = fileState{Up: sum, Local: sum}
	}
	b, _ := json.MarshalIndent(state, "", "  ")
	return writeFile(filepath.Join(dir, syncState), append(b, '\n'), ref)
}

// mergeIndex keeps local's MEMORY.md and appends the registry's lines it
// does not have yet.
func mergeIndex(local, up []byte) []byte {
	have := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(local))
	sc.Buffer(make([]byte, 64<<10), MaxSize)
	for sc.Scan() {
		have[strings.TrimSpace(sc.Text())] = true
	}
	var add []string
	sc = bufio.NewScanner(bytes.NewReader(up))
	sc.Buffer(make([]byte, 64<<10), MaxSize)
	for sc.Scan() {
		l := sc.Text()
		if t := strings.TrimSpace(l); t != "" && !have[t] {
			add = append(add, l)
			have[t] = true
		}
	}
	if len(add) == 0 {
		return local
	}
	out := bytes.TrimRight(local, "\n")
	out = append(out, '\n')
	for _, l := range add {
		out = append(out, l...)
		out = append(out, '\n')
	}
	return out
}

// mkdirOwned makes dir and the parents it lacks, each owned like ref, and
// reports whether dir itself was new.
func mkdirOwned(dir, ref string) (bool, error) {
	if st, err := os.Stat(dir); err == nil {
		if !st.IsDir() {
			return false, fmt.Errorf("%s 已经存在但不是文件夹", dir)
		}
		return false, nil
	}
	var missing []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			break
		}
		missing = append(missing, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	for _, d := range missing {
		if err := chownLike(d, ref); err != nil {
			return true, err
		}
	}
	return true, nil
}
