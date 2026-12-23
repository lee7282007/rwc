package wechat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestMediaImporterCopiesAndDeduplicates(t *testing.T) {
	root := t.TempDir()
	acctRoot := filepath.Join(root, "account")
	for _, item := range []struct {
		rel, body string
	}{
		{"msg/file/a.pdf", "same-bytes"},
		{"msg/video/a.mp4", "same-bytes"},
		{"msg/attach/b.bin", "unique-bytes"},
		{"msg/audio/c.m4a", "audio-bytes"},
	} {
		path := filepath.Join(acctRoot, item.rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(item.body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := testStore(t)
	dataDir := t.TempDir()
	m := NewMediaImporter(s, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, dataDir)
	report, err := m.ImportOnce(context.Background())
	if err != nil {
		t.Fatalf("ImportOnce: %v", err)
	}
	if report.Scanned != 4 || report.Imported != 3 || report.Reused != 1 || report.Failed != 0 {
		t.Fatalf("report = %+v", report)
	}
	assets, err := s.MediaAssets()
	if err != nil || len(assets) != 3 {
		t.Fatalf("MediaAssets = %+v, %v", assets, err)
	}
	for _, asset := range assets {
		if _, err := os.Stat(filepath.Join(dataDir, "wechat-media", asset.RelPath)); err != nil {
			t.Fatalf("managed copy %q: %v", asset.RelPath, err)
		}
	}
	if tmp, err := filepath.Glob(filepath.Join(dataDir, "wechat-media", "**", "*.tmp")); err != nil || len(tmp) != 0 {
		t.Fatalf("temporary copies = %v, %v", tmp, err)
	}
}

func TestMediaImporterSkipsUnchangedSources(t *testing.T) {
	root := t.TempDir()
	acctRoot := filepath.Join(root, "account")
	path := filepath.Join(acctRoot, "msg/file/a.txt")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	s := testStore(t)
	m := NewMediaImporter(s, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, t.TempDir())
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	report, err := m.ImportOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Scanned != 0 || report.Imported != 0 || report.Reused != 0 {
		t.Fatalf("unchanged report = %+v", report)
	}
}

func TestMediaImporterDecodesV2DATAndKeepsOriginal(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "Data")
	acctRoot := filepath.Join(dataRoot, "Documents", "xwechat_files", "wxid_test")
	code := "123456"
	xor, key := deriveImageKeys(code, normalizeImageWXID("wxid_test"))
	for _, name := range []string{"one_t.dat", "two_h.dat"} {
		plain := testPNG(t)
		plain = append(plain, []byte(name)...)
		path := filepath.Join(acctRoot, "msg", "attach", chatHash("chat"), "2026-09", "Img", name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buildV2DAT(t, []byte(key), xor, plain, nil), 0600); err != nil {
			t.Fatal(err)
		}
	}
	codePath := filepath.Join(dataRoot, "Library", "Caches", "network", "kvcomm", "key_"+code+"_sample.statistic")
	if err := os.MkdirAll(filepath.Dir(codePath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codePath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	s := testStore(t)
	dataDir := t.TempDir()
	m := NewMediaImporter(s, &Account{WxID: "wxid_test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, dataDir)
	report, err := m.ImportOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Decoded != 2 || report.DecodeFailed != 0 {
		t.Fatalf("report = %+v", report)
	}
	assets, err := s.MediaAssets()
	if err != nil {
		t.Fatal(err)
	}
	var raw, decoded int
	for _, asset := range assets {
		if filepath.Ext(asset.RelPath) == ".dat" {
			raw++
		}
		if asset.MIME == "image/png" {
			decoded++
			if _, err := os.Stat(filepath.Join(dataDir, "wechat-media", asset.RelPath)); err != nil {
				t.Fatalf("decoded file unavailable: %v", err)
			}
		}
	}
	if raw != 2 || decoded != 2 {
		t.Fatalf("raw=%d decoded=%d, want two of each", raw, decoded)
	}
	if err := s.UpsertMediaHint("chat", 1, MediaHint{Kind: "image", FileKey: "one"}); err != nil {
		t.Fatal(err)
	}
	for _, a := range assets {
		if filepath.Ext(a.RelPath) == ".dat" {
			if err := s.LinkMessageMedia("chat", 1, a.SHA256, "file_key"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	links, err := s.MessageMedia("chat", 1)
	if err != nil || len(links) != 1 || filepath.Ext(links[0].RelPath) != ".png" {
		t.Fatalf("stale encrypted links remain: %v", err)
	}
	second, err := m.ImportOnce(context.Background())
	if err != nil || second.Scanned != 0 {
		t.Fatalf("completed images unnecessarily reprocessed: %+v %v", second, err)
	}
}

func TestMediaImporterRestoresMissingManagedCopyForKnownAsset(t *testing.T) {
	acctRoot := t.TempDir()
	dataDir := t.TempDir()
	first := filepath.Join(acctRoot, "msg", "file", "first.txt")
	if err := os.MkdirAll(filepath.Dir(first), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first, []byte("same-content"), 0600); err != nil {
		t.Fatal(err)
	}
	s := testStore(t)
	m := NewMediaImporter(s, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, dataDir)
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	assets, err := s.MediaAssets()
	if err != nil || len(assets) != 1 {
		t.Fatalf("MediaAssets = %+v, %v", assets, err)
	}
	dest := filepath.Join(dataDir, "wechat-media", assets[0].RelPath)
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(acctRoot, "msg", "file", "second.txt")
	if err := os.WriteFile(second, []byte("same-content"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("missing managed copy was not restored: %v", err)
	}
}

func TestMediaMappingUsesContentMD5AndRejectsAmbiguity(t *testing.T) {
	s := testStore(t)
	dataDir := t.TempDir()
	acctRoot := t.TempDir()
	for _, item := range []struct{ rel, body string }{
		{"msg/file/2023-11/stable.pdf", "stable"},
		{"msg/file/2023-11/a/report.pdf", "candidate-a"},
		{"msg/file/2023-11/b/report.pdf", "candidate-b"},
	} {
		path := filepath.Join(acctRoot, item.rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(item.body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := NewMediaImporter(s, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, dataDir)
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	contentMD5, err := fileMD5(filepath.Join(acctRoot, "msg/file/2023-11/stable.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMediaHint("c", 1, MediaHint{Kind: "file", FileName: "stable.pdf", Size: int64(len("stable")), MD5: contentMD5, Month: "2023-11"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMediaHint("c", 2, MediaHint{Kind: "file", FileName: "report.pdf", Size: int64(len("candidate-a")), Month: "2023-11"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	links, err := s.MessageMedia("c", 1)
	if err != nil || len(links) != 1 || links[0].MatchMethod != "content_md5" {
		t.Fatalf("content MD5 links = %+v, %v", links, err)
	}
	links, err = s.MessageMedia("c", 2)
	if err != nil || len(links) != 0 {
		t.Fatalf("ambiguous links = %+v, %v", links, err)
	}
	if n, err := s.UnlinkedCount(); err != nil || n == 0 {
		t.Fatalf("UnlinkedCount = %d, %v", n, err)
	}
}

func TestMediaMappingUsesVideoFileKeyAndImageChatHash(t *testing.T) {
	s := testStore(t)
	dataDir := t.TempDir()
	acctRoot := t.TempDir()
	chatID := "wxid_image_chat"
	imageHash := chatHash(chatID)
	for _, item := range []struct{ rel, body string }{
		{"msg/video/2023-11/video-key.mp4", "video"},
		{"msg/attach/" + imageHash + "/2023-11/Img/image-key.dat", "image"},
	} {
		path := filepath.Join(acctRoot, item.rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(item.body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := NewMediaImporter(s, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, dataDir)
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMediaHint("c", 1, MediaHint{Kind: "video", FileKey: "video-key"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMediaHint(chatID, 2, MediaHint{Kind: "image", FileKey: "image-key"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	video, err := s.MessageMedia("c", 1)
	if err != nil || len(video) != 1 || video[0].MatchMethod != "file_key" {
		t.Fatalf("video key links = %+v, %v", video, err)
	}
	image, err := s.MessageMedia(chatID, 2)
	if err != nil || len(image) != 1 || image[0].MatchMethod != "file_key" {
		t.Fatalf("image links = %+v, %v", image, err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM chat_media WHERE chat_id=?`, chatID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("message-linked image must not be duplicated as chat media: %d, %v", count, err)
	}
}

func TestMediaMappingLinksDistinctImageVariantsForOneMessage(t *testing.T) {
	s := testStore(t)
	dataDir, acctRoot := t.TempDir(), t.TempDir()
	chatID := "wxid_variants"
	for _, item := range []struct{ rel, body string }{
		{"msg/attach/" + chatHash(chatID) + "/2023-11/Img/image-key.dat", "original"},
		{"msg/attach/" + chatHash(chatID) + "/2023-11/Img/image-key_t.dat", "thumbnail"},
		{"msg/attach/" + chatHash(chatID) + "/2023-11/Img/image-key_h.dat", "high-definition"},
	} {
		path := filepath.Join(acctRoot, item.rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(item.body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := NewMediaImporter(s, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, dataDir)
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMediaHint(chatID, 1, MediaHint{Kind: "image", FileKey: "image-key"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	links, err := s.MessageMedia(chatID, 1)
	if err != nil || len(links) != 3 {
		t.Fatalf("image variant links = %+v, %v; want three variants", links, err)
	}
}

// importAccountFiles lays out files under a fake account root and runs one
// import pass over them.
func importAccountFiles(t *testing.T, s *Store, files map[string]string) *MediaImporter {
	t.Helper()
	m := newAccountImporter(t, s, files)
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m
}

// newAccountImporter lays out files under a fake account root and builds an
// importer over it, without running a pass.
func newAccountImporter(t *testing.T, s *Store, files map[string]string) *MediaImporter {
	t.Helper()
	acctRoot := t.TempDir()
	writeAccountFiles(t, acctRoot, files)
	return NewMediaImporter(s, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, t.TempDir())
}

// writeAccountFiles writes files, by path relative to acctRoot.
func writeAccountFiles(t *testing.T, acctRoot string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		path := filepath.Join(acctRoot, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// imageWalk lays out one image per key in chatID's folder (the walk reaches
// them in key order) with one image message per key, local IDs from 1.
func imageWalk(t *testing.T, s *Store, chatID string, keys ...string) *MediaImporter {
	t.Helper()
	files := map[string]string{}
	for i, key := range keys {
		files["msg/attach/"+chatHash(chatID)+"/2026-09/Img/"+key+".dat"] = "image " + key
		if err := s.UpsertMediaHint(chatID, int64(i+1), MediaHint{Kind: "image", FileKey: key}); err != nil {
			t.Fatal(err)
		}
	}
	return newAccountImporter(t, s, files)
}

// wantImageLinks checks which of a chat's messages (local IDs from 1) are
// linked: each linked one to exactly its own image, the rest to nothing.
func wantImageLinks(t *testing.T, s *Store, chatID string, linked ...bool) {
	t.Helper()
	for i, want := range linked {
		localID := int64(i + 1)
		links, err := s.MessageMedia(chatID, localID)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case !want && len(links) != 0:
			t.Fatalf("message %d links = %+v, want none yet", localID, links)
		case want && len(links) != 1:
			t.Fatalf("message %d links = %+v, want exactly its own image", localID, links)
		case want && links[0].SHA256 != sha256Hex("image key"+strconv.Itoa(i+1)):
			t.Fatalf("message %d linked to %s, not its own image", localID, links[0].SHA256)
		}
	}
}

// A pass links what earlier passes imported before it walks, using refreshed
// path metadata: a pass cut short (the node restarted mid-walk) no longer
// leaves its files unlinked until the next walk ends.
func TestMediaImporterLinksAtTheStartOfAPass(t *testing.T) {
	s := testStore(t)
	m := importAccountFiles(t, s, map[string]string{"msg/attach/" + chatHash("wxid_start") + "/2026-09/Img/key1.dat": "image key1"})
	if err := s.UpsertMediaHint("wxid_start", 1, MediaHint{Kind: "image", FileKey: "key1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE media_sources SET file_key='stale-key'`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantImageLinks(t, s, "wxid_start", true)
}

// A long walk links every linkEveryFiles new files, before it imports more:
// what it imported earlier is linked before the walk ends.
func TestMediaImporterLinksEveryNFilesDuringAWalk(t *testing.T) {
	s := testStore(t)
	m := imageWalk(t, s, "wxid_long_walk", "key1", "key2", "key3", "key4", "key5")
	m.linkEveryFiles = 2
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Linked before key3 (key1, key2) and before key5 (key3, key4); key5
	// waits for the pass's final link.
	wantImageLinks(t, s, "wxid_long_walk", true, true, true, true, false)
	summary, err := s.LinkSummary()
	if err != nil || summary["image"] != (LinkCount{Linked: 4, Total: 5, Original: 4, Missing: 1}) {
		t.Fatalf("link status during the pass = %+v, %v; want 4 of 5 images", summary, err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	wantImageLinks(t, s, "wxid_long_walk", true, true, true, true, true)
}

// A walk also links once linkEvery has gone by since its last link, however
// few files it imported; with the defaults a short walk does not.
func TestMediaImporterLinksOnTimeDuringAWalk(t *testing.T) {
	s := testStore(t)
	m := imageWalk(t, s, "wxid_timed", "key1", "key2", "key3")
	m.linkEvery = time.Nanosecond
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantImageLinks(t, s, "wxid_timed", true, true, false)

	s = testStore(t)
	m = imageWalk(t, s, "wxid_timed", "key1", "key2", "key3")
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantImageLinks(t, s, "wxid_timed", false, false, false)
}

// Moving on to the next top-level folder links what the previous one brought.
func TestMediaImporterLinksAfterEachTopLevelFolder(t *testing.T) {
	s := testStore(t)
	const chatID = "wxid_roots"
	if err := s.UpsertMediaHint(chatID, 1, MediaHint{Kind: "image", FileKey: "key1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMediaHint(chatID, 2, MediaHint{Kind: "file", FileName: "report.pdf", Size: int64(len("report")), MD5: chatHash("report")}); err != nil {
		t.Fatal(err)
	}
	m := newAccountImporter(t, s, map[string]string{
		"msg/file/2026-09/report.pdf":                              "report",
		"msg/attach/" + chatHash(chatID) + "/2026-09/Img/key1.dat": "image key1",
	})
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if links, err := s.MessageMedia(chatID, 2); err != nil || len(links) != 1 || links[0].SHA256 != sha256Hex("report") {
		t.Fatalf("file links after msg/file = %+v, %v; want the report", links, err)
	}
	wantImageLinks(t, s, chatID, false)
}

// When the image decoder changes, prepareImageDecode queues every historic
// image for re-reading: its source is pending_decode until the walk reaches
// it, possibly a day later. A link in the meantime keeps its image linked.
func TestMediaImporterKeepsPendingDecodeImagesLinkedDuringAPass(t *testing.T) {
	s := testStore(t)
	m := imageWalk(t, s, "wxid_pending", "key1")
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	wantImageLinks(t, s, "wxid_pending", true)
	if err := s.prepareImageDecode(); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := s.db.QueryRow(`SELECT scan_status FROM media_sources`).Scan(&status); err != nil || status != "pending_decode" {
		t.Fatalf("image source status = %q, %v; want pending_decode", status, err)
	}
	// A new file in msg/file makes the pass link again before it re-reads the
	// image in msg/attach.
	writeAccountFiles(t, filepath.Dir(m.acct.DBStorageDir), map[string]string{"msg/file/2026-09/new.pdf": "new file"})
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantImageLinks(t, s, "wxid_pending", true)
}

// Two copies of one image, re-queued by a decoder change: once the walk has
// re-read one of them, its new output is the image. The other copy, still
// holding the old decoder's output, neither competes with it (which would make
// the message look ambiguous and drop its link) nor gets linked beside it.
func TestMediaImporterPrefersReReadImageOverPendingCopy(t *testing.T) {
	s := testStore(t)
	const chatID = "wxid_copies"
	dir := "msg/attach/" + chatHash(chatID)
	m := importAccountFiles(t, s, map[string]string{
		dir + "/2026-08/Img/key1.dat": "image key1",
		dir + "/2026-09/Img/key1.dat": "image key1",
	})
	if err := s.UpsertMediaHint(chatID, 1, MediaHint{Kind: "image", FileKey: "key1"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	wantImageLinks(t, s, chatID, true)
	if err := s.prepareImageDecode(); err != nil {
		t.Fatal(err)
	}
	// The walk re-reads the 2026-08 copy; the new decoder's output differs.
	reread := sha256Hex("key1 under the new decoder")
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: reread, RelPath: "re/read.png", MIME: "image/png", Kind: "image", Size: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE media_sources SET sha256=?, scan_status='imported' WHERE source_path LIKE '%/2026-08/%'`, reread); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	links, err := s.MessageMedia(chatID, 1)
	if err != nil || len(links) != 1 || links[0].SHA256 != reread {
		t.Fatalf("links = %+v, %v; want only the re-read image", links, err)
	}
}

// Run still links at the end of every pass: the files after a walk's last
// link are linked when the pass ends.
func TestMediaImporterRunLinksAtTheEndOfAPass(t *testing.T) {
	s := testStore(t)
	m := imageWalk(t, s, "wxid_run", "key1", "key2", "key3")
	m.linkEveryFiles = 2
	m.voiceKey = func(string) (string, error) { return "", errors.New("no voice in this test") }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.Run(ctx, time.Hour)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		links, err := s.MessageMedia("wxid_run", 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(links) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the image after the walk's last link was not linked at the end of the pass")
		}
		time.Sleep(10 * time.Millisecond)
	}
	wantImageLinks(t, s, "wxid_run", true, true, true)
}

// A pass that finds nothing new still links, at its start and at its end, and
// such a link must write nothing. Rewriting every linked message on every
// link made each steady-state pass write about 0.8 GB of WAL at the size of a
// migrated history (60k image messages), every 3 minutes, and kept the
// wechat.db snapshot copying.
func TestMediaImporterSteadyStatePassWritesNothing(t *testing.T) {
	s := testStore(t)
	const chatID = "wxid_steady"
	img := "msg/attach/" + chatHash(chatID)
	m := importAccountFiles(t, s, map[string]string{
		img + "/2026-09/Img/key1.dat":   "key1 original",
		img + "/2026-09/Img/key1_t.dat": "key1 thumbnail",
		img + "/2026-08/Img/key2_t.dat": "key2, one image",
		img + "/2026-09/Img/key2_t.dat": "key2, another image",
		img + "/2026-09/Img/key3_h.dat": "key3, no message",
		"msg/video/2026-09/vkey.mp4":    "video",
		"msg/file/2026-09/report.pdf":   "report",
	})
	// In this order a rewrite of message 1's links would move them to new rowids.
	for i, hint := range []MediaHint{
		{Kind: "image", FileKey: "key1"},
		{Kind: "image", FileKey: "key2"},
		{Kind: "video", FileKey: "vkey"},
		{Kind: "file", FileName: "report.pdf", Size: int64(len("report")), Month: "2026-09"},
	} {
		if err := s.UpsertMediaHint(chatID, int64(i+1), hint); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	// Every kind of row a link writes is there: two image versions, an
	// ambiguous image, a video, a file, and chat-level images.
	for localID, want := range map[int64]int{1: 2, 2: 0, 3: 1, 4: 1} {
		if links, err := s.MessageMedia(chatID, localID); err != nil || len(links) != want {
			t.Fatalf("message %d links = %+v, %v; want %d", localID, links, err, want)
		}
	}
	var chatMedia, unlinked int
	if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM chat_media), (SELECT count(*) FROM unlinked_media)`).Scan(&chatMedia, &unlinked); err != nil || chatMedia != 2 || unlinked != 2 {
		t.Fatalf("chat media = %d, unlinked = %d, %v; want 2 and 2", chatMedia, unlinked, err)
	}
	links := messageMediaRows(t, s)
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	before := totalChanges(t, s)
	// The next pass: nothing new to import, a link at its start and one at its end.
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	if n := totalChanges(t, s) - before; n != 0 {
		t.Errorf("the pass changed %d rows; want none", n)
	}
	var busy, frames, checkpointed int
	if err := s.db.QueryRow(`PRAGMA wal_checkpoint(PASSIVE)`).Scan(&busy, &frames, &checkpointed); err != nil {
		t.Fatal(err)
	}
	if frames != 0 {
		t.Errorf("the pass wrote %d WAL frames; want none", frames)
	}
	if got := messageMediaRows(t, s); fmt.Sprint(got) != fmt.Sprint(links) {
		t.Errorf("message links after the pass = %v; want them untouched: %v", got, links)
	}
}

// messageMediaRows lists every message link with its rowid, which rewriting
// the link changes.
func messageMediaRows(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT rowid, chat_id, local_id, sha256, match_method FROM message_media ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var rowid, localID int64
		var chatID, sha, method string
		if err := rows.Scan(&rowid, &chatID, &localID, &sha, &method); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d:%s/%d/%s/%s", rowid, chatID, localID, sha[:8], method))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// A link still rewrites a message's images when they have changed: a version
// that arrives later is added, a conflicting copy drops the link, and a link
// recorded under another match method is redone.
func TestReconcileMappingsRewritesImageLinksThatChanged(t *testing.T) {
	s := testStore(t)
	const chatID = "wxid_changed"
	img := "msg/attach/" + chatHash(chatID)
	m := importAccountFiles(t, s, map[string]string{
		img + "/2026-09/Img/key1_t.dat": "key1 thumbnail",
		img + "/2026-09/Img/key2.dat":   "key2",
		img + "/2026-09/Img/key3.dat":   "key3",
	})
	for localID, key := range map[int64]string{1: "key1", 2: "key2", 3: "key3"} {
		if err := s.UpsertMediaHint(chatID, localID, MediaHint{Kind: "image", FileKey: key}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	for localID := int64(1); localID <= 3; localID++ {
		if links, err := s.MessageMedia(chatID, localID); err != nil || len(links) != 1 {
			t.Fatalf("message %d links = %+v, %v; want its image", localID, links, err)
		}
	}
	writeAccountFiles(t, filepath.Dir(m.acct.DBStorageDir), map[string]string{
		img + "/2026-09/Img/key1_h.dat": "key1 hd",
		img + "/2026-08/Img/key2.dat":   "key2, a different image",
	})
	if _, err := s.db.Exec(`UPDATE message_media SET match_method='legacy' WHERE local_id=3`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	links, err := s.MessageMedia(chatID, 1)
	got := map[string]bool{}
	for _, link := range links {
		got[link.SHA256] = true
	}
	if err != nil || len(links) != 2 || !got[sha256Hex("key1 thumbnail")] || !got[sha256Hex("key1 hd")] {
		t.Fatalf("message 1 links = %+v, %v; want its thumbnail and its hd version", links, err)
	}
	if links, err := s.MessageMedia(chatID, 2); err != nil || len(links) != 0 {
		t.Fatalf("message 2 links = %+v, %v; want none once its image is ambiguous", links, err)
	}
	if links, err := s.MessageMedia(chatID, 3); err != nil || len(links) != 1 || links[0].MatchMethod != "file_key" {
		t.Fatalf("message 3 links = %+v, %v; want its image, matched by file_key", links, err)
	}
}

// An image message names its file by a key from packed_info_data; only files
// in that chat's own folder may match, never a same-named file of another chat.
func TestMediaMappingLinksImageByPackedKeyWithinChat(t *testing.T) {
	s := testStore(t)
	const key = "0123456789abcdef0123456789abcdef"
	chatID, other := "wxid_images", "wxid_other"
	m := importAccountFiles(t, s, map[string]string{
		"msg/attach/" + chatHash(chatID) + "/2026-09/Img/" + key + ".dat":   "original",
		"msg/attach/" + chatHash(chatID) + "/2026-09/Img/" + key + "_t.dat": "thumbnail",
		"msg/attach/" + chatHash(other) + "/2026-09/Img/" + key + ".dat":    "other chat",
	})
	if err := s.UpsertMediaHint(chatID, 1, MediaHint{Kind: "image", MD5: "ffffffffffffffffffffffffffffffff", FileKey: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa " + key}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	links, err := s.MessageMedia(chatID, 1)
	if err != nil || len(links) != 2 {
		t.Fatalf("image links = %+v, %v; want original and thumbnail from its own chat", links, err)
	}
	for _, link := range links {
		if link.MatchMethod != "file_key" {
			t.Fatalf("image link method = %q, want file_key", link.MatchMethod)
		}
	}
}

// A video whose declared MD5 does not match its file's bytes still links by
// the file key, together with its _thumb.jpg.
func TestMediaMappingFallsBackToVideoFileKey(t *testing.T) {
	s := testStore(t)
	const key = "fedcba9876543210fedcba9876543210"
	m := importAccountFiles(t, s, map[string]string{
		"msg/video/2026-09/" + key + ".mp4":       "video bytes",
		"msg/video/2026-09/" + key + "_thumb.jpg": "thumb bytes",
	})
	if err := s.UpsertMediaHint("c", 1, MediaHint{Kind: "video", MD5: "ffffffffffffffffffffffffffffffff", FileKey: key}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	links, err := s.MessageMedia("c", 1)
	if err != nil || len(links) != 2 {
		t.Fatalf("video links = %+v, %v; want video and thumbnail", links, err)
	}
}

// A video matched by content also brings its thumbnail, under the same method.
func TestMediaMappingLinksVideoThumbnailWithContentMatch(t *testing.T) {
	s := testStore(t)
	const key = "11112222333344445555666677778888"
	m := importAccountFiles(t, s, map[string]string{
		"msg/video/2026-09/" + key + ".mp4":       "video bytes",
		"msg/video/2026-09/" + key + "_thumb.jpg": "thumb bytes",
	})
	if err := s.UpsertMediaHint("c", 1, MediaHint{Kind: "video", MD5: chatHash("video bytes")}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	links, err := s.MessageMedia("c", 1)
	if err != nil || len(links) != 2 {
		t.Fatalf("video links = %+v, %v; want video and thumbnail", links, err)
	}
	for _, link := range links {
		if link.MatchMethod != "content_md5" {
			t.Fatalf("video link method = %q, want content_md5", link.MatchMethod)
		}
	}
}

// Chat-level media holds only images no message claimed, once per image, as
// its clearest version.
func TestChatMediaHoldsOnlyUnclaimedImagesOncePerKey(t *testing.T) {
	s := testStore(t)
	const claimed, unclaimed = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	chatID := "wxid_chat_level"
	dir := "msg/attach/" + chatHash(chatID) + "/2026-09/Img/"
	m := importAccountFiles(t, s, map[string]string{
		dir + claimed + ".dat":     "claimed original",
		dir + claimed + "_t.dat":   "claimed thumbnail",
		dir + unclaimed + "_t.dat": "unclaimed thumbnail",
		dir + unclaimed + "_h.dat": "unclaimed hd",
	})
	for localID, key := range map[int64]string{1: claimed, 2: "cccccccccccccccccccccccccccccccc"} {
		if err := s.UpsertMediaHint(chatID, localID, MediaHint{Kind: "image", FileKey: key}); err != nil {
			t.Fatal(err)
		}
	}
	for pass := 0; pass < 2; pass++ {
		if _, _, err := m.ReconcileMappings(); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.db.Query(`SELECT a.rel_path FROM chat_media c JOIN media_assets a ON a.sha256=c.sha256 WHERE c.chat_id=?`, chatID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var rel string
		if err := rows.Scan(&rel); err != nil {
			t.Fatal(err)
		}
		got = append(got, rel)
	}
	hd, _, _ := s.MediaAsset(sha256Hex("unclaimed hd"))
	if len(got) != 1 || got[0] != hd.RelPath {
		t.Fatalf("chat media = %v, want only the unclaimed image's hd copy %q", got, hd.RelPath)
	}
}

func sha256Hex(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func TestSourceMetadataNormalizesImageVariantFileKey(t *testing.T) {
	meta := sourceMetadata("/account/msg/attach/chat-hash/2023-11/Img/image-key_thumb.jpg", "msg/attach", "image")
	if meta.FileKey != "image-key" || meta.Variant != "thumb" {
		t.Fatalf("image metadata = %+v, want normalized key and thumb variant", meta)
	}
}

func TestSourceMetadataNormalizesWechatImageFileKey(t *testing.T) {
	for _, path := range []string{
		"/account/msg/attach/chat-hash/2023-11/Img/image-key_t.dat",
		"/account/msg/attach/chat-hash/2023-11/Img/image-key_h.dat",
	} {
		meta := sourceMetadata(path, "msg/attach", "image")
		if meta.FileKey != "image-key" {
			t.Fatalf("WeChat image metadata for %q = %+v, want normalized key", path, meta)
		}
	}
}

// msg/video holds <key>.mp4, its cover <key>.jpg and <key>_thumb.jpg. The
// cover is its own version, not a second "original" that looks like a conflict.
func TestSourceMetadataMarksVideoCover(t *testing.T) {
	for path, want := range map[string]string{
		"/account/msg/video/2026-09/video-key.mp4":       "original",
		"/account/msg/video/2026-09/video-key.jpg":       "cover",
		"/account/msg/video/2026-09/video-key_thumb.jpg": "thumb",
	} {
		meta := sourceMetadata(path, "msg/video", "video")
		if meta.FileKey != "video-key" || meta.Variant != want {
			t.Fatalf("video metadata for %q = %+v, want key video-key and variant %q", path, meta, want)
		}
	}
}

func TestMediaMappingLinksVideoWithCoverAndThumbnail(t *testing.T) {
	s := testStore(t)
	const key = "11112222333344445555666677778888"
	m := importAccountFiles(t, s, map[string]string{
		"msg/video/2026-09/" + key + ".mp4":       "video bytes",
		"msg/video/2026-09/" + key + ".jpg":       "cover bytes",
		"msg/video/2026-09/" + key + "_thumb.jpg": "thumb bytes",
	})
	if err := s.UpsertMediaHint("c", 1, MediaHint{Kind: "video", MD5: chatHash("video bytes")}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMediaHint("c", 2, MediaHint{Kind: "video", MD5: "ffffffffffffffffffffffffffffffff", FileKey: key}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.ReconcileMappings(); err != nil {
		t.Fatal(err)
	}
	for _, localID := range []int64{1, 2} {
		links, err := s.MessageMedia("c", localID)
		if err != nil || len(links) != 3 {
			t.Fatalf("message %d video links = %+v, %v; want video, cover and thumbnail", localID, links, err)
		}
	}
	if n, err := s.UnlinkedCount(); err != nil || n != 0 {
		t.Fatalf("UnlinkedCount = %d, %v; a cover must not make the video ambiguous", n, err)
	}
}

// A classification fix must reach files imported before it, without
// re-reading their bytes.
func TestMediaImporterRefreshesLegacySourceMetadata(t *testing.T) {
	s := testStore(t)
	m := importAccountFiles(t, s, map[string]string{"msg/video/2026-09/video-key.jpg": "cover bytes"})
	if _, err := s.db.Exec(`UPDATE media_sources SET variant='original' WHERE source_path LIKE '%video-key.jpg'`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	var variant string
	if err := s.db.QueryRow(`SELECT variant FROM media_sources WHERE source_path LIKE '%video-key.jpg'`).Scan(&variant); err != nil || variant != "cover" {
		t.Fatalf("refreshed variant = %q, %v; want cover", variant, err)
	}
}

func TestSourceMetadataPreservesOrdinaryFileNameSuffix(t *testing.T) {
	meta := sourceMetadata("/account/msg/file/2023-11/报价_t.pdf", "msg/file", "file")
	if meta.FileKey != "报价_t" || meta.Variant != "original" {
		t.Fatalf("ordinary file metadata = %+v, want untouched name", meta)
	}
}

func TestMediaImporterReclassifiesLegacyAttachImageAsset(t *testing.T) {
	acctRoot, dataDir := t.TempDir(), t.TempDir()
	path := filepath.Join(acctRoot, "msg", "attach", "chat-hash", "2023-11", "Img", "image-key_t.dat")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("image-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	sha, err := fileSHA256(path)
	if err != nil {
		t.Fatal(err)
	}
	s := testStore(t)
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: sha, RelPath: "legacy.dat", MIME: "application/octet-stream", Kind: "file", Size: info.Size()}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMediaSource(path, sha, info.ModTime().Unix(), info.Size(), "imported"); err != nil {
		t.Fatal(err)
	}
	m := NewMediaImporter(s, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, dataDir)
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	asset, found, err := s.MediaAsset(sha)
	if err != nil || !found || asset.Kind != "image" {
		t.Fatalf("legacy asset = %+v, found=%v, err=%v; want image", asset, found, err)
	}
}

func TestMediaImporterSkipsCache(t *testing.T) {
	acctRoot := t.TempDir()
	cache := filepath.Join(acctRoot, "cache", "2026-09", "Message")
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "image-without-extension"), []byte{0xff, 0xd8, 0xff, 0xe0, 0, 0, 0, 0}, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "not-media"), []byte("-----BEGIN PGP PUBLIC KEY BLOCK-----"), 0600); err != nil {
		t.Fatal(err)
	}
	s := testStore(t)
	m := NewMediaImporter(s, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, t.TempDir())
	report, err := m.ImportOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Scanned != 0 || report.Imported != 0 || report.Failed != 0 {
		t.Fatalf("report = %+v", report)
	}
	assets, err := s.MediaAssets()
	if err != nil || len(assets) != 0 {
		t.Fatalf("assets = %+v, %v", assets, err)
	}
}
