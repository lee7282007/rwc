package agents

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func bashIn(cmd string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"command": cmd})
	return b
}

func TestRuleForIsNeverWiderThanWhatWasShown(t *testing.T) {
	cases := []struct {
		cmd, label string
		also, not  []string
	}{
		{"ls -la", "本次对话里 ls 命令都允许", []string{"ls", "ls src"}, []string{"ls | sh", "lsof", "rm -rf x"}},
		{"git status", "本次对话里 git status 命令都允许", []string{"git status -s"}, []string{"git push", "git status && git push"}},
		{"go test ./...", "本次对话里 go test 命令都允许", []string{"go test ./agents"}, []string{"go run x.go"}},
		{"rm -rf build", "本次对话里这条命令再运行都允许", []string{"rm -rf build"}, []string{"rm -rf /", "rm -rf build2"}},
		{"cd app && flutter test", "本次对话里这条命令再运行都允许", []string{"cd app && flutter test"}, []string{"cd app", "cd app && rm x"}},
		{"python3 x.py", "本次对话里这条命令再运行都允许", nil, []string{"python3 y.py"}},
		{"FOO=1 make", "本次对话里这条命令再运行都允许", nil, []string{"FOO=2 make"}},
	}
	for _, c := range cases {
		r := ruleFor("Bash", bashIn(c.cmd))
		if r == nil || r.Label != c.label {
			t.Fatalf("%q: rule = %+v", c.cmd, r)
		}
		if !r.covers("Bash", bashIn(c.cmd)) {
			t.Errorf("%q does not cover itself", c.cmd)
		}
		for _, a := range c.also {
			if !r.covers("Bash", bashIn(a)) {
				t.Errorf("%q should cover %q", c.cmd, a)
			}
		}
		for _, n := range c.not {
			if r.covers("Bash", bashIn(n)) {
				t.Errorf("%q must not cover %q", c.cmd, n)
			}
		}
	}

	edit := ruleFor("Edit", json.RawMessage(`{"file_path":"/a"}`))
	if edit == nil || !edit.covers("Write", nil) || edit.covers("Bash", bashIn("ls")) {
		t.Fatalf("edit rule = %+v", edit)
	}
	web := ruleFor("WebFetch", json.RawMessage(`{"url":"https://pub.dev/packages/x"}`))
	if web == nil || !web.covers("WebFetch", json.RawMessage(`{"url":"https://pub.dev/y"}`)) ||
		web.covers("WebFetch", json.RawMessage(`{"url":"https://evil.dev/"}`)) {
		t.Fatalf("web rule = %+v", web)
	}
	for _, tool := range []string{"AskUserQuestion", "ExitPlanMode"} {
		if ruleFor(tool, nil) != nil {
			t.Errorf("%s offers 本次对话都允许", tool)
		}
	}
}

func TestAllowAlwaysAnswersTheSameAgainByItself(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "run it")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	ask := func(id, cmd string) {
		p.emit(map[string]any{"type": "control_request", "request_id": id, "request": map[string]any{
			"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": cmd}}})
	}
	behavior := func() (string, string) {
		resp := p.next()
		r := resp["response"].(map[string]any)
		return r["request_id"].(string), r["response"].(map[string]any)["behavior"].(string)
	}

	ask("cli_1", "git status")
	v := until(t, m, th.ID, func(v *View) bool { return len(v.Thread.Pending) == 1 })
	if got := v.Thread.Pending[0].Always; got != "本次对话里 git status 命令都允许" {
		t.Fatalf("always = %q", got)
	}
	// A second one, asked while the first waits, is covered too.
	ask("cli_2", "git status -s")
	until(t, m, th.ID, func(v *View) bool { return len(v.Thread.Pending) == 2 })

	if _, err := m.Respond(th.ID, "cli_1", Decision{Allow: true, Always: true}); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for i := 0; i < 2; i++ {
		id, b := behavior()
		got[id] = b
	}
	if got["cli_1"] != "allow" || got["cli_2"] != "allow" {
		t.Fatalf("answers = %v", got)
	}
	v = until(t, m, th.ID, func(v *View) bool { return len(v.Thread.Pending) == 0 })
	var done []map[string]any
	for _, e := range v.Events {
		if e.Kind == model.AgentEvApprovalDone {
			done = append(done, dataOf(t, e))
		}
	}
	if len(done) != 2 || done[0]["decision"] != "allow" || done[0]["always"] != "本次对话里 git status 命令都允许" || done[1]["auto"] != true {
		t.Fatalf("approval_done = %v", done)
	}

	// From now on it is not asked; something else still is.
	ask("cli_3", "git status")
	if id, b := behavior(); id != "cli_3" || b != "allow" {
		t.Fatalf("cli_3 answered %s %s", id, b)
	}
	ask("cli_4", "git push")
	v = until(t, m, th.ID, func(v *View) bool { return len(v.Thread.Pending) == 1 })
	if v.Thread.Pending[0].RequestID != "cli_4" {
		t.Fatalf("pending = %+v", v.Thread.Pending)
	}
	// A plain allow adds no rule.
	if _, err := m.Respond(th.ID, "cli_4", Decision{Allow: true}); err != nil {
		t.Fatal(err)
	}
	behavior()
	ask("cli_5", "git push")
	until(t, m, th.ID, func(v *View) bool { return len(v.Thread.Pending) == 1 })
}

func TestAllowRulesOutliveTheNode(t *testing.T) {
	m, _, db := newTestManager(t)
	th := create(t, m, "run it")
	m.addAllow(th.ID, ruleFor("Bash", json.RawMessage(`{"command":"git status"}`)))
	m.addAllow(th.ID, ruleFor("Edit", json.RawMessage(`{}`)))

	// The node restarts: a new manager on the same database.
	m2 := New(db, Options{Launcher: newFakeLauncher(t), ClaudeProjects: t.TempDir()})
	t.Cleanup(m2.Close)
	in := func(cmd string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return b
	}
	if !m2.allowedHere(th.ID, "Bash", in("git status -s")) || !m2.allowedHere(th.ID, "Write", nil) {
		t.Fatal("rules lost on restart")
	}
	if m2.allowedHere(th.ID, "Bash", in("git push")) {
		t.Fatal("git push allowed")
	}
	// Another conversation has none.
	if m2.allowedHere("other", "Bash", in("git status")) {
		t.Fatal("rule leaked to another conversation")
	}
	// Added after the restart, both old and new are kept.
	m2.addAllow(th.ID, ruleFor("Bash", in("ls -la")))
	m3 := New(db, Options{Launcher: newFakeLauncher(t), ClaudeProjects: t.TempDir()})
	t.Cleanup(m3.Close)
	if !m3.allowedHere(th.ID, "Bash", in("ls")) || !m3.allowedHere(th.ID, "Bash", in("git status")) {
		t.Fatal("rules lost on the second restart")
	}
}

func TestSubagentToolCallsHangUnderTheirTask(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "look around")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{
		"id": "msg_1", "role": "assistant", "content": []any{map[string]any{
			"type": "tool_use", "id": "toolu_task", "name": "Task",
			"input": map[string]any{"description": "Read the code", "prompt": "read it", "subagent_type": "general-purpose"}}}}})
	p.emit(map[string]any{"type": "user", "parent_tool_use_id": "toolu_task", "message": map[string]any{
		"role": "user", "content": []any{map[string]any{"type": "text", "text": "read it"}}}})
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": "toolu_task", "message": map[string]any{
		"id": "msg_s1", "role": "assistant", "content": []any{
			map[string]any{"type": "text", "text": "I will read main.go"},
			map[string]any{"type": "tool_use", "id": "toolu_sub1", "name": "Read", "input": map[string]any{"file_path": "/p/main.go"}}}}})
	p.emit(map[string]any{"type": "user", "parent_tool_use_id": "toolu_task", "message": map[string]any{
		"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_sub1", "content": "package main"}}}})
	p.emit(map[string]any{"type": "user", "parent_tool_use_id": nil, "message": map[string]any{
		"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_task", "content": "It is a Go program."}}}})

	v := until(t, m, th.ID, func(v *View) bool {
		n := 0
		for _, e := range v.Events {
			if e.Kind == model.AgentEvToolResult {
				n++
			}
		}
		return n == 2
	})
	var calls, results []map[string]any
	for _, e := range v.Events {
		switch e.Kind {
		case model.AgentEvToolCall:
			calls = append(calls, dataOf(t, e))
		case model.AgentEvToolResult:
			results = append(results, dataOf(t, e))
		case model.AgentEvAssistant:
			t.Fatalf("the subagent's words were kept: %s", e.Data)
		}
	}
	if len(calls) != 2 || calls[0]["parent"] != nil || calls[1]["parent"] != "toolu_task" || calls[1]["summary"] != "/p/main.go" {
		t.Fatalf("calls = %v", calls)
	}
	if results[0]["parent"] != "toolu_task" || results[1]["parent"] != nil || results[1]["output"] != "It is a Go program." {
		t.Fatalf("results = %v", results)
	}
}

func TestCommandsComeFromTheAnswerToInitialize(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "hi")
	if c, err := m.Commands(th.ID); err != nil || len(c) != 0 {
		t.Fatalf("before = %v %v", c, err)
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": "pb_1",
		"response": map[string]any{"commands": []any{
			map[string]any{"name": "compact", "description": "Free up context", "argumentHint": "<instructions>", "builtin": true},
			map[string]any{"name": "__internal", "description": "x"},
			map[string]any{"name": "dbs-goal", "description": "目标"},
		}}}})
	deadline := 0
	for {
		c, _ := m.Commands(th.ID)
		if len(c) == 2 {
			if c[0].Name != "compact" || c[0].ArgumentHint != "<instructions>" || !c[0].Builtin || c[1].Name != "dbs-goal" {
				t.Fatalf("commands = %+v", c)
			}
			break
		}
		if deadline++; deadline > 300 {
			t.Fatalf("commands = %+v", c)
		}
		waitABit()
	}
	// Another conversation, not started yet, gets the latest list.
	other := create(t, m, "other")
	if c, _ := m.Commands(other.ID); len(c) != 2 {
		t.Fatalf("other = %+v", c)
	}
	if _, err := m.Commands("nope"); err == nil {
		t.Fatal("no error for a thread that is not there")
	}
}

func waitABit() { time.Sleep(10 * time.Millisecond) }
