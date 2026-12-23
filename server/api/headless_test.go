package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
)

func TestAServerServesOnlyTheAIAndOnlyToItsOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := agents.New(db, agents.Options{Launcher: &quietClaude{}, ClaudeProjects: t.TempDir()})
	defer m.Close()
	home := t.TempDir()
	root := filepath.Join(home, "rwc", "projects")
	v := auth.New(stubLookup{userID: "owner-1"}, time.Minute, time.Hour)
	r := HeadlessRouter(&config.Config{UserID: "owner-1"}, v, m, home, root, nil)

	get := func(path, token string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	if c := get("/api/system/status", ""); c != http.StatusOK {
		t.Fatalf("status: %d", c)
	}
	if c := get("/api/agents/claude-login", ""); c != http.StatusUnauthorized {
		t.Fatalf("no login got %d", c)
	}
	if c := get("/api/agents/claude-login", "owner-token"); c != http.StatusOK {
		t.Fatalf("the owner got %d", c)
	}
	if c := get("/api/photos", "owner-token"); c != http.StatusNotFound {
		t.Fatalf("photos on a server: %d", c)
	}
}
