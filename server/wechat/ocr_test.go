package wechat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeAnalyzer answers by file base name and records each batch it gets.
type fakeAnalyzer struct {
	findings map[string]ImageFindings
	err      error
	calls    [][]string
}

func (f *fakeAnalyzer) Analyze(_ context.Context, paths []string) (map[string]ImageFindings, error) {
	f.calls = append(f.calls, paths)
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]ImageFindings{}
	for _, p := range paths {
		if r, ok := f.findings[filepath.Base(p)]; ok {
			out[p] = r
		}
	}
	return out, nil
}

// addImage records an image version, its file under dataDir (when set) and,
// for localID > 0, its message and link.
func addImage(t *testing.T, s *Store, dataDir, chatID string, localID int64, sentAt time.Time, sha, rel, variant, month string) {
	t.Helper()
	addMedia(t, s, dataDir, "image", chatID, localID, sentAt, sha, rel, variant, month)
}

// addMedia is addImage for any media kind; the MIME type follows the name.
func addMedia(t *testing.T, s *Store, dataDir, kind, chatID string, localID int64, sentAt time.Time, sha, rel, variant, month string) {
	t.Helper()
	mime := "image/jpeg"
	switch {
	case strings.HasSuffix(rel, ".dat"):
		mime = "application/octet-stream"
	case strings.HasSuffix(rel, ".mp4"):
		mime = "video/mp4"
	}
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: sha, RelPath: rel, MIME: mime, Kind: kind, Size: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMediaSourceMetadata("/src/"+sha, sha, 1, 1, "imported", MediaSource{Variant: variant, Month: month}); err != nil {
		t.Fatal(err)
	}
	if dataDir != "" {
		path := filepath.Join(dataDir, "wechat-media", rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(sha), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if localID > 0 {
		if _, err := s.InsertMessages([]Message{{ChatID: chatID, LocalID: localID, Kind: kind, Text: "[" + kind + "]", SentAt: sentAt}}); err != nil {
			t.Fatal(err)
		}
		if err := s.LinkMessageMedia(chatID, localID, sha, "file_key"); err != nil {
			t.Fatal(err)
		}
	}
}

func pendingSHAs(t *testing.T, s *Store) []string {
	t.Helper()
	items, err := s.PendingOCR(100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range items {
		out = append(out, it.SHA256)
	}
	return out
}

// Each image message is read once, from its clearest viewable version;
// encrypted copies are skipped; chat-level images count; newest first.
func TestPendingOCRPicksEachMessagesClearestViewableImage(t *testing.T) {
	s := testStore(t)
	sep10 := time.Date(2026, 9, 10, 9, 0, 0, 0, time.Local)
	sep20 := time.Date(2026, 9, 20, 9, 0, 0, 0, time.Local)
	addImage(t, s, "", "c", 1, sep10, "t1", "t1/t1.jpg", "thumb", "2026-09")
	addImage(t, s, "", "c", 1, sep10, "o1", "o1/o1.jpg", "original", "2026-09")
	addImage(t, s, "", "c", 2, sep20, "t2", "t2/t2.jpg", "thumb", "2026-09")
	addImage(t, s, "", "c", 3, sep20, "d3", "d3/d3.dat", "original", "2026-09")
	addImage(t, s, "", "c", 0, time.Time{}, "chat", "ch/chat.jpg", "hd", "2026-08")
	if err := s.ReplaceChatMedia([]ChatMedia{{ChatID: "c", SHA256: "chat"}}); err != nil {
		t.Fatal(err)
	}

	if got := strings.Join(pendingSHAs(t, s), ","); got != "t2,o1,chat" {
		t.Fatalf("pending = %s, want t2,o1,chat", got)
	}
	if err := s.SaveOCR("o1", "报价单", nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(pendingSHAs(t, s), ","); got != "t2,chat" {
		t.Fatalf("pending after reading o1 = %s; message 1 must not fall back to its thumbnail", got)
	}
}

// A video message is read from its cover, else its thumbnail; the video file
// itself is not an image.
func TestPendingOCRReadsVideoCovers(t *testing.T) {
	s := testStore(t)
	sep20 := time.Date(2026, 9, 20, 9, 0, 0, 0, time.Local)
	sep21 := sep20.AddDate(0, 0, 1)
	addMedia(t, s, "", "video", "c", 1, sep20, "v1", "v1/v1.mp4", "original", "2026-09")
	addMedia(t, s, "", "video", "c", 1, sep20, "c1", "c1/c1.jpg", "cover", "2026-09")
	addMedia(t, s, "", "video", "c", 1, sep20, "t1", "t1/t1.jpg", "thumb", "2026-09")
	addMedia(t, s, "", "video", "c", 2, sep21, "t2", "t2/t2.jpg", "thumb", "2026-09")
	if got := strings.Join(pendingSHAs(t, s), ","); got != "t2,c1" {
		t.Fatalf("pending = %s, want video 2's thumbnail then video 1's cover", got)
	}
}

func TestOCRWorkerSavesTextAndSearchFindsIt(t *testing.T) {
	s := testStore(t)
	dataDir := t.TempDir()
	at := time.Date(2026, 9, 20, 9, 0, 0, 0, time.Local)
	addImage(t, s, dataDir, "c", 1, at, "o1", "o1/o1.jpg", "original", "2026-09")
	analyzer := &fakeAnalyzer{findings: map[string]ImageFindings{
		"o1.jpg": {OK: true, Text: []string{"合同编号 2026", "报价单"}, Labels: []Label{{ID: "document", Confidence: 0.9}}},
	}}
	w := NewOCRWorker(s, dataDir, analyzer)
	if n, err := w.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v; want one image read", n, err)
	}
	text, labels, ok, err := s.ImageText("o1")
	if err != nil || !ok || text != "合同编号 2026\n报价单" || len(labels) != 1 || labels[0].ID != "document" {
		t.Fatalf("ImageText = %q, %+v, %v, %v", text, labels, ok, err)
	}
	msgs, err := s.SearchMediaText("报价单", "", time.Time{}, time.Time{}, 10)
	if err != nil || len(msgs) != 1 || msgs[0].LocalID != 1 {
		t.Fatalf("SearchMediaText = %+v, %v", msgs, err)
	}
	if n, err := w.RunOnce(context.Background()); err != nil || n != 0 || len(analyzer.calls) != 1 {
		t.Fatalf("second RunOnce = %d, %v with %d analyzer calls; want nothing left to read", n, err, len(analyzer.calls))
	}
	sum, err := s.OCRSummary()
	if err != nil || sum != (OCRSummary{Done: 1, Total: 1}) {
		t.Fatalf("OCRSummary = %+v, %v", sum, err)
	}
}

func TestOCRWorkerGivesUpAfterThreeFailures(t *testing.T) {
	s := testStore(t)
	dataDir := t.TempDir()
	addImage(t, s, dataDir, "c", 1, time.Unix(1_800_000_000, 0), "o1", "o1/o1.jpg", "original", "2026-09")
	w := NewOCRWorker(s, dataDir, &fakeAnalyzer{findings: map[string]ImageFindings{"o1.jpg": {OK: false, Error: "cannot read image"}}})
	for i := 0; i < 3; i++ {
		if _, err := w.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if got := pendingSHAs(t, s); len(got) != 0 {
		t.Fatalf("pending after three failures = %v, want none", got)
	}
	if sum, _ := s.OCRSummary(); sum.Failed != 1 {
		t.Fatalf("OCRSummary = %+v, want one failure", sum)
	}
}

func TestOCRWorkerWaitsForMissingVolume(t *testing.T) {
	s := testStore(t)
	analyzer := &fakeAnalyzer{}
	w := NewOCRWorker(s, filepath.Join(t.TempDir(), "unplugged"), analyzer)
	if _, err := w.RunOnce(context.Background()); !errors.Is(err, ErrMediaVolumeUnavailable) || len(analyzer.calls) != 0 {
		t.Fatalf("RunOnce = %v with %d calls; want ErrMediaVolumeUnavailable and no analysis", err, len(analyzer.calls))
	}
}
