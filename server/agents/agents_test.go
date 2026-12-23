package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// ── A scripted Claude Code ──────────────────────────────────────────────

// fakeProc plays Claude Code's side of stream-json: the test reads what the
// node wrote with next and answers with emit.
type fakeProc struct {
	t       *testing.T
	inR     *io.PipeReader
	inW     *io.PipeWriter
	outR    *io.PipeReader
	outW    *io.PipeWriter
	errR    *io.PipeReader
	errW    *io.PipeWriter
	lines   chan map[string]any
	done    chan struct{}
	once    sync.Once
	exitErr error
	// stuck makes the process ignore a closed input and Kill.
	stuck atomic.Bool
}

func newFakeProc(t *testing.T) *fakeProc { return newFakeProcThatOutlivesItsInput(t, false) }

// newFakeProcThatOutlivesItsInput can keep running after its input closes,
// as Claude Code does with a prompt given on the command line.
func newFakeProcThatOutlivesItsInput(t *testing.T, outlive bool) *fakeProc {
	p := &fakeProc{t: t, lines: make(chan map[string]any, 64), done: make(chan struct{})}
	p.inR, p.inW = io.Pipe()
	p.outR, p.outW = io.Pipe()
	p.errR, p.errW = io.Pipe()
	go func() {
		sc := bufio.NewScanner(p.inR)
		sc.Buffer(make([]byte, 1024), 1<<20)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("node wrote a line that is not JSON: %s", sc.Bytes())
				continue
			}
			p.lines <- m
		}
		// Claude Code ends when its input closes.
		if !outlive && !p.stuck.Load() {
			p.exit(nil)
		}
	}()
	return p
}

func (p *fakeProc) Stdin() io.WriteCloser { return p.inW }
func (p *fakeProc) Stdout() io.Reader     { return p.outR }
func (p *fakeProc) Stderr() io.Reader     { return p.errR }
func (p *fakeProc) Wait() error {
	<-p.done
	return p.exitErr
}
func (p *fakeProc) Kill() error {
	if p.stuck.Load() {
		return nil
	}
	p.exit(errors.New("signal: killed"))
	return nil
}

func (p *fakeProc) exit(err error) {
	p.once.Do(func() {
		p.exitErr = err
		_ = p.errW.Close()
		_ = p.outW.Close()
		_ = p.inR.Close()
		close(p.done)
	})
}

// crash ends the process with stderr text, as a real failure would.
func (p *fakeProc) crash(stderr string) {
	_, _ = p.errW.Write([]byte(stderr))
	time.Sleep(20 * time.Millisecond)
	p.exit(errors.New("exit status 1"))
}

func (p *fakeProc) emit(v any) {
	p.t.Helper()
	var b []byte
	switch x := v.(type) {
	case string:
		b = []byte(x)
	default:
		var err error
		if b, err = json.Marshal(v); err != nil {
			p.t.Fatal(err)
		}
	}
	if _, err := p.outW.Write(append(b, '\n')); err != nil {
		p.t.Fatalf("emit: %v", err)
	}
}

// next returns the next line the node wrote.
func (p *fakeProc) next() map[string]any {
	p.t.Helper()
	select {
	case m := <-p.lines:
		return m
	case <-time.After(3 * time.Second):
		p.t.Fatal("the node wrote nothing to Claude Code")
		return nil
	}
}

// expectUser skips the initialize request and returns the user's text.
func (p *fakeProc) expectInit() {
	p.t.Helper()
	m := p.next()
	req, _ := m["request"].(map[string]any)
	if m["type"] != "control_request" || req["subtype"] != "initialize" {
		p.t.Fatalf("first line = %v, want initialize", m)
	}
}

func (p *fakeProc) expectUser() string {
	p.t.Helper()
	m := p.next()
	if m["type"] != "user" {
		p.t.Fatalf("line = %v, want a user message", m)
	}
	msg := m["message"].(map[string]any)
	block := msg["content"].([]any)[0].(map[string]any)
	return block["text"].(string)
}

type fakeLauncher struct {
	mu    sync.Mutex
	t     *testing.T
	procs chan *fakeProc
	specs []Spec
	err   error
	// outlive keeps processes running after their input closes.
	outlive bool
}

func newFakeLauncher(t *testing.T) *fakeLauncher {
	return &fakeLauncher{t: t, procs: make(chan *fakeProc, 8)}
}

func (l *fakeLauncher) Find(string) (Install, error) {
	if l.err != nil {
		return Install{}, l.err
	}
	return Install{Path: "/usr/local/bin/claude", Version: "2.1.283 (Claude Code)"}, nil
}

func (l *fakeLauncher) Launch(spec Spec) (Process, error) {
	l.mu.Lock()
	l.specs = append(l.specs, spec)
	outlive := l.outlive
	l.mu.Unlock()
	p := newFakeProcThatOutlivesItsInput(l.t, outlive)
	l.procs <- p
	return p, nil
}

func (l *fakeLauncher) proc() *fakeProc {
	l.t.Helper()
	select {
	case p := <-l.procs:
		return p
	case <-time.After(3 * time.Second):
		l.t.Fatal("Claude Code was not started")
		return nil
	}
}

func (l *fakeLauncher) launches() []Spec {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Spec(nil), l.specs...)
}

// ── Harness ─────────────────────────────────────────────────────────────

func newTestManager(t *testing.T) (*Manager, *fakeLauncher, *database.DB) {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	l := newFakeLauncher(t)
	// Not this computer's ~/.claude: files sent are kept next to it.
	m := New(db, Options{Launcher: l, ClaudeProjects: filepath.Join(t.TempDir(), "projects")})
	t.Cleanup(m.Close)
	return m, l, db
}

// until waits for the thread to satisfy ok, returning its view.
func until(t *testing.T, m *Manager, id string, ok func(*View) bool) *View {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		v, err := m.Wait(context.Background(), id, 0, -1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if ok(v) {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("thread never got there; now %+v with %d events %s", v.Thread, len(v.Events), kinds(v.Events))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func kinds(evs []model.AgentEvent) string {
	var k []string
	for _, e := range evs {
		k = append(k, e.Kind)
	}
	return strings.Join(k, ",")
}

func has(evs []model.AgentEvent, kind string) bool {
	for _, e := range evs {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

func dataOf(t *testing.T, e model.AgentEvent) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(e.Data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func create(t *testing.T, m *Manager, text string) *model.AgentThread {
	t.Helper()
	th, err := m.Create(CreateRequest{CommandID: "c-" + text, Cwd: t.TempDir(), Text: text, Origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	return th
}

const sessionID = "4e59378c-18b4-4ae2-8448-d887c255b87e"

func initLine() map[string]any {
	return map[string]any{"type": "system", "subtype": "init", "session_id": sessionID,
		"model": "claude-haiku-4-5-20251001", "permissionMode": "default", "claude_code_version": "2.1.283"}
}

func resultLine() map[string]any {
	return map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "pong",
		"duration_ms": 900, "total_cost_usd": 0.001, "session_id": sessionID, "queued_turn_count": 0}
}

// ── Tests ───────────────────────────────────────────────────────────────

func TestCreateStreamsATurnToTheEnd(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "Reply with exactly: pong")
	p := l.proc()
	p.expectInit()
	if got := p.expectUser(); got != "Reply with exactly: pong" {
		t.Fatalf("user text = %q", got)
	}

	args := strings.Join(l.launches()[0].Args, " ")
	for _, want := range []string{"--input-format stream-json", "--output-format stream-json", "--permission-prompt-tool stdio", "--permission-mode auto", "--thinking-display summarized"} {
		if !strings.Contains(args, want) {
			t.Errorf("args %q lack %q", args, want)
		}
	}
	if strings.Contains(args, "--resume") {
		t.Errorf("a new conversation resumed something: %q", args)
	}

	p.emit(initLine())
	p.emit(map[string]any{"type": "stream_event", "parent_tool_use_id": nil, "event": map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_1"}}})
	p.emit(map[string]any{"type": "stream_event", "parent_tool_use_id": nil, "event": map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text"}}})
	p.emit(map[string]any{"type": "stream_event", "parent_tool_use_id": nil, "event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "po"}}})
	until(t, m, th.ID, func(v *View) bool { return v.Partial.Text == "po" })

	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg_1", "role": "assistant",
		"content": []any{map[string]any{"type": "text", "text": "pong"}}}})
	p.emit(resultLine())

	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if got := kinds(v.Events); got != "user,session,assistant,turn_done" {
		t.Fatalf("timeline = %s", got)
	}
	if v.Partial.Text != "" {
		t.Errorf("streaming text %q left after the message was stored", v.Partial.Text)
	}
	if v.Thread.ProviderSession != sessionID || v.Thread.LastText != "pong" || !v.Thread.Live {
		t.Errorf("thread = %+v", v.Thread)
	}
	if v.Thread.Title != "Reply with exactly: pong" {
		t.Errorf("title = %q", v.Thread.Title)
	}
}

func TestRenameKeepsThePlaceAndSurvivesTheNextTurn(t *testing.T) {
	m, l, _ := newTestManager(t)
	older := create(t, m, "Use the Bash tool to run exactly: cat hello.txt")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	time.Sleep(5 * time.Millisecond)
	newer := create(t, m, "second")
	l.proc().expectInit()

	before, _, err := m.List()
	if err != nil || before[0].ID != newer.ID {
		t.Fatalf("list before = %v %v", before, err)
	}
	got, err := m.Rename(older.ID, "  读 hello\n文件  ")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "读 hello 文件" {
		t.Fatalf("title = %q", got.Title)
	}
	after, _, _ := m.List()
	if after[0].ID != newer.ID {
		t.Errorf("a rename moved the conversation up the list")
	}

	// The tool's next turn stores the thread again; the name must stay.
	p.emit(initLine())
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg_1", "role": "assistant",
		"content": []any{map[string]any{"type": "text", "text": "hi"}}}})
	p.emit(resultLine())
	v := until(t, m, older.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if v.Thread.Title != "读 hello 文件" {
		t.Errorf("title after a turn = %q", v.Thread.Title)
	}

	var br *BadRequest
	if _, err := m.Rename(older.ID, " \n "); !errors.As(err, &br) {
		t.Errorf("empty name: %v", err)
	}
	if _, err := m.Rename(older.ID, strings.Repeat("长", maxTitleRunes+1)); !errors.As(err, &br) {
		t.Errorf("long name: %v", err)
	}
	if _, err := m.Rename("t_missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing thread: %v", err)
	}
}

func TestWaitReturnsWhenSomethingNewArrives(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "hi")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	v, _ := m.Wait(context.Background(), th.ID, 0, -1, 0)
	last := v.Events[len(v.Events)-1].Seq

	got := make(chan *View, 1)
	go func() {
		v, err := m.Wait(context.Background(), th.ID, last, v.Partial.V, 5*time.Second)
		if err != nil {
			t.Error(err)
		}
		got <- v
	}()
	time.Sleep(50 * time.Millisecond)
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "m", "content": []any{map[string]any{"type": "text", "text": "hello"}}}})
	select {
	case v := <-got:
		if len(v.Events) != 1 || v.Events[0].Kind != model.AgentEvAssistant {
			t.Fatalf("woke with %s", kinds(v.Events))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not wake on a new message")
	}
}

func TestApprovalAllowSendsTheToolInputBack(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "run it")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	p.emit(map[string]any{"type": "control_request", "request_id": "cli_7", "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": "echo rwc-ok", "description": "Print"}}})

	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusWaiting })
	if len(v.Thread.Pending) != 1 || v.Thread.Pending[0].Summary != "echo rwc-ok" || v.Thread.Pending[0].Kind != "tool" {
		t.Fatalf("pending = %+v", v.Thread.Pending)
	}

	if _, err := m.Respond(th.ID, "cli_7", Decision{Allow: true}); err != nil {
		t.Fatal(err)
	}
	resp := p.next()
	r := resp["response"].(map[string]any)
	inner := r["response"].(map[string]any)
	if resp["type"] != "control_response" || r["request_id"] != "cli_7" || inner["behavior"] != "allow" {
		t.Fatalf("answer = %v", resp)
	}
	if in := inner["updatedInput"].(map[string]any); in["command"] != "echo rwc-ok" {
		t.Fatalf("updatedInput = %v", in)
	}
	v = until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusRunning })
	if len(v.Thread.Pending) != 0 || !has(v.Events, model.AgentEvApprovalDone) {
		t.Fatalf("after allow: %+v %s", v.Thread.Pending, kinds(v.Events))
	}
	if _, err := m.Respond(th.ID, "cli_7", Decision{Allow: true}); !errors.Is(err, ErrNoSuchRequest) {
		t.Fatalf("answering twice: %v", err)
	}
}

func TestApprovalDenyAndQuestionAnswer(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "write it")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(map[string]any{"type": "control_request", "request_id": "w1", "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": "Write", "input": map[string]any{"file_path": "/tmp/note.txt", "content": "x"}}})
	until(t, m, th.ID, func(v *View) bool { return len(v.Thread.Pending) == 1 })
	if _, err := m.Respond(th.ID, "w1", Decision{Allow: false}); err != nil {
		t.Fatal(err)
	}
	inner := p.next()["response"].(map[string]any)["response"].(map[string]any)
	if inner["behavior"] != "deny" || inner["message"] == "" {
		t.Fatalf("deny = %v", inner)
	}

	p.emit(map[string]any{"type": "control_request", "request_id": "q1", "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": "AskUserQuestion", "input": map[string]any{"questions": []any{map[string]any{"question": "用哪个数据库？"}}}}})
	v := until(t, m, th.ID, func(v *View) bool { return len(v.Thread.Pending) == 1 })
	if q := v.Thread.Pending[0]; q.Kind != "question" || q.Summary != "用哪个数据库？" {
		t.Fatalf("question = %+v", q)
	}
	if _, err := m.Respond(th.ID, "q1", Decision{Message: "SQLite"}); err != nil {
		t.Fatal(err)
	}
	inner = p.next()["response"].(map[string]any)["response"].(map[string]any)
	if inner["behavior"] != "deny" || !strings.Contains(inner["message"].(string), "SQLite") {
		t.Fatalf("answer = %v", inner)
	}
}

func TestToolCallsAndResultsLandOnTheTimeline(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "list")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "m1", "content": []any{
		map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"command": "ls"}}}}})
	// The same message can arrive again with more in it; nothing doubles.
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "m1", "content": []any{
		map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"command": "ls"}}}}})
	p.emit(map[string]any{"type": "user", "parent_tool_use_id": nil, "message": map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "is_error": false, "content": []any{map[string]any{"type": "text", "text": "hello.txt"}}}}}})
	// A subagent's messages stay inside its tool call.
	sub := "toolu_9"
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": sub, "message": map[string]any{"id": "m2", "content": []any{
		map[string]any{"type": "text", "text": "inner thoughts"}}}})
	p.emit(resultLine())

	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if got := kinds(v.Events); got != "user,tool_call,tool_result,turn_done" {
		t.Fatalf("timeline = %s", got)
	}
	call := dataOf(t, v.Events[1])
	res := dataOf(t, v.Events[2])
	if call["summary"] != "ls" || v.Events[1].ItemID != "toolu_1" || res["output"] != "hello.txt" || v.Events[2].ItemID != "toolu_1" {
		t.Fatalf("call %v result %v", call, res)
	}
}

func TestThinkingAndTheTaskListLandOnTheTimeline(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "plan it")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	todos := []any{
		map[string]any{"content": "读代码", "activeForm": "读代码", "status": "completed"},
		map[string]any{"content": "改测试", "activeForm": "正在改测试", "status": "in_progress"},
		map[string]any{"content": "部署", "activeForm": "部署", "status": "pending"},
	}
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "m1", "content": []any{
		map[string]any{"type": "thinking", "thinking": "先看看测试怎么写的", "signature": "sig"},
		map[string]any{"type": "tool_use", "id": "toolu_1", "name": "TodoWrite", "input": map[string]any{"todos": todos}}}}})
	// Thinking the model keeps to itself: only its signature comes.
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "m2", "content": []any{
		map[string]any{"type": "thinking", "thinking": "", "signature": "sig2"}}}})
	// The same message again: nothing doubles.
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "m1", "content": []any{
		map[string]any{"type": "thinking", "thinking": "先看看测试怎么写的", "signature": "sig"}}}})
	p.emit(resultLine())

	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if got := kinds(v.Events); got != "user,thinking,tool_call,thinking,turn_done" {
		t.Fatalf("timeline = %s", got)
	}
	if d := dataOf(t, v.Events[1]); d["text"] != "先看看测试怎么写的" {
		t.Fatalf("thinking %v", d)
	}
	if d := dataOf(t, v.Events[2]); d["summary"] != "1/3 已完成 · 正在改测试" {
		t.Fatalf("todo summary %v", d)
	}
	if d := dataOf(t, v.Events[3]); d["hidden"] != true || d["text"] != nil {
		t.Fatalf("hidden thinking %v", d)
	}
}

func TestAStoppedConversationResumesItsSession(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "first")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })

	if err := m.Stop(th.ID); err != nil {
		t.Fatal(err)
	}
	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusStopped && !v.Thread.Live })
	if has(v.Events, model.AgentEvError) {
		t.Fatalf("a requested stop reported an error: %s", kinds(v.Events))
	}

	if _, err := m.Send(th.ID, "s1", "second"); err != nil {
		t.Fatal(err)
	}
	p2 := l.proc()
	p2.expectInit()
	if got := p2.expectUser(); got != "second" {
		t.Fatalf("resumed with %q", got)
	}
	args := strings.Join(l.launches()[1].Args, " ")
	if !strings.Contains(args, "--resume "+sessionID) {
		t.Fatalf("second process args %q do not resume %s", args, sessionID)
	}
}

func TestRepeatedCommandsAreCarriedOutOnce(t *testing.T) {
	m, l, _ := newTestManager(t)
	dir := t.TempDir()
	a, err := m.Create(CreateRequest{CommandID: "same", Cwd: dir, Text: "once"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Create(CreateRequest{CommandID: "same", Cwd: dir, Text: "once"})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID {
		t.Fatalf("a retried create made a second thread: %s %s", a.ID, b.ID)
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	for i := 0; i < 2; i++ {
		if _, err := m.Send(a.ID, "msg-1", "again"); err != nil {
			t.Fatal(err)
		}
	}
	p.expectUser()
	select {
	case extra := <-p.lines:
		t.Fatalf("a retried send reached Claude Code twice: %v", extra)
	case <-time.After(100 * time.Millisecond):
	}
	if n := len(l.launches()); n != 1 {
		t.Fatalf("%d processes for one thread", n)
	}
}

func TestAnAccountWhoseOrgForbidsClaudeCodeSaysHowToSwitch(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "hi")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	// As Claude Code wrote it on 2026-11-16 for such an account.
	orig := "Your organization has disabled Claude subscription access for Claude Code · Use an Anthropic API key instead, or ask your admin to enable access"
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "error": "oauth_org_not_allowed", "is_api_error_message": true,
		"message": map[string]any{"id": "m1", "content": []any{map[string]any{"type": "text", "text": orig}}}})
	p.emit(resultLine())

	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if got := kinds(v.Events); got != "user,error,turn_done" {
		t.Fatalf("timeline = %s", got)
	}
	msg := dataOf(t, v.Events[1])["text"].(string)
	if !strings.Contains(msg, "「Claude 账号」") || !strings.Contains(msg, "换一个") || !strings.Contains(msg, orig) {
		t.Fatalf("error text %q does not say how to switch accounts, with the original", msg)
	}
}

func TestRecordedLoginFailureTellsTheOwnerWhatToDo(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "Reply with exactly the word: pong")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	f, err := os.Open(filepath.Join("testdata", "claude", "auth_failure.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024), 1<<20)
	for sc.Scan() {
		p.emit(sc.Text())
	}
	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if got := kinds(v.Events); got != "user,session,error,turn_done" {
		t.Fatalf("timeline = %s", got)
	}
	if msg := dataOf(t, v.Events[2])["text"].(string); !strings.Contains(msg, "「Claude 账号」") {
		t.Fatalf("error text %q does not say how to log in", msg)
	}
	if !strings.Contains(v.Thread.Error, "「Claude 账号」") {
		t.Fatalf("thread error = %q", v.Thread.Error)
	}
}

func TestUnknownRequestsFromClaudeAreRefusedNotIgnored(t *testing.T) {
	m, l, _ := newTestManager(t)
	create(t, m, "x")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(map[string]any{"type": "control_request", "request_id": "h1", "request": map[string]any{"subtype": "hook_callback"}})
	r := p.next()["response"].(map[string]any)
	if r["subtype"] != "error" || r["request_id"] != "h1" {
		t.Fatalf("answer = %v", r)
	}
}

func TestACrashIsReportedAndClearsWhatWasPending(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "x")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(map[string]any{"type": "control_request", "request_id": "c1", "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": "rm -rf build"}}})
	until(t, m, th.ID, func(v *View) bool { return len(v.Thread.Pending) == 1 })
	p.crash("Error: something broke\n")
	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusStopped })
	if len(v.Thread.Pending) != 0 || !has(v.Events, model.AgentEvError) || v.Thread.Live {
		t.Fatalf("after crash: %+v %s", v.Thread, kinds(v.Events))
	}
	var crash string
	for _, e := range v.Events {
		if e.Kind == model.AgentEvError {
			crash = dataOf(t, e)["text"].(string)
		}
	}
	if !strings.Contains(crash, "something broke") {
		t.Fatalf("crash text %q lacks stderr", crash)
	}
	if _, err := m.Respond(th.ID, "c1", Decision{Allow: true}); err == nil {
		t.Fatal("answered a request whose process is gone")
	}
}

func TestInterruptAndModeChangeReachClaude(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "count")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	if _, err := m.Interrupt(th.ID); err != nil {
		t.Fatal(err)
	}
	if req := p.next()["request"].(map[string]any); req["subtype"] != "interrupt" {
		t.Fatalf("interrupt sent %v", req)
	}
	got, err := m.SetMode(th.ID, ModeAcceptEdits)
	if err != nil {
		t.Fatal(err)
	}
	if req := p.next()["request"].(map[string]any); req["subtype"] != "set_permission_mode" || req["mode"] != ModeAcceptEdits {
		t.Fatalf("mode change sent %v", req)
	}
	if got.Mode != ModeAcceptEdits {
		t.Fatalf("mode = %s", got.Mode)
	}
	if _, err := m.SetMode(th.ID, "yolo"); err == nil {
		t.Fatal("accepted an unknown mode")
	}
}

func TestCreateChecksWhatItIsGiven(t *testing.T) {
	m, l, _ := newTestManager(t)
	dir := t.TempDir()
	for name, req := range map[string]CreateRequest{
		"relative dir": {Cwd: "work", Text: "x"},
		"missing dir":  {Cwd: filepath.Join(dir, "nope"), Text: "x"},
		"empty text":   {Cwd: dir, Text: "  "},
		"bad mode":     {Cwd: dir, Text: "x", Mode: "yolo"},
		"bad model":    {Cwd: dir, Text: "x", Model: "a b; rm"},
		"codex":        {Cwd: dir, Text: "x", Provider: "codex"},
	} {
		var br *BadRequest
		if _, err := m.Create(req); !errors.As(err, &br) {
			t.Errorf("%s: err = %v, want a BadRequest", name, err)
		}
	}
	l.err = ErrProviderMissing
	m.instAt = time.Time{}
	if _, err := m.Create(CreateRequest{Cwd: dir, Text: "x"}); !errors.Is(err, ErrProviderMissing) {
		t.Fatalf("without Claude Code: %v", err)
	}
}

func TestOperateSwitchStopsWhatRuns(t *testing.T) {
	m, l, _ := newTestManager(t)
	if m.OperateEnabled() {
		t.Fatal("phone control is on before anyone turned it on")
	}
	if err := m.SetOperateEnabled(true); err != nil {
		t.Fatal(err)
	}
	th := create(t, m, "x")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	if err := m.SetOperateEnabled(false); err != nil {
		t.Fatal(err)
	}
	until(t, m, th.ID, func(v *View) bool { return !v.Thread.Live })
	if m.OperateEnabled() {
		t.Fatal("still on")
	}
}

func TestThreadsRunningAtShutdownAreStoppedOnStart(t *testing.T) {
	dir := t.TempDir()
	db, err := database.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	_, _, err = db.CreateAgentThread(&model.AgentThread{ID: "t1", Provider: "claude", Cwd: dir, Status: StatusWaiting, Mode: ModeDefault,
		Pending: []model.AgentPending{{RequestID: "r"}}, CreatedAt: now, UpdatedAt: now}, "")
	if err != nil {
		t.Fatal(err)
	}
	m := New(db, Options{Launcher: newFakeLauncher(t)})
	defer m.Close()
	th, _ := m.Thread("t1")
	if th.Status != StatusStopped || len(th.Pending) != 0 {
		t.Fatalf("after restart: %+v", th)
	}
}

// settingsArg returns the JSON passed with --settings, or "".
func settingsArg(args []string) string {
	for i, a := range args {
		if a == "--settings" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func TestEachModeAsksAboutWhatItSays(t *testing.T) {
	m, l, _ := newTestManager(t)
	dir := t.TempDir()
	for _, mode := range []string{ModeDefault, ModeAcceptEdits, ModeBypass} {
		if _, err := m.Create(CreateRequest{CommandID: mode, Cwd: dir, Text: "x", Mode: mode}); err != nil {
			t.Fatal(err)
		}
		p := l.proc()
		p.expectInit()
		p.expectUser()
	}
	specs := l.launches()
	var ask struct {
		Permissions struct {
			Ask []string `json:"ask"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(settingsArg(specs[0].Args)), &ask); err != nil {
		t.Fatalf("逐项批准 passes no ask rules: %v", specs[0].Args)
	}
	if got := strings.Join(ask.Permissions.Ask, ","); !strings.Contains(got, "Bash") || !strings.Contains(got, "Write") || !strings.Contains(got, "Edit") {
		t.Fatalf("逐项批准 asks about %s", got)
	}
	ask.Permissions.Ask = nil
	_ = json.Unmarshal([]byte(settingsArg(specs[1].Args)), &ask)
	if got := strings.Join(ask.Permissions.Ask, ","); !strings.Contains(got, "Bash") || strings.Contains(got, "Write") {
		t.Fatalf("自动改文件 asks about %s", got)
	}
	if s := settingsArg(specs[2].Args); s != "" {
		t.Fatalf("完全放开 still adds ask rules: %s", s)
	}
}

func TestThinkingShowsWhileItIsWritten(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "17×23")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	stream := func(e map[string]any) {
		p.emit(map[string]any{"type": "stream_event", "parent_tool_use_id": nil, "event": e})
	}
	stream(map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_1"}})
	stream(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking"}})
	stream(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "先算 17×20"}})
	until(t, m, th.ID, func(v *View) bool { return v.Partial.Thinking == "先算 17×20" && v.Partial.Text == "" })

	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg_1", "role": "assistant",
		"content": []any{map[string]any{"type": "thinking", "thinking": "先算 17×20", "signature": "s"}, map[string]any{"type": "text", "text": "391"}}}})
	p.emit(resultLine())
	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if got := kinds(v.Events); got != "user,session,thinking,assistant,turn_done" {
		t.Fatalf("timeline = %s", got)
	}
	if v.Partial.Thinking != "" {
		t.Errorf("thinking %q left after the message was stored", v.Partial.Thinking)
	}
}

func TestChangingToAModeWithOtherRulesRestartsBetweenTurns(t *testing.T) {
	m, l, _ := newTestManager(t)
	th, err := m.Create(CreateRequest{CommandID: "c-first", Cwd: t.TempDir(), Text: "first", Origin: "phone", Mode: ModeDefault})
	if err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())

	// Mid-turn: the change waits for the turn to end.
	if _, err := m.SetMode(th.ID, ModeBypass); err != nil {
		t.Fatal(err)
	}
	if req := p.next()["request"].(map[string]any); req["subtype"] != "set_permission_mode" {
		t.Fatalf("sent %v", req)
	}
	if th2, _ := m.Thread(th.ID); !th2.Live {
		t.Fatal("stopped in the middle of a turn")
	}
	p.emit(resultLine())
	v := until(t, m, th.ID, func(v *View) bool { return !v.Thread.Live })
	if v.Thread.Status != StatusIdle || has(v.Events, model.AgentEvError) {
		t.Fatalf("after the restart for new rules: %s %s", v.Thread.Status, kinds(v.Events))
	}

	if _, err := m.Send(th.ID, "s2", "second"); err != nil {
		t.Fatal(err)
	}
	p2 := l.proc()
	p2.expectInit()
	p2.expectUser()
	args := l.launches()[1].Args
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--permission-mode bypassPermissions") || settingsArg(args) != "" || !strings.Contains(joined, "--resume "+sessionID) {
		t.Fatalf("restarted with %q", joined)
	}

	// Idle: the change applies at once.
	p2.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if _, err := m.SetMode(th.ID, ModeDefault); err != nil {
		t.Fatal(err)
	}
	p2.next() // set_permission_mode
	v = until(t, m, th.ID, func(v *View) bool { return !v.Thread.Live })
	if v.Thread.Status != StatusIdle {
		t.Fatalf("status = %s", v.Thread.Status)
	}
}

func TestASilentStartTellsTheOwnerWhereToLook(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	l := newFakeLauncher(t)
	m := New(db, Options{Launcher: l, SilentAfter: 60 * time.Millisecond})
	defer m.Close()

	quiet := create(t, m, "quiet")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	v := until(t, m, quiet.ID, func(v *View) bool { return has(v.Events, model.AgentEvNotice) })
	if msg := dataOf(t, v.Events[len(v.Events)-1])["text"].(string); !strings.Contains(msg, "没有回应") {
		t.Fatalf("notice = %q", msg)
	}

	talks := create(t, m, "talks")
	p2 := l.proc()
	p2.expectInit()
	p2.expectUser()
	p2.emit(initLine())
	time.Sleep(150 * time.Millisecond)
	v, _ = m.Wait(context.Background(), talks.ID, 0, -1, 0)
	if has(v.Events, model.AgentEvNotice) {
		t.Fatalf("a tool that answered got the silence note: %s", kinds(v.Events))
	}
}

func TestToolEnvFindsNodeAndDropsNestedClaude(t *testing.T) {
	env := toolEnv([]string{"PATH=/usr/bin:/bin", "CLAUDECODE=1", "HOME=/Users/x", "RWC_LOCAL_TOKEN=secret"}, []string{"/opt/homebrew/bin", "/usr/bin"})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "CLAUDECODE") || strings.Contains(joined, "secret") {
		t.Fatalf("env kept what it should drop: %v", env)
	}
	if !strings.Contains(joined, "PATH=/opt/homebrew/bin"+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin") {
		t.Fatalf("PATH = %v", env)
	}
}

func TestProjectsComeFromClaudeHistory(t *testing.T) {
	root := t.TempDir()
	work := t.TempDir()
	sess := filepath.Join(root, "-encoded-name")
	if err := os.MkdirAll(sess, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","cwd":` + jsonString(work) + `,"message":{}}`
	if err := os.WriteFile(filepath.Join(sess, "a.jsonl"), []byte(`{"type":"summary"}`+"\n"+line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := claudeHistoryProjects(root, 10)
	if len(got) != 1 || got[0].Path != filepath.Clean(work) {
		t.Fatalf("projects = %+v", got)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
