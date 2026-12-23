package wechat

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// Guards the fix carried in OpenStore's explicit "PRAGMA busy_timeout=5000;
// PRAGMA journal_mode=WAL;" Exec (added because the DSN's own
// "_journal_mode"/"_busy_timeout" params are mattn/go-sqlite3-style and the
// vendored modernc.org/sqlite driver silently ignores them): both pragmas
// must actually be in effect once OpenStore returns, however they get there.
func TestOpenStoreAppliesWALAndBusyTimeout(t *testing.T) {
	s := testStore(t)

	var mode string
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want %q", mode, "wal")
	}

	var timeout int
	if err := s.db.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if timeout != 5000 {
		t.Errorf("busy_timeout = %d, want 5000", timeout)
	}
}

func TestInsertMessagesIdempotent(t *testing.T) {
	s := testStore(t)
	msgs := []Message{
		{ChatID: "wxid_friend", LocalID: 1, Kind: "text", Text: "明天报价 8500", SentAt: time.Unix(1700000100, 0)},
		{ChatID: "wxid_friend", LocalID: 2, Kind: "text", Text: "好的", SentAt: time.Unix(1700000200, 0)},
	}
	n, err := s.InsertMessages(msgs)
	if err != nil {
		t.Fatalf("InsertMessages: %v", err)
	}
	if n != 2 {
		t.Fatalf("first insert = %d, want 2", n)
	}
	// Re-inserting the same rows adds nothing.
	n, err = s.InsertMessages(msgs)
	if err != nil {
		t.Fatalf("InsertMessages 2: %v", err)
	}
	if n != 0 {
		t.Fatalf("second insert = %d, want 0", n)
	}
}

func TestInsertMessagesBackfillUpdatesExistingMutableFieldsAndFTS(t *testing.T) {
	s := testStore(t)
	// Stored before WeChat gave it a server id ("0"); a stored server id
	// never gives way to another one (the conflict guard).
	if _, err := s.InsertMessages([]Message{{ChatID: "c", LocalID: 1, Kind: "other", Text: "[消息]", RawType: 49, SentAt: time.Unix(100, 0), ServerID: "0"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertMessages([]Message{{ChatID: "c", LocalID: 1, Kind: "app", Text: "[文件] report.xlsx", RawType: 49, SentAt: time.Unix(999, 0), ServerID: "updated-server"}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Messages("c", time.Time{}, time.Time{}, 10, 0)
	if err != nil || len(got) != 1 {
		t.Fatalf("Messages = %+v, %v", got, err)
	}
	if got[0].Kind != "app" || got[0].Text != "[文件] report.xlsx" || got[0].SentAt.Unix() != 100 || got[0].ServerID != "updated-server" {
		t.Fatalf("backfilled message = %+v", got[0])
	}
	results, err := s.Search("report", "", time.Time{}, time.Time{}, 10)
	if err != nil || len(results) != 1 || results[0].LocalID != 1 {
		t.Fatalf("updated FTS results = %+v, %v", results, err)
	}
}

func TestMediaHintsPersistVerifiedMetadata(t *testing.T) {
	s := testStore(t)
	want := MediaHint{Kind: "file", FileName: "report.pdf", StableID: "attach-1", Size: 12, MD5: "abc", FileKey: "key-1", ServerID: "server-1", FileExt: "pdf", DurationMS: 34, Month: "2026-09"}
	if err := s.UpsertMediaHint("c", 1, want); err != nil {
		t.Fatal(err)
	}
	hints, err := s.MediaHints()
	if err != nil || len(hints) != 1 {
		t.Fatalf("MediaHints = %+v, %v", hints, err)
	}
	got := hints[0].MediaHint
	if got.MD5 != want.MD5 || got.FileKey != want.FileKey || got.ServerID != want.ServerID || got.FileExt != want.FileExt || got.DurationMS != want.DurationMS || got.Month != want.Month {
		t.Fatalf("stored hint = %+v", got)
	}
}

func TestLastLocalID(t *testing.T) {
	s := testStore(t)
	if id, err := s.LastLocalID("wxid_friend"); err != nil || id != 0 {
		t.Fatalf("empty LastLocalID = %d,%v want 0,nil", id, err)
	}
	_, err := s.InsertMessages([]Message{
		{ChatID: "wxid_friend", LocalID: 5, Kind: "text", Text: "a", SentAt: time.Unix(1, 0)},
		{ChatID: "wxid_friend", LocalID: 9, Kind: "text", Text: "b", SentAt: time.Unix(2, 0)},
		{ChatID: "other", LocalID: 99, Kind: "text", Text: "c", SentAt: time.Unix(3, 0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := s.LastLocalID("wxid_friend"); id != 9 {
		t.Fatalf("LastLocalID = %d, want 9", id)
	}
}

func TestSearchFTS(t *testing.T) {
	s := testStore(t)
	s.InsertMessages([]Message{
		{ChatID: "wxid_friend", LocalID: 1, Kind: "text", Text: "明天的报价是 8500 元", SentAt: time.Unix(1700000100, 0)},
		{ChatID: "wxid_friend", LocalID: 2, Kind: "text", Text: "今天天气不错", SentAt: time.Unix(1700000200, 0)},
	})
	// >= 3 chars -> FTS path.
	got, err := s.Search("报价", "", time.Time{}, time.Time{}, 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 1 || got[0].LocalID != 1 {
		t.Fatalf("Search(报价) = %+v, want the 8500 message", got)
	}
}

func TestSearchShortQueryLike(t *testing.T) {
	s := testStore(t)
	s.InsertMessages([]Message{
		{ChatID: "c", LocalID: 1, Kind: "text", Text: "谈钱伤感情", SentAt: time.Unix(1, 0)},
		{ChatID: "c", LocalID: 2, Kind: "text", Text: "天气好", SentAt: time.Unix(2, 0)},
	})
	// 1-char query falls back to LIKE and still matches.
	got, err := s.Search("钱", "", time.Time{}, time.Time{}, 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 1 || got[0].LocalID != 1 {
		t.Fatalf("short Search(钱) = %+v, want the 谈钱 message", got)
	}
}

func TestListChats(t *testing.T) {
	s := testStore(t)
	if err := s.UpsertChats([]Chat{
		{ID: "wxid_friend", DisplayName: "老王", LastAt: time.Unix(1700000100, 0)},
		{ID: "100@chatroom", DisplayName: "项目群", LastAt: time.Unix(1700000300, 0)},
	}); err != nil {
		t.Fatalf("UpsertChats: %v", err)
	}
	got, err := s.ListChats("项目", 10)
	if err != nil {
		t.Fatalf("ListChats: %v", err)
	}
	if len(got) != 1 || got[0].ID != "100@chatroom" {
		t.Fatalf("ListChats(项目) = %+v", got)
	}
	// Empty query returns all, newest first.
	all, _ := s.ListChats("", 10)
	if len(all) != 2 || all[0].ID != "100@chatroom" {
		t.Fatalf("ListChats(all) = %+v", all)
	}
}

func TestFindContact(t *testing.T) {
	s := testStore(t)
	if err := s.UpsertContacts([]Contact{
		{WxID: "wxid_friend", Remark: "老王", Nick: "小王"},
		{WxID: "wxid_a", Nick: "阿三"},
	}); err != nil {
		t.Fatalf("UpsertContacts: %v", err)
	}
	got, err := s.FindContact("老王")
	if err != nil {
		t.Fatalf("FindContact: %v", err)
	}
	if len(got) != 1 || got[0].WxID != "wxid_friend" {
		t.Fatalf("FindContact(老王) = %+v", got)
	}
}

func TestDBStateRoundTrip(t *testing.T) {
	s := testStore(t)
	if _, _, ok := s.GetDBState("message/message_0.db"); ok {
		t.Fatal("unexpected state before set")
	}
	if err := s.SetDBState("message/message_0.db", 111, 222); err != nil {
		t.Fatalf("SetDBState: %v", err)
	}
	mtime, size, ok := s.GetDBState("message/message_0.db")
	if !ok || mtime != 111 || size != 222 {
		t.Fatalf("GetDBState = %d,%d,%v", mtime, size, ok)
	}
	// Overwrite.
	if err := s.SetDBState("message/message_0.db", 333, 444); err != nil {
		t.Fatal(err)
	}
	mtime, size, _ = s.GetDBState("message/message_0.db")
	if mtime != 333 || size != 444 {
		t.Fatalf("after overwrite = %d,%d", mtime, size)
	}
}

func TestMediaSourceUnchangedRequiresCurrentProbeMetadata(t *testing.T) {
	s := testStore(t)
	if err := s.SetMediaSource("/legacy/media.bin", "sha", 100, 200, "imported"); err != nil {
		t.Fatal(err)
	}
	if s.MediaSourceUnchanged("/legacy/media.bin", 100, 200) {
		t.Fatal("legacy imported source without probe metadata must be rescanned")
	}
	if err := s.SetMediaSourceMetadata("/legacy/media.bin", "sha", 100, 200, "imported", MediaSource{ContentMD5: "md5"}); err != nil {
		t.Fatal(err)
	}
	if !s.MediaSourceUnchanged("/legacy/media.bin", 100, 200) {
		t.Fatal("current probed source should be reusable")
	}
}

func TestProbeStatsReportsLinksConflictsAndGroupSenders(t *testing.T) {
	s := testStore(t)
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: "image-sha", RelPath: "image", MIME: "image/jpeg", Kind: "image", Size: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMediaSourceMetadata("/source/image", "image-sha", 1, 1, "imported", MediaSource{ContentMD5: "md5"}); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkMessageMedia("group@chatroom", 1, "image-sha", "file_key"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUnlinkedMedia("/source/conflict", "other", "ambiguous"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertContacts([]Contact{{WxID: "group@chatroom", IsGroup: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertMessages([]Message{{ChatID: "group@chatroom", LocalID: 1, Sender: "wxid_sender", Kind: "image", Text: "[图片]", SentAt: time.Unix(1, 0)}, {ChatID: "group@chatroom", LocalID: 2, Kind: "text", Text: "x", SentAt: time.Unix(2, 0)}}); err != nil {
		t.Fatal(err)
	}
	stats, err := s.ProbeStats()
	if err != nil || stats.Sources["image"] != 1 || stats.Linked["image"] != 1 || stats.Conflicts != 1 || stats.GroupMessages != 2 || stats.RecognizedSenders != 1 {
		t.Fatalf("ProbeStats = %+v, %v", stats, err)
	}
}

func TestOpenStoreBackfillsMediaHintsFromExistingMessageDatabasesOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wechat.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`CREATE TABLE sync_state (rel_path TEXT PRIMARY KEY, mtime INTEGER, size INTEGER);
		INSERT INTO sync_state (rel_path, mtime, size) VALUES ('message/message_0.db', 1, 2);`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.GetDBState("message/message_0.db"); ok {
		t.Fatal("existing sync state should be cleared once so media hints can be backfilled")
	}
	if err := s.SetDBState("message/message_0.db", 3, 4); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	mtime, size, ok := s.GetDBState("message/message_0.db")
	if !ok || mtime != 3 || size != 4 {
		t.Fatalf("sync state after one-time backfill = %d, %d, %v", mtime, size, ok)
	}
}

func TestMessagesRange(t *testing.T) {
	s := testStore(t)
	s.InsertMessages([]Message{
		{ChatID: "c", LocalID: 1, Kind: "text", Text: "a", SentAt: time.Unix(1700000100, 0)},
		{ChatID: "c", LocalID: 2, Kind: "text", Text: "b", SentAt: time.Unix(1700000200, 0)},
		{ChatID: "c", LocalID: 3, Kind: "text", Text: "c", SentAt: time.Unix(1700000300, 0)},
	})
	from := time.Unix(1700000150, 0)
	to := time.Unix(1700000250, 0)
	got, err := s.Messages("c", from, to, 100, 0)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(got) != 1 || got[0].LocalID != 2 {
		t.Fatalf("Messages range = %+v, want only local_id 2", got)
	}
}

func TestOpenStorePersists(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	s.InsertMessages([]Message{{ChatID: "c", LocalID: 1, Kind: "text", Text: "hi", SentAt: time.Unix(1, 0)}})
	s.Close()

	if _, err := filepath.Glob(filepath.Join(dir, "wechat.db")); err != nil {
		t.Fatal(err)
	}
	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	if id, _ := s2.LastLocalID("c"); id != 1 {
		t.Fatalf("persisted LastLocalID = %d, want 1", id)
	}
}

func TestStoreMediaCatalogPersistsAndLinksIdempotently(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	if err := s.UpsertMediaHint("c", 7, MediaHint{Kind: "file", FileName: "report.pdf", Size: 99, StableID: "a-1"}); err != nil {
		t.Fatalf("UpsertMediaHint: %v", err)
	}
	asset := MediaAsset{SHA256: "abc", RelPath: "ab/abc.pdf", MIME: "application/pdf", Kind: "file", Size: 99}
	if err := s.UpsertMediaAsset(asset); err != nil {
		t.Fatalf("UpsertMediaAsset: %v", err)
	}
	if err := s.LinkMessageMedia("c", 7, asset.SHA256, "stable_id"); err != nil {
		t.Fatalf("LinkMessageMedia: %v", err)
	}
	if err := s.LinkMessageMedia("c", 7, asset.SHA256, "stable_id"); err != nil {
		t.Fatalf("LinkMessageMedia second: %v", err)
	}
	s.Close()

	s, err = OpenStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s.Close()
	hints, err := s.MediaHints()
	if err != nil || len(hints) != 1 || hints[0].StableID != "a-1" {
		t.Fatalf("MediaHints = %+v, %v", hints, err)
	}
	links, err := s.MessageMedia("c", 7)
	if err != nil || len(links) != 1 || links[0].RelPath != "ab/abc.pdf" || links[0].MatchMethod != "stable_id" {
		t.Fatalf("MessageMedia = %+v, %v", links, err)
	}
}

// totalChanges is the store connection's running count of changed rows; the
// store has a single connection, so any write moves it.
func totalChanges(t *testing.T, s *Store) int64 {
	t.Helper()
	var n int64
	if err := s.db.QueryRow(`SELECT total_changes()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Every link replaces the chat-level image set. It writes only the rows that
// change, so a link that changes nothing writes nothing.
func TestReplaceChatMediaWritesOnlyWhatChanged(t *testing.T) {
	s := testStore(t)
	a, b, c := ChatMedia{"chat1", "sha-a"}, ChatMedia{"chat1", "sha-b"}, ChatMedia{"chat2", "sha-c"}
	if err := s.ReplaceChatMedia([]ChatMedia{a, b}); err != nil {
		t.Fatal(err)
	}
	before := totalChanges(t, s)
	if err := s.ReplaceChatMedia([]ChatMedia{b, a}); err != nil {
		t.Fatal(err)
	}
	if n := totalChanges(t, s) - before; n != 0 {
		t.Fatalf("an unchanged set changed %d rows; want none", n)
	}
	before = totalChanges(t, s)
	if err := s.ReplaceChatMedia([]ChatMedia{b, c, c}); err != nil {
		t.Fatal(err)
	}
	if n := totalChanges(t, s) - before; n != 2 {
		t.Fatalf("dropping one entry and adding one changed %d rows; want 2", n)
	}
	rows, err := s.db.Query(`SELECT chat_id, sha256, match_method FROM chat_media ORDER BY chat_id, sha256`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var chat, sha, method string
		if err := rows.Scan(&chat, &sha, &method); err != nil {
			t.Fatal(err)
		}
		got = append(got, chat+"/"+sha+"/"+method)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := "[chat1/sha-b/chat_hash chat2/sha-c/chat_hash]"; fmt.Sprint(got) != want {
		t.Fatalf("chat media = %v, want %s", got, want)
	}
	// Every chat-level row says how it was found, as when the set was rebuilt.
	if _, err := s.db.Exec(`UPDATE chat_media SET match_method='legacy' WHERE sha256='sha-b'`); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceChatMedia([]ChatMedia{b, c}); err != nil {
		t.Fatal(err)
	}
	var stale int
	if err := s.db.QueryRow(`SELECT count(*) FROM chat_media WHERE match_method!='chat_hash'`).Scan(&stale); err != nil || stale != 0 {
		t.Fatalf("%d chat media rows kept another match method, %v", stale, err)
	}
}

// Every link records each ambiguous message's candidates again; a record that
// is already there as it is must not be rewritten.
func TestSetUnlinkedMediaWritesOnlyWhatChanged(t *testing.T) {
	s := testStore(t)
	if err := s.SetUnlinkedMedia("/source/a", "sha-a", "ambiguous"); err != nil {
		t.Fatal(err)
	}
	before := totalChanges(t, s)
	if err := s.SetUnlinkedMedia("/source/a", "sha-a", "ambiguous"); err != nil {
		t.Fatal(err)
	}
	if n := totalChanges(t, s) - before; n != 0 {
		t.Fatalf("an unchanged record changed %d rows; want none", n)
	}
	if err := s.SetUnlinkedMedia("/source/a", "sha-a", "no_match"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUnlinkedMedia("/source/a", "sha-b", "no_match"); err != nil {
		t.Fatal(err)
	}
	if n := totalChanges(t, s) - before; n != 2 {
		t.Fatalf("two changed records changed %d rows; want 2", n)
	}
	var sha, reason string
	if err := s.db.QueryRow(`SELECT sha256, reason FROM unlinked_media WHERE source_path='/source/a'`).Scan(&sha, &reason); err != nil || sha != "sha-b" || reason != "no_match" {
		t.Fatalf("record = %q %q, %v; want sha-b no_match", sha, reason, err)
	}
}
