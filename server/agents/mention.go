package agents

import (
	"context"
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// @ in the box, as in Claude Code: the files of the conversation's project,
// narrowed by what follows the @. Picking one puts @path in the message, and
// Claude reads the file it names.

const (
	// mentionLimit is how many files one answer lists.
	mentionLimit = 30
	// mentionMax is how many files of a project are looked through.
	mentionMax = 50_000
	// mentionFresh is how long a project's list is reused.
	mentionFresh = 30 * time.Second
)

// mentionSkip are folders that hold what nobody writes by hand.
var mentionSkip = map[string]bool{
	".git": true, "node_modules": true, "build": true, ".dart_tool": true,
	"Pods": true, "dist": true, "target": true, "vendor": true, ".venv": true,
	"venv": true, "__pycache__": true, ".gradle": true, ".idea": true,
	".next": true, "DerivedData": true, ".cache": true,
}

type fileList struct {
	at    time.Time
	paths []string // relative, with / between folders; folders end in /
}

type mentionCache struct {
	mu    sync.Mutex
	lists map[string]fileList
}

// ProjectFiles are up to 30 files and folders of the conversation's project
// that match q, the best first; with q empty, the ones nearest the top.
func (m *Manager) ProjectFiles(ctx context.Context, id, q string) ([]string, error) {
	t, err := m.Thread(id)
	if err != nil {
		return nil, err
	}
	paths := m.mentions.list(ctx, t.Cwd)
	return matchPaths(paths, q, mentionLimit), nil
}

func (c *mentionCache) list(ctx context.Context, root string) []string {
	c.mu.Lock()
	if l, ok := c.lists[root]; ok && time.Since(l.at) < mentionFresh {
		c.mu.Unlock()
		return l.paths
	}
	c.mu.Unlock()
	files := gitFiles(ctx, root)
	if files == nil {
		files = walkFiles(root)
	}
	paths := withFolders(files)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lists == nil {
		c.lists = map[string]fileList{}
	}
	c.lists[root] = fileList{at: time.Now(), paths: paths}
	return paths
}

// gitFiles are the files git knows of in root, tracked or not ignored; nil
// when root is not in a git repository or git is missing.
func gitFiles(ctx context.Context, root string) []string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "--cached", "--others", "--exclude-standard")
	configureProc(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var files []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			files = append(files, l)
			if len(files) >= mentionMax {
				break
			}
		}
	}
	if files == nil {
		files = []string{}
	}
	return files
}

// walkFiles lists root's files without git, skipping what is generated.
func walkFiles(root string) []string {
	files := []string{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && p != root {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != root && (mentionSkip[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return fs.SkipDir
			}
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil {
			files = append(files, filepath.ToSlash(rel))
		}
		if len(files) >= mentionMax {
			return fs.SkipAll
		}
		return nil
	})
	return files
}

// withFolders adds each file's folders, ending in /, and sorts the list.
func withFolders(files []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(files)+len(files)/4)
	for _, f := range files {
		out = append(out, f)
		for d := path.Dir(f); d != "." && d != "/" && !seen[d]; d = path.Dir(d) {
			seen[d] = true
			out = append(out, d+"/")
		}
	}
	sort.Strings(out)
	return out
}

// matchPaths ranks paths for q, case aside: a name that starts with q, then
// a name with q in it, then a path with q in it, then a path that has q's
// letters in order. Shallower and shorter paths come first in each.
func matchPaths(paths []string, q string, limit int) []string {
	q = strings.ToLower(strings.TrimSpace(q))
	type hit struct {
		p     string
		rank  int
		depth int
	}
	var hits []hit
	for _, p := range paths {
		lp := strings.ToLower(p)
		name := path.Base(strings.TrimSuffix(lp, "/"))
		rank := -1
		switch {
		case q == "":
			rank = 0
		case strings.HasPrefix(name, q):
			rank = 0
		case strings.Contains(name, q):
			rank = 1
		case strings.Contains(lp, q):
			rank = 2
		case inOrder(lp, q):
			rank = 3
		}
		if rank >= 0 {
			hits = append(hits, hit{p, rank, strings.Count(strings.TrimSuffix(p, "/"), "/")})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.depth != b.depth {
			return a.depth < b.depth
		}
		if len(a.p) != len(b.p) {
			return len(a.p) < len(b.p)
		}
		return a.p < b.p
	})
	out := []string{}
	for i := 0; i < len(hits) && i < limit; i++ {
		out = append(out, hits[i].p)
	}
	return out
}

// inOrder reports whether s has q's letters in order.
func inOrder(s, q string) bool {
	i := 0
	for _, r := range s {
		if i < len(q) && strings.HasPrefix(q[i:], string(r)) {
			i += len(string(r))
		}
	}
	return i == len(q)
}
