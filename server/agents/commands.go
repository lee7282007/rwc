package agents

import (
	"encoding/json"
	"strings"
)

// Command is one of Claude Code's slash commands (its own, the owner's
// skills, a plugin's), as the answer to initialize lists them. The phone
// offers them when the owner types / in the box.
type Command struct {
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	ArgumentHint string   `json:"argumentHint,omitempty"`
	Aliases      []string `json:"aliases,omitempty"`
	Builtin      bool     `json:"builtin,omitempty"`
}

// commandsFrom reads the commands out of a control_response's response;
// ok is false when it is not the answer to initialize.
func commandsFrom(resp json.RawMessage) ([]Command, bool) {
	var r struct {
		Response struct {
			Commands *[]Command `json:"commands"`
		} `json:"response"`
	}
	if json.Unmarshal(resp, &r) != nil || r.Response.Commands == nil {
		return nil, false
	}
	out := make([]Command, 0, len(*r.Response.Commands))
	for _, c := range *r.Response.Commands {
		// Claude Code's own internals start with __.
		if c.Name == "" || strings.HasPrefix(c.Name, "__") {
			continue
		}
		c.Description = truncate(c.Description, 300)
		out = append(out, c)
	}
	return out, true
}

func (m *Manager) setCommands(threadID string, cmds []Command) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commands[threadID] = cmds
	m.lastCommands = cmds
}

// Commands are the slash commands the conversation's Claude Code offers:
// what it listed when it last started, or, before it has, what Claude Code
// listed last on this computer (a project's own skills may differ).
func (m *Manager) Commands(id string) ([]Command, error) {
	if _, err := m.Thread(id); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.commands[id]; ok {
		return c, nil
	}
	if m.lastCommands != nil {
		return m.lastCommands, nil
	}
	return []Command{}, nil
}
