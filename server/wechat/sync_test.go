package wechat

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// syncFixture wires a Syncer whose decrypt step yields a prebuilt plaintext db
// (the same combined store buildPlainDB makes), so the orchestration can be
// tested without real crypto. It returns the syncer and the source layout.
type syncFixture struct {
	syncer   *Syncer
	store    *Store
	home     string
	acct     *Account
	plainSrc string // combined plaintext db that decrypt copies out
	badKeys  map[string]bool
}

func newSyncFixture(t *testing.T) *syncFixture {
	t.Helper()
	home := t.TempDir()
	makeSyncSources(t, home)
	acct, err := FindAccount(home)
	if err != nil {
		t.Fatalf("FindAccount: %v", err)
	}
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	plainSrc := filepath.Join(t.TempDir(), "combined.db")
	buildPlainDB(t, plainSrc)

	fx := &syncFixture{store: store, home: home, acct: acct, plainSrc: plainSrc, badKeys: map[string]bool{}}
	s := NewSyncer(store, acct, filepath.Join(t.TempDir(), "wtmp"))
	s.keyFn = func(relPath string) (string, error) {
		if fx.badKeys[relPath] {
			return "", ErrNoKey
		}
		return "deadbeef", nil
	}
	s.decryptFn = func(srcAbs, key, outPath string) error {
		return copyFile(fx.plainSrc, outPath)
	}
	fx.syncer = s
	return fx
}

// makeSyncSources creates the encrypted source files the syncer stats. Their
// bytes are irrelevant because decrypt is injected; only mtime/size matter.
func makeSyncSources(t *testing.T, home string) {
	base := filepath.Join(home, containerRel, "lixu_abc", "db_storage")
	for _, f := range []string{"contact/contact.db", "session/session.db", "message/message_0.db"} {
		p := filepath.Join(base, f)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("enc"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func (fx *syncFixture) srcPath(rel string) string {
	return filepath.Join(fx.home, containerRel, "lixu_abc", "db_storage", rel)
}

// touchSource rewrites a source file with new content so its mtime and size
// change, marking it as needing re-sync.
func (fx *syncFixture) touchSource(t *testing.T, rel string) {
	t.Helper()
	p := fx.srcPath(rel)
	if err := os.WriteFile(p, []byte("enc-changed-content"), 0600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}
}

func TestSyncOnceFull(t *testing.T) {
	fx := newSyncFixture(t)
	rep, err := fx.syncer.SyncOnce(context.Background())
	if err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
	if rep.ChangedDBs != 3 {
		t.Fatalf("ChangedDBs = %d, want 3", rep.ChangedDBs)
	}
	if rep.NewMessages != 10 { // 9 in the 1:1 chat + 1 group message
		t.Fatalf("NewMessages = %d, want 10", rep.NewMessages)
	}
	if len(rep.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", rep.Errors)
	}
	// Chats resolved to display names from contacts.
	chats, _ := fx.store.ListChats("", 10)
	if len(chats) != 2 {
		t.Fatalf("stored chats = %d, want 2", len(chats))
	}
	var group *Chat
	for i := range chats {
		if chats[i].ID == "100@chatroom" {
			group = &chats[i]
		}
	}
	if group == nil || group.DisplayName != "项目群" {
		t.Fatalf("group display name = %+v, want 项目群", group)
	}
}

func TestSyncOnceNoChange(t *testing.T) {
	fx := newSyncFixture(t)
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	rep, err := fx.syncer.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.ChangedDBs != 0 || rep.NewMessages != 0 {
		t.Fatalf("second pass = %+v, want no changes", rep)
	}
}

func TestSyncOnceIncremental(t *testing.T) {
	fx := newSyncFixture(t)
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A new message arrives in the 1:1 chat, and only that shard's file changes.
	addFriendMessage(t, fx.plainSrc, 10, "新消息 报价确认")
	fx.touchSource(t, "message/message_0.db")

	rep, err := fx.syncer.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.ChangedDBs != 1 {
		t.Fatalf("ChangedDBs = %d, want 1 (only the message shard)", rep.ChangedDBs)
	}
	if rep.NewMessages != 1 {
		t.Fatalf("NewMessages = %d, want 1", rep.NewMessages)
	}
}

func TestSyncOnceBackfillsHistoricMediaHints(t *testing.T) {
	fx := newSyncFixture(t)
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.store.db.Exec(`DELETE FROM media_hints`); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.store.db.Exec(`INSERT INTO media_schema_meta (key, value) VALUES (?, 'pending')
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, mediaHintBackfillKey); err != nil {
		t.Fatal(err)
	}
	fx.touchSource(t, "message/message_0.db")

	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	hints, err := fx.store.MediaHints()
	if err != nil || len(hints) != 4 {
		t.Fatalf("historic media hints = %+v, %v", hints, err)
	}
	pending, err := fx.store.mediaHintBackfillPending()
	if err != nil || pending {
		t.Fatalf("backfill should be marked complete, pending=%v err=%v", pending, err)
	}
}

func TestSyncOnceBadKeyIsolated(t *testing.T) {
	fx := newSyncFixture(t)
	fx.badKeys["message/message_0.db"] = true

	rep, err := fx.syncer.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errors) != 1 {
		t.Fatalf("errors = %v, want exactly one", rep.Errors)
	}
	// Contacts and chats still synced despite the message shard failing.
	if cs, _ := fx.store.ListChats("", 10); len(cs) != 2 {
		t.Fatalf("chats = %d, want 2 (contact/session still synced)", len(cs))
	}
	// The failed shard's state is not recorded, so it retries next time.
	if _, _, ok := fx.store.GetDBState("message/message_0.db"); ok {
		t.Fatal("failed shard should not have recorded sync state")
	}
	if _, _, ok := fx.store.GetDBState("contact/contact.db"); !ok {
		t.Fatal("contact db state should be recorded")
	}
}

func TestSyncTempCleaned(t *testing.T) {
	fx := newSyncFixture(t)
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(fx.syncer.tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temp dir not cleaned: %v", entries)
	}
}

// A pass that inserted messages records the account (the fixture's folder
// lixu_abc) and finds its sender id, here "lixu" from a message stored
// before the pass. A pass that inserted none leaves account_meta alone.
func TestSyncOnceRecordsTheSelfAccount(t *testing.T) {
	fx := newSyncFixture(t)
	if _, err := fx.store.InsertMessages([]Message{{ChatID: "wxid_test_note", LocalID: 1, Sender: "lixu", Kind: "text",
		Text: "测试", SentAt: time.Unix(1700000000, 0)}}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"contact/contact.db", "session/session.db", "message/message_0.db"} {
		fx.badKeys[rel] = true
	}
	rep, err := fx.syncer.SyncOnce(context.Background())
	if err != nil || rep.NewMessages != 0 {
		t.Fatalf("pass with every key refused = %+v, %v", rep, err)
	}
	if account, wxid, err := fx.store.Self(); err != nil || account != "" || wxid != "" {
		t.Fatalf("after a pass without new messages: Self = %q, %q, %v; want nothing", account, wxid, err)
	}

	fx.badKeys = map[string]bool{}
	rep, err = fx.syncer.SyncOnce(context.Background())
	if err != nil || rep.NewMessages != 10 || len(rep.Errors) != 0 {
		t.Fatalf("SyncOnce = %+v, %v", rep, err)
	}
	if account, wxid, err := fx.store.Self(); err != nil || account != "lixu_abc" || wxid != "lixu" {
		t.Fatalf("after a pass with new messages: Self = %q, %q, %v; want lixu_abc, lixu", account, wxid, err)
	}
}

// addFriendMessage inserts a new text row into the 1:1 chat's Msg table in the
// prebuilt plaintext db.
func addFriendMessage(t *testing.T, plainPath string, localID int, text string) {
	t.Helper()
	db, err := sql.Open("sqlite", plainPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	table := TableForChat("wxid_friend")
	if _, err := db.Exec(`INSERT INTO "`+table+`" (local_id, local_type, create_time, message_content, WCDB_CT_message_content, real_sender_id) VALUES (?,?,?,?,?,?)`, localID, 1, 1700000500, []byte(text), 0, 11); err != nil {
		t.Fatalf("add message: %v", err)
	}
}
