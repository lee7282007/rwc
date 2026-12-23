package mcp

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/plugin"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/transcribe"
)

func tokenWith(t *testing.T, perms ...string) string {
	t.Helper()
	tok, err := plugin.Sign(plugin.TokenClaims{UserID: "u1", PluginID: pluginID, Permissions: perms,
		ExpiresAt: time.Now().Add(time.Hour).Unix()}, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func withToken(tok string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

// newMediaHandler serves only the media tools (WeChat off), over a library
// holding one transcribed video, one transcribed recording and one untranscribed video.
func newMediaHandler(t *testing.T, withWorker bool) (http.Handler, *transcribe.Worker) {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, _ := storage.New(t.TempDir())
	shot := time.Now().Add(-2 * time.Hour)
	for _, id := range []string{"v1", "v2"} {
		db.CreatePhoto(&model.Photo{ID: id, Filename: id + ".mov", MimeType: "video/quicktime", Size: 1,
			Checksum: id, DeviceID: "d1", TakenAt: &shot})
	}
	db.CreateRecording(&model.Recording{ID: "r1", Title: "周会", RelPath: "2026/r1.m4a", Size: 1,
		RecordedAt: shot.Add(time.Hour), Checksum: "c", DeviceID: "d1"})
	db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone,
		Text: "就是能溯源到文献。\n对,就在这儿溯源就行。", Model: "ggml-large-v3-turbo-q5_0.bin", DurationMs: 275000,
		Segments: []model.TranscriptSegment{{StartMs: 70, EndMs: 4880, Text: "就是能溯源到文献。"}, {StartMs: 75000, EndMs: 77000, Text: "对,就在这儿溯源就行。"}}})
	db.SaveTranscript(&model.Transcript{Kind: model.TranscriptRecording, MediaID: "r1", Status: model.TranscriptDone,
		Text: "下周交付接口", Segments: []model.TranscriptSegment{{StartMs: 0, EndMs: 2000, Text: "下周交付接口"}}})

	media := Media{DB: db, Store: store, Missing: []string{"whisper-cli"}}
	var tr *transcribe.Worker
	if withWorker {
		tr = transcribe.NewWorker(db, store, transcribe.Tools{}, 10)
		media.Transcriber, media.Missing = tr, nil
	}
	return NewHandler(Deps{Media: media, Secret: testSecret}), tr
}

func callText(t *testing.T, h http.Handler, tool string, args map[string]any, perms ...string) (string, bool) {
	t.Helper()
	if len(perms) == 0 {
		perms = []string{mediaPermission}
	}
	rec := do(t, h, "tools/call", map[string]any{"name": tool, "arguments": args}, withToken(tokenWith(t, perms...)))
	res := decodeResult(t, rec)
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("%s: no content in %v", tool, res)
	}
	text, _ := content[0].(map[string]any)["text"].(string)
	isErr, _ := res["isError"].(bool)
	return text, isErr
}

func TestToolsListWithoutWechatShowsOnlyMediaTools(t *testing.T) {
	h, _ := newMediaHandler(t, true)
	rec := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, mediaPermission)))
	body := rec.Body.String()
	for _, want := range []string{"list_transcripts", "search_transcripts", "get_transcript", "request_transcript"} {
		if !strings.Contains(body, want) {
			t.Errorf("tools/list lacks %s", want)
		}
	}
	if strings.Contains(body, "search_messages") {
		t.Error("WeChat tools listed while WeChat is off")
	}
}

// newMeetingHandler serves a meeting: speech at 0:00, 1:10 and 2:00, a video
// spliced in at 1:00 and a photo taken at 1:30.
func newMeetingHandler(t *testing.T) http.Handler {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, _ := storage.New(t.TempDir())
	at := time.Now().Add(-time.Hour).UTC()
	if err := db.CreateRecording(&model.Recording{ID: "m1", Title: "评审", RelPath: "2026/m1.m4a", Size: 1,
		DurationMs: 150000, RecordedAt: at, Checksum: "c", DeviceID: "d1",
		Items: []model.MeetingItem{
			{ItemID: "aud-000", Kind: model.MeetingAudio, StartedAt: at, DurationMs: 60000},
			{ItemID: "vid-000", Kind: model.MeetingVideo, StartedAt: at.Add(time.Minute), DurationMs: 30000,
				PhotoID: "p-vid", OffsetMs: 60000},
			{ItemID: "aud-001", Kind: model.MeetingAudio, StartedAt: at.Add(91 * time.Second), OffsetMs: 90000},
			{ItemID: "pic-000", Kind: model.MeetingPhoto, StartedAt: at.Add(91 * time.Second), PhotoID: "p-pic", OffsetMs: 90000},
		}}); err != nil {
		t.Fatal(err)
	}
	db.SaveTranscript(&model.Transcript{Kind: model.TranscriptRecording, MediaID: "m1", Status: model.TranscriptDone,
		Text: "开场\n视频里的话\n结论", DurationMs: 150000, Segments: []model.TranscriptSegment{
			{StartMs: 0, EndMs: 5000, Text: "开场"},
			{StartMs: 70000, EndMs: 75000, Text: "视频里的话"},
			{StartMs: 120000, EndMs: 125000, Text: "结论"},
		}})
	tr := transcribe.NewWorker(db, store, transcribe.Tools{}, 10)
	return NewHandler(Deps{Media: Media{DB: db, Store: store, Transcriber: tr}, Secret: testSecret})
}

func TestMeetingTranscriptShowsVideosAndPhotosWhereTheyHappened(t *testing.T) {
	h := newMeetingHandler(t)
	text, isErr := callText(t, h, "get_transcript", map[string]any{"id": "m1"})
	if isErr {
		t.Fatalf("get_transcript = %q", text)
	}
	if !strings.Contains(text, "含视频 1 段、照片 1 张") {
		t.Errorf("no summary in %q", text)
	}
	want := []string{"[00:00] 开场", "[01:00] 〔视频 id=p-vid 时长 00:30〕", "[01:10] 视频里的话",
		"[01:30] 〔照片 id=p-pic〕", "[02:00] 结论"}
	pos := -1
	for _, w := range want {
		i := strings.Index(text, w)
		if i < 0 || i < pos {
			t.Fatalf("%q missing or out of order in:\n%s", w, text)
		}
		pos = i
	}

	list, _ := callText(t, h, "list_transcripts", map[string]any{})
	if !strings.Contains(list, "id=m1") || !strings.Contains(list, "含视频 1 段、照片 1 张") {
		t.Errorf("list = %q", list)
	}
}

// Paging past the video: the second page starts at its first segment and
// shows the photo, not the video already shown on the first.
func TestMeetingTranscriptPagesKeepEachMarkerOnce(t *testing.T) {
	h := newMeetingHandler(t)
	text, _ := callText(t, h, "get_transcript", map[string]any{"id": "m1", "start": 1})
	if strings.Contains(text, "p-vid") || !strings.Contains(text, "〔照片 id=p-pic〕") {
		t.Errorf("page 2 = %q", text)
	}
}

func TestListTranscriptsShowsRecentItems(t *testing.T) {
	h, _ := newMediaHandler(t, true)
	text, isErr := callText(t, h, "list_transcripts", map[string]any{})
	if isErr || !strings.Contains(text, "id=v1") || !strings.Contains(text, "id=r1") || !strings.Contains(text, "周会") ||
		!strings.Contains(text, "就是能溯源到文献") {
		t.Errorf("list = %q (isErr %v)", text, isErr)
	}
}

func TestSearchTranscriptsGivesTimestampedHits(t *testing.T) {
	h, _ := newMediaHandler(t, true)
	text, isErr := callText(t, h, "search_transcripts", map[string]any{"keyword": "就在这儿"})
	if isErr || !strings.Contains(text, "id=v1") || !strings.Contains(text, "[01:15] 对,就在这儿溯源就行。") || strings.Contains(text, "id=r1") {
		t.Errorf("search = %q", text)
	}
	if _, isErr := callText(t, h, "search_transcripts", map[string]any{}); !isErr {
		t.Error("search without keyword should be a user error")
	}
}

// TestSearchTranscriptsFallsBackToTextWhenNoSegmentMatches covers a keyword
// that the DB matched against the full transcript text but that spans a
// segment boundary, so no single segment contains it: the tool should still
// show something under the header instead of leaving it bare.
func TestSearchTranscriptsFallsBackToTextWhenNoSegmentMatches(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, _ := storage.New(t.TempDir())
	shot := time.Now().Add(-2 * time.Hour)
	if err := db.CreatePhoto(&model.Photo{ID: "v1", Filename: "v1.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "v1", DeviceID: "d1", TakenAt: &shot}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone,
		Text: "所有内容可以溯源", Segments: []model.TranscriptSegment{{StartMs: 0, EndMs: 1000, Text: "所有内容"}}}); err != nil {
		t.Fatal(err)
	}
	tr := transcribe.NewWorker(db, store, transcribe.Tools{}, 10)
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Transcriber: tr}, Secret: testSecret})

	text, isErr := callText(t, h, "search_transcripts", map[string]any{"keyword": "溯源"})
	if isErr || !strings.Contains(text, "所有内容可以溯源") {
		t.Errorf("search = %q (isErr %v)", text, isErr)
	}
}

func TestGetTranscriptReturnsFullTimedText(t *testing.T) {
	h, _ := newMediaHandler(t, true)
	text, isErr := callText(t, h, "get_transcript", map[string]any{"id": "v1"})
	if isErr || !strings.Contains(text, "[00:00] 就是能溯源到文献。") || !strings.Contains(text, "[01:15] 对,就在这儿溯源就行。") ||
		!strings.Contains(text, "时长 04:35") || !strings.Contains(text, "模型：ggml-large-v3-turbo-q5_0.bin") ||
		!strings.Contains(text, "文件：（未找到原文件）") {
		t.Errorf("get = %q", text)
	}
	text, isErr = callText(t, h, "get_transcript", map[string]any{"id": "v2"})
	if !isErr || !strings.Contains(text, "request_transcript") {
		t.Errorf("untranscribed get = %q", text)
	}
}

// A start past the end of the segment list (or negative) is a caller
// mistake, not something to silently paper over by resetting to page 1.
func TestGetTranscriptRejectsOutOfRangeStart(t *testing.T) {
	h, _ := newMediaHandler(t, true)
	text, isErr := callText(t, h, "get_transcript", map[string]any{"id": "v1", "start": 2})
	if !isErr || text != "start 超出范围（共 2 段）" {
		t.Errorf("start == segment count = %q (isErr %v)", text, isErr)
	}
	text, isErr = callText(t, h, "get_transcript", map[string]any{"id": "v1", "start": -1})
	if !isErr || text != "start 超出范围（共 2 段）" {
		t.Errorf("negative start = %q (isErr %v)", text, isErr)
	}
}

func TestRequestTranscriptQueuesUntranscribedVideo(t *testing.T) {
	h, tr := newMediaHandler(t, true)
	text, isErr := callText(t, h, "request_transcript", map[string]any{"id": "v2"})
	if isErr || !strings.Contains(text, "已排队") || tr.QueueLen() != 1 {
		t.Errorf("request = %q, queue %d", text, tr.QueueLen())
	}
	text, _ = callText(t, h, "request_transcript", map[string]any{"id": "v1"})
	if !strings.Contains(text, "已有转写") || tr.QueueLen() != 1 {
		t.Errorf("request on done item = %q, queue %d", text, tr.QueueLen())
	}
}

func TestMediaToolsNeedMediaPermission(t *testing.T) {
	h, _ := newMediaHandler(t, true)
	text, isErr := callText(t, h, "list_transcripts", map[string]any{}, permission)
	if !isErr || text != "令牌缺少 media.read，请在桌面端重新复制 MCP 配置" {
		t.Errorf("wechat-only token got %q (isErr %v)", text, isErr)
	}
}

// A caller cannot ask list_transcripts/search_transcripts for more than 100
// rows in one call; mediaFilter is where that clamp lives.
func TestMediaFilterClampsLimit(t *testing.T) {
	f, msg := mediaFilter(map[string]any{"limit": 1000}, 0, time.UTC)
	if msg != "" {
		t.Fatalf("mediaFilter error = %q", msg)
	}
	if f.Limit != 100 {
		t.Errorf("Limit = %d, want clamped to 100", f.Limit)
	}
}

// get_transcript paginates a long segment list instead of dumping everything
// (and every future context window) into one reply.
func TestGetTranscriptPaginatesLongSegmentLists(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, _ := storage.New(t.TempDir())
	shot := time.Now().Add(-2 * time.Hour)
	if err := db.CreatePhoto(&model.Photo{ID: "v1", Filename: "v1.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "v1", DeviceID: "d1", TakenAt: &shot}); err != nil {
		t.Fatal(err)
	}
	segs := make([]model.TranscriptSegment, 450)
	for i := range segs {
		segs[i] = model.TranscriptSegment{StartMs: int64(i * 1000), EndMs: int64(i*1000 + 500), Text: fmt.Sprintf("第%d句", i)}
	}
	if err := db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone,
		Text: "长文本", Segments: segs}); err != nil {
		t.Fatal(err)
	}
	tr := transcribe.NewWorker(db, store, transcribe.Tools{}, 10)
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Transcriber: tr}, Secret: testSecret})

	text, isErr := callText(t, h, "get_transcript", map[string]any{"id": "v1"})
	if isErr {
		t.Fatalf("get_transcript isErr, text=%q", text)
	}
	if n := strings.Count(text, "["); n != 400 {
		t.Errorf("first page segment lines = %d, want 400", n)
	}
	if !strings.Contains(text, "（还有 50 段，用 start=400 继续）") {
		t.Errorf("missing continuation hint: %q", text)
	}

	text2, isErr2 := callText(t, h, "get_transcript", map[string]any{"id": "v1", "start": 400})
	if isErr2 {
		t.Fatalf("get_transcript page2 isErr, text=%q", text2)
	}
	if n := strings.Count(text2, "["); n != 50 {
		t.Errorf("second page segment lines = %d, want 50", n)
	}
	if strings.Contains(text2, "还有") {
		t.Errorf("second page should have no continuation hint: %q", text2)
	}
}

func TestMediaToolsExplainWhenTranscriptionIsOff(t *testing.T) {
	h, _ := newMediaHandler(t, false)
	text, isErr := callText(t, h, "list_transcripts", map[string]any{})
	if !isErr || !strings.Contains(text, "本机未启用语音转写") || !strings.Contains(text, "whisper-cli") {
		t.Errorf("disabled = %q (isErr %v)", text, isErr)
	}
}

// The transcription queue is first in, first out: request_transcript must
// not promise to put an item at the front.
func TestRequestTranscriptDoesNotPromiseToJumpTheQueue(t *testing.T) {
	for _, d := range mediaToolDefs() {
		if d.Name == "request_transcript" {
			if want := "把一个还没转写的视频或录音排进转写队列。id 必填；kind 可选。已有结果的直接返回状态。"; d.Description != want {
				t.Fatalf("description = %q, want %q", d.Description, want)
			}
			return
		}
	}
	t.Fatal("request_transcript not defined")
}
