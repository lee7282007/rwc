package timeline

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/wechat"
)

// segRow is one message row of a test chat.
func segRow(chatID string, localID int64, at time.Time, sender, kind string) wechat.MessageRow {
	return wechat.MessageRow{ChatID: chatID, LocalID: localID, Sender: sender, SentAt: at.Unix(), Kind: kind}
}

// segText is a segment as "start_local_id-end_local_id day..end_day total mine first_mine kinds".
func segText(s Segment) string {
	mine, first := "nil", "nil"
	if s.Mine != nil {
		mine = fmt.Sprint(*s.Mine)
	}
	if s.FirstMine != nil {
		first = fmt.Sprint(*s.FirstMine)
	}
	kinds, _ := json.Marshal(s.Kinds)
	return fmt.Sprintf("%d-%d %s..%s %d %s %s %s", s.StartLocalID, s.EndLocalID, s.Day, s.EndDay, s.Total, mine, first, kinds)
}

func segTexts(segs []Segment) []string {
	var out []string
	for _, s := range segs {
		out = append(out, segText(s))
	}
	return out
}

func TestCutSegmentsSplitsOnlyAfterMoreThanThirtyMinutes(t *testing.T) {
	macInNewYorkForTest(t)
	sh := zoneForTest(t, "Asia/Shanghai")
	t0 := time.Date(2025, 4, 3, 9, 0, 0, 0, sh)
	rows := []wechat.MessageRow{
		segRow("wxid_test_mom", 1, t0, "wxid_test_mom", "text"),
		segRow("wxid_test_mom", 2, t0.Add(30*time.Minute), "wxid_test_mom", "text"),               // exactly 30:00: joins
		segRow("wxid_test_mom", 3, t0.Add(60*time.Minute+time.Second), "wxid_test_mom", "text"),   // 30:01: splits
		segRow("wxid_test_mom", 4, t0.Add(60*time.Minute+2*time.Second), "wxid_test_mom", "text"), // same second order kept
	}
	segs := CutSegments(rows, wechat.ChatPrivate, "", sh, nil)
	if len(segs) != 2 {
		t.Fatalf("segments = %v; want 2", segTexts(segs))
	}
	if segs[0].StartAt != t0.Unix() || segs[0].EndAt != t0.Add(30*time.Minute).Unix() ||
		segs[1].StartAt != t0.Add(60*time.Minute+time.Second).Unix() {
		t.Errorf("segment times = %+v", segs)
	}
	want := []string{`1-2 2025-04-03..2025-04-03 2 nil nil {}`, `3-4 2025-04-03..2025-04-03 2 nil nil {}`}
	if fmt.Sprint(segTexts(segs)) != fmt.Sprint(want) {
		t.Errorf("segments = %v, want %v", segTexts(segs), want)
	}
	if segs[0].ChatID != "wxid_test_mom" || segs[0].Kind != wechat.ChatPrivate {
		t.Errorf("chat and kind = %q %q", segs[0].ChatID, segs[0].Kind)
	}
}

func TestCutSegmentsCountsMineAndWhoSpokeFirst(t *testing.T) {
	sh := zoneForTest(t, "Asia/Shanghai")
	t0 := time.Date(2025, 4, 3, 9, 0, 0, 0, sh)
	rows := []wechat.MessageRow{
		segRow("wxid_test_mom", 1, t0, "wxid_test_mom", "text"),
		segRow("wxid_test_mom", 2, t0.Add(time.Minute), "wxid_test_me", "text"),
		segRow("wxid_test_mom", 3, t0.Add(2*time.Minute), "wxid_test_me", "text"),
		segRow("wxid_test_mom", 4, t0.Add(3*time.Hour), "wxid_test_me", "text"),
		segRow("wxid_test_mom", 5, t0.Add(3*time.Hour+time.Minute), "wxid_test_mom", "text"),
	}
	got := segTexts(CutSegments(rows, wechat.ChatPrivate, "wxid_test_me", sh, nil))
	want := []string{`1-3 2025-04-03..2025-04-03 3 2 false {}`, `4-5 2025-04-03..2025-04-03 2 1 true {}`}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("self known: %v, want %v", got, want)
	}
	got = segTexts(CutSegments(rows, wechat.ChatPrivate, "", sh, nil))
	want = []string{`1-3 2025-04-03..2025-04-03 3 nil nil {}`, `4-5 2025-04-03..2025-04-03 2 nil nil {}`}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("self unknown: %v, want %v", got, want)
	}
}

func TestCutSegmentsCountsKindsButNotTextOrALibraryImage(t *testing.T) {
	sh := zoneForTest(t, "Asia/Shanghai")
	t0 := time.Date(2025, 4, 3, 9, 0, 0, 0, sh)
	var rows []wechat.MessageRow
	for i, kind := range []string{"text", "system", "", "image", "image", "video", "voice", "emoji", "app",
		"call", "location", "card", "other"} {
		rows = append(rows, segRow("wxid_test_mom", int64(i+1), t0.Add(time.Duration(i)*time.Minute), "wxid_test_mom", kind))
	}
	library := func(localID int64) bool { return localID == 4 } // the first image is a library photo
	segs := CutSegments(rows, wechat.ChatPrivate, "", sh, library)
	if len(segs) != 1 || segs[0].Total != 13 {
		t.Fatalf("segments = %v; want one of 13 messages", segTexts(segs))
	}
	kinds, _ := json.Marshal(segs[0].Kinds)
	want := `{"app":1,"call":1,"card":1,"emoji":1,"image":1,"location":1,"other":1,"video":1,"voice":1}`
	if string(kinds) != want {
		t.Errorf("kinds = %s, want %s", kinds, want)
	}
}

func TestChatDaysOfCountsEachDayAndTheSegmentsTouchingIt(t *testing.T) {
	sh := zoneForTest(t, "Asia/Shanghai")
	night := time.Date(2025, 4, 3, 23, 50, 0, 0, sh)
	rows := []wechat.MessageRow{
		// A 4-message segment across midnight: counted on both days, not big.
		segRow("1001@chatroom", 1, night, "wxid_test_aunt", "text"),
		segRow("1001@chatroom", 2, night.Add(5*time.Minute), "wxid_test_me", "text"),
		segRow("1001@chatroom", 3, night.Add(20*time.Minute), "wxid_test_aunt", "text"),
		segRow("1001@chatroom", 4, night.Add(30*time.Minute), "wxid_test_aunt", "text"),
	}
	morning := time.Date(2025, 4, 4, 10, 0, 0, 0, sh)
	for i := int64(0); i < 5; i++ { // a 5-message segment: big
		rows = append(rows, segRow("1001@chatroom", 5+i, morning.Add(time.Duration(i)*time.Minute), "wxid_test_me", "text"))
	}
	segs := CutSegments(rows, wechat.ChatGroup, "wxid_test_me", sh, nil)
	if got := segTexts(segs); fmt.Sprint(got) != "[1-4 2025-04-03..2025-04-04 4 1 false {} 5-9 2025-04-04..2025-04-04 5 5 true {}]" {
		t.Fatalf("segments = %v", got)
	}
	days := ChatDaysOf(rows, segs, wechat.ChatGroup, "wxid_test_me", sh)
	text := func(days []ChatDay) string {
		var out []string
		for _, d := range days {
			mine := "nil"
			if d.Mine != nil {
				mine = fmt.Sprint(*d.Mine)
			}
			out = append(out, fmt.Sprintf("%s %s %s total %d mine %s %d-%d segs %d big %d",
				d.ChatID, d.Day, d.Kind, d.Total, mine, d.FirstAt, d.LastAt, d.Segments, d.BigSegments))
		}
		return fmt.Sprint(out)
	}
	want := fmt.Sprintf("[1001@chatroom 2025-04-03 group total 2 mine 1 %d-%d segs 1 big 0 1001@chatroom 2025-04-04 group total 7 mine 5 %d-%d segs 2 big 1]",
		night.Unix(), night.Add(5*time.Minute).Unix(), night.Add(20*time.Minute).Unix(), morning.Add(4*time.Minute).Unix())
	if got := text(days); got != want {
		t.Errorf("chat days = %s\nwant %s", got, want)
	}
	unknown := ChatDaysOf(rows, CutSegments(rows, wechat.ChatGroup, "", sh, nil), wechat.ChatGroup, "", sh)
	if len(unknown) != 2 || unknown[0].Mine != nil || unknown[1].Mine != nil {
		t.Errorf("self unknown: %s; want mine nil", text(unknown))
	}
}

func TestWindowWidensOverSegmentsAndWholeDays(t *testing.T) {
	sh := zoneForTest(t, "Asia/Shanghai")
	at := func(day string, hm string) int64 {
		tt, err := time.ParseInLocation("2006-01-02 15:04", day+" "+hm, sh)
		if err != nil {
			t.Fatal(err)
		}
		return tt.Unix()
	}
	start := func(day string) int64 { s, _ := DayStart(day, sh); return s }
	end := func(day string) int64 { e, _ := DayEnd(day, sh); return e }
	seg := func(from, to int64) Segment { return Segment{StartAt: from, EndAt: to} }

	cases := []struct {
		name         string
		segs         []Segment
		minAt, maxAt int64
		from, to     int64
	}{
		{"no segment: the change's days", nil, at("2025-04-03", "09:00"), at("2025-04-03", "09:00"),
			start("2025-04-03"), end("2025-04-03")},
		{"a message 25 minutes after a segment: that day", []Segment{seg(at("2025-04-03", "10:00"), at("2025-04-03", "10:10"))},
			at("2025-04-03", "10:35"), at("2025-04-03", "10:35"), start("2025-04-03"), end("2025-04-03")},
		{"an older batch ending 20 minutes before a segment across midnight: up to its end's day",
			[]Segment{seg(at("2025-04-03", "23:50"), at("2025-04-04", "00:20"))},
			at("2025-04-03", "22:40"), at("2025-04-03", "23:30"), start("2025-04-03"), end("2025-04-04")},
		{"30 minutes before the change is midnight inside a segment: back to its start's day",
			[]Segment{seg(at("2025-04-02", "23:50"), at("2025-04-03", "00:20"))},
			at("2025-04-03", "00:25"), at("2025-04-03", "00:25"), start("2025-04-02"), end("2025-04-03")},
		{"a change the same day as a segment running past midnight: up to that segment's end's day",
			[]Segment{seg(at("2025-04-03", "23:50"), at("2025-04-04", "00:20"))},
			at("2025-04-03", "12:00"), at("2025-04-03", "12:00"), start("2025-04-03"), end("2025-04-04")},
		{"a chain of segments across two midnights",
			[]Segment{seg(at("2025-04-01", "23:40"), at("2025-04-02", "00:05")), seg(at("2025-04-02", "23:50"), at("2025-04-03", "00:10"))},
			at("2025-04-03", "12:00"), at("2025-04-03", "12:00"), start("2025-04-01"), end("2025-04-03")},
		{"a segment starting exactly at midnight does not pull in the day before",
			[]Segment{seg(at("2025-04-03", "00:00"), at("2025-04-03", "00:10"))},
			at("2025-04-03", "12:00"), at("2025-04-03", "12:00"), start("2025-04-03"), end("2025-04-03")},
	}
	for _, c := range cases {
		from, to := Window(c.segs, c.minAt, c.maxAt, sh)
		if from != c.from || to != c.to {
			t.Errorf("%s: Window = %s..%s, want %s..%s", c.name,
				time.Unix(from, 0).In(sh), time.Unix(to, 0).In(sh), time.Unix(c.from, 0).In(sh), time.Unix(c.to, 0).In(sh))
		}
	}
}
