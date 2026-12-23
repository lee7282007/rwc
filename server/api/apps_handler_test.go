package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// newAppsNode serves the app routes for a node owned by owner-1, with the
// caller's account set by callerUserID.
func newAppsNode(t *testing.T, callerUserID string) *recNode {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	h := &AppsHandler{db: db, cfg: &config.Config{UserID: "owner-1"}}
	v := auth.New(stubLookup{userID: callerUserID}, time.Minute, time.Hour)
	r := gin.New()
	r.Use(DeviceIdentity())
	r.Use(ShadowAuth(v, NewAuthStats(), db))
	registerAppRoutes(r.Group("/api"), h)
	return &recNode{r: r, db: db}
}

func writeVocab(t *testing.T, db *database.DB, owner string, perms ...string) {
	t.Helper()
	_, _, err := db.WriteAppVersion(owner, database.AppWrite{
		Manifest:  model.AppManifest{ID: "local.vocab", Name: "背单词", Version: "1.0.0", API: 1, Permissions: perms},
		Files:     map[string][]byte{"index.html": []byte("<h1>背单词</h1>"), "app.js": []byte("go()")},
		CreatedBy: "Mac mini · Claude Code",
	})
	if err != nil {
		t.Fatal(err)
	}
}

func decodeJSON(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return m
}

func (n *recNode) call(t *testing.T, id, method string, args any) map[string]any {
	t.Helper()
	w := n.do(t, http.MethodPost, "/api/apps/"+id+"/call", "dev-1", jsonBody(map[string]any{"method": method, "args": args}))
	if w.Code != http.StatusOK {
		t.Fatalf("%s = %d %s", method, w.Code, w.Body)
	}
	return decodeJSON(t, w.Body.Bytes())
}

func TestAppsAPIServesFilesAndTabs(t *testing.T) {
	n := newAppsNode(t, "owner-1")
	writeVocab(t, n.db, "owner-1")

	w := n.do(t, http.MethodGet, "/api/apps", "dev-1", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"local.vocab"`) ||
		!strings.Contains(w.Body.String(), `"tabs":["builtin:work","builtin:photos","builtin:audio","builtin:docs"]`) {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}

	w = n.do(t, http.MethodGet, "/api/apps/local.vocab/versions/1", "dev-1", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"path":"app.js"`) {
		t.Fatalf("version = %d %s", w.Code, w.Body)
	}
	w = n.do(t, http.MethodGet, "/api/apps/local.vocab/versions/1/raw/index.html", "dev-1", nil)
	if w.Code != http.StatusOK || w.Body.String() != "<h1>背单词</h1>" ||
		w.Header().Get("Content-Type") != "text/html; charset=utf-8" || w.Header().Get("ETag") == "" {
		t.Fatalf("raw = %d %q %v", w.Code, w.Body, w.Header())
	}
	if w := n.do(t, http.MethodGet, "/api/apps/local.vocab/versions/1/raw/nope.js", "dev-1", nil); w.Code != http.StatusNotFound {
		t.Errorf("missing file = %d", w.Code)
	}

	w = n.do(t, http.MethodPut, "/api/tabs", "dev-1", jsonBody(map[string]any{"tabs": []string{"builtin:work", "app:local.vocab"}}))
	if w.Code != http.StatusOK {
		t.Fatalf("set tabs = %d %s", w.Code, w.Body)
	}
	w = n.do(t, http.MethodPut, "/api/tabs", "dev-1", jsonBody(map[string]any{"tabs": []string{"app:local.none"}}))
	if w.Code != http.StatusBadRequest {
		t.Errorf("tab for a missing app = %d", w.Code)
	}
	w = n.do(t, http.MethodGet, "/api/tabs", "dev-1", nil)
	if !strings.Contains(w.Body.String(), `["builtin:work","app:local.vocab"]`) {
		t.Errorf("tabs = %s", w.Body)
	}
}

func TestAppCallsUseTheAppsOwnDataAndCheckPermissions(t *testing.T) {
	n := newAppsNode(t, "owner-1")
	writeVocab(t, n.db, "owner-1")

	if got := n.call(t, "local.vocab", "storage.set", map[string]any{"key": "streak", "value": map[string]any{"days": 3}}); got["result"] != true {
		t.Fatalf("set = %v", got)
	}
	got := n.call(t, "local.vocab", "storage.get", map[string]any{"key": "streak"})
	if r, _ := got["result"].(map[string]any); r["days"] != float64(3) {
		t.Errorf("get = %v", got)
	}
	if got := n.call(t, "local.vocab", "storage.get", map[string]any{"key": "none"}); got["result"] != nil || got["error"] != nil {
		t.Errorf("get missing = %v", got)
	}
	got = n.call(t, "local.vocab", "storage.list", map[string]any{"prefix": "st"})
	if list, _ := got["result"].([]any); len(list) != 1 {
		t.Errorf("list = %v", got)
	}

	// No memo permission asked for: refused, and logged for whoever debugs.
	got = n.call(t, "local.vocab", "memo.add", map[string]any{"text": "复习 apple"})
	if e, _ := got["error"].(map[string]any); e["code"] != "permission_denied" {
		t.Fatalf("memo.add without permission = %v", got)
	}
	if errs, _ := n.db.RecentAppErrors("owner-1", "local.vocab", 5); len(errs) != 1 || errs[0].Method != "memo.add" {
		t.Errorf("errors = %+v", errs)
	}

	// Rev 2 asks for memo.write; it runs once the owner agrees.
	writeVocab(t, n.db, "owner-1", "memo.write")
	w := n.do(t, http.MethodPut, "/api/apps/local.vocab/grants", "dev-1", jsonBody(map[string]any{"granted": []string{"memo.write"}, "rev": 2}))
	if w.Code != http.StatusOK {
		t.Fatalf("grant = %d %s", w.Code, w.Body)
	}
	got = n.call(t, "local.vocab", "memo.add", map[string]any{"text": "复习 apple"})
	if r, _ := got["result"].(map[string]any); r["text"] != "复习 apple" {
		t.Fatalf("memo.add = %v", got)
	}
	memos, _ := n.db.ListMemos(database.MemoFilter{Owner: "owner-1"})
	if len(memos) != 1 || memos[0].CreatedBy != "应用 · 背单词" {
		t.Errorf("memos = %+v", memos)
	}
	// memo.write does not give memo.read.
	if got := n.call(t, "local.vocab", "memo.list", nil); got["error"] == nil {
		t.Errorf("memo.list without memo.read = %v", got)
	}

	if got := n.call(t, "local.vocab", "files.delete", nil); got["error"].(map[string]any)["code"] != "unknown_method" {
		t.Errorf("unknown = %v", got)
	}
	if got := n.call(t, "local.vocab", "storage.set", map[string]any{"key": "x", "value": strings.Repeat("a", 300<<10)}); got["error"].(map[string]any)["code"] != "too_large" {
		t.Errorf("big value = %v", got)
	}

	// Turned off, it can make no calls.
	n.do(t, http.MethodPut, "/api/apps/local.vocab/enabled", "dev-1", jsonBody(map[string]any{"enabled": false}))
	if got := n.call(t, "local.vocab", "storage.get", map[string]any{"key": "streak"}); got["error"].(map[string]any)["code"] != "disabled" {
		t.Errorf("disabled app call = %v", got)
	}
}

func TestAppsAreEachAccountsOwn(t *testing.T) {
	n := newAppsNode(t, "member-2")
	writeVocab(t, n.db, "owner-1")
	if w := n.do(t, http.MethodGet, "/api/apps/local.vocab", "dev-1", nil); w.Code != http.StatusNotFound {
		t.Errorf("member sees the owner's app: %d", w.Code)
	}
	if w := n.do(t, http.MethodPost, "/api/apps/local.vocab/call", "dev-1",
		jsonBody(map[string]any{"method": "storage.get", "args": map[string]any{"key": "x"}})); w.Code != http.StatusNotFound {
		t.Errorf("member calls as the owner's app: %d", w.Code)
	}
}

func TestAppRollbackAndDelete(t *testing.T) {
	n := newAppsNode(t, "owner-1")
	writeVocab(t, n.db, "owner-1")
	writeVocab(t, n.db, "owner-1")
	w := n.do(t, http.MethodPost, "/api/apps/local.vocab/rollback", "dev-1", nil)
	if w.Code != http.StatusOK || decodeJSON(t, w.Body.Bytes())["rev"] != float64(1) {
		t.Fatalf("rollback = %d %s", w.Code, w.Body)
	}
	if w := n.do(t, http.MethodPost, "/api/apps/local.vocab/rollback", "dev-1", nil); w.Code != http.StatusBadRequest {
		t.Errorf("rollback past the first = %d", w.Code)
	}
	if w := n.do(t, http.MethodDelete, "/api/apps/local.vocab", "dev-1", nil); w.Code != http.StatusOK {
		t.Errorf("delete = %d", w.Code)
	}
	if w := n.do(t, http.MethodGet, "/api/apps/local.vocab", "dev-1", nil); w.Code != http.StatusNotFound {
		t.Errorf("after delete = %d", w.Code)
	}
}
