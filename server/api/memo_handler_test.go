package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// newMemoNode serves the memo routes for a node owned by owner-1, with the
// caller's account set by callerUserID.
func newMemoNode(t *testing.T, callerUserID string) *recNode {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mh := &MemoHandler{db: db, cfg: &config.Config{UserID: "owner-1"}}
	v := auth.New(stubLookup{userID: callerUserID}, time.Minute, time.Hour)
	r := gin.New()
	r.Use(DeviceIdentity())
	r.Use(ShadowAuth(v, NewAuthStats(), db))
	r.GET("/api/memos", mh.List)
	r.POST("/api/memos", mh.Create)
	r.GET("/api/memos/:id", mh.Get)
	r.PATCH("/api/memos/:id", mh.Update)
	r.DELETE("/api/memos/:id", mh.Delete)
	r.POST("/api/memos/:id/logs", mh.AddLog)
	r.POST("/api/memos/:id/accept", mh.Accept)
	r.POST("/api/memos/:id/reopen", mh.Reopen)
	r.GET("/api/memo-workers", mh.Workers)
	return &recNode{r: r, db: db}
}

// The home screen's view of one computer: what it took, with every note, and
// the done item sent back to it, then looked over once redone.
func TestMemoAPIWorkerFeedReopenAndAccept(t *testing.T) {
	n := newMemoNode(t, "owner-1")
	const mac, win = "Mac mini · Claude Code", "Windows · Codex"
	n.db.TouchMemoWorker("owner-1", mac)
	mine := &model.Memo{Text: "导出会议纪要", OwnerUserID: "owner-1", CreatedBy: "我"}
	n.db.CreateMemo(mine)
	n.db.ClaimMemo(mine.ID, "owner-1", mac)
	n.db.AddMemoLog(mine.ID, "owner-1", mac, "导出到 ~/notes/")
	n.db.UpdateMemo(mine.ID, "owner-1", database.MemoChange{Status: memoStrPtr(model.MemoDone)})
	given := &model.Memo{Text: "整理照片", OwnerUserID: "owner-1", Assignee: mac}
	n.db.CreateMemo(given)
	other := &model.Memo{Text: "别人的", OwnerUserID: "owner-1"}
	n.db.CreateMemo(other)
	n.db.ClaimMemo(other.ID, "owner-1", win)

	w := n.do(t, http.MethodGet, "/api/memo-workers", "phone", nil)
	if !strings.Contains(w.Body.String(), mac) {
		t.Fatalf("workers = %s", w.Body)
	}
	var feed struct{ Memos []model.Memo }
	w = n.do(t, http.MethodGet, "/api/memos?logs=1&worker="+url.QueryEscape(mac), "phone", nil)
	json.Unmarshal(w.Body.Bytes(), &feed)
	if len(feed.Memos) != 2 {
		t.Fatalf("feed = %s", w.Body)
	}
	for _, m := range feed.Memos {
		if m.ID == mine.ID && (len(m.Logs) != 1 || m.LastLog == nil || m.LastLog.Text != "导出到 ~/notes/") {
			t.Errorf("done item in the feed = %+v", m)
		}
	}

	id := "/api/memos/" + memoItoa(mine.ID)
	if w := n.do(t, http.MethodPost, "/api/memos/"+memoItoa(given.ID)+"/accept", "phone", nil); w.Code != http.StatusConflict {
		t.Errorf("accept an open item = %d", w.Code)
	}
	if w := n.do(t, http.MethodPost, id+"/reopen", "phone", jsonBody(map[string]any{"text": " "})); w.Code != http.StatusBadRequest {
		t.Errorf("reopen without saying why = %d", w.Code)
	}
	var got model.Memo
	w = n.do(t, http.MethodPost, id+"/reopen", "phone", jsonBody(map[string]any{"text": "少了 11 月 3 日那场"}))
	json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != http.StatusOK || got.Status != model.MemoDoing || got.ClaimedBy != mac || !got.Replied || got.DoneAt != nil {
		t.Fatalf("reopened = %d %+v", w.Code, got)
	}
	n.db.AddMemoLog(mine.ID, "owner-1", mac, "补上了")
	n.db.UpdateMemo(mine.ID, "owner-1", database.MemoChange{Status: memoStrPtr(model.MemoDone)})
	w = n.do(t, http.MethodPost, id+"/accept", "phone", nil)
	json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != http.StatusOK || got.AcceptedAt == nil {
		t.Fatalf("accepted = %d %+v", w.Code, got)
	}
}

func memoStrPtr(s string) *string { return &s }

func TestMemoAPIRoundTrip(t *testing.T) {
	n := newMemoNode(t, "owner-1")
	w := n.do(t, http.MethodPost, "/api/memos", "phone", jsonBody(map[string]any{
		"text": "  给九月报名科学比赛  ", "assignee": "Mac mini · Claude Code"}))
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body)
	}
	var m model.Memo
	json.Unmarshal(w.Body.Bytes(), &m)
	if m.ID == 0 || m.Text != "给九月报名科学比赛" || m.Status != model.MemoTodo ||
		m.CreatedBy != model.MemoOwnerAuthor || m.Assignee != "Mac mini · Claude Code" {
		t.Fatalf("created = %+v", m)
	}
	id := "/api/memos/" + memoItoa(m.ID)

	if w := n.do(t, http.MethodPost, id+"/logs", "phone", jsonBody(map[string]any{"text": "已问过老师"})); w.Code != http.StatusCreated {
		t.Fatalf("log = %d %s", w.Code, w.Body)
	}
	w = n.do(t, http.MethodPatch, id, "phone", jsonBody(map[string]any{"status": "done"}))
	if w.Code != http.StatusOK {
		t.Fatalf("done = %d %s", w.Code, w.Body)
	}
	w = n.do(t, http.MethodGet, id, "phone", nil)
	json.Unmarshal(w.Body.Bytes(), &m)
	if m.Status != model.MemoDone || m.DoneAt == nil || len(m.Logs) != 1 || m.Logs[0].Author != "我" {
		t.Errorf("after = %+v", m)
	}

	w = n.do(t, http.MethodGet, "/api/memos?status=open", "phone", nil)
	if !strings.Contains(w.Body.String(), `"memos":[]`) {
		t.Errorf("open list = %s", w.Body)
	}
	w = n.do(t, http.MethodGet, "/api/memos?status=done", "phone", nil)
	if !strings.Contains(w.Body.String(), "给九月报名科学比赛") {
		t.Errorf("done list = %s", w.Body)
	}

	if w := n.do(t, http.MethodDelete, id, "phone", nil); w.Code != http.StatusNoContent {
		t.Errorf("delete = %d", w.Code)
	}
	if w := n.do(t, http.MethodGet, id, "phone", nil); w.Code != http.StatusNotFound {
		t.Errorf("get after delete = %d", w.Code)
	}
}

// An AI tool asked; the phone sees it among the open items with its reply
// flag, and replying puts it back in progress.
func TestMemoAPIReplyAnswersAWaitingItem(t *testing.T) {
	n := newMemoNode(t, "owner-1")
	const mac = "Mac mini · Claude Code"
	m := &model.Memo{Text: "导出会议纪要", OwnerUserID: "owner-1", CreatedBy: "我"}
	n.db.CreateMemo(m)
	n.db.ClaimMemo(m.ID, "owner-1", mac)
	n.db.AskMemoOwner(m.ID, "owner-1", mac, "Markdown 还是 Word？")

	w := n.do(t, http.MethodGet, "/api/memos?status=open", "phone", nil)
	if !strings.Contains(w.Body.String(), `"status":"waiting"`) {
		t.Fatalf("open list = %s", w.Body)
	}
	id := "/api/memos/" + memoItoa(m.ID)
	if w := n.do(t, http.MethodPost, id+"/logs", "phone", jsonBody(map[string]any{"text": "Markdown"})); w.Code != http.StatusCreated {
		t.Fatalf("reply = %d %s", w.Code, w.Body)
	}
	var got model.Memo
	json.Unmarshal(n.do(t, http.MethodGet, id, "phone", nil).Body.Bytes(), &got)
	if got.Status != model.MemoDoing || !got.Replied || got.ClaimedBy != mac {
		t.Errorf("after the reply = %+v", got)
	}
}

func TestMemoAPIRejectsBadInput(t *testing.T) {
	n := newMemoNode(t, "owner-1")
	if w := n.do(t, http.MethodPost, "/api/memos", "phone", jsonBody(map[string]any{"text": "   "})); w.Code != http.StatusBadRequest {
		t.Errorf("empty text = %d", w.Code)
	}
	w := n.do(t, http.MethodPost, "/api/memos", "phone", jsonBody(map[string]any{"text": "x"}))
	var m model.Memo
	json.Unmarshal(w.Body.Bytes(), &m)
	if w := n.do(t, http.MethodPatch, "/api/memos/"+memoItoa(m.ID), "phone", jsonBody(map[string]any{"status": "maybe"})); w.Code != http.StatusBadRequest {
		t.Errorf("bad status = %d", w.Code)
	}
	if w := n.do(t, http.MethodGet, "/api/memos/abc", "phone", nil); w.Code != http.StatusBadRequest {
		t.Errorf("bad id = %d", w.Code)
	}
}

// A member of the node sees only their own items; the owner sees everyone's.
func TestMemoAPIKeepsAccountsApart(t *testing.T) {
	member := newMemoNode(t, "member-2")
	w := member.do(t, http.MethodPost, "/api/memos", "phone", jsonBody(map[string]any{"text": "mine"}))
	var m model.Memo
	json.Unmarshal(w.Body.Bytes(), &m)
	if m.OwnerUserID != "member-2" {
		t.Fatalf("owner = %q", m.OwnerUserID)
	}
	member.db.CreateMemo(&model.Memo{Text: "the owner's", OwnerUserID: "owner-1"})
	w = member.do(t, http.MethodGet, "/api/memos", "phone", nil)
	if strings.Contains(w.Body.String(), "the owner's") || !strings.Contains(w.Body.String(), "mine") {
		t.Errorf("member sees %s", w.Body)
	}
}

func memoItoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
