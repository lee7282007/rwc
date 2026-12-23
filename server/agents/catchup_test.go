package agents

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// interruptedThread is a conversation the node was running when it
// stopped: the timeline has the prompt, a remark, one command and its
// result. Claude Code went on into its transcript, written just now: a
// thought, another command, and the answer. It returns the thread and the
// transcript's path.
func interruptedThread(t *testing.T, db *database.DB, projects, cwd string) (string, string) {
	t.Helper()
	now := time.Now().UTC()
	th := &model.AgentThread{
		ID: newID(), Provider: ProviderClaude, ProviderSession: deskSession, Cwd: cwd,
		Title: "改对话页", Status: StatusRunning, Mode: ModeDefault, Origin: "desktop",
		Pending: []model.AgentPending{}, CreatedAt: now, UpdatedAt: now,
	}
	if _, _, err := db.CreateAgentThread(th, "c1"); err != nil {
		t.Fatal(err)
	}
	stamp := func(e model.AgentEvent) model.AgentEvent {
		e.At = now.Add(-time.Minute)
		return e
	}
	if _, err := db.AppendAgentEvents(th, []model.AgentEvent{
		stamp(ev(model.AgentEvUser, "", map[string]any{"text": "改一下对话页"})),
		stamp(ev(model.AgentEvAssistant, "msg_1:0:4", map[string]any{"text": "我先看看"})),
		stamp(ev(model.AgentEvToolCall, "toolu_1", map[string]any{"tool": "Bash", "summary": "ls"})),
		stamp(ev(model.AgentEvToolResult, "toolu_1", map[string]any{"is_error": false, "output": "a.dart"})),
	}); err != nil {
		t.Fatal(err)
	}
	path := writeTranscript(t, projects, cwd, deskSession, now,
		userRec("u1", "", cwd, "sdk-cli", "改一下对话页", nil),
		asstRec("a1", "u1", text("我先看看"),
			map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"command": "ls"}}),
		userRec("u2", "a1", cwd, "sdk-cli", []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "a.dart"}}, nil),
		asstRec("a2", "u2", map[string]any{"type": "thinking", "thinking": "装上它"},
			map[string]any{"type": "tool_use", "id": "toolu_2", "name": "Bash", "input": map[string]any{"command": "install"}}),
		userRec("u3", "a2", cwd, "sdk-cli", []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_2", "content": "started"}}, nil),
		asstRec("a3", "u3", text("改好了，正在安装。")),
	)
	return th.ID, path
}

func openDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestARestartAddsWhatClaudeSaidAfterTheNodeStopped(t *testing.T) {
	db := openDB(t)
	projects := t.TempDir()
	id, _ := interruptedThread(t, db, projects, t.TempDir())

	// The node starts again; marking the thread stopped dates it after the
	// transcript.
	m := New(db, Options{Launcher: newFakeLauncher(t), ClaudeProjects: projects})
	t.Cleanup(m.Close)
	v := until(t, m, id, func(v *View) bool { return v.Thread.LastText == "改好了，正在安装。" })
	if got := kinds(v.Events); got != "user,assistant,tool_call,tool_result,notice,thinking,tool_call,tool_result,assistant" {
		t.Fatalf("timeline = %s", got)
	}
	if v.Thread.Status != StatusStopped {
		t.Errorf("status = %s", v.Thread.Status)
	}

	// Looking again adds nothing twice.
	if _, ok := m.catchUp(id, v.Thread.LastSeq); !ok {
		t.Fatal("left alone")
	}
	again, _ := m.Wait(context.Background(), id, 0, -1, 0)
	if len(again.Events) != len(v.Events) {
		t.Errorf("caught up twice: %s", kinds(again.Events))
	}
	// Once the thread moved on, it is not touched.
	if _, ok := m.catchUp(id, v.Thread.LastSeq-1); ok {
		t.Error("a thread that moved on was caught up")
	}
}

func TestCatchUpSkipsATranscriptNoNewerThanTheTimeline(t *testing.T) {
	db := openDB(t)
	projects := t.TempDir()
	id, path := interruptedThread(t, db, projects, t.TempDir())
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	m := New(db, Options{Launcher: newFakeLauncher(t), ClaudeProjects: projects})
	t.Cleanup(m.Close)
	th, err := m.Thread(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.catchUp(id, th.LastSeq); !ok {
		t.Fatal("left alone")
	}
	v, _ := m.Wait(context.Background(), id, 0, -1, 0)
	if strings.Contains(kinds(v.Events), "notice") {
		t.Errorf("read an old transcript: %s", kinds(v.Events))
	}
}

func TestCatchUpNeedsSomethingShared(t *testing.T) {
	tr := []model.AgentEvent{
		ev(model.AgentEvAssistant, "a:0", map[string]any{"text": "别的对话"}),
	}
	if got := missingEvents(tr, map[string]bool{}); got != nil {
		t.Errorf("added %v with nothing shared", got)
	}
	// A withheld thinking anchors nothing and is not added.
	stored := map[string]bool{eventKey(ev(model.AgentEvToolCall, "toolu_1", nil)): true}
	tr = []model.AgentEvent{
		ev(model.AgentEvToolCall, "toolu_1", nil),
		ev(model.AgentEvThinking, "a:0", map[string]any{"hidden": true}),
		ev(model.AgentEvAssistant, "a:1", map[string]any{"text": "好了"}),
	}
	if got := missingEvents(tr, stored); kinds(got) != "assistant" {
		t.Errorf("added %s", kinds(got))
	}
}
