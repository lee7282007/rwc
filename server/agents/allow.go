package agents

import (
	"encoding/json"
	"log"
	"net/url"
	"strings"
)

// 本次对话都允许: an approval the owner gives once for the rest of a
// conversation, as Claude Code's own "Yes, and don't ask again". The node
// keeps the rule and answers the matching requests itself. Claude Code's
// updatedPermissions would not do: the ask rules rwc passes for each
// mode (askRules) outrank any allow rule, so it would keep asking.
//
// A rule is never wider than what the owner saw: a command with pipes,
// redirects or a chain in it is allowed only as written, and so is one that
// runs another program (sudo, sh -c, python).
//
// The rules are kept with this computer's AI settings (allowKey), so a node
// restart does not make the owner allow them again.

type allowRule struct {
	Tool   string   `json:"tool"`             // the tool, or "edit" for every file change
	Prefix []string `json:"prefix,omitempty"` // Bash: the command's first words
	Exact  string   `json:"exact,omitempty"`  // Bash: the whole command
	Host   string   `json:"host,omitempty"`   // WebFetch: the site
	Label  string   `json:"label"`            // what the owner reads
}

// allowKey is the agent setting a conversation's rules are kept under.
func allowKey(threadID string) string { return "allow:" + threadID }

// editTools change files; one rule covers them all, as acceptEdits does.
var editTools = map[string]bool{"Edit": true, "MultiEdit": true, "Write": true, "NotebookEdit": true}

// subcommandTools are commands whose second word says what they do:
// git status and git push are not the same thing to allow.
var subcommandTools = map[string]bool{
	"git": true, "npm": true, "pnpm": true, "yarn": true, "npx": true, "go": true,
	"cargo": true, "flutter": true, "dart": true, "docker": true, "kubectl": true,
	"brew": true, "pip": true, "pip3": true, "make": true, "gh": true, "swift": true,
	"xcodebuild": true, "gradle": true, "./gradlew": true, "pod": true, "launchctl": true,
}

// exactTools run whatever they are given, or do harm with any arguments:
// allowed only as written.
var exactTools = map[string]bool{
	"sudo": true, "su": true, "sh": true, "bash": true, "zsh": true, "fish": true,
	"python": true, "python3": true, "node": true, "ruby": true, "perl": true,
	"osascript": true, "eval": true, "exec": true, "xargs": true, "env": true,
	"ssh": true, "scp": true, "rm": true, "rmdir": true, "mv": true, "dd": true,
	"chmod": true, "chown": true, "kill": true, "killall": true, "pkill": true,
	"curl": true, "wget": true, "powershell": true, "pwsh": true, "cmd": true,
	"find": true, "shutdown": true, "reboot": true, "diskutil": true, "defaults": true,
}

// shellMarks make a command more than one program, or send its output
// somewhere.
var shellMarks = []string{"&&", "||", ";", "|", "&", "`", "$(", ">", "<", "\n", "\r"}

// ruleFor is the rule 本次对话都允许 would add for this request, or nil
// when it is not offered (questions, plans, input too long to keep).
func ruleFor(tool string, input json.RawMessage) *allowRule {
	switch tool {
	case "AskUserQuestion", "ExitPlanMode", "":
		return nil
	}
	if editTools[tool] {
		return &allowRule{Tool: "edit", Label: "本次对话里改文件都允许"}
	}
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	switch tool {
	case "Bash":
		cmd, _ := in["command"].(string)
		cmd = strings.TrimSpace(cmd)
		if cmd == "" {
			return nil
		}
		words := strings.Fields(cmd)
		if !simpleCommand(cmd) || exactTools[words[0]] || strings.Contains(words[0], "=") {
			return &allowRule{Tool: "Bash", Exact: cmd, Label: "本次对话里这条命令再运行都允许"}
		}
		prefix := words[:1]
		if subcommandTools[words[0]] && len(words) > 1 && !strings.HasPrefix(words[1], "-") {
			prefix = words[:2]
		}
		p := strings.Join(prefix, " ")
		return &allowRule{Tool: "Bash", Prefix: append([]string(nil), prefix...), Label: "本次对话里 " + p + " 命令都允许"}
	case "WebFetch":
		raw, _ := in["url"].(string)
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return nil
		}
		return &allowRule{Tool: "WebFetch", Host: u.Hostname(), Label: "本次对话里打开 " + u.Hostname() + " 都允许"}
	}
	return &allowRule{Tool: tool, Label: "本次对话里这个工具都允许"}
}

func simpleCommand(cmd string) bool {
	for _, m := range shellMarks {
		if strings.Contains(cmd, m) {
			return false
		}
	}
	return true
}

// covers reports whether the rule allows this request.
func (a *allowRule) covers(tool string, input json.RawMessage) bool {
	if a.Tool == "edit" {
		return editTools[tool]
	}
	if a.Tool != tool {
		return false
	}
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	switch tool {
	case "Bash":
		cmd, _ := in["command"].(string)
		cmd = strings.TrimSpace(cmd)
		if a.Exact != "" {
			return cmd == a.Exact
		}
		if !simpleCommand(cmd) {
			return false
		}
		words := strings.Fields(cmd)
		if len(words) < len(a.Prefix) || exactTools[words[0]] {
			return false
		}
		for i, w := range a.Prefix {
			if words[i] != w {
				return false
			}
		}
		return true
	case "WebFetch":
		raw, _ := in["url"].(string)
		u, err := url.Parse(raw)
		return err == nil && u.Hostname() == a.Host
	}
	return true
}

// allowedHere reports whether the owner already allowed this request for
// the rest of the conversation.
func (m *Manager) allowedHere(threadID, tool string, input json.RawMessage) bool {
	for _, r := range m.allowRules(threadID) {
		if r.covers(tool, input) {
			return true
		}
	}
	return false
}

// allowRules are the conversation's rules, read from the store the first
// time they are asked for.
func (m *Manager) allowRules(threadID string) []*allowRule {
	m.mu.Lock()
	rules, ok := m.allow[threadID]
	m.mu.Unlock()
	if ok {
		return rules
	}
	var stored []*allowRule
	if raw, err := m.store.AgentSetting(allowKey(threadID)); err != nil {
		log.Printf("agents: reading 本次对话都允许 rules of %s: %v", threadID, err)
	} else if raw != "" {
		if err := json.Unmarshal([]byte(raw), &stored); err != nil {
			log.Printf("agents: 本次对话都允许 rules of %s: %v", threadID, err)
			stored = nil
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if rules, ok := m.allow[threadID]; ok { // read meanwhile
		return rules
	}
	if stored == nil {
		stored = []*allowRule{}
	}
	m.allow[threadID] = stored
	return stored
}

// addAllow adds a rule and keeps the conversation's rules in the store.
func (m *Manager) addAllow(threadID string, r *allowRule) {
	m.allowRules(threadID) // the stored ones first, so none is lost
	m.mu.Lock()
	rules := append(append([]*allowRule(nil), m.allow[threadID]...), r)
	m.allow[threadID] = rules
	raw, _ := json.Marshal(rules)
	m.mu.Unlock()
	if err := m.store.SetAgentSetting(allowKey(threadID), string(raw)); err != nil {
		log.Printf("agents: keeping 本次对话都允许 rules of %s: %v", threadID, err)
	}
}
