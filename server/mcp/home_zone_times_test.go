package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/transcribe"
)

// The photo, transcript and WeChat tools count days and show times in the
// owner's home zone (Deps.Home), never in the Mac's own zone: the node's Mac
// runs on New York time while its owner, and the desktop app, read Beijing
// time. Each test runs the Mac in New York so a time.Local reading shows.

func macZoneNewYork(t *testing.T) {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	saved := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = saved })
}

func homeShanghai(t *testing.T) func() *time.Location {
	t.Helper()
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	return func() *time.Location { return shanghai }
}

// shotUTC is 01:21 UTC on 3 April 2025: 09:21 on 3 April in Beijing, but
// 21:21 on 2 April in New York.
var shotUTC = time.Date(2025, 4, 3, 1, 21, 0, 0, time.UTC)

func TestLibraryToolsUseTheHomeZone(t *testing.T) {
	macZoneNewYork(t)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	at := shotUTC
	lat, lon := 34.99490, 135.78501
	if err := db.CreatePhoto(&model.Photo{ID: "clip", Filename: "clip.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "clip", DeviceID: "d1", TakenAt: &at, Latitude: &lat, Longitude: &lon}); err != nil {
		t.Fatal(err)
	}
	if err := idx.SavePlace(library.Place{Key: "34.995,135.785", Country: "日本", Province: "京都府", City: "京都市", Name: "清水寺"}); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Library: library.NewService(idx, db, store, "owner-1")},
		Secret: testSecret, Home: homeShanghai(t)})

	if text, _ := callText(t, h, "search_photos", map[string]any{}); !strings.Contains(text, "[2025-04-03 09:21] 视频 clip") {
		t.Errorf("search_photos shows the time in the home zone:\n%s", text)
	}
	if text, _ := callText(t, h, "get_photo", map[string]any{"id": "clip"}); !strings.Contains(text, "拍摄时间：2025-04-03 09:21:00") {
		t.Errorf("get_photo shows the time in the home zone:\n%s", text)
	}
	if text, _ := callText(t, h, "search_photos", map[string]any{"from": "2025-04-03", "to": "2025-04-03"}); !strings.Contains(text, "视频 clip") {
		t.Errorf("search_photos from/to 2025-04-03 is that day in the home zone, which holds the clip:\n%s", text)
	}
	if text, _ := callText(t, h, "search_photos", map[string]any{"from": "2025-04-02", "to": "2025-04-02"}); strings.Contains(text, "clip") {
		t.Errorf("search_photos from/to 2025-04-02 (the New York day) must not find the clip:\n%s", text)
	}
	if text, _ := callText(t, h, "list_places", map[string]any{}); !strings.Contains(text, "日本·京都府·京都市：1 张，2025-04-03\n") {
		t.Errorf("list_places dates in the home zone:\n%s", text)
	}
	if text, _ := callText(t, h, "list_places", map[string]any{"from": "2025-04-03", "to": "2025-04-03"}); !strings.Contains(text, "京都市：1 张") {
		t.Errorf("list_places from/to 2025-04-03 in the home zone:\n%s", text)
	}
}

func TestTranscriptToolsUseTheHomeZone(t *testing.T) {
	macZoneNewYork(t)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := shotUTC
	if err := db.CreatePhoto(&model.Photo{ID: "v1", Filename: "v1.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "v1", DeviceID: "d1", TakenAt: &at}); err != nil {
		t.Fatal(err)
	}
	// 20:00 UTC on 2 April: 04:00 on 3 April in Beijing, 16:00 on 2 April in New York.
	if err := db.CreateRecording(&model.Recording{ID: "r1", Title: "周会", RelPath: "2025/r1.m4a", Size: 1,
		RecordedAt: time.Date(2025, 4, 2, 20, 0, 0, 0, time.UTC), Checksum: "c", DeviceID: "d1"}); err != nil {
		t.Fatal(err)
	}
	for _, tr := range []*model.Transcript{
		{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone, Text: "视频里说的话",
			Segments: []model.TranscriptSegment{{StartMs: 0, EndMs: 1000, Text: "视频里说的话"}}},
		{Kind: model.TranscriptRecording, MediaID: "r1", Status: model.TranscriptDone, Text: "下周交付接口",
			Segments: []model.TranscriptSegment{{StartMs: 0, EndMs: 1000, Text: "下周交付接口"}}},
	} {
		if err := db.SaveTranscript(tr); err != nil {
			t.Fatal(err)
		}
	}
	worker := transcribe.NewWorker(db, store, transcribe.Tools{}, 10)
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Transcriber: worker}, Secret: testSecret, Home: homeShanghai(t)})

	text, _ := callText(t, h, "list_transcripts", map[string]any{"from": "2025-04-03", "to": "2025-04-03"})
	if !strings.Contains(text, "id=v1 「v1.mov」 2025-04-03 09:21") || !strings.Contains(text, "id=r1 「周会」 2025-04-03 04:00") {
		t.Errorf("list_transcripts for 2025-04-03 in the home zone:\n%s", text)
	}
	if text, _ := callText(t, h, "list_transcripts", map[string]any{"from": "2025-04-02", "to": "2025-04-02"}); strings.Contains(text, "id=") {
		t.Errorf("list_transcripts for 2025-04-02 (the New York day) must be empty:\n%s", text)
	}
	if text, _ := callText(t, h, "search_transcripts", map[string]any{"keyword": "交付", "from": "2025-04-03"}); !strings.Contains(text, "id=r1 「周会」 2025-04-03 04:00") {
		t.Errorf("search_transcripts from 2025-04-03 in the home zone:\n%s", text)
	}
	if text, _ := callText(t, h, "get_transcript", map[string]any{"id": "v1"}); !strings.Contains(text, "「v1.mov」 2025-04-03 09:21") {
		t.Errorf("get_transcript shows the time in the home zone:\n%s", text)
	}
}

// newTestStore's messages: 1700000100 is 22:15 UTC on 14 November 2023,
// 06:15 on the 15th in Beijing and 17:15 on the 14th in New York.
func TestWechatToolsUseTheHomeZone(t *testing.T) {
	macZoneNewYork(t)
	h := NewHandler(Deps{Wechat: newTestStore(t), Secret: testSecret, Home: homeShanghai(t)})

	if text := wechatText(t, h, "get_messages", map[string]any{"chat": "老王"}); !strings.Contains(text, "[2023-11-15 06:15] #1") {
		t.Errorf("get_messages shows the time in the home zone:\n%s", text)
	}
	if text := wechatText(t, h, "get_messages", map[string]any{"chat": "老王", "from": "2023-11-15"}); !strings.Contains(text, "明天的报价") {
		t.Errorf("get_messages from 2023-11-15 starts that day in the home zone:\n%s", text)
	}
	if text := wechatText(t, h, "search_messages", map[string]any{"keyword": "报价", "from": "2023-11-15"}); !strings.Contains(text, "[2023-11-15 06:15]") {
		t.Errorf("search_messages from 2023-11-15 in the home zone:\n%s", text)
	}
	if text := wechatText(t, h, "list_chats", map[string]any{}); !strings.Contains(text, "最后活跃 2023-11-15 06:16") {
		t.Errorf("list_chats shows the time in the home zone:\n%s", text)
	}
}

// Without a home zone from the node, the tools use the product's default
// (Asia/Shanghai), as the node's config does, never the Mac's own zone.
func TestToolsDefaultToTheDefaultHomeZone(t *testing.T) {
	macZoneNewYork(t)
	h := Handler(newTestStore(t), testSecret)
	if text := wechatText(t, h, "get_messages", map[string]any{"chat": "老王"}); !strings.Contains(text, "[2023-11-15 06:15] #1") {
		t.Errorf("get_messages without Deps.Home:\n%s", text)
	}
}

// The descriptions name the zone the tools use.
func TestToolDescriptionsNameTheHomeZone(t *testing.T) {
	for _, d := range append(append(libraryToolDefs(), mediaToolDefs()...), append(peopleReadToolDefs(), peopleWriteToolDefs()...)...) {
		if strings.Contains(d.Description, "本机时区") {
			t.Errorf("%s still says it uses the Mac's zone: %s", d.Name, d.Description)
		}
	}
}

// Every description for a tool whose answers now lead with the zone line
// says so, so the AI reading only the catalog (not an example answer) knows
// where to find the zone, instead of a description that just says "常用时区"
// with no pointer to the first line.
func TestToolDescriptionsPointAtTheZoneLine(t *testing.T) {
	withZone := map[string]bool{
		"search_photos": true, "get_photo": true, "list_places": true,
		"list_transcripts": true, "search_transcripts": true, "get_transcript": true,
		"list_chats": true, "search_messages": true, "get_messages": true, "get_chat_media": true,
		"list_people": true, "get_person": true,
	}
	all := append(append(libraryToolDefs(), mediaToolDefs()...), toolDefs()...)
	all = append(append(all, peopleReadToolDefs()...), peopleWriteToolDefs()...)
	seen := map[string]bool{}
	for _, d := range all {
		seen[d.Name] = true
		if !withZone[d.Name] {
			continue
		}
		if !strings.Contains(d.Description, "常用时区") || !strings.Contains(d.Description, "结果第一行写明") {
			t.Errorf("%s's description must name 常用时区 and point at the first line: %s", d.Name, d.Description)
		}
	}
	for name := range withZone {
		if !seen[name] {
			t.Errorf("%s not found among the tool defs", name)
		}
	}
	// list_albums, request_transcript, get_contact, get_message_media and the
	// people write tools show no absolute time, so their descriptions make no
	// zone claim.
	for _, name := range []string{"list_albums", "request_transcript", "get_contact", "get_message_media",
		"rename_person", "set_person_aliases", "link_person"} {
		for _, d := range all {
			if d.Name == name && strings.Contains(d.Description, "常用时区") {
				t.Errorf("%s shows no time but its description claims a zone: %s", d.Name, d.Description)
			}
		}
	}
}

// homeZoneLineShanghai is what every answer below must start with. Unlike
// the calendar/contacts tools' zoneLine, the photo, transcript and WeChat
// tools always show one fixed zone (the home zone setting), so there is no
// "today" to carry and no current time to give: just the zone.
const homeZoneLineShanghai = "时间按 Asia/Shanghai（常用时区）显示\n"

// Every search_photos/get_photo/list_places answer that is not an error
// leads with the zone line, including a zero-hit answer, which is still a
// success and still reflects from/to read in that zone; an error (bad id,
// bad argument) carries no such line.
func TestLibraryToolsAnswersNameTheHomeZone(t *testing.T) {
	macZoneNewYork(t)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	at := shotUTC
	lat, lon := 34.99490, 135.78501
	if err := db.CreatePhoto(&model.Photo{ID: "clip", Filename: "clip.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "clip", DeviceID: "d1", TakenAt: &at, Latitude: &lat, Longitude: &lon}); err != nil {
		t.Fatal(err)
	}
	if err := idx.SavePlace(library.Place{Key: "34.995,135.785", Country: "日本", Province: "京都府", City: "京都市", Name: "清水寺"}); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Library: library.NewService(idx, db, store, "owner-1")},
		Secret: testSecret, Home: homeShanghai(t)})

	if text, isErr := callText(t, h, "search_photos", map[string]any{}); isErr || !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("search_photos must start with the zone line:\n%s", text)
	}
	if text, isErr := callText(t, h, "search_photos", map[string]any{"place": "没有的地方"}); isErr || !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("search_photos with no hits still names the zone:\n%s", text)
	}
	if text, isErr := callText(t, h, "get_photo", map[string]any{"id": "clip"}); isErr || !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("get_photo must start with the zone line:\n%s", text)
	}
	if text, isErr := callText(t, h, "get_photo", map[string]any{"id": "missing"}); !isErr || strings.Contains(text, "时间按") {
		t.Errorf("get_photo's not-found error must not carry the zone line:\n%s", text)
	}
	if text, isErr := callText(t, h, "list_places", map[string]any{}); isErr || !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("list_places must start with the zone line:\n%s", text)
	}
	if text, isErr := callText(t, h, "list_places", map[string]any{"from": "2099-01-01", "to": "2099-01-02"}); isErr || !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("list_places with no matches still names the zone:\n%s", text)
	}
}

// Every list_transcripts/search_transcripts/get_transcript answer that is
// not an error leads with the zone line, including a zero-hit answer;
// request_transcript (not in this group) and an error carry no such line.
func TestTranscriptToolsAnswersNameTheHomeZone(t *testing.T) {
	macZoneNewYork(t)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := shotUTC
	if err := db.CreatePhoto(&model.Photo{ID: "v1", Filename: "v1.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "v1", DeviceID: "d1", TakenAt: &at}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone,
		Text: "视频里说的话", Segments: []model.TranscriptSegment{{StartMs: 0, EndMs: 1000, Text: "视频里说的话"}}}); err != nil {
		t.Fatal(err)
	}
	worker := transcribe.NewWorker(db, store, transcribe.Tools{}, 10)
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Transcriber: worker}, Secret: testSecret, Home: homeShanghai(t)})

	if text, isErr := callText(t, h, "list_transcripts", map[string]any{"from": "2025-04-03", "to": "2025-04-03"}); isErr || !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("list_transcripts must start with the zone line:\n%s", text)
	}
	if text, isErr := callText(t, h, "list_transcripts", map[string]any{"from": "2025-04-02", "to": "2025-04-02"}); isErr || !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("list_transcripts with no matches still names the zone:\n%s", text)
	}
	if text, isErr := callText(t, h, "search_transcripts", map[string]any{"keyword": "说的话"}); isErr || !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("search_transcripts must start with the zone line:\n%s", text)
	}
	if text, isErr := callText(t, h, "search_transcripts", map[string]any{"keyword": "找不到的词"}); isErr || !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("search_transcripts with no matches still names the zone:\n%s", text)
	}
	if text, isErr := callText(t, h, "get_transcript", map[string]any{"id": "v1"}); isErr || !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("get_transcript must start with the zone line:\n%s", text)
	}
	if text, isErr := callText(t, h, "get_transcript", map[string]any{"id": "missing"}); !isErr || strings.Contains(text, "时间按") {
		t.Errorf("get_transcript's not-found error must not carry the zone line:\n%s", text)
	}
}

// Every get_messages/search_messages/list_chats/get_chat_media answer that
// is not an error leads with the zone line, including a zero-hit answer.
// get_message_media carries no such line: it shows only a transcript's
// offsets relative to that clip's own start, never an absolute time, so
// there is nothing for an AI to mistake for local time at the chat
// partner's place. A chat-resolution error carries no line either.
func TestWechatToolsAnswersNameTheHomeZone(t *testing.T) {
	macZoneNewYork(t)
	h := NewHandler(Deps{Wechat: newTestStore(t), Secret: testSecret, Home: homeShanghai(t)})

	if text := wechatText(t, h, "get_messages", map[string]any{"chat": "老王"}); !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("get_messages must start with the zone line:\n%s", text)
	}
	if text := wechatText(t, h, "get_messages", map[string]any{"chat": "老王", "from": "2099-01-01"}); !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("get_messages with no matches still names the zone:\n%s", text)
	}
	if text := wechatText(t, h, "get_messages", map[string]any{"chat": "不存在的人"}); strings.Contains(text, "时间按") {
		t.Errorf("get_messages' chat-resolution error must not carry the zone line:\n%s", text)
	}
	if text := wechatText(t, h, "search_messages", map[string]any{"keyword": "报价"}); !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("search_messages must start with the zone line:\n%s", text)
	}
	if text := wechatText(t, h, "search_messages", map[string]any{"keyword": "找不到的词"}); !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("search_messages with no matches still names the zone:\n%s", text)
	}
	if text := wechatText(t, h, "list_chats", map[string]any{}); !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("list_chats must start with the zone line:\n%s", text)
	}
	if text := wechatText(t, h, "get_chat_media", map[string]any{"chat": "老王"}); !strings.HasPrefix(text, homeZoneLineShanghai) {
		t.Errorf("get_chat_media must start with the zone line:\n%s", text)
	}
	if text := wechatText(t, h, "get_message_media", map[string]any{"chat": "老王", "local_id": 1}); strings.Contains(text, "时间按") {
		t.Errorf("get_message_media must not carry the zone line:\n%s", text)
	}
}
