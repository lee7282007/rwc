package agents

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

type heldErr struct{}

func (heldErr) Error() string {
	return "linux-desktop.pb 正在改项目 stock：等它这一轮做完再来"
}
func (heldErr) Busy() bool { return true }

// heldSync is a project another host holds until free is called.
type heldSync struct {
	mu   sync.Mutex
	held bool
}

func (s *heldSync) Begin(context.Context, string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held {
		return "", heldErr{}
	}
	return "", nil
}
func (s *heldSync) End(context.Context, string) (string, error)     { return "", nil }
func (s *heldSync) Prepare(context.Context, string) (string, error) { return "", nil }
func (s *heldSync) free() {
	s.mu.Lock()
	s.held = false
	s.mu.Unlock()
}

func TestMessagesWaitForAProjectAnotherHostIsChanging(t *testing.T) {
	old := queueRetry
	queueRetry = 20 * time.Millisecond
	t.Cleanup(func() { queueRetry = old })
	m, l, _ := newTestManager(t)
	s := &heldSync{held: true}
	m.SetProjectSync(s)

	th, err := m.Create(CreateRequest{CommandID: "c1", Cwd: t.TempDir(), Text: "第一条"})
	if err != nil {
		t.Fatalf("a busy project refused the message: %v", err)
	}
	if th.Status != StatusQueued {
		t.Fatalf("status %q, want queued", th.Status)
	}
	// A second one while it waits: taken too, behind the first.
	if _, err := m.Send(th.ID, "c2", "第二条"); err != nil {
		t.Fatalf("second message refused: %v", err)
	}
	v := until(t, m, th.ID, func(v *View) bool { return strings.Count(kinds(v.Events), "user") == 2 })
	for _, e := range v.Events {
		if e.Kind == "user" {
			if d := dataOf(t, e); d["queued"] != true {
				t.Fatalf("a waiting message is not marked: %v", d)
			}
		}
	}
	if !strings.Contains(string(v.Events[1].Data), "排队中") {
		t.Fatalf("no 排队中 notice: %s", kinds(v.Events))
	}
	time.Sleep(60 * time.Millisecond)
	if len(l.launches()) != 0 {
		t.Fatal("Claude Code started while the project was held")
	}

	// The other host is done: both go to Claude, in order, and no entry is
	// added twice.
	s.free()
	p := l.proc()
	p.expectInit()
	if got := p.expectUser(); !strings.Contains(got, "第一条") {
		t.Fatalf("first told %q", got)
	}
	if got := p.expectUser(); !strings.Contains(got, "第二条") {
		t.Fatalf("second told %q", got)
	}
	v = until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusRunning })
	if n := strings.Count(kinds(v.Events), "user"); n != 2 {
		t.Fatalf("%d user entries, want 2: %s", n, kinds(v.Events))
	}
}
