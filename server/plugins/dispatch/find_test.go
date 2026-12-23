package dispatch

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/model"
)

// What the fake hosts have on record; set by the tests below.
var (
	fakeThreads   atomic.Value // map[string][]model.AgentThread by node id
	fakeSessions  atomic.Value // map[string][]agents.DiskSession
	fakeContinued atomic.Value // string: the session last carried on
)

func (f *fakeAgents) Threads(_ context.Context, h Host) ([]model.AgentThread, error) {
	m, _ := fakeThreads.Load().(map[string][]model.AgentThread)
	return m[h.NodeID], nil
}

func (f *fakeAgents) Sessions(_ context.Context, h Host) ([]agents.DiskSession, error) {
	m, _ := fakeSessions.Load().(map[string][]agents.DiskSession)
	return m[h.NodeID], nil
}

func (f *fakeAgents) Continue(_ context.Context, h Host, sid string, force bool) (*model.AgentThread, error) {
	m, _ := fakeSessions.Load().(map[string][]agents.DiskSession)
	for _, s := range m[h.NodeID] {
		if s.ID == sid {
			if s.Active && !force {
				return nil, &HostError{Code: "active_elsewhere", Msg: "还开着"}
			}
			fakeContinued.Store(sid)
			f.mu.Lock()
			f.thread = model.AgentThread{ID: "imp-" + sid, ProviderSession: sid, Cwd: s.Cwd, Title: s.Title,
				Status: "idle", LastSeq: 40, Pending: []model.AgentPending{}}
			t := f.thread
			f.mu.Unlock()
			return &t, nil
		}
	}
	return nil, &HostError{Code: "not_found", Msg: "这台电脑上没有这个对话"}
}

func setupFound(t *testing.T) {
	t.Helper()
	now := time.Now()
	fakeThreads.Store(map[string][]model.AgentThread{
		"n1": {
			{ID: "t-old", Title: "整理相册", Cwd: "/Users/alice/albums", Status: "idle", UpdatedAt: now.Add(-48 * time.Hour)},
			// Already carried on in rwc: its session is not listed twice.
			{ID: "t-imp", ProviderSession: "s-dup", Title: "备份脚本", Cwd: "/Users/alice/backup", Status: "idle", UpdatedAt: now.Add(-time.Hour)},
		},
	})
	fakeSessions.Store(map[string][]agents.DiskSession{
		"n1": {{ID: "s-dup", Title: "备份脚本", Cwd: "/Users/alice/backup", Source: agents.SourceTerminal, UpdatedAt: now.Add(-time.Hour)}},
		"n2": {
			{ID: "s-plug", Title: "rwc 插件第 5 步", Cwd: `C:\project\rwc`, Source: agents.SourceDesktop, LastText: "第 5 步做完了", UpdatedAt: now.Add(-10 * time.Minute)},
			{ID: "s-open", Title: "rwc 对话页", Cwd: `C:\project\ui`, Source: agents.SourceDesktop, Active: true, UpdatedAt: now},
		},
	})
	fakeContinued.Store("")
	t.Cleanup(func() {
		fakeThreads.Store(map[string][]model.AgentThread{})
		fakeSessions.Store(map[string][]agents.DiskSession{})
	})
}

func TestFindsConversationsOnEveryHost(t *testing.T) {
	setupFound(t)
	d := newTestDispatcher(t, &fakeLLM{reply: func(int, []Message) Message { return Message{Role: "assistant", Content: "嗯"} }}, newFakeAgents())

	out, err := d.toolFind(context.Background(), toolArgs{Query: "插件"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "host=win.pb session_id=s-plug") || !strings.Contains(out, "Claude 桌面端") || strings.Contains(out, "整理相册") {
		t.Fatalf("by keyword:\n%s", out)
	}

	out, _ = d.toolFind(context.Background(), toolArgs{})
	if strings.Count(out, "s-dup") != 0 || !strings.Contains(out, "thread_id=t-imp") || !strings.Contains(out, "可能还开着") {
		t.Fatalf("all:\n%s", out)
	}
	// Newest first.
	if strings.Index(out, "s-open") > strings.Index(out, "t-old") {
		t.Fatalf("order:\n%s", out)
	}

	out, _ = d.toolFind(context.Background(), toolArgs{Query: "没有这种词"})
	if !strings.Contains(out, "没有找到") || !strings.Contains(out, "s-plug") {
		t.Fatalf("no hit:\n%s", out)
	}
}

// Carrying on a desktop conversation: it becomes a task, the message goes
// to it, and only what happens after is reported.
func TestContinuesAConversationFromTheDesktop(t *testing.T) {
	setupFound(t)
	llm := &fakeLLM{}
	llm.reply = func(n int, msgs []Message) Message {
		l := last(msgs)
		switch {
		case n == 1:
			return Message{Role: "assistant", ToolCalls: []ToolCall{call("c1", "find_conversations", map[string]any{"query": "rwc 插件"})}}
		case n == 2:
			return Message{Role: "assistant", ToolCalls: []ToolCall{call("c2", "continue_conversation", map[string]any{
				"host": "win.pb", "session_id": "s-plug", "text": "接着做第 6 步"})}}
		case l.Role == "tool" && l.ToolCallID == "c2":
			return Message{Role: "assistant", Content: "已经让 Windows 上那个对话接着做了。"}
		case l.Role == "user" && strings.Contains(l.Content, "系统通知"):
			return Message{Role: "assistant", Content: "第 6 步做好了。"}
		}
		return Message{Role: "assistant", Content: "嗯"}
	}
	ag := newFakeAgents()
	d := newTestDispatcher(t, llm, ag)
	if _, err := d.Post("", "接着做 rwc 插件那个对话，做第 6 步"); err != nil {
		t.Fatal(err)
	}
	waitSays(t, d, "接着做了")

	if fakeContinued.Load() != "s-plug" {
		t.Fatalf("continued %v", fakeContinued.Load())
	}
	ag.mu.Lock()
	sent := append([]string(nil), ag.sent...)
	ag.mu.Unlock()
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "接着做第 6 步") {
		t.Fatalf("sent %q", sent)
	}
	task, err := d.Task(1)
	if err != nil || task.ThreadID != "imp-s-plug" || task.NodeID != "n2" || task.SeenSeq != 40 || task.Title != "rwc 插件第 5 步" {
		t.Fatalf("task %+v %v", task, err)
	}

	ag.views <- &agents.View{
		Thread: &model.AgentThread{ID: "imp-s-plug", Status: "idle", Pending: []model.AgentPending{}},
		Events: []model.AgentEvent{ev(41, model.AgentEvTurnDone, map[string]any{"result": "第 6 步做好了，改了 3 个文件。"})},
	}
	waitSays(t, d, "第 6 步做好了")
}

func TestAskBeforeCarryingOnAnOpenConversation(t *testing.T) {
	setupFound(t)
	d := newTestDispatcher(t, &fakeLLM{reply: func(int, []Message) Message { return Message{Role: "assistant", Content: "嗯"} }}, newFakeAgents())
	out, err := d.toolContinue(context.Background(), toolArgs{Host: "win", SessionID: "s-open", Text: "继续"})
	if err != nil || !strings.Contains(out, "force=true") {
		t.Fatalf("%q %v", out, err)
	}
	if fakeContinued.Load() != "" {
		t.Fatal("carried on without asking")
	}
	if _, err := d.toolContinue(context.Background(), toolArgs{Host: "win", SessionID: "s-open", Text: "继续", Force: true}); err != nil {
		t.Fatal(err)
	}
	if fakeContinued.Load() != "s-open" {
		t.Fatal("force did not carry on")
	}
}
