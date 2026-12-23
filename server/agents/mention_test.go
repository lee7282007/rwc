package agents

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMatchPathsRanksNamesFirst(t *testing.T) {
	paths := withFolders([]string{
		"app/lib/agents/agent_models.dart",
		"app/lib/agents/agent_tools.dart",
		"app/test/agent_chat_test.dart",
		"server/agents/models.go",
		"README.md",
	})
	got := matchPaths(paths, "models", 10)
	want := []string{"server/agents/models.go", "app/lib/agents/agent_models.dart"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("models → %v", got)
	}
	// A folder matches by its name too, and letters in order find a path.
	if got := matchPaths(paths, "agents", 2); !reflect.DeepEqual(got, []string{"server/agents/", "app/lib/agents/"}) {
		t.Fatalf("agents → %v", got)
	}
	if got := matchPaths(paths, "rdm", 10); !reflect.DeepEqual(got, []string{"README.md"}) {
		t.Fatalf("rdm → %v", got)
	}
	// Nothing typed: the top of the project first.
	if got := matchPaths(paths, "", 3); !reflect.DeepEqual(got, []string{"app/", "server/", "README.md"}) {
		t.Fatalf("empty → %v", got)
	}
	if got := matchPaths(paths, "zzz", 10); len(got) != 0 {
		t.Fatalf("zzz → %v", got)
	}
}

func TestProjectFilesWalksWithoutGit(t *testing.T) {
	m, _, _ := newTestManager(t)
	th := create(t, m, "hi")
	for _, f := range []string{"main.go", "pkg/util.go", "node_modules/x/index.js", ".git/config", "build/out.bin"} {
		p := filepath.Join(th.Cwd, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := m.ProjectFiles(context.Background(), th.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"pkg/", "main.go", "pkg/util.go"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %v", got)
	}
	if got, _ := m.ProjectFiles(context.Background(), th.ID, "util"); !reflect.DeepEqual(got, []string{"pkg/util.go"}) {
		t.Fatalf("util → %v", got)
	}
	if _, err := m.ProjectFiles(context.Background(), "nope", ""); err == nil {
		t.Fatal("no error for a missing thread")
	}
}
