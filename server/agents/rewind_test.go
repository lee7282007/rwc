package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// stopped ends the conversation's process and waits until it shows.
func stopped(t *testing.T, m *Manager, id string) {
	t.Helper()
	if err := m.Stop(id); err != nil {
		t.Fatal(err)
	}
	until(t, m, id, func(v *View) bool { return v.Thread.Status == StatusStopped && !v.Thread.Live })
}

func TestRewindFilesOnly(t *testing.T) {
	m, l, p, th, dir := twoTurns(t)
	stopped(t, m, th.ID)
	got, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Files: true})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\n" {
		t.Errorf("a.txt = %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); err != nil {
		t.Errorf("b.txt from turn 1 is gone: %v", err)
	}
	if got.ProviderSession != sessionID || got.ResumeAt != "" {
		t.Errorf("the conversation moved: %+v", got)
	}
	if !strings.Contains(got.NextNote, "第 1 轮结束时") {
		t.Errorf("note = %q", got.NextNote)
	}

	// The note goes ahead of the next message, once.
	if _, err := m.Send(th.ID, "c3", "接着来"); err != nil {
		t.Fatal(err)
	}
	p2 := l.proc()
	p2.expectInit()
	if text := p2.expectUser(); !strings.HasPrefix(text, "（文件已退回") || !strings.HasSuffix(text, "接着来") {
		t.Fatalf("sent %q", text)
	}
	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.NextNote == "" })
	if last := v.Events[len(v.Events)-1]; last.Kind != model.AgentEvUser || dataOf(t, last)["text"] != "接着来" {
		t.Errorf("stored message = %v", dataOf(t, last))
	}
	_ = p
}

func TestRewindTheConversationOnly(t *testing.T) {
	m, l, _, th, dir := twoTurns(t)
	stopped(t, m, th.ID)
	got, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Conversation: true})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\ntwo\n" {
		t.Errorf("files moved: a.txt = %q", b)
	}
	if got.ResumeAt != "u-1" || !strings.Contains(got.NextNote, "对文件的改动还在") {
		t.Fatalf("thread = %+v", got)
	}

	if _, err := m.Send(th.ID, "c3", "换个做法"); err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	args := strings.Join(l.launches()[len(l.launches())-1].Args, " ")
	if !strings.Contains(args, "--resume "+sessionID+" --resume-session-at u-1 --fork-session") {
		t.Fatalf("args = %q", args)
	}
	p.expectInit()
	p.expectUser()
	forked := initLine()
	forked["session_id"] = "11111111-2222-3333-4444-555555555555"
	p.emit(forked)
	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.ProviderSession == forked["session_id"] })
	if v.Thread.ResumeAt != "" {
		t.Errorf("resume point kept after the fork: %q", v.Thread.ResumeAt)
	}
	var rw map[string]any
	for _, e := range v.Events {
		if e.Kind == model.AgentEvRewind {
			rw = dataOf(t, e)
		}
	}
	if rw == nil || rw["hidden_from"] == nil || rw["prev_session"] != sessionID {
		t.Fatalf("rewind = %v", rw)
	}
	list, _ := m.Checkpoints(th.ID)
	if !list[2].Hidden || list[1].Hidden {
		t.Errorf("checkpoints = %+v", list)
	}
}

func TestRewindBothToTheStart(t *testing.T) {
	m, l, _, th, dir := twoTurns(t)
	stopped(t, m, th.ID)
	got, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 0, Files: true, Conversation: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); !os.IsNotExist(err) {
		t.Errorf("b.txt still there: %v", err)
	}
	if got.ProviderSession != "" || got.ResumeAt != "" || got.NextNote != "" {
		t.Fatalf("thread = %+v", got)
	}
	if _, err := m.Send(th.ID, "c3", "重来"); err != nil {
		t.Fatal(err)
	}
	l.proc()
	if args := strings.Join(l.launches()[len(l.launches())-1].Args, " "); strings.Contains(args, "--resume") {
		t.Fatalf("a fresh start resumed: %q", args)
	}
}

func TestRewindIsRefusedWhileRunning(t *testing.T) {
	m, _, p, th, _ := twoTurns(t)
	if _, err := m.Send(th.ID, "c3", "第三轮"); err != nil {
		t.Fatal(err)
	}
	p.expectUser()
	_, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Files: true})
	var br *BadRequest
	if err == nil || !errorsAs(err, &br) || !strings.Contains(br.Msg, "先停止") {
		t.Fatalf("err = %v", err)
	}
}

func TestRewindOfAHiddenCheckpointIsRefused(t *testing.T) {
	m, _, _, th, _ := twoTurns(t)
	stopped(t, m, th.ID)
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Conversation: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r2", CP: 2, Files: true}); err == nil {
		t.Fatal("rewound to a checkpoint the last rewind left out")
	}
}

func TestRewindFilesIsRefusedWhileAnotherConversationRunsThere(t *testing.T) {
	m, l, _, th, dir := twoTurns(t)
	stopped(t, m, th.ID)
	other, err := m.Create(CreateRequest{CommandID: "o1", Cwd: dir, Text: "别的活", Origin: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	op := l.proc()
	op.expectInit()
	op.expectUser()
	until(t, m, other.ID, func(v *View) bool { return v.Thread.Status == StatusRunning })
	_, err = m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Files: true})
	if err == nil || !strings.Contains(err.Error(), "别的活") {
		t.Fatalf("err = %v", err)
	}
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r2", CP: 1, Conversation: true}); err != nil {
		t.Fatalf("the conversation alone was refused too: %v", err)
	}
}

func TestRewindTheSameCommandTwice(t *testing.T) {
	m, _, _, th, _ := twoTurns(t)
	stopped(t, m, th.ID)
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Files: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Files: true}); err != nil {
		t.Fatal(err)
	}
	v := until(t, m, th.ID, func(*View) bool { return true })
	n := 0
	for _, e := range v.Events {
		if e.Kind == model.AgentEvRewind {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d rewinds for one command", n)
	}
}

func errorsAs(err error, target any) bool { return errors.As(err, target) }

func TestSendRightAfterAConversationRewindStartsAFreshProcess(t *testing.T) {
	m, l, _, th, _ := twoTurns(t)
	// The idle process is still alive: the rewind stops it itself.
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Conversation: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send(th.ID, "c3", "换个做法"); err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	args := strings.Join(l.launches()[len(l.launches())-1].Args, " ")
	if !strings.Contains(args, "--resume "+sessionID+" --resume-session-at u-1 --fork-session") {
		t.Fatalf("args = %q", args)
	}
	p.expectInit()
	if text := p.expectUser(); !strings.HasPrefix(text, "（对话退回到了") {
		t.Fatalf("sent %q", text)
	}
}

func TestAFailedForkLetsTheNextMessageGoOnFromTheWholeConversation(t *testing.T) {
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
	p.crash("No message found with message.uuid of: u-1")
	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.ResumeAt == "" && !v.Thread.Live })
	if v.Thread.ProviderSession != sessionID {
		t.Errorf("session = %q", v.Thread.ProviderSession)
	}
	found := false
	for _, e := range v.Events {
		if e.Kind == model.AgentEvNotice && strings.Contains(string(e.Data), "没能从退回的那一轮接着聊") {
			found = true
		}
	}
	if !found {
		t.Errorf("no notice in %d events", len(v.Events))
	}
}

func TestARewindThatCannotStopTheProcessChangesNothing(t *testing.T) {
	m, _, p, th, dir := twoTurns(t)
	m.stopWait = 200 * time.Millisecond
	// The live process ignores its closed input and the kill.
	p.stuck.Store(true)
	req := RewindRequest{CommandID: "r1", CP: 1, Files: true, Conversation: true}
	if _, err := m.Rewind(th.ID, req); err == nil {
		t.Fatal("rewound with the old process still running")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\ntwo\n" {
		t.Errorf("files moved: a.txt = %q", b)
	}
	v := until(t, m, th.ID, func(*View) bool { return true })
	for _, e := range v.Events {
		if e.Kind == model.AgentEvRewind {
			t.Fatal("a rewind event was recorded")
		}
	}
	// Once the process is gone the same command goes through.
	p.stuck.Store(false)
	p.exit(nil)
	until(t, m, th.ID, func(v *View) bool { return !v.Thread.Live })
	got, err := m.Rewind(th.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\n" {
		t.Errorf("a.txt = %q", b)
	}
	if got.ResumeAt != "u-1" {
		t.Errorf("thread = %+v", got)
	}
}

// endSync is a ProjectSync that notes what a.txt held at each End.
type endSync struct {
	mu   sync.Mutex
	file string
	ends []string
}

func (s *endSync) Begin(context.Context, string) (string, error) { return "", nil }
func (s *endSync) Prepare(context.Context, string) (string, error) {
	return "", nil
}
func (s *endSync) End(context.Context, string) (string, error) {
	b, _ := os.ReadFile(s.file)
	s.mu.Lock()
	s.ends = append(s.ends, string(b))
	s.mu.Unlock()
	return "", nil
}

func TestTheOldProcessesPushNeverTakesARewindsPlace(t *testing.T) {
	m, _, _, th, dir := twoTurns(t)
	s := &endSync{file: filepath.Join(dir, "a.txt")}
	m.SetProjectSync(s)
	// The process is idle and live: the rewind stops it itself.
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Files: true, Conversation: true}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ends) == 0 {
		t.Fatal("the restored folder was never pushed")
	}
	for i, got := range s.ends {
		if got != "one\n" {
			t.Errorf("push %d saw a.txt = %q, before the restore", i, got)
		}
	}
}

func TestARewindsSyncTurnIsItsOwn(t *testing.T) {
	m, _, _, th, dir := twoTurns(t)
	stopped(t, m, th.ID)
	s := &endSync{file: filepath.Join(dir, "a.txt")}
	m.SetProjectSync(s)
	// A turn's registration is still held when the rewind comes, as when a
	// turn has just ended and its endTurn has not run yet.
	cur, err := m.store.GetAgentThread(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.beginTurn(cur); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Files: true}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	early := len(s.ends)
	s.mu.Unlock()
	if early != 0 {
		t.Errorf("%d pushes while the turn's registration was still held", early)
	}
	m.endTurn(th.ID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ends) == 0 {
		t.Fatal("nothing was pushed after the restore")
	}
	for i, got := range s.ends {
		if got != "one\n" {
			t.Errorf("push %d saw a.txt = %q, before the restore", i, got)
		}
	}
}

func TestASendThatCannotWaitOutTheOldProcessCanBeRetried(t *testing.T) {
	m, _, p, th, _ := twoTurns(t)
	m.stopWait = 200 * time.Millisecond
	p.stuck.Store(true)
	if err := m.Stop(th.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send(th.ID, "c9", "再来"); err == nil {
		t.Fatal("sent to a process that is being stopped")
	}
	p.stuck.Store(false)
	p.exit(nil)
	until(t, m, th.ID, func(v *View) bool { return !v.Thread.Live })
	if _, err := m.Send(th.ID, "c9", "再来"); err != nil {
		t.Fatalf("the retry was taken for a repeat: %v", err)
	}
	v := until(t, m, th.ID, func(*View) bool { return true })
	n := 0
	for _, e := range v.Events {
		if e.Kind == model.AgentEvUser && dataOf(t, e)["text"] == "再来" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d copies of the message", n)
	}
}

func rewindSeq(t *testing.T, m *Manager, id string) int64 {
	t.Helper()
	v := until(t, m, id, func(*View) bool { return true })
	for i := len(v.Events) - 1; i >= 0; i-- {
		if v.Events[i].Kind == model.AgentEvRewind {
			return v.Events[i].Seq
		}
	}
	t.Fatal("no rewind")
	return 0
}

func TestUndoARewindOfBoth(t *testing.T) {
	m, _, _, th, dir := twoTurns(t)
	stopped(t, m, th.ID)
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 0, Files: true, Conversation: true}); err != nil {
		t.Fatal(err)
	}
	hidden := 0
	list, _ := m.Checkpoints(th.ID)
	for _, c := range list {
		if c.Hidden {
			hidden++
		}
	}
	if hidden == 0 {
		t.Fatal("the rewind hid nothing")
	}
	seq := rewindSeq(t, m, th.ID)
	got, err := m.UndoRewind(th.ID, seq, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\ntwo\n" {
		t.Errorf("a.txt = %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); err != nil {
		t.Errorf("b.txt not back: %v", err)
	}
	if got.ProviderSession != sessionID || got.ResumeAt != "" || got.NextNote != "" {
		t.Errorf("thread = %+v", got)
	}
	list, _ = m.Checkpoints(th.ID)
	for _, c := range list {
		if c.Hidden {
			t.Errorf("checkpoint %d still hidden", c.CP)
		}
	}
	if _, err := m.UndoRewind(th.ID, seq, "u2"); err == nil {
		t.Error("undone twice")
	}
}

func TestNoUndoAfterTheConversationWentOn(t *testing.T) {
	m, l, _, th, _ := twoTurns(t)
	stopped(t, m, th.ID)
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Files: true}); err != nil {
		t.Fatal(err)
	}
	seq := rewindSeq(t, m, th.ID)
	if _, err := m.Send(th.ID, "c3", "接着"); err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	stopped(t, m, th.ID)
	if _, err := m.UndoRewind(th.ID, seq, "u1"); err == nil || !strings.Contains(err.Error(), "又聊过") {
		t.Fatalf("err = %v", err)
	}
}

func TestOnlyTheLatestRewindCanBeUndone(t *testing.T) {
	m, _, _, th, _ := twoTurns(t)
	stopped(t, m, th.ID)
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r1", CP: 1, Files: true}); err != nil {
		t.Fatal(err)
	}
	a := rewindSeq(t, m, th.ID)
	if _, err := m.Rewind(th.ID, RewindRequest{CommandID: "r2", CP: 1, Conversation: true}); err != nil {
		t.Fatal(err)
	}
	b := rewindSeq(t, m, th.ID)
	if _, err := m.UndoRewind(th.ID, a, "u1"); err == nil || !strings.Contains(err.Error(), "后面还有一次退回") {
		t.Fatalf("err = %v", err)
	}
	if _, err := m.UndoRewind(th.ID, b, "u2"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.UndoRewind(th.ID, a, "u3"); err != nil {
		t.Fatal(err)
	}
}
