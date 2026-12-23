package agents

import (
	"os"

	"github.com/lee7282007/rwc/server/model"
)

// What the 主节点's copy of every conversation is made from (api/convstore):
// each host pushes its conversations there, so they stay in the lists, and
// can go on elsewhere, while the host is away.

// EventsAfter returns up to limit entries of thread id after seq after.
func (m *Manager) EventsAfter(id string, after int64, limit int) ([]model.AgentEvent, error) {
	return m.store.AgentEvents(id, after, limit)
}

// SessionStat is the size and change time (Unix ms) of thread id's Claude
// Code session file; ok is false when it has none yet.
func (m *Manager) SessionStat(id string) (size, mtime int64, ok bool) {
	t, err := m.store.GetAgentThread(id)
	if err != nil || t.ProviderSession == "" {
		return 0, 0, false
	}
	_, info, err := m.sessionFile(t.ProviderSession)
	if err != nil || info == nil {
		return 0, 0, false
	}
	return info.Size(), info.ModTime().UnixMilli(), true
}

// SessionData is thread id's Claude Code session file.
func (m *Manager) SessionData(id string) ([]byte, error) {
	t, err := m.store.GetAgentThread(id)
	if err != nil {
		return nil, err
	}
	if t.ProviderSession == "" {
		return nil, os.ErrNotExist
	}
	path, _, err := m.sessionFile(t.ProviderSession)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}
