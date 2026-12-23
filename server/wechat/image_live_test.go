package wechat

// Opt-in, read-only audit of locally authorized WeChat media. Only aggregate
// statistics leave this process; no paths, account IDs, keys or pixels logged.
import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestLiveVoiceSchema inspects only table and column names in the locally
// authorized media database. The plaintext copy is created on the external
// drive and removed when the audit ends; no rows, keys, or paths are logged.
func TestLiveVoiceSchema(t *testing.T) {
	auditDir := os.Getenv("WECHAT_VOICE_AUDIT_DIR")
	if auditDir == "" {
		t.Skip("set WECHAT_VOICE_AUDIT_DIR on the external volume for local audit")
	}
	home, _ := os.UserHomeDir()
	acct, err := FindAccount(home)
	if err != nil {
		t.Fatal("account unavailable")
	}
	source := filepath.Join(acct.DBStorageDir, "message", "media_0.db")
	if _, err := os.Stat(source); err != nil {
		t.Skip("voice media database unavailable")
	}
	key, err := LoadKey(acct.WxID, "message/media_0.db")
	if err != nil {
		t.Fatal("voice media key unavailable")
	}
	if err := os.MkdirAll(auditDir, 0700); err != nil {
		t.Fatal("audit volume unavailable")
	}
	plain := filepath.Join(auditDir, "voice-schema-audit.plain")
	defer os.Remove(plain)
	defer os.Remove(plain + ".enc")
	if err := defaultDecrypt(source, key, plain); err != nil {
		t.Fatal("voice media database cannot be decrypted")
	}
	db, err := openReadOnly(plain)
	if err != nil {
		t.Fatal("voice media catalog unavailable")
	}
	defer db.Close()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' ORDER BY name`)
	if err != nil {
		t.Fatal("voice media table listing unavailable")
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	for _, table := range tables {
		columns, err := tableColumns(db, table)
		if err != nil {
			t.Fatal("voice media schema unavailable")
		}
		var names []string
		for name := range columns {
			names = append(names, name)
		}
		sort.Strings(names)
		t.Logf("table=%s columns=%s", table, strings.Join(names, ","))
	}
	var rowsTotal, uniqueIDs, empty int
	var bytesTotal int64
	if err := db.QueryRow(`SELECT count(*), count(DISTINCT CAST(svr_id AS TEXT)),
 COUNT(CASE WHEN voice_data IS NULL OR length(voice_data)=0 THEN 1 END),
 COALESCE(sum(length(voice_data)), 0) FROM VoiceInfo`).Scan(&rowsTotal, &uniqueIDs, &empty, &bytesTotal); err != nil {
		t.Fatal("voice media aggregate unavailable")
	}
	rows, err = db.Query(`SELECT voice_data FROM VoiceInfo WHERE voice_data IS NOT NULL`)
	if err != nil {
		t.Fatal("voice payload scan unavailable")
	}
	prefixes := map[string]int{}
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			t.Fatal(err)
		}
		switch {
		case bytes.HasPrefix(payload, []byte{2, '#', '!', 'S', 'I', 'L', 'K', '_', 'V', '3'}):
			prefixes["02_silk_v3"]++
		case bytes.HasPrefix(payload, []byte("#!SILK_V3")):
			prefixes["silk_v3"]++
		default:
			prefixes["other"]++
		}
	}
	rows.Close()
	t.Logf("voice_rows=%d unique_server_ids=%d empty=%d payload_bytes=%d prefixes=%v", rowsTotal, uniqueIDs, empty, bytesTotal, prefixes)
}

// TestLiveVoiceExport is opt-in because it creates the user-requested managed
// backup. It reports only aggregate counts and writes no keys. As on the node,
// each media shard's plaintext copy is made under the state dir's
// wechat-tmp/voice and removed as soon as that shard is done.
func TestLiveVoiceExport(t *testing.T) {
	state := os.Getenv("WECHAT_VOICE_EXPORT_STATE")
	dataDir := os.Getenv("WECHAT_VOICE_EXPORT_DATA")
	if state == "" || dataDir == "" {
		t.Skip("set WECHAT_VOICE_EXPORT_STATE and WECHAT_VOICE_EXPORT_DATA for managed export")
	}
	home, _ := os.UserHomeDir()
	acct, err := FindAccount(home)
	if err != nil {
		t.Fatal("account unavailable")
	}
	store, err := OpenStore(state)
	if err != nil {
		t.Fatal("catalog unavailable")
	}
	defer store.Close()
	importer := NewMediaImporter(store, acct, dataDir)
	importer.SetVoiceTempDir(filepath.Join(state, "wechat-tmp", "voice"))
	report, err := importer.ExportVoiceOnce(context.Background())
	if err != nil || len(report.Errors) > 0 {
		t.Fatal("voice export failed")
	}
	var assets, links int
	if err := store.db.QueryRow(`SELECT count(*) FROM media_assets WHERE kind='voice'`).Scan(&assets); err != nil {
		t.Fatal("voice asset count unavailable")
	}
	if err := store.db.QueryRow(`SELECT count(DISTINCT chat_id || ':' || local_id) FROM message_media m JOIN media_assets a ON a.sha256=m.sha256 WHERE a.kind='voice'`).Scan(&links); err != nil {
		t.Fatal("voice link count unavailable")
	}
	t.Logf("media_dbs=%d exported=%d reused=%d unmatched=%d invalid=%d managed_assets=%d message_links=%d", report.MediaDBs, report.Exported, report.Reused, report.Unmatched, report.Invalid, assets, links)
	if report.Invalid != 0 || assets == 0 || links == 0 {
		t.Fatal("voice export did not produce a complete valid linked set")
	}
}

// TestLiveVoiceBackupAudit verifies the managed files after export. It checks
// every content-addressed file and link while keeping source IDs and audio
// data out of logs.
func TestLiveVoiceBackupAudit(t *testing.T) {
	state := os.Getenv("WECHAT_VOICE_EXPORT_STATE")
	dataDir := os.Getenv("WECHAT_VOICE_EXPORT_DATA")
	if state == "" || dataDir == "" {
		t.Skip("set WECHAT_VOICE_EXPORT_STATE and WECHAT_VOICE_EXPORT_DATA for managed audit")
	}
	store, err := OpenStore(state)
	if err != nil {
		t.Fatal("catalog unavailable")
	}
	defer store.Close()
	rows, err := store.db.Query(`SELECT sha256, rel_path FROM media_assets WHERE kind='voice'`)
	if err != nil {
		t.Fatal("voice assets unavailable")
	}
	var checked, badHash, badHeader int
	for rows.Next() {
		var sha, rel string
		if err := rows.Scan(&sha, &rel); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dataDir, "wechat-media", rel)
		got, err := fileSHA256(path)
		if err != nil || got != sha {
			badHash++
			continue
		}
		payload, err := os.ReadFile(path)
		if err != nil || !isWeChatSilk(payload) {
			badHeader++
			continue
		}
		checked++
	}
	rows.Close()
	var missingLinks int
	if err := store.db.QueryRow(`SELECT count(*) FROM voice_exports v
		WHERE NOT EXISTS (SELECT 1 FROM message_media m WHERE m.sha256=v.sha256 AND m.match_method='db_key')`).Scan(&missingLinks); err != nil {
		t.Fatal("voice link audit unavailable")
	}
	t.Logf("checked=%d bad_hash=%d bad_header=%d exports_without_message_link=%d", checked, badHash, badHeader, missingLinks)
	if checked == 0 || badHash != 0 || badHeader != 0 || missingLinks != 0 {
		t.Fatal("managed voice backup audit failed")
	}
}

// TestLiveMediaImport is opt-in and performs the managed historical repair
// after a decoder-version change. It never writes to the WeChat account tree.
func TestLiveMediaImport(t *testing.T) {
	state := os.Getenv("WECHAT_MEDIA_IMPORT_STATE")
	dataDir := os.Getenv("WECHAT_MEDIA_IMPORT_DATA")
	if state == "" || dataDir == "" {
		t.Skip("set WECHAT_MEDIA_IMPORT_STATE and WECHAT_MEDIA_IMPORT_DATA for managed import")
	}
	home, _ := os.UserHomeDir()
	acct, err := FindAccount(home)
	if err != nil {
		t.Fatal("account unavailable")
	}
	store, err := OpenStore(state)
	if err != nil {
		t.Fatal("catalog unavailable")
	}
	defer store.Close()
	importer := NewMediaImporter(store, acct, dataDir)
	report, err := importer.ImportOnce(context.Background())
	if err != nil {
		t.Fatalf("media import failed: %v", err)
	}
	summary, err := store.ImageDecodeSummary()
	if err != nil {
		t.Fatal("image summary unavailable")
	}
	t.Logf("scanned=%d decoded=%d decode_failed=%d image_summary=%v", report.Scanned, report.Decoded, report.DecodeFailed, summary)
	if report.DecodeFailed != 0 || summary["failed"] != 0 {
		t.Fatal("image decoder still has unresolved failures")
	}
}

func TestLiveWXGFErrors(t *testing.T) {
	state := os.Getenv("WECHAT_IMAGE_AUDIT_STATE")
	if state == "" {
		t.Skip("local audit only")
	}
	home, _ := os.UserHomeDir()
	acct, _ := FindAccount(home)
	d, e := imageDecoderForAccount(acct)
	if e != nil {
		t.Fatal("decoder unavailable")
	}
	db, e := sql.Open("sqlite", "file:"+filepath.Join(state, "wechat.db")+"?mode=ro")
	if e != nil {
		t.Fatal("db unavailable")
	}
	defer db.Close()
	rows, e := db.Query(`SELECT source_path FROM image_decode_results WHERE status='failed'`)
	if e != nil {
		t.Fatal("query")
	}
	var paths []string
	for rows.Next() {
		var p string
		rows.Scan(&p)
		paths = append(paths, p)
	}
	rows.Close()
	n := 0
	for _, p := range paths {
		data, e := os.ReadFile(p)
		if e != nil {
			continue
		}
		raw, _, e := decodeDAT(data, d.aesKey, d.xorKey)
		if e != nil {
			continue
		}
		if _, _, e = wxgfPreview(raw); e == nil {
			continue
		}
		parts := wxgfPartitions(raw)
		t.Logf("container_bytes=%d partitions=%d", len(raw), len(parts))
		for _, part := range parts {
			cmd := exec.Command("/opt/homebrew/bin/ffmpeg", "-v", "error", "-threads", "1", "-f", "hevc", "-i", "pipe:0", "-frames:v", "1", "-threads", "1", "-f", "image2pipe", "-c:v", "png", "pipe:1")
			cmd.Stdin = bytes.NewReader(part)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			pixelErr := validateReadableImage(out)
			t.Logf("partition_bytes=%d nal_header=%x process=%v pixels=%v diagnostic=%s", len(part), part[:min(10, len(part))], err, pixelErr, stderr.String())
		}
		n++
		if n == 3 {
			break
		}
	}
}

func TestLiveImageDecodeAudit(t *testing.T) {
	state := os.Getenv("WECHAT_IMAGE_AUDIT_STATE")
	if state == "" {
		t.Skip("set WECHAT_IMAGE_AUDIT_STATE for local read-only audit")
	}
	home, _ := os.UserHomeDir()
	acct, err := FindAccount(home)
	if err != nil {
		t.Fatal("account unavailable")
	}
	decoder, err := imageDecoderForAccount(acct)
	if err != nil {
		t.Fatal("image key verification failed")
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(state, "wechat.db")+"?mode=ro")
	if err != nil {
		t.Fatal("catalog unavailable")
	}
	defer db.Close()
	rows, err := db.Query(`SELECT s.source_path FROM media_sources s JOIN media_assets a ON a.sha256=s.sha256 WHERE a.kind='image' AND s.scan_status='imported'`)
	if err != nil {
		t.Fatal("catalog query failed")
	}
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal("row read failed")
		}
		paths = append(paths, p)
	}
	rows.Close()
	counts := map[string]int{}
	for i, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			counts["source_unavailable"]++
			continue
		}
		plain, ext, err := decodeDAT(raw, decoder.aesKey, decoder.xorKey)
		if err != nil {
			counts["decrypt_error_"+imageDecodeFailureKind(err)]++
			continue
		}
		if ext == ".wxgf" {
			plain, ext, err = wxgfPreview(plain)
		}
		if err != nil {
			counts["convert_error"]++
			continue
		}
		if err = validateReadableImage(plain); err != nil {
			counts["pixel_error"]++
			continue
		}
		counts["validated"+ext]++
		if i%1000 == 0 {
			t.Logf("processed=%d counts=%v", i, counts)
		}
	}
	t.Logf("total=%d counts=%v", len(paths), counts)
	for k, n := range counts {
		if n > 0 && (strings.Contains(k, "error") || k == "source_unavailable") {
			t.Fail()
		}
	}
}
