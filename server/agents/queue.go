package agents

import (
	"errors"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// A message whose project another host is changing now is not refused: it
// goes on the timeline at once, marked 排队中, and starts when the project
// is free, after the ones queued before it (the owner, 2026-12-01: 「多个
// 对话提交的时候不要让我在输入框等着，要都能提交上去，只是按照顺序执行」).

type queuedMsg struct {
	msg      userMsg
	infos    []FileInfo
	pictures []any
	paths    []string
}

// queueRetry is how often a queued conversation tries its project again.
var queueRetry = 10 * time.Second

// isBusy: the project is being changed by another host (projsync.BusyError).
func isBusy(err error) bool {
	var b interface{ Busy() bool }
	return errors.As(err, &b) && b.Busy()
}

func (m *Manager) hasQueue(id string) bool {
	m.queueMu.Lock()
	defer m.queueMu.Unlock()
	return len(m.queued[id]) > 0
}

// queueMsg stores msg on the timeline as queued and keeps it to start once
// the project is free; why is the busy error, for the first one. The caller
// holds the thread's lock.
func (m *Manager) queueMsg(id string, msg userMsg, why string) (*model.AgentThread, error) {
	infos, pictures, paths, err := m.keepFiles(id, msg.files)
	if err != nil {
		return nil, err
	}
	m.queueMu.Lock()
	if m.queued == nil {
		m.queued = map[string][]queuedMsg{}
	}
	first := len(m.queued[id]) == 0
	m.queued[id] = append(m.queued[id], queuedMsg{msg: msg, infos: infos, pictures: pictures, paths: paths})
	m.queueMu.Unlock()
	t, err := m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
		data := map[string]any{"text": msg.text, "queued": true}
		if msg.hidden {
			data["hidden"] = true
		}
		if len(infos) > 0 {
			data["files"] = infos
		}
		evs := []model.AgentEvent{ev(model.AgentEvUser, "", data)}
		if first {
			t.Status = StatusQueued
			t.Error = ""
			who := strings.TrimSuffix(why, "：等它这一轮做完再来")
			evs = append(evs, ev(model.AgentEvNotice, "", map[string]any{
				"text": "排队中：" + who + "。它这一轮做完，这条就会开始。",
			}))
		}
		return evs
	})
	if first {
		go m.drainQueue(id)
	}
	return t, err
}

// drainQueue tries id's project every queueRetry; once it is free it starts
// the turn with the queued messages, in order.
func (m *Manager) drainQueue(id string) {
	for {
		time.Sleep(queueRetry)
		m.mu.Lock()
		closed := m.closed
		m.mu.Unlock()
		if closed {
			return
		}
		if done := m.tryQueue(id); done {
			return
		}
	}
}

// tryQueue is one try; true when the queue is over (started, or given up).
func (m *Manager) tryQueue(id string) bool {
	l := m.lock(id)
	l.Lock()
	defer l.Unlock()
	t, err := m.store.GetAgentThread(id)
	if err != nil || t.Archived {
		m.dropQueue(id)
		return true
	}
	if err := m.beginTurn(t); err != nil {
		if isBusy(err) {
			return false
		}
		msg := err.Error()
		_, _ = m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
			t.Status = StatusError
			t.Error = msg
			return []model.AgentEvent{ev(model.AgentEvError, "", map[string]any{"text": "没能开始这一轮：" + msg})}
		})
		m.dropQueue(id)
		return true
	}
	for _, q := range m.dropQueue(id) {
		if _, err := m.deliverLocked(id, t, q.msg, &q); err != nil {
			return true // deliverLocked said why on the timeline
		}
	}
	return true
}

func (m *Manager) dropQueue(id string) []queuedMsg {
	m.queueMu.Lock()
	defer m.queueMu.Unlock()
	q := m.queued[id]
	delete(m.queued, id)
	return q
}
