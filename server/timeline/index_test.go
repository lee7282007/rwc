package timeline

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func indexForTest(t *testing.T, dir string) *Index {
	t.Helper()
	x, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { x.Close() })
	return x
}

func columnsForTest(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		t.Fatalf("table_info(%s): %v", table, err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return cols
}

// indexLogForTest captures the standard logger for one test.
func indexLogForTest(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	saved := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(saved) })
	return &buf
}

// The tables and columns of contract §5.1, in declaration order.
var schemaForTest = map[string][]string{
	"meta":             {"key", "value"},
	"sources":          {"source", "state", "first_day", "last_day", "synced_at", "note"},
	"days":             {"day", "photo_items", "photo_shots", "videos", "moments", "gps_items", "away", "away_km", "trip_id", "wx_total", "wx_mine", "wx_private", "wx_private_mine", "wx_group", "wx_group_mine", "wx_private_chats", "wx_group_chats", "transcripts", "recordings", "events", "events_at", "photo_fp", "updated_at"},
	"day_people":       {"day", "person_id", "photos"},
	"day_spots":        {"day", "place_key", "photos"},
	"moments":          {"moment_id", "day", "end_day", "start_at", "end_at", "items", "shots", "videos", "cover_id", "place_key", "shared"},
	"moment_photos":    {"moment_id", "photo_id", "at", "place_key", "people"},
	"moment_people":    {"moment_id", "person_id", "photos"},
	"trips":            {"trip_id", "start_day", "end_day", "days", "bridged_days", "max_km", "photos"},
	"chat_days":        {"chat_id", "day", "kind", "total", "mine", "first_at", "last_at", "segments", "big_segments"},
	"segments":         {"chat_id", "start_local_id", "end_local_id", "day", "end_day", "start_at", "end_at", "kind", "total", "mine", "first_mine", "kinds"},
	"chat_marks":       {"chat_id", "messages", "last_local_id", "last_at"},
	"photo_wechat":     {"photo_id", "chat_id", "local_id", "sent_at"},
	"photo_chat_media": {"photo_id", "chat_id"},
	"transcript_items": {"kind", "media_id", "day", "at", "duration_ms", "status", "chars"},
	"undated_media":    {"month", "chat_id", "images"},
}

func TestOpenCreatesTheSchema(t *testing.T) {
	x := indexForTest(t, t.TempDir())
	if x.Recovered() {
		t.Error("a new index reads as recovered")
	}
	for table, want := range schemaForTest {
		if got := columnsForTest(t, x.DB(), table); !reflect.DeepEqual(got, want) {
			t.Errorf("%s columns = %v\nwant %v", table, got, want)
		}
	}
	// Every table but meta, in contract §5.1 order.
	wantData := []string{"days", "day_people", "day_spots", "moments", "moment_photos", "moment_people", "trips",
		"chat_days", "segments", "chat_marks", "photo_wechat", "photo_chat_media", "transcript_items", "undated_media", "sources"}
	if !reflect.DeepEqual(dataTables, wantData) {
		t.Errorf("dataTables = %v\nwant %v", dataTables, wantData)
	}
	if len(wantData) != len(schemaForTest)-1 {
		t.Errorf("%d data tables, but the schema has %d tables besides meta", len(wantData), len(schemaForTest)-1)
	}
	for _, idx := range []string{"idx_days_trip", "idx_day_people_person", "idx_day_spots_key", "idx_moments_day", "idx_moments_end",
		"idx_trips_start", "idx_chat_days_day", "idx_segments_day", "idx_segments_end", "idx_photo_wechat_chat",
		"idx_photo_chat_media_chat", "idx_transcript_items_day"} {
		var n int
		if err := x.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, idx).Scan(&n); err != nil || n != 1 {
			t.Errorf("index %s missing (%d, %v)", idx, n, err)
		}
	}
	// Open writes no meta: FullReset (Task 3) writes the first rows, so a new
	// index reads as "never built" (state "").
	all, err := x.MetaAll()
	if err != nil || len(all) != 0 {
		t.Errorf("MetaAll of a new index = %v, %v; want empty", all, err)
	}
	if x.Gen() != 0 {
		t.Errorf("Gen of a new index = %d, want 0", x.Gen())
	}
}

// The writer is one WAL connection; the reader is up to four query_only
// connections, each set up by the DSN (a PRAGMA run once would reach one).
func TestOpenGivesOneWriterAndAReadOnlyReader(t *testing.T) {
	x := indexForTest(t, t.TempDir())
	var mode string
	var timeout int
	if err := x.DB().QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("writer journal_mode = %q, %v; want wal", mode, err)
	}
	if err := x.DB().QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil || timeout != 5000 {
		t.Errorf("writer busy_timeout = %d, %v; want 5000", timeout, err)
	}
	if n := x.DB().Stats().MaxOpenConnections; n != 1 {
		t.Errorf("writer MaxOpenConnections = %d, want 1", n)
	}
	if n := x.ReadDB().Stats().MaxOpenConnections; n != 4 {
		t.Errorf("reader MaxOpenConnections = %d, want 4", n)
	}

	ctx := context.Background()
	var conns []*sql.Conn
	for i := 0; i < 4; i++ {
		c, err := x.ReadDB().Conn(ctx)
		if err != nil {
			t.Fatalf("reader connection %d: %v", i, err)
		}
		conns = append(conns, c)
	}
	for i, c := range conns {
		var q, bt int
		if err := c.QueryRowContext(ctx, `PRAGMA query_only`).Scan(&q); err != nil || q != 1 {
			t.Errorf("reader connection %d query_only = %d, %v; want 1", i, q, err)
		}
		if err := c.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&bt); err != nil || bt != 5000 {
			t.Errorf("reader connection %d busy_timeout = %d, %v; want 5000", i, bt, err)
		}
		c.Close()
	}

	if _, err := x.ReadDB().Exec(`INSERT INTO meta (key, value) VALUES ('probe', '1')`); err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Errorf("a write through the reader: %v; want a readonly error", err)
	}
	if err := x.SetMeta("probe", "1"); err != nil {
		t.Fatalf("SetMeta through the writer: %v", err)
	}
	if v, err := x.Meta("probe"); err != nil || v != "1" {
		t.Errorf("the reader reads %q, %v after a write; want 1", v, err)
	}
}

// The node's state dir is ~/Library/Application Support/RWC: the
// reader's file: URI must escape the path. A space alone would pass even
// unescaped, so the dir also holds '#' (an unescaped URI ends the path
// there) and "%41" (an unescaped URI reads it as "A").
func TestOpenInADirWhosePathNeedsEscaping(t *testing.T) {
	base := t.TempDir()
	support := filepath.Join(base, "Application Support")
	dir := filepath.Join(support, "Photo#Box %41")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	x := indexForTest(t, dir)
	if x.Recovered() {
		t.Fatal("the index was moved aside")
	}
	if err := x.SetMeta(MetaHomeZone, "Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	if v, err := x.Meta(MetaHomeZone); err != nil || v != "Asia/Shanghai" {
		t.Fatalf("reader Meta = %q, %v; want the writer's value", v, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), IndexFile) {
			t.Errorf("stray file %q beside the index", e.Name())
		}
	}
	for _, parent := range []struct{ dir, only string }{{base, "Application Support"}, {support, "Photo#Box %41"}} {
		got, err := os.ReadDir(parent.dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Name() != parent.only {
			var names []string
			for _, e := range got {
				names = append(names, e.Name())
			}
			t.Errorf("%s holds %v, want only %q", parent.dir, names, parent.only)
		}
	}
}

// An unreadable file is moved aside, a fresh index takes its place, and
// Recovered tells the Runner to rebuild (contract D4).
func TestOpenMovesAnUnreadableFileAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, IndexFile)
	garbage := []byte(strings.Repeat("not a database ", 400))
	if err := os.WriteFile(path, garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	indexLogForTest(t)
	x, err := Open(dir)
	if err != nil {
		t.Fatalf("Open over an unreadable file: %v", err)
	}
	if !x.Recovered() {
		t.Error("Recovered() = false after moving a file aside")
	}
	aside, _ := filepath.Glob(filepath.Join(dir, IndexFile+".corrupt-*"))
	if len(aside) != 1 {
		t.Fatalf("aside files = %v, want one", aside)
	}
	if b, err := os.ReadFile(aside[0]); err != nil || !bytes.Equal(b, garbage) {
		t.Errorf("the aside file does not hold the old bytes (%v)", err)
	}
	if got := columnsForTest(t, x.DB(), "days"); !reflect.DeepEqual(got, schemaForTest["days"]) {
		t.Errorf("fresh index days columns = %v", got)
	}
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	again := indexForTest(t, dir)
	if again.Recovered() {
		t.Error("reopening the fresh index reads as recovered")
	}
}

// An index written under another schema version keeps its file: the data
// tables are dropped and recreated, the state row goes (no reader takes the
// empty index for ready), and schema_version keeps the old value until the
// Runner's FullReset(ReasonSchema) writes the new one (contract D4).
func TestOpenDropsTheDataTablesOfAnotherSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	x, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{MetaSchema: "0", MetaState: StateReady, MetaSelf: "wxid_test_marker", MetaHomeZone: "Asia/Shanghai"} {
		if err := x.SetMeta(k, v); err != nil {
			t.Fatal(err)
		}
	}
	// The old layout: a days table without trip_id, so the new DDL's
	// idx_days_trip could not be created over it.
	if _, err := x.DB().Exec(`DROP TABLE days;
		CREATE TABLE days (day TEXT PRIMARY KEY, old_count INTEGER NOT NULL);
		INSERT INTO days VALUES ('2026-09-12', 7);
		INSERT INTO trips VALUES ('t:2026-09-11', '2026-09-11', '2026-09-13', 3, 0, 900.5, 12);
		INSERT INTO chat_marks VALUES ('marker@chatroom', 12, 40, 1757650000);
		INSERT INTO day_people VALUES ('2026-09-12', '测试妈妈', 2);
		INSERT INTO sources VALUES ('photo', 'ok', '2026-09-12', '2026-09-12', 0, '标记关键词')`); err != nil {
		t.Fatal(err)
	}
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}

	logs := indexLogForTest(t)
	y := indexForTest(t, dir)
	if y.Recovered() {
		t.Fatal("an old schema was taken for an unreadable file")
	}
	if got := columnsForTest(t, y.DB(), "days"); !reflect.DeepEqual(got, schemaForTest["days"]) {
		t.Errorf("days columns after the reset = %v", got)
	}
	for _, table := range dataTables {
		var n int
		if err := y.ReadDB().QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s holds %d rows (%v) after the reset, want 0", table, n, err)
		}
	}
	meta, err := y.MetaAll()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{MetaSchema: "0", MetaSelf: "wxid_test_marker", MetaHomeZone: "Asia/Shanghai"}
	if !reflect.DeepEqual(meta, want) {
		t.Errorf("meta after the reset = %v, want %v", meta, want)
	}
	if !strings.Contains(logs.String(), "timeline: index schema") {
		t.Errorf("no reset line in the log: %q", logs.String())
	}
	for _, marker := range []string{"测试妈妈", "wxid_test_marker", "marker@chatroom", "标记关键词"} {
		if strings.Contains(logs.String(), marker) {
			t.Errorf("the log holds %q: %q", marker, logs.String())
		}
	}
}

func TestOpenKeepsAnIndexOfTheSameSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	x, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.SetMeta(MetaSchema, SchemaVersion); err != nil {
		t.Fatal(err)
	}
	if err := x.SetMeta(MetaState, StateReady); err != nil {
		t.Fatal(err)
	}
	if _, err := x.DB().Exec(`INSERT INTO days (day, photo_items, updated_at) VALUES ('2026-09-12', 3, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	y := indexForTest(t, dir)
	var n int
	if err := y.ReadDB().QueryRow(`SELECT photo_items FROM days WHERE day = '2026-09-12'`).Scan(&n); err != nil || n != 3 {
		t.Errorf("days row after reopening = %d, %v; want 3", n, err)
	}
	if v, err := y.Meta(MetaState); err != nil || v != StateReady {
		t.Errorf("state after reopening = %q, %v; want ready", v, err)
	}
}

func TestMetaGenAndErrorSlot(t *testing.T) {
	x := indexForTest(t, t.TempDir())
	if v, err := x.Meta(MetaState); err != nil || v != "" {
		t.Errorf("unset Meta = %q, %v; want empty", v, err)
	}
	g0 := x.Gen()
	if err := x.SetMeta(MetaState, StateBuilding); err != nil {
		t.Fatal(err)
	}
	if err := x.SetMeta(MetaState, StateReady); err != nil {
		t.Fatal(err)
	}
	if err := x.SetMeta(MetaWechatDoneFrom, ""); err != nil {
		t.Fatal(err)
	}
	if got := x.Gen(); got != g0+3 {
		t.Errorf("Gen after three SetMeta = %d, want %d", got, g0+3)
	}
	all, err := x.MetaAll()
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{MetaState: StateReady, MetaWechatDoneFrom: ""}; !reflect.DeepEqual(all, want) {
		t.Errorf("MetaAll = %v, want %v", all, want)
	}

	// A failing writer transaction rolls back and does not move Gen.
	g1 := x.Gen()
	boom := errors.New("boom")
	err = x.tx(func(tx *sql.Tx) error {
		if err := setMetaTx(tx, MetaState, StateBuilding); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("tx error = %v, want boom", err)
	}
	if v, _ := x.Meta(MetaState); v != StateReady || x.Gen() != g1 {
		t.Errorf("after a failed tx: state %q, Gen %d; want ready, %d", v, x.Gen(), g1)
	}
	if err := x.tx(func(tx *sql.Tx) error { return setMetaTx(tx, MetaBuiltAt, "1760000000") }); err != nil {
		t.Fatal(err)
	}
	if x.Gen() != g1+1 {
		t.Errorf("Gen after a committed tx = %d, want %d", x.Gen(), g1+1)
	}

	if x.Err() != "" {
		t.Errorf("Err of a new index = %q", x.Err())
	}
	x.SetError("database is locked")
	if x.Err() != "database is locked" {
		t.Errorf("Err = %q", x.Err())
	}
	x.SetError("")
	if x.Err() != "" {
		t.Errorf("Err after clearing = %q", x.Err())
	}
}
