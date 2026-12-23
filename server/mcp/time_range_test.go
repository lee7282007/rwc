package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/transcribe"
)

func TestParseRange(t *testing.T) {
	sh, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	at := func(y int, m time.Month, d, hh, mm, ss int) time.Time { return time.Date(y, m, d, hh, mm, ss, 0, sh) }
	for _, tc := range []struct {
		from, to string
		wantFrom time.Time
		wantTo   time.Time
		msg      string
	}{
		{"", "", time.Time{}, time.Time{}, ""},
		{"2026", "2026", at(2026, 1, 1, 0, 0, 0), at(2026, 12, 31, 23, 59, 59), ""},
		{"2026-09", "2026-09", at(2026, 9, 1, 0, 0, 0), at(2026, 9, 30, 23, 59, 59), ""},
		{"2024-02", "2024-02", at(2024, 2, 1, 0, 0, 0), at(2024, 2, 29, 23, 59, 59), ""}, // leap month
		{"2026-09-30", "2026-09-30", at(2026, 9, 30, 0, 0, 0), at(2026, 9, 30, 23, 59, 59), ""},
		{"2026-09-12T08:12:00+08:00", "2026-09-12T08:12:00+08:00", at(2026, 9, 12, 8, 12, 0), at(2026, 9, 12, 8, 12, 0), ""},
		{"2026-09-12T00:12:00Z", "", at(2026, 9, 12, 8, 12, 0), time.Time{}, ""},
		{"", "2026", time.Time{}, at(2026, 12, 31, 23, 59, 59), ""},
		{"2026-09", "", at(2026, 9, 1, 0, 0, 0), time.Time{}, ""},
		{"2026-09-30T23:59:59+08:00", "2026-09-30", at(2026, 9, 30, 23, 59, 59), at(2026, 9, 30, 23, 59, 59), ""},
		{"2025-13", "", time.Time{}, time.Time{}, "from 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
		{"2025-00", "", time.Time{}, time.Time{}, "from 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
		{"2025-4", "", time.Time{}, time.Time{}, "from 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
		{"明天", "", time.Time{}, time.Time{}, "from 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
		{"+202", "", time.Time{}, time.Time{}, "from 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
		{"明天", "10/01", time.Time{}, time.Time{}, "from 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
		{"", "10/01", time.Time{}, time.Time{}, "to 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
		{"", "20261", time.Time{}, time.Time{}, "to 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
		{"2026-10-01", "2026-09-30", time.Time{}, time.Time{}, "from 晚于 to。"},
		{"2026-10-01T00:00:00+08:00", "2026-09-30", time.Time{}, time.Time{}, "from 晚于 to。"},
		{"2027", "2026-12", time.Time{}, time.Time{}, "from 晚于 to。"},
	} {
		from, to, msg := parseRange(tc.from, tc.to, sh)
		if msg != tc.msg || (msg == "" && (!from.Equal(tc.wantFrom) || !to.Equal(tc.wantTo))) {
			t.Errorf("parseRange(%q, %q) = %v, %v, %q; want %v, %v, %q", tc.from, tc.to, from, to, msg, tc.wantFrom, tc.wantTo, tc.msg)
		}
	}
}

// A day, a month and a year end at 23:59:59 local time on their last day,
// also across a daylight saving change (New York: 2026-03-08 has 23 hours,
// 2026-11-01 has 25).
func TestParseRangeAcrossDaylightSaving(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw     string
		length  time.Duration
		lastDay string
	}{
		{"2026-03-08", 23*time.Hour - time.Second, "2026-03-08"},
		{"2026-11-01", 25*time.Hour - time.Second, "2026-11-01"},
		{"2026-11", 30*24*time.Hour + time.Hour - time.Second, "2026-11-30"},
		{"2026", 365*24*time.Hour - time.Second, "2026-12-31"},
	} {
		from, to, msg := parseRange(tc.raw, tc.raw, ny)
		if msg != "" {
			t.Fatalf("parseRange(%q) = %q", tc.raw, msg)
		}
		if got := to.Sub(from); got != tc.length {
			t.Errorf("%s lasts %v, want %v", tc.raw, got, tc.length)
		}
		if got := to.In(ny).Format("2006-01-02 15:04:05"); got != tc.lastDay+" 23:59:59" {
			t.Errorf("%s ends at %s local, want %s 23:59:59", tc.raw, got, tc.lastDay)
		}
		if got := from.In(ny).Format("15:04:05"); got != "00:00:00" {
			t.Errorf("%s starts at %s local, want 00:00:00", tc.raw, got)
		}
	}
}

// The eight dated tools describe from/to with one sentence, and none keeps
// the old "YYYY-MM-DD 或 RFC3339" wording.
func TestDatedToolDescriptionsSayHowToWriteFromTo(t *testing.T) {
	dated := map[string]bool{
		"search_messages": true, "get_messages": true, "get_chat_media": true,
		"search_photos": true, "list_places": true,
		"list_transcripts": true, "search_transcripts": true,
		"list_events": true,
	}
	const sentence = "from/to 可写 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC 3339，只写日期时 to 含当天"
	if rangeArgs != sentence {
		t.Fatalf("rangeArgs = %q, want %q", rangeArgs, sentence)
	}
	all := append(append(toolDefs(), libraryToolDefs()...), append(mediaToolDefs(), calendarToolDefs()...)...)
	seen := 0
	for _, d := range all {
		if strings.Contains(d.Description, "YYYY-MM-DD 或 RFC3339") {
			t.Errorf("%s keeps the old from/to wording: %s", d.Name, d.Description)
		}
		if !dated[d.Name] {
			continue
		}
		seen++
		if !strings.Contains(d.Description, sentence) {
			t.Errorf("%s's description lacks %q: %s", d.Name, sentence, d.Description)
		}
	}
	if seen != len(dated) {
		t.Errorf("found %d of the %d dated tools", seen, len(dated))
	}
}

// An RFC 3339 "to" of the transcript tools now includes its own second.
func TestTranscriptToolsIncludeAnRFC3339To(t *testing.T) {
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
	at := shotUTC // 2025-04-03 09:21:00 in Beijing
	if err := db.CreatePhoto(&model.Photo{ID: "v1", Filename: "v1.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "v1", DeviceID: "d1", TakenAt: &at}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone,
		Text: "测试的话", Segments: []model.TranscriptSegment{{StartMs: 0, EndMs: 1000, Text: "测试的话"}}}); err != nil {
		t.Fatal(err)
	}
	worker := transcribe.NewWorker(db, store, transcribe.Tools{}, 10)
	h := NewHandler(Deps{Media: Media{DB: db, Store: store, Transcriber: worker}, Secret: testSecret, Home: homeShanghai(t)})

	for _, tool := range []string{"list_transcripts", "search_transcripts"} {
		args := map[string]any{"keyword": "测试", "from": "2025-04-03", "to": "2025-04-03T09:21:00+08:00"}
		if text, isErr := callText(t, h, tool, args); isErr || !strings.Contains(text, "id=v1") {
			t.Errorf("%s to=09:21:00 must include the 09:21:00 video (isError %v):\n%s", tool, isErr, text)
		}
		args["to"] = "2025-04-03T09:20:59+08:00"
		if text, isErr := callText(t, h, tool, args); isErr || strings.Contains(text, "id=v1") {
			t.Errorf("%s to=09:20:59 must leave out the 09:21:00 video (isError %v):\n%s", tool, isErr, text)
		}
	}
}

// An RFC 3339 "to" of list_events now includes its own second: 年度体检
// starts at 08:00:00 on 2026-10-12 in Beijing.
func TestListEventsIncludesAnRFC3339To(t *testing.T) {
	personalClock(t, testNow)
	h, ps, db := personalMCP(t)
	seedCalendar(t, ps, db)
	call := func(to string) string {
		text, isErr := callTextAs(t, h, "u1", "list_events",
			map[string]any{"calendar": "家庭", "from": "2026-10-11", "to": to}, calendarPermission)
		if isErr {
			t.Fatalf("list_events to=%s: %s", to, text)
		}
		return text
	}
	if text := call("2026-10-12T08:00:00+08:00"); !strings.Contains(text, "年度体检") {
		t.Errorf("to=08:00:00 must include the event starting then:\n%s", text)
	}
	if text := call("2026-10-12T07:59:59+08:00"); strings.Contains(text, "年度体检") {
		t.Errorf("to=07:59:59 must leave out the event starting at 08:00:00:\n%s", text)
	}
}
