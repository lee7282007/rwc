package mcp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

func newMemoHandler(t *testing.T) (http.Handler, *database.DB) {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, _ := storage.New(t.TempDir())
	return NewHandler(Deps{Media: Media{DB: db, Store: store}, Secret: testSecret}), db
}

const (
	mac   = "Mac mini · Claude Code"
	codex = "Windows · Codex"
)

func TestMemoToolsAreListedByPermission(t *testing.T) {
	h, _ := newMemoHandler(t)
	list := func(perms ...string) string {
		return do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, perms...))).Body.String()
	}
	if body := list(mediaPermission); strings.Contains(body, "list_memos") {
		t.Error("memo tools listed without memo.read")
	}
	if body := list(memoReadPermission); !strings.Contains(body, "list_memos") || strings.Contains(body, "complete_memo") {
		t.Errorf("memo.read lists %s", body)
	}
	if body := list(memoReadPermission); !strings.Contains(body, "list_workers") || strings.Contains(body, "ask_owner") {
		t.Errorf("memo.read lists %s", body)
	}
	if body := list(memoReadPermission, memoWritePermission); !strings.Contains(body, "claim_memo") ||
		!strings.Contains(body, "ask_owner") || !strings.Contains(body, "assign_memo") {
		t.Error("memo.write does not list the write tools")
	}
	// The write tools refuse a read-only token even when called by name.
	text, isErr := callText(t, h, "add_memo", map[string]any{"text": "x", "agent": mac}, memoReadPermission)
	if !isErr || !strings.Contains(text, "memo.write") {
		t.Errorf("read-only add = %q %v", text, isErr)
	}
}

// What an AI tool on one of the owner's computers does: find an item meant
// for it, take it, note progress, finish it; the phone sees all of it.
func TestAnAgentTakesAMemoAndReportsBack(t *testing.T) {
	h, db := newMemoHandler(t)
	rw := []string{memoReadPermission, memoWritePermission}
	mine := &model.Memo{Text: "把录音转写导出成 Markdown", Assignee: mac, CreatedBy: "我", OwnerUserID: "u1"}
	db.CreateMemo(mine)
	db.CreateMemo(&model.Memo{Text: "给 Codex 的活", Assignee: codex, CreatedBy: "我", OwnerUserID: "u1"})
	db.CreateMemo(&model.Memo{Text: "谁都可以做", CreatedBy: "我", OwnerUserID: "u1"})

	text, _ := callText(t, h, "list_memos", map[string]any{"assignee": "Mac mini"}, rw...)
	if !strings.Contains(text, "把录音转写导出成 Markdown") || !strings.Contains(text, "谁都可以做") ||
		strings.Contains(text, "给 Codex 的活") || !strings.Contains(text, "[待办]") {
		t.Errorf("list for Mac mini = %q", text)
	}

	id := map[string]any{"id": mine.ID, "agent": mac}
	if text, isErr := callText(t, h, "claim_memo", id, rw...); isErr || !strings.Contains(text, "进行中") {
		t.Fatalf("claim = %q", text)
	}
	// Someone else cannot take it while it is being done.
	if text, isErr := callText(t, h, "claim_memo", map[string]any{"id": mine.ID, "agent": codex}, rw...); !isErr || !strings.Contains(text, mac) {
		t.Errorf("second claim = %q %v", text, isErr)
	}
	callText(t, h, "add_memo_log", map[string]any{"id": mine.ID, "agent": mac, "text": "已导出 3 段"}, rw...)
	if text, isErr := callText(t, h, "complete_memo", map[string]any{"id": mine.ID, "agent": mac,
		"summary": "导出到 ~/notes/meetings/，共 5 个文件"}, rw...); isErr {
		t.Fatalf("complete = %q", text)
	}

	m, err := db.GetMemo(mine.ID, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != model.MemoDone || m.ClaimedBy != mac || len(m.Logs) != 2 || m.Logs[1].Author != mac {
		t.Errorf("after = %+v", m)
	}
	detail, _ := callText(t, h, "get_memo", map[string]any{"id": mine.ID}, rw...)
	if !strings.Contains(detail, "[已完成]") || !strings.Contains(detail, "导出到 ~/notes/meetings/") {
		t.Errorf("detail = %q", detail)
	}
	if text, isErr := callText(t, h, "claim_memo", id, rw...); !isErr || !strings.Contains(text, "已经完成") {
		t.Errorf("claim done = %q %v", text, isErr)
	}
}

// Work done on a computer that was never in the memo is still recorded.
func TestAnAgentRecordsWorkThatWasNotInTheMemo(t *testing.T) {
	h, db := newMemoHandler(t)
	rw := []string{memoReadPermission, memoWritePermission}
	text, isErr := callText(t, h, "add_memo", map[string]any{"text": "修好 5 分钟就停的录音", "agent": codex}, rw...)
	if isErr || !strings.Contains(text, "#1") {
		t.Fatalf("add = %q", text)
	}
	callText(t, h, "complete_memo", map[string]any{"id": 1, "agent": codex, "summary": "分段时保持音频会话"}, rw...)
	m, _ := db.GetMemo(1, "u1")
	if m == nil || m.CreatedBy != codex || m.ClaimedBy != codex || m.Status != model.MemoDone || m.OwnerUserID != "u1" {
		t.Errorf("memo = %+v", m)
	}
}

// Halfway through, the agent needs the owner to choose: it asks, the item
// waits on the owner, the owner answers on the phone, the agent picks it up.
func TestAnAgentAsksTheOwnerAndPicksUpTheReply(t *testing.T) {
	h, db := newMemoHandler(t)
	rw := []string{memoReadPermission, memoWritePermission}
	m := &model.Memo{Text: "导出会议纪要", Assignee: mac, CreatedBy: "我", OwnerUserID: "u1"}
	db.CreateMemo(m)
	ask := map[string]any{"id": m.ID, "agent": mac, "question": "导出成什么格式？", "options": []any{"Markdown", "Word"}}

	if text, isErr := callText(t, h, "ask_owner", ask, rw...); !isErr || !strings.Contains(text, "claim_memo") {
		t.Errorf("ask before claiming = %q %v", text, isErr)
	}
	callText(t, h, "claim_memo", map[string]any{"id": m.ID, "agent": mac}, rw...)
	if text, isErr := callText(t, h, "ask_owner", map[string]any{"id": m.ID, "agent": codex, "question": "?"}, rw...); !isErr || !strings.Contains(text, mac) {
		t.Errorf("ask by someone else = %q %v", text, isErr)
	}
	if text, isErr := callText(t, h, "ask_owner", ask, rw...); isErr || !strings.Contains(text, "等用户决定") {
		t.Fatalf("ask = %q %v", text, isErr)
	}
	got, _ := db.GetMemo(m.ID, "u1")
	if got.Status != model.MemoWaiting || got.Logs[0].Text != "导出成什么格式？\n可选：Markdown / Word" {
		t.Fatalf("asked = %+v", got)
	}
	if text, _ := callText(t, h, "list_memos", map[string]any{"assignee": "Mac mini"}, rw...); !strings.Contains(text, "[等用户决定]") {
		t.Errorf("list while waiting = %q", text)
	}

	db.AddMemoLog(m.ID, "u1", model.MemoOwnerAuthor, "Markdown") // the phone's reply
	text, _ := callText(t, h, "list_memos", map[string]any{"assignee": "Mac mini"}, rw...)
	if !strings.Contains(text, "[进行中]") || !strings.Contains(text, "用户有新回复") {
		t.Errorf("list after the reply = %q", text)
	}
	if detail, _ := callText(t, h, "get_memo", map[string]any{"id": m.ID}, rw...); !strings.Contains(detail, "我：Markdown") {
		t.Errorf("detail = %q", detail)
	}
	callText(t, h, "add_memo_log", map[string]any{"id": m.ID, "agent": mac, "text": "按 Markdown 导出"}, rw...)
	if text, _ := callText(t, h, "list_memos", map[string]any{}, rw...); strings.Contains(text, "用户有新回复") {
		t.Errorf("still marked after the agent wrote: %q", text)
	}
}

func TestAssignMemoOnlyBeforeAnyoneTakesIt(t *testing.T) {
	h, db := newMemoHandler(t)
	rw := []string{memoReadPermission, memoWritePermission}
	m := &model.Memo{Text: "整理照片", CreatedBy: "我", OwnerUserID: "u1"}
	db.CreateMemo(m)
	args := map[string]any{"id": m.ID, "agent": "节点助手", "assignee": codex}
	if text, isErr := callText(t, h, "assign_memo", args, rw...); isErr || !strings.Contains(text, codex) {
		t.Fatalf("assign = %q %v", text, isErr)
	}
	got, _ := db.GetMemo(m.ID, "u1")
	if got.Assignee != codex || len(got.Logs) != 1 || got.Logs[0].Author != "节点助手" {
		t.Errorf("assigned = %+v", got)
	}
	callText(t, h, "claim_memo", map[string]any{"id": m.ID, "agent": codex}, rw...)
	args["assignee"] = mac
	if text, isErr := callText(t, h, "assign_memo", args, rw...); !isErr || !strings.Contains(text, codex) {
		t.Errorf("reassign while taken = %q %v", text, isErr)
	}
}

func TestListWorkersShowsWhoUsedTheMemo(t *testing.T) {
	h, _ := newMemoHandler(t)
	rw := []string{memoReadPermission, memoWritePermission}
	if text, _ := callText(t, h, "list_workers", map[string]any{}, rw...); !strings.Contains(text, "还没有") {
		t.Errorf("empty = %q", text)
	}
	callText(t, h, "list_memos", map[string]any{"agent": codex}, rw...) // a /loop looking in
	callText(t, h, "add_memo", map[string]any{"text": "x", "agent": mac}, rw...)
	text, _ := callText(t, h, "list_workers", map[string]any{}, memoReadPermission)
	if !strings.Contains(text, codex) || !strings.Contains(text, mac) || !strings.Contains(text, "刚刚") {
		t.Errorf("workers = %q", text)
	}
}

func TestMemoToolsNeedAnAgentAndAnID(t *testing.T) {
	h, _ := newMemoHandler(t)
	rw := []string{memoReadPermission, memoWritePermission}
	if text, isErr := callText(t, h, "add_memo", map[string]any{"text": "x"}, rw...); !isErr || !strings.Contains(text, "agent") {
		t.Errorf("no agent = %q", text)
	}
	if text, isErr := callText(t, h, "claim_memo", map[string]any{"agent": mac}, rw...); !isErr || !strings.Contains(text, "id") {
		t.Errorf("no id = %q", text)
	}
	if text, isErr := callText(t, h, "get_memo", map[string]any{"id": 99}, rw...); !isErr || !strings.Contains(text, "#99") {
		t.Errorf("unknown id = %q", text)
	}
}
