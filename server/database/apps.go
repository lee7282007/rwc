package database

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/apps"
	"github.com/lee7282007/rwc/server/model"
)

// 应用: web pages that can take a tab in the phone app. Each write of an
// app is a version holding its whole file list; file bytes are stored once
// by sha256, so versions that share files share them. An app's own data is
// a key-value store of JSON values. Everything is per owner account.

func (db *DB) migrateApps() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS apps (
			owner_user_id  TEXT NOT NULL DEFAULT '',
			id             TEXT NOT NULL,
			source         TEXT NOT NULL DEFAULT 'local',
			live_rev       INTEGER NOT NULL DEFAULT 0,
			latest_rev     INTEGER NOT NULL DEFAULT 0,
			enabled        INTEGER NOT NULL DEFAULT 1,
			granted        TEXT NOT NULL DEFAULT '[]',
			created_at     DATETIME NOT NULL,
			updated_at     DATETIME NOT NULL,
			PRIMARY KEY (owner_user_id, id)
		);
		CREATE TABLE IF NOT EXISTS app_versions (
			owner_user_id  TEXT NOT NULL DEFAULT '',
			app_id         TEXT NOT NULL,
			rev            INTEGER NOT NULL,
			manifest       TEXT NOT NULL,
			files          TEXT NOT NULL,
			created_by     TEXT NOT NULL DEFAULT '',
			created_at     DATETIME NOT NULL,
			PRIMARY KEY (owner_user_id, app_id, rev)
		);
		CREATE TABLE IF NOT EXISTS app_blobs (
			sha256  TEXT PRIMARY KEY,
			data    BLOB NOT NULL
		);
		CREATE TABLE IF NOT EXISTS app_kv (
			owner_user_id  TEXT NOT NULL DEFAULT '',
			app_id         TEXT NOT NULL,
			key            TEXT NOT NULL,
			value          TEXT NOT NULL,
			updated_at     DATETIME NOT NULL,
			PRIMARY KEY (owner_user_id, app_id, key)
		);
		CREATE TABLE IF NOT EXISTS app_errors (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_user_id  TEXT NOT NULL DEFAULT '',
			app_id         TEXT NOT NULL,
			method         TEXT NOT NULL,
			code           TEXT NOT NULL,
			message        TEXT NOT NULL,
			created_at     DATETIME NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_app_errors_app ON app_errors(owner_user_id, app_id, id);
		CREATE TABLE IF NOT EXISTS tab_layouts (
			owner_user_id  TEXT PRIMARY KEY,
			layout         TEXT NOT NULL,
			updated_at     DATETIME NOT NULL
		);
	`)
	return err
}

var (
	ErrAppNotFound = errors.New("app not found")
	// ErrAppDataFull is a write that would take an app's data past
	// apps.MaxDataSize.
	ErrAppDataFull = errors.New("app data full")
)

// AppProblem is a change the app rules refuse; Msg is for whoever made it,
// a person or an AI tool.
type AppProblem struct{ Msg string }

func (e *AppProblem) Error() string { return e.Msg }

func appProblem(format string, a ...any) error { return &AppProblem{Msg: fmt.Sprintf(format, a...)} }

// AppWrite is one write of an app: its manifest, the files added or
// replaced, and the files removed; every other file of the latest version
// carries over.
type AppWrite struct {
	Manifest  model.AppManifest
	Files     map[string][]byte
	Delete    []string
	CreatedBy string
	// Source is recorded for a new app: local, package or market.
	Source string
}

func blobSum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

type querier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func appVersion(q querier, owner, id string, rev int) (*model.AppVersion, error) {
	v := &model.AppVersion{AppID: id, Rev: rev}
	var manifest, files string
	err := q.QueryRow(`SELECT manifest, files, created_by, created_at FROM app_versions
		WHERE owner_user_id = ? AND app_id = ? AND rev = ?`, owner, id, rev).
		Scan(&manifest, &files, &v.CreatedBy, &v.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAppNotFound
	}
	if err != nil {
		return nil, err
	}
	v.CreatedAt = v.CreatedAt.UTC()
	if err := json.Unmarshal([]byte(manifest), &v.Manifest); err != nil {
		return nil, err
	}
	return v, json.Unmarshal([]byte(files), &v.Files)
}

// WriteAppVersion stores a new version of an app, creating the app on its
// first write. The version goes live at once when it needs nothing the
// owner has not agreed to; otherwise it waits (App.Pending) and the version
// before keeps running. An *AppProblem says what the rules refuse.
func (db *DB) WriteAppVersion(owner string, w AppWrite) (*model.App, *model.AppVersion, error) {
	if msg := apps.CheckManifest(&w.Manifest); msg != "" {
		return nil, nil, &AppProblem{Msg: msg}
	}
	for p, data := range w.Files {
		if !apps.ValidPath(p) {
			return nil, nil, appProblem("文件路径不合法：%q（只用字母、数字、_-. 和 /，不能以 . 开头）", p)
		}
		if len(data) > apps.MaxFileSize {
			return nil, nil, appProblem("%s 太大（单个文件最多 %d MB）", p, apps.MaxFileSize>>20)
		}
	}
	id := w.Manifest.ID
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	var latest, live int
	var grantedJSON string
	err = tx.QueryRow(`SELECT latest_rev, live_rev, granted FROM apps WHERE owner_user_id = ? AND id = ?`, owner, id).
		Scan(&latest, &live, &grantedJSON)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		source := w.Source
		if source == "" {
			source = "local"
		}
		grantedJSON = "[]"
		if _, err := tx.Exec(`INSERT INTO apps (owner_user_id, id, source, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
			owner, id, source, now, now); err != nil {
			return nil, nil, err
		}
	case err != nil:
		return nil, nil, err
	}

	files := map[string]model.AppFile{}
	if latest > 0 {
		prev, err := appVersion(tx, owner, id, latest)
		if err != nil {
			return nil, nil, err
		}
		for _, f := range prev.Files {
			files[f.Path] = f
		}
	}
	for _, p := range w.Delete {
		delete(files, strings.TrimSpace(p))
	}
	for p, data := range w.Files {
		sum := blobSum(data)
		if _, err := tx.Exec(`INSERT OR IGNORE INTO app_blobs (sha256, data) VALUES (?, ?)`, sum, data); err != nil {
			return nil, nil, err
		}
		files[p] = model.AppFile{Path: p, SHA256: sum, Size: int64(len(data))}
	}
	list := make([]model.AppFile, 0, len(files))
	for _, f := range files {
		list = append(list, f)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	if msg := apps.CheckFiles(w.Manifest, list); msg != "" {
		return nil, nil, &AppProblem{Msg: msg}
	}

	rev := latest + 1
	manifestJSON, _ := json.Marshal(w.Manifest)
	filesJSON, _ := json.Marshal(list)
	if _, err := tx.Exec(`INSERT INTO app_versions (owner_user_id, app_id, rev, manifest, files, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, owner, id, rev, string(manifestJSON), string(filesJSON), w.CreatedBy, now); err != nil {
		return nil, nil, err
	}
	var granted []string
	_ = json.Unmarshal([]byte(grantedJSON), &granted)
	if len(apps.Missing(apps.Required(w.Manifest), granted)) == 0 {
		live = rev
	}
	if _, err := tx.Exec(`UPDATE apps SET latest_rev = ?, live_rev = ?, updated_at = ? WHERE owner_user_id = ? AND id = ?`,
		rev, live, now, owner, id); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	app, err := db.GetApp(owner, id)
	if err != nil {
		return nil, nil, err
	}
	ver, err := db.GetAppVersion(owner, id, rev)
	return app, ver, err
}

// GetApp returns one app with its running version's manifest and, when the
// newest version waits on the owner's agreement, that version.
func (db *DB) GetApp(owner, id string) (*model.App, error) {
	a := &model.App{ID: id}
	var granted string
	var enabled int
	err := db.conn.QueryRow(`SELECT source, live_rev, latest_rev, enabled, granted, created_at, updated_at
		FROM apps WHERE owner_user_id = ? AND id = ?`, owner, id).
		Scan(&a.Source, &a.Rev, &a.LatestRev, &enabled, &granted, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAppNotFound
	}
	if err != nil {
		return nil, err
	}
	a.Enabled = enabled != 0
	a.CreatedAt, a.UpdatedAt = a.CreatedAt.UTC(), a.UpdatedAt.UTC()
	a.Granted = []string{}
	_ = json.Unmarshal([]byte(granted), &a.Granted)
	if a.Rev > 0 {
		v, err := appVersion(db.conn, owner, id, a.Rev)
		if err != nil {
			return nil, err
		}
		a.Manifest = &v.Manifest
	}
	if a.LatestRev > a.Rev {
		v, err := appVersion(db.conn, owner, id, a.LatestRev)
		if err != nil {
			return nil, err
		}
		if needs := apps.Missing(apps.Required(v.Manifest), a.Granted); len(needs) > 0 {
			a.Pending = &model.AppPending{Rev: v.Rev, Manifest: v.Manifest, Needs: needs, CreatedBy: v.CreatedBy}
		}
	}
	return a, nil
}

// ListApps returns owner's apps, oldest first.
func (db *DB) ListApps(owner string) ([]*model.App, error) {
	rows, err := db.conn.Query(`SELECT id FROM apps WHERE owner_user_id = ? ORDER BY created_at, id`, owner)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	out := make([]*model.App, 0, len(ids))
	for _, id := range ids {
		a, err := db.GetApp(owner, id)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// GetAppVersion returns one version of an app with its file list.
func (db *DB) GetAppVersion(owner, id string, rev int) (*model.AppVersion, error) {
	return appVersion(db.conn, owner, id, rev)
}

// ListAppVersions returns an app's versions, newest first, without files.
func (db *DB) ListAppVersions(owner, id string, limit int) ([]model.AppVersion, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := db.conn.Query(`SELECT rev, manifest, created_by, created_at FROM app_versions
		WHERE owner_user_id = ? AND app_id = ? ORDER BY rev DESC LIMIT ?`, owner, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.AppVersion
	for rows.Next() {
		v := model.AppVersion{AppID: id}
		var manifest string
		if err := rows.Scan(&v.Rev, &manifest, &v.CreatedBy, &v.CreatedAt); err != nil {
			return nil, err
		}
		v.CreatedAt = v.CreatedAt.UTC()
		_ = json.Unmarshal([]byte(manifest), &v.Manifest)
		out = append(out, v)
	}
	return out, rows.Err()
}

// AppFileData returns one file of an app version; ErrAppNotFound when the
// version has no such file.
func (db *DB) AppFileData(owner, id string, rev int, path string) ([]byte, model.AppFile, error) {
	v, err := db.GetAppVersion(owner, id, rev)
	if err != nil {
		return nil, model.AppFile{}, err
	}
	for _, f := range v.Files {
		if f.Path != path {
			continue
		}
		var data []byte
		err := db.conn.QueryRow(`SELECT data FROM app_blobs WHERE sha256 = ?`, f.SHA256).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, f, ErrAppNotFound
		}
		return data, f, err
	}
	return nil, model.AppFile{}, ErrAppNotFound
}

// SetAppGrants records what the owner agrees to, replacing what they agreed
// to before. With rev > 0 that version also goes live, provided the grants
// cover it.
func (db *DB) SetAppGrants(owner, id string, granted []string, rev int) (*model.App, error) {
	a, err := db.GetApp(owner, id)
	if err != nil {
		return nil, err
	}
	granted = apps.CleanGrants(granted)
	live := a.Rev
	if rev > 0 {
		v, err := db.GetAppVersion(owner, id, rev)
		if err != nil {
			return nil, err
		}
		if needs := apps.Missing(apps.Required(v.Manifest), granted); len(needs) > 0 {
			return nil, appProblem("第 %d 版还需要同意：%s", rev, strings.Join(needs, "、"))
		}
		live = rev
	}
	g, _ := json.Marshal(granted)
	if _, err := db.conn.Exec(`UPDATE apps SET granted = ?, live_rev = ?, updated_at = ? WHERE owner_user_id = ? AND id = ?`,
		string(g), live, time.Now().UTC(), owner, id); err != nil {
		return nil, err
	}
	return db.GetApp(owner, id)
}

// RollbackApp runs the newest version older than the running one that
// needs nothing more than the owner agreed to.
func (db *DB) RollbackApp(owner, id string) (*model.App, error) {
	a, err := db.GetApp(owner, id)
	if err != nil {
		return nil, err
	}
	for rev := a.Rev - 1; rev >= 1; rev-- {
		v, err := db.GetAppVersion(owner, id, rev)
		if errors.Is(err, ErrAppNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if len(apps.Missing(apps.Required(v.Manifest), a.Granted)) > 0 {
			continue
		}
		if _, err := db.conn.Exec(`UPDATE apps SET live_rev = ?, updated_at = ? WHERE owner_user_id = ? AND id = ?`,
			rev, time.Now().UTC(), owner, id); err != nil {
			return nil, err
		}
		return db.GetApp(owner, id)
	}
	return nil, appProblem("没有更早的可用版本")
}

// SetAppEnabled turns an app on or off; an app turned off leaves the tab
// layout.
func (db *DB) SetAppEnabled(owner, id string, enabled bool) (*model.App, error) {
	on := 0
	if enabled {
		on = 1
	}
	res, err := db.conn.Exec(`UPDATE apps SET enabled = ?, updated_at = ? WHERE owner_user_id = ? AND id = ?`,
		on, time.Now().UTC(), owner, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrAppNotFound
	}
	if !enabled {
		if err := db.dropAppTab(owner, id); err != nil {
			return nil, err
		}
	}
	return db.GetApp(owner, id)
}

// DeleteApp removes an app with every version, its data and its tab.
func (db *DB) DeleteApp(owner, id string) error {
	res, err := db.conn.Exec(`DELETE FROM apps WHERE owner_user_id = ? AND id = ?`, owner, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAppNotFound
	}
	for _, q := range []string{
		`DELETE FROM app_versions WHERE owner_user_id = ? AND app_id = ?`,
		`DELETE FROM app_kv WHERE owner_user_id = ? AND app_id = ?`,
		`DELETE FROM app_errors WHERE owner_user_id = ? AND app_id = ?`,
	} {
		if _, err := db.conn.Exec(q, owner, id); err != nil {
			return err
		}
	}
	if err := db.dropAppTab(owner, id); err != nil {
		return err
	}
	return db.gcAppBlobs()
}

// gcAppBlobs deletes file bytes no version refers to any more.
func (db *DB) gcAppBlobs() error {
	rows, err := db.conn.Query(`SELECT files FROM app_versions`)
	if err != nil {
		return err
	}
	used := map[string]bool{}
	for rows.Next() {
		var files string
		if err := rows.Scan(&files); err != nil {
			rows.Close()
			return err
		}
		var list []model.AppFile
		_ = json.Unmarshal([]byte(files), &list)
		for _, f := range list {
			used[f.SHA256] = true
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	rows, err = db.conn.Query(`SELECT sha256 FROM app_blobs`)
	if err != nil {
		return err
	}
	var unused []string
	for rows.Next() {
		var sum string
		if err := rows.Scan(&sum); err != nil {
			rows.Close()
			return err
		}
		if !used[sum] {
			unused = append(unused, sum)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, sum := range unused {
		if _, err := db.conn.Exec(`DELETE FROM app_blobs WHERE sha256 = ?`, sum); err != nil {
			return err
		}
	}
	return nil
}

// --- an app's own data ---

// AppKVGet returns one value; ok is false when the key is not set.
func (db *DB) AppKVGet(owner, id, key string) (json.RawMessage, bool, error) {
	var v string
	err := db.conn.QueryRow(`SELECT value FROM app_kv WHERE owner_user_id = ? AND app_id = ? AND key = ?`,
		owner, id, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return json.RawMessage(v), true, nil
}

// AppKVSet sets one value, refusing with ErrAppDataFull a write that would
// take the app's data past apps.MaxDataSize.
func (db *DB) AppKVSet(owner, id, key string, value json.RawMessage) error {
	var others int64
	if err := db.conn.QueryRow(`SELECT COALESCE(SUM(length(key) + length(value)), 0) FROM app_kv
		WHERE owner_user_id = ? AND app_id = ? AND key <> ?`, owner, id, key).Scan(&others); err != nil {
		return err
	}
	if others+int64(len(key)+len(value)) > apps.MaxDataSize {
		return ErrAppDataFull
	}
	_, err := db.conn.Exec(`INSERT INTO app_kv (owner_user_id, app_id, key, value, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(owner_user_id, app_id, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		owner, id, key, string(value), time.Now().UTC())
	return err
}

// AppKVRemove removes one key; removing a key that is not set is fine.
func (db *DB) AppKVRemove(owner, id, key string) error {
	_, err := db.conn.Exec(`DELETE FROM app_kv WHERE owner_user_id = ? AND app_id = ? AND key = ?`, owner, id, key)
	return err
}

// AppKVList returns the keys starting with prefix, in key order, with their
// values when withValues.
func (db *DB) AppKVList(owner, id, prefix string, limit int, withValues bool) ([]model.AppKV, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	cols := `key, '', updated_at`
	if withValues {
		cols = `key, value, updated_at`
	}
	rows, err := db.conn.Query(`SELECT `+cols+` FROM app_kv
		WHERE owner_user_id = ? AND app_id = ? AND substr(key, 1, ?) = ?
		ORDER BY key LIMIT ?`, owner, id, len(prefix), prefix, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AppKV{}
	for rows.Next() {
		var kv model.AppKV
		var v string
		if err := rows.Scan(&kv.Key, &v, &kv.UpdatedAt); err != nil {
			return nil, err
		}
		kv.UpdatedAt = kv.UpdatedAt.UTC()
		if withValues {
			kv.Value = json.RawMessage(v)
		}
		out = append(out, kv)
	}
	return out, rows.Err()
}

// --- what went wrong, for whoever debugs the app ---

// LogAppError records a failed call, keeping an app's latest 100.
func (db *DB) LogAppError(owner, id, method, code, message string) error {
	if len(message) > 500 {
		message = message[:500]
	}
	if _, err := db.conn.Exec(`INSERT INTO app_errors (owner_user_id, app_id, method, code, message, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, owner, id, method, code, message, time.Now().UTC()); err != nil {
		return err
	}
	_, err := db.conn.Exec(`DELETE FROM app_errors WHERE owner_user_id = ? AND app_id = ? AND id <=
		(SELECT id FROM app_errors WHERE owner_user_id = ? AND app_id = ? ORDER BY id DESC LIMIT 1 OFFSET 100)`,
		owner, id, owner, id)
	return err
}

// RecentAppErrors returns an app's latest failed calls, newest first.
func (db *DB) RecentAppErrors(owner, id string, n int) ([]model.AppError, error) {
	rows, err := db.conn.Query(`SELECT method, code, message, created_at FROM app_errors
		WHERE owner_user_id = ? AND app_id = ? ORDER BY id DESC LIMIT ?`, owner, id, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.AppError
	for rows.Next() {
		var e model.AppError
		if err := rows.Scan(&e.Method, &e.Code, &e.Message, &e.At); err != nil {
			return nil, err
		}
		e.At = e.At.UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- the phone's tabs ---

// TabLayout returns owner's tabs besides 我的, apps.DefaultTabs when none
// was set.
func (db *DB) TabLayout(owner string) ([]string, error) {
	var layout string
	err := db.conn.QueryRow(`SELECT layout FROM tab_layouts WHERE owner_user_id = ?`, owner).Scan(&layout)
	if errors.Is(err, sql.ErrNoRows) {
		return append([]string{}, apps.DefaultTabs...), nil
	}
	if err != nil {
		return nil, err
	}
	var tabs []string
	if json.Unmarshal([]byte(layout), &tabs) != nil || len(tabs) == 0 {
		return append([]string{}, apps.DefaultTabs...), nil
	}
	return tabs, nil
}

// SetTabLayout stores owner's tabs; the caller checks them (apps.CheckTabs).
func (db *DB) SetTabLayout(owner string, tabs []string) error {
	b, _ := json.Marshal(tabs)
	_, err := db.conn.Exec(`INSERT INTO tab_layouts (owner_user_id, layout, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(owner_user_id) DO UPDATE SET layout = excluded.layout, updated_at = excluded.updated_at`,
		owner, string(b), time.Now().UTC())
	return err
}

// dropAppTab takes an app out of owner's tabs, back to the default layout
// when it was the only one.
func (db *DB) dropAppTab(owner, id string) error {
	tabs, err := db.TabLayout(owner)
	if err != nil {
		return err
	}
	kept := []string{}
	for _, t := range tabs {
		if t != "app:"+id {
			kept = append(kept, t)
		}
	}
	if len(kept) == len(tabs) {
		return nil
	}
	if len(kept) == 0 {
		kept = append(kept, apps.DefaultTabs...)
	}
	return db.SetTabLayout(owner, kept)
}
