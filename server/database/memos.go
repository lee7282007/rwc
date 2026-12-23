package database

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// The 备忘录: the owner's to-do items, and what was done about each. Ids are
// small integers so a person or an AI tool can say "#12".

func (db *DB) migrateMemos() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS memos (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			text           TEXT NOT NULL,
			status         TEXT NOT NULL DEFAULT 'todo',
			assignee       TEXT NOT NULL DEFAULT '',
			created_by     TEXT NOT NULL DEFAULT '',
			claimed_by     TEXT NOT NULL DEFAULT '',
			owner_user_id  TEXT NOT NULL DEFAULT '',
			created_at     DATETIME NOT NULL,
			updated_at     DATETIME NOT NULL,
			done_at        DATETIME
		);
		CREATE INDEX IF NOT EXISTS idx_memos_owner ON memos(owner_user_id, status, updated_at DESC);
		CREATE TABLE IF NOT EXISTS memo_logs (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			memo_id     INTEGER NOT NULL,
			author      TEXT NOT NULL DEFAULT '',
			text        TEXT NOT NULL,
			created_at  DATETIME NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_memo_logs_memo ON memo_logs(memo_id, id);
		CREATE TABLE IF NOT EXISTS memo_workers (
			owner_user_id  TEXT NOT NULL DEFAULT '',
			name           TEXT NOT NULL,
			last_seen      DATETIME NOT NULL,
			PRIMARY KEY (owner_user_id, name)
		);
	`)
	if err != nil {
		return err
	}
	return db.addMemoColumnIfMissing("accepted_at", "DATETIME")
}

// addMemoColumnIfMissing adds a column to memos unless a node that ran this
// before already has it.
func (db *DB) addMemoColumnIfMissing(name, sqlType string) error {
	rows, err := db.conn.Query(`PRAGMA table_info(memos)`)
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
	_, err = db.conn.Exec(`ALTER TABLE memos ADD COLUMN ` + name + ` ` + sqlType)
	return err
}

var (
	// ErrMemoNotFound: no memo with that id for that owner.
	ErrMemoNotFound = errors.New("memo not found")
	// ErrMemoDone: the memo is already done.
	ErrMemoDone = errors.New("memo already done")
	// ErrMemoTaken: someone else is on the memo; its ClaimedBy says who.
	ErrMemoTaken = errors.New("memo taken by someone else")
	// ErrMemoNotYours: the one asking is not the one on the memo.
	ErrMemoNotYours = errors.New("memo not taken by this agent")
	// ErrMemoNotDone: only a done memo can be accepted or reopened.
	ErrMemoNotDone = errors.New("memo not done")
)

// MemoFilter narrows ListMemos. Owner "" lists every account's, as the node
// owner and the desktop app see them.
type MemoFilter struct {
	Owner string
	// Statuses to include; empty means all.
	Statuses []string
	// Assignee, when set, keeps items assigned to a name containing it and
	// items assigned to no one.
	Assignee string
	// Worker, when set, keeps the items that AI tool took, and the ones
	// assigned to exactly that name that nobody took yet.
	Worker string
	Limit  int
}

// Replied: on an item someone is on, the owner's latest note is newer than
// that someone's latest one. Then accepted_at, and the newest note.
const memoColumns = `m.id, m.text, m.status, m.assignee, m.created_by, m.claimed_by,
	m.owner_user_id, m.created_at, m.updated_at, m.done_at,
	(SELECT COUNT(*) FROM memo_logs l WHERE l.memo_id = m.id),
	(m.status IN ('doing', 'waiting') AND m.claimed_by != '' AND
		COALESCE((SELECT MAX(l.id) FROM memo_logs l WHERE l.memo_id = m.id AND l.author = '` + model.MemoOwnerAuthor + `'), 0) >
		COALESCE((SELECT MAX(l.id) FROM memo_logs l WHERE l.memo_id = m.id AND l.author = m.claimed_by), 0)),
	m.accepted_at, ll.id, ll.author, ll.text, ll.created_at`

// memoFrom joins each memo's newest note as ll, for memoColumns.
const memoFrom = ` FROM memos m LEFT JOIN memo_logs ll
	ON ll.id = (SELECT MAX(l.id) FROM memo_logs l WHERE l.memo_id = m.id)`

func scanMemo(row interface{ Scan(...any) error }) (*model.Memo, error) {
	m := &model.Memo{}
	var done, accepted, lastAt sql.NullTime
	var lastID sql.NullInt64
	var lastAuthor, lastText sql.NullString
	if err := row.Scan(&m.ID, &m.Text, &m.Status, &m.Assignee, &m.CreatedBy, &m.ClaimedBy,
		&m.OwnerUserID, &m.CreatedAt, &m.UpdatedAt, &done, &m.LogCount, &m.Replied,
		&accepted, &lastID, &lastAuthor, &lastText, &lastAt); err != nil {
		return nil, err
	}
	m.CreatedAt, m.UpdatedAt = m.CreatedAt.UTC(), m.UpdatedAt.UTC()
	if done.Valid {
		t := done.Time.UTC()
		m.DoneAt = &t
	}
	if accepted.Valid {
		t := accepted.Time.UTC()
		m.AcceptedAt = &t
	}
	if lastID.Valid {
		m.LastLog = &model.MemoLog{ID: lastID.Int64, MemoID: m.ID, Author: lastAuthor.String,
			Text: lastText.String, CreatedAt: lastAt.Time.UTC()}
	}
	return m, nil
}

// CreateMemo stores a new to-do item and fills in its id and times.
func (db *DB) CreateMemo(m *model.Memo) error {
	now := time.Now().UTC()
	if m.Status == "" {
		m.Status = model.MemoTodo
	}
	m.CreatedAt, m.UpdatedAt = now, now
	res, err := db.conn.Exec(`
		INSERT INTO memos (text, status, assignee, created_by, claimed_by, owner_user_id, created_at, updated_at, done_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Text, m.Status, m.Assignee, m.CreatedBy, m.ClaimedBy, m.OwnerUserID, now, now, m.DoneAt)
	if err != nil {
		return err
	}
	m.ID, err = res.LastInsertId()
	return err
}

// ListMemos returns open items first (waiting on the owner, in progress, then
// to do), then done ones; most recently changed first within each.
func (db *DB) ListMemos(f MemoFilter) ([]*model.Memo, error) {
	query := `SELECT ` + memoColumns + memoFrom + ` WHERE 1 = 1`
	var args []any
	if f.Owner != "" {
		query += ` AND m.owner_user_id = ?`
		args = append(args, f.Owner)
	}
	if len(f.Statuses) > 0 {
		query += ` AND m.status IN (?` + strings.Repeat(`, ?`, len(f.Statuses)-1) + `)`
		for _, s := range f.Statuses {
			args = append(args, s)
		}
	}
	if f.Assignee != "" {
		query += ` AND (m.assignee = '' OR m.assignee LIKE ?)`
		args = append(args, "%"+f.Assignee+"%")
	}
	if f.Worker != "" {
		query += ` AND (m.claimed_by = ? OR (m.claimed_by = '' AND m.assignee = ?))`
		args = append(args, f.Worker, f.Worker)
	}
	query += ` ORDER BY CASE m.status WHEN 'waiting' THEN 0 WHEN 'doing' THEN 1 WHEN 'todo' THEN 2 ELSE 3 END,
		COALESCE(m.done_at, m.updated_at) DESC, m.id DESC`
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*model.Memo{}
	for rows.Next() {
		m, err := scanMemo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetMemo returns one memo with its logs; ErrMemoNotFound when there is none
// with that id for owner ("" for any owner).
func (db *DB) GetMemo(id int64, owner string) (*model.Memo, error) {
	query := `SELECT ` + memoColumns + memoFrom + ` WHERE m.id = ?`
	args := []any{id}
	if owner != "" {
		query += ` AND m.owner_user_id = ?`
		args = append(args, owner)
	}
	m, err := scanMemo(db.conn.QueryRow(query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMemoNotFound
	}
	if err != nil {
		return nil, err
	}
	return m, db.FillMemoLogs([]*model.Memo{m})
}

// FillMemoLogs puts every note of each memo in its Logs, oldest first.
func (db *DB) FillMemoLogs(memos []*model.Memo) error {
	if len(memos) == 0 {
		return nil
	}
	byID := make(map[int64]*model.Memo, len(memos))
	args := make([]any, 0, len(memos))
	for _, m := range memos {
		byID[m.ID] = m
		m.Logs = nil
		args = append(args, m.ID)
	}
	rows, err := db.conn.Query(`SELECT id, memo_id, author, text, created_at FROM memo_logs
		WHERE memo_id IN (?`+strings.Repeat(`, ?`, len(args)-1)+`) ORDER BY id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var l model.MemoLog
		if err := rows.Scan(&l.ID, &l.MemoID, &l.Author, &l.Text, &l.CreatedAt); err != nil {
			return err
		}
		l.CreatedAt = l.CreatedAt.UTC()
		if m := byID[l.MemoID]; m != nil {
			m.Logs = append(m.Logs, l)
		}
	}
	return rows.Err()
}

// AcceptMemo is the owner looking over done memo id of owner ("" for any) and
// putting it away. ErrMemoNotDone, with the memo, when it is not done.
func (db *DB) AcceptMemo(id int64, owner string) (*model.Memo, error) {
	now := time.Now().UTC()
	res, err := db.conn.Exec(`UPDATE memos SET accepted_at = ?, updated_at = ?
		WHERE id = ? AND (? = '' OR owner_user_id = ?) AND status = 'done'`, now, now, id, owner, owner)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	m, err := db.GetMemo(id, owner)
	if err == nil && n == 0 {
		err = ErrMemoNotDone
	}
	return m, err
}

// ReopenMemo is the owner sending done memo id of owner ("" for any) back:
// to whoever did it, in progress with the owner's reason as an unread reply,
// or to do when nobody took it. ErrMemoNotDone, with the memo, when it is
// not done.
func (db *DB) ReopenMemo(id int64, owner, reason string) (*model.Memo, error) {
	now := time.Now().UTC()
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE memos SET
			status = CASE claimed_by WHEN '' THEN 'todo' ELSE 'doing' END,
			done_at = NULL, accepted_at = NULL, updated_at = ?
		WHERE id = ? AND (? = '' OR owner_user_id = ?) AND status = 'done'`, now, id, owner, owner)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		tx.Rollback() // free the one connection before reading the item
		m, err := db.GetMemo(id, owner)
		if err != nil {
			return nil, err
		}
		return m, ErrMemoNotDone
	}
	if _, err := tx.Exec(`INSERT INTO memo_logs (memo_id, author, text, created_at) VALUES (?, ?, ?, ?)`,
		id, model.MemoOwnerAuthor, "没做好，重开："+reason, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return db.GetMemo(id, owner)
}

// MemoChange is what UpdateMemo changes; nil fields stay as they are.
type MemoChange struct {
	Text      *string
	Status    *string
	Assignee  *string
	ClaimedBy *string
}

// UpdateMemo applies change to memo id of owner ("" for any). Moving to done
// stamps done_at; moving away from done clears it.
func (db *DB) UpdateMemo(id int64, owner string, change MemoChange) (*model.Memo, error) {
	cur, err := db.GetMemo(id, owner)
	if err != nil {
		return nil, err
	}
	if change.Text != nil {
		cur.Text = *change.Text
	}
	if change.Assignee != nil {
		cur.Assignee = *change.Assignee
	}
	if change.ClaimedBy != nil {
		cur.ClaimedBy = *change.ClaimedBy
	}
	now := time.Now().UTC()
	if change.Status != nil && *change.Status != cur.Status {
		cur.Status = *change.Status
		if cur.Status == model.MemoDone {
			cur.DoneAt = &now
		} else {
			cur.DoneAt = nil
		}
		if cur.Status == model.MemoTodo {
			cur.ClaimedBy = ""
		}
	}
	cur.UpdatedAt = now
	// Only a done item stays looked over.
	_, err = db.conn.Exec(`UPDATE memos SET text = ?, status = ?, assignee = ?, claimed_by = ?,
		updated_at = ?, done_at = ?, accepted_at = CASE WHEN ? = 'done' THEN accepted_at END WHERE id = ?`,
		cur.Text, cur.Status, cur.Assignee, cur.ClaimedBy, now, cur.DoneAt, cur.Status, id)
	if err != nil {
		return nil, err
	}
	return db.GetMemo(id, owner)
}

// ClaimMemo has agent take memo id of owner ("" for any) in one statement, so
// two tools taking the same item at once cannot both get it. A to-do item, or
// one agent is already on, becomes in progress with agent on it. Otherwise it
// returns the item as it is with ErrMemoDone, or with ErrMemoTaken when
// someone else is on it.
func (db *DB) ClaimMemo(id int64, owner, agent string) (*model.Memo, error) {
	res, err := db.conn.Exec(`UPDATE memos SET status = 'doing', claimed_by = ?, updated_at = ?
		WHERE id = ? AND (? = '' OR owner_user_id = ?)
		AND (status = 'todo' OR (status IN ('doing', 'waiting') AND claimed_by IN ('', ?)))`,
		agent, time.Now().UTC(), id, owner, owner, agent)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	m, err := db.GetMemo(id, owner)
	if err != nil || n > 0 {
		return m, err
	}
	if m.Status == model.MemoDone {
		return m, ErrMemoDone
	}
	return m, ErrMemoTaken
}

// AskMemoOwner has agent, the one on memo id of owner, put a question to the
// owner: it goes in as agent's note and the item waits on the owner until they
// reply (AddMemoLog by the owner puts it back in progress). When agent is not
// on it, the item comes back as it is with ErrMemoNotYours, or ErrMemoDone.
func (db *DB) AskMemoOwner(id int64, owner, agent, question string) (*model.Memo, error) {
	now := time.Now().UTC()
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE memos SET status = 'waiting', updated_at = ?
		WHERE id = ? AND (? = '' OR owner_user_id = ?) AND status IN ('doing', 'waiting') AND claimed_by = ?`,
		now, id, owner, owner, agent)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		tx.Rollback() // free the one connection before reading the item
		m, err := db.GetMemo(id, owner)
		if err != nil {
			return nil, err
		}
		if m.Status == model.MemoDone {
			return m, ErrMemoDone
		}
		return m, ErrMemoNotYours
	}
	if _, err := tx.Exec(`INSERT INTO memo_logs (memo_id, author, text, created_at) VALUES (?, ?, ?, ?)`,
		id, agent, question, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return db.GetMemo(id, owner)
}

// AddMemoLog notes on memo id of owner what was done or how it is going. A
// note by the owner answers: an item waiting on them goes back in progress.
func (db *DB) AddMemoLog(id int64, owner, author, text string) (*model.MemoLog, error) {
	if _, err := db.GetMemo(id, owner); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	res, err := db.conn.Exec(`INSERT INTO memo_logs (memo_id, author, text, created_at) VALUES (?, ?, ?, ?)`,
		id, author, text, now)
	if err != nil {
		return nil, err
	}
	status := `status`
	if author == model.MemoOwnerAuthor {
		status = `CASE status WHEN 'waiting' THEN 'doing' ELSE status END`
	}
	if _, err := db.conn.Exec(`UPDATE memos SET updated_at = ?, status = `+status+` WHERE id = ?`, now, id); err != nil {
		return nil, err
	}
	logID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &model.MemoLog{ID: logID, MemoID: id, Author: author, Text: text, CreatedAt: now}, nil
}

// DeleteMemo removes memo id of owner and its logs.
func (db *DB) DeleteMemo(id int64, owner string) error {
	if _, err := db.GetMemo(id, owner); err != nil {
		return err
	}
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM memo_logs WHERE memo_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM memos WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// TouchMemoWorker notes that name, an AI tool on one of owner's computers,
// used the memo tools just now.
func (db *DB) TouchMemoWorker(owner, name string) error {
	_, err := db.conn.Exec(`INSERT INTO memo_workers (owner_user_id, name, last_seen) VALUES (?, ?, ?)
		ON CONFLICT(owner_user_id, name) DO UPDATE SET last_seen = excluded.last_seen`,
		owner, name, time.Now().UTC())
	return err
}

// ListMemoWorkers returns the AI tools seen using the memo tools for owner
// ("" for every account's), most recently seen first.
func (db *DB) ListMemoWorkers(owner string) ([]model.MemoWorker, error) {
	query := `SELECT name, last_seen FROM memo_workers`
	var args []any
	if owner != "" {
		query += ` WHERE owner_user_id = ?`
		args = append(args, owner)
	}
	rows, err := db.conn.Query(query+` ORDER BY last_seen DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.MemoWorker{}
	seen := map[string]bool{} // a name under two accounts: its latest
	for rows.Next() {
		var w model.MemoWorker
		if err := rows.Scan(&w.Name, &w.LastSeen); err != nil {
			return nil, err
		}
		if !seen[w.Name] {
			seen[w.Name] = true
			w.LastSeen = w.LastSeen.UTC()
			out = append(out, w)
		}
	}
	return out, rows.Err()
}
