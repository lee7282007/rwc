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

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestApplyWritesSharedAndAddsImportOnTop(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	own := "# 本机专属\n- something local\n"
	os.WriteFile(filepath.Join(home, ".claude", "CLAUDE.md"), []byte(own), 0o644)

	changed, err := Apply(home, []byte("# 全局设定\n"))
	if err != nil || !changed {
		t.Fatalf("Apply = %v, %v", changed, err)
	}
	if got := readFile(t, filepath.Join(home, ".claude", FileName)); got != "# 全局设定\n" {
		t.Fatalf("shared = %q", got)
	}
	md := readFile(t, filepath.Join(home, ".claude", "CLAUDE.md"))
	if !strings.HasPrefix(md, ImportLine+"\n\n") || !strings.HasSuffix(md, own) {
		t.Fatalf("CLAUDE.md = %q", md)
	}

	// Same content again: nothing to do, the import is not added twice.
	changed, err = Apply(home, []byte("# 全局设定\n"))
	if err != nil || changed {
		t.Fatalf("second Apply = %v, %v", changed, err)
	}
	if n := strings.Count(readFile(t, filepath.Join(home, ".claude", "CLAUDE.md")), ImportLine); n != 1 {
		t.Fatalf("import appears %d times", n)
	}
}

func TestApplyCreatesClaudeMDAndKeepsExistingImport(t *testing.T) {
	home := t.TempDir()
	if _, err := Apply(home, []byte("x\n")); err != nil {
		t.Fatal(err)
	}
	if md := readFile(t, filepath.Join(home, ".claude", "CLAUDE.md")); md != ImportLine+"\n" {
		t.Fatalf("new CLAUDE.md = %q", md)
	}

	// An import the owner put lower down counts; the file is left alone.
	md := "# mine\n\n  " + ImportLine + "  \n"
	os.WriteFile(filepath.Join(home, ".claude", "CLAUDE.md"), []byte(md), 0o644)
	if _, err := Apply(home, []byte("y\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(home, ".claude", "CLAUDE.md")); got != md {
		t.Fatalf("CLAUDE.md changed to %q", got)
	}
}

func TestApplyRefusesEmpty(t *testing.T) {
	home := t.TempDir()
	Apply(home, []byte("keep\n"))
	if _, err := Apply(home, []byte(" \n\t")); err == nil {
		t.Fatal("empty settings were accepted")
	}
	if got := readFile(t, filepath.Join(home, ".claude", FileName)); got != "keep\n" {
		t.Fatalf("shared = %q", got)
	}
}

func TestReadMissingIsNotAnError(t *testing.T) {
	sh, err := Read(t.TempDir())
	if err != nil || sh.Exists {
		t.Fatalf("Read = %+v, %v", sh, err)
	}
}

// primaryServer serves home's settings the way the 主节点 does and checks
// the account login.
func primaryServer(t *testing.T, home string) (*httptest.Server, Target) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != Path || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		sh, err := Read(home)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		json.NewEncoder(w).Encode(sh)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return srv, Target{Name: u.Hostname(), Port: port}
}

func TestSyncerPullsFromPrimary(t *testing.T) {
	primary, host := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(primary, ".claude"), 0o755)
	os.WriteFile(filepath.Join(primary, ".claude", FileName), []byte("# v1\n"), 0o644)
	srv, target := primaryServer(t, primary)

	s := &Syncer{
		Primary: func() (Target, bool) { return target, true },
		Client:  srv.Client(),
		Token:   func() string { return "tok" },
		Homes:   func() []string { return []string{host} },
	}
	if err := s.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(host, ".claude", FileName)); got != "# v1\n" {
		t.Fatalf("host shared = %q", got)
	}

	// An edit on the 主节点 reaches the host on the next pull.
	os.WriteFile(filepath.Join(primary, ".claude", FileName), []byte("# v2\n"), 0o644)
	if err := s.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(host, ".claude", FileName)); got != "# v2\n" {
		t.Fatalf("host shared = %q", got)
	}

	// The 主节点 losing its file leaves the host's copy in place.
	os.Remove(filepath.Join(primary, ".claude", FileName))
	if err := s.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(host, ".claude", FileName)); got != "# v2\n" {
		t.Fatalf("host shared = %q", got)
	}
}

func TestSyncerWithoutPrimaryOrLogin(t *testing.T) {
	s := &Syncer{Primary: func() (Target, bool) { return Target{}, false }}
	if err := s.Once(context.Background()); err != ErrNoPrimary {
		t.Fatalf("Once = %v", err)
	}

	primary, host := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(primary, ".claude"), 0o755)
	os.WriteFile(filepath.Join(primary, ".claude", FileName), []byte("# v1\n"), 0o644)
	srv, target := primaryServer(t, primary)
	s = &Syncer{
		Primary: func() (Target, bool) { return target, true },
		Client:  srv.Client(),
		Token:   func() string { return "wrong" },
		Homes:   func() []string { return []string{host} },
	}
	if err := s.Once(context.Background()); err == nil {
		t.Fatal("a refused pull reported success")
	}
	if _, err := os.Stat(filepath.Join(host, ".claude", FileName)); err == nil {
		t.Fatal("wrote settings after a refused pull")
	}
}
