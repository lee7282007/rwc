package dispatch

import (
	"os"
	"sync"
)

// SettingsStore holds the saved settings in memory, so each model call
// reads them without touching the disk.
type SettingsStore struct {
	dir string
	mu  sync.Mutex
	cur Settings
}

func NewSettingsStore(dir string) *SettingsStore {
	return &SettingsStore{dir: dir, cur: LoadSettings(dir)}
}

func (s *SettingsStore) Get() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

func (s *SettingsStore) Update(c SettingsChange) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.cur.Apply(c)
	if err != nil {
		return s.cur, err
	}
	if err := SaveSettings(s.dir, next); err != nil {
		return s.cur, err
	}
	s.cur = next
	return next, nil
}

// Node is the assistant as the node runs it.
type Node struct {
	// Push tells the owner's phone when the app is closed.
	Push     *Pusher
	D        *Dispatcher
	Settings *SettingsStore
	Agents   *HTTPAgents
}

var (
	globalMu sync.Mutex
	global   *Node
)

func SetGlobal(n *Node) {
	globalMu.Lock()
	global = n
	globalMu.Unlock()
}

// Global is the node's assistant, or nil where it does not run.
func Global() *Node {
	globalMu.Lock()
	defer globalMu.Unlock()
	return global
}

func ensureDir(dir string) error { return os.MkdirAll(dir, 0o700) }
