package agents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// newCheckpointManager is newTestManager with checkpoints on.
func newCheckpointManager(t *testing.T) (*Manager, *fakeLauncher, *database.DB) {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	l := newFakeLauncher(t)
	m := New(db, Options{Launcher: l, ClaudeProjects: filepath.Join(t.TempDir(), "projects"), Checkpoints: true})
	t.Cleanup(m.Close)
	return m, l, db
}

func writeFile(t *testing.T, dir, rel, text string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assistantLine(uuid, text string) map[string]any {
	return map[string]any{"type": "assistant", "parent_tool_use_id": nil, "uuid": uuid,
		"message": map[string]any{"id": "msg_" + uuid, "role": "assistant",
			"content": []any{map[string]any{"type": "text", "text": text}}}}
}

func checkpoints(t *testing.T, evs []model.AgentEvent) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, e := range evs {
		if e.Kind == model.AgentEvCheckpoint {
			out = append(out, dataOf(t, e))
		}
	}
	return out
}

func TestEachTurnLeavesACheckpoint(t *testing.T) {
	m, l, _ := newCheckpointManager(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "one\n")
	th, err := m.Create(CreateRequest{CommandID: "c1", Cwd: dir, Text: "改一下", Origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	writeFile(t, dir, "a.txt", "one\ntwo\n")
	writeFile(t, dir, "b.txt", "new\n")
	p.emit(assistantLine("u-1", "改好了"))
	p.emit(resultLine())

	v := until(t, m, th.ID, func(v *View) bool { return len(checkpoints(t, v.Events)) == 2 })
	if got := kinds(v.Events); got != "checkpoint,user,session,assistant,turn_done,checkpoint" {
		t.Fatalf("timeline = %s", got)
	}
	cps := checkpoints(t, v.Events)
	if cps[0]["cp"].(float64) != 0 || cps[0]["message_uuid"] != nil {
		t.Errorf("first = %v", cps[0])
	}
	second := cps[1]
	if second["cp"].(float64) != 1 || second["message_uuid"] != "u-1" ||
		second["files"].(float64) != 2 || second["added"].(float64) != 2 || second["from"] != cps[0]["commit"] {
		t.Errorf("second = %v", second)
	}
	if _, err := os.Stat(filepath.Join(dir, ".rwc", "checkpoints", "HEAD")); err != nil {
		t.Errorf("no checkpoint repository: %v", err)
	}
}

func TestACheckpointThatFailsOnlyLeavesANote(t *testing.T) {
	m, l, _ := newCheckpointManager(t)
	dir := t.TempDir()
	// A file where the repository's folder should be.
	writeFile(t, dir, ".rwc", "not a folder")
	th, err := m.Create(CreateRequest{CommandID: "c1", Cwd: dir, Text: "hi", Origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	if got := p.expectUser(); got != "hi" {
		t.Fatalf("user = %q", got)
	}
	v := until(t, m, th.ID, func(v *View) bool { return has(v.Events, model.AgentEvNotice) })
	for _, e := range v.Events {
		if e.Kind == model.AgentEvNotice && !strings.Contains(dataOf(t, e)["text"].(string), "检查点") {
			t.Errorf("notice = %v", dataOf(t, e))
		}
	}
	if has(v.Events, model.AgentEvCheckpoint) {
		t.Error("a checkpoint was recorded anyway")
	}

	// A conversation where checkpoints cannot work is told once, not before
	// and after every turn.
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if _, err := m.Send(th.ID, "c2", "again"); err != nil {
		t.Fatal(err)
	}
	p.expectUser()
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	g := m.gate(th.ID) // the turn's checkpoint is taken under it
	g.Lock()
	g.Unlock()
	v = until(t, m, th.ID, func(v *View) bool { return true })
	n := 0
	for _, e := range v.Events {
		if e.Kind == model.AgentEvNotice {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d notices, want 1", n)
	}
}

func TestCheckpointsAreOffUnlessAsked(t *testing.T) {
	m, l, _ := newTestManager(t)
	th := create(t, m, "hi")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	v := until(t, m, th.ID, func(v *View) bool { return has(v.Events, model.AgentEvUser) })
	if has(v.Events, model.AgentEvCheckpoint) {
		t.Fatal("a checkpoint without Options.Checkpoints")
	}
}

// twoTurns runs a conversation in a fresh folder through two turns: the
// first writes b.txt, the second changes a.txt.
func twoTurns(t *testing.T) (*Manager, *fakeLauncher, *fakeProc, *model.AgentThread, string) {
	t.Helper()
	m, l, _ := newCheckpointManager(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "one\n")
	th, err := m.Create(CreateRequest{CommandID: "c1", Cwd: dir, Text: "第一轮", Origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	writeFile(t, dir, "b.txt", "new\n")
	p.emit(assistantLine("u-1", "写好了 b"))
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return len(checkpoints(t, v.Events)) == 2 })

	if _, err := m.Send(th.ID, "c2", "第二轮"); err != nil {
		t.Fatal(err)
	}
	p.expectUser()
	writeFile(t, dir, "a.txt", "one\ntwo\n")
	p.emit(assistantLine("u-2", "改好了 a"))
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return len(checkpoints(t, v.Events)) == 3 })
	return m, l, p, th, dir
}

func TestCheckpointsAndTheirChanges(t *testing.T) {
	m, _, _, th, dir := twoTurns(t)
	list, err := m.Checkpoints(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].CP != 0 || list[2].CP != 2 || list[2].Turn != 2 || list[1].Files != 1 {
		t.Fatalf("checkpoints = %+v", list)
	}

	d, err := m.CheckpointDiff(th.ID, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Files) != 1 || d.Files[0].Path != "a.txt" || !strings.Contains(d.Files[0].Patch, "+two") {
		t.Fatalf("turn 2 changed %+v", d.Files)
	}

	// By hand, after the conversation's last turn.
	writeFile(t, dir, "mine.txt", "the owner's\n")
	d, err = m.CheckpointDiff(th.ID, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range d.Files {
		paths = append(paths, f.Path+" "+f.Status)
	}
	if strings.Join(paths, ",") != "a.txt modified,b.txt deleted,mine.txt deleted" {
		t.Fatalf("going back to the start changes %v", paths)
	}
	if strings.Join(d.Foreign, ",") != "mine.txt" {
		t.Fatalf("foreign = %v", d.Foreign)
	}
}

func TestCheckpointDiffOfACheckpointThereIsNot(t *testing.T) {
	m, _, _, th, _ := twoTurns(t)
	if _, err := m.CheckpointDiff(th.ID, 9, false); err == nil {
		t.Fatal("no error for checkpoint 9")
	}
}
