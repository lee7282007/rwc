package agents

import (
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// A conversation running when the node stopped — rwc being reinstalled
// or restarted, often by the conversation itself — loses whatever Claude
// said after that: Claude Code may well finish the turn, but only into its
// own transcript. When the node comes back it reads those transcripts and
// adds what the timeline is missing, so the answer is not lost.

// catchUpDelays are when, after the node starts, the interrupted
// conversations are checked: a Claude Code process the node lost may still
// be writing for a while.
var catchUpDelays = []time.Duration{0, time.Minute, 5 * time.Minute}

// interrupted lists the threads that were running when the node stopped,
// and those stopped in the last week, with the last entry each had then: a
// thread the node marked stopped at an earlier start may have been checked
// before Claude finished writing.
func interrupted(store Store) map[string]int64 {
	recent := time.Now().Add(-7 * 24 * time.Hour)
	ts, err := store.ListAgentThreads(500)
	if err != nil {
		log.Printf("agents: listing conversations to catch up: %v", err)
		return nil
	}
	out := map[string]int64{}
	for _, t := range ts {
		switch t.Status {
		case StatusStopped:
			if t.UpdatedAt.Before(recent) {
				continue
			}
			fallthrough
		case StatusStarting, StatusRunning, StatusWaiting:
			if t.Provider == ProviderClaude && t.ProviderSession != "" {
				out[t.ID] = t.LastSeq
			}
		}
	}
	return out
}

// catchUpLater checks the interrupted threads now and a few times after.
// A thread something else happened in since (the owner sent a message) is
// left alone from then on.
func (m *Manager) catchUpLater(threads map[string]int64) {
	if len(threads) == 0 {
		return
	}
	for _, d := range catchUpDelays {
		select {
		case <-m.stopReaper:
			return
		case <-time.After(d):
		}
		for id, seq := range threads {
			next, ok := m.catchUp(id, seq)
			if !ok {
				delete(threads, id)
				continue
			}
			threads[id] = next
		}
	}
}

// catchUp adds to thread id what Claude's transcript has after the last
// entry both share. seq is the thread's last entry when it was last looked
// at; false when the thread moved on without us and is left alone.
func (m *Manager) catchUp(id string, seq int64) (int64, bool) {
	m.mu.Lock()
	_, live := m.runs[id]
	m.mu.Unlock()
	if live {
		return 0, false
	}
	t, err := m.store.GetAgentThread(id)
	if err != nil || t.LastSeq != seq || t.ProviderSession == "" {
		return 0, false
	}
	path, info, err := m.sessionFile(t.ProviderSession)
	if err != nil {
		return seq, true
	}
	stored := map[string]bool{}
	var lastAt time.Time
	for after := int64(0); ; {
		evs, err := m.store.AgentEvents(id, after, 1000)
		if err != nil {
			return seq, true
		}
		for _, e := range evs {
			stored[eventKey(e)] = true
			after, lastAt = e.Seq, e.At
		}
		if len(evs) < 1000 {
			break
		}
	}
	// Not the thread's updated time: marking it stopped at the start moved
	// that past the transcript.
	if !info.ModTime().After(lastAt) {
		return seq, true // nothing written since the timeline's last entry
	}
	missing := missingEvents(readSessionEvents(path, info.Size()), stored)
	if len(missing) == 0 {
		return seq, true
	}
	last := ""
	for _, e := range missing {
		if e.Kind == model.AgentEvAssistant {
			last = textOf(e)
		}
	}
	notice := ev(model.AgentEvNotice, "", map[string]any{
		"text": "rwc 重启时这一轮还没做完。下面是 Claude 在那之后接着做的，从它自己的记录里补回。",
	})
	notice.At = missing[0].At
	got, err := m.apply(id, func(t *model.AgentThread) []model.AgentEvent {
		if last != "" {
			t.LastText = truncate(strings.TrimSpace(last), 200)
		}
		return append([]model.AgentEvent{notice}, missing...)
	})
	if err != nil {
		log.Printf("agents: catching up %s: %v", id, err)
		return seq, true
	}
	log.Printf("agents: caught up %s with %d entries from Claude's transcript", id, len(missing))
	return got.LastSeq, true
}

// missingEvents are the transcript's entries after the last one the
// timeline already has, less any it has too. With nothing shared there is
// no telling where the timeline stopped, and nothing is added.
func missingEvents(transcript []model.AgentEvent, stored map[string]bool) []model.AgentEvent {
	anchor := -1
	for i, e := range transcript {
		if k := eventKey(e); k != "" && stored[k] {
			anchor = i
		}
	}
	if anchor < 0 {
		return nil
	}
	var out []model.AgentEvent
	for _, e := range transcript[anchor+1:] {
		switch e.Kind {
		case model.AgentEvAssistant, model.AgentEvThinking, model.AgentEvToolCall,
			model.AgentEvToolResult, model.AgentEvError:
		default:
			continue // a prompt is only ever sent through rwc
		}
		// A thinking with its text withheld cannot be told apart from
		// another; it is left out.
		if k := eventKey(e); k == "" || stored[k] {
			continue
		}
		e.Seq = 0
		out = append(out, e)
	}
	return out
}

// eventKey says when a stored entry and a transcript entry are the same:
// tool calls and results by the tool's id, everything else by what it
// says, since a live message and its transcript record have different ids;
// empty for one that says nothing to go by.
func eventKey(e model.AgentEvent) string {
	switch e.Kind {
	case model.AgentEvToolCall, model.AgentEvToolResult:
		if e.ItemID != "" {
			return e.Kind + "\x00" + e.ItemID
		}
	}
	if t := textOf(e); t != "" {
		return e.Kind + "\x00" + strings.TrimSpace(t)
	}
	return ""
}

func textOf(e model.AgentEvent) string {
	var d struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(e.Data, &d)
	return d.Text
}
