package sharedcfg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestProjectKeyMatchesClaudeCode(t *testing.T) {
	for in, want := range map[string]string{
		"/home/linuxbox/Documents/ai_film":       "-home-linuxbox-Documents-ai-film",
		"/Users/alice/Documents/project/backup":  "-Users-alice-Documents-project-backup",
		`C:\project\MMMU`:                        "C--project-MMMU",
		"/Volumes/My Passport/knowledge/guandao": "-Volumes-My-Passport-knowledge-guandao",
	} {
		if got := ProjectKey(in); got != want {
			t.Errorf("ProjectKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStoreKeepsEntriesAndMemory(t *testing.T) {
	s := OpenStore(t.TempDir())
	if err := s.Put(Project{Name: "Bad Name"}); err == nil {
		t.Fatal("accepted a name with spaces and capitals")
	}
	if err := s.PutMemory("zhongcan", "a.md", []byte("x")); err != ErrUnknownProject {
		t.Fatalf("memory for an unknown project: %v", err)
	}
	s.Put(Project{Name: "zhongcan", Title: "中餐", Code: []CodeLocation{{Host: "mac.pb", Path: "~/zc"}}})
	s.Put(Project{Name: "stock"})
	s.Put(Project{Name: "zhongcan", Title: "中餐知识库", Code: []CodeLocation{{Host: "mac.pb", Path: "~/zc"}}})
	if err := s.PutMemory("zhongcan", "../x.md", []byte("x")); err == nil {
		t.Fatal("accepted a file name that climbs out")
	}
	s.PutMemory("zhongcan", "MEMORY.md", []byte("- [a](a.md)\n"))
	s.PutMemory("zhongcan", "a.md", []byte("fact a\n"))
	s.DeleteMemory("zhongcan", "a.md")

	reg, err := s.Load()
	if err != nil || len(reg.Projects) != 2 {
		t.Fatalf("Load = %+v, %v", reg, err)
	}
	if reg.Projects[0].Name != "stock" || reg.Projects[1].Title != "中餐知识库" {
		t.Fatalf("entries = %+v", reg.Projects)
	}
	if m := reg.Projects[1].Memory; len(m) != 1 || m["MEMORY.md"] != "- [a](a.md)\n" {
		t.Fatalf("memory = %v", m)
	}
}

func TestApplyProjectsBuildsFolderBlockAndMemory(t *testing.T) {
	home, root := t.TempDir(), filepath.Join(t.TempDir(), "projects")
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	reg := Registry{Projects: []Project{{
		Name:   "zhongcan",
		Title:  "中餐知识库",
		Code:   []CodeLocation{{Host: "mac.pb", Path: "~/Documents/project/zhongcan"}},
		Notes:  map[string]string{"linuxbox.pb": "去 156 要经 Mac 再经 st550", "win.pb": "not for here"},
		Memory: map[string]string{"MEMORY.md": "- [a](a.md)\n", "a.md": "fact a\n"},
	}}}
	if _, err := ApplyProjects(home, root, "linuxbox.pb", reg); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "zhongcan")
	md := readFile(t, filepath.Join(dir, "CLAUDE.md"))
	if !strings.Contains(md, "mac.pb:~/Documents/project/zhongcan") || !strings.Contains(md, "去 156 要经 Mac 再经 st550") || strings.Contains(md, "not for here") {
		t.Fatalf("CLAUDE.md = %q", md)
	}
	// The files are on the Mac: the block says how to fetch them, not copy.
	if !strings.Contains(md, "只有项目记忆，没有项目文件") || !strings.Contains(md, "不要把整个项目复制过来") {
		t.Fatalf("CLAUDE.md lacks how to fetch the files: %q", md)
	}
	mem := filepath.Join(home, ".claude", "projects", ProjectKey(dir), "memory")
	if got := readFile(t, filepath.Join(mem, "a.md")); got != "fact a\n" {
		t.Fatalf("a.md = %q", got)
	}

	// The owner's own words in CLAUDE.md survive a changed block.
	os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(md+"\n我自己的笔记\n"), 0o644)
	reg.Projects[0].Notes["linuxbox.pb"] = "经 Mac 中转"
	if _, err := ApplyProjects(home, root, "linuxbox.pb", reg); err != nil {
		t.Fatal(err)
	}
	md = readFile(t, filepath.Join(dir, "CLAUDE.md"))
	if !strings.Contains(md, "经 Mac 中转") || strings.Contains(md, "去 156") || !strings.HasSuffix(md, "我自己的笔记\n") || strings.Count(md, blockStart) != 1 {
		t.Fatalf("CLAUDE.md after change = %q", md)
	}
}

func TestAFolderThatIsTheCodeKeepsItsOwnCLAUDEmd(t *testing.T) {
	home, root := t.TempDir(), filepath.Join(t.TempDir(), "projects")
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	dir := filepath.Join(root, "stock")
	reg := Registry{Projects: []Project{{Name: "stock", Code: []CodeLocation{{Host: "win.pb", Path: `C:\project\stock`}}}}}
	if _, err := ApplyProjects(home, root, "linuxbox.pb", reg); err != nil {
		t.Fatal(err)
	}

	// The code is copied in, with a CLAUDE.md of its own after rwc's
	// stub, and the 项目名册 now places the code in this folder.
	md := readFile(t, filepath.Join(dir, "CLAUDE.md"))
	os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(md+"\n# stock\n项目自己的说明\n"), 0o644)
	reg.Projects[0].Code = append(reg.Projects[0].Code, CodeLocation{Host: "linuxbox.pb", Path: dir})
	if _, err := ApplyProjects(home, root, "linuxbox.pb", reg); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, "CLAUDE.md")); got != "# stock\n项目自己的说明\n" {
		t.Fatalf("CLAUDE.md = %q, want the project's own words only", got)
	}
	local := readFile(t, filepath.Join(dir, "CLAUDE.local.md"))
	if !strings.Contains(local, blockStart) || !strings.Contains(local, dir+"（就是这台）") || strings.Contains(local, "只有项目记忆") {
		t.Fatalf("CLAUDE.local.md = %q", local)
	}

	// A stub with nothing else in it goes away altogether.
	os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(md), 0o644)
	if _, err := ApplyProjects(home, root, "linuxbox.pb", reg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "CLAUDE.md")); !os.IsNotExist(err) {
		t.Fatalf("stub CLAUDE.md still there: %v", err)
	}
}

func TestApplyMemoryNeverOverwritesALocalEdit(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{"MEMORY.md": "- [a](a.md)\n", "a.md": "v1\n"}
	if _, err := applyMemory(dir, files, dir); err != nil {
		t.Fatal(err)
	}

	// An untouched file follows the registry.
	files["a.md"] = "v2\n"
	applyMemory(dir, files, dir)
	if got := readFile(t, filepath.Join(dir, "a.md")); got != "v2\n" {
		t.Fatalf("untouched a.md = %q", got)
	}

	// Edited here: kept; the registry's next version goes beside it.
	os.WriteFile(filepath.Join(dir, "a.md"), []byte("mine\n"), 0o644)
	files["a.md"] = "v3\n"
	applyMemory(dir, files, dir)
	if got := readFile(t, filepath.Join(dir, "a.md")); got != "mine\n" {
		t.Fatalf("edited a.md = %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "a.upstream.md")); got != "v3\n" {
		t.Fatalf("a.upstream.md = %q", got)
	}

	// MEMORY.md edited here gains the registry's new lines, and keeps its
	// own lines on later pulls too.
	os.WriteFile(filepath.Join(dir, "MEMORY.md"), []byte("- [a](a.md)\n- [mine](mine.md)\n"), 0o644)
	files["MEMORY.md"] = "- [a](a.md)\n- [b](b.md)\n"
	files["b.md"] = "fact b\n"
	applyMemory(dir, files, dir)
	want := "- [a](a.md)\n- [mine](mine.md)\n- [b](b.md)\n"
	if got := readFile(t, filepath.Join(dir, "MEMORY.md")); got != want {
		t.Fatalf("merged MEMORY.md = %q", got)
	}
	applyMemory(dir, files, dir)
	if got := readFile(t, filepath.Join(dir, "MEMORY.md")); got != want {
		t.Fatalf("MEMORY.md after another pull = %q", got)
	}

	// A file only this host has is left alone.
	os.WriteFile(filepath.Join(dir, "mine.md"), []byte("only here\n"), 0o644)
	applyMemory(dir, files, dir)
	if got := readFile(t, filepath.Join(dir, "mine.md")); got != "only here\n" {
		t.Fatalf("mine.md = %q", got)
	}
}

func TestApplyMemoryKeepsAFileThatWasThereFirst(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.md"), []byte("written here first\n"), 0o644)
	applyMemory(dir, map[string]string{"a.md": "from the registry\n"}, dir)
	if got := readFile(t, filepath.Join(dir, "a.md")); got != "written here first\n" {
		t.Fatalf("a.md = %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "a.upstream.md")); got != "from the registry\n" {
		t.Fatalf("a.upstream.md = %q", got)
	}
}

func TestSyncerBuildsProjectsFromThePrimary(t *testing.T) {
	store := OpenStore(t.TempDir())
	store.Put(Project{Name: "zhongcan", Code: []CodeLocation{{Host: "mac.pb", Path: "~/zc"}}})
	store.PutMemory("zhongcan", "a.md", []byte("fact a\n"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case Path:
			json.NewEncoder(w).Encode(Shared{})
		case ProjectsPath:
			reg, _ := store.Load()
			json.NewEncoder(w).Encode(reg)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	root := filepath.Join(home, "rwc", "projects")
	s := &Syncer{
		Primary:     func() (Target, bool) { return Target{Name: u.Hostname(), Port: port}, true },
		Client:      srv.Client(),
		Token:       func() string { return "tok" },
		Homes:       func() []string { return []string{home} },
		ProjectRoot: func(string) string { return root },
		Self:        func() string { return "linuxbox.pb" },
	}
	if err := s.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "zhongcan")
	if !strings.Contains(readFile(t, filepath.Join(dir, "CLAUDE.md")), "mac.pb:~/zc") {
		t.Fatal("CLAUDE.md missing the code location")
	}
	mem := filepath.Join(home, ".claude", "projects", ProjectKey(dir), "memory", "a.md")
	if got := readFile(t, mem); got != "fact a\n" {
		t.Fatalf("memory = %q", got)
	}
}

func TestProjectHomesLeavesRootOutWhenOthersExist(t *testing.T) {
	if got := projectHomes([]string{"/root", "/home/linuxbox"}); len(got) != 1 || got[0] != "/home/linuxbox" {
		t.Fatalf("got %v", got)
	}
	if got := projectHomes([]string{"/root"}); len(got) != 1 || got[0] != "/root" {
		t.Fatalf("got %v", got)
	}
}

// TestACopyLeftFromTheOldSyncIsMarkedStale: before 2026-11-18 whole
// projects were copied to every host. Such a copy is no longer kept up to
// date, so the AI is told not to work in it.
func TestACopyLeftFromTheOldSyncIsMarkedStale(t *testing.T) {
	home, root := t.TempDir(), filepath.Join(t.TempDir(), "projects")
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	dir := filepath.Join(root, "mmmu")
	os.MkdirAll(filepath.Join(dir, ".rwc-sync"), 0o755)
	os.WriteFile(filepath.Join(dir, ".rwc-sync", "state.json"), []byte("{}"), 0o644)
	reg := Registry{Projects: []Project{{Name: "mmmu", Code: []CodeLocation{{Host: "mac.pb", Path: "/Volumes/DataDrive/rwc/projects/chuangxin/shenhe"}}}}}
	if _, err := ApplyProjects(home, root, "linuxbox.pb", reg); err != nil {
		t.Fatal(err)
	}
	local := readFile(t, filepath.Join(dir, "CLAUDE.local.md"))
	if !strings.Contains(local, "不再同步") || !strings.Contains(local, "只有项目记忆") {
		t.Fatalf("CLAUDE.local.md = %q", local)
	}
}

// TestAHostThatNamesItsLoginIsStillThisHost: the 项目名册 writes
// alice@xxx.pb where ssh needs the account.
func TestAHostThatNamesItsLoginIsStillThisHost(t *testing.T) {
	if CodeHost("alice@home-mac-mini.pb") != "home-mac-mini.pb" || CodeHost("mac.pb") != "mac.pb" {
		t.Fatal("CodeHost")
	}
	home, root := t.TempDir(), filepath.Join(t.TempDir(), "projects")
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	dir := filepath.Join(root, "orangepi")
	reg := Registry{Projects: []Project{{Name: "orangepi", Code: []CodeLocation{{Host: "alice@mac.pb", Path: dir}}}}}
	if _, err := ApplyProjects(home, root, "mac.pb", reg); err != nil {
		t.Fatal(err)
	}
	local := readFile(t, filepath.Join(dir, "CLAUDE.local.md"))
	if !strings.Contains(local, "alice@mac.pb:"+dir+"（就是这台）") || strings.Contains(local, "只有项目记忆") {
		t.Fatalf("CLAUDE.local.md = %q", local)
	}
	if _, err := ApplyProjects(home, filepath.Join(t.TempDir(), "p"), "linuxbox.pb", reg); err != nil {
		t.Fatal(err)
	}
}
