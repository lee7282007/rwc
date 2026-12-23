package wechat

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"
)

// These tests cover a WeChat reinstall, after which the source store numbers
// every chat's messages (local_id) from 1 again. Our store keeps its own
// local_id as each row's identity: old rows never move or change, except
// same-server_id field updates (D8).

const renumberChat = "wxid_test_friend"

// srcRow is one message row of a synthetic source message table.
type srcRow struct {
	id       int64
	typ      int
	ts       int64
	content  string
	serverID int64 // 0: none, as WeChat stores it
	packed   string
}

// writeRenumberSource (re)builds a plaintext source db shaped like a
// decrypted WeChat 4.x store, with one 1:1 chat holding rows. server_id is an
// INTEGER column, as in WeChat.
func writeRenumberSource(t *testing.T, path string, rows []srcRow) {
	t.Helper()
	_ = os.Remove(path)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	table := TableForChat(renumberChat)
	for _, s := range []string{
		`CREATE TABLE contact (username TEXT, nick_name TEXT, remark TEXT, local_type INTEGER)`,
		`INSERT INTO contact VALUES ('wxid_test_friend','测试好友','', 0)`,
		`CREATE TABLE SessionTable (username TEXT, summary TEXT, last_timestamp INTEGER)`,
		`INSERT INTO SessionTable VALUES ('wxid_test_friend','', 1700000900)`,
		`CREATE TABLE Name2Id (user_name TEXT PRIMARY KEY, is_session INTEGER)`,
		`INSERT INTO Name2Id (user_name, is_session) VALUES ('wxid_test_friend', 1), ('wxid_test_me', 0)`,
		`CREATE TABLE "` + table + `" (local_id INTEGER PRIMARY KEY, local_type INTEGER, create_time INTEGER, message_content BLOB, WCDB_CT_message_content INTEGER, server_id INTEGER, real_sender_id INTEGER, packed_info_data BLOB)`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
	for _, r := range rows {
		var packed any
		if r.packed != "" {
			packed = []byte(r.packed)
		}
		if _, err := db.Exec(`INSERT INTO "`+table+`" (local_id, local_type, create_time, message_content, WCDB_CT_message_content, server_id, real_sender_id, packed_info_data) VALUES (?,?,?,?,0,?,1,?)`,
			r.id, r.typ, r.ts, []byte(r.content), r.serverID, packed); err != nil {
			t.Fatalf("insert source row: %v", err)
		}
	}
}

// textRows returns text rows from local_id first, one per server id, sent a
// minute apart from ts.
func textRows(first int64, ts int64, label string, serverIDs ...int64) []srcRow {
	out := make([]srcRow, 0, len(serverIDs))
	for i, sid := range serverIDs {
		out = append(out, srcRow{id: first + int64(i), typ: 1, ts: ts + int64(i)*60, content: fmt.Sprintf("%s %d", label, sid), serverID: sid})
	}
	return out
}

// renumberFixture is a sync fixture whose source holds rows.
func renumberFixture(t *testing.T, rows []srcRow) *syncFixture {
	t.Helper()
	fx := newSyncFixture(t)
	writeRenumberSource(t, fx.plainSrc, rows)
	return fx
}

// replaceSource swaps the source for one holding rows and marks every
// source db changed.
func (fx *syncFixture) replaceSource(t *testing.T, rows []srcRow) {
	t.Helper()
	writeRenumberSource(t, fx.plainSrc, rows)
	for _, rel := range []string{"contact/contact.db", "session/session.db", "message/message_0.db"} {
		fx.touchSourceAgain(t, rel)
	}
}

// touchSourceAgain changes a source file's size and mtime every call.
func (fx *syncFixture) touchSourceAgain(t *testing.T, rel string) {
	t.Helper()
	p := fx.srcPath(rel)
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, info.Size()+1), 0600); err != nil {
		t.Fatal(err)
	}
	future := info.ModTime().Add(time.Hour)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}
}

func (fx *syncFixture) sync(t *testing.T) Report {
	t.Helper()
	rep, err := fx.syncer.SyncOnce(context.Background())
	if err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
	if len(rep.Errors) != 0 {
		t.Fatalf("SyncOnce errors: %v", rep.Errors)
	}
	return rep
}

// storedRow is every column of one stored message, plus its media hint.
type storedRow struct {
	LocalID                      int64
	Sender, Kind, Text, ServerID string
	SentAt, RawType              int64
	Hint                         string
}

// dumpRows returns the chat's stored rows keyed by local_id.
func dumpRows(t *testing.T, s *Store, chatID string) map[int64]storedRow {
	t.Helper()
	rows, err := s.db.Query(`SELECT m.local_id, coalesce(m.sender,''), coalesce(m.kind,''), coalesce(m.text,''), coalesce(m.server_id,''), m.sent_at, m.raw_type,
		coalesce((SELECT h.kind||'|'||coalesce(h.md5,'')||'|'||coalesce(h.file_key,'')||'|'||coalesce(h.server_id,'')||'|'||coalesce(h.size,0) FROM media_hints h WHERE h.chat_id=m.chat_id AND h.local_id=m.local_id),'')
		FROM messages m WHERE m.chat_id=? ORDER BY m.local_id`, chatID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[int64]storedRow{}
	for rows.Next() {
		var r storedRow
		if err := rows.Scan(&r.LocalID, &r.Sender, &r.Kind, &r.Text, &r.ServerID, &r.SentAt, &r.RawType, &r.Hint); err != nil {
			t.Fatal(err)
		}
		out[r.LocalID] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// assertOldRowsUnchanged checks every row of before is still stored exactly.
func assertOldRowsUnchanged(t *testing.T, before, after map[int64]storedRow) {
	t.Helper()
	for id, want := range before {
		if got, ok := after[id]; !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("old row %d = %+v (present %v), want unchanged %+v", id, got, ok, want)
		}
	}
}

// v1 is the store before the reinstall: five messages, server ids 101..105.
var v1Rows = textRows(1, 1700000000, "旧消息", 101, 102, 103, 104, 105)

// 1. A reinstall renumbers the chat from 1 with new messages: old rows stay
// exactly as they were, new rows land after them at offset ids, and a
// second pass inserts nothing.
func TestSyncRenumberedChatKeepsOldRowsAndInsertsNewAtOffset(t *testing.T) {
	fx := renumberFixture(t, v1Rows)
	if rep := fx.sync(t); rep.NewMessages != 5 {
		t.Fatalf("first pass NewMessages = %d, want 5", rep.NewMessages)
	}
	before := dumpRows(t, fx.store, renumberChat)

	fx.replaceSource(t, textRows(1, 1700100000, "重装后", 201, 202, 203))
	rep := fx.sync(t)
	if rep.NewMessages != 3 {
		t.Fatalf("after reinstall NewMessages = %d, want 3", rep.NewMessages)
	}
	if rep.RenumberedChats != 1 {
		t.Fatalf("RenumberedChats = %d, want 1", rep.RenumberedChats)
	}
	after := dumpRows(t, fx.store, renumberChat)
	assertOldRowsUnchanged(t, before, after)
	// offset = stored max (5) + 1, so source 1..3 are stored at 7..9.
	for i, id := range []int64{7, 8, 9} {
		want := fmt.Sprintf("重装后 %d", 201+i)
		if got := after[id]; got.Text != want || got.ServerID != fmt.Sprint(201+i) {
			t.Fatalf("new row %d = %+v, want text %q", id, got, want)
		}
	}
	if len(after) != 8 {
		t.Fatalf("stored rows = %d, want 8", len(after))
	}
	if last, err := fx.store.LastLocalID(renumberChat); err != nil || last != 9 {
		t.Fatalf("LastLocalID = %d, %v; want 9", last, err)
	}

	fx.touchSourceAgain(t, "message/message_0.db")
	rep = fx.sync(t)
	if rep.NewMessages != 0 || rep.RenumberedChats != 0 {
		t.Fatalf("second pass = %+v, want nothing new and no renumber", rep)
	}
	if again := dumpRows(t, fx.store, renumberChat); !reflect.DeepEqual(again, after) {
		t.Fatalf("second pass changed rows:\n%+v\nwant\n%+v", again, after)
	}

	// New messages in the new numbering keep arriving at offset ids.
	fx.replaceSource(t, append(textRows(1, 1700100000, "重装后", 201, 202, 203), textRows(4, 1700200000, "再后来", 204)...))
	if rep := fx.sync(t); rep.NewMessages != 1 || rep.RenumberedChats != 0 {
		t.Fatalf("growth after the reinstall = %+v, want one new and no renumber", rep)
	}
	if got := dumpRows(t, fx.store, renumberChat)[10]; got.Text != "再后来 204" {
		t.Fatalf("row 10 = %+v, want 再后来 204", got)
	}
}

// 2. The new install holds old messages (same server ids) migrated under new
// local ids, then new ones. Nothing is duplicated; old rows change only by a
// same-server_id field update (D8).
func TestSyncRenumberedChatWithMigratedHistoryDoesNotDuplicate(t *testing.T) {
	fx := renumberFixture(t, v1Rows)
	fx.sync(t)
	before := dumpRows(t, fx.store, renumberChat)

	// The new install got two new messages first, then the old five were
	// migrated in after them (local ids 3..7), the message of server id 102
	// carrying improved text.
	migrated := append(textRows(1, 1700100000, "新消息", 301, 302),
		srcRow{id: 3, typ: 1, ts: 1700000000, content: "旧消息 101", serverID: 101},
		srcRow{id: 4, typ: 1, ts: 1700000060, content: "旧消息 102（完整）", serverID: 102},
		srcRow{id: 5, typ: 1, ts: 1700000120, content: "旧消息 103", serverID: 103},
		srcRow{id: 6, typ: 1, ts: 1700000180, content: "旧消息 104", serverID: 104},
		srcRow{id: 7, typ: 1, ts: 1700000240, content: "旧消息 105", serverID: 105},
	)
	fx.replaceSource(t, migrated)
	rep := fx.sync(t)
	if rep.RenumberedChats != 1 {
		t.Fatalf("RenumberedChats = %d, want 1", rep.RenumberedChats)
	}
	if rep.NewMessages != 2 {
		t.Fatalf("NewMessages = %d, want 2 (the migrated five are not new)", rep.NewMessages)
	}
	if rep.Mismatches != 0 {
		t.Fatalf("Mismatches = %d, want 0", rep.Mismatches)
	}
	after := dumpRows(t, fx.store, renumberChat)
	if len(after) != 7 {
		t.Fatalf("stored rows = %d, want 7: %+v", len(after), after)
	}
	// Only row 2 (server id 102) may differ, and only in its text.
	wantOld := map[int64]storedRow{}
	for id, r := range before {
		wantOld[id] = r
	}
	r2 := wantOld[2]
	r2.Text = "旧消息 102（完整）"
	wantOld[2] = r2
	assertOldRowsUnchanged(t, wantOld, after)
	// The two new ones at offset 6: source 1, 2 -> 7, 8.
	if after[7].ServerID != "301" || after[8].ServerID != "302" {
		t.Fatalf("new rows = %+v, %+v; want server ids 301, 302 at 7, 8", after[7], after[8])
	}
	// Each server id is stored once.
	var dups int
	if err := fx.store.db.QueryRow(`SELECT count(*) FROM (SELECT server_id FROM messages WHERE chat_id=? GROUP BY server_id HAVING count(*) > 1)`, renumberChat).Scan(&dups); err != nil || dups != 0 {
		t.Fatalf("duplicate server ids = %d, %v", dups, err)
	}
}

// 3. The media-hint backfill reads every chat from local_id 0. After a
// renumber it must not overwrite old rows with the new messages that now
// sit at their old local ids.
func TestSyncBackfillAfterRenumberNeverChangesOldRows(t *testing.T) {
	fx := renumberFixture(t, v1Rows)
	fx.sync(t)
	before := dumpRows(t, fx.store, renumberChat)

	if _, err := fx.store.db.Exec(`INSERT INTO media_schema_meta (key, value) VALUES (?, 'pending')
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, mediaHintBackfillKey); err != nil {
		t.Fatal(err)
	}
	fx.replaceSource(t, textRows(1, 1700100000, "重装后", 201, 202, 203))
	fx.sync(t)
	after := dumpRows(t, fx.store, renumberChat)
	assertOldRowsUnchanged(t, before, after)
	if len(after) != 8 {
		t.Fatalf("stored rows = %d, want 8 (5 old + 3 new)", len(after))
	}

	// A second backfill over the renumbered source changes nothing either.
	if _, err := fx.store.db.Exec(`UPDATE media_schema_meta SET value='pending' WHERE key=?`, mediaHintBackfillKey); err != nil {
		t.Fatal(err)
	}
	fx.touchSourceAgain(t, "message/message_0.db")
	if rep := fx.sync(t); rep.NewMessages != 0 {
		t.Fatalf("second backfill NewMessages = %d, want 0", rep.NewMessages)
	}
	if again := dumpRows(t, fx.store, renumberChat); !reflect.DeepEqual(again, after) {
		t.Fatalf("second backfill changed rows:\n%+v\nwant\n%+v", again, after)
	}
}

// 4. Same (chat_id, local_id) with a different server id is another message:
// the stored row and its media hint are left alone, and it counts as a
// mismatch.
func TestInsertMessagesConflictGuardSkipsDifferentServerID(t *testing.T) {
	s := testStore(t)
	old := Message{ChatID: "c", LocalID: 1, Sender: "wxid_test_a", Kind: "file", Text: "[文件] 旧.pdf", RawType: 49, SentAt: time.Unix(100, 0), ServerID: "111",
		MediaHint: &MediaHint{Kind: "file", FileName: "旧.pdf", StableID: "old", Size: 10, MD5: "old-md5"}}
	if n, err := s.InsertMessages([]Message{old}); err != nil || n != 1 {
		t.Fatalf("insert = %d, %v", n, err)
	}
	before := dumpRows(t, s, "c")
	other := Message{ChatID: "c", LocalID: 1, Sender: "wxid_test_b", Kind: "text", Text: "完全不同", RawType: 1, SentAt: time.Unix(999, 0), ServerID: "222",
		MediaHint: &MediaHint{Kind: "file", FileName: "新.pdf", StableID: "new", Size: 20, MD5: "new-md5"}}
	res, err := s.insertMessages([]Message{other}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Inserted != 0 || res.Mismatches != 1 {
		t.Fatalf("result = %+v, want 0 inserted, 1 mismatch", res)
	}
	if after := dumpRows(t, s, "c"); !reflect.DeepEqual(after, before) {
		t.Fatalf("row changed: %+v, want %+v", after, before)
	}
	// A stored server id never gives way to a row without one either.
	none := other
	none.ServerID = ""
	if n, err := s.InsertMessages([]Message{none}); err != nil || n != 0 {
		t.Fatalf("insert without server id = %d, %v", n, err)
	}
	if after := dumpRows(t, s, "c"); !reflect.DeepEqual(after, before) {
		t.Fatalf("row changed by a row without server id: %+v, want %+v", after, before)
	}
	// The same server id still updates (D8).
	same := old
	same.Text = "[文件] 旧（新解析）.pdf"
	if _, err := s.InsertMessages([]Message{same}); err != nil {
		t.Fatal(err)
	}
	if got := dumpRows(t, s, "c")[1]; got.Text != same.Text || got.SentAt != 100 {
		t.Fatalf("same-server_id update = %+v", got)
	}
}

// 5. Without a renumber, a chat keeps generation 0 and offset 0: new source
// rows are stored at their own local ids, as before.
func TestSyncNormalGrowthKeepsSourceIDs(t *testing.T) {
	fx := renumberFixture(t, v1Rows)
	fx.sync(t)
	before := dumpRows(t, fx.store, renumberChat)
	fx.replaceSource(t, append(append([]srcRow{}, v1Rows...), textRows(6, 1700000600, "旧消息", 106, 107)...))
	rep := fx.sync(t)
	if rep.NewMessages != 2 || rep.RenumberedChats != 0 {
		t.Fatalf("growth = %+v, want 2 new and no renumber", rep)
	}
	after := dumpRows(t, fx.store, renumberChat)
	assertOldRowsUnchanged(t, before, after)
	if after[6].ServerID != "106" || after[7].ServerID != "107" {
		t.Fatalf("rows 6, 7 = %+v, %+v", after[6], after[7])
	}
	src, err := fx.store.ChatSource(renumberChat)
	if err != nil {
		t.Fatal(err)
	}
	if src.Gen != 0 || src.Offset != 0 || src.LastSourceLocalID != 7 || src.AnchorSourceLocalID != 7 || src.AnchorServerID != "107" {
		t.Fatalf("chat source = %+v, want gen 0, offset 0, last 7, anchor 7/107", src)
	}

	// Deleting the newest message in WeChat is not a renumber: the rows
	// below it still match.
	fx.replaceSource(t, append(append([]srcRow{}, v1Rows...), textRows(6, 1700000600, "旧消息", 106)...))
	if rep := fx.sync(t); rep.RenumberedChats != 0 || rep.NewMessages != 0 {
		t.Fatalf("after deleting the newest message = %+v, want no renumber", rep)
	}
	fx.replaceSource(t, append(append(append([]srcRow{}, v1Rows...), textRows(6, 1700000600, "旧消息", 106)...), textRows(8, 1700000800, "旧消息", 108)...))
	if rep := fx.sync(t); rep.RenumberedChats != 0 || rep.NewMessages != 1 {
		t.Fatalf("next message after the deletion = %+v, want 1 new", rep)
	}
	if got := dumpRows(t, fx.store, renumberChat)[8]; got.ServerID != "108" {
		t.Fatalf("row 8 = %+v", got)
	}
}

// 6. Media hints of new-generation rows, and the voice and file links made
// from them, land on the stored (offset) ids, never on the old rows that
// share their source local ids.
func TestSyncRenumberedMediaHintsAndLinksUseStoredIDs(t *testing.T) {
	fx := renumberFixture(t, v1Rows)
	fx.sync(t)
	before := dumpRows(t, fx.store, renumberChat)

	fileXML := `<msg><appmsg><title>新报表.xlsx</title><type>6</type><md5>file-md5-new</md5><appattach><totallen>2048</totallen><attachid>attach-new</attachid><fileext>xlsx</fileext></appattach></appmsg></msg>`
	fx.replaceSource(t, []srcRow{
		{id: 1, typ: 1, ts: 1700100000, content: "重装后 文字", serverID: 401},
		{id: 2, typ: 49, ts: 1700100060, content: fileXML, serverID: 402},
		{id: 3, typ: 34, ts: 1700100120, content: `<msg><voicemsg voicelength="3000"/></msg>`, serverID: 403},
	})
	fx.sync(t)
	after := dumpRows(t, fx.store, renumberChat)
	assertOldRowsUnchanged(t, before, after)
	if h := after[8].Hint; h != "file|file-md5-new|||2048" {
		t.Fatalf("file hint at stored id 8 = %q", h)
	}
	if h := after[9].Hint; h != "voice|||403|0" {
		t.Fatalf("voice hint at stored id 9 = %q", h)
	}
	for _, id := range []int64{2, 3} {
		if after[id].Hint != "" {
			t.Fatalf("old row %d gained a hint: %q", id, after[id].Hint)
		}
	}

	// A file in the media library with the file's MD5, and an exported voice
	// with the voice's server id.
	s := fx.store
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: "sha-file", RelPath: "file/新报表.xlsx", MIME: "application/octet-stream", Kind: "file", Size: 2048}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMediaSourceMetadata("/src/新报表.xlsx", "sha-file", 1, 2048, "imported", MediaSource{ContentMD5: "file-md5-new", Month: "2023-11"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: "sha-voice", RelPath: "voice/x.silk", MIME: "audio/x-silk", Kind: "voice", Size: 10}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordVoiceExport("403", "sha-voice"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkStoredVoiceExports(); err != nil {
		t.Fatal(err)
	}
	m := NewMediaImporter(s, fx.acct, t.TempDir())
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	for id, sha := range map[int64]string{8: "sha-file", 9: "sha-voice"} {
		links, err := s.MessageMedia(renumberChat, id)
		if err != nil || len(links) != 1 || links[0].SHA256 != sha {
			t.Fatalf("links of stored row %d = %+v, %v; want %s", id, links, err, sha)
		}
	}
	for _, id := range []int64{2, 3} {
		if links, err := s.MessageMedia(renumberChat, id); err != nil || len(links) != 0 {
			t.Fatalf("old row %d gained links: %+v, %v", id, links, err)
		}
	}
}

// 7. A chat stored before chat_sources existed starts at generation 0,
// offset 0, with its newest stored row as the anchor; a pass records that.
func TestChatSourceLegacyInitFromStoredMax(t *testing.T) {
	s := testStore(t)
	if _, err := s.InsertMessages([]Message{
		{ChatID: renumberChat, LocalID: 3, Kind: "text", Text: "a", SentAt: time.Unix(1700000000, 0), ServerID: "103"},
		{ChatID: renumberChat, LocalID: 8, Kind: "text", Text: "b", SentAt: time.Unix(1700000500, 0), ServerID: "108"},
		{ChatID: "other", LocalID: 99, Kind: "text", Text: "c", SentAt: time.Unix(1700000900, 0), ServerID: "999"},
	}); err != nil {
		t.Fatal(err)
	}
	src, err := s.ChatSource(renumberChat)
	if err != nil {
		t.Fatal(err)
	}
	want := ChatSource{ChatID: renumberChat, Gen: 0, Offset: 0, LastSourceLocalID: 8, AnchorSourceLocalID: 8, AnchorServerID: "108", AnchorSentAt: 1700000500}
	if src != want {
		t.Fatalf("legacy ChatSource = %+v, want %+v", src, want)
	}
	if empty, err := s.ChatSource("never-seen"); err != nil || empty != (ChatSource{ChatID: "never-seen"}) {
		t.Fatalf("ChatSource of an unknown chat = %+v, %v", empty, err)
	}

	// A sync of an unrenumbered source records it and reads past it.
	fx := renumberFixture(t, append(textRows(1, 1700000000, "x", 101, 102, 103, 104, 105, 106, 107, 108), textRows(9, 1700000600, "y", 109)...))
	if _, err := fx.store.InsertMessages([]Message{
		{ChatID: renumberChat, LocalID: 3, Kind: "text", Text: "x 103", SentAt: time.Unix(1700000120, 0), ServerID: "103"},
		{ChatID: renumberChat, LocalID: 8, Kind: "text", Text: "x 108", SentAt: time.Unix(1700000420, 0), ServerID: "108"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := fx.store.markMediaHintsBackfilled(); err != nil { // an incremental pass, not a backfill
		t.Fatal(err)
	}
	if rep := fx.sync(t); rep.NewMessages != 1 || rep.RenumberedChats != 0 {
		t.Fatalf("pass over a legacy chat = %+v, want just the one past the stored max", rep)
	}
	var gen, offset, last, anchor int64
	var anchorSID string
	if err := fx.store.db.QueryRow(`SELECT gen, local_id_offset, last_source_local_id, anchor_source_local_id, anchor_server_id FROM chat_sources WHERE chat_id=?`, renumberChat).
		Scan(&gen, &offset, &last, &anchor, &anchorSID); err != nil {
		t.Fatalf("chat_sources row: %v", err)
	}
	if gen != 0 || offset != 0 || last != 9 || anchor != 9 || anchorSID != "109" {
		t.Fatalf("chat_sources = gen %d offset %d last %d anchor %d/%s", gen, offset, last, anchor, anchorSID)
	}
}
