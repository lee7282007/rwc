package faces

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/sqlitesnap"
)

// faceTables are the face index's tables, in DDL order.
var faceTables = []string{"face_meta", "face_analysis", "faces", "face_assign", "face_groups", "group_redirects", "avatar_faces"}

func openTestFaceIndex(t *testing.T) *Index {
	t.Helper()
	x, err := OpenIndex(t.TempDir())
	if err != nil {
		t.Fatalf("OpenIndex: %v", err)
	}
	t.Cleanup(func() { x.Close() })
	return x
}

// faceRowCount is how many rows table holds.
func faceRowCount(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// dumpFaceTable is every row of table as text, in rowid order.
func dumpFaceTable(t *testing.T, db *sql.DB, table string) string {
	t.Helper()
	rows, err := db.Query(`SELECT * FROM ` + table + ` ORDER BY rowid`)
	if err != nil {
		t.Fatalf("dump %s: %v", table, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				v = fmt.Sprintf("%x", b)
			}
			fmt.Fprintf(&out, "%s=%v ", cols[i], v)
		}
		out.WriteString("\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// fillEveryFaceTable puts a row for photoID in every table, as a detected,
// grouped and avatar-matched index has them (the rows not tied to a photo
// are the same each time).
func fillEveryFaceTable(t *testing.T, x *Index, photoID string) {
	t.Helper()
	emb := string(make([]byte, 2*EmbeddingDim))
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT OR REPLACE INTO face_meta (key, value) VALUES ('group_seq', '8'), ('clustered_at', '1790000000')`, nil},
		{`INSERT INTO face_analysis (photo_id, status, pipeline, face_count, width, height, front_camera, analyzed_at)
			VALUES (?, 'done', 'apple-vision-r3|auraface-v1|arcface5-112-r2', 1, 1080, 810, 1, 1790000000)`, []any{photoID}},
		{`INSERT INTO faces (photo_id, x, y, w, h, landmarks, confidence, quality, roll, yaw, pitch, width_px, norm, space, embedding)
			VALUES (?, 0.41, 0.22, 0.12, 0.16, '[[0.44,0.27],[0.5,0.27],[0.47,0.31],[0.45,0.34],[0.49,0.34]]', 0.99, 0.52, -3.1, 8.4, -2, 129.6, 20.1, 'auraface-v1', ?)`,
			[]any{photoID, []byte(emb)}},
		{`INSERT INTO face_assign (face_id, cluster_id, ident, how, score) SELECT face_id, face_id, 'g-' || (100 + face_id), 'core', 0.83 FROM faces WHERE photo_id = ?`, []any{photoID}},
		{`INSERT INTO face_groups (cluster_id, group_id, core, support, cover_face, exemplars) SELECT face_id, 100 + face_id, 1, 1, face_id, '[' || face_id || ']' FROM faces WHERE photo_id = ?`, []any{photoID}},
		{`INSERT OR REPLACE INTO group_redirects (old_group, new_group) VALUES (3, 101)`, nil},
		{`INSERT OR REPLACE INTO avatar_faces (contact_id, fingerprint, pipeline, status, embedding, analyzed_at) VALUES (12, 'fp-12', 'apple-vision-r3|auraface-v1|arcface5-112-r2', 'face', ?, 1790000000)`, []any{[]byte(emb)}},
	} {
		if _, err := x.DB().Exec(q.sql, q.args...); err != nil {
			t.Fatalf("fill: %v", err)
		}
	}
}

func TestOpenIndexCreatesEveryTable(t *testing.T) {
	x := openTestFaceIndex(t)
	for _, table := range faceTables {
		var n int
		if err := x.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil || n != 1 {
			t.Fatalf("table %s missing (%d, %v)", table, n, err)
		}
	}
}

// openIndex sets WAL and busy_timeout with an explicit PRAGMA Exec after
// open, not through DSN params the vendored driver would ignore.
func TestOpenIndexAppliesWALAndBusyTimeout(t *testing.T) {
	x := openTestFaceIndex(t)
	var mode string
	if err := x.DB().QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode = %q, %v; want wal", mode, err)
	}
	var timeout int
	if err := x.DB().QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 5000 {
		t.Errorf("busy_timeout = %d, %v; want 5000", timeout, err)
	}
}

// A file that is not a database is moved aside and a fresh index created:
// everything in it can be rebuilt from the photos.
func TestOpenIndexMovesACorruptFileAside(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "faces_index.db"), []byte(strings.Repeat("not a database ", 400)), 0600); err != nil {
		t.Fatal(err)
	}
	x, err := OpenIndex(dir)
	if err != nil {
		t.Fatalf("OpenIndex over a corrupt file: %v", err)
	}
	defer x.Close()
	if aside, _ := filepath.Glob(filepath.Join(dir, "faces_index.db.corrupt-*")); len(aside) != 1 {
		t.Fatalf("corrupt file not moved aside: %v", aside)
	}
	if n := faceRowCount(t, x.DB(), "face_analysis"); n != 0 {
		t.Fatalf("fresh index has %d analysis rows", n)
	}
}

func TestMetaReadsWhatSetMetaWrote(t *testing.T) {
	x := openTestFaceIndex(t)
	if v, err := x.Meta("group_seq"); err != nil || v != "" {
		t.Fatalf("Meta of an absent key = %q, %v; want \"\"", v, err)
	}
	gen := x.Gen()
	for _, v := range []string{"1", "42"} {
		if err := x.SetMeta("group_seq", v); err != nil {
			t.Fatal(err)
		}
		if got, err := x.Meta("group_seq"); err != nil || got != v {
			t.Fatalf("Meta = %q, %v; want %q", got, err, v)
		}
	}
	if x.Gen() != gen+2 {
		t.Fatalf("Gen = %d after two writes from %d", x.Gen(), gen)
	}
}

// Deleting the face index wipes it in place: the open connection stays
// usable, the file still opens, and face ids are never handed out again.
func TestWipeEmptiesEveryTable(t *testing.T) {
	dir := t.TempDir()
	x, err := OpenIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	fillEveryFaceTable(t, x, "p1")
	var lastID int64
	if err := x.DB().QueryRow(`SELECT max(face_id) FROM faces`).Scan(&lastID); err != nil {
		t.Fatal(err)
	}
	gen := x.Gen()
	if err := x.Wipe(); err != nil {
		t.Fatalf("Wipe: %v", err)
	}
	for _, table := range faceTables {
		if n := faceRowCount(t, x.DB(), table); n != 0 {
			t.Errorf("%s has %d rows after Wipe", table, n)
		}
	}
	if x.Gen() == gen {
		t.Error("Gen did not move on Wipe")
	}
	res, err := x.DB().Exec(`INSERT INTO faces (photo_id, x, y, w, h) VALUES ('p2', 0.1, 0.1, 0.2, 0.2)`)
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := res.LastInsertId(); id <= lastID {
		t.Fatalf("a face after Wipe got id %d, at or below the wiped %d", id, lastID)
	}
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := OpenIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if aside, _ := filepath.Glob(filepath.Join(dir, "faces_index.db.corrupt-*")); len(aside) != 0 {
		t.Fatalf("the wiped index did not reopen cleanly: %v", aside)
	}
}

// Restore may only fill an index that has never analysed a photo and was
// not deleted by the user.
func TestRestorable(t *testing.T) {
	x := openTestFaceIndex(t)
	if ok, err := x.Restorable(); err != nil || !ok {
		t.Fatalf("a fresh index: Restorable = %v, %v; want true", ok, err)
	}
	if err := x.SetMeta("wiped_at", "1790000000"); err != nil {
		t.Fatal(err)
	}
	if ok, err := x.Restorable(); err != nil || ok {
		t.Fatalf("after a delete: Restorable = %v, %v; want false", ok, err)
	}

	y := openTestFaceIndex(t)
	if _, err := y.DB().Exec(`INSERT INTO face_analysis (photo_id, status, attempts, analyzed_at) VALUES ('p1', 'failed', 1, 1790000000)`); err != nil {
		t.Fatal(err)
	}
	if ok, err := y.Restorable(); err != nil || ok {
		t.Fatalf("with an analysis row: Restorable = %v, %v; want false", ok, err)
	}
}

// faceSnapshotOf copies x as the hourly snapshot does, staged, to dest.
func faceSnapshotOf(t *testing.T, x *Index, dest string) {
	t.Helper()
	if err := sqlitesnap.SnapshotStaged(x.DB(), t.TempDir(), dest); err != nil {
		t.Fatal(err)
	}
}

// emptyDir fails unless dir holds nothing.
func emptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("%s holds %v, want nothing", dir, names)
	}
}

func TestRestoreFromCopiesEveryTable(t *testing.T) {
	src := openTestFaceIndex(t)
	fillEveryFaceTable(t, src, "p1")
	fillEveryFaceTable(t, src, "p2")
	dest := filepath.Join(t.TempDir(), "ai-index", "faces_index.db")
	faceSnapshotOf(t, src, dest)

	x := openTestFaceIndex(t)
	tmp := filepath.Join(t.TempDir(), "faces-tmp")
	gen := x.Gen()
	restored, err := x.RestoreFrom(dest, tmp)
	if err != nil || !restored {
		t.Fatalf("RestoreFrom = %v, %v; want restored", restored, err)
	}
	for _, table := range faceTables {
		if got, want := dumpFaceTable(t, x.DB(), table), dumpFaceTable(t, src.DB(), table); got != want || got == "" {
			t.Errorf("%s after restore:\n%s\nwant:\n%s", table, got, want)
		}
	}
	if x.Gen() == gen {
		t.Error("Gen did not move on restore")
	}
	emptyDir(t, tmp)
	if ok, _ := x.Restorable(); ok {
		t.Fatal("a restored index is still Restorable")
	}
	var lastID int64
	if err := x.DB().QueryRow(`SELECT max(face_id) FROM faces`).Scan(&lastID); err != nil {
		t.Fatal(err)
	}
	res, err := x.DB().Exec(`INSERT INTO faces (photo_id, x, y, w, h) VALUES ('p3', 0.1, 0.1, 0.2, 0.2)`)
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := res.LastInsertId(); id <= lastID {
		t.Fatalf("a face after the restore got id %d, at or below the restored %d", id, lastID)
	}
}

func TestRestoreFromLeavesTheIndexAloneWhenItShould(t *testing.T) {
	src := openTestFaceIndex(t)
	fillEveryFaceTable(t, src, "p1")
	full := filepath.Join(t.TempDir(), "faces_index.db")
	faceSnapshotOf(t, src, full)

	t.Run("a snapshot with no analysed photo", func(t *testing.T) {
		empty := openTestFaceIndex(t)
		if err := empty.SetMeta("wiped_at", "1790000000"); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(t.TempDir(), "faces_index.db")
		faceSnapshotOf(t, empty, dest)
		x := openTestFaceIndex(t)
		tmp := t.TempDir()
		if restored, err := x.RestoreFrom(dest, tmp); err != nil || restored {
			t.Fatalf("RestoreFrom = %v, %v; want false, nil", restored, err)
		}
		if ok, _ := x.Restorable(); !ok || faceRowCount(t, x.DB(), "face_meta") != 0 {
			t.Fatal("the index changed")
		}
		emptyDir(t, tmp)
	})
	t.Run("a database that is not a face index", func(t *testing.T) {
		dest := filepath.Join(t.TempDir(), "library_index.db")
		db, err := sql.Open("sqlite", dest)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE photo_analysis (photo_id TEXT PRIMARY KEY, status TEXT NOT NULL); INSERT INTO photo_analysis VALUES ('p1', 'done')`); err != nil {
			t.Fatal(err)
		}
		db.Close()
		x := openTestFaceIndex(t)
		tmp := t.TempDir()
		if restored, err := x.RestoreFrom(dest, tmp); err == nil || restored {
			t.Fatalf("RestoreFrom = %v, %v; want an error", restored, err)
		}
		if ok, _ := x.Restorable(); !ok {
			t.Fatal("the index changed")
		}
		emptyDir(t, tmp)
	})
	t.Run("an index that analysed a photo meanwhile", func(t *testing.T) {
		x := openTestFaceIndex(t)
		if _, err := x.DB().Exec(`INSERT INTO face_analysis (photo_id, status, pipeline, analyzed_at) VALUES ('p9', 'done', 'apple-vision-r3|auraface-v1|arcface5-112-r2', 1790000000)`); err != nil {
			t.Fatal(err)
		}
		before := dumpFaceTable(t, x.DB(), "face_analysis")
		tmp := t.TempDir()
		if restored, err := x.RestoreFrom(full, tmp); err != nil || restored {
			t.Fatalf("RestoreFrom = %v, %v; want false, nil", restored, err)
		}
		if after := dumpFaceTable(t, x.DB(), "face_analysis"); after != before || faceRowCount(t, x.DB(), "faces") != 0 {
			t.Fatalf("the index changed: %s", after)
		}
		emptyDir(t, tmp)
	})
	t.Run("an index the user deleted", func(t *testing.T) {
		x := openTestFaceIndex(t)
		if err := x.SetMeta("wiped_at", "1790000000"); err != nil {
			t.Fatal(err)
		}
		if restored, err := x.RestoreFrom(full, t.TempDir()); err != nil || restored {
			t.Fatalf("RestoreFrom = %v, %v; want false, nil", restored, err)
		}
		if faceRowCount(t, x.DB(), "face_analysis") != 0 || faceRowCount(t, x.DB(), "faces") != 0 {
			t.Fatal("deleted faces came back")
		}
	})
}

// DeleteIndex sets wiped_at only after Wipe has committed. The restore phase
// may take the index's one connection in that gap: it then finds an empty
// index with no wiped_at, and must still leave it empty.
func TestRestoreFromNeverFillsAWipedIndex(t *testing.T) {
	src := openTestFaceIndex(t)
	fillEveryFaceTable(t, src, "p1")
	full := filepath.Join(t.TempDir(), "faces_index.db")
	faceSnapshotOf(t, src, full)

	x := openTestFaceIndex(t)
	if err := x.Wipe(); err != nil {
		t.Fatalf("Wipe: %v", err)
	}
	tmp := t.TempDir()
	if restored, err := x.RestoreFrom(full, tmp); err != nil || restored {
		t.Fatalf("RestoreFrom between Wipe and wiped_at = %v, %v; want false, nil", restored, err)
	}
	emptyDir(t, tmp)
	if ok, err := x.Restorable(); err != nil || ok {
		t.Errorf("a wiped index before its wiped_at: Restorable = %v, %v; want false", ok, err)
	}
	if err := x.SetMeta("wiped_at", "1790000000"); err != nil {
		t.Fatal(err)
	}
	for _, table := range faceTables {
		want := 0
		if table == "face_meta" {
			want = 1 // wiped_at
		}
		if n := faceRowCount(t, x.DB(), table); n != want {
			t.Errorf("%s has %d rows after the delete, want %d", table, n, want)
		}
	}
}
