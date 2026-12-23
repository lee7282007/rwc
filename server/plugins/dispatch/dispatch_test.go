package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/model"
)

// ── fakes ──────────────────────────────────────────────────────────────

type fakeLLM struct {
	mu    sync.Mutex
	calls [][]Message
	reply func(n int, msgs []Message) Message
}

func (f *fakeLLM) Chat(_ context.Context, msgs []Message, _ []Tool) (Message, error) {
	f.mu.Lock()
	f.calls = append(f.calls, msgs)
	n := len(f.calls)
	f.mu.Unlock()
	return f.reply(n, msgs), nil
}

func (f *fakeLLM) call(i int) []Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[i]
}

func (f *fakeLLM) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type fakeHosts []Host

func (h fakeHosts) List() []Host { return h }

type fakeAgents struct {
	mu       sync.Mutex
	created  []agents.CreateRequest
	createOn []string
	sent     []string
	answers  []agents.Decision
	views    chan *agents.View
	thread   model.AgentThread
}

func newFakeAgents() *fakeAgents {
	return &fakeAgents{views: make(chan *agents.View, 10), thread: model.AgentThread{ID: "th1", Status: "running", Pending: []model.AgentPending{}}}
}

func (f *fakeAgents) Info(context.Context, Host) (*agents.HostInfo, error) {
	return &agents.HostInfo{OperateEnabled: true, Providers: []agents.ProviderInfo{{ID: "claude", Name: "Claude Code", Available: true}}}, nil
}

func (f *fakeAgents) Projects(context.Context, Host) ([]agents.Project, error) {
	return []agents.Project{{Path: "C:/src/app"}}, nil
}

func (f *fakeAgents) Create(_ context.Context, h Host, req agents.CreateRequest) (*model.AgentThread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, req)
	f.createOn = append(f.createOn, h.NodeID)
	t := f.thread
	return &t, nil
}

func (f *fakeAgents) Send(_ context.Context, _ Host, _, _, text string) (*model.AgentThread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, text)
	t := f.thread
	return &t, nil
}

// View hands out the views a test pushes; with none, the long poll ends
// with nothing new.
func (f *fakeAgents) View(ctx context.Context, _ Host, _ string, _, _ int64, wait time.Duration) (*agents.View, error) {
	select {
	case v := <-f.views:
		f.mu.Lock()
		f.thread = *v.Thread
		f.mu.Unlock()
		return v, nil
	case <-time.After(wait):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	f.mu.Lock()
	t := f.thread
	f.mu.Unlock()
	return &agents.View{Thread: &t}, nil
}

func (f *fakeAgents) Respond(_ context.Context, _ Host, _, _ string, d agents.Decision) (*model.AgentThread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, d)
	t := f.thread
	t.Pending = []model.AgentPending{}
	t.Status = "running"
	return &t, nil
}

func (f *fakeAgents) Interrupt(context.Context, Host, string) (*model.AgentThread, error) {
	t := f.thread
	return &t, nil
}

var testHosts = fakeHosts{
	{NodeID: "n1", Name: "mac.pb", OS: "darwin", Role: "primary", Online: true, Self: true, Port: 18081},
	{NodeID: "n2", Name: "win.pb", OS: "windows", Role: "secondary", Online: true, Port: 18081},
}

func newTestDispatcher(t *testing.T, llm LLM, ag Agents) *Dispatcher {
	t.Helper()
	d, err := New(Options{
		Dir: t.TempDir(), LLM: llm, Hosts: testHosts, Agents: ag,
		Settings:   func() Settings { return Settings{APIKey: "k"} },
		PollWait:   50 * time.Millisecond,
		RetryAfter: 10 * time.Millisecond,
		Logf:       t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func call(id, name string, args any) ToolCall {
	b, _ := json.Marshal(args)
	return ToolCall{ID: id, Type: "function", Function: FunctionCall{Name: name, Arguments: string(b)}}
}

func last(msgs []Message) Message { return msgs[len(msgs)-1] }

// waitSays waits for the assistant to say something containing want.
func waitSays(t *testing.T, d *Dispatcher, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := d.Wait(context.Background(), 0, -1, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range snap.Messages {
			if m.Role == RoleAssistant && strings.Contains(m.Text, want) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	snap, _ := d.Wait(context.Background(), 0, -1, 0)
	t.Fatalf("never said %q; conversation: %+v", want, snap.Messages)
}

func ev(seq int64, kind string, data any) model.AgentEvent {
	b, _ := json.Marshal(data)
	return model.AgentEvent{Seq: seq, Kind: kind, Data: b}
}

// ── tests ──────────────────────────────────────────────────────────────

func TestDispatchesToTheRightHostAndReportsTheResult(t *testing.T) {
	llm := &fakeLLM{reply: func(n int, msgs []Message) Message {
		switch n {
		case 1:
			return Message{Role: "assistant", ToolCalls: []ToolCall{call("c1", "start_task", map[string]any{
				"host": "win", "cwd": `C:\src\app`, "prompt": "跑一遍单元测试，失败的修好", "title": "跑测试"})}}
		case 2:
			if last(msgs).Role != "tool" || !strings.Contains(last(msgs).Content, "任务 #1") {
				t.Errorf("tool answer: %+v", last(msgs))
			}
			return Message{Role: "assistant", Content: "好，交给 Windows 上的 Claude 了。"}
		default:
			return Message{Role: "assistant", Content: "Windows 上测试都过了。"}
		}
	}}
	ag := newFakeAgents()
	d := newTestDispatcher(t, llm, ag)

	if _, err := d.Post("cmd-1", "让 Windows 上的 Claude 跑一下测试"); err != nil {
		t.Fatal(err)
	}
	waitSays(t, d, "交给 Windows")

	ag.mu.Lock()
	if len(ag.created) != 1 || ag.createOn[0] != "n2" {
		t.Fatalf("created %+v on %v", ag.created, ag.createOn)
	}
	req := ag.created[0]
	ag.mu.Unlock()
	if req.Cwd != `C:\src\app` || req.Mode != "default" || !strings.HasPrefix(req.Text, "跑一遍单元测试") || !strings.Contains(req.Text, "不要提交或推送") {
		t.Fatalf("create request: %+v", req)
	}
	snap, _ := d.Wait(context.Background(), 0, -1, 0)
	var card *Msg
	for i := range snap.Messages {
		if snap.Messages[i].Role == RoleCard {
			card = &snap.Messages[i]
		}
	}
	if card == nil || card.TaskID != 1 || card.Text != "跑测试" || len(snap.Tasks) != 1 || snap.Tasks[0].Host != "win.pb" {
		t.Fatalf("card %+v, tasks %+v", card, snap.Tasks)
	}

	// The conversation on Windows finishes its turn.
	ag.views <- &agents.View{
		Thread: &model.AgentThread{ID: "th1", Status: "idle", LastText: "312 个测试都通过", Pending: []model.AgentPending{}},
		Events: []model.AgentEvent{
			ev(1, model.AgentEvUser, map[string]string{"text": "跑一遍单元测试"}),
			ev(2, model.AgentEvAssistant, map[string]string{"text": "312 个测试都通过"}),
			ev(3, model.AgentEvTurnDone, map[string]any{"is_error": false, "result": "312 个测试都通过，没有改文件。"}),
		},
	}
	waitSays(t, d, "测试都过了")
	told := last(llm.call(2))
	if told.Role != "user" || !strings.Contains(told.Content, "系统通知") || !strings.Contains(told.Content, "312 个测试都通过，没有改文件。") {
		t.Fatalf("the model was told: %+v", told)
	}
	task, _ := d.Task(1)
	if task.Status != "idle" || task.SeenSeq != 3 {
		t.Fatalf("task: %+v", task)
	}
}

func TestTheModelCannotApproveOnItsOwn(t *testing.T) {
	var refused, passed string
	llm := &fakeLLM{}
	llm.reply = func(n int, msgs []Message) Message {
		l := last(msgs)
		switch {
		case n == 1:
			return Message{Role: "assistant", ToolCalls: []ToolCall{call("c1", "start_task", map[string]any{
				"host": "win.pb", "cwd": "C:/src/app", "prompt": "装依赖"})}}
		case l.Role == "user" && strings.Contains(l.Content, "等用户批准"):
			// Told of the request: tries to approve without asking.
			return Message{Role: "assistant", ToolCalls: []ToolCall{call("c2", "answer_request", map[string]any{
				"task_id": 1, "request_id": "r1", "allow": true})}}
		case l.Role == "tool" && l.ToolCallID == "c2":
			refused = l.Content
			return Message{Role: "assistant", Content: "Windows 上的 Claude 想运行 npm install，允许吗？"}
		case l.Role == "user" && l.Content == "可以":
			return Message{Role: "assistant", ToolCalls: []ToolCall{call("c3", "answer_request", map[string]any{
				"task_id": 1, "request_id": "r1", "allow": true})}}
		case l.Role == "tool" && l.ToolCallID == "c3":
			passed = l.Content
			return Message{Role: "assistant", Content: "好的，让它装了。"}
		}
		return Message{Role: "assistant", Content: "好。"}
	}
	ag := newFakeAgents()
	d := newTestDispatcher(t, llm, ag)
	if _, err := d.Post("", "在 Windows 上装一下依赖，直接做"); err != nil {
		t.Fatal(err)
	}
	waitSays(t, d, "好。")

	ag.views <- &agents.View{Thread: &model.AgentThread{ID: "th1", Status: "waiting",
		Pending: []model.AgentPending{{RequestID: "r1", Kind: "tool", Tool: "Bash", Summary: "npm install"}}}}
	waitSays(t, d, "允许吗")
	if !strings.Contains(refused, "不能替用户决定") {
		t.Fatalf("approving unasked was not refused: %q", refused)
	}
	ag.mu.Lock()
	n := len(ag.answers)
	ag.mu.Unlock()
	if n != 0 {
		t.Fatal("an approval reached the host before the owner said yes")
	}

	if _, err := d.Post("", "可以"); err != nil {
		t.Fatal(err)
	}
	waitSays(t, d, "让它装了")
	ag.mu.Lock()
	defer ag.mu.Unlock()
	if len(ag.answers) != 1 || !ag.answers[0].Allow || !strings.Contains(passed, "允许") {
		t.Fatalf("answers %+v, tool said %q", ag.answers, passed)
	}
}

func TestSameCommandTwiceIsOneMessage(t *testing.T) {
	llm := &fakeLLM{reply: func(int, []Message) Message { return Message{Role: "assistant", Content: "嗯。"} }}
	d := newTestDispatcher(t, llm, newFakeAgents())
	a, err := d.Post("same", "你好")
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.Post("same", "你好")
	if err != nil || a.Seq != b.Seq {
		t.Fatalf("second post: %+v %v", b, err)
	}
	waitSays(t, d, "嗯")
	time.Sleep(50 * time.Millisecond)
	if llm.count() != 1 {
		t.Fatalf("model asked %d times", llm.count())
	}
}

func TestPromptDropsToolCallsLeftUnanswered(t *testing.T) {
	llm := &fakeLLM{reply: func(int, []Message) Message { return Message{Role: "assistant", Content: "嗯。"} }}
	d := newTestDispatcher(t, llm, newFakeAgents())
	// A turn cut short by a restart: a call with no answer.
	d.store.Add(Msg{Role: RoleUser, Text: "查一下主机"})
	d.store.Add(Msg{Role: RoleAssistant, Text: "我查一下", ToolCalls: []ToolCall{call("x", "list_hosts", nil)}})
	d.store.Add(Msg{Role: RoleUser, Text: "怎么样了"})
	msgs := d.prompt(context.Background())
	for _, m := range msgs {
		if len(m.ToolCalls) > 0 || m.Role == "tool" {
			t.Fatalf("unanswered call kept: %+v", msgs)
		}
	}
	if msgs[0].Role != "system" || !strings.Contains(msgs[0].Content, "win.pb") || last(msgs).Content != "怎么样了" {
		t.Fatalf("prompt: %+v", msgs)
	}
}

func TestOneTaskPerProjectAtATime(t *testing.T) {
	llm := &fakeLLM{}
	var second atomic.Value
	second.Store("")
	llm.reply = func(n int, msgs []Message) Message {
		l := last(msgs)
		if l.Role == "user" {
			return Message{Role: "assistant", ToolCalls: []ToolCall{call("c"+string(rune('0'+n)), "start_task", map[string]any{
				"host": "win", "cwd": "C:/src/app", "prompt": "做点事"})}}
		}
		if n > 2 {
			second.Store(l.Content)
		}
		return Message{Role: "assistant", Content: "好。"}
	}
	ag := newFakeAgents()
	d := newTestDispatcher(t, llm, ag)
	d.Post("", "做一件事")
	waitSays(t, d, "好。")
	d.Post("", "再做一件")
	deadline := time.Now().Add(3 * time.Second)
	for second.Load().(string) == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(second.Load().(string), "任务 #1 还在") {
		t.Fatalf("second start: %q", second.Load())
	}
}

func TestHTTPAgentsAndProxyUseTheAccountLogin(t *testing.T) {
	var gotPath, gotQuery, gotAuth, gotDevice string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotAuth, gotDevice = r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("X-Device-Token")
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/nope/") {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"没允许","code":"operate_disabled"}`)
			return
		}
		io.WriteString(w, `{"thread":{"id":"th9","status":"idle"},"events":[],"partial":{"text":"","v":4}}`)
	}))
	defer srv.Close()
	var dialed string
	a := NewHTTPAgents(func(ctx context.Context, host string, port int) (net.Conn, error) {
		dialed = host
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}, func() string { return "acct" })
	h := Host{NodeID: "n2", Name: "win.pb", Port: 18081}

	v, err := a.View(context.Background(), h, "th9", 7, 4, 3*time.Second)
	if err != nil || v.Thread.ID != "th9" || v.Partial.V != 4 {
		t.Fatalf("view %+v %v", v, err)
	}
	if dialed != "win.pb" || gotPath != "/api/agents/threads/th9" || gotQuery != "after=7&pv=4&wait=3" || gotAuth != "Bearer acct" {
		t.Fatalf("dialed %s path %s query %s auth %s", dialed, gotPath, gotQuery, gotAuth)
	}
	_, err = a.Interrupt(context.Background(), h, "nope")
	var he *HostError
	if !errors.As(err, &he) || he.Code != "operate_disabled" {
		t.Fatalf("refusal: %v", err)
	}

	// The phone's request through this node: its own credentials stay here.
	req := httptest.NewRequest(http.MethodGet, "/api/dispatch/hosts/n2/api/agents/threads/th9?after=3", nil)
	req.Header.Set("Authorization", "Bearer phone")
	req.Header.Set("X-Device-Token", "dev")
	rec := httptest.NewRecorder()
	a.Proxy(h, "/api/agents/threads/th9").ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotPath != "/api/agents/threads/th9" || gotQuery != "after=3" || gotAuth != "Bearer acct" || gotDevice != "" {
		t.Fatalf("proxy: %d path %s query %s auth %s device %q", rec.Code, gotPath, gotQuery, gotAuth, gotDevice)
	}
}

func TestSettingsKeepTheKeyHere(t *testing.T) {
	dir := t.TempDir()
	s := NewSettingsStore(dir)
	if s.Get().Ready() {
		t.Fatal("ready with no key")
	}
	key := "sk-abcdefghijklmnop1234"
	if _, err := s.Update(SettingsChange{APIKey: &key}); err != nil {
		t.Fatal(err)
	}
	v := s.Get().View()
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "abcdefgh") || v.KeyHint != "…1234" || !v.HasKey || v.Provider != "deepseek" || v.Model != "deepseek-chat" {
		t.Fatalf("view: %s", b)
	}
	qwen := "qwen"
	if _, err := s.Update(SettingsChange{Provider: &qwen}); err != nil {
		t.Fatal(err)
	}
	if base, model := LoadSettings(dir).Endpoint(); !strings.Contains(base, "dashscope") || model != "qwen-plus" || LoadSettings(dir).APIKey != key {
		t.Fatalf("after switching: %s %s", base, model)
	}
	bad := "bypassPermissions"
	if _, err := s.Update(SettingsChange{TaskMode: &bad}); err == nil {
		t.Fatal("a mode that asks nothing was accepted")
	}
}

func TestChatAPISendsToolsAndReadsCalls(t *testing.T) {
	var body map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		json.NewDecoder(r.Body).Decode(&body)
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"list_hosts","arguments":"{}"}}]}}]}`)
	}))
	defer srv.Close()
	api := NewChatAPI(func() Settings { return Settings{Provider: "custom", BaseURL: srv.URL, Model: "m1", APIKey: "k1"} })
	m, err := api.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, toolDefs())
	if err != nil || len(m.ToolCalls) != 1 || m.ToolCalls[0].Function.Name != "list_hosts" {
		t.Fatalf("reply %+v %v", m, err)
	}
	if auth != "Bearer k1" || body["model"] != "m1" || len(body["tools"].([]any)) != len(toolDefs()) {
		t.Fatalf("auth %s body %v", auth, body)
	}
	_, err = NewChatAPI(func() Settings { return Settings{} }).Chat(context.Background(), nil, nil)
	if !errors.As(err, &ErrNotSetUp{}) {
		t.Fatalf("no key: %v", err)
	}
}
