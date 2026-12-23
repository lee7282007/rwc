package wechat

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

// buildPlainDB creates a plaintext SQLite database shaped like a decrypted
// WeChat 4.x store: a contact table, a SessionTable, and one Msg_<md5> table
// for the chat "wxid_friend" plus a group "100@chatroom".
func buildPlainDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	stmts := []string{
		`CREATE TABLE contact (username TEXT, nick_name TEXT, remark TEXT, local_type INTEGER)`,
		`INSERT INTO contact VALUES ('wxid_friend','小王','老王', 0)`,
		`INSERT INTO contact VALUES ('100@chatroom','项目群','', 2)`,
		`INSERT INTO contact VALUES ('wxid_a','阿三','', 0)`,
		`CREATE TABLE SessionTable (username TEXT, summary TEXT, last_timestamp INTEGER)`,
		`INSERT INTO SessionTable VALUES ('wxid_friend','好的', 1700000200)`,
		`INSERT INTO SessionTable VALUES ('100@chatroom','收到', 1700000300)`,
		`INSERT INTO SessionTable VALUES ('empty', '', 0)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}

	// Message table for the 1:1 chat.
	friendTable := TableForChat("wxid_friend")
	if _, err := db.Exec(`CREATE TABLE "` + friendTable + `" (local_id INTEGER PRIMARY KEY, local_type INTEGER, create_time INTEGER, message_content BLOB, WCDB_CT_message_content INTEGER, server_id TEXT, real_sender_id INTEGER, packed_info_data BLOB)`); err != nil {
		t.Fatalf("create friend table: %v", err)
	}
	enc, _ := zstd.NewWriter(nil)
	zpacked := enc.EncodeAll([]byte("这是压缩过的报价 8500"), nil)
	rows := []struct {
		id       int
		typ      int
		ts       int
		content  []byte
		ct       int
		serverID string
		senderID int
		packed   []byte
	}{
		{1, 1, 1700000100, []byte("明天见"), 0, "", 1, nil}, // plain text, from the friend
		{2, 1, 1700000150, zpacked, 4, "", 4, nil},       // zstd text, from me
		{3, 3, 1700000160, []byte(`<msg><img md5="image-md5" length="100" hdlength="200"/></msg>`), 0, "", 1, []byte(`{"file_key":"image-key"}`)},
		{4, 49, 1700000180, []byte(`<msg><appmsg><title>季度报表.xlsx</title><des>财务</des><type>6</type><md5>abc123</md5><appattach><totallen>1024</totallen><attachid>attach-123</attachid><fileext>xlsx</fileext></appattach></appmsg></msg>`), 0, "", 1, nil},
		// WeChat gives a video's playlength in seconds, a voice's voicelength in milliseconds.
		{5, 43, 1700000190, []byte(`<msg><videomsg md5="video-md5" length="300" playlength="4"/></msg>`), 0, "", 1, []byte(`{"file_key":"video-key"}`)},
		{6, 34, 1700000200, []byte(`<msg><voicemsg voicelength="2500"/></msg>`), 0, "voice-server", 1, nil},
		{7, 42, 1700000210, []byte("card"), 0, "", 1, nil},
		{8, 48, 1700000220, []byte("location"), 0, "", 1, nil},
		{9, 50, 1700000230, []byte("call"), 0, "", 1, nil},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO "`+friendTable+`" (local_id, local_type, create_time, message_content, WCDB_CT_message_content, server_id, real_sender_id, packed_info_data) VALUES (?,?,?,?,?,?,?,?)`, r.id, r.typ, r.ts, r.content, r.ct, r.serverID, r.senderID, r.packed); err != nil {
			t.Fatalf("insert msg: %v", err)
		}
	}

	// Name2Id lets ChatIDsIn enumerate which conversations live in this db.
	// As in WeChat 4.x it has no id column: a message's real_sender_id is the
	// rowid of the sender's row (wxid_friend=1, 100@chatroom=2, wxid_a=3,
	// wxid_me=4, the account itself).
	if _, err := db.Exec(`CREATE TABLE Name2Id (user_name TEXT PRIMARY KEY, is_session INTEGER)`); err != nil {
		t.Fatalf("create Name2Id: %v", err)
	}
	for _, name := range []string{"wxid_friend", "100@chatroom", "wxid_a", "wxid_me"} {
		if _, err := db.Exec(`INSERT INTO Name2Id (user_name, is_session) VALUES (?, 0)`, name); err != nil {
			t.Fatalf("insert Name2Id: %v", err)
		}
	}

	// Group chat: sender is prefixed on the content as "wxid_a:\n".
	groupTable := TableForChat("100@chatroom")
	if _, err := db.Exec(`CREATE TABLE "` + groupTable + `" (local_id INTEGER PRIMARY KEY, local_type INTEGER, create_time INTEGER, message_content BLOB, WCDB_CT_message_content INTEGER, server_id TEXT, real_sender_id INTEGER, packed_info_data BLOB)`); err != nil {
		t.Fatalf("create group table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO "`+groupTable+`" (local_id, local_type, create_time, message_content, WCDB_CT_message_content, real_sender_id) VALUES (1, 1, 1700000300, ?, 0, 3)`, []byte("收到")); err != nil {
		t.Fatalf("insert group msg: %v", err)
	}
}

// packed_info_data is a protobuf blob, not JSON: field tags and length bytes
// surround ASCII strings, one of which is the media file's 32-hex name.
func TestExtractFileKeyFromBinaryPackedInfo(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	packed := append([]byte{0x08, 0x02, 0x12, 0x20}, "0123456789ABCDEF0123456789ABCDEF"...)
	packed = append(packed, 0x1a, 0x28)
	packed = append(packed, "0123456789abcdef0123456789abcdef01234567"...) // 40 hex: not a key
	packed = append(packed, 0x22, 0x03, 'a', 'b', 'c')
	got := strings.Fields(extractFileKey(string(packed)))
	if len(got) != 1 || got[0] != key {
		t.Fatalf("extractFileKey = %q, want only %q", got, key)
	}
}

func TestReadContacts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "contact.db")
	buildPlainDB(t, path)
	got, err := ReadContacts(path)
	if err != nil {
		t.Fatalf("ReadContacts: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d contacts, want 3", len(got))
	}
	var friend, group *Contact
	for i := range got {
		switch got[i].WxID {
		case "wxid_friend":
			friend = &got[i]
		case "100@chatroom":
			group = &got[i]
		}
	}
	if friend == nil || friend.Remark != "老王" || friend.Nick != "小王" || friend.IsGroup {
		t.Fatalf("friend contact wrong: %+v", friend)
	}
	if group == nil || !group.IsGroup {
		t.Fatalf("group contact wrong: %+v", group)
	}
}

func TestReadChats(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.db")
	buildPlainDB(t, path)
	got, err := ReadChats(path)
	if err != nil {
		t.Fatalf("ReadChats: %v", err)
	}
	// "empty" has last_timestamp 0 and is excluded.
	if len(got) != 2 {
		t.Fatalf("got %d chats, want 2", len(got))
	}
	if got[0].ID != "100@chatroom" {
		t.Fatalf("chats not ordered by recency: %+v", got)
	}
	if got[0].LastAt.Unix() != 1700000300 {
		t.Fatalf("LastAt = %d", got[0].LastAt.Unix())
	}
}

func TestReadMessages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "message_0.db")
	buildPlainDB(t, path)

	msgs, err := ReadMessages(path, "wxid_friend", 0)
	if err != nil {
		t.Fatalf("ReadMessages: %v", err)
	}
	if len(msgs) != 9 {
		t.Fatalf("got %d messages, want 9", len(msgs))
	}
	if msgs[0].Text != "明天见" || msgs[0].Kind != "text" {
		t.Fatalf("msg1 wrong: %+v", msgs[0])
	}
	if msgs[1].Text != "这是压缩过的报价 8500" {
		t.Fatalf("zstd not decompressed: %q", msgs[1].Text)
	}
	if msgs[2].Kind != "image" || msgs[2].Text != "[图片]" {
		t.Fatalf("image placeholder wrong: %+v", msgs[2])
	}
	if msgs[3].Kind != "app" || msgs[3].Text != "[文件] 季度报表.xlsx" {
		t.Fatalf("appmsg title wrong: %+v", msgs[3])
	}
	if msgs[6].Text != "[名片]" || msgs[7].Text != "[位置]" || msgs[8].Text != "[通话]" {
		t.Fatalf("structured placeholders wrong: %+v %+v %+v", msgs[6], msgs[7], msgs[8])
	}

	// Incremental: only messages after local_id 2.
	after, err := ReadMessages(path, "wxid_friend", 2)
	if err != nil {
		t.Fatalf("ReadMessages after: %v", err)
	}
	if len(after) != 7 || after[0].LocalID != 3 {
		t.Fatalf("incremental wrong: %+v", after)
	}
}

func TestReadMessagesExtractsFileMediaHint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "message_0.db")
	buildPlainDB(t, path)

	msgs, err := ReadMessages(path, "wxid_friend", 0)
	if err != nil {
		t.Fatalf("ReadMessages: %v", err)
	}
	imageHint := msgs[2].MediaHint
	if imageHint == nil || imageHint.Kind != "image" || imageHint.MD5 != "image-md5" || imageHint.Size != 200 || imageHint.FileKey != "image-key" || imageHint.Month != "2023-11" {
		t.Fatalf("image MediaHint = %+v", imageHint)
	}
	hint := msgs[3].MediaHint
	if hint == nil || hint.Kind != "file" || hint.FileName != "季度报表.xlsx" || hint.Size != 1024 || hint.StableID != "attach-123" || hint.MD5 != "abc123" || hint.FileExt != "xlsx" {
		t.Fatalf("file MediaHint = %+v", hint)
	}
	videoHint := msgs[4].MediaHint
	if videoHint == nil || videoHint.Kind != "video" || videoHint.MD5 != "video-md5" || videoHint.Size != 300 || videoHint.DurationMS != 4000 || videoHint.FileKey != "video-key" {
		t.Fatalf("video MediaHint = %+v", videoHint)
	}
	voiceHint := msgs[5].MediaHint
	if voiceHint == nil || voiceHint.Kind != "voice" || voiceHint.ServerID != "voice-server" || voiceHint.DurationMS != 2500 {
		t.Fatalf("voice MediaHint = %+v", voiceHint)
	}
}

// withFlags packs WeChat's transport flags into the high 32 bits of a type
// value. It is not a constant expression, so this file still compiles where
// int is 32 bits (the flags are then dropped, leaving the base type).
func withFlags(flags, base int64) int { return int(flags<<32 | base) }

func TestClassifyMessageUsesBaseLocalTypeWhenFlagsArePresent(t *testing.T) {
	flaggedFileType := withFlags(57, 49)
	_, kind, _, hint := classifyMessage(flaggedFileType, `<msg><appmsg><title>report.pdf</title><type>6</type><appattach><totallen>9</totallen><attachid>attach-1</attachid></appattach></appmsg></msg>`, false)
	if kind != "app" || hint == nil || hint.StableID != "attach-1" {
		t.Fatalf("flagged file type = kind %q hint %+v", kind, hint)
	}
}

func TestDecodeContentUsesBaseCompressionTypeWhenFlagsArePresent(t *testing.T) {
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	packed := enc.EncodeAll([]byte("compressed file metadata"), nil)
	enc.Close()
	flaggedZstd := withFlags(9, 4)
	if got := decodeContent(packed, flaggedZstd); got != "compressed file metadata" {
		t.Fatalf("flagged zstd content = %q", got)
	}
}

func TestDecodeContentDetectsZstdWhenCompressionMarkerIsUnavailable(t *testing.T) {
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	packed := enc.EncodeAll([]byte("file metadata without reliable marker"), nil)
	enc.Close()
	if got := decodeContent(packed, 0); got != "file metadata without reliable marker" {
		t.Fatalf("unmarked zstd content = %q", got)
	}
}

func TestReadMessagesGroupSender(t *testing.T) {
	path := filepath.Join(t.TempDir(), "message_0.db")
	buildPlainDB(t, path)

	msgs, err := ReadMessages(path, "100@chatroom", 0)
	if err != nil {
		t.Fatalf("ReadMessages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("got %d, want 1", len(msgs))
	}
	if msgs[0].Sender != "wxid_a" || msgs[0].Text != "收到" {
		t.Fatalf("group sender/text wrong: %+v", msgs[0])
	}
}

// In a 1:1 chat each message's real_sender_id tells the friend's messages
// from the account's own, through the Name2Id rowid.
func TestReadMessagesResolvesOneToOneSenders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "message_0.db")
	buildPlainDB(t, path)

	msgs, err := ReadMessages(path, "wxid_friend", 0)
	if err != nil {
		t.Fatalf("ReadMessages: %v", err)
	}
	if msgs[0].Sender != "wxid_friend" || msgs[1].Sender != "wxid_me" {
		t.Fatalf("senders = %q, %q; want wxid_friend then wxid_me", msgs[0].Sender, msgs[1].Sender)
	}
}

func TestChatIDsIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "message_0.db")
	buildPlainDB(t, path)
	ids, err := ChatIDsIn(path)
	if err != nil {
		t.Fatalf("ChatIDsIn: %v", err)
	}
	// wxid_a has a Name2Id row but no Msg_ table, so it is excluded.
	got := map[string]bool{}
	for _, id := range ids {
		got[id] = true
	}
	if !got["wxid_friend"] || !got["100@chatroom"] {
		t.Fatalf("ChatIDsIn = %v, want the two chats with tables", ids)
	}
	if got["wxid_a"] {
		t.Fatalf("ChatIDsIn should exclude wxid_a (no Msg_ table)")
	}
}

func TestReadMessagesNoTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "message_0.db")
	buildPlainDB(t, path)
	// A chat with no table in this db returns no rows, not an error.
	msgs, err := ReadMessages(path, "wxid_nobody", 0)
	if err != nil {
		t.Fatalf("ReadMessages: %v", err)
	}
	if len(msgs) != 0 {
		t.Fatalf("got %d, want 0", len(msgs))
	}
}
