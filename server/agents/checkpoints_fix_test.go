package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/checkpoint"
	"github.com/lee7282007/rwc/server/model"
)

// Checkpoint 0 could not be taken; the turn's checkpoint is number 1,
// never 0 and never labelled as the start.
func TestATurnsCheckpointIsNeverNumberZero(t *testing.T) {
	m, l, _ := newCheckpointManager(t)
	dir := t.TempDir()
	writeFile(t, dir, ".rwc", "not a folder") // checkpoint 0 fails
	th, err := m.Create(CreateRequest{CommandID: "c1", Cwd: dir, Text: "hi", Origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	until(t, m, th.ID, func(v *View) bool { return has(v.Events, model.AgentEvNotice) })
	os.Remove(filepath.Join(dir, ".rwc"))
	writeFile(t, dir, "a.txt", "one\n")
	p.emit(assistantLine("u-1", "好了"))
	p.emit(resultLine())
	v := until(t, m, th.ID, func(v *View) bool { return len(checkpoints(t, v.Events)) == 1 })
	cp := checkpoints(t, v.Events)[0]
	if cp["cp"].(float64) != 1 || cp["message_uuid"] != "u-1" {
		t.Fatalf("checkpoint = %v", cp)
	}
	list, _ := m.Checkpoints(th.ID)
	if len(list) != 1 || list[0].CP != 1 || list[0].Turn != 1 {
		t.Fatalf("checkpoints = %+v", list)
	}
	// The next message does not take a checkpoint 0 after the fact.
	if _, err := m.Send(th.ID, "c2", "again"); err != nil {
		t.Fatal(err)
	}
	p.expectUser()
	p.emit(resultLine())
	v = until(t, m, th.ID, func(v *View) bool { return len(checkpoints(t, v.Events)) == 2 })
	if got := checkpoints(t, v.Events)[1]["cp"].(float64); got != 2 {
		t.Fatalf("second checkpoint = %v", got)
	}
}

// A folder whose checkpoint ran out of time gets no more in this run: one
// notice, and no snapshot is tried before or after the next turns.
func TestAFolderThatTimesOutGetsNoMoreCheckpoints(t *testing.T) {
	m, l, _ := newCheckpointManager(t)
	m.mu.Lock()
	m.cpTimeout = time.Nanosecond
	m.mu.Unlock()
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "one\n")
	th, err := m.Create(CreateRequest{CommandID: "c1", Cwd: dir, Text: "hi", Origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	until(t, m, th.ID, func(v *View) bool { return has(v.Events, model.AgentEvNotice) })
	m.mu.Lock()
	m.cpTimeout = 0 // it would work now, but is not tried again
	m.mu.Unlock()
	p.emit(initLine())
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	if _, err := m.Send(th.ID, "c2", "again"); err != nil {
		t.Fatal(err)
	}
	p.expectUser()
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	g := m.gate(th.ID)
	g.Lock()
	g.Unlock()
	v := until(t, m, th.ID, func(*View) bool { return true })
	if has(v.Events, model.AgentEvCheckpoint) {
		t.Fatal("a checkpoint was taken in a folder that timed out")
	}
	n := 0
	for _, e := range v.Events {
		if e.Kind == model.AgentEvNotice {
			n++
			if dataOf(t, e)["text"] != tooBigNote {
				t.Errorf("notice = %v", dataOf(t, e))
			}
		}
	}
	if n != 1 {
		t.Errorf("%d notices, want 1", n)
	}
}

// A conversation older than checkpoints: its first checkpoint is taken in
// the middle of it and only the files can go back to it.
func TestALegacyCheckpointOnlyTakesTheFilesBack(t *testing.T) {
	m1, l1, db := newTestManager(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "one\n")
	th, err := m1.Create(CreateRequest{CommandID: "c1", Cwd: dir, Text: "早先", Origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	p1 := l1.proc()
	p1.expectInit()
	p1.expectUser()
	p1.emit(initLine())
	p1.emit(resultLine())
	until(t, m1, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	stopped(t, m1, th.ID)
	m1.Close()

	// The node is upgraded: checkpoints on.
	l := newFakeLauncher(t)
	m := New(db, Options{Launcher: l, ClaudeProjects: filepath.Join(t.TempDir(), "projects"), Checkpoints: true})
	t.Cleanup(m.Close)
	if _, err := m.Send(th.ID, "c2", "升级后"); err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	writeFile(t, dir, "a.txt", "two\n")
	p.emit(assistantLine("u-2", "改了"))
	p.emit(resultLine())
	v := until(t, m, th.ID, func(v *View) bool { return len(checkpoints(t, v.Events)) == 2 })
	cps := checkpoints(t, v.Events)
	if cps[0]["legacy"] != true || cps[0]["session"] != sessionID || cps[1]["legacy"] != nil {
		t.Fatalf("checkpoints = %v", cps)
	}
	d, err := m.CheckpointDiff(th.ID, 0, true)
	if err != nil || !d.Legacy {
		t.Fatalf("diff = %+v, %v", d, err)
	}
	stopped(t, m, th.ID)
	for _, req := range []RewindRequest{
		{CommandID: "r1", CP: 0, Conversation: true},
		{CommandID: "r2", CP: 0, Files: true, Conversation: true},
	} {
		_, err := m.Rewind(th.ID, req)
		var br *BadRequest
		if !errors.As(err, &br) || br.Msg != legacyRefusal {
			t.Fatalf("%+v: err = %v", req, err)
		}
	}
	got, err := m.Rewind(th.ID, RewindRequest{CommandID: "r3", CP: 0, Files: true})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\n" {
		t.Errorf("a.txt = %q", b)
	}
	if got.ProviderSession != sessionID {
		t.Errorf("the session went: %+v", got)
	}
}

// After a rewind of the conversation forked a new session, going back to a
// checkpoint from before the fork resumes the session that checkpoint's
// message is in.
func TestARewindPastAForkResumesTheCheckpointsSession(t *testing.T) {
	m, l, _, th, _ := twoTurns(t)
	stopped(t, m, th.ID)
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Conversation: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send(th.ID, "c3", "换个做法"); err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	forked := initLine()
	forked["session_id"] = "11111111-2222-3333-4444-555555555555"
	p.emit(forked)
	p.emit(assistantLine("u-3", "换好了"))
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool {
		return v.Thread.ProviderSession == forked["session_id"] && len(checkpoints(t, v.Events)) == 4
	})
	stopped(t, m, th.ID)
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r2", CP: 1, Conversation: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send(th.ID, "c4", "再换"); err != nil {
		t.Fatal(err)
	}
	l.proc()
	args := strings.Join(l.launches()[len(l.launches())-1].Args, " ")
	if !strings.Contains(args, "--resume "+sessionID+" --resume-session-at u-1 --fork-session") {
		t.Fatalf("args = %q", args)
	}
}

// The putting back after a failed put-back runs on a time of its own, even
// when the first try's has run out.
func TestApplyOrRevertPutsBackOnALiveContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var live []bool
	apply := func(ctx context.Context, from, to string) error {
		live = append(live, ctx.Err() == nil)
		if len(live) == 1 {
			return errors.New("ran out of time")
		}
		return nil
	}
	err := applyOrRevert(ctx, apply, "a", "b", "refs/x")
	if err == nil || err.Error() != "ran out of time" {
		t.Fatalf("err = %v", err)
	}
	if len(live) != 2 || !live[1] {
		t.Fatalf("live = %v", live)
	}
	var half *halfDone
	if errors.As(err, &half) {
		t.Fatal("a put-back that was undone is half done")
	}
	failing := func(context.Context, string, string) error { return errors.New("no") }
	if err := applyOrRevert(context.Background(), failing, "a", "b", "refs/x"); !errors.As(err, &half) ||
		!strings.Contains(err.Error(), "refs/x") {
		t.Fatalf("err = %v", err)
	}
}

// A rewind that fails and cannot be undone says the folder is half
// changed and names the ref that keeps how it was; the project is still
// handed back (End once), so its lease and memory go back as usual.
func TestAHalfDoneRewindSaysWhereTheFolderIsKept(t *testing.T) {
	m, _, _, th, dir := twoTurns(t)
	stopped(t, m, th.ID)
	s := &endSync{file: filepath.Join(dir, "a.txt")}
	m.SetProjectSync(s)
	m.applyFiles = func(context.Context, *checkpoint.Repo, string, string) error { return errors.New("disk said no") }
	_, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Files: true})
	var half *halfDone
	if !errors.As(err, &half) || !strings.Contains(half.ref, "refs/rwc/"+th.ID+"/undo/") {
		t.Fatalf("err = %v", err)
	}
	s.mu.Lock()
	n := len(s.ends)
	s.mu.Unlock()
	if n != 1 {
		t.Fatalf("End called %d times, want 1", n)
	}
	v := until(t, m, th.ID, func(*View) bool { return true })
	found := false
	for _, e := range v.Events {
		if e.Kind == model.AgentEvError {
			text, _ := dataOf(t, e)["text"].(string)
			if strings.Contains(text, "只改了一半") && strings.Contains(text, half.ref) {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("the error does not say the folder is half changed and where it is kept")
	}
}
