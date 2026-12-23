package wechat

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExportVoiceRecordsCopiesOnlyServerIDMatchedSilkAndLinksMessage(t *testing.T) {
	plain := buildVoiceDB(t, []voiceRecord{
		{serverID: "server-1", payload: append([]byte{2}, []byte("#!SILK_V3\x01voice")...)},
		{serverID: "unmatched", payload: append([]byte{2}, []byte("#!SILK_V3\x02voice")...)},
	})
	before, err := os.ReadFile(plain)
	if err != nil {
		t.Fatal(err)
	}
	store := testStore(t)
	if err := store.UpsertMediaHint("chat", 7, MediaHint{Kind: "voice", ServerID: "server-1", DurationMS: 1500, Month: "2026-09"}); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	importer := NewMediaImporter(store, &Account{}, dataDir)

	report, err := importer.exportVoiceRecords(context.Background(), plain, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Exported != 1 || report.Reused != 0 || report.Unmatched != 1 || report.Invalid != 0 {
		t.Fatalf("report = %+v", report)
	}
	assets, err := store.MediaAssets()
	if err != nil || len(assets) != 1 {
		t.Fatalf("assets = %+v, %v", assets, err)
	}
	asset := assets[0]
	if asset.Kind != "voice" || filepath.Ext(asset.RelPath) != ".silk" || asset.MIME != "audio/x-silk" {
		t.Fatalf("asset = %+v", asset)
	}
	got, err := os.ReadFile(filepath.Join(dataDir, "wechat-media", asset.RelPath))
	if err != nil || !bytes.Equal(got, append([]byte{2}, []byte("#!SILK_V3\x01voice")...)) {
		t.Fatalf("managed silk = %q, %v", got, err)
	}
	links, err := store.MessageMedia("chat", 7)
	if err != nil || len(links) != 1 || links[0].MatchMethod != "db_key" || links[0].SHA256 != asset.SHA256 {
		t.Fatalf("links = %+v, %v", links, err)
	}
	after, err := os.ReadFile(plain)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("voice source changed: %v", err)
	}
}

func TestExportVoiceRecordsRejectsUnframedPayloadWithoutLinking(t *testing.T) {
	plain := buildVoiceDB(t, []voiceRecord{{serverID: "server-1", payload: []byte("not-silk")}})
	store := testStore(t)
	if err := store.UpsertMediaHint("chat", 7, MediaHint{Kind: "voice", ServerID: "server-1"}); err != nil {
		t.Fatal(err)
	}
	importer := NewMediaImporter(store, &Account{}, t.TempDir())

	report, err := importer.exportVoiceRecords(context.Background(), plain, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Invalid != 1 || report.Exported != 0 {
		t.Fatalf("report = %+v", report)
	}
	links, err := store.MessageMedia("chat", 7)
	if err != nil || len(links) != 0 {
		t.Fatalf("invalid voice linked: %+v, %v", links, err)
	}
}

func TestMediaImporterExportsVoiceDBIncrementally(t *testing.T) {
	root := t.TempDir()
	acctRoot := filepath.Join(root, "account")
	source := filepath.Join(acctRoot, "db_storage", "message", "media_0.db")
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("encrypted-source-stays-read-only"), 0600); err != nil {
		t.Fatal(err)
	}
	plain := buildVoiceDB(t, []voiceRecord{{serverID: "server-1", payload: append([]byte{2}, []byte("#!SILK_V3\x01voice")...)}})
	before, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	store := testStore(t)
	if err := store.UpsertMediaHint("chat", 7, MediaHint{Kind: "voice", ServerID: "server-1"}); err != nil {
		t.Fatal(err)
	}
	importer := NewMediaImporter(store, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, t.TempDir())
	importer.SetVoiceTempDir(filepath.Join(t.TempDir(), "voice"))
	importer.voiceKey = func(string) (string, error) { return "test-key", nil }
	importer.voiceDecrypt = func(_, _, out string) error { return copyFile(plain, out) }

	first, err := importer.ExportVoiceOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if first.Exported != 1 || first.Reused != 0 {
		t.Fatalf("first report = %+v", first)
	}
	second, err := importer.ExportVoiceOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.Exported != 0 || second.Reused != 0 {
		t.Fatalf("unchanged voice DB was re-exported: %+v", second)
	}
	after, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("encrypted voice source changed: %v", err)
	}
}

func TestStoredVoiceExportLinksMessageAddedAfterDatabaseWasRead(t *testing.T) {
	store := testStore(t)
	if err := store.UpsertMediaAsset(MediaAsset{SHA256: "voice-sha", RelPath: "vo/voice-sha.silk", MIME: "audio/x-silk", Kind: "voice", Size: 12}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordVoiceExport("server-1", "voice-sha"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertMediaHint("chat", 7, MediaHint{Kind: "voice", ServerID: "server-1"}); err != nil {
		t.Fatal(err)
	}
	if n, err := store.LinkStoredVoiceExports(); err != nil || n != 1 {
		t.Fatalf("linked = %d, %v", n, err)
	}
	links, err := store.MessageMedia("chat", 7)
	if err != nil || len(links) != 1 || links[0].SHA256 != "voice-sha" || links[0].MatchMethod != "db_key" {
		t.Fatalf("links = %+v, %v", links, err)
	}
}

// Voice audio is written only to the external media volume: with the volume
// unplugged nothing is decrypted or created, and the run says why.
func TestExportVoiceOnceNeedsTheMediaVolume(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": {{serverID: "server-1", payload: silkPayload(1)}}})
	missing := filepath.Join(t.TempDir(), "unplugged")
	fx.importer.dataDir = missing

	if _, err := fx.importer.ExportVoiceOnce(context.Background()); !errors.Is(err, ErrMediaVolumeUnavailable) {
		t.Fatalf("err = %v, want ErrMediaVolumeUnavailable", err)
	}
	if len(fx.keys) != 0 || len(fx.decrypts) != 0 {
		t.Fatalf("keys %v / decrypts %v requested without a media volume", fx.keys, fx.decrypts)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("missing media volume was created: %v", err)
	}
	if got := fx.importer.VoiceStatus(); got.Running || len(got.Errors) == 0 {
		t.Fatalf("voice status = %+v, want a finished run that names the error", got)
	}
}

// WeChat may keep voice audio in more than one media_N.db shard. Each one is
// exported under its own checkpoint, the run counts every shard it saw, and
// sidecars and other databases in the folder are left alone.
func TestExportVoiceOnceReadsEveryMediaShard(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{
		"media_0.db": {{serverID: "server-1", payload: silkPayload(1)}},
		"media_1.db": {{serverID: "server-2", payload: silkPayload(2)}},
	}, "media_0.db-wal", "media_0.db-shm", "message_0.db", "message_fts.db")
	for i, id := range []string{"server-1", "server-2"} {
		if err := fx.store.UpsertMediaHint("chat", int64(i+1), MediaHint{Kind: "voice", ServerID: id}); err != nil {
			t.Fatal(err)
		}
	}

	status, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || len(status.Errors) > 0 {
		t.Fatalf("export: %v %v", err, status.Errors)
	}
	if status.MediaDBs != 2 || status.Exported != 2 || status.Skipped != 0 {
		t.Fatalf("status = %+v, want both media shards seen and exported", status)
	}
	if got := fx.importer.VoiceStatus(); got.MediaDBs != 2 || got.Exported != 2 || got.Running {
		t.Fatalf("published voice status = %+v", got)
	}
	if want := []string{"message/media_0.db", "message/media_1.db"}; !slices.Equal(fx.keys, want) {
		t.Fatalf("keys asked for %v, want %v", fx.keys, want)
	}
	for localID := int64(1); localID <= 2; localID++ {
		if links, err := fx.store.MessageMedia("chat", localID); err != nil || len(links) != 1 || links[0].MatchMethod != "db_key" {
			t.Fatalf("voice %d links = %+v, %v", localID, links, err)
		}
	}
	for _, rel := range []string{"message/media_0.db", "message/media_1.db"} {
		if _, _, ok := fx.store.GetDBState(rel); !ok {
			t.Fatalf("no checkpoint for %s", rel)
		}
	}

	again, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || again.MediaDBs != 2 || again.Skipped != 2 || again.Exported+again.Reused != 0 {
		t.Fatalf("second run = %+v, %v; want both unchanged shards skipped", again, err)
	}
	if fx.decrypts["media_0.db"] != 1 || fx.decrypts["media_1.db"] != 1 || len(fx.decrypts) != 2 {
		t.Fatalf("decrypts = %v, want each shard once", fx.decrypts)
	}
}

// A voice row whose message has not synced yet is not lost: once that voice
// message arrives, the next run exports the shard again although the shard's
// mtime and size are unchanged. With nothing new after that, it is skipped.
func TestExportVoiceOnceRetriesRowsWhoseMessageArrivesLater(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": {
		{serverID: "server-1", payload: silkPayload(1)},
		{serverID: "server-2", payload: silkPayload(2)},
	}})
	fx.hint(t, 1, "server-1")
	first, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || first.Exported != 1 || first.Unmatched != 1 {
		t.Fatalf("first run = %+v, %v; want server-2 unmatched", first, err)
	}
	before := fx.stat(t, "media_0.db")

	fx.hint(t, 2, "server-2") // text sync catches up with server-2's message
	second, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || second.Skipped != 0 || second.Exported != 1 || second.Reused != 1 || second.Unmatched != 0 {
		t.Fatalf("second run = %+v, %v; want server-2 exported now", second, err)
	}
	if after := fx.stat(t, "media_0.db"); !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Fatal("the shard itself changed; the test must keep its mtime and size")
	}
	if links, err := fx.store.MessageMedia("chat", 2); err != nil || len(links) != 1 || links[0].MatchMethod != "db_key" {
		t.Fatalf("late voice links = %+v, %v", links, err)
	}

	third, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || third.Skipped != 1 || fx.decrypts["media_0.db"] != 2 {
		t.Fatalf("third run = %+v, %v, decrypts %v; want the shard skipped", third, err, fx.decrypts)
	}
}

// A shard is skipped only when nothing in it could match anew: the shard is
// unchanged and either no voice message arrived since, or every row already
// matched last time. A changed shard is always read again.
func TestExportVoiceOnceSkipsShardsWithNothingNewToMatch(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{
		"media_0.db": {{serverID: "server-1", payload: silkPayload(1)}},
		"media_1.db": {{serverID: "server-2", payload: silkPayload(2)}, {serverID: "server-3", payload: silkPayload(3)}},
	})
	fx.hint(t, 1, "server-1")
	fx.hint(t, 2, "server-2")
	if first, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || first.Exported != 2 || first.Unmatched != 1 {
		t.Fatalf("first run = %+v, %v", first, err)
	}
	if again, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || again.Skipped != 2 {
		t.Fatalf("unchanged run = %+v, %v; want both shards skipped", again, err)
	}

	// A voice message whose audio is in neither shard: media_0.db had no
	// unmatched rows, so only media_1.db is worth reading again.
	fx.hint(t, 9, "server-9")
	third, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || third.Skipped != 1 || third.Unmatched != 1 {
		t.Fatalf("third run = %+v, %v", third, err)
	}
	if fx.decrypts["media_0.db"] != 1 || fx.decrypts["media_1.db"] != 2 {
		t.Fatalf("decrypts = %v, want only media_1.db read again", fx.decrypts)
	}

	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(fx.dir, "media_0.db"), later, later); err != nil {
		t.Fatal(err)
	}
	fourth, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || fourth.Skipped != 1 || fourth.Reused != 1 || fx.decrypts["media_0.db"] != 2 {
		t.Fatalf("fourth run = %+v, %v, decrypts %v; want the changed media_0.db read again", fourth, err, fx.decrypts)
	}
}

// A shard checkpointed by an older node, by mtime and size only, never had its
// unmatched rows counted, so it is exported once more.
func TestExportVoiceOnceRereadsShardCheckpointedWithoutHintWatermark(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": {
		{serverID: "server-1", payload: silkPayload(1)},
		{serverID: "server-2", payload: silkPayload(2)},
	}})
	fx.hint(t, 1, "server-1")
	fx.hint(t, 2, "server-2")
	info := fx.stat(t, "media_0.db")
	if err := fx.store.SetDBState("message/media_0.db", info.ModTime().Unix(), info.Size()); err != nil {
		t.Fatal(err)
	}

	status, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || status.Skipped != 0 || status.Exported != 2 {
		t.Fatalf("status = %+v, %v; want the legacy checkpoint read again", status, err)
	}
	if again, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || again.Skipped != 1 {
		t.Fatalf("next run = %+v, %v; want the new checkpoint honored", again, err)
	}
}

// Rows still waiting for their voice message stay visible in the status
// while their shard is skipped, and drop out once they are exported.
func TestVoiceStatusCountsRowsStillWaitingForTheirMessage(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{
		"media_0.db": {{serverID: "server-1", payload: silkPayload(1)}, {serverID: "server-2", payload: silkPayload(2)}},
		"media_1.db": {{serverID: "server-3", payload: silkPayload(3)}},
	})
	if first, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || first.Unmatched != 3 || first.Waiting != 3 {
		t.Fatalf("first run = %+v, %v; want 3 rows waiting", first, err)
	}
	if again, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || again.Skipped != 2 || again.Unmatched != 0 || again.Waiting != 3 {
		t.Fatalf("skipped run = %+v, %v; want the 3 rows still waiting", again, err)
	}
	fx.hint(t, 1, "server-1")
	if third, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || third.Exported != 1 || third.Waiting != 2 {
		t.Fatalf("third run = %+v, %v; want 2 rows still waiting", third, err)
	}
	if got := fx.importer.VoiceStatus(); got.Waiting != 2 {
		t.Fatalf("published voice status = %+v", got)
	}
}

// The live store predates the voice checkpoint columns. Opening it adds them
// and keeps its rows, and its media shard checkpoint reads as one without a
// watermark, so that shard is exported once more.
func TestOpenStoreAddsVoiceCheckpointColumnsToExistingSyncState(t *testing.T) {
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "wechat.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`CREATE TABLE sync_state (rel_path TEXT PRIMARY KEY, mtime INTEGER, size INTEGER);
		INSERT INTO sync_state (rel_path, mtime, size) VALUES ('message/media_0.db', 5, 6);
		CREATE TABLE media_schema_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		INSERT INTO media_schema_meta (key, value) VALUES (?, 'done');`, mediaHintBackfillKey); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	c, found, err := s.voiceShardCheckpoint("message/media_0.db")
	if err != nil || !found || c.MTime != 5 || c.Size != 6 || c.HintMark != "" {
		t.Fatalf("checkpoint = %+v, %v, %v; want the old row without a watermark", c, found, err)
	}
	if c.covers(DBRef{ModTime: time.Unix(5, 0), Size: 6}, "0:0") {
		t.Fatal("a checkpoint without a watermark must not skip its shard")
	}
}

// Voice export runs on its own ticker beside the media passes: while a long
// media pass holds the importer (a multi-hour walk of migrated images), voice
// audio is still exported.
func TestMediaImporterRunExportsVoiceWhileAMediaPassIsBusy(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": {{serverID: "server-1", payload: silkPayload(1)}}})
	fx.hint(t, 1, "server-1")
	fx.importer.runMu.Lock() // a media pass is in progress
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		fx.importer.Run(ctx, time.Hour)
		close(done)
	}()
	defer func() {
		cancel()
		fx.importer.runMu.Unlock()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Run did not stop after its context was cancelled")
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		links, err := fx.store.MessageMedia("chat", 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(links) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("voice audio was not exported while a media pass was busy")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// voiceFixture is an account whose message folder holds stand-in media
// shards. The importer's key and decrypt hooks hand back each shard's
// plaintext fixture and record what was asked of them; the stand-in sources
// themselves are only ever read. Its voice file writes are counted, and
// onWrite, when set, runs before each one.
type voiceFixture struct {
	store    *Store
	importer *MediaImporter
	acct     *Account
	dataDir  string         // the media volume
	tmp      string         // the importer's local voice temp folder
	dir      string         // the account's db_storage/message folder
	keys     []string       // relPaths the key hook was asked for
	decrypts map[string]int // shard file name -> times decrypted
	plains   map[string]string
	writes   atomic.Int32 // voice files written
	onWrite  func(n int32)
}

// newVoiceFixture lays out one stand-in source per shard (plus each name in
// others, as an empty file) and builds the importer around them.
func newVoiceFixture(t *testing.T, shards map[string][]voiceRecord, others ...string) *voiceFixture {
	t.Helper()
	dbStorage := filepath.Join(t.TempDir(), "account", "db_storage")
	fx := &voiceFixture{
		store: testStore(t), acct: &Account{WxID: "test", DBStorageDir: dbStorage},
		dataDir: t.TempDir(), tmp: filepath.Join(t.TempDir(), "wechat-tmp", "voice"),
		dir: filepath.Join(dbStorage, "message"), decrypts: map[string]int{}, plains: map[string]string{},
	}
	if err := os.MkdirAll(fx.dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, records := range shards {
		if err := os.WriteFile(filepath.Join(fx.dir, name), []byte("encrypted "+name), 0600); err != nil {
			t.Fatal(err)
		}
		fx.plains[name] = buildVoiceDB(t, records)
	}
	for _, name := range others {
		if err := os.WriteFile(filepath.Join(fx.dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	fx.importer = fx.newImporter()
	return fx
}

// newImporter builds an importer over the fixture's store, account, media
// volume and temp folder, as a (re)started node would: it reads every shard
// it is asked to, at once.
func (fx *voiceFixture) newImporter() *MediaImporter {
	m := NewMediaImporter(fx.store, fx.acct, fx.dataDir)
	m.SetVoiceTempDir(fx.tmp)
	m.voiceMinInterval = 0
	m.voiceKey = func(relPath string) (string, error) {
		fx.keys = append(fx.keys, relPath)
		return "test-key", nil
	}
	m.voiceDecrypt = func(src, _, out string) error {
		name := filepath.Base(src)
		fx.decrypts[name]++
		plain, ok := fx.plains[name]
		if !ok {
			return errors.New("no fixture for " + name)
		}
		return copyFile(plain, out)
	}
	m.voiceWrite = func(dest string, data []byte) error {
		n := fx.writes.Add(1)
		if fx.onWrite != nil {
			fx.onWrite(n)
		}
		return atomicWrite(dest, data)
	}
	return m
}

// hint records a voice message with the given server ID, as text sync does.
func (fx *voiceFixture) hint(t *testing.T, localID int64, serverID string) {
	t.Helper()
	if err := fx.store.UpsertMediaHint("chat", localID, MediaHint{Kind: "voice", ServerID: serverID}); err != nil {
		t.Fatal(err)
	}
}

func (fx *voiceFixture) stat(t *testing.T, name string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(filepath.Join(fx.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// silkPayload is a distinct WeChat-framed SILK payload per n.
func silkPayload(n byte) []byte {
	return append([]byte{2}, append([]byte("#!SILK_V3"), n, 'v')...)
}

type voiceRecord struct {
	serverID string
	payload  []byte
}

func buildVoiceDB(t *testing.T, records []voiceRecord) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "media_0.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE VoiceInfo (chat_name_id INTEGER, create_time INTEGER, data_index INTEGER, local_id INTEGER, svr_id TEXT, voice_data BLOB)`); err != nil {
		t.Fatal(err)
	}
	for i, record := range records {
		if _, err := db.Exec(`INSERT INTO VoiceInfo(chat_name_id,create_time,data_index,local_id,svr_id,voice_data) VALUES(?,?,?,?,?,?)`, 1, time.Now().Unix(), i, i, record.serverID, record.payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// manyVoices is n voice rows server-1..server-n, each with its own payload.
func manyVoices(n int) []voiceRecord {
	out := make([]voiceRecord, n)
	for i := range out {
		out[i] = voiceRecord{serverID: fmt.Sprintf("server-%d", i+1), payload: silkPayload(byte(i + 1))}
	}
	return out
}

// hintAll records a voice message for server-1..server-n.
func (fx *voiceFixture) hintAll(t *testing.T, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		fx.hint(t, int64(i), fmt.Sprintf("server-%d", i))
	}
}

// pathWithin reports whether path is dir or lies inside it.
func pathWithin(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// entries lists a folder's names; a missing folder has none.
func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func (fx *voiceFixture) legacyTmp() string {
	return filepath.Join(fx.dataDir, "wechat-media", ".voice-tmp")
}

// The plaintext copy of a media shard is made in the node's local temp
// folder, never on the media volume, which is removable and mirrored to the
// secondary backup. Once its shard is done, it is gone together with every
// file made beside it (the decrypt hook's staged copy, SQLite sidecars).
func TestExportVoiceOnceKeepsPlaintextInTheLocalTempFolder(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": {{serverID: "server-1", payload: silkPayload(1)}}})
	fx.hint(t, 1, "server-1")
	decrypt := fx.importer.voiceDecrypt
	fx.importer.voiceDecrypt = func(src, key, out string) error {
		if !pathWithin(fx.tmp, out) || pathWithin(fx.dataDir, out) {
			t.Errorf("plaintext written to %s, want it inside %s", out, fx.tmp)
		}
		for _, side := range []string{".enc", "-wal", "-shm", "-journal"} {
			if err := os.WriteFile(out+side, []byte("x"), 0600); err != nil {
				return err
			}
		}
		return decrypt(src, key, out)
	}

	status, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || len(status.Errors) > 0 || status.Exported != 1 {
		t.Fatalf("export = %+v, %v", status, err)
	}
	if left := entries(t, fx.tmp); len(left) != 0 {
		t.Fatalf("voice temp folder still holds %v", left)
	}
	if _, err := os.Stat(fx.legacyTmp()); !os.IsNotExist(err) {
		t.Fatalf("a temp folder was made on the media volume (err %v)", err)
	}
}

// A shard that fails after its plaintext was made still has it removed: a
// plaintext that is not a database, and a decrypt that fails halfway.
func TestExportVoiceOnceRemovesPlaintextWhenAShardFails(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{
		"media_0.db": {{serverID: "server-1", payload: silkPayload(1)}},
		"media_1.db": nil, "media_2.db": nil,
	})
	fx.hint(t, 1, "server-1")
	decrypt := fx.importer.voiceDecrypt
	fx.importer.voiceDecrypt = func(src, key, out string) error {
		switch filepath.Base(src) {
		case "media_1.db":
			_ = os.WriteFile(out+".enc", []byte("staged"), 0600)
			return os.WriteFile(out, []byte("not a database"), 0600)
		case "media_2.db":
			_ = os.WriteFile(out, []byte("half"), 0600)
			return errors.New("decrypt failed")
		}
		return decrypt(src, key, out)
	}

	status, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || status.Exported != 1 || len(status.Errors) != 2 {
		t.Fatalf("export = %+v, %v; want media_0.db exported and the other two failed", status, err)
	}
	if left := entries(t, fx.tmp); len(left) != 0 {
		t.Fatalf("voice temp folder still holds %v", left)
	}
}

// Plaintext a killed run left behind, in the local temp folder or, from
// older nodes, in the media volume's .voice-tmp, is removed when the next
// run starts, even when that run has no shard to read.
func TestExportVoiceOnceSweepsStaleTempFoldersAtStart(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": {{serverID: "server-1", payload: silkPayload(1)}}})
	fx.hint(t, 1, "server-1")
	if first, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || first.Exported != 1 {
		t.Fatalf("first run = %+v, %v", first, err)
	}
	for _, path := range []string{
		filepath.Join(fx.tmp, "shard-1", "plain.db"), filepath.Join(fx.tmp, "shard-1", "plain.db.enc"),
		filepath.Join(fx.tmp, "media-1.plain-wal"),
		filepath.Join(fx.legacyTmp(), "media-2.plain"), filepath.Join(fx.legacyTmp(), "media-2.plain-shm"),
		filepath.Join(fx.legacyTmp(), "._media-2.plain"),
	} {
		writeFile(t, path, "plaintext")
	}

	restarted := fx.newImporter()
	status, err := restarted.ExportVoiceOnce(context.Background())
	if err != nil || len(status.Errors) > 0 || status.Skipped != 1 || fx.decrypts["media_0.db"] != 1 {
		t.Fatalf("restarted run = %+v, %v, decrypts %v; want the shard skipped", status, err, fx.decrypts)
	}
	if left := entries(t, fx.tmp); len(left) != 0 {
		t.Fatalf("voice temp folder still holds %v", left)
	}
	if _, err := os.Stat(fx.legacyTmp()); !os.IsNotExist(err) {
		t.Fatalf("the media volume's .voice-tmp was not removed (err %v)", err)
	}
	assets, err := fx.store.MediaAssets()
	if err != nil || len(assets) != 1 {
		t.Fatalf("assets = %+v, %v", assets, err)
	}
	if _, err := os.Stat(filepath.Join(fx.dataDir, "wechat-media", assets[0].RelPath)); err != nil {
		t.Fatalf("the exported voice went with the temp folder: %v", err)
	}
}

// Without a local temp folder there is nowhere safe for the plaintext: the
// run asks for no key, decrypts nothing and says why. It never falls back to
// the media volume.
func TestExportVoiceOnceNeedsALocalTempFolder(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": {{serverID: "server-1", payload: silkPayload(1)}}})
	fx.importer.voiceTmp = ""

	if _, err := fx.importer.ExportVoiceOnce(context.Background()); err == nil {
		t.Fatal("export without a local temp folder succeeded")
	}
	if len(fx.keys) != 0 || len(fx.decrypts) != 0 {
		t.Fatalf("keys %v / decrypts %v requested without a local temp folder", fx.keys, fx.decrypts)
	}
	if _, err := os.Stat(fx.legacyTmp()); !os.IsNotExist(err) {
		t.Fatalf("a temp folder was made on the media volume (err %v)", err)
	}
	if got := fx.importer.VoiceStatus(); got.Running || len(got.Errors) == 0 {
		t.Fatalf("voice status = %+v, want the missing temp folder reported", got)
	}
}

// The plaintext and the decrypt hook's staged copy need about twice the
// shard on the local disk. With less free than that plus a margin, the shard
// is left for a later run with an error, and nothing is decrypted.
func TestExportVoiceOnceSkipsAShardWhenLocalDiskIsLow(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": {{serverID: "server-1", payload: silkPayload(1)}}})
	fx.hint(t, 1, "server-1")
	need := 2*uint64(fx.stat(t, "media_0.db").Size()) + voiceDiskHeadroom
	free := need - 1
	fx.importer.voiceFreeSpace = func(dir string) (uint64, error) {
		if !pathWithin(fx.tmp, dir) {
			t.Errorf("free space asked for %s, want the local temp folder", dir)
		}
		return free, nil
	}

	status, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || len(status.Errors) != 1 || !strings.Contains(status.Errors[0], "not enough local disk space") {
		t.Fatalf("low-disk run = %+v, %v", status, err)
	}
	if len(fx.decrypts) != 0 {
		t.Fatalf("decrypted with too little disk: %v", fx.decrypts)
	}
	free = need
	if status, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || len(status.Errors) != 0 || status.Exported != 1 {
		t.Fatalf("run with enough disk = %+v, %v", status, err)
	}
}

// The live plaintext's header says WAL. Opened the old way, SQLite made
// -wal and -shm files beside it (and could write to it); the export now
// opens it immutable and read-only, so neither happens, even under a folder
// whose name has a space, as "My Passport" does.
func TestExportVoiceRecordsReadsThePlaintextImmutably(t *testing.T) {
	plain := filepath.Join(t.TempDir(), "My Passport", "plain.db")
	if err := os.MkdirAll(filepath.Dir(plain), 0700); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(buildVoiceDB(t, []voiceRecord{{serverID: "server-1", payload: silkPayload(1)}}), plain); err != nil {
		t.Fatal(err)
	}
	walDB, err := sql.Open("sqlite", plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := walDB.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		t.Fatal(err)
	}
	if err := walDB.Close(); err != nil {
		t.Fatal(err)
	}
	if header := readHeader(t, plain); header[18] != 2 || header[19] != 2 {
		t.Fatalf("fixture header bytes 18-19 = %v, want WAL", header[18:20])
	}
	store := testStore(t)
	if err := store.UpsertMediaHint("chat", 1, MediaHint{Kind: "voice", ServerID: "server-1"}); err != nil {
		t.Fatal(err)
	}
	importer := NewMediaImporter(store, &Account{}, t.TempDir())

	// SQLite removes the sidecars when the last connection closes, so look
	// while the plaintext is open: progress is reported from inside the read.
	var made []string
	sidecars := func(string, VoiceExportReport, int, int) {
		for _, side := range []string{"-wal", "-shm", "-journal"} {
			if _, err := os.Stat(plain + side); !os.IsNotExist(err) && !slices.Contains(made, side) {
				made = append(made, side)
			}
		}
	}
	if report, err := importer.exportVoiceRecords(context.Background(), plain, sidecars); err != nil || report.Exported != 1 {
		t.Fatalf("report = %+v, %v", report, err)
	}
	if len(made) > 0 {
		t.Fatalf("reading the plaintext made %v beside it", made)
	}
	db, err := openPlainImmutable(plain)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO VoiceInfo(svr_id) VALUES('x')`); err == nil {
		t.Fatal("the plaintext was writable")
	}
}

func readHeader(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || len(b) < 100 {
		t.Fatalf("read header: %v", err)
	}
	return b[:100]
}

// The live export crawled for hours through a shard of 10k matched rows and,
// cut short, started again at row 1. A run now stops mid-shard as soon as it
// is cancelled, keeps what it exported, and the next run writes only the
// rows that are left.
func TestExportVoiceOnceResumesAnInterruptedShard(t *testing.T) {
	records := append(manyVoices(40), voiceRecord{serverID: "no-message", payload: silkPayload(99)})
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": records})
	fx.hintAll(t, 40)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fx.onWrite = func(n int32) {
		if n == 25 {
			cancel() // the node is stopping (or the drive went away) mid-shard
		}
	}

	if _, err := fx.importer.ExportVoiceOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted run err = %v, want context.Canceled", err)
	}
	if n := fx.writes.Load(); n != 25 {
		t.Fatalf("interrupted run wrote %d voices, want it to stop after the 25th", n)
	}
	if left := entries(t, fx.tmp); len(left) != 0 {
		t.Fatalf("voice temp folder still holds %v after the interrupted run", left)
	}

	fx.onWrite = nil
	status, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || len(status.Errors) > 0 {
		t.Fatalf("resumed run: %v %v", err, status.Errors)
	}
	if status.Exported != 15 || status.Reused != 25 || status.Unmatched != 1 {
		t.Fatalf("resumed run = %+v, want 15 exported and the 25 done before reused", status)
	}
	if n := fx.writes.Load(); n != 40 {
		t.Fatalf("voices written in all = %d, want each of the 40 once", n)
	}
	for localID := int64(1); localID <= 40; localID++ {
		if links, err := fx.store.MessageMedia("chat", localID); err != nil || len(links) != 1 {
			t.Fatalf("voice %d links = %+v, %v", localID, links, err)
		}
	}
}

// A shard read again (a voice message arrived) costs nothing for the rows it
// already exported: no file is written and nothing is written to the store
// for them. Rewriting each known row would make about two store changes per
// row.
func TestExportVoiceOnceLeavesRowsItAlreadyExportedAlone(t *testing.T) {
	records := append(manyVoices(30), voiceRecord{serverID: "late", payload: silkPayload(99)})
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": records})
	fx.hintAll(t, 30)
	if first, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || first.Exported != 30 || first.Unmatched != 1 {
		t.Fatalf("first run = %+v, %v", first, err)
	}
	fx.hint(t, 31, "late")
	before := totalChanges(t, fx.store)

	second, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || second.Exported != 1 || second.Reused != 30 || second.Unmatched != 0 {
		t.Fatalf("second run = %+v, %v", second, err)
	}
	if n := fx.writes.Load(); n != 31 {
		t.Fatalf("voices written in all = %d, want only the late one written again", n)
	}
	if changes := totalChanges(t, fx.store) - before; changes >= 10 {
		t.Fatalf("second run made %d store changes, want a handful for the one new voice", changes)
	}
	if links, err := fx.store.MessageMedia("chat", 31); err != nil || len(links) != 1 {
		t.Fatalf("late voice links = %+v, %v", links, err)
	}
}

// A voice file missing from the media volume is written again, though its
// row was exported before.
func TestExportVoiceOnceRewritesAnExportedVoiceWhoseFileIsGone(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": {
		{serverID: "server-1", payload: silkPayload(1)}, {serverID: "server-2", payload: silkPayload(2)},
	}})
	fx.hint(t, 1, "server-1")
	if _, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	assets, err := fx.store.MediaAssets()
	if err != nil || len(assets) != 1 {
		t.Fatalf("assets = %+v, %v", assets, err)
	}
	file := filepath.Join(fx.dataDir, "wechat-media", assets[0].RelPath)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	fx.hint(t, 2, "server-2")
	if status, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || status.Exported != 1 || status.Reused != 1 {
		t.Fatalf("second run = %+v, %v", status, err)
	}
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, silkPayload(1)) {
		t.Fatalf("missing voice file = %q, %v; want it written again", got, err)
	}
}

// While a run is in flight its status shows how far it has got (the shard,
// the phase, the rows settled out of the rows in the shard, and the counts so
// far), and voices it has exported are linked before the shard ends. The
// latest finished run stays in LastCompleted; a run that stops early (the
// volume went away) does not replace it.
func TestVoiceStatusShowsProgressDuringARun(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": manyVoices(12)})
	fx.hintAll(t, 12)
	fx.importer.voiceBatch = 2
	blocked, release := make(chan struct{}), make(chan struct{})
	fx.onWrite = func(n int32) {
		if n == 5 {
			close(blocked)
			<-release
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := fx.importer.ExportVoiceOnce(context.Background())
		done <- err
	}()
	select {
	case <-blocked:
	case <-time.After(10 * time.Second):
		t.Fatal("the run never reached its fifth voice")
	}

	got := fx.importer.VoiceStatus()
	if !got.Running || got.Phase != "write" || got.Shard != "message/media_0.db" || got.MediaDBs != 1 ||
		got.RowsTotal != 12 || got.RowsDone != 4 || got.Exported != 4 {
		t.Errorf("status mid-run = %+v, want 4 of 12 rows written in message/media_0.db", got)
	}
	if !got.LastCompleted.FinishedAt.IsZero() {
		t.Errorf("LastCompleted = %+v before any run finished", got.LastCompleted)
	}
	for localID := int64(1); localID <= 4; localID++ {
		if links, err := fx.store.MessageMedia("chat", localID); err != nil || len(links) != 1 {
			t.Errorf("voice %d not linked mid-run: %+v, %v", localID, links, err)
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	got = fx.importer.VoiceStatus()
	if got.Running || got.Phase != "" || got.Exported != 12 {
		t.Fatalf("status after the run = %+v", got)
	}
	if got.LastCompleted.Exported != 12 || got.LastCompleted.FinishedAt.IsZero() || got.LastCompleted.MediaDBs != 1 {
		t.Fatalf("LastCompleted = %+v, want the finished run", got.LastCompleted)
	}
	fx.importer.dataDir = filepath.Join(t.TempDir(), "unplugged")
	if _, err := fx.importer.ExportVoiceOnce(context.Background()); !errors.Is(err, ErrMediaVolumeUnavailable) {
		t.Fatalf("unplugged run err = %v", err)
	}
	got = fx.importer.VoiceStatus()
	if len(got.Errors) == 0 || got.LastCompleted.Exported != 12 || len(got.LastCompleted.Errors) != 0 {
		t.Fatalf("status after an unplugged run = %+v, want its error shown and the finished run kept", got)
	}
}

// Every new voice message changes the media shard, and reading it again
// means copying and decrypting all of it onto the local disk. A shard is
// therefore read at most once per interval; rows waiting meanwhile stay
// counted, and a failed read's error stays shown until it is tried again.
func TestExportVoiceOnceReadsAShardAtMostOncePerInterval(t *testing.T) {
	fx := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": manyVoices(2)})
	fx.importer.voiceMinInterval = time.Hour
	fx.hint(t, 1, "server-1")
	if first, err := fx.importer.ExportVoiceOnce(context.Background()); err != nil || first.Exported != 1 || first.Unmatched != 1 {
		t.Fatalf("first run = %+v, %v", first, err)
	}
	fx.hint(t, 2, "server-2")
	second, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || len(second.Errors) > 0 || second.Skipped != 1 || second.Waiting != 1 || fx.decrypts["media_0.db"] != 1 {
		t.Fatalf("second run = %+v, %v, decrypts %v; want the shard left for later", second, err, fx.decrypts)
	}
	fx.importer.voiceAttempts["message/media_0.db"] = voiceAttempt{at: time.Now().Add(-2 * time.Hour)}
	third, err := fx.importer.ExportVoiceOnce(context.Background())
	if err != nil || third.Exported != 1 || third.Reused != 1 || fx.decrypts["media_0.db"] != 2 {
		t.Fatalf("third run = %+v, %v, decrypts %v; want the shard read again", third, err, fx.decrypts)
	}

	failing := newVoiceFixture(t, map[string][]voiceRecord{"media_0.db": manyVoices(1)})
	failing.importer.voiceMinInterval = time.Hour
	failing.importer.voiceDecrypt = func(src, _, out string) error {
		failing.decrypts[filepath.Base(src)]++
		return errors.New("decrypt failed")
	}
	if first, err := failing.importer.ExportVoiceOnce(context.Background()); err != nil || len(first.Errors) != 1 {
		t.Fatalf("failing run = %+v, %v", first, err)
	}
	again, err := failing.importer.ExportVoiceOnce(context.Background())
	if err != nil || failing.decrypts["media_0.db"] != 1 || len(again.Errors) != 1 || !strings.Contains(again.Errors[0], "decrypt failed") {
		t.Fatalf("run within the interval = %+v, %v, decrypts %v; want the failure still shown, not retried", again, err, failing.decrypts)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
