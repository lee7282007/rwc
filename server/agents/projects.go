package agents

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/fsprobe"
)

// Project is a folder the phone can start a conversation in.
type Project struct {
	Path     string    `json:"path"`
	Name     string    `json:"name"`
	LastUsed time.Time `json:"last_used"`
	// From says where it was found: rwc (a conversation here), claude
	// (Claude Code's own history on this computer).
	From string `json:"from"`
}

// Projects lists folders worth offering: where conversations ran here, and
// where Claude Code was used on this computer, most recent first.
func (m *Manager) Projects() []Project {
	byPath := map[string]Project{}
	add := func(p Project) {
		if p.Path == "" {
			return
		}
		if !fsprobe.IsDir(p.Path) {
			return
		}
		if prev, ok := byPath[p.Path]; ok && !prev.LastUsed.Before(p.LastUsed) {
			return
		}
		p.Name = filepath.Base(p.Path)
		byPath[p.Path] = p
	}
	if ts, err := m.store.ListAgentThreads(200); err == nil {
		for _, t := range ts {
			add(Project{Path: t.Cwd, LastUsed: t.UpdatedAt, From: "rwc"})
		}
	}
	for _, p := range claudeHistoryProjects(m.claudeProjects, 40) {
		add(p)
	}
	out := make([]Project, 0, len(byPath))
	for _, p := range byPath {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastUsed.After(out[j].LastUsed) })
	if len(out) > 30 {
		out = out[:30]
	}
	return out
}

// claudeHistoryProjects reads the working folder of Claude Code's recent
// sessions. The folder names under ~/.claude/projects encode the path
// lossily, so the cwd recorded inside the newest session file is used.
func claudeHistoryProjects(root string, limit int) []Project {
	dirs, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	type cand struct {
		file string
		mod  time.Time
	}
	var cands []cand
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(root, d.Name()))
		if err != nil {
			continue
		}
		var best cand
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			info, err := f.Info()
			if err != nil {
				continue
			}
			if info.ModTime().After(best.mod) {
				best = cand{file: filepath.Join(root, d.Name(), f.Name()), mod: info.ModTime()}
			}
		}
		if best.file != "" {
			cands = append(cands, best)
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].mod.After(cands[j].mod) })
	if len(cands) > limit {
		cands = cands[:limit]
	}
	var out []Project
	for _, c := range cands {
		if cwd := sessionCwd(c.file); cwd != "" {
			out = append(out, Project{Path: cwd, LastUsed: c.mod.UTC(), From: "claude"})
		}
	}
	return out
}

// sessionCwd finds the first "cwd" in a session file's first lines.
func sessionCwd(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for i := 0; i < 30 && sc.Scan(); i++ {
		var line struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(sc.Bytes(), &line) == nil && line.Cwd != "" && filepath.IsAbs(line.Cwd) {
			return filepath.Clean(line.Cwd)
		}
	}
	return ""
}
