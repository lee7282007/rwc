package model

import "time"

// The states of a memo item.
const (
	MemoTodo  = "todo"  // 待办
	MemoDoing = "doing" // 进行中: someone has taken it
	// MemoWaiting is 等你决定: the one on it asked the owner something and
	// waits; the owner's reply puts it back to doing.
	MemoWaiting = "waiting"
	MemoDone    = "done" // 已完成
)

// Memo is one item of the owner's 备忘录: something to do, written on the
// phone or by an AI tool (Claude Code, Codex) on one of the owner's computers,
// which can also take items, work on them and say what was done.
type Memo struct {
	ID     int64  `json:"id"`
	Text   string `json:"text"`
	Status string `json:"status"`
	// Assignee is who should do it, e.g. "Mac mini · Claude Code"; empty for
	// anyone, the owner included.
	Assignee string `json:"assignee,omitempty"`
	// CreatedBy is "我" for the owner, or the AI tool that wrote it.
	CreatedBy string `json:"created_by"`
	// ClaimedBy is who took it, while it is in progress or once done.
	ClaimedBy   string     `json:"claimed_by,omitempty"`
	OwnerUserID string     `json:"owner_user_id,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	DoneAt      *time.Time `json:"done_at,omitempty"`
	LogCount    int        `json:"log_count"`
	// Replied: while someone is on it, the owner wrote last — the one doing
	// it has a reply to read.
	Replied bool `json:"replied,omitempty"`
	// AcceptedAt is when the owner looked over a done item and put it away;
	// nil while it is open, or done and not looked over yet.
	AcceptedAt *time.Time `json:"accepted_at,omitempty"`
	// LastLog is the newest note, nil when there is none.
	LastLog *MemoLog `json:"last_log,omitempty"`
	// Logs, oldest first; filled in for a single memo, or when a list asks.
	Logs []MemoLog `json:"logs,omitempty"`
}

// MemoLog is a note on a memo: what was done, or how it is going.
type MemoLog struct {
	ID        int64     `json:"id"`
	MemoID    int64     `json:"memo_id"`
	Author    string    `json:"author"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

// MemoOwnerAuthor is how the owner appears as a memo's writer.
const MemoOwnerAuthor = "我"

// MemoWorker is an AI tool on one of the owner's computers, as last seen by
// the memo tools, e.g. "Windows · Claude Code".
type MemoWorker struct {
	Name     string    `json:"name"`
	LastSeen time.Time `json:"last_seen"`
}
