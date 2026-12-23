package model

import (
	"encoding/json"
	"time"
)

// AgentThread is one conversation with an AI tool on this computer — Claude
// Code today, Codex next. It outlives the tool's process: when the process
// exits, the thread stays and the next message resumes it.
type AgentThread struct {
	ID       string `json:"id"`
	Provider string `json:"provider"` // "claude"
	// ProviderSession is the tool's own conversation id (Claude's session_id),
	// which a later process resumes with.
	ProviderSession string `json:"provider_session,omitempty"`
	Cwd             string `json:"cwd"`
	Title           string `json:"title"`
	// Status is starting, running, waiting (on the owner), idle, stopped or
	// error.
	Status string `json:"status"`
	Mode   string `json:"mode"`
	Model  string `json:"model,omitempty"`
	// Effort is how hard the model thinks (Claude Code's --effort: low,
	// medium, high, xhigh, max); "" is Claude Code's default.
	Effort   string `json:"effort,omitempty"`
	Origin   string `json:"origin"` // phone, desktop
	LastText string `json:"last_text,omitempty"`
	LastSeq  int64  `json:"last_seq"`
	// Pending are the questions and approvals the tool is waiting on.
	Pending []AgentPending `json:"pending"`
	// ResumeAt, when set, is the message of the tool's session the next
	// process resumes at (a rewind of the conversation): what came after it
	// is left out, in a session of its own.
	ResumeAt string `json:"resume_at,omitempty"`
	// NextNote goes ahead of the next message the tool gets, to tell it what
	// a rewind changed under it.
	NextNote  string    `json:"next_note,omitempty"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Archived conversations are left out of the lists until brought back;
	// nothing of them is deleted.
	Archived bool `json:"archived,omitempty"`
	// Live is whether the tool's process is running now; not stored.
	Live bool `json:"live"`
}

// AgentPending is one request the tool is blocked on.
type AgentPending struct {
	RequestID string          `json:"request_id"`
	Kind      string          `json:"kind"` // tool, question
	Tool      string          `json:"tool"`
	Summary   string          `json:"summary"`
	Input     json.RawMessage `json:"input,omitempty"`
	At        time.Time       `json:"at"`
	// Always says what 本次对话都允许 would allow from here on, as the
	// owner reads it ("本次对话里 git 命令都允许"); empty when it is not
	// offered.
	Always string `json:"always,omitempty"`
}

// AgentEvent is one entry in a thread's timeline. Seq counts up from 1 per
// thread with no gaps, so a client that has seen up to n asks for after=n.
type AgentEvent struct {
	Seq    int64           `json:"seq"`
	Kind   string          `json:"kind"`
	ItemID string          `json:"item_id,omitempty"`
	Data   json.RawMessage `json:"data"`
	At     time.Time       `json:"at"`
}

// Agent event kinds.
const (
	AgentEvUser         = "user"          // {text}
	AgentEvAssistant    = "assistant"     // {text}
	AgentEvThinking     = "thinking"      // {text} or {hidden: true}: the model's thinking before it answers
	AgentEvToolCall     = "tool_call"     // {tool, summary, input}
	AgentEvToolResult   = "tool_result"   // {is_error, output}
	AgentEvApproval     = "approval"      // AgentPending
	AgentEvApprovalDone = "approval_done" // {request_id, decision, message}
	AgentEvTurnDone     = "turn_done"     // {is_error, result, duration_ms, cost_usd}
	AgentEvSession      = "session"       // {session_id, model, mode, version}
	AgentEvNotice       = "notice"        // {text}
	AgentEvError        = "error"         // {text}
	AgentEvCheckpoint   = "checkpoint"    // {cp, commit, from, message_uuid, files, added, removed, skipped_large}
	AgentEvRewind       = "rewind"        // {to_cp, files, conversation, undo_cp, prev_session, prev_resume_at, hidden_from, hidden_to}
	AgentEvRewindUndone = "rewind_undone" // {seq}: the rewind at seq was undone
)
