package agents

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// quotaTurn plays a finished turn whose rate_limit_event says the five-hour
// window is used to util.
func quotaTurn(p *fakeProc, util float64) {
	p.emit(initLine())
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil,
		"message": map[string]any{"id": "msg_q", "role": "assistant",
			"content": []any{map[string]any{"type": "text", "text": "好了"}},
			"usage":   map[string]any{"input_tokens": 10, "cache_creation_input_tokens": 1000, "cache_read_input_tokens": 240000}}})
	reset := time.Now().Add(2 * time.Hour).Unix()
	p.emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{
		"status": "allowed_warning", "resetsAt": reset,
		"unifiedWindows": map[string]any{"five_hour": map[string]any{"utilization": util, "resetsAt": reset}}}})
	p.emit(resultLine())
}

// At 90% used, a finished turn moves on to a host with plenty left, before
// the quota runs out, telling it how much was used here.
func TestANearlySpentQuotaMovesTheConversationOn(t *testing.T) {
	m, l, projects := newHistoryManager(t)
	mv := &fakeMover{}
	m.SetMover(mv)
	cwd := t.TempDir()
	th, err := m.Create(CreateRequest{CommandID: "c1", Cwd: cwd, Text: "把菜单改好"})
	if err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, projects, cwd, sessionID, time.Now(), userRec("u1", "", cwd, "sdk-cli", "把菜单改好", nil))
	p := l.proc()
	p.expectInit()
	p.expectUser()
	quotaTurn(p, 0.93)

	v := until(t, m, th.ID, func(v *View) bool {
		for _, e := range v.Events {
			if strings.Contains(string(e.Data), "moved_to") {
				return true
			}
		}
		return false
	})
	got := mv.moves()
	if len(got) != 1 || got[0].MinLeft != moveMinLeft || got[0].Used != 93 || got[0].Host != "" {
		t.Fatalf("move %+v", got)
	}
	if !strings.Contains(string(got[0].Transcript), "把菜单改好") {
		t.Fatal("the history did not go with it")
	}
	said := ""
	for _, e := range v.Events {
		said += string(e.Data)
	}
	if !strings.Contains(said, "已用了 93%") {
		t.Fatalf("the owner is not told why: %s", said)
	}
	if q := m.Quota(); q == nil || q.Status == "rejected" {
		t.Fatalf("quota %+v: a warning is not a refusal", q)
	}
}

// With room left, a finished turn stays.
func TestAQuotaWithRoomLeftDoesNotMove(t *testing.T) {
	m, l, _ := newHistoryManager(t)
	mv := &fakeMover{}
	m.SetMover(mv)
	th := create(t, m, "hi")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	quotaTurn(p, 0.6)
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	time.Sleep(100 * time.Millisecond)
	if len(mv.moves()) != 0 {
		t.Fatal("moved with 40% of the quota left")
	}
}

func TestContextTokensOfAReply(t *testing.T) {
	msg, _ := json.Marshal(map[string]any{"usage": map[string]any{
		"input_tokens": 5, "cache_creation_input_tokens": 100, "cache_read_input_tokens": 200000}})
	if n := contextTokensOf(msg); n != 200105 {
		t.Fatalf("tokens %d", n)
	}
	if n := contextTokensOf(json.RawMessage(`{"content":[]}`)); n != 0 {
		t.Fatalf("no usage: %d", n)
	}
}

// Idle compaction picks a long conversation once, between 54 and 59
// minutes idle, and not when the quota is nearly gone.
func TestIdleCompactionTiming(t *testing.T) {
	m, _, _ := newHistoryManager(t)
	now := time.Now()
	m.noteTurnEnd("long", 250_000, now.Add(-55*time.Minute))
	m.noteTurnEnd("short", 50_000, now.Add(-55*time.Minute))
	m.noteTurnEnd("fresh", 250_000, now.Add(-10*time.Minute))
	m.noteTurnEnd("expired", 250_000, now.Add(-70*time.Minute))
	// A turn that said nothing of its usage keeps the count it had.
	m.noteTurnEnd("long", 0, now.Add(-55*time.Minute))

	if due := m.idleCompactDue(now); len(due) != 1 || due[0] != "long" {
		t.Fatalf("due %v", due)
	}
	if due := m.idleCompactDue(now); len(due) != 0 {
		t.Fatalf("compacted twice: %v", due)
	}
	// A new turn makes it eligible again once idle long enough.
	m.noteTurnEnd("long", 260_000, now.Add(-56*time.Minute))
	m.noteQuota(Quota{Status: "allowed_warning", SeenAt: now,
		FiveHour: &QuotaWindow{Utilization: 0.95, ResetsAt: now.Add(time.Hour)}})
	if due := m.idleCompactDue(now); len(due) != 0 {
		t.Fatalf("compacted with the quota nearly gone: %v", due)
	}
}

func TestCompactedTokens(t *testing.T) {
	if n := compactedTokens(json.RawMessage(`{"trigger":"manual","pre_tokens":250000,"post_tokens":15000}`)); n != 15000 {
		t.Fatalf("post %d", n)
	}
	if n := compactedTokens(nil); n != 1 {
		t.Fatalf("unknown %d", n)
	}
}
