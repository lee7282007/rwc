package agents

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSync records when folders are readied and pushed back.
type fakeSync struct {
	mu       sync.Mutex
	calls    []string
	beginErr error
}

func (s *fakeSync) add(c string) {
	s.mu.Lock()
	s.calls = append(s.calls, c)
	s.mu.Unlock()
}

func (s *fakeSync) seen() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.calls, ",")
}

func (s *fakeSync) Begin(context.Context, string) (string, error) {
	s.add("begin")
	if s.beginErr != nil {
		return "", s.beginErr
	}
	return "从主节点同步了 2 个文件", nil
}

func (s *fakeSync) End(context.Context, string) (string, error) {
	s.add("end")
	return "已推回主节点：1 个文件", nil
}

func (s *fakeSync) Prepare(context.Context, string) (string, error) {
	s.add("prepare")
	return "", nil
}

func waitCalls(t *testing.T, s *fakeSync, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for s.seen() != want {
		if time.Now().After(deadline) {
			t.Fatalf("calls %q, want %q", s.seen(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEachTurnPullsBeforeAndPushesAfter(t *testing.T) {
	m, l, _ := newTestManager(t)
	s := &fakeSync{}
	m.SetProjectSync(s)
	if !m.Host().ProjectSync {
		t.Fatal("the host does not say it syncs projects")
	}
	th := create(t, m, "first")
	if s.seen() != "begin" {
		t.Fatalf("Claude Code started before the pull: %q", s.seen())
	}
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	p.emit(resultLine())
	waitCalls(t, s, "begin,end")
	v := until(t, m, th.ID, func(v *View) bool { return strings.HasSuffix(kinds(v.Events), "turn_done,notice") })
	if got := kinds(v.Events); got != "notice,user,session,turn_done,notice" {
		t.Fatalf("timeline %s", got)
	}
	if dataOf(t, v.Events[0])["text"] != "从主节点同步了 2 个文件" || dataOf(t, v.Events[4])["text"] != "已推回主节点：1 个文件" {
		t.Fatal("the sync notes are not on the timeline")
	}

	// The next message is a new turn: pulled again.
	if _, err := m.Send(th.ID, "c2", "second"); err != nil {
		t.Fatal(err)
	}
	p.expectUser()
	waitCalls(t, s, "begin,end,begin")
	p.emit(resultLine())
	waitCalls(t, s, "begin,end,begin,end")
}

func TestAProjectAnotherHostHasRefusesTheTurn(t *testing.T) {
	m, _, _ := newTestManager(t)
	m.SetProjectSync(&fakeSync{beginErr: errors.New("linux-desktop.pb 正在改项目 stock：等它这一轮做完再来")})
	_, err := m.Create(CreateRequest{CommandID: "c", Cwd: t.TempDir(), Text: "hi"})
	if err == nil || !strings.Contains(err.Error(), "正在改项目") {
		t.Fatalf("err %v", err)
	}
	ts, _, _ := m.List()
	if len(ts) != 1 || ts[0].Status != StatusError || !strings.Contains(ts[0].Error, "正在改项目") {
		t.Fatalf("threads %+v", ts)
	}
}
