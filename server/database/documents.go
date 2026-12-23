package database

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// The 文档区 (rwc 文档区与 LLM Wiki 设计, 2026-12-08): the owner's finished
// documents, one row per file. The files themselves are under documents/ in
// the data folder (package documents), or under wechat-media/ for a file
// received in WeChat. Older versions are rows of document_versions; the text
// the 文档检索 plugin reads out of each file is in document_text, a trigram
// full-text index, so Chinese words of any length are found with LIKE.

func (db *DB) migrateDocuments() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS documents (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_user_id  TEXT NOT NULL DEFAULT '',
			folder         TEXT NOT NULL DEFAULT '',
			name           TEXT NOT NULL,
			ext            TEXT NOT NULL DEFAULT '',
			size           INTEGER NOT NULL DEFAULT 0,
			sha256         TEXT NOT NULL DEFAULT '',
			source         TEXT NOT NULL,
			source_ref     TEXT NOT NULL DEFAULT '',
			source_name    TEXT NOT NULL DEFAULT '',
			rel_path       TEXT NOT NULL,
			rev            INTEGER NOT NULL DEFAULT 1,
			text_status    TEXT NOT NULL DEFAULT 'pending',
			sent_at        DATETIME,
			created_at     DATETIME NOT NULL,
			updated_at     DATETIME NOT NULL,
			deleted_at     DATETIME
		);
		CREATE INDEX IF NOT EXISTS idx_documents_owner ON documents(owner_user_id, deleted_at, updated_at DESC);
		CREATE INDEX IF NOT EXISTS idx_documents_sha ON documents(sha256);
		CREATE INDEX IF NOT EXISTS idx_documents_place ON documents(owner_user_id, folder, name);
		CREATE INDEX IF NOT EXISTS idx_documents_text ON documents(text_status);
		CREATE TABLE IF NOT EXISTS document_versions (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			document_id  INTEGER NOT NULL,
			rev          INTEGER NOT NULL,
			rel_path     TEXT NOT NULL,
			sha256       TEXT NOT NULL,
			size         INTEGER NOT NULL,
			author       TEXT NOT NULL DEFAULT '',
			created_at   DATETIME NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_document_versions_doc ON document_versions(document_id, rev);
		CREATE TABLE IF NOT EXISTS document_sources (
			document_id  INTEGER NOT NULL,
			source       TEXT NOT NULL,
			source_ref   TEXT NOT NULL DEFAULT '',
			created_at   DATETIME NOT NULL,
			UNIQUE (document_id, source, source_ref)
		);
		CREATE VIRTUAL TABLE IF NOT EXISTS document_text USING fts5(body, tokenize='trigram');
	`)
	return err
}

var (
	// ErrDocumentNotFound: no live document with that id for that owner.
	ErrDocumentNotFound = errors.New("document not found")
	// ErrDocumentVersionNotFound: the document has no such older version.
	ErrDocumentVersionNotFound = errors.New("document version not found")
)

const documentColumns = `d.id, d.owner_user_id, d.folder, d.name, d.ext, d.size, d.sha256, d.source,
	d.source_ref, d.source_name, d.rel_path, d.rev, d.text_status, d.sent_at, d.created_at, d.updated_at, d.deleted_at`

func scanDocument(row interface{ Scan(...any) error }, extra ...any) (*model.Document, error) {
	d := &model.Document{}
	var sent, deleted sql.NullTime
	dest := []any{&d.ID, &d.OwnerUserID, &d.Folder, &d.Name, &d.Ext, &d.Size, &d.SHA256, &d.Source,
		&d.SourceRef, &d.SourceName, &d.RelPath, &d.Rev, &d.TextStatus, &sent, &d.CreatedAt, &d.UpdatedAt, &deleted}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		return nil, err
	}
	d.CreatedAt, d.UpdatedAt = d.CreatedAt.UTC(), d.UpdatedAt.UTC()
	if sent.Valid {
		t := sent.Time.UTC()
		d.SentAt = &t
	}
	if deleted.Valid {
		t := deleted.Time.UTC()
		d.DeletedAt = &t
	}
	return d, nil
}

// CreateDocument stores a new document row and fills in its id, rev and times.
// Its first source goes into document_sources too.
func (db *DB) CreateDocument(d *model.Document) error {
	now := time.Now().UTC()
	d.CreatedAt, d.UpdatedAt = now, now
	if d.Rev == 0 {
		d.Rev = 1
	}
	if d.TextStatus == "" {
		d.TextStatus = model.DocTextPending
	}
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`
		INSERT INTO documents (owner_user_id, folder, name, ext, size, sha256, source, source_ref, source_name,
			rel_path, rev, text_status, sent_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.OwnerUserID, d.Folder, d.Name, d.Ext, d.Size, d.SHA256, d.Source, d.SourceRef, d.SourceName,
		d.RelPath, d.Rev, d.TextStatus, d.SentAt, now, now)
	if err != nil {
		return err
	}
	if d.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO document_sources (document_id, source, source_ref, created_at) VALUES (?, ?, ?, ?)`,
		d.ID, d.Source, d.SourceRef, now); err != nil {
		return err
	}
	return tx.Commit()
}

// GetDocument returns a document, deleted ones too, with every source it
// came in from. owner "" matches any account.
func (db *DB) GetDocument(owner string, id int64) (*model.Document, error) {
	q := `SELECT ` + documentColumns + ` FROM documents d WHERE d.id = ?`
	args := []any{id}
	if owner != "" {
		q += ` AND d.owner_user_id = ?`
		args = append(args, owner)
	}
	d, err := scanDocument(db.conn.QueryRow(q, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDocumentNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := db.conn.Query(`SELECT source, source_ref, created_at FROM document_sources WHERE document_id = ? ORDER BY created_at, rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s model.DocumentSource
		if err := rows.Scan(&s.Source, &s.SourceRef, &s.CreatedAt); err != nil {
			return nil, err
		}
		s.CreatedAt = s.CreatedAt.UTC()
		d.Sources = append(d.Sources, s)
	}
	return d, rows.Err()
}

// DocumentAt is the live document at folder/name, nil if there is none. A
// WeChat file has no place and is never found here.
func (db *DB) DocumentAt(owner, folder, name string) (*model.Document, error) {
	d, err := scanDocument(db.conn.QueryRow(`SELECT `+documentColumns+` FROM documents d
		WHERE d.owner_user_id = ? AND d.folder = ? AND d.name = ? AND d.source != ? AND d.deleted_at IS NULL
		ORDER BY d.id LIMIT 1`, owner, folder, name, model.DocSourceWechat))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return d, err
}

// DocumentBySHA is the oldest live document with that content, nil if none.
func (db *DB) DocumentBySHA(owner, sha string) (*model.Document, error) {
	d, err := scanDocument(db.conn.QueryRow(`SELECT `+documentColumns+` FROM documents d
		WHERE d.owner_user_id = ? AND d.sha256 = ? AND d.deleted_at IS NULL ORDER BY d.id LIMIT 1`, owner, sha))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return d, err
}

// DocumentKnownSHA reports whether any document of owner, deleted ones too,
// ever had that content, so a WeChat file the owner hid is not listed again.
func (db *DB) DocumentKnownSHA(owner, sha string) (bool, error) {
	var n int
	err := db.conn.QueryRow(`SELECT COUNT(*) FROM documents WHERE owner_user_id = ? AND sha256 = ?`, owner, sha).Scan(&n)
	return n > 0, err
}

// DocumentSHAs is every content hash owner's documents have had, deleted
// ones included.
func (db *DB) DocumentSHAs(owner string) (map[string]bool, error) {
	rows, err := db.conn.Query(`SELECT sha256 FROM documents WHERE owner_user_id = ?
		UNION SELECT v.sha256 FROM document_versions v JOIN documents d ON d.id = v.document_id WHERE d.owner_user_id = ?`, owner, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out[s] = true
	}
	return out, rows.Err()
}

// AddDocumentSource records one more place the same content came in from.
func (db *DB) AddDocumentSource(id int64, source, ref string) error {
	_, err := db.conn.Exec(`INSERT OR IGNORE INTO document_sources (document_id, source, source_ref, created_at) VALUES (?, ?, ?, ?)`,
		id, source, ref, time.Now().UTC())
	return err
}

// ReplaceDocumentContent makes new content the document's current version:
// the old one becomes version rev (kept at oldRelPath, which may be "" when
// the old file is gone), the row takes the new hash and size, rev goes up
// and the text is read again.
func (db *DB) ReplaceDocumentContent(id int64, sha string, size int64, oldRelPath, author string) (int, error) {
	tx, err := db.conn.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var rev int
	var oldSHA string
	var oldSize int64
	if err := tx.QueryRow(`SELECT rev, sha256, size FROM documents WHERE id = ?`, id).Scan(&rev, &oldSHA, &oldSize); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrDocumentNotFound
		}
		return 0, err
	}
	now := time.Now().UTC()
	if oldRelPath != "" {
		if _, err := tx.Exec(`INSERT INTO document_versions (document_id, rev, rel_path, sha256, size, author, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, id, rev, oldRelPath, oldSHA, oldSize, author, now); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(`UPDATE documents SET sha256 = ?, size = ?, rev = rev + 1, text_status = ?, updated_at = ? WHERE id = ?`,
		sha, size, model.DocTextPending, now, id); err != nil {
		return 0, err
	}
	return rev + 1, tx.Commit()
}

// DocumentVersions lists a document's older versions, newest first.
func (db *DB) DocumentVersions(id int64) ([]model.DocumentVersion, error) {
	rows, err := db.conn.Query(`SELECT id, rev, rel_path, sha256, size, author, created_at
		FROM document_versions WHERE document_id = ? ORDER BY rev DESC, id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DocumentVersion{}
	for rows.Next() {
		var v model.DocumentVersion
		if err := rows.Scan(&v.ID, &v.Rev, &v.RelPath, &v.SHA256, &v.Size, &v.Author, &v.CreatedAt); err != nil {
			return nil, err
		}
		v.CreatedAt = v.CreatedAt.UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

// DocumentVersion is one older version of a document.
func (db *DB) DocumentVersion(id int64, rev int) (*model.DocumentVersion, error) {
	var v model.DocumentVersion
	err := db.conn.QueryRow(`SELECT id, rev, rel_path, sha256, size, author, created_at
		FROM document_versions WHERE document_id = ? AND rev = ? ORDER BY id DESC LIMIT 1`, id, rev).
		Scan(&v.ID, &v.Rev, &v.RelPath, &v.SHA256, &v.Size, &v.Author, &v.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDocumentVersionNotFound
	}
	v.CreatedAt = v.CreatedAt.UTC()
	return &v, err
}

// MarkDocumentDeleted takes a document out of the lists; relPath is where
// its file went (the trash), "" to leave it as it is.
func (db *DB) MarkDocumentDeleted(id int64, relPath string) error {
	now := time.Now().UTC()
	q := `UPDATE documents SET deleted_at = ?, updated_at = ?`
	args := []any{now, now}
	if relPath != "" {
		q += `, rel_path = ?`
		args = append(args, relPath)
	}
	q += ` WHERE id = ? AND deleted_at IS NULL`
	res, err := db.conn.Exec(q, append(args, id)...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrDocumentNotFound
	}
	_, err = db.conn.Exec(`DELETE FROM document_text WHERE rowid = ?`, id)
	return err
}

// UndeleteDocument puts a deleted document back at relPath ("" keeps the
// path it has) and has its text read again.
func (db *DB) UndeleteDocument(id int64, folder, name, relPath string) error {
	q := `UPDATE documents SET deleted_at = NULL, updated_at = ?, text_status = ?, folder = ?, name = ?`
	args := []any{time.Now().UTC(), model.DocTextPending, folder, name}
	if relPath != "" {
		q += `, rel_path = ?`
		args = append(args, relPath)
	}
	_, err := db.conn.Exec(q+` WHERE id = ?`, append(args, id)...)
	return err
}

// MoveDocument gives a document a new folder, name and path.
func (db *DB) MoveDocument(id int64, folder, name, relPath string) error {
	_, err := db.conn.Exec(`UPDATE documents SET folder = ?, name = ?, rel_path = ?, updated_at = ? WHERE id = ?`,
		folder, name, relPath, time.Now().UTC(), id)
	return err
}

// DeletedDocumentsBefore lists documents deleted before t, for the trash
// to be emptied.
func (db *DB) DeletedDocumentsBefore(t time.Time) ([]*model.Document, error) {
	rows, err := db.conn.Query(`SELECT `+documentColumns+` FROM documents d WHERE d.deleted_at IS NOT NULL AND d.deleted_at < ?`, t.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Document
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// PurgeDocument forgets a deleted document for good: its row, its older
// versions' rows and its sources. The caller removes the files. A WeChat
// file's row is kept as it is (deleted), so the file is not listed again.
func (db *DB) PurgeDocument(id int64) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM document_versions WHERE document_id = ?`,
		`DELETE FROM document_sources WHERE document_id = ?`,
		`DELETE FROM document_text WHERE rowid = ?`,
		`DELETE FROM documents WHERE id = ? AND source != 'wechat'`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DocumentFilter narrows ListDocuments.
type DocumentFilter struct {
	Owner string
	// Folder, when set, keeps that folder's documents; Recursive adds its
	// sub-folders'.
	Folder    string
	Recursive bool
	// Source keeps one source ("wechat", "upload" …).
	Source string
	// SourceRef keeps one chat or project ("rwc:" matches every file
	// archived from the project rwc).
	SourceRef string
	// Ext keeps one or more extensions ("pdf", "docx").
	Ext []string
	// Query keeps documents whose name or text has every word in it
	// (space-separated), and puts the words around the first hit in Snippet.
	Query string
	// Deleted lists the trash instead.
	Deleted bool
	Limit   int
	Offset  int
}

// ListDocuments lists documents, newest change first (a WeChat file by when
// it was sent).
func (db *DB) ListDocuments(f DocumentFilter) ([]*model.Document, error) {
	q := `SELECT ` + documentColumns + `, COALESCE(substr(t.body, max(1, instr(t.body, ?) - 40), 140), '')
		FROM documents d LEFT JOIN document_text t ON t.rowid = d.id WHERE 1 = 1`
	words := strings.Fields(f.Query)
	first := ""
	if len(words) > 0 {
		first = words[0]
	}
	args := []any{first}
	if f.Owner != "" {
		q += ` AND d.owner_user_id = ?`
		args = append(args, f.Owner)
	}
	if f.Deleted {
		q += ` AND d.deleted_at IS NOT NULL`
	} else {
		q += ` AND d.deleted_at IS NULL`
	}
	if f.Folder != "" {
		if f.Recursive {
			q += ` AND (d.folder = ? OR d.folder LIKE ? ESCAPE '\')`
			args = append(args, f.Folder, likeEscape(f.Folder)+"/%")
		} else {
			q += ` AND d.folder = ?`
			args = append(args, f.Folder)
		}
	}
	if f.Source != "" {
		q += ` AND d.source = ?`
		args = append(args, f.Source)
	}
	if f.SourceRef != "" {
		if strings.HasSuffix(f.SourceRef, ":") {
			q += ` AND d.source_ref LIKE ? ESCAPE '\'`
			args = append(args, likeEscape(f.SourceRef)+"%")
		} else {
			q += ` AND d.source_ref = ?`
			args = append(args, f.SourceRef)
		}
	}
	if len(f.Ext) > 0 {
		q += ` AND d.ext IN (?` + strings.Repeat(`, ?`, len(f.Ext)-1) + `)`
		for _, e := range f.Ext {
			args = append(args, strings.ToLower(strings.TrimPrefix(e, ".")))
		}
	}
	for _, w := range words {
		like := "%" + likeEscape(w) + "%"
		q += ` AND (d.name LIKE ? ESCAPE '\' OR t.body LIKE ? ESCAPE '\')`
		args = append(args, like, like)
	}
	if len(words) > 0 {
		// Name hits first.
		q += ` ORDER BY (d.name LIKE ? ESCAPE '\') DESC,`
		args = append(args, "%"+likeEscape(first)+"%")
	} else {
		q += ` ORDER BY`
	}
	q += ` COALESCE(d.sent_at, d.updated_at) DESC, d.id DESC`
	if f.Limit > 0 {
		q += ` LIMIT ? OFFSET ?`
		args = append(args, f.Limit, f.Offset)
	}
	rows, err := db.conn.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*model.Document{}
	for rows.Next() {
		var snippet string
		d, err := scanDocument(rows, &snippet)
		if err != nil {
			return nil, err
		}
		if first != "" && snippet != "" && strings.Contains(snippet, first) {
			d.Snippet = strings.Join(strings.Fields(snippet), " ")
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// DocumentFolders lists the folders that hold live documents, with how many
// each holds, in path order. WeChat files have none.
func (db *DB) DocumentFolders(owner string) ([]model.DocumentFolder, error) {
	rows, err := db.conn.Query(`SELECT folder, COUNT(*) FROM documents
		WHERE owner_user_id = ? AND deleted_at IS NULL AND source != 'wechat' GROUP BY folder ORDER BY folder`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DocumentFolder{}
	for rows.Next() {
		var f model.DocumentFolder
		if err := rows.Scan(&f.Path, &f.Count); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// DocumentChats lists the WeChat chats that sent owner files, with how many
// live files each, most files first.
func (db *DB) DocumentChats(owner string) ([]model.DocumentChat, error) {
	rows, err := db.conn.Query(`SELECT source_ref, MAX(source_name), COUNT(*) FROM documents
		WHERE owner_user_id = ? AND deleted_at IS NULL AND source = 'wechat' GROUP BY source_ref ORDER BY COUNT(*) DESC`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DocumentChat{}
	for rows.Next() {
		var c model.DocumentChat
		if err := rows.Scan(&c.ChatID, &c.Name, &c.Count); err != nil {
			return nil, err
		}
		if c.Name == "" {
			c.Name = c.ChatID
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DocumentsNeedingText lists up to limit live documents whose text has not
// been read yet, oldest first.
func (db *DB) DocumentsNeedingText(limit int) ([]*model.Document, error) {
	rows, err := db.conn.Query(`SELECT `+documentColumns+` FROM documents d
		WHERE d.text_status = ? AND d.deleted_at IS NULL ORDER BY d.id LIMIT ?`, model.DocTextPending, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Document
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetDocumentText stores the text read out of a document (replacing any
// earlier one) and its state. An empty text removes it from the index.
func (db *DB) SetDocumentText(id int64, text, status string) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM document_text WHERE rowid = ?`, id); err != nil {
		return err
	}
	if text != "" {
		if _, err := tx.Exec(`INSERT INTO document_text (rowid, body) VALUES (?, ?)`, id, text); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE documents SET text_status = ? WHERE id = ?`, status, id); err != nil {
		return err
	}
	return tx.Commit()
}

// DocumentText is the text read out of a document, "" if none was.
func (db *DB) DocumentText(id int64) (string, error) {
	var body string
	err := db.conn.QueryRow(`SELECT body FROM document_text WHERE rowid = ?`, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return body, err
}

// DocumentTextCounts counts live documents per text state.
func (db *DB) DocumentTextCounts(owner string) (map[string]int, error) {
	rows, err := db.conn.Query(`SELECT text_status, COUNT(*) FROM documents
		WHERE owner_user_id = ? AND deleted_at IS NULL GROUP BY text_status`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		out[s] = n
	}
	return out, rows.Err()
}

// LiveDiskDocuments lists owner's live documents kept under documents/ (not
// WeChat files), for the folder to be checked against them.
func (db *DB) LiveDiskDocuments(owner string) ([]*model.Document, error) {
	rows, err := db.conn.Query(`SELECT `+documentColumns+` FROM documents d
		WHERE d.owner_user_id = ? AND d.deleted_at IS NULL AND d.source != 'wechat'`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Document
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetDocumentFileState records content found changed on disk (someone edited
// the file in place): new hash and size, rev up, text read again; the old
// content is gone, so no version is kept.
func (db *DB) SetDocumentFileState(id int64, sha string, size int64) error {
	_, err := db.conn.Exec(`UPDATE documents SET sha256 = ?, size = ?, rev = rev + 1, text_status = ?, updated_at = ? WHERE id = ?`,
		sha, size, model.DocTextPending, time.Now().UTC(), id)
	return err
}
