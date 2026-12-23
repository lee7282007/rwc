package dispatch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

// The assistant reads where each project's files are from the 项目名册,
// with this host's "~" spelled out, and is told not to go by recent folders.
func TestThePromptCarriesTheProjectRoster(t *testing.T) {
	home, _ := os.UserHomeDir()
	d := newTestDispatcher(t, &fakeLLM{}, newFakeAgents())
	d.opts.Projects = func() ([]sharedcfg.Project, error) {
		return []sharedcfg.Project{{
			Name: "rwc", Title: "任我存",
			Code:  []sharedcfg.CodeLocation{{Host: "alice@mac.pb", Path: "~/code/backup"}},
			Notes: map[string]string{"*": "用 git worktree"},
		}}, nil
	}
	p := d.systemPrompt()
	want := "- rwc（任我存）：项目文件在 mac.pb " + filepath.Join(home, "code/backup") + "。用 git worktree"
	if !strings.Contains(p, want) {
		t.Fatalf("roster missing %q in:\n%s", want, p)
	}
	if !strings.Contains(p, "只放项目记忆") {
		t.Fatal("no rule against going by a host's recent folders")
	}
}

func TestQuotaTextSaysWhenNotToSend(t *testing.T) {
	now := time.Now()
	later := now.Add(time.Hour)
	cases := []struct {
		q    *agents.Quota
		want string
	}{
		{&agents.Quota{Status: "rejected", ResetsAt: later, SeenAt: now}, "已经用完"},
		{&agents.Quota{FiveHour: &agents.QuotaWindow{Utilization: 0.95, ResetsAt: later}, SeenAt: now}, "快用完了"},
		{&agents.Quota{FiveHour: &agents.QuotaWindow{Utilization: 0.95, ResetsAt: now.Add(-time.Minute)}, SeenAt: now}, "5 小时内已用 0%"},
		{&agents.Quota{SevenDay: &agents.QuotaWindow{Utilization: 0.3, ResetsAt: later}, SeenAt: now}, "7 天内已用 30%"},
	}
	for _, c := range cases {
		if got := quotaText(c.q, "", now); !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.q, got, c.want)
		}
	}
	if got := quotaText(&agents.Quota{SevenDay: &agents.QuotaWindow{Utilization: 0.3, ResetsAt: later}, SeenAt: now}, "", now); strings.Contains(got, "不要派") {
		t.Errorf("plenty left, yet %q", got)
	}
}

// What the owner asks it to remember stays, in every prompt, until forgotten.
func TestRememberedRulesStayInThePrompt(t *testing.T) {
	d := newTestDispatcher(t, &fakeLLM{}, newFakeAgents())
	out, err := d.runTool(context.Background(), job{}, "remember", toolArgs{Text: "派任务前先查额度"})
	if err != nil || !strings.Contains(out, "#1") {
		t.Fatalf("remember: %q %v", out, err)
	}
	if !strings.Contains(d.systemPrompt(), "- #1 派任务前先查额度") {
		t.Fatal("not in the prompt")
	}
	if _, err := d.runTool(context.Background(), job{}, "forget", toolArgs{NoteID: 1}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(d.systemPrompt(), "派任务前先查额度") {
		t.Fatal("still in the prompt")
	}
	if _, err := d.runTool(context.Background(), job{}, "forget", toolArgs{NoteID: 1}); err == nil {
		t.Fatal("forgot it twice")
	}
}
