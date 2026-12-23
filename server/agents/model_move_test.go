package agents

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// A turn that goes through, as Claude Code reports it.
func okTurn(p *fakeProc) {
	p.emit(initLine())
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": "msg_ok", "role": "assistant",
		"content": []any{map[string]any{"type": "text", "text": "好了"}}}})
	p.emit(resultLine())
}

func lastNote(t *testing.T, v *View) string {
	t.Helper()
	d := dataOf(t, v.Events[len(v.Events)-1])
	s, _ := d["text"].(string)
	return s
}

func TestMoveToGoesToThePickedHostOnceTheTurnIsDone(t *testing.T) {
	m, l, projects := newHistoryManager(t)
	mv := &fakeMover{}
	m.SetMover(mv)
	cwd := t.TempDir()
	th, err := m.Create(CreateRequest{CommandID: "c1", Cwd: cwd, Text: "把菜单改好"})
	if err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, projects, cwd, sessionID, time.Now(), userRec("u1", "", cwd, "sdk-cli", "把菜单改好", nil))
	p := l.proc()
	p.expectInit()
	p.expectUser()

	// Mid-turn it is refused: the turn would be cut in two.
	var br *BadRequest
	if err := m.MoveTo(th.ID, "linux-desktop.pb"); !errors.As(err, &br) {
		t.Fatalf("move mid-turn: %v", err)
	}
	okTurn(p)
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })

	if err := m.MoveTo(th.ID, " "); !errors.As(err, &br) {
		t.Fatalf("move to no host: %v", err)
	}
	if err := m.MoveTo(th.ID, "linux-desktop.pb"); err != nil {
		t.Fatal(err)
	}
	v := until(t, m, th.ID, func(v *View) bool {
		return slices.ContainsFunc(v.Events, func(e model.AgentEvent) bool { return strings.Contains(string(e.Data), "moved_to") })
	})
	got := mv.moves()
	if len(got) != 1 || got[0].Host != "linux-desktop.pb" || got[0].Session != sessionID {
		t.Fatalf("move %+v", got)
	}
	if n := lastNote(t, v); !strings.Contains(n, "已转到 linux-desktop.pb") {
		t.Fatalf("last note %q", n)
	}
	if q := m.Quota(); q != nil && q.Status == "rejected" {
		t.Fatal("a move by hand marked this host's quota spent")
	}
}

func TestSetModelStartsTheNextTurnOnIt(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "first")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	okTurn(p)
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })

	got, err := m.SetModel(th.ID, " opus ")
	if err != nil || got.Model != "opus" {
		t.Fatalf("set model: %+v %v", got, err)
	}
	v := until(t, m, th.ID, func(v *View) bool { return !v.Thread.Live })
	if n := lastNote(t, v); n != "模型改成了「Opus」" {
		t.Fatalf("note %q", n)
	}
	if _, err := m.Send(th.ID, "c2", "再来"); err != nil {
		t.Fatal(err)
	}
	l.proc().expectInit()
	l.mu.Lock()
	args := l.specs[len(l.specs)-1].Args
	l.mu.Unlock()
	if i := slices.Index(args, "--model"); i < 0 || args[i+1] != "opus" {
		t.Fatalf("args %v: the next process is not on opus", args)
	}

	var br *BadRequest
	if _, err := m.SetModel(th.ID, "bad model!"); !errors.As(err, &br) {
		t.Fatalf("bad model: %v", err)
	}
}

func TestSetEffortStartsTheNextTurnWithIt(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "first")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	okTurn(p)
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })

	got, err := m.SetEffort(th.ID, "xhigh")
	if err != nil || got.Effort != "xhigh" {
		t.Fatalf("set effort: %+v %v", got, err)
	}
	v := until(t, m, th.ID, func(v *View) bool { return !v.Thread.Live })
	if n := lastNote(t, v); n != "思考强度改成了「Extra」" {
		t.Fatalf("note %q", n)
	}
	if _, err := m.Send(th.ID, "c2", "再来"); err != nil {
		t.Fatal(err)
	}
	l.proc().expectInit()
	l.mu.Lock()
	args := l.specs[len(l.specs)-1].Args
	l.mu.Unlock()
	if i := slices.Index(args, "--effort"); i < 0 || args[i+1] != "xhigh" {
		t.Fatalf("args %v: the next process does not think at xhigh", args)
	}
	stored, _ := m.Thread(th.ID)
	if stored.Effort != "xhigh" {
		t.Fatalf("effort after a turn = %q", stored.Effort)
	}
	var br *BadRequest
	if _, err := m.SetEffort(th.ID, "huge"); !errors.As(err, &br) {
		t.Fatalf("bad effort: %v", err)
	}
}

func TestNoEffortPickedThinksAtMedium(t *testing.T) {
	m, l, _ := newTestManager(t)
	create(t, m, "first")
	l.proc().expectInit()
	l.mu.Lock()
	args := l.specs[len(l.specs)-1].Args
	l.mu.Unlock()
	if i := slices.Index(args, "--effort"); i < 0 || args[i+1] != "medium" {
		t.Fatalf("args %v: a conversation with no effort picked does not think at medium", args)
	}
}

func TestClaudeCompactsAt400kUnlessTheComputerSaysOtherwise(t *testing.T) {
	m, _, _ := newTestManager(t)
	got := m.claudeEnv([]string{"PATH=/bin"})
	if !slices.Contains(got, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=400000") {
		t.Fatalf("env %v: no 400k autocompact window", got)
	}
	own := m.claudeEnv([]string{"PATH=/bin", "CLAUDE_CODE_AUTO_COMPACT_WINDOW=200000"})
	if slices.Contains(own, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=400000") ||
		!slices.Contains(own, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=200000") {
		t.Fatalf("env %v: the computer's own window was not kept", own)
	}
}
