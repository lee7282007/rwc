package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// The wiki: pages AI tools write about the owner's people, trips, places and
// projects, distilled from the raw data, so what one conversation found is
// there for the next. Every write is kept in wiki_revisions, and a write must
// name the rev it started from, so two tools on two computers editing the
// same page cannot silently overwrite each other.

func (db *DB) migrateWiki() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS wiki_pages (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_user_id  TEXT NOT NULL DEFAULT '',
			slug           TEXT NOT NULL,
			title          TEXT NOT NULL,
			kind           TEXT NOT NULL,
			body           TEXT NOT NULL,
			sources        TEXT NOT NULL DEFAULT '[]',
			rev            INTEGER NOT NULL,
			updated_by     TEXT NOT NULL DEFAULT '',
			created_at     DATETIME NOT NULL,
			updated_at     DATETIME NOT NULL,
			UNIQUE (owner_user_id, slug)
		);
		CREATE INDEX IF NOT EXISTS idx_wiki_pages_owner ON wiki_pages(owner_user_id, updated_at DESC);
		CREATE TABLE IF NOT EXISTS wiki_revisions (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_user_id  TEXT NOT NULL DEFAULT '',
			slug           TEXT NOT NULL,
			rev            INTEGER NOT NULL,
			title          TEXT NOT NULL,
			kind           TEXT NOT NULL,
			body           TEXT NOT NULL,
			sources        TEXT NOT NULL DEFAULT '[]',
			author         TEXT NOT NULL DEFAULT '',
			deleted        INTEGER NOT NULL DEFAULT 0,
			created_at     DATETIME NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_wiki_revisions_slug ON wiki_revisions(owner_user_id, slug, rev);
	`)
	return err
}

var (
	// ErrWikiNotFound: owner has no page with that slug.
	ErrWikiNotFound = errors.New("wiki page not found")
	// ErrWikiConflict: the page is not at the rev the write started from;
	// someone else wrote it in between, or it was created or removed.
	ErrWikiConflict = errors.New("wiki page changed since it was read")
)

const wikiColumns = `id, slug, title, kind, body, sources, owner_user_id, rev, updated_by, created_at, updated_at`

func scanWikiPage(row interface{ Scan(...any) error }) (*model.WikiPage, error) {
	p := &model.WikiPage{}
	var sources string
	if err := row.Scan(&p.ID, &p.Slug, &p.Title, &p.Kind, &p.Body, &sources, &p.OwnerUserID,
		&p.Rev, &p.UpdatedBy, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	p.Sources = decodeWikiSources(sources)
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	return p, nil
}

func decodeWikiSources(s string) []string {
	out := []string{}
	_ = json.Unmarshal([]byte(s), &out) // a broken column reads as no sources
	return out
}

func encodeWikiSources(sources []string) string {
	if sources == nil {
		sources = []string{}
	}
	b, _ := json.Marshal(sources)
	return string(b)
}

// GetWikiPage returns owner's page slug; ErrWikiNotFound when there is none.
func (db *DB) GetWikiPage(owner, slug string) (*model.WikiPage, error) {
	p, err := scanWikiPage(db.conn.QueryRow(`SELECT `+wikiColumns+` FROM wiki_pages
		WHERE owner_user_id = ? AND slug = ?`, owner, slug))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrWikiNotFound
	}
	return p, err
}

// WriteWikiPage creates or replaces owner's page p.Slug as author. baseRev is
// the rev the writer read: 0 to create a page that does not exist yet. When
// the page is at another rev it returns the page as it is (nil when there is
// none) with ErrWikiConflict. A page created again after it was removed
// carries on from its last rev.
func (db *DB) WriteWikiPage(p *model.WikiPage, owner, author string, baseRev int) (*model.WikiPage, error) {
	now := time.Now().UTC()
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var cur int
	err = tx.QueryRow(`SELECT rev FROM wiki_pages WHERE owner_user_id = ? AND slug = ?`, owner, p.Slug).Scan(&cur)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if cur != baseRev {
		tx.Rollback() // free the one connection before reading the page
		return db.wikiConflict(owner, p.Slug)
	}
	next := cur + 1
	sources := encodeWikiSources(p.Sources)
	if exists {
		_, err = tx.Exec(`UPDATE wiki_pages SET title = ?, kind = ?, body = ?, sources = ?, rev = ?,
			updated_by = ?, updated_at = ? WHERE owner_user_id = ? AND slug = ?`,
			p.Title, p.Kind, p.Body, sources, next, author, now, owner, p.Slug)
	} else {
		var last int
		if err := tx.QueryRow(`SELECT COALESCE(MAX(rev), 0) FROM wiki_revisions WHERE owner_user_id = ? AND slug = ?`,
			owner, p.Slug).Scan(&last); err != nil {
			return nil, err
		}
		next = last + 1
		_, err = tx.Exec(`INSERT INTO wiki_pages (owner_user_id, slug, title, kind, body, sources, rev, updated_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			owner, p.Slug, p.Title, p.Kind, p.Body, sources, next, author, now, now)
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO wiki_revisions (owner_user_id, slug, rev, title, kind, body, sources, author, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, owner, p.Slug, next, p.Title, p.Kind, p.Body, sources, author, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return db.GetWikiPage(owner, p.Slug)
}

func (db *DB) wikiConflict(owner, slug string) (*model.WikiPage, error) {
	p, err := db.GetWikiPage(owner, slug)
	if errors.Is(err, ErrWikiNotFound) {
		return nil, ErrWikiConflict
	}
	if err != nil {
		return nil, err
	}
	return p, ErrWikiConflict
}

// DeleteWikiPage removes owner's page slug as author, keeping its last content
// in a revision marked deleted. baseRev works as in WriteWikiPage.
func (db *DB) DeleteWikiPage(owner, slug, author string, baseRev int) (*model.WikiPage, error) {
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	p, err := scanWikiPage(tx.QueryRow(`SELECT `+wikiColumns+` FROM wiki_pages
		WHERE owner_user_id = ? AND slug = ?`, owner, slug))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrWikiNotFound
	}
	if err != nil {
		return nil, err
	}
	if p.Rev != baseRev {
		return p, ErrWikiConflict
	}
	if _, err := tx.Exec(`INSERT INTO wiki_revisions (owner_user_id, slug, rev, title, kind, body, sources, author, deleted, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`, owner, slug, p.Rev+1, p.Title, p.Kind, p.Body,
		encodeWikiSources(p.Sources), author, time.Now().UTC()); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM wiki_pages WHERE id = ?`, p.ID); err != nil {
		return nil, err
	}
	return p, tx.Commit()
}

// WikiFilter narrows ListWikiPages.
type WikiFilter struct {
	Owner string
	Kind  string // "" for every kind
	Limit int
}

// ListWikiPages returns owner's pages, most recently written first.
func (db *DB) ListWikiPages(f WikiFilter) ([]*model.WikiPage, error) {
	query := `SELECT ` + wikiColumns + ` FROM wiki_pages WHERE owner_user_id = ?`
	args := []any{f.Owner}
	if f.Kind != "" {
		query += ` AND kind = ?`
		args = append(args, f.Kind)
	}
	query += ` ORDER BY updated_at DESC, id DESC`
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	return db.queryWikiPages(query, args...)
}

func (db *DB) queryWikiPages(query string, args ...any) ([]*model.WikiPage, error) {
	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*model.WikiPage{}
	for rows.Next() {
		p, err := scanWikiPage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// likeWiki makes s a LIKE pattern matching itself anywhere, with \ escaping.
func likeWiki(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

// SearchWikiPages returns owner's pages holding every word of query in the
// slug, title, body or sources: pages whose slug or title holds the first
// word first, then the most recently written. A wiki is small enough to scan.
func (db *DB) SearchWikiPages(owner, query string, limit int) ([]*model.WikiPage, error) {
	words := strings.Fields(query)
	if len(words) == 0 {
		return []*model.WikiPage{}, nil
	}
	q := `SELECT ` + wikiColumns + ` FROM wiki_pages WHERE owner_user_id = ?`
	args := []any{owner}
	for _, w := range words {
		pat := likeWiki(w)
		q += ` AND (slug LIKE ? ESCAPE '\' OR title LIKE ? ESCAPE '\' OR body LIKE ? ESCAPE '\' OR sources LIKE ? ESCAPE '\')`
		args = append(args, pat, pat, pat, pat)
	}
	first := likeWiki(words[0])
	q += ` ORDER BY (slug LIKE ? ESCAPE '\' OR title LIKE ? ESCAPE '\') DESC, updated_at DESC, id DESC`
	args = append(args, first, first)
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	return db.queryWikiPages(q, args...)
}

// WikiBacklinks returns owner's other pages that link to slug, as [[slug]] or
// [[slug|text]], most recently written first.
func (db *DB) WikiBacklinks(owner, slug string) ([]*model.WikiPage, error) {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	link := "[[" + r.Replace(slug)
	return db.queryWikiPages(`SELECT `+wikiColumns+` FROM wiki_pages
		WHERE owner_user_id = ? AND slug != ? AND (body LIKE ? ESCAPE '\' OR body LIKE ? ESCAPE '\')
		ORDER BY updated_at DESC, id DESC`, owner, slug, "%"+link+"]]%", "%"+link+"|%")
}

// WikiRevisions returns every write of owner's page slug, newest first,
// removals included and after the page is gone.
func (db *DB) WikiRevisions(owner, slug string) ([]model.WikiRevision, error) {
	rows, err := db.conn.Query(`SELECT rev, title, kind, body, sources, author, deleted, created_at
		FROM wiki_revisions WHERE owner_user_id = ? AND slug = ? ORDER BY rev DESC, id DESC`, owner, slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.WikiRevision{}
	for rows.Next() {
		var r model.WikiRevision
		var sources string
		if err := rows.Scan(&r.Rev, &r.Title, &r.Kind, &r.Body, &sources, &r.Author, &r.Deleted, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Sources = decodeWikiSources(sources)
		r.CreatedAt = r.CreatedAt.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}
