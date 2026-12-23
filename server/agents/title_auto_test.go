package agents

import (
	"context"
	"testing"
	"time"
)

// waitTitle waits for conversation id's title to become want.
func waitTitle(t *testing.T, m *Manager, id, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		th, err := m.Thread(id)
		if err == nil && th.Title == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("title = %q (%v); want %q", th.Title, err, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNewConversationIsNamedByClaude(t *testing.T) {
	m, l, _ := newTestManager(t)
	asked := make(chan string, 1)
	m.titleFn = func(_ context.Context, text string) (string, error) {
		asked <- text
		return "对话自动起标题", nil
	}
	th := create(t, m, "帮我把项目里每个对话的名字都改成自动概括的标题，不要太长")
	l.proc().expectInit()
	if got := <-asked; got != "帮我把项目里每个对话的名字都改成自动概括的标题，不要太长" {
		t.Errorf("summed up %q", got)
	}
	waitTitle(t, m, th.ID, "对话自动起标题")
}

func TestOwnersNameIsKeptOverClaudes(t *testing.T) {
	m, l, _ := newTestManager(t)
	release := make(chan struct{})
	done := make(chan struct{})
	m.titleFn = func(context.Context, string) (string, error) {
		<-release
		defer close(done)
		return "Claude 起的名字", nil
	}
	th := create(t, m, "first")
	l.proc().expectInit()
	if _, err := m.Rename(th.ID, "我起的名字"); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	time.Sleep(50 * time.Millisecond)
	waitTitle(t, m, th.ID, "我起的名字")
}
