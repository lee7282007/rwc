package api

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/claudearchive"
	"github.com/lee7282007/rwc/server/config"
)

func TestClaudeRecordsOverHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := t.TempDir()
	h := &AgentsHandler{cfg: &config.Config{DataDir: data}}
	r := gin.New()
	r.GET("/api/agents/claude-records/manifest", h.ClaudeRecordsManifest)
	r.POST("/api/agents/claude-records/put", h.ClaudeRecordsPut)
	srv := httptest.NewServer(r)
	defer srv.Close()

	root := filepath.Join(t.TempDir(), "projects")
	src := filepath.Join(root, "C--project-zhongcan", "02d62fe7.jsonl")
	os.MkdirAll(filepath.Join(root, "C--project-zhongcan", "memory"), 0o700)
	os.WriteFile(src, []byte("{\"a\":1}\n"), 0o600)
	os.WriteFile(filepath.Join(root, "C--project-zhongcan", "memory", "MEMORY.md"), []byte("- 民国报纸\n"), 0o600)

	remote := claudeRemote{url: srv.URL, client: srv.Client(), token: func() string { return "" }}
	p := &claudearchive.Pusher{Root: func() string { return root },
		Target: func() (string, claudearchive.Remote, bool) { return "desktop-pc.pb", remote, true }}
	if st, err := p.Once(context.Background()); err != nil || st.Files != 2 {
		t.Fatalf("push: %+v %v", st, err)
	}
	// A tail, then a tail that does not fit (the copy was changed): it goes whole.
	f, _ := os.OpenFile(src, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("{\"b\":2}\n")
	f.Close()
	later := time.Now().Add(time.Minute)
	os.Chtimes(src, later, later)
	if _, err := p.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(data, "claude-records", "desktop-pc.pb", "projects", "C--project-zhongcan", "02d62fe7.jsonl")
	if b, _ := os.ReadFile(dst); string(b) != "{\"a\":1}\n{\"b\":2}\n" {
		t.Fatalf("copy %q", b)
	}
	os.WriteFile(dst, []byte("{\"X\":9}\n"), 0o600) // same length as the first line
	os.Chtimes(dst, time.Unix(1, 0), time.Unix(1, 0))
	os.WriteFile(src, []byte("{\"a\":1}\n{\"b\":2}\n{\"c\":3}\n"), 0o600)
	later = later.Add(time.Minute)
	os.Chtimes(src, later, later)
	if _, err := p.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "{\"a\":1}\n{\"b\":2}\n{\"c\":3}\n" {
		t.Fatalf("after mismatch %q", b)
	}
	m, err := remote.Manifest(context.Background(), "desktop-pc.pb")
	if err != nil || len(m) != 2 {
		t.Fatalf("manifest %v %v", m, err)
	}
}

func TestClaudeRecordsNeedTheDataFolder(t *testing.T) {
	h := &AgentsHandler{cfg: &config.Config{}}
	if _, err := h.claudeRecords().Manifest("mac.pb"); err == nil {
		t.Fatal("kept records with no data folder")
	}
}
