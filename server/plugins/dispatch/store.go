package dispatch

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/lee7282007/rwc/server/model"
	_ "modernc.org/sqlite"
)

// The assistant keeps its own small database next to the node's: the one
// long conversation with the owner, and the tasks it handed out.

// Message roles. user and assistant are what the owner sees; tool and
// event go to the model only; card shows a task in the conversation.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
	RoleEvent     = "event" // a task's progress, told to the model
	RoleCard      = "card"  // a task was started: shown as its card
)

// Msg is one entry of the conversation.
type Msg struct {
	Seq        int64      `json:"seq"`
	Role       string     `json:"role"`
	Text       string     `json:"text"`
	TaskID     int64      `json:"task_id,omitempty"`
	ToolCalls  []ToolCall `json:"-"`
	ToolCallID string     `json:"-"`
	CommandID  string     `json:"-"`
	Error      bool       `json:"error,omitempty"`
	At         time.Time  `json:"at"`
}

// Visible: what the phone shows.
func (m Msg) Visible() bool {
	switch m.Role {
	case RoleUser, RoleCard:
		return true
	case RoleAssistant:
		return m.Text != ""
	}
	return false
}

// Task is work handed to the AI on a host.
type Task struct {
	ID       int64                `json:"id"`
	NodeID   string               `json:"node_id"`
	Host     string               `json:"host"`
	ThreadID string               `json:"thread_id"`
	Agent    string               `json:"agent"`
	Cwd      string               `json:"cwd"`
	Title    string               `json:"title"`
	Status   string               `json:"status"` // the thread's: starting, running, waiting, idle, stopped, error
	LastText string               `json:"last_text,omitempty"`
	Pending  []model.AgentPending `json:"pending"`
	Error    string               `json:"error,omitempty"`
	// SeenSeq is the last thread event read; Announced maps each request
	// the owner was told about to the conversation entry that told them.
	SeenSeq   int64            `json:"-"`
	Announced map[string]int64 `json:"-"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
}

// Active: the AI is still working on it or waiting on the owner.
func (t *Task) Active() bool {
	switch t.Status {
	case "starting", "running", "waiting":
		return true
	}
	return len(t.Pending) > 0
}

type Store struct{ db *sql.DB }

func OpenStore(dir string) (*Store, error) {
	if err := ensureDir(dir); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "dispatch.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS messages (
			seq          INTEGER PRIMARY KEY AUTOINCREMENT,
			role         TEXT NOT NULL,
			text         TEXT NOT NULL DEFAULT '',
			task_id      INTEGER NOT NULL DEFAULT 0,
			tool_calls   TEXT NOT NULL DEFAULT '',
			tool_call_id TEXT NOT NULL DEFAULT '',
			command_id   TEXT NOT NULL DEFAULT '',
			error        INTEGER NOT NULL DEFAULT 0,
			at           INTEGER NOT NULL
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_messages_command ON messages(command_id) WHERE command_id != '';
		CREATE TABLE IF NOT EXISTS tasks (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			node_id    TEXT NOT NULL,
			host       TEXT NOT NULL,
			thread_id  TEXT NOT NULL,
			agent      TEXT NOT NULL,
			cwd        TEXT NOT NULL,
			title      TEXT NOT NULL DEFAULT '',
			status     TEXT NOT NULL,
			last_text  TEXT NOT NULL DEFAULT '',
			pending    TEXT NOT NULL DEFAULT '[]',
			error      TEXT NOT NULL DEFAULT '',
			seen_seq   INTEGER NOT NULL DEFAULT 0,
			announced  TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);
	`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("dispatch db: %w", err)
	}
	st := &Store{db: db}
	if err := st.initNotes(); err != nil {
		db.Close()
		return nil, fmt.Errorf("dispatch db: %w", err)
	}
	return st, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Add appends an entry. A CommandID already used returns that entry and
// false, so a phone that retries does not say the same thing twice.
func (s *Store) Add(m Msg) (Msg, bool, error) {
	if m.CommandID != "" {
		if old, err := s.byCommand(m.CommandID); err == nil {
			return old, false, nil
		}
	}
	if m.At.IsZero() {
		m.At = time.Now()
	}
	calls := ""
	if len(m.ToolCalls) > 0 {
		b, _ := json.Marshal(m.ToolCalls)
		calls = string(b)
	}
	res, err := s.db.Exec(`INSERT INTO messages (role, text, task_id, tool_calls, tool_call_id, command_id, error, at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, m.Role, m.Text, m.TaskID, calls, m.ToolCallID, m.CommandID, m.Error, m.At.UnixMilli())
	if err != nil {
		return Msg{}, false, err
	}
	m.Seq, _ = res.LastInsertId()
	return m, true, nil
}

const msgCols = `seq, role, text, task_id, tool_calls, tool_call_id, command_id, error, at`

func scanMsg(r interface{ Scan(...any) error }) (Msg, error) {
	var m Msg
	var calls string
	var at int64
	if err := r.Scan(&m.Seq, &m.Role, &m.Text, &m.TaskID, &calls, &m.ToolCallID, &m.CommandID, &m.Error, &at); err != nil {
		return m, err
	}
	if calls != "" {
		_ = json.Unmarshal([]byte(calls), &m.ToolCalls)
	}
	m.At = time.UnixMilli(at)
	return m, nil
}

func (s *Store) byCommand(id string) (Msg, error) {
	return scanMsg(s.db.QueryRow(`SELECT `+msgCols+` FROM messages WHERE command_id = ?`, id))
}

// After returns entries after seq, oldest first, at most limit.
func (s *Store) After(seq int64, limit int) ([]Msg, error) {
	rows, err := s.db.Query(`SELECT `+msgCols+` FROM messages WHERE seq > ? ORDER BY seq LIMIT ?`, seq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Msg
	for rows.Next() {
		m, err := scanMsg(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Last returns the newest n entries, oldest first.
func (s *Store) Last(n int) ([]Msg, error) {
	rows, err := s.db.Query(`SELECT `+msgCols+` FROM (SELECT * FROM messages ORDER BY seq DESC LIMIT ?) ORDER BY seq`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Msg
	for rows.Next() {
		m, err := scanMsg(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// LastSeq is the newest entry's seq, 0 when empty.
func (s *Store) LastSeq() int64 {
	var n sql.NullInt64
	_ = s.db.QueryRow(`SELECT MAX(seq) FROM messages`).Scan(&n)
	return n.Int64
}

var ErrNoTask = errors.New("没有这个任务")

func (s *Store) AddTask(t *Task) error {
	now := time.Now()
	t.CreatedAt, t.UpdatedAt = now, now
	res, err := s.db.Exec(`INSERT INTO tasks (node_id, host, thread_id, agent, cwd, title, status, last_text, pending, error, seen_seq, announced, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.NodeID, t.Host, t.ThreadID, t.Agent, t.Cwd, t.Title, t.Status, t.LastText, pendingJSON(t.Pending), t.Error, t.SeenSeq, announcedJSON(t.Announced),
		now.UnixMilli(), now.UnixMilli())
	if err != nil {
		return err
	}
	t.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) SaveTask(t *Task) error {
	t.UpdatedAt = time.Now()
	_, err := s.db.Exec(`UPDATE tasks SET title = ?, status = ?, last_text = ?, pending = ?, error = ?, seen_seq = ?, announced = ?, updated_at = ? WHERE id = ?`,
		t.Title, t.Status, t.LastText, pendingJSON(t.Pending), t.Error, t.SeenSeq, announcedJSON(t.Announced), t.UpdatedAt.UnixMilli(), t.ID)
	return err
}

const taskCols = `id, node_id, host, thread_id, agent, cwd, title, status, last_text, pending, error, seen_seq, announced, created_at, updated_at`

func scanTask(r interface{ Scan(...any) error }) (*Task, error) {
	var t Task
	var pending, announced string
	var created, updated int64
	if err := r.Scan(&t.ID, &t.NodeID, &t.Host, &t.ThreadID, &t.Agent, &t.Cwd, &t.Title, &t.Status, &t.LastText,
		&pending, &t.Error, &t.SeenSeq, &announced, &created, &updated); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(pending), &t.Pending)
	if t.Pending == nil {
		t.Pending = []model.AgentPending{}
	}
	_ = json.Unmarshal([]byte(announced), &t.Announced)
	if t.Announced == nil {
		t.Announced = map[string]int64{}
	}
	t.CreatedAt, t.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
	return &t, nil
}

func (s *Store) Task(id int64) (*Task, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoTask
	}
	return t, err
}

// Tasks returns the newest n tasks, newest first.
func (s *Store) Tasks(n int) ([]*Task, error) {
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM tasks ORDER BY id DESC LIMIT ?`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func pendingJSON(p []model.AgentPending) string {
	if p == nil {
		p = []model.AgentPending{}
	}
	b, _ := json.Marshal(p)
	return string(b)
}

func announcedJSON(a map[string]int64) string {
	if a == nil {
		a = map[string]int64{}
	}
	b, _ := json.Marshal(a)
	return string(b)
}
