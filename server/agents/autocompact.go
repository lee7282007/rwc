package agents

import (
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Two ways rwc keeps a conversation going for less of the plan's quota,
// both modelled on what Claude Code itself does (its idleCompaction setting,
// version 2.1.3xx):
//
//   - Idle compaction. Claude reads a conversation's context from the prompt
//     cache for a tenth of the price, but only while the cache lives — an
//     hour for these conversations (their usage is all ephemeral_1h). A long
//     conversation left idle for most of that hour is compacted before the
//     cache expires: the summary is written from cached tokens, and coming
//     back later reads the summary instead of the whole history uncached.
//     Claude Code does it at 90% of the hour for contexts of 200k tokens and
//     up, and not when the quota is nearly gone; so does this.
//
//   - Moving on before the quota runs out. Once a turn ends with this host's
//     quota 90% used, the conversation is compacted here (cheap, while it is
//     cached here and the quota still allows it) and moved to the host with
//     the most quota left, its whole history with it. Waiting for the quota
//     to run out leaves nothing to compact with, so the next host would read
//     the whole history uncached.

var (
	// idleCompactAfter is how long a conversation sits idle before it is
	// compacted: 90% of the one-hour cache, as Claude Code does.
	idleCompactAfter = 54 * time.Minute
	// idleCompactLate is when it is too late: the cache has expired, and
	// compacting would read everything at the full price.
	idleCompactLate = 59 * time.Minute
	// idleCompactMinTokens is the context worth compacting while idle.
	idleCompactMinTokens = 200_000

	// quotaLowLeft is the share of the quota left at which a conversation
	// moves on: 10%, i.e. 90% used.
	quotaLowLeft = 0.10
	// moveMinLeft is how much a host must have left to be worth moving to.
	moveMinLeft = 0.25
	// quotaFresh is how recent a quota reading must be to act on.
	quotaFresh = 15 * time.Minute
	// lowRetry spaces out tries to move a conversation when no host had
	// enough quota to take it.
	lowRetry = 30 * time.Minute
)

// turnEnd is what idle compaction knows about a conversation's last turn.
type turnEnd struct {
	at        time.Time
	tokens    int  // the context Claude read for its last reply
	compacted bool // idle compaction already ran (or was tried) since
}

type idleState struct {
	mu      sync.Mutex
	ends    map[string]*turnEnd
	lowTry  map[string]time.Time // last try to move on a low quota
	running map[string]bool      // idle compactions under way
}

func (m *Manager) idle() *idleState {
	m.idleOnce.Do(func() {
		m.idleSt = &idleState{
			ends:    map[string]*turnEnd{},
			lowTry:  map[string]time.Time{},
			running: map[string]bool{},
		}
	})
	return m.idleSt
}

// contextTokensOf is the context an assistant message's request read: its
// input, cache writes and cache reads together. 0 when it says nothing.
func contextTokensOf(message json.RawMessage) int {
	var u struct {
		Usage struct {
			Input       int `json:"input_tokens"`
			CacheCreate int `json:"cache_creation_input_tokens"`
			CacheRead   int `json:"cache_read_input_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(message, &u) != nil {
		return 0
	}
	return u.Usage.Input + u.Usage.CacheCreate + u.Usage.CacheRead
}

// compactedTokens is the context left after a compaction, from its
// compact_metadata; 1 when it does not say, which is small at any rate and,
// unlike 0, replaces the size counted before.
func compactedTokens(meta json.RawMessage) int {
	var m struct {
		Post  int `json:"post_tokens"`
		PostC int `json:"postTokens"`
	}
	_ = json.Unmarshal(meta, &m)
	return max(m.Post, m.PostC, 1)
}

// noteTurnEnd records that conversation id finished a turn having read
// tokens of context (0: not known, keep the last count).
func (m *Manager) noteTurnEnd(id string, tokens int, now time.Time) {
	s := m.idle()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ends[id]
	if e == nil {
		e = &turnEnd{}
		s.ends[id] = e
	}
	e.at = now
	if tokens > 0 {
		e.tokens = tokens
	}
	e.compacted = false
}

// forgetTurnEnd drops a conversation that moved away or was deleted.
func (m *Manager) forgetTurnEnd(id string) {
	s := m.idle()
	s.mu.Lock()
	delete(s.ends, id)
	delete(s.lowTry, id)
	s.mu.Unlock()
}

// quotaLow reports whether this host's quota, as read recently, is nearly
// used up, and how much of it is used (0–100).
func (m *Manager) quotaLow(now time.Time) (bool, int) {
	q := m.Quota()
	if q == nil || now.Sub(q.SeenAt) > quotaFresh {
		return false, 0
	}
	return q.Left < quotaLowLeft, int((1 - q.Left) * 100)
}

// idleCompactDue lists the conversations to compact now while idle.
func (m *Manager) idleCompactDue(now time.Time) []string {
	if low, _ := m.quotaLow(now); low {
		return nil // as Claude Code: not when the quota is nearly gone
	}
	s := m.idle()
	s.mu.Lock()
	defer s.mu.Unlock()
	var due []string
	for id, e := range s.ends {
		idle := now.Sub(e.at)
		if e.compacted || s.running[id] || e.tokens < idleCompactMinTokens ||
			idle < idleCompactAfter || idle >= idleCompactLate {
			continue
		}
		e.compacted = true
		due = append(due, id)
	}
	return due
}

// idleCompact compacts each due conversation that is really idle.
func (m *Manager) idleCompact(now time.Time) {
	for _, id := range m.idleCompactDue(now) {
		t, err := m.store.GetAgentThread(id)
		if err != nil || t.Status != StatusIdle || t.ProviderSession == "" || t.Archived {
			continue
		}
		m.mu.Lock()
		moving := m.moving[id]
		m.mu.Unlock()
		if moving {
			continue
		}
		s := m.idle()
		s.mu.Lock()
		s.running[id] = true
		s.mu.Unlock()
		go func(id string) {
			defer func() {
				s.mu.Lock()
				delete(s.running, id)
				s.mu.Unlock()
			}()
			m.notice(id, "空闲快一小时了，趁缓存还在先压缩上下文，回来接着聊更省额度…")
			if !m.compactHere(id) {
				log.Printf("agents: idle compaction of %s did not finish", id)
			}
		}(id)
	}
}

// notice adds a line from rwc to conversation id.
func (m *Manager) notice(id, text string) {
	_, _ = m.apply(id, func(*model.AgentThread) []model.AgentEvent {
		return []model.AgentEvent{ev(model.AgentEvNotice, "", map[string]any{"text": text})}
	})
}

// moveIfLow moves conversation id on once its turn ended with this host's
// quota nearly used up. It is called after the turn's end is handled.
func (m *Manager) moveIfLow(id string) {
	now := time.Now()
	low, used := m.quotaLow(now)
	if !low {
		return
	}
	m.mu.Lock()
	mv := m.mover
	m.mu.Unlock()
	if mv == nil {
		return
	}
	s := m.idle()
	s.mu.Lock()
	if last, ok := s.lowTry[id]; ok && now.Sub(last) < lowRetry {
		s.mu.Unlock()
		return
	}
	s.lowTry[id] = now
	s.mu.Unlock()

	t, err := m.store.GetAgentThread(id)
	if err != nil || t.ProviderSession == "" || t.Status != StatusIdle || t.Archived {
		return
	}
	if r := m.run(id); r != nil {
		r.smu.Lock()
		busy := r.busy || len(r.inputs) > 0
		r.smu.Unlock()
		if busy {
			return // the owner already sent more; the next turn's end tries again
		}
	}
	m.moveWhy(id, "", &moveLow{used: used})
}

// moveLow is why a conversation moves when its quota is nearly used up.
type moveLow struct{ used int }

func (l moveLow) text() string {
	return fmt.Sprintf("这台的 Claude 限额已用了 %d%%，", l.used)
}
