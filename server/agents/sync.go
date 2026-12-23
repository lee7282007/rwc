package agents

import (
	"context"
	"log"
	"path/filepath"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// ProjectSync borrows a project from the 主节点 around each turn in its
// folder and brings its memory there and back (package projsync): Begin
// before the turn, End after it. The project's files stay on the 主节点.
// Folders that are no project's are left alone.
type ProjectSync interface {
	// Begin readies dir; note is told in the conversation, an error refuses
	// the turn.
	Begin(ctx context.Context, dir string) (note string, err error)
	// End pushes the memory the turn wrote back.
	End(ctx context.Context, dir string) (note string, err error)
	// Prepare brings the memory ahead of a new conversation.
	Prepare(ctx context.Context, dir string) (note string, err error)
}

// syncTimeout bounds one memory pull or push over 主机互联.
const syncTimeout = 2 * time.Minute

// turns tracks which conversations are in a turn in which folder, so a
// folder is pulled before the first of them and pushed after the last.
type turns struct {
	mu     sync.Mutex
	thread map[string]string // thread → folder, while in a turn
	count  map[string]int    // folder → threads in a turn there
	dirs   map[string]*sync.Mutex
}

func (t *turns) dirLock(dir string) *sync.Mutex {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dirs == nil {
		t.dirs = map[string]*sync.Mutex{}
	}
	l := t.dirs[dir]
	if l == nil {
		l = &sync.Mutex{}
		t.dirs[dir] = l
	}
	return l
}

// ClaudeProjects is where Claude Code keeps each folder's transcripts and
// memory for the account it runs as.
func (m *Manager) ClaudeProjects() string { return m.claudeProjects }

// SetProjectSync turns on syncing project folders around each turn.
func (m *Manager) SetProjectSync(s ProjectSync) {
	m.mu.Lock()
	m.projSync = s
	m.mu.Unlock()
}

func (m *Manager) projectSync() ProjectSync {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.projSync
}

// beginTurn readies t's folder before a turn, unless t is already in one or
// another conversation's turn there already did.
func (m *Manager) beginTurn(t *model.AgentThread) error { return m.beginTurnAs(t, t.ID) }

// beginTurnAs is beginTurn under key, which names the registration: a
// turn's is the conversation's id; work that is no turn but must hold the
// folder (a rewind, and UndoRewind's put-back) uses a key of its own, so a
// turn ending at the same moment cannot push the folder back in the middle
// of it. The pull and the push happen only for the first and the last
// registration in a folder. Notices go to t.
func (m *Manager) beginTurnAs(t *model.AgentThread, key string) error {
	s := m.projectSync()
	if s == nil {
		return nil
	}
	dir := filepath.Clean(t.Cwd)
	l := m.turns.dirLock(dir)
	l.Lock()
	defer l.Unlock()
	m.turns.mu.Lock()
	_, in := m.turns.thread[key]
	first := m.turns.count[dir] == 0
	m.turns.mu.Unlock()
	if in {
		return nil
	}
	if first {
		ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
		note, err := s.Begin(ctx, dir)
		cancel()
		if err != nil {
			return err
		}
		if note != "" {
			_, _ = m.apply(t.ID, func(*model.AgentThread) []model.AgentEvent {
				return []model.AgentEvent{ev(model.AgentEvNotice, "", map[string]any{"text": note})}
			})
		}
	}
	m.turns.mu.Lock()
	if m.turns.thread == nil {
		m.turns.thread, m.turns.count = map[string]string{}, map[string]int{}
	}
	m.turns.thread[key] = dir
	m.turns.count[dir]++
	m.turns.mu.Unlock()
	return nil
}

// endTurn pushes the folder back once the last turn there is done.
func (m *Manager) endTurn(id string) { m.endTurnAs(id, id) }

// endTurnAs ends the registration key made, noting what it tells in id.
func (m *Manager) endTurnAs(id, key string) {
	s := m.projectSync()
	m.turns.mu.Lock()
	dir, in := m.turns.thread[key]
	delete(m.turns.thread, key)
	m.turns.mu.Unlock()
	if !in || s == nil {
		return
	}
	l := m.turns.dirLock(dir)
	l.Lock()
	defer l.Unlock()
	m.turns.mu.Lock()
	m.turns.count[dir]--
	last := m.turns.count[dir] <= 0
	if last {
		delete(m.turns.count, dir)
	}
	m.turns.mu.Unlock()
	if !last {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
	note, err := s.End(ctx, dir)
	cancel()
	var evs []model.AgentEvent
	if note != "" {
		evs = append(evs, ev(model.AgentEvNotice, "", map[string]any{"text": note}))
	}
	if err != nil {
		log.Printf("agents: syncing %s back: %v", dir, err)
		evs = append(evs, ev(model.AgentEvNotice, "", map[string]any{"text": err.Error()}))
	}
	if len(evs) > 0 {
		_, _ = m.apply(id, func(*model.AgentThread) []model.AgentEvent { return evs })
	}
}

// MemorySyncer is a ProjectSync that also pushes back the memory of a
// conversation rwc did not start (projsync.Node).
type MemorySyncer interface {
	SyncMemory(ctx context.Context, dir string) (note string, err error)
}

// SyncDirectSession keeps the memory of Claude Code opened on this computer
// outside rwc in step with the 项目名册, through its hooks
// (rwc-server claude hook): start brings the project's memory as the
// session opens; otherwise what the turn just wrote is pushed back. A folder
// rwc has a turn in now is left to that turn, which syncs it anyway.
func (m *Manager) SyncDirectSession(ctx context.Context, dir string, start bool) (string, error) {
	s := m.projectSync()
	if s == nil {
		return "", nil
	}
	dir = filepath.Clean(dir)
	l := m.turns.dirLock(dir)
	l.Lock()
	defer l.Unlock()
	if m.turnIn(dir) {
		return "", nil
	}
	if start {
		return s.Prepare(ctx, dir)
	}
	if ms, ok := s.(MemorySyncer); ok {
		return ms.SyncMemory(ctx, dir)
	}
	return "", nil
}

// turnIn reports whether a rwc conversation is in a turn in dir, the
// same folder reached through a symlink included.
func (m *Manager) turnIn(dir string) bool {
	real := dir
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		real = filepath.Clean(r)
	}
	m.turns.mu.Lock()
	defer m.turns.mu.Unlock()
	for d, n := range m.turns.count {
		if n <= 0 {
			continue
		}
		if d == dir || d == real {
			return true
		}
		if r, err := filepath.EvalSymlinks(d); err == nil && filepath.Clean(r) == real {
			return true
		}
	}
	return false
}

// PrepareProject pulls dir from the 主节点 before a conversation starts
// there. A folder some conversation is working in now is current already.
func (m *Manager) PrepareProject(ctx context.Context, dir string) (string, error) {
	s := m.projectSync()
	if s == nil {
		return "", nil
	}
	dir = filepath.Clean(dir)
	l := m.turns.dirLock(dir)
	l.Lock()
	defer l.Unlock()
	m.turns.mu.Lock()
	busy := m.turns.count[dir] > 0
	m.turns.mu.Unlock()
	if busy {
		return "", nil
	}
	return s.Prepare(ctx, dir)
}
