package timeline

import (
	"bytes"
	"errors"
	"log"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

func TestOverviewPicksTheGranularityBySpan(t *testing.T) {
	for _, c := range []struct {
		days int
		want string
	}{{92, GranWeek}, {93, GranMonth}, {1096, GranMonth}, {1097, GranYear}} {
		to := AddDays("2020-01-01", c.days-1)
		if got := autoGranularity("2020-01-01", to); got != c.want {
			t.Errorf("%d days: %s, want %s", c.days, got, c.want)
		}
	}
	q := newQuerySeed(t)
	res, err := q.svc.Overview(OverviewQuery{Request: qsAll, From: "2026-07-10", To: "2026-10-09"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Granularity != GranWeek || len(res.Buckets) != 14 {
		t.Errorf("92 days: %s with %d buckets, want week with 14", res.Granularity, len(res.Buckets))
	}
}

func TestBucketSpansAreClippedAndWeeksStartOnMonday(t *testing.T) {
	for _, c := range []struct {
		gran, from, to string
		want           []daySpan
	}{
		// 2026-09-14 and 2026-09-07 are Mondays.
		{GranWeek, "2026-09-02", "2026-09-16", []daySpan{{"2026-09-14", "2026-09-16"}, {"2026-09-07", "2026-09-13"}, {"2026-09-02", "2026-09-06"}}},
		{GranMonth, "2025-02-15", "2025-04-10", []daySpan{{"2025-04-01", "2025-04-10"}, {"2025-03-01", "2025-03-31"}, {"2025-02-15", "2025-02-28"}}},
		{GranYear, "2023-06-01", "2025-02-01", []daySpan{{"2025-01-01", "2025-02-01"}, {"2024-01-01", "2024-12-31"}, {"2023-06-01", "2023-12-31"}}},
	} {
		if got := bucketSpans(c.gran, c.from, c.to); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %s～%s = %v, want %v", c.gran, c.from, c.to, got, c.want)
		}
	}
}

// overviewSeed: March and April 2025 with photos, places, people, chats,
// two trips (one reaching back into March) and undated images.
func overviewSeed(t *testing.T) *querySeed {
	q := newQuerySeed(t)
	q.family()
	q.place("31.230,121.470", library.Place{Country: "中国", Province: "上海市", City: "上海市"})
	q.place("34.995,135.785", library.Place{Country: "日本", Province: "京都府", City: "京都市"})
	q.day("2025-03-30", qsDay{photos: 4, gps: 4, trip: "t:2025-03-30"})
	q.day("2025-03-31", qsDay{photos: 2, trip: "t:2025-03-30"})
	q.day("2025-04-01", qsDay{photos: 10, shots: 8, gps: 5, wx: 100, private: 60, group: 40, mine: qsInt(30), trip: "t:2025-04-01"})
	q.day("2025-04-02", qsDay{photos: 20, shots: 15, gps: 12, wx: 50, private: 50, mine: qsInt(10), trip: "t:2025-04-01"})
	q.day("2025-04-03", qsDay{transcripts: 2, recordings: 1})
	q.day("2025-04-18", qsDay{wx: 300, private: 100, group: 200, mine: qsInt(50)})
	q.moment("m:a", "2025-03-31", "2025-04-01") // starts in March
	q.moment("m:b", "2025-04-01", "2025-04-02")
	q.moment("m:c", "2025-04-02", "2025-04-02")
	q.spot("2025-04-01", "31.230,121.470", 5)
	q.spot("2025-04-02", "31.230,121.470", 3)
	q.spot("2025-04-02", "34.995,135.785", 9)
	q.spot("2025-04-02", "40.000,116.300", 2) // no name yet
	q.spot("2025-03-30", "34.995,135.785", 4)
	q.dayPerson("2025-04-01", qsMom, 3)
	q.dayPerson("2025-04-02", qsMomA, 1) // a merged member reads as 妈妈
	q.dayPerson("2025-04-01", qsWife, 2)
	q.dayPerson("2025-04-01", qsMe, 5)
	q.dayPerson("2025-04-02", qsHidden, 1)
	q.chatDay("wxid_test_mom", "2025-04-01", wechat.ChatPrivate, 60, qsInt(20))
	q.chatDay("1001@chatroom", "2025-04-01", wechat.ChatGroup, 40, qsInt(10))
	q.chatDay("wxid_test_mom", "2025-04-02", wechat.ChatPrivate, 50, qsInt(10))
	q.chatDay("wxid_test_wife", "2025-04-18", wechat.ChatPrivate, 100, qsInt(30))
	q.chatDay("1001@chatroom", "2025-04-18", wechat.ChatGroup, 200, qsInt(20))
	q.trip("2025-03-30", "2025-04-01", 3, 0, 14, 1500)
	q.trip("2025-04-01", "2025-04-02", 2, 0, 23, 1400)
	q.undated("2025-04", "wxid_test_mom", 20)
	q.undated("2025-04", "1001@chatroom", 17)
	q.undated("2025-11", "1001@chatroom", 5)
	if err := q.wc.UpsertChats([]wechat.Chat{{ID: "1001@chatroom", DisplayName: "测试家族群", LastAt: time.Unix(1, 0)}}); err != nil {
		t.Fatal(err)
	}
	if err := q.wc.UpsertContacts([]wechat.Contact{{WxID: "wxid_test_mom", Remark: "测试妈妈备注"}}); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestOverviewSumsEachBucket(t *testing.T) {
	q := overviewSeed(t)
	res, err := q.svc.Overview(OverviewQuery{Request: qsAll, From: "2025-03-01", To: "2025-04-30", Granularity: GranMonth})
	if err != nil {
		t.Fatal(err)
	}
	if res.Granularity != GranMonth || len(res.Buckets) != 2 || res.Remaining != 0 || res.Status.State != StateReady {
		t.Fatalf("result = %s, %d buckets, %d remaining, state %q", res.Granularity, len(res.Buckets), res.Remaining, res.Status.State)
	}
	if res.Coverage.From != "2025-03-01" || res.Coverage.To != "2025-04-30" || res.Coverage.Photo.Days != 4 {
		t.Errorf("coverage = %+v", res.Coverage)
	}
	apr, mar := res.Buckets[0], res.Buckets[1]
	momChat, groupChat, wifeChat := qsInt(30), qsInt(30), qsInt(30)
	tripB := Trip{TripRef: TripRef{Start: "2025-04-01", End: "2025-04-02", Place: "日本·京都市、上海市", Abroad: true},
		Days: 2, Photos: 23, MaxKm: 1400, CityTotal: 2,
		Companions: []NameCount{{"妈妈", 2}, {"测试老婆", 1}}}
	tripA := Trip{TripRef: TripRef{Start: "2025-03-30", End: "2025-04-01", Place: "上海市、日本·京都市", Abroad: true},
		Days: 3, Photos: 14, MaxKm: 1500, CityTotal: 2,
		Companions: []NameCount{{"妈妈", 1}, {"测试老婆", 1}}}
	wantApr := Bucket{Start: "2025-04-01", End: "2025-04-30",
		PhotoShots: 23, Moments: 2, PhotoDays: 2,
		Wx:          WxCounts{Total: 450, Private: 210, Group: 240, PrivateChats: 2, GroupChats: 1, Mine: qsInt(90)},
		Transcripts: 2, Recordings: 1,
		Places: []NameCount{{"上海市", 2}, {"日本·京都府·京都市", 1}},
		People: []NameCount{{"妈妈", 2}, {"测试老婆", 1}},
		TopChats: []ChatCount{
			{ChatID: "1001@chatroom", Name: "测试家族群", Kind: wechat.ChatGroup, Total: 240, Mine: groupChat},
			{ChatID: "wxid_test_mom", Name: "测试妈妈备注", Kind: wechat.ChatPrivate, Total: 110, Mine: momChat},
			{ChatID: "wxid_test_wife", Name: "wxid_test_wife", Kind: wechat.ChatPrivate, Total: 100, Mine: wifeChat},
		},
		Trips:        []Trip{tripB, tripA},
		TopPhotoDays: []DayCount{{"2025-04-02", 15}, {"2025-04-01", 8}},
		TopWxDays:    []DayCount{{"2025-04-18", 300}, {"2025-04-01", 100}},
		Undated:      37,
		UndatedTop:   []ChatCount{{ChatID: "wxid_test_mom", Name: "测试妈妈备注", Kind: wechat.ChatPrivate, Total: 20}},
	}
	if !reflect.DeepEqual(apr, wantApr) {
		t.Errorf("April =\n%+v\nwant\n%+v", apr, wantApr)
	}
	wantMar := Bucket{Start: "2025-03-01", End: "2025-03-31", PhotoShots: 6, Moments: 1, PhotoDays: 2,
		Wx:           WxCounts{Mine: qsInt(0)},
		Places:       []NameCount{{"日本·京都府·京都市", 1}},
		Trips:        []Trip{tripA},
		TopPhotoDays: []DayCount{{"2025-03-30", 4}, {"2025-03-31", 2}},
	}
	if !reflect.DeepEqual(mar, wantMar) {
		t.Errorf("March =\n%+v\nwant\n%+v", mar, wantMar)
	}

	detail, _ := q.svc.Overview(OverviewQuery{Request: qsAll, From: "2025-04-01", To: "2025-04-30", Granularity: GranMonth, Detail: true})
	if b := detail.Buckets[0]; len(b.UndatedTop) != 2 || len(b.TopChats) != 3 || len(b.TopPhotoDays) != 2 {
		t.Errorf("detail: %d undated chats, %d chats, %d photo days", len(b.UndatedTop), len(b.TopChats), len(b.TopPhotoDays))
	}
}

func TestOverviewUndatedImagesPerYear(t *testing.T) {
	q := overviewSeed(t)
	res, _ := q.svc.Overview(OverviewQuery{Request: qsAll, From: "2025-01-01", To: "2025-12-31", Granularity: GranYear})
	b := res.Buckets[0]
	if b.Undated != 42 || len(b.UndatedTop) != 1 || b.UndatedTop[0].ChatID != "1001@chatroom" || b.UndatedTop[0].Total != 22 ||
		b.UndatedTop[0].Kind != wechat.ChatGroup {
		t.Errorf("2025: undated %d, top %+v", b.Undated, b.UndatedTop)
	}
	week, _ := q.svc.Overview(OverviewQuery{Request: qsAll, From: "2025-03-31", To: "2025-04-06", Granularity: GranWeek})
	if w := week.Buckets[0]; w.Undated != 0 || w.UndatedTop != nil {
		t.Errorf("a week bucket counts undated images: %+v", w)
	}
}

func TestOverviewMineUnknown(t *testing.T) {
	q := overviewSeed(t)
	q.day("2025-04-20", qsDay{wx: 7, private: 7}) // wx_mine NULL: self wxid unknown that day
	q.chatDay("wxid_test_wife", "2025-04-20", wechat.ChatPrivate, 7, nil)
	res, _ := q.svc.Overview(OverviewQuery{Request: qsAll, From: "2025-04-01", To: "2025-04-30", Granularity: GranMonth})
	b := res.Buckets[0]
	if b.Wx.Mine != nil || b.Wx.Total != 457 {
		t.Errorf("Wx = %+v, want Mine nil", b.Wx)
	}
	for _, c := range b.TopChats {
		if c.ChatID == "wxid_test_wife" && c.Mine != nil {
			t.Errorf("wife chat Mine = %d, want nil", *c.Mine)
		}
	}
}

func TestOverviewMarksUnbuiltBuckets(t *testing.T) {
	q := overviewSeed(t)
	q.meta(MetaState, StateBuilding)
	q.meta(MetaWechatDoneFrom, "2025-04")
	res, _ := q.svc.Overview(OverviewQuery{Request: qsAll, From: "2025-03-01", To: "2025-04-30", Granularity: GranMonth})
	if res.Buckets[0].Wx.Unbuilt || !res.Buckets[1].Wx.Unbuilt || res.Status.State != StateBuilding || res.Status.DoneFrom != "2025-04" {
		t.Errorf("April unbuilt %v, March unbuilt %v, status %+v", res.Buckets[0].Wx.Unbuilt, res.Buckets[1].Wx.Unbuilt, res.Status)
	}
}

func TestOverviewPagesWithAfter(t *testing.T) {
	q := newQuerySeed(t)
	// 2025-01-06 is a Monday: 40 whole weeks.
	res, err := q.svc.Overview(OverviewQuery{Request: qsAll, From: "2025-01-06", To: "2025-10-12", Granularity: GranWeek})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Buckets) != 36 || res.Remaining != 4 || res.Buckets[0].Start != "2025-10-06" || res.Buckets[35].Start != "2025-02-03" {
		t.Fatalf("page 1: %d buckets, %d remaining, %s…%s", len(res.Buckets), res.Remaining, res.Buckets[0].Start, res.Buckets[len(res.Buckets)-1].Start)
	}
	next, _ := q.svc.Overview(OverviewQuery{Request: qsAll, From: "2025-01-06", To: "2025-10-12", Granularity: GranWeek, After: "2025-02-03"})
	if len(next.Buckets) != 4 || next.Remaining != 0 || next.Buckets[0].Start != "2025-01-27" || next.Buckets[3].Start != "2025-01-06" {
		t.Errorf("page 2: %d buckets, %d remaining", len(next.Buckets), next.Remaining)
	}
}

func TestOverviewFollowsPermissions(t *testing.T) {
	q := overviewSeed(t)
	media, _ := q.svc.Overview(OverviewQuery{Request: qsReq(true, false, false, false), From: "2025-04-01", To: "2025-04-30", Granularity: GranMonth})
	b := media.Buckets[0]
	if b.PhotoShots != 23 || len(b.Places) != 2 || len(b.Trips) != 2 || b.Transcripts != 2 {
		t.Errorf("media-only lost its photos: %+v", b)
	}
	if b.Wx != (WxCounts{}) || b.TopChats != nil || b.TopWxDays != nil || b.Undated != 0 || b.People != nil {
		t.Errorf("media-only sees WeChat or people: %+v", b)
	}
	for _, tr := range b.Trips {
		if tr.Companions != nil {
			t.Errorf("media-only trip names companions: %+v", tr.Companions)
		}
	}
	wx, _ := q.svc.Overview(OverviewQuery{Request: qsReq(false, true, true, false), From: "2025-04-01", To: "2025-04-30", Granularity: GranMonth})
	b = wx.Buckets[0]
	if b.PhotoShots != 0 || b.Moments != 0 || b.Places != nil || b.Trips != nil || b.People != nil || b.TopPhotoDays != nil || b.Transcripts != 0 {
		t.Errorf("wechat-only sees photos: %+v", b)
	}
	if b.Wx.Total != 450 || len(b.TopChats) != 3 || b.Undated != 37 {
		t.Errorf("wechat-only lost its WeChat: %+v", b)
	}
	other := qsAll
	other.Owner = "u2"
	if _, err := q.svc.Overview(OverviewQuery{Request: other}); !errors.Is(err, ErrOtherAccount) {
		t.Errorf("another account: %v", err)
	}
}

// Contract §6.7.9: a query never reads a source its Request lacks. With
// WeChat's tables and days columns gone, media-only queries still answer;
// with the photo side's gone, WeChat-only ones still do.
func TestQueriesReadOnlyThePermittedSources(t *testing.T) {
	q := overviewSeed(t)
	q.exec(`DROP TABLE chat_days`)
	q.exec(`DROP TABLE undated_media`)
	for _, c := range []string{"wx_total", "wx_mine", "wx_private", "wx_private_mine", "wx_group", "wx_group_mine",
		"wx_private_chats", "wx_group_chats"} {
		q.exec(`ALTER TABLE days DROP COLUMN ` + c)
	}
	media := qsReq(true, false, true, false)
	if _, err := q.svc.Overview(OverviewQuery{Request: media, Granularity: GranMonth, Detail: true}); err != nil {
		t.Errorf("media-only overview read WeChat: %v", err)
	}
	if _, err := q.svc.Trips(TripQuery{Request: media, PersonID: qsMom, Detail: true}); err != nil {
		t.Errorf("media-only trips read WeChat: %v", err)
	}

	w := overviewSeed(t)
	for _, table := range []string{"day_spots", "moments", "day_people"} {
		w.exec(`DROP TABLE ` + table)
	}
	for _, c := range []string{"photo_items", "photo_shots", "videos", "moments", "gps_items", "transcripts", "recordings",
		"events", "events_at"} {
		w.exec(`ALTER TABLE days DROP COLUMN ` + c)
	}
	wx := qsReq(false, true, false, false)
	if _, err := w.svc.Overview(OverviewQuery{Request: wx, Granularity: GranMonth, Detail: true}); err != nil {
		t.Errorf("WeChat-only overview read the photo side: %v", err)
	}
	if _, err := w.svc.Coverage(wx, "2025-04-01", "2025-04-30", false); err != nil {
		t.Errorf("WeChat-only coverage read the photo side: %v", err)
	}
	// People without Media: day_people is photo-side (P12), so only the
	// sources row's state and note are read, and the day counts stay zero.
	wxPeople := qsReq(false, true, true, false)
	if _, err := w.svc.Overview(OverviewQuery{Request: wxPeople, Granularity: GranMonth, Detail: true}); err != nil {
		t.Errorf("WeChat+people overview read the photo side: %v", err)
	}
	ci, err := w.svc.Coverage(wxPeople, "2025-04-01", "2025-04-30", false)
	if err != nil {
		t.Errorf("WeChat+people coverage read the photo side: %v", err)
	}
	if ci.People.Days != 0 || ci.People.TotalDays != 0 {
		t.Errorf("WeChat+people coverage counts people days: %+v", ci.People)
	}
}

// Contract §0 privacy: the one log line the queries write (a failed place
// read) carries no name, wxid, chat id, place or keyword.
func TestQueriesLogNoNames(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	q := newQuerySeed(t)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	q.people(at, personal.PeopleChange{Upsert: []personal.Person{{ID: qsMom, Name: "测试妈妈", Aliases: []string{"标记关键词"}}}})
	q.people(at.Add(time.Hour), personal.PeopleChange{Kind: "link", Summary: "测试",
		Link: []personal.PersonLink{{PersonID: qsMom, Kind: personal.LinkWechat, Ref: "wxid_test_marker"}}})
	if err := q.wc.UpsertChats([]wechat.Chat{{ID: "marker@chatroom", DisplayName: "测试妈妈的群", LastAt: time.Unix(1, 0)}}); err != nil {
		t.Fatal(err)
	}
	if err := q.wc.UpsertContacts([]wechat.Contact{{WxID: "wxid_test_marker", Remark: "测试妈妈"}}); err != nil {
		t.Fatal(err)
	}
	q.place("31.230,121.470", library.Place{Country: "中国", Province: "标记关键词", City: "测试妈妈"})
	q.places.err = errors.New("library index locked")
	q.day("2025-04-01", qsDay{photos: 2, gps: 2, wx: 3, private: 2, group: 1, mine: qsInt(1), trip: "t:2025-04-01"})
	q.spot("2025-04-01", "31.230,121.470", 2)
	q.dayPerson("2025-04-01", qsMom, 2)
	q.chatDay("wxid_test_marker", "2025-04-01", wechat.ChatPrivate, 2, qsInt(1))
	q.chatDay("marker@chatroom", "2025-04-01", wechat.ChatGroup, 1, qsInt(0))
	q.undated("2025-04", "marker@chatroom", 3)
	q.trip("2025-04-01", "2025-04-02", 2, 0, 2, 60)
	if _, err := q.svc.Overview(OverviewQuery{Request: qsAll, From: "2025-04-01", To: "2025-04-30", Granularity: GranMonth, Detail: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.svc.Trips(TripQuery{Request: qsAll, PersonID: qsMom, City: "标记关键词", Detail: true}); err != nil {
		t.Fatal(err)
	}
	logged := buf.String()
	if !strings.Contains(logged, "timeline: places: library index locked") {
		t.Fatalf("log = %q, want the failed place read", logged)
	}
	for _, marker := range []string{"测试妈妈", "wxid_test_marker", "marker@chatroom", "标记关键词"} {
		if strings.Contains(logged, marker) {
			t.Errorf("the log holds %q:\n%s", marker, logged)
		}
	}
}
