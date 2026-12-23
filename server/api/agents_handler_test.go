package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

// quietClaude is a Claude Code that reads what it is told and says nothing.
type quietClaude struct {
	mu    sync.Mutex
	lines []map[string]any
}

type quietProc struct {
	inW  *io.PipeWriter
	outR *io.PipeReader
	outW *io.PipeWriter
	done chan struct{}
	once sync.Once
}

func (q *quietClaude) Find(string) (agents.Install, error) {
	return agents.Install{Path: "/usr/local/bin/claude", Version: "2.1.283 (Claude Code)"}, nil
}

func (q *quietClaude) Launch(agents.Spec) (agents.Process, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &quietProc{inW: inW, outR: outR, outW: outW, done: make(chan struct{})}
	go func() {
		sc := bufio.NewScanner(inR)
		for sc.Scan() {
			var m map[string]any
			_ = json.Unmarshal(sc.Bytes(), &m)
			q.mu.Lock()
			q.lines = append(q.lines, m)
			q.mu.Unlock()
		}
		p.end()
	}()
	return p, nil
}

func (p *quietProc) end() {
	p.once.Do(func() {
		_ = p.outW.Close()
		close(p.done)
	})
}
func (p *quietProc) Stdin() io.WriteCloser { return p.inW }
func (p *quietProc) Stdout() io.Reader     { return p.outR }
func (p *quietProc) Stderr() io.Reader     { return nil }
func (p *quietProc) Wait() error           { <-p.done; return nil }
func (p *quietProc) Kill() error           { p.end(); return nil }

const agentsLocalToken = "local-secret-for-tests"

// newAgentsNode serves the agent routes for a node owned by owner-1; a
// bearer token verifies as callerUserID.
func newAgentsNode(t *testing.T, callerUserID string) (*gin.Engine, *agents.Manager) {
	return newAgentsNodeWith(t, callerUserID, agents.Options{})
}

// newAgentsNodeWith is newAgentsNode with the manager's options.
func newAgentsNodeWith(t *testing.T, callerUserID string, opts agents.Options) (*gin.Engine, *agents.Manager) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("RWC_LOCAL_TOKEN", agentsLocalToken)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	opts.Launcher = &quietClaude{}
	opts.ClaudeProjects = t.TempDir()
	m := agents.New(db, opts)
	t.Cleanup(m.Close)
	v := auth.New(stubLookup{userID: callerUserID}, time.Minute, time.Hour)
	r := gin.New()
	r.Use(DeviceIdentity())
	r.Use(ShadowAuth(v, NewAuthStats(), db))
	registerAgentRoutes(r.Group("/api"), &AgentsHandler{m: m, cfg: &config.Config{UserID: "owner-1"}})
	return r, m
}

type who int

const (
	nobody who = iota
	bearer
	localApp
)

func agentReq(t *testing.T, r *gin.Engine, as who, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	switch as {
	case bearer:
		req.Header.Set("Authorization", "Bearer account-token")
	case localApp:
		req.Header.Set("X-Local-Token", agentsLocalToken)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func codeOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	s, _ := m["code"].(string)
	return s
}

func TestOutsideSessionsAreTheOwnersAndContinuingNeedsPhoneControl(t *testing.T) {
	r, _ := newAgentsNode(t, "owner-1")
	const sid = "11111111-2222-4333-8444-555555555555"
	if w := agentReq(t, r, nobody, http.MethodGet, "/api/agents/sessions", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d", w.Code)
	}
	w := agentReq(t, r, bearer, http.MethodGet, "/api/agents/sessions", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"sessions":[]`) {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, bearer, http.MethodGet, "/api/agents/sessions/"+sid, nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing session: %d %s", w.Code, w.Body)
	}
	w = agentReq(t, r, bearer, http.MethodPost, "/api/agents/sessions/"+sid+"/continue", map[string]any{})
	if w.Code != http.StatusForbidden || codeOf(t, w) != "operate_disabled" {
		t.Fatalf("continue without phone control: %d %s", w.Code, w.Body)
	}
	agentReq(t, r, localApp, http.MethodPut, "/api/agents/settings", map[string]any{"operate_enabled": true})
	w = agentReq(t, r, bearer, http.MethodPost, "/api/agents/sessions/"+sid+"/continue", map[string]any{})
	if w.Code != http.StatusNotFound {
		t.Fatalf("continue a missing session: %d %s", w.Code, w.Body)
	}
}

func TestAgentRoutesNeedTheOwnersCredential(t *testing.T) {
	r, _ := newAgentsNode(t, "owner-1")
	// No credential: refused even though general enforcement is off.
	if w := agentReq(t, r, nobody, http.MethodGet, "/api/agents", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, bearer, http.MethodGet, "/api/agents", nil); w.Code != http.StatusOK {
		t.Fatalf("owner: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, localApp, http.MethodGet, "/api/agents", nil); w.Code != http.StatusOK {
		t.Fatalf("desktop app: %d %s", w.Code, w.Body)
	}

	member, _ := newAgentsNode(t, "member-2")
	if w := agentReq(t, member, bearer, http.MethodGet, "/api/agents", nil); w.Code != http.StatusForbidden {
		t.Fatalf("family member: %d %s", w.Code, w.Body)
	}
}

func TestPhoneControlIsOffUntilTurnedOnAtTheComputer(t *testing.T) {
	r, _ := newAgentsNode(t, "owner-1")
	dir := t.TempDir()
	start := map[string]any{"command_id": "c1", "cwd": dir, "text": "hello"}

	w := agentReq(t, r, bearer, http.MethodPost, "/api/agents/threads", start)
	if w.Code != http.StatusForbidden || codeOf(t, w) != "operate_disabled" {
		t.Fatalf("before turning on: %d %s", w.Code, w.Body)
	}
	// The phone cannot turn it on for itself.
	w = agentReq(t, r, bearer, http.MethodPut, "/api/agents/settings", map[string]any{"operate_enabled": true})
	if w.Code != http.StatusForbidden || codeOf(t, w) != "local_only" {
		t.Fatalf("phone flipping the switch: %d %s", w.Code, w.Body)
	}
	w = agentReq(t, r, localApp, http.MethodPut, "/api/agents/settings", map[string]any{"operate_enabled": true})
	if w.Code != http.StatusOK {
		t.Fatalf("desktop turning it on: %d %s", w.Code, w.Body)
	}

	w = agentReq(t, r, bearer, http.MethodPost, "/api/agents/threads", start)
	if w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	var th map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &th)
	id := th["id"].(string)
	if th["origin"] != "phone" || th["mode"] != agents.ModeAuto {
		t.Fatalf("thread = %v", th)
	}

	w = agentReq(t, r, bearer, http.MethodGet, "/api/agents/threads/"+id+"?after=0", nil)
	var view struct {
		Thread map[string]any   `json:"thread"`
		Events []map[string]any `json:"events"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || w.Code != http.StatusOK {
		t.Fatalf("view: %d %s", w.Code, w.Body)
	}
	if len(view.Events) != 1 || view.Events[0]["kind"] != "user" {
		t.Fatalf("events = %v", view.Events)
	}

	w = agentReq(t, r, bearer, http.MethodPost, "/api/agents/threads/"+id+"/requests/nope", map[string]any{"allow": true})
	if w.Code != http.StatusConflict {
		t.Fatalf("answering nothing: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, bearer, http.MethodGet, "/api/agents/threads/missing", nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing thread: %d", w.Code)
	}

	// Turning it off again refuses the next command.
	agentReq(t, r, localApp, http.MethodPut, "/api/agents/settings", map[string]any{"operate_enabled": false})
	w = agentReq(t, r, bearer, http.MethodPost, "/api/agents/threads/"+id+"/messages", map[string]any{"command_id": "m1", "text": "more"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("after turning off: %d %s", w.Code, w.Body)
	}
}

func TestRenamingNeedsTheOwnerButNotPhoneControl(t *testing.T) {
	r, _ := newAgentsNode(t, "owner-1")
	w := agentReq(t, r, localApp, http.MethodPost, "/api/agents/threads",
		map[string]any{"command_id": "c1", "cwd": t.TempDir(), "text": "Use the Bash tool to run exactly: ls"})
	if w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	var th map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &th)
	path := "/api/agents/threads/" + th["id"].(string) + "/title"

	if w := agentReq(t, r, nobody, http.MethodPut, path, map[string]any{"title": "x"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d %s", w.Code, w.Body)
	}
	// Phone control is off: renaming runs nothing, so it is still allowed.
	w = agentReq(t, r, bearer, http.MethodPut, path, map[string]any{"title": "列文件"})
	if w.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	_ = json.Unmarshal(w.Body.Bytes(), &th)
	if th["title"] != "列文件" {
		t.Fatalf("thread = %v", th)
	}
	if w := agentReq(t, r, bearer, http.MethodPut, path, map[string]any{"title": "  "}); w.Code != http.StatusBadRequest {
		t.Fatalf("empty name: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, bearer, http.MethodPut, "/api/agents/threads/t_nope/title", map[string]any{"title": "x"}); w.Code != http.StatusNotFound {
		t.Fatalf("missing: %d %s", w.Code, w.Body)
	}
}

func TestAgentListWaitsForAChange(t *testing.T) {
	r, m := newAgentsNode(t, "owner-1")
	w := agentReq(t, r, bearer, http.MethodGet, "/api/agents", nil)
	var first struct {
		Version int64 `json:"version"`
		Host    struct {
			Providers []struct {
				Available bool `json:"available"`
			} `json:"providers"`
		} `json:"host"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &first)
	if len(first.Host.Providers) != 1 || !first.Host.Providers[0].Available {
		t.Fatalf("host = %s", w.Body)
	}
	done := make(chan int, 1)
	go func() {
		w := agentReq(t, r, bearer, http.MethodGet, "/api/agents?wait=5&since="+itoa(first.Version), nil)
		done <- w.Code
	}()
	time.Sleep(50 * time.Millisecond)
	if err := m.SetOperateEnabled(true); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Fatalf("wait answered %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the list did not wake on a change")
	}
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestClaudeSharedIsTheOwnersAndServesTheFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	r, _ := newAgentsNode(t, "owner-1")

	w := agentReq(t, r, bearer, http.MethodGet, "/api/agents/claude-shared", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"exists":false`) {
		t.Fatalf("no file yet: %d %s", w.Code, w.Body)
	}

	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	os.WriteFile(filepath.Join(home, ".claude", sharedcfg.FileName), []byte("# 全局设定\n"), 0o644)
	w = agentReq(t, r, bearer, http.MethodGet, "/api/agents/claude-shared", nil)
	var sh sharedcfg.Shared
	if err := json.Unmarshal(w.Body.Bytes(), &sh); err != nil || w.Code != http.StatusOK {
		t.Fatalf("serve: %d %s", w.Code, w.Body)
	}
	if !sh.Exists || sh.Content != "# 全局设定\n" || sh.SHA256 != sharedcfg.Sum([]byte(sh.Content)) {
		t.Fatalf("served %+v", sh)
	}

	if w := agentReq(t, r, nobody, http.MethodGet, "/api/agents/claude-shared", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d %s", w.Code, w.Body)
	}
	member, _ := newAgentsNode(t, "member-2")
	if w := agentReq(t, member, bearer, http.MethodGet, "/api/agents/claude-shared", nil); w.Code != http.StatusForbidden {
		t.Fatalf("family member: %d %s", w.Code, w.Body)
	}
}

func TestProjectRegistryIsTheOwnersAndKeepsMemory(t *testing.T) {
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	r, _ := newAgentsNode(t, "owner-1")

	if w := agentReq(t, r, nobody, http.MethodGet, "/api/agents/project-registry", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d %s", w.Code, w.Body)
	}
	w := agentReq(t, r, bearer, http.MethodPut, "/api/agents/project-registry/zhongcan/memory/a.md", map[string]any{"content": "x"})
	if w.Code != http.StatusNotFound {
		t.Fatalf("memory before the project: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, bearer, http.MethodPut, "/api/agents/project-registry/Bad%20Name", map[string]any{}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad name: %d %s", w.Code, w.Body)
	}
	w = agentReq(t, r, localApp, http.MethodPut, "/api/agents/project-registry/zhongcan",
		map[string]any{"title": "中餐知识库", "code": []map[string]string{{"host": "mac.pb", "path": "~/zc"}}})
	if w.Code != http.StatusOK {
		t.Fatalf("put project: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, bearer, http.MethodPut, "/api/agents/project-registry/zhongcan/memory/a.md", map[string]any{"content": "fact a\n"}); w.Code != http.StatusOK {
		t.Fatalf("put memory: %d %s", w.Code, w.Body)
	}

	w = agentReq(t, r, bearer, http.MethodGet, "/api/agents/project-registry", nil)
	var reg sharedcfg.Registry
	if err := json.Unmarshal(w.Body.Bytes(), &reg); err != nil || w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if len(reg.Projects) != 1 || reg.Projects[0].Title != "中餐知识库" || reg.Projects[0].Memory["a.md"] != "fact a\n" {
		t.Fatalf("registry %+v", reg)
	}

	member, _ := newAgentsNode(t, "member-2")
	if w := agentReq(t, member, bearer, http.MethodGet, "/api/agents/project-registry", nil); w.Code != http.StatusForbidden {
		t.Fatalf("family member: %d %s", w.Code, w.Body)
	}
}

func TestProjectFoldersFindsTheCodeFoldersOnThisHost(t *testing.T) {
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	code := t.TempDir()
	prev := meshSelfName
	meshSelfName = func() string { return "mac.pb" }
	t.Cleanup(func() { meshSelfName = prev })
	r, _ := newAgentsNode(t, "owner-1")

	agentReq(t, r, localApp, http.MethodPut, "/api/agents/project-registry/zhongcan",
		map[string]any{"code": []map[string]string{{"host": "other.pb", "path": "/nowhere"}, {"host": "mac.pb", "path": code}}})
	agentReq(t, r, localApp, http.MethodPut, "/api/agents/project-registry/gone",
		map[string]any{"code": []map[string]string{{"host": "mac.pb", "path": filepath.Join(code, "missing")}}})

	w := agentReq(t, r, bearer, http.MethodGet, "/api/agents/project-folders", nil)
	var body struct {
		Folders map[string]string `json:"folders"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK {
		t.Fatalf("folders: %d %s", w.Code, w.Body)
	}
	if len(body.Folders) != 1 || body.Folders["zhongcan"] != code {
		t.Fatalf("folders = %v", body.Folders)
	}
}
