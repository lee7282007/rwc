package agents

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/model"
)

// The fixtures in testdata/claude are Claude Code's own output, recorded
// from 2.1.283 with the arguments claudeArgs passes (haiku, 逐项批准), with
// hooks, the command list and the account removed. Record them again when
// Claude Code changes: run a short session of each kind through
// `claude -p --input-format stream-json --output-format stream-json
// --verbose --include-partial-messages --permission-prompt-tool stdio`
// and keep the lines it prints.

func fixtureLines(t *testing.T, name string) []string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "claude", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	var out []string
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) != "" {
			out = append(out, sc.Text())
		}
	}
	return out
}

// replay plays a fixture's first turn into a fresh conversation, answering
// approvals with allow, and returns the timeline once the turn is over.
func replay(t *testing.T, name string, allow bool) *View {
	t.Helper()
	m, l, _ := newTestManager(t)
	th := create(t, m, name)
	p := l.proc()
	p.expectInit()
	p.expectUser()
	for _, line := range fixtureLines(t, name) {
		var msg struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype string `json:"subtype"`
			} `json:"request"`
		}
		_ = json.Unmarshal([]byte(line), &msg)
		p.emit(line)
		if msg.Type == "control_request" && msg.Request.Subtype == "can_use_tool" {
			until(t, m, th.ID, func(v *View) bool { return len(v.Thread.Pending) == 1 })
			if _, err := m.Respond(th.ID, msg.RequestID, Decision{Allow: allow}); err != nil {
				t.Fatal(err)
			}
			answer := p.next()
			if answer["type"] != "control_response" {
				t.Fatalf("answered with %v", answer)
			}
		}
		if msg.Type == "result" {
			break
		}
	}
	return until(t, m, th.ID, func(v *View) bool { return v.Thread.Status == StatusIdle })
}

func eventsOf(v *View, kind string) []model.AgentEvent {
	var out []model.AgentEvent
	for _, e := range v.Events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func TestReplaySimpleTurn(t *testing.T) {
	v := replay(t, "simple", true)
	if got := kinds(v.Events); got != "user,session,thinking,assistant,turn_done" {
		t.Fatalf("timeline = %s", got)
	}
	if text := dataOf(t, eventsOf(v, model.AgentEvAssistant)[0])["text"]; text != "pong" {
		t.Fatalf("answer = %v", text)
	}
	if v.Thread.Model != "claude-haiku-4-5-20251001" || v.Thread.ProviderSession == "" || v.Thread.Mode != ModeDefault {
		t.Fatalf("thread = %+v", v.Thread)
	}
}

func TestReplayApprovedCommand(t *testing.T) {
	v := replay(t, "tool_allow", true)
	if got := kinds(v.Events); got != "user,session,thinking,tool_call,approval,approval_done,tool_result,thinking,assistant,turn_done" {
		t.Fatalf("timeline = %s", got)
	}
	call := eventsOf(v, model.AgentEvToolCall)[0]
	res := eventsOf(v, model.AgentEvToolResult)[0]
	if call.ItemID == "" || call.ItemID != res.ItemID {
		t.Fatalf("result %q does not fold into call %q", res.ItemID, call.ItemID)
	}
	if summary := dataOf(t, call)["summary"].(string); !strings.Contains(summary, "echo rwc-ok") {
		t.Fatalf("summary = %q", summary)
	}
	if out := dataOf(t, res)["output"].(string); !strings.Contains(out, "rwc-ok") {
		t.Fatalf("output = %q", out)
	}
}

func TestReplayRefusedWrite(t *testing.T) {
	v := replay(t, "tool_deny", false)
	if got := kinds(v.Events); !strings.HasPrefix(got, "user,session,thinking,tool_call,approval,approval_done,tool_result,") || !strings.HasSuffix(got, ",turn_done") {
		t.Fatalf("timeline = %s", got)
	}
	res := dataOf(t, eventsOf(v, model.AgentEvToolResult)[0])
	if res["is_error"] != true {
		t.Fatalf("a refused tool's result is not an error: %v", res)
	}
	if done := dataOf(t, eventsOf(v, model.AgentEvApprovalDone)[0]); done["decision"] != "deny" {
		t.Fatalf("approval_done = %v", done)
	}
}

func TestReplayResumeRemembers(t *testing.T) {
	v := replay(t, "resume", true)
	texts := eventsOf(v, model.AgentEvAssistant)
	if len(texts) == 0 || !strings.Contains(strings.ToLower(dataOf(t, texts[len(texts)-1])["text"].(string)), "pong") {
		t.Fatalf("resumed answer = %s", kinds(v.Events))
	}
}

func TestReplayInterruptEndsTheTurn(t *testing.T) {
	v := replay(t, "interrupt", true)
	done := eventsOf(v, model.AgentEvTurnDone)
	if len(done) != 1 {
		t.Fatalf("timeline = %s", kinds(v.Events))
	}
	// The note Claude adds for an interrupted request is not a tool result.
	if len(eventsOf(v, model.AgentEvToolResult)) != 0 {
		t.Fatalf("interrupt became a tool result: %s", kinds(v.Events))
	}
}
