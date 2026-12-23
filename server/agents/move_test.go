package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

type fakeMover struct {
	mu  sync.Mutex
	got []MoveRequest
	err error
}

func (f *fakeMover) Move(_ context.Context, req MoveRequest) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, req)
	if f.err != nil {
		return "", "", f.err
	}
	return "linux-desktop.pb", "t_there", nil
}

func (f *fakeMover) moves() []MoveRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]MoveRequest(nil), f.got...)
}

// limitTurn plays a turn the plan refuses, as Claude Code reports it.
func limitTurn(p *fakeProc) {
	p.emit(initLine())
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "is_api_error_message": true, "error": "rate_limit",
		"message": map[string]any{"id": "msg_e", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "You've hit your limit · resets 3pm"}}}})
	p.emit(map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": "You've hit your limit · resets 3pm",
		"api_error_status": 429, "session_id": sessionID, "queued_turn_count": 0})
}

func TestARunOutQuotaMovesTheConversationOn(t *testing.T) {
	m, l, projects := newHistoryManager(t)
	mv := &fakeMover{}
	m.SetMover(mv)
	s := &fakeSync{}
	m.SetProjectSync(s)
	cwd := t.TempDir()
	th, err := m.Create(CreateRequest{CommandID: "c1", Cwd: cwd, Text: "把菜单改好"})
	if err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, projects, cwd, sessionID, time.Now(), userRec("u1", "", cwd, "sdk-cli", "把菜单改好", nil))
	p := l.proc()
	p.expectInit()
	p.expectUser()
	limitTurn(p)

	v := until(t, m, th.ID, func(v *View) bool {
		for _, e := range v.Events {
			if strings.Contains(string(e.Data), "moved_to") {
				return true
			}
		}
		return false
	})
	got := mv.moves()
	if len(got) != 1 || got[0].Session != sessionID || got[0].Cwd != cwd || !strings.Contains(string(got[0].Transcript), "把菜单改好") {
		t.Fatalf("move %+v", got)
	}
	// The turn's changes went to the 主节点 before the conversation left.
	if s.seen() != "begin,end" {
		t.Fatalf("sync %q", s.seen())
	}
	last := dataOf(t, v.Events[len(v.Events)-1])
	if !strings.Contains(last["text"].(string), "已转到 linux-desktop.pb") {
		t.Fatalf("last note %v", last)
	}
	if q := m.Quota(); q == nil || q.Status != "rejected" || q.Left != 0 {
		t.Fatalf("quota %+v: other hosts would still pick this one", q)
	}
	v = until(t, m, th.ID, func(v *View) bool { return !v.Thread.Live && v.Thread.Archived })
	if !v.Thread.Archived {
		t.Fatal("the copy left behind is still in the lists")
	}
}

func TestAModelsOwnLimitDoesNotMoveTheConversation(t *testing.T) {
	m, l, _ := newHistoryManager(t)
	mv := &fakeMover{}
	m.SetMover(mv)
	th := create(t, m, "hi")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	const said = "Fable requires usage credits. Switch to another model to continue."
	p.emit(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "is_api_error_message": true, "error": "rate_limit",
		"message": map[string]any{"id": "msg_e", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": said}}}})
	p.emit(map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": said, "session_id": sessionID, "queued_turn_count": 0})
	v := until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	time.Sleep(100 * time.Millisecond)
	if len(mv.moves()) != 0 || m.Quota() != nil {
		t.Fatalf("a model's limit counted as the plan's: moves %v quota %+v", mv.moves(), m.Quota())
	}
	if !strings.Contains(kinds(v.Events), "error") {
		t.Fatal("the owner is not told")
	}
}

func TestASlowTurnIsNotMoved(t *testing.T) {
	m, l, _ := newHistoryManager(t)
	mv := &fakeMover{}
	m.SetMover(mv)
	th := create(t, m, "hi")
	p := l.proc()
	p.expectInit()
	p.expectUser()
	p.emit(initLine())
	p.emit(resultLine())
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
	time.Sleep(100 * time.Millisecond)
	if len(mv.moves()) != 0 {
		t.Fatal("a finished turn was moved")
	}
}

func TestAMovedConversationCarriesOnHere(t *testing.T) {
	m, l, projects := newHistoryManager(t)
	cwd := t.TempDir()
	old := "/Volumes/DataDrive/rwc/projects/zhongcan"
	src := writeTranscript(t, t.TempDir(), old, sessionID, time.Now(),
		userRec("u1", "", old, "sdk-cli", "把菜单改好", nil),
		asstRec("a1", "u1", text("改了一半")))
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	req := TakeoverRequest{CommandID: "move:t1:" + sessionID, Cwd: cwd, Session: sessionID, Transcript: string(data),
		From: "home-mac-mini.pb", FromCwd: old, Mode: ModeAcceptEdits, Title: "改菜单"}
	th, err := m.Takeover(req)
	if err != nil {
		t.Fatal(err)
	}
	if th.ProviderSession != sessionID || th.Mode != ModeAcceptEdits || th.Title != "改菜单" {
		t.Fatalf("thread %+v", th)
	}
	placed, err := os.ReadFile(filepath.Join(projects, sharedcfg.ProjectKey(cwd), sessionID+".jsonl"))
	if err != nil {
		t.Fatal("the session is not where Claude Code looks for it")
	}
	if strings.Contains(string(placed), old) || !strings.Contains(string(placed), cwd) {
		t.Fatalf("the folder it records was not changed: %s", placed)
	}
	p := l.proc()
	args := strings.Join(l.launches()[0].Args, " ")
	if !strings.Contains(args, "--resume "+sessionID) {
		t.Fatalf("args %q do not resume the session", args)
	}
	p.expectInit()
	if got := p.expectUser(); !strings.Contains(got, "限额用完") || !strings.Contains(got, cwd) {
		t.Fatalf("told %q", got)
	}
	v := until(t, m, th.ID, func(v *View) bool { return has(v.Events, "user") })
	if k := kinds(v.Events); !strings.HasPrefix(k, "notice,user,assistant,notice,user") {
		t.Fatalf("timeline %s", k)
	}
	// The note it goes on with is for Claude, not shown to the owner.
	last := v.Events[len(v.Events)-1]
	if d := dataOf(t, last); last.Kind != "user" || d["hidden"] != true {
		t.Fatalf("go-on note %s %v is not hidden", last.Kind, d)
	}
	if !isGoOn(goOn("a.pb", "", cwd, true, 0)) || isGoOn("把菜单改好") {
		t.Fatal("isGoOn misreads")
	}
	if n := goOn("a.pb", "", cwd, true, 0); strings.Contains(n, "限额") {
		t.Fatalf("a move by hand blames the quota: %q", n)
	}
	if again, err := m.Takeover(req); err != nil || again.ID != th.ID {
		t.Fatalf("the same move started twice: %v", err)
	}
}

func TestALongMovedConversationIsCompactedBeforeItGoesOn(t *testing.T) {
	m, l, _ := newHistoryManager(t)
	defer func(n int) { compactMovedOver = n }(compactMovedOver)
	compactMovedOver = 10
	cwd := t.TempDir()
	src := writeTranscript(t, t.TempDir(), cwd, sessionID, time.Now(),
		userRec("u1", "", cwd, "sdk-cli", "把菜单改好", nil),
		asstRec("a1", "u1", text("改了一半")))
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	th, err := m.Takeover(TakeoverRequest{CommandID: "move:t2:" + sessionID, Cwd: cwd, Session: sessionID,
		Transcript: string(data), From: "linux-desktop.pb", Title: "改菜单"})
	if err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	if got := p.expectUser(); got != "/compact" {
		t.Fatalf("first told %q, want /compact", got)
	}
	if got := p.expectUser(); !strings.Contains(got, "限额用完") {
		t.Fatalf("then told %q, want the go-on note", got)
	}
	v := until(t, m, th.ID, func(v *View) bool { return strings.Count(kinds(v.Events), "user") >= 3 })
	var said []string
	for _, e := range v.Events {
		if e.Kind == "notice" {
			said = append(said, fmt.Sprint(dataOf(t, e)["text"]))
		}
		if e.Kind == "user" && dataOf(t, e)["text"] == "/compact" && dataOf(t, e)["hidden"] != true {
			t.Fatal("the /compact is shown to the owner")
		}
	}
	if !strings.Contains(strings.Join(said, "|"), "先压缩") {
		t.Fatalf("the owner is not told it compacts first: %v", said)
	}
}

// compactBoundary is the line Claude Code writes where it compacted.
func compactBoundary(cwd string) map[string]any {
	return map[string]any{"type": "system", "subtype": "compact_boundary", "uuid": "cb1", "parentUuid": nil, "cwd": cwd,
		"content": "Conversation compacted", "timestamp": time.Now().UTC().Format(time.RFC3339Nano)}
}

func appendRecs(t *testing.T, path string, recs ...map[string]any) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, r := range recs {
		r["sessionId"] = sessionID
		line, _ := json.Marshal(r)
		_, _ = f.Write(append(line, '\n'))
	}
}

func TestOnlyWhatCameAfterTheLastCompactCounts(t *testing.T) {
	long := strings.Repeat("x", 500)
	tr := []byte(`{"type":"user","text":"` + long + `"}` + "\n" +
		`{"type":"system","subtype":"compact_boundary"}` + "\n" + `{"type":"user","text":"hi"}` + "\n")
	if n := contextBytes(tr); n >= 100 {
		t.Fatalf("after a compact %d bytes count", n)
	}
	if n := contextBytes([]byte(long)); n != len(long) {
		t.Fatalf("never compacted: %d bytes count, want %d", n, len(long))
	}
}

// Moved by hand, a long conversation is compacted on the host it leaves,
// where Claude has it cached, and only then handed over.
func TestAPickedMoveOfALongConversationIsCompactedHereFirst(t *testing.T) {
	m, l, projects := newHistoryManager(t)
	defer func(n int) { compactMovedOver = n }(compactMovedOver)
	compactMovedOver = 10
	defer func(d time.Duration) { compactPoll = d }(compactPoll)
	compactPoll = 10 * time.Millisecond
	mv := &fakeMover{}
	m.SetMover(mv)
	cwd := t.TempDir()
	th, err := m.Create(CreateRequest{CommandID: "c1", Cwd: cwd, Text: "把菜单改好"})
	if err != nil {
		t.Fatal(err)
	}
	path := writeTranscript(t, projects, cwd, sessionID, time.Now(), userRec("u1", "", cwd, "sdk-cli", "把菜单改好", nil))
	p := l.proc()
	p.expectInit()
	p.expectUser()
	okTurn(p)
	until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })

	if err := m.MoveTo(th.ID, "linux-desktop.pb"); err != nil {
		t.Fatal(err)
	}
	if got := p.expectUser(); got != "/compact" {
		t.Fatalf("told %q, want /compact", got)
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(mv.moves()); n != 0 {
		t.Fatal("handed over before the compact was done")
	}
	appendRecs(t, path, compactBoundary(cwd))
	okTurn(p)
	v := until(t, m, th.ID, func(v *View) bool {
		return slices.ContainsFunc(v.Events, func(e model.AgentEvent) bool { return strings.Contains(string(e.Data), "moved_to") })
	})
	got := mv.moves()
	if len(got) != 1 || !strings.Contains(string(got[0].Transcript), "compact_boundary") {
		t.Fatalf("handed over without the compact: %+v", got)
	}
	var said []string
	for _, e := range v.Events {
		if e.Kind == "notice" {
			said = append(said, fmt.Sprint(dataOf(t, e)["text"]))
		}
		if e.Kind == "user" && dataOf(t, e)["text"] == "/compact" && dataOf(t, e)["hidden"] != true {
			t.Fatal("the /compact is shown to the owner")
		}
	}
	if !strings.Contains(strings.Join(said, "|"), "先在这台压缩") {
		t.Fatalf("the owner is not told it compacts here first: %v", said)
	}
}

// A conversation compacted before it left is not compacted again here.
func TestAConversationCompactedThereIsNotCompactedAgain(t *testing.T) {
	m, l, _ := newHistoryManager(t)
	defer func(n int) { compactMovedOver = n }(compactMovedOver)
	cwd := t.TempDir()
	src := writeTranscript(t, t.TempDir(), cwd, sessionID, time.Now(),
		userRec("u1", "", cwd, "sdk-cli", strings.Repeat("很长的一段话", 200), nil),
		asstRec("a1", "u1", text("改了一半")),
		compactBoundary(cwd),
		userRec("u2", "cb1", cwd, "sdk-cli", "接着", nil))
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	compactMovedOver = contextBytes(data) + 1
	if compactMovedOver >= len(data) {
		t.Fatal("the test's transcript is not longer before its compact")
	}
	if _, err := m.Takeover(TakeoverRequest{CommandID: "move:t3:" + sessionID, Cwd: cwd, Session: sessionID,
		Transcript: string(data), From: "desktop-pc.pb", Title: "改菜单", Picked: true}); err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	if got := p.expectUser(); got == "/compact" {
		t.Fatal("compacted again")
	}
}
