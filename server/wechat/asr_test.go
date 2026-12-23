package wechat

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	silk "github.com/wdvxdr1123/go-silk"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/transcribe"
)

// Stand-ins for ffmpeg and whisper, as in the transcribe package's tests.
const (
	fakeFFmpeg = `#!/bin/sh
for last in "$@"; do :; done
head -c 32044 /dev/zero > "$last"
`
	fakeWhisperFails = `#!/bin/sh
echo "failed to load model" >&2
exit 3
`
)

func fakeWhisper(json string) string {
	return `#!/bin/sh
while [ $# -gt 0 ]; do
  if [ "$1" = "-of" ]; then out="$2"; fi
  shift
done
cat > "$out.json" <<'JSON'
` + json + `
JSON
`
}

const speech = `{"transcription":[{"offsets":{"from":0,"to":1500},"text":" 明天下午三点开会。"},{"offsets":{"from":1500,"to":3000},"text":"记得带报价单。"}]}`

func fakeTools(t *testing.T, whisper string) transcribe.Tools {
	t.Helper()
	bin := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(bin, name)
		if err := os.WriteFile(p, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	return transcribe.Tools{FFmpeg: write("ffmpeg", fakeFFmpeg), Whisper: write("whisper-cli", whisper),
		Model: filepath.Join(bin, "m.bin"), VADModel: filepath.Join(bin, "v.bin")}
}

// silkVoice encodes half a second of tone the way WeChat stores voice.
func silkVoice(t *testing.T) []byte {
	t.Helper()
	pcm := make([]byte, 12000*2)
	for i := 0; i < 12000; i++ {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(8000*math.Sin(2*math.Pi*440*float64(i)/24000))))
	}
	data, err := silk.EncodePcmBuffToSilk(pcm, 24000, 24000, true)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// addAudio records a voice or video file and links it to a new message.
func addAudio(t *testing.T, s *Store, dataDir, kind, chatID string, localID int64, at time.Time, sha, rel string, body []byte) {
	t.Helper()
	mime := map[string]string{"voice": "audio/x-silk", "video": "video/mp4"}[kind]
	if strings.HasSuffix(rel, ".jpg") {
		mime = "image/jpeg"
	}
	if err := s.UpsertMediaAsset(MediaAsset{SHA256: sha, RelPath: rel, MIME: mime, Kind: kind, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if dataDir != "" {
		path := filepath.Join(dataDir, "wechat-media", rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.InsertMessages([]Message{{ChatID: chatID, LocalID: localID, Kind: kind, Text: "[" + kind + "]", SentAt: at}}); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkMessageMedia(chatID, localID, sha, "db_key"); err != nil {
		t.Fatal(err)
	}
}

// Voice messages and video files are transcribed, newest first; a video's
// cover is a picture, not something to listen to.
func TestPendingTranscriptsNewestFirst(t *testing.T) {
	s := testStore(t)
	sep20 := time.Date(2026, 9, 20, 9, 0, 0, 0, time.Local)
	addAudio(t, s, "", "video", "c", 1, sep20, "v1", "v1/v1.mp4", nil)
	addAudio(t, s, "", "video", "c", 2, sep20, "c1", "c1/c1.jpg", nil)
	addAudio(t, s, "", "voice", "c", 3, sep20.AddDate(0, 0, 1), "s3", "s3/s3.silk", nil)
	items, err := s.PendingTranscripts(10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range items {
		got = append(got, it.SHA256+"/"+it.Kind)
	}
	if strings.Join(got, ",") != "s3/voice,v1/video" {
		t.Fatalf("pending = %v, want the voice then the video file", got)
	}
}

func TestTranscribeWorkerTranscribesVoiceAndIndexesIt(t *testing.T) {
	s := testStore(t)
	dataDir := t.TempDir()
	addAudio(t, s, dataDir, "voice", "c", 1, time.Unix(1_800_000_000, 0), "s1", "s1/s1.silk", silkVoice(t))
	w := NewTranscribeWorker(s, dataDir, fakeTools(t, fakeWhisper(speech)), nil)
	if n, err := w.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	tr, ok, err := s.Transcript("s1")
	if err != nil || !ok || tr.Status != model.TranscriptDone || tr.Text != "明天下午三点开会。\n记得带报价单。" || len(tr.Segments) != 2 {
		t.Fatalf("Transcript = %+v, %v, %v", tr, ok, err)
	}
	msgs, err := s.SearchMediaText("报价单", "", time.Time{}, time.Time{}, 10)
	if err != nil || len(msgs) != 1 || msgs[0].LocalID != 1 {
		t.Fatalf("SearchMediaText = %+v, %v", msgs, err)
	}
	if n, _ := w.RunOnce(context.Background()); n != 0 {
		t.Fatalf("second RunOnce = %d, want nothing left", n)
	}
	if sum, _ := s.TranscriptSummary(); sum != (TranscriptSummary{Done: 1, Total: 1}) {
		t.Fatalf("TranscriptSummary = %+v", sum)
	}
}

func TestTranscribeWorkerGivesUpAfterThreeFailures(t *testing.T) {
	s := testStore(t)
	dataDir := t.TempDir()
	addAudio(t, s, dataDir, "video", "c", 1, time.Unix(1_800_000_000, 0), "v1", "v1/v1.mp4", []byte("video"))
	w := NewTranscribeWorker(s, dataDir, fakeTools(t, fakeWhisperFails), nil)
	for i := 0; i < 3; i++ {
		if _, err := w.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if items, _ := s.PendingTranscripts(10); len(items) != 0 {
		t.Fatalf("pending after three failures = %+v", items)
	}
	if sum, _ := s.TranscriptSummary(); sum.Failed != 1 {
		t.Fatalf("TranscriptSummary = %+v, want one failure", sum)
	}
}

// While the photo library has transcriptions queued, WeChat waits its turn.
func TestTranscribeWorkerWaitsWhileLibraryIsBusy(t *testing.T) {
	s := testStore(t)
	dataDir := t.TempDir()
	addAudio(t, s, dataDir, "video", "c", 1, time.Unix(1_800_000_000, 0), "v1", "v1/v1.mp4", []byte("video"))
	w := NewTranscribeWorker(s, dataDir, fakeTools(t, fakeWhisper(speech)), func() int { return 1 })
	w.poll = 10 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if _, err := w.RunOnce(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunOnce while the library is busy = %v, want to wait", err)
	}
	if _, ok, _ := s.Transcript("v1"); ok {
		t.Fatal("transcribed while the library was busy")
	}
}

func TestTranscribeWorkerWaitsForMissingVolume(t *testing.T) {
	s := testStore(t)
	w := NewTranscribeWorker(s, filepath.Join(t.TempDir(), "unplugged"), fakeTools(t, fakeWhisper(speech)), nil)
	if _, err := w.RunOnce(context.Background()); !errors.Is(err, ErrMediaVolumeUnavailable) {
		t.Fatalf("RunOnce = %v, want ErrMediaVolumeUnavailable", err)
	}
}
