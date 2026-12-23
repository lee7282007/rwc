package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// ErrAgentThreadNotFound is returned for a thread id this node never had.
var ErrAgentThreadNotFound = errors.New("agent thread not found")

// migrateAgents creates the tables behind 电脑上的 AI: each conversation, its
// timeline, the commands already carried out (so a phone that retries after a
// dropped connection does not send a message twice), and this computer's
// settings.
func (db *DB) migrateAgents() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS agent_threads (
			id               TEXT PRIMARY KEY,
			provider         TEXT NOT NULL,
			provider_session TEXT NOT NULL DEFAULT '',
			cwd              TEXT NOT NULL,
			title            TEXT NOT NULL DEFAULT '',
			status           TEXT NOT NULL,
			mode             TEXT NOT NULL,
			model            TEXT NOT NULL DEFAULT '',
			origin           TEXT NOT NULL DEFAULT '',
			last_text        TEXT NOT NULL DEFAULT '',
			last_seq         INTEGER NOT NULL DEFAULT 0,
			pending          TEXT NOT NULL DEFAULT '[]',
			error            TEXT NOT NULL DEFAULT '',
			created_at       INTEGER NOT NULL,
			updated_at       INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_agent_threads_updated ON agent_threads(updated_at DESC);
		CREATE TABLE IF NOT EXISTS agent_events (
			thread_id TEXT NOT NULL,
			seq       INTEGER NOT NULL,
			kind      TEXT NOT NULL,
			item_id   TEXT NOT NULL DEFAULT '',
			data      TEXT NOT NULL,
			at        INTEGER NOT NULL,
			PRIMARY KEY (thread_id, seq)
		);
		CREATE TABLE IF NOT EXISTS agent_commands (
			id        TEXT PRIMARY KEY,
			thread_id TEXT NOT NULL,
			at        INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS agent_settings (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
	`)
	if err != nil {
		return err
	}
	for _, col := range []string{"resume_at", "next_note"} {
		if err := db.addAgentThreadColumnIfMissing(col, "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	if err := db.addAgentThreadColumnIfMissing("archived", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	return db.addAgentThreadColumnIfMissing("effort", "TEXT NOT NULL DEFAULT ''")
}

// addAgentThreadColumnIfMissing adds a column to agent_threads unless a
// node that ran this before already has it.
func (db *DB) addAgentThreadColumnIfMissing(name, sqlType string) error {
	rows, err := db.conn.Query(`PRAGMA table_info(agent_threads)`)
	if err != nil {
		return err
	}
	present := false
	for rows.Next() {
		var cid, notnull, pk int
		var col, ctype string
		var dflt any
		if err := rows.Scan(&cid, &col, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		present = present || col == name
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if present {
		return nil
	}
	_, err = db.conn.Exec(`ALTER TABLE agent_threads ADD COLUMN ` + name + ` ` + sqlType)
	return err
}

const agentThreadCols = `id, provider, provider_session, cwd, title, status, mode, model, origin,
	last_text, last_seq, pending, error, created_at, updated_at, resume_at, next_note, archived, effort`

type agentRowScanner interface {
	Scan(dest ...any) error
}

func scanAgentThread(r agentRowScanner) (*model.AgentThread, error) {
	var t model.AgentThread
	var pending string
	var created, updated int64
	var archived int
	if err := r.Scan(&t.ID, &t.Provider, &t.ProviderSession, &t.Cwd, &t.Title, &t.Status, &t.Mode,
		&t.Model, &t.Origin, &t.LastText, &t.LastSeq, &pending, &t.Error, &created, &updated, &t.ResumeAt, &t.NextNote, &archived, &t.Effort); err != nil {
		return nil, err
	}
	t.Archived = archived != 0
	if err := json.Unmarshal([]byte(pending), &t.Pending); err != nil || t.Pending == nil {
		t.Pending = []model.AgentPending{}
	}
	t.CreatedAt = time.UnixMilli(created).UTC()
	t.UpdatedAt = time.UnixMilli(updated).UTC()
	return &t, nil
}

// CreateAgentThread stores a new thread, and claims commandID for it in the
// same transaction; ok is false when commandID was already used, and then the
// thread it created is returned instead.
func (db *DB) CreateAgentThread(t *model.AgentThread, commandID string) (stored *model.AgentThread, ok bool, err error) {
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	if commandID != "" {
		var prev string
		err := tx.QueryRow(`SELECT thread_id FROM agent_commands WHERE id = ?`, commandID).Scan(&prev)
		if err == nil {
			tx.Rollback()
			existing, err := db.GetAgentThread(prev)
			return existing, false, err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
		if _, err := tx.Exec(`INSERT INTO agent_commands (id, thread_id, at) VALUES (?, ?, ?)`,
			commandID, t.ID, time.Now().UnixMilli()); err != nil {
			return nil, false, err
		}
	}
	pending, _ := json.Marshal(nonNilPending(t.Pending))
	if _, err := tx.Exec(`INSERT INTO agent_threads (`+agentThreadCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Provider, t.ProviderSession, t.Cwd, t.Title, t.Status, t.Mode, t.Model, t.Origin,
		t.LastText, t.LastSeq, string(pending), t.Error, t.CreatedAt.UnixMilli(), t.UpdatedAt.UnixMilli(), t.ResumeAt, t.NextNote, t.Archived, t.Effort); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return t, true, nil
}

// ClaimAgentCommand records commandID as carried out for threadID; false when
// it already was, so the caller skips it.
func (db *DB) ClaimAgentCommand(commandID, threadID string) (bool, error) {
	if commandID == "" {
		return true, nil
	}
	res, err := db.conn.Exec(`INSERT OR IGNORE INTO agent_commands (id, thread_id, at) VALUES (?, ?, ?)`,
		commandID, threadID, time.Now().UnixMilli())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (db *DB) GetAgentThread(id string) (*model.AgentThread, error) {
	t, err := scanAgentThread(db.conn.QueryRow(`SELECT `+agentThreadCols+` FROM agent_threads WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentThreadNotFound
	}
	return t, err
}

// ListAgentThreads returns the most recently active threads first.
func (db *DB) ListAgentThreads(limit int) ([]model.AgentThread, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := db.conn.Query(`SELECT `+agentThreadCols+` FROM agent_threads ORDER BY updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AgentThread{}
	for rows.Next() {
		t, err := scanAgentThread(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// AppendAgentEvents numbers evs after the thread's last event, stores them,
// and saves t — the thread with whatever they changed — in one transaction,
// so the thread never claims a seq its timeline lacks. evs may be empty to
// save t alone.
func (db *DB) AppendAgentEvents(t *model.AgentThread, evs []model.AgentEvent) ([]model.AgentEvent, error) {
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var last int64
	if err := tx.QueryRow(`SELECT last_seq FROM agent_threads WHERE id = ?`, t.ID).Scan(&last); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentThreadNotFound
		}
		return nil, err
	}
	now := time.Now().UTC()
	out := make([]model.AgentEvent, 0, len(evs))
	for _, ev := range evs {
		last++
		ev.Seq = last
		if ev.At.IsZero() {
			ev.At = now
		}
		if len(ev.Data) == 0 {
			ev.Data = json.RawMessage(`{}`)
		}
		if _, err := tx.Exec(`INSERT INTO agent_events (thread_id, seq, kind, item_id, data, at) VALUES (?, ?, ?, ?, ?, ?)`,
			t.ID, ev.Seq, ev.Kind, ev.ItemID, string(ev.Data), ev.At.UnixMilli()); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	t.LastSeq = last
	t.UpdatedAt = now
	pending, _ := json.Marshal(nonNilPending(t.Pending))
	if _, err := tx.Exec(`UPDATE agent_threads SET provider_session = ?, title = ?, status = ?, mode = ?, model = ?,
		last_text = ?, last_seq = ?, pending = ?, error = ?, updated_at = ?, resume_at = ?, next_note = ?, effort = ? WHERE id = ?`,
		t.ProviderSession, t.Title, t.Status, t.Mode, t.Model, t.LastText, t.LastSeq, string(pending), t.Error,
		now.UnixMilli(), t.ResumeAt, t.NextNote, t.Effort, t.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// RenameAgentThread sets a thread's title and nothing else, so a rename does
// not move the conversation up the list.
func (db *DB) RenameAgentThread(id, title string) error {
	res, err := db.conn.Exec(`UPDATE agent_threads SET title = ? WHERE id = ?`, title, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAgentThreadNotFound
	}
	return nil
}

// DeleteAgentThread removes a thread with its events and commands.
func (db *DB) DeleteAgentThread(id string) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM agent_threads WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAgentThreadNotFound
	}
	for _, q := range []string{`DELETE FROM agent_events WHERE thread_id = ?`, `DELETE FROM agent_commands WHERE thread_id = ?`} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ArchiveAgentThread sets whether a thread is archived, and nothing else.
func (db *DB) ArchiveAgentThread(id string, archived bool) error {
	res, err := db.conn.Exec(`UPDATE agent_threads SET archived = ? WHERE id = ?`, archived, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAgentThreadNotFound
	}
	return nil
}

// AgentEvents returns up to limit events after seq after, oldest first.
func (db *DB) AgentEvents(threadID string, after int64, limit int) ([]model.AgentEvent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := db.conn.Query(`SELECT seq, kind, item_id, data, at FROM agent_events
		WHERE thread_id = ? AND seq > ? ORDER BY seq LIMIT ?`, threadID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AgentEvent{}
	for rows.Next() {
		var ev model.AgentEvent
		var data string
		var at int64
		if err := rows.Scan(&ev.Seq, &ev.Kind, &ev.ItemID, &data, &at); err != nil {
			return nil, err
		}
		ev.Data = json.RawMessage(data)
		ev.At = time.UnixMilli(at).UTC()
		out = append(out, ev)
	}
	return out, rows.Err()
}

// StopLiveAgentThreads marks threads that were running when the node last
// stopped: their processes are gone, so they are stopped, and nothing they
// were waiting on can be answered any more.
func (db *DB) StopLiveAgentThreads() (int, error) {
	res, err := db.conn.Exec(`UPDATE agent_threads SET status = 'stopped', pending = '[]', updated_at = ?
		WHERE status IN ('starting', 'running', 'waiting')`, time.Now().UnixMilli())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// AgentImports maps each command that carried an outside session on
// (import:<session id>) to the thread it made.
func (db *DB) AgentImports() (map[string]string, error) {
	rows, err := db.conn.Query(`SELECT id, thread_id FROM agent_commands WHERE id LIKE 'import:%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, thread string
		if err := rows.Scan(&id, &thread); err != nil {
			return nil, err
		}
		out[id] = thread
	}
	return out, rows.Err()
}

func (db *DB) AgentSetting(key string) (string, error) {
	var v string
	err := db.conn.QueryRow(`SELECT value FROM agent_settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (db *DB) SetAgentSetting(key, value string) error {
	if key == "" {
		return fmt.Errorf("empty setting key")
	}
	_, err := db.conn.Exec(`INSERT INTO agent_settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func nonNilPending(p []model.AgentPending) []model.AgentPending {
	if p == nil {
		return []model.AgentPending{}
	}
	return p
}
