package timeline

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// The Days and Day world, written row by row (contract §5.1) over Task 6's
// querySeed: owner u1, today 2026-10-09, home Asia/Shanghai (country 中国),
// the Mac on New York time, and q.family()'s people (妈妈 with merged
// members and the wxids wxid_test_mom and wxid_test_mom2, 测试老婆, 女儿,
// 我, a hidden person). All times are Shanghai wall times.
//
//	09-20  上海·人民广场: moment 10:00–10:30 (4 items, 3 shots; 女儿, 我)
//	09-27  trip day 1 at 杭州·西湖区 (away): moments 09:03–09:30 (测试老婆, 妈妈 as a
//	       merged member) and 22:30–09-28 01:10 (the hidden person, 妈妈); chats
//	       测试妈妈微信 08:12–08:40 (6, a library photo at 08:20), 测试妈妈小号
//	       23:40–00:20 (5, into 09-28), 测试家族群 23:50 (and 00:10 on 09-28)
//	09-28  trip day 2: a video at 10:21 (transcribed), recording r-1 at 21:30, an
//	       all-day event and 测试评审 14:00–15:00 (Asia/Tokyo); chats 测试零星
//	       10:00–10:05 (2, 你发 unknown) and the hidden person's wxid 13:00–13:20 (5)
//	       and 18:00–18:05 (2)
//	10-02  测试妈妈微信 09:00 (1); 文件传输助手 21:00–21:10 (5, all mine) and
//	       23:00 (1, mine)
//	10-05  测试跨夜 23:30–10-06 00:30 (an event only)
const (
	dqHome = "31.230,121.474"
	dqLake = "30.259,120.130"
)

// dqAt is a Shanghai wall time "2006-01-02 15:04" in unix seconds.
func dqAt(t *testing.T, s string) int64 {
	t.Helper()
	sh, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", s, sh)
	if err != nil {
		t.Fatal(err)
	}
	return at.Unix()
}

// dqDay is one days row (§5.1); a nil away or mine is NULL.
type dqDay struct {
	items, shots, moments, gps      int
	away                            *int
	trip                            string
	wx, private, group              int
	mine                            *int
	privateChats, groupChats        int
	transcripts, recordings, events int
}

func dqWriteDay(q *querySeed, day string, r dqDay) {
	q.t.Helper()
	var trip any
	if r.trip != "" {
		trip = r.trip
	}
	q.exec(`INSERT INTO days (day, photo_items, photo_shots, moments, gps_items, away, trip_id, wx_total, wx_private,
		wx_group, wx_mine, wx_private_chats, wx_group_chats, transcripts, recordings, events, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1)`, day, r.items, r.shots, r.moments, r.gps, r.away, trip, r.wx,
		r.private, r.group, r.mine, r.privateChats, r.groupChats, r.transcripts, r.recordings, r.events)
}

func dqChatDay(q *querySeed, chat, day, kind string, total int, mine *int, first, last int64, segments, big int) {
	q.t.Helper()
	q.exec(`INSERT INTO chat_days (chat_id, day, kind, total, mine, first_at, last_at, segments, big_segments)
		VALUES (?,?,?,?,?,?,?,?,?)`, chat, day, kind, total, mine, first, last, segments, big)
}

func dqSegment(q *querySeed, chat string, firstID, lastID int64, day, endDay string, start, end int64, kind string,
	total int, mine, firstMine *int, kinds string) {
	q.t.Helper()
	q.exec(`INSERT INTO segments (chat_id, start_local_id, end_local_id, day, end_day, start_at, end_at, kind, total,
		mine, first_mine, kinds) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		chat, firstID, lastID, day, endDay, start, end, kind, total, mine, firstMine, kinds)
}

func dqMoment(q *querySeed, id, day, endDay string, start, end int64, items, shots, videos int, cover, key string) {
	q.t.Helper()
	q.exec(`INSERT INTO moments (moment_id, day, end_day, start_at, end_at, items, shots, videos, cover_id, place_key)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, id, day, endDay, start, end, items, shots, videos, cover, key)
}

// dqSeed writes the world drawn above.
func dqSeed(t *testing.T) *querySeed {
	t.Helper()
	q := newQuerySeed(t)
	q.family()
	q.people(time.Date(2026, 1, 1, 4, 0, 0, 0, time.UTC), personal.PeopleChange{Kind: "link", Summary: "测试",
		Link: []personal.PersonLink{{PersonID: qsHidden, Kind: personal.LinkWechat, Ref: "wxid_test_hidden"}}})
	q.place(dqHome, library.Place{Country: "中国", Province: "上海市", City: "上海市", District: "黄浦区", Name: "人民广场"})
	q.place(dqLake, library.Place{Country: "中国", Province: "浙江省", City: "杭州市", District: "西湖区", Name: "北山街",
		POI: "断桥残雪、West Lake"})
	q.source(SourcePhoto, SourceOK, dqAt(t, "2026-10-08 12:00"), "")
	q.source(SourceWechat, SourceOK, dqAt(t, "2026-10-09 09:00"), "")
	q.source(SourceTranscript, SourceOK, 0, "")
	q.source(SourceRecording, SourceOK, 0, "")
	q.source(SourceCalendar, SourceOK, dqAt(t, "2026-10-08 12:00"), "")
	q.source(SourcePeople, SourceOK, 0, "")

	zero, one := qsInt(0), qsInt(1)
	dqWriteDay(q, "2026-09-20", dqDay{items: 4, shots: 3, moments: 1, gps: 4, away: zero})
	dqWriteDay(q, "2026-09-27", dqDay{items: 3, shots: 3, moments: 2, gps: 3, away: one, trip: "t:2026-09-27",
		wx: 9, private: 8, group: 1, mine: qsInt(4), privateChats: 2, groupChats: 1})
	dqWriteDay(q, "2026-09-28", dqDay{items: 2, shots: 2, moments: 2, gps: 2, away: one, trip: "t:2026-09-27",
		wx: 13, private: 12, group: 1, privateChats: 3, groupChats: 1, transcripts: 2, recordings: 1, events: 2})
	dqWriteDay(q, "2026-10-02", dqDay{wx: 7, private: 7, mine: qsInt(6), privateChats: 2})
	dqWriteDay(q, "2026-10-05", dqDay{events: 1})
	q.trip("2026-09-27", "2026-09-28", 2, 0, 5, 165.0)
	q.spot("2026-09-20", dqHome, 3)
	q.spot("2026-09-27", dqLake, 3)
	q.spot("2026-09-28", dqLake, 2)
	q.dayPerson("2026-09-20", qsDaughter, 2)
	q.dayPerson("2026-09-20", qsMe, 1)
	q.dayPerson("2026-09-27", qsWife, 2)
	q.dayPerson("2026-09-27", qsMomA, 1)
	q.dayPerson("2026-09-27", qsHidden, 1)
	q.dayPerson("2026-09-28", qsMom, 1)

	dqMoment(q, "m:p-home-1", "2026-09-20", "2026-09-20", dqAt(t, "2026-09-20 10:00"), dqAt(t, "2026-09-20 10:30"), 4, 3, 0, "p-home-1", dqHome)
	dqMoment(q, "m:p-lake-1", "2026-09-27", "2026-09-27", dqAt(t, "2026-09-27 09:03"), dqAt(t, "2026-09-27 09:30"), 2, 2, 0, "p-lake-1", dqLake)
	dqMoment(q, "m:p-lake-3", "2026-09-27", "2026-09-28", dqAt(t, "2026-09-27 22:30"), dqAt(t, "2026-09-28 01:10"), 2, 2, 0, "p-lake-3", dqLake)
	dqMoment(q, "m:v-lake-5", "2026-09-28", "2026-09-28", dqAt(t, "2026-09-28 10:21"), dqAt(t, "2026-09-28 10:21"), 1, 1, 1, "v-lake-5", dqLake)
	for _, r := range []struct {
		moment, photo string
		at            int64
	}{
		{"m:p-home-1", "p-home-1", dqAt(t, "2026-09-20 10:00")}, {"m:p-home-1", "p-home-2", dqAt(t, "2026-09-20 10:10")},
		{"m:p-home-1", "p-home-3", dqAt(t, "2026-09-20 10:10")}, {"m:p-home-1", "p-home-4", dqAt(t, "2026-09-20 10:30")},
		{"m:p-lake-1", "p-lake-1", dqAt(t, "2026-09-27 09:03")}, {"m:p-lake-1", "p-lake-2", dqAt(t, "2026-09-27 09:30")},
		{"m:p-lake-3", "p-lake-3", dqAt(t, "2026-09-27 22:30")}, {"m:p-lake-3", "p-lake-4", dqAt(t, "2026-09-28 01:10")},
		{"m:v-lake-5", "v-lake-5", dqAt(t, "2026-09-28 10:21")},
	} {
		q.exec(`INSERT INTO moment_photos (moment_id, photo_id, at) VALUES (?, ?, ?)`, r.moment, r.photo, r.at)
	}
	for _, r := range []struct {
		moment, person string
		photos         int
	}{
		{"m:p-home-1", qsDaughter, 2}, {"m:p-home-1", qsMe, 1},
		{"m:p-lake-1", qsWife, 2}, {"m:p-lake-1", qsMomA, 1},
		{"m:p-lake-3", qsHidden, 1}, {"m:p-lake-3", qsMom, 1},
	} {
		q.exec(`INSERT INTO moment_people (moment_id, person_id, photos) VALUES (?, ?, ?)`, r.moment, r.person, r.photos)
	}
	q.exec(`INSERT INTO transcript_items (kind, media_id, day, at, duration_ms, status, chars) VALUES
		('video', 'v-lake-5', '2026-09-28', ?, 35000, 'done', 120), ('recording', 'r-1', '2026-09-28', ?, 19000, 'done', 42)`,
		dqAt(t, "2026-09-28 10:21"), dqAt(t, "2026-09-28 21:30"))

	dqChatDay(q, "wxid_test_mom", "2026-09-27", wechat.ChatPrivate, 6, qsInt(2), dqAt(t, "2026-09-27 08:12"), dqAt(t, "2026-09-27 08:40"), 1, 1)
	dqChatDay(q, "wxid_test_mom2", "2026-09-27", wechat.ChatPrivate, 2, one, dqAt(t, "2026-09-27 23:40"), dqAt(t, "2026-09-27 23:50"), 1, 1)
	dqChatDay(q, "1001@chatroom", "2026-09-27", wechat.ChatGroup, 1, one, dqAt(t, "2026-09-27 23:50"), dqAt(t, "2026-09-27 23:50"), 1, 0)
	dqChatDay(q, "wxid_test_mom2", "2026-09-28", wechat.ChatPrivate, 3, one, dqAt(t, "2026-09-28 00:00"), dqAt(t, "2026-09-28 00:20"), 1, 1)
	dqChatDay(q, "1001@chatroom", "2026-09-28", wechat.ChatGroup, 1, zero, dqAt(t, "2026-09-28 00:10"), dqAt(t, "2026-09-28 00:10"), 1, 0)
	dqChatDay(q, "wxid_test_small", "2026-09-28", wechat.ChatPrivate, 2, nil, dqAt(t, "2026-09-28 10:00"), dqAt(t, "2026-09-28 10:05"), 1, 0)
	dqChatDay(q, "wxid_test_hidden", "2026-09-28", wechat.ChatPrivate, 7, zero, dqAt(t, "2026-09-28 13:00"), dqAt(t, "2026-09-28 18:05"), 2, 1)
	dqChatDay(q, "wxid_test_mom", "2026-10-02", wechat.ChatPrivate, 1, zero, dqAt(t, "2026-10-02 09:00"), dqAt(t, "2026-10-02 09:00"), 1, 0)
	dqChatDay(q, wechat.FileHelper, "2026-10-02", wechat.ChatSelf, 6, qsInt(6), dqAt(t, "2026-10-02 21:00"), dqAt(t, "2026-10-02 23:00"), 2, 1)
	dqSegment(q, "wxid_test_mom", 1, 6, "2026-09-27", "2026-09-27", dqAt(t, "2026-09-27 08:12"), dqAt(t, "2026-09-27 08:40"),
		wechat.ChatPrivate, 6, qsInt(2), zero, `{"image":1,"voice":1}`)
	dqSegment(q, "wxid_test_mom2", 1, 5, "2026-09-27", "2026-09-28", dqAt(t, "2026-09-27 23:40"), dqAt(t, "2026-09-28 00:20"),
		wechat.ChatPrivate, 5, qsInt(2), one, `{"call":1}`)
	dqSegment(q, "1001@chatroom", 1, 2, "2026-09-27", "2026-09-28", dqAt(t, "2026-09-27 23:50"), dqAt(t, "2026-09-28 00:10"),
		wechat.ChatGroup, 2, one, one, `{}`)
	dqSegment(q, "wxid_test_small", 1, 2, "2026-09-28", "2026-09-28", dqAt(t, "2026-09-28 10:00"), dqAt(t, "2026-09-28 10:05"),
		wechat.ChatPrivate, 2, nil, nil, `{}`)
	dqSegment(q, "wxid_test_hidden", 1, 5, "2026-09-28", "2026-09-28", dqAt(t, "2026-09-28 13:00"), dqAt(t, "2026-09-28 13:20"),
		wechat.ChatPrivate, 5, zero, zero, `{}`)
	dqSegment(q, "wxid_test_hidden", 6, 7, "2026-09-28", "2026-09-28", dqAt(t, "2026-09-28 18:00"), dqAt(t, "2026-09-28 18:05"),
		wechat.ChatPrivate, 2, zero, zero, `{}`)
	dqSegment(q, "wxid_test_mom", 7, 7, "2026-10-02", "2026-10-02", dqAt(t, "2026-10-02 09:00"), dqAt(t, "2026-10-02 09:00"),
		wechat.ChatPrivate, 1, zero, zero, `{}`)
	dqSegment(q, wechat.FileHelper, 1, 5, "2026-10-02", "2026-10-02", dqAt(t, "2026-10-02 21:00"), dqAt(t, "2026-10-02 21:10"),
		wechat.ChatSelf, 5, qsInt(5), one, `{}`)
	dqSegment(q, wechat.FileHelper, 6, 6, "2026-10-02", "2026-10-02", dqAt(t, "2026-10-02 23:00"), dqAt(t, "2026-10-02 23:00"),
		wechat.ChatSelf, 1, one, one, `{}`)
	// p-lake-1 went out twice in the 08:12 segment; p-old belongs to no segment.
	q.exec(`INSERT INTO photo_wechat (photo_id, chat_id, local_id, sent_at) VALUES ('p-lake-1', 'wxid_test_mom', 3, ?),
		('p-lake-1', 'wxid_test_mom', 4, ?), ('p-old', 'wxid_test_mom', 0, ?)`,
		dqAt(t, "2026-09-27 08:20"), dqAt(t, "2026-09-27 08:30"), dqAt(t, "2026-09-01 10:00"))

	if err := q.wc.UpsertChats([]wechat.Chat{{ID: "wxid_test_mom", DisplayName: "测试妈妈微信"},
		{ID: "1001@chatroom", DisplayName: "测试家族群"}}); err != nil {
		t.Fatal(err)
	}
	if err := q.wc.UpsertContacts([]wechat.Contact{{WxID: "wxid_test_mom2", Nick: "测试妈妈小号"},
		{WxID: "wxid_test_small", Nick: "测试零星"}, {WxID: "wxid_test_hidden", Remark: "测试隐藏备注"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.users.SaveEvents(qsOwner, "dev-1", []personal.EventItem{
		{Key: "e-all", FP: "f1", Title: "测试调休", AllDay: true, StartDate: "2026-09-28", EndDate: "2026-09-28"},
		{Key: "e-review", FP: "f2", Title: "测试评审", Start: "2026-09-28T06:00:00Z", End: "2026-09-28T07:00:00Z",
			TimeZone: "Asia/Tokyo", Location: "测试会议室"},
		{Key: "e-late", FP: "f3", Title: "测试跨夜", Start: "2026-10-05T15:30:00Z", End: "2026-10-05T16:30:00Z",
			TimeZone: "Asia/Shanghai"},
	}, q.now); err != nil {
		t.Fatal(err)
	}
	return q
}

// dqAll may read every source; dqMedia, dqWechat only one.
var (
	dqAll    = qsReq(true, true, true, true)
	dqMedia  = qsReq(true, false, false, false)
	dqWechat = qsReq(false, true, false, false)
)

func dqDays(rows []DayRow) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Day)
	}
	return out
}

func dqDaysOf(t *testing.T, q *querySeed, dq DaysQuery) DaysResult {
	t.Helper()
	res, err := q.svc.Days(dq)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestDaysListsEveryDayOfTheRange(t *testing.T) {
	q := dqSeed(t)
	res := dqDaysOf(t, q, DaysQuery{Request: dqAll, From: "2026-09-26", To: "2026-09-29"})
	if got, want := dqDays(res.Rows), []string{"2026-09-29", "2026-09-28", "2026-09-27", "2026-09-26"}; !slices.Equal(got, want) {
		t.Fatalf("days = %v, want %v", got, want)
	}
	if res.Remaining != 0 || res.UnbuiltBefore != "" || res.Status.State != StateReady ||
		res.Coverage.From != "2026-09-26" || res.Coverage.To != "2026-09-29" || res.Coverage.AllTime {
		t.Errorf("remaining %d, unbuilt %q, state %q, coverage %s～%s %v", res.Remaining, res.UnbuiltBefore,
			res.Status.State, res.Coverage.From, res.Coverage.To, res.Coverage.AllTime)
	}
	trip := &TripRef{Start: "2026-09-27", End: "2026-09-28", Place: "浙江省·杭州市"}
	want := []DayRow{
		{Day: "2026-09-29", None: true},
		{Day: "2026-09-28", Trip: trip, PhotoShots: 2, Moments: 2, City: "浙江省·杭州市", Transcripts: 2, Recordings: 1, Events: 2,
			Wx: WxCounts{Total: 13, Private: 12, Group: 1, PrivateChats: 3, GroupChats: 1}, People: []string{"妈妈"}},
		{Day: "2026-09-27", Trip: trip, PhotoShots: 3, Moments: 2, City: "浙江省·杭州市",
			Wx:     WxCounts{Total: 9, Private: 8, Group: 1, PrivateChats: 2, GroupChats: 1, Mine: qsInt(4)},
			People: []string{"测试老婆", "妈妈"}},
		{Day: "2026-09-26", None: true},
	}
	for i := range want {
		if !reflect.DeepEqual(res.Rows[i], want[i]) {
			t.Errorf("row %s =\n%+v\nwant\n%+v", want[i].Day, res.Rows[i], want[i])
		}
	}
}

func TestDaysFiltersCombine(t *testing.T) {
	q := dqSeed(t)
	for name, c := range map[string]struct {
		q    DaysQuery
		want []string
	}{
		"person: photos and linked private chats": {DaysQuery{PersonID: qsMom}, []string{"2026-10-02", "2026-09-28", "2026-09-27"}},
		"person by a merged member's id":          {DaysQuery{PersonID: qsMomB}, []string{"2026-10-02", "2026-09-28", "2026-09-27"}},
		"person without wxids":                    {DaysQuery{PersonID: qsWife}, []string{"2026-09-27"}},
		"person 我: photos only":                   {DaysQuery{PersonID: qsMe}, []string{"2026-09-20"}},
		"a hidden person":                         {DaysQuery{PersonID: qsHidden}, []string{}},
		"place by district":                       {DaysQuery{Place: "西湖区"}, []string{"2026-09-28", "2026-09-27"}},
		"place by name":                           {DaysQuery{Place: "人民广场"}, []string{"2026-09-20"}},
		"place by province":                       {DaysQuery{Place: "上海"}, []string{"2026-09-20"}},
		"place by a POI":                          {DaysQuery{Place: "断桥残雪"}, []string{"2026-09-28", "2026-09-27"}},
		"place by a Latin POI":                    {DaysQuery{Place: "West Lake"}, []string{"2026-09-28", "2026-09-27"}},
		"place in another case":                   {DaysQuery{Place: "west lake"}, []string{}},
		"chat":                                    {DaysQuery{ChatID: "wxid_test_mom2"}, []string{"2026-09-28", "2026-09-27"}},
		"activity photos":                         {DaysQuery{Activity: []string{ActPhotos}}, []string{"2026-09-28", "2026-09-27", "2026-09-20"}},
		"activity chat":                           {DaysQuery{Activity: []string{ActChat}}, []string{"2026-10-02", "2026-09-28", "2026-09-27"}},
		"activity private_chat":                   {DaysQuery{Activity: []string{ActPrivate}}, []string{"2026-10-02", "2026-09-28", "2026-09-27"}},
		"activity group_chat":                     {DaysQuery{Activity: []string{ActGroup}}, []string{"2026-09-28", "2026-09-27"}},
		"activity transcript":                     {DaysQuery{Activity: []string{ActTranscript}}, []string{"2026-09-28"}},
		"activity recording":                      {DaysQuery{Activity: []string{ActRecording}}, []string{"2026-09-28"}},
		"activity event":                          {DaysQuery{Activity: []string{ActEvent}}, []string{"2026-10-05", "2026-09-28"}},
		"activity away":                           {DaysQuery{Activity: []string{ActAway}}, []string{"2026-09-28", "2026-09-27"}},
		"activity trip":                           {DaysQuery{Activity: []string{ActTrip}}, []string{"2026-09-28", "2026-09-27"}},
		"two activities":                          {DaysQuery{Activity: []string{ActEvent, ActAway}}, []string{"2026-09-28"}},
		"person and place":                        {DaysQuery{PersonID: qsMom, Place: "人民广场"}, []string{}},
		"chat and an activity":                    {DaysQuery{ChatID: "wxid_test_mom", Activity: []string{ActPhotos}}, []string{"2026-09-27"}},
	} {
		c.q.Request = dqAll
		res := dqDaysOf(t, q, c.q)
		if got := dqDays(res.Rows); !slices.Equal(got, c.want) {
			t.Errorf("%s: days = %v, want %v", name, got, c.want)
		}
		if res.Coverage.From != "2026-09-20" || res.Coverage.To != "2026-10-09" || !res.Coverage.AllTime {
			t.Errorf("%s: all time = %s～%s %v", name, res.Coverage.From, res.Coverage.To, res.Coverage.AllTime)
		}
	}
	// A filter whose source the token may not read holds on no day.
	for name, c := range map[string]DaysQuery{
		"photos without media.read":  {Request: dqWechat, Activity: []string{ActPhotos}},
		"place without media.read":   {Request: dqWechat, Place: "西湖区"},
		"chat without wechat.read":   {Request: dqMedia, ChatID: "wxid_test_mom2"},
		"person without people.read": {Request: qsReq(true, true, false, true), PersonID: qsMom},
	} {
		if res := dqDaysOf(t, q, c); len(res.Rows) != 0 {
			t.Errorf("%s: %v", name, dqDays(res.Rows))
		}
	}
	if _, err := q.svc.Days(DaysQuery{Request: dqAll, Activity: []string{"sleep"}}); err == nil {
		t.Error("an unknown activity answered")
	}
}

func TestDaysPagesWithAfter(t *testing.T) {
	q := dqSeed(t)
	page := DaysQuery{Request: dqAll, Activity: []string{ActPhotos}, Asc: true, Limit: 2}
	res := dqDaysOf(t, q, page)
	if got := dqDays(res.Rows); !slices.Equal(got, []string{"2026-09-20", "2026-09-27"}) || res.Remaining != 1 {
		t.Fatalf("page 1 = %v (+%d)", got, res.Remaining)
	}
	page.After = "2026-09-27"
	res = dqDaysOf(t, q, page)
	if got := dqDays(res.Rows); !slices.Equal(got, []string{"2026-09-28"}) || res.Remaining != 0 {
		t.Fatalf("page 2 = %v (+%d)", got, res.Remaining)
	}
	page.Asc, page.After, page.Limit = false, "2026-09-28", 500
	res = dqDaysOf(t, q, page)
	if got := dqDays(res.Rows); !slices.Equal(got, []string{"2026-09-27", "2026-09-20"}) || res.Remaining != 0 {
		t.Fatalf("desc after 09-28 = %v (+%d)", got, res.Remaining)
	}
	// Without a limit a page is 31 days: 2026-09-09…10-09 has 31.
	res = dqDaysOf(t, q, DaysQuery{Request: dqAll, From: "2026-09-08", To: "2026-10-09"})
	if len(res.Rows) != 31 || res.Remaining != 1 || res.Rows[30].Day != "2026-09-09" {
		t.Errorf("default page = %d rows (+%d), last %s", len(res.Rows), res.Remaining, res.Rows[len(res.Rows)-1].Day)
	}
}

func TestDaysChatRows(t *testing.T) {
	q := dqSeed(t)
	for chat, want := range map[string][]DayChat{
		"wxid_test_mom2": {
			{Name: "测试妈妈小号", Kind: wechat.ChatPrivate, Total: 3, Mine: qsInt(1), Big: 1,
				FirstAt: dqAt(t, "2026-09-28 00:00"), LastAt: dqAt(t, "2026-09-28 00:20")},
			{Name: "测试妈妈小号", Kind: wechat.ChatPrivate, Total: 2, Mine: qsInt(1), Big: 1,
				FirstAt: dqAt(t, "2026-09-27 23:40"), LastAt: dqAt(t, "2026-09-27 23:50")},
		},
		"1001@chatroom": {
			{Name: "测试家族群", Kind: wechat.ChatGroup, Total: 1, Mine: qsInt(0), Small: 1,
				FirstAt: dqAt(t, "2026-09-28 00:10"), LastAt: dqAt(t, "2026-09-28 00:10")},
			{Name: "测试家族群", Kind: wechat.ChatGroup, Total: 1, Mine: qsInt(1), Small: 1,
				FirstAt: dqAt(t, "2026-09-27 23:50"), LastAt: dqAt(t, "2026-09-27 23:50")},
		},
		"wxid_test_small": {
			{Name: "测试零星", Kind: wechat.ChatPrivate, Total: 2, Small: 1,
				FirstAt: dqAt(t, "2026-09-28 10:00"), LastAt: dqAt(t, "2026-09-28 10:05")},
		},
		wechat.FileHelper: {
			{Name: "文件传输助手（发给自己）", Kind: wechat.ChatSelf, Total: 6, Mine: qsInt(6), Big: 1, Small: 1,
				FirstAt: dqAt(t, "2026-10-02 21:00"), LastAt: dqAt(t, "2026-10-02 23:00")},
		},
	} {
		res := dqDaysOf(t, q, DaysQuery{Request: dqAll, ChatID: chat})
		if len(res.Rows) != len(want) {
			t.Fatalf("%s: %v, want %d rows", chat, dqDays(res.Rows), len(want))
		}
		for i, r := range res.Rows {
			if r.Chat == nil || !reflect.DeepEqual(*r.Chat, want[i]) {
				t.Errorf("%s %s chat = %+v, want %+v", chat, r.Day, r.Chat, want[i])
			}
		}
	}
}

func TestDaysPersonRows(t *testing.T) {
	q := dqSeed(t)
	res := dqDaysOf(t, q, DaysQuery{Request: dqAll, PersonID: qsMom})
	want := []PersonDay{
		{Label: "妈妈", Private: 1, PrivateMine: qsInt(0)},
		{Label: "妈妈", PhotoShots: 1, Moments: 1, Private: 3, PrivateMine: qsInt(1)},
		{Label: "妈妈", PhotoShots: 1, Moments: 2, Private: 8, PrivateMine: qsInt(3)},
	}
	if len(res.Rows) != len(want) {
		t.Fatalf("days = %v", dqDays(res.Rows))
	}
	for i, r := range res.Rows {
		if r.Person == nil || !reflect.DeepEqual(*r.Person, want[i]) {
			t.Errorf("%s person = %+v, want %+v", r.Day, r.Person, want[i])
		}
	}
	// Without wechat.read his linked chats are not read: photo days only.
	res = dqDaysOf(t, q, DaysQuery{Request: qsReq(true, false, true, false), PersonID: qsMom})
	if got := dqDays(res.Rows); !slices.Equal(got, []string{"2026-09-28", "2026-09-27"}) ||
		!reflect.DeepEqual(*res.Rows[1].Person, PersonDay{Label: "妈妈", PhotoShots: 1, Moments: 2}) {
		t.Errorf("media-only person = %v %+v", got, res.Rows[1].Person)
	}
	// 我 has no private chats with himself.
	res = dqDaysOf(t, q, DaysQuery{Request: dqAll, PersonID: qsMe})
	if len(res.Rows) != 1 || !reflect.DeepEqual(*res.Rows[0].Person, PersonDay{Label: "测试我", PhotoShots: 1, Moments: 1}) {
		t.Errorf("我 = %+v", res.Rows)
	}
}

func TestDaysDetail(t *testing.T) {
	q := dqSeed(t)
	res := dqDaysOf(t, q, DaysQuery{Request: dqAll, From: "2026-09-27", To: "2026-09-27", Detail: true})
	r := res.Rows[0]
	wantChats := []ChatCount{
		{ChatID: "wxid_test_mom", Name: "测试妈妈微信", Kind: wechat.ChatPrivate, Total: 6, Mine: qsInt(2)},
		{ChatID: "wxid_test_mom2", Name: "测试妈妈小号", Kind: wechat.ChatPrivate, Total: 2, Mine: qsInt(1)},
	}
	if !reflect.DeepEqual(r.TopChats, wantChats) {
		t.Errorf("top chats = %+v\nwant %+v", r.TopChats, wantChats)
	}
	place := "浙江省·杭州市·西湖区·断桥残雪"
	wantMoments := []MomentBrief{
		{StartAt: dqAt(t, "2026-09-27 09:03"), Place: place, Shots: 2},
		{StartAt: dqAt(t, "2026-09-27 22:30"), Place: place, Shots: 2},
	}
	if !reflect.DeepEqual(r.MomentList, wantMoments) {
		t.Errorf("moments = %+v\nwant %+v", r.MomentList, wantMoments)
	}
	res = dqDaysOf(t, q, DaysQuery{Request: dqAll, From: "2026-09-20", To: "2026-09-20", Detail: true})
	if r := res.Rows[0]; r.TopChats != nil || !reflect.DeepEqual(r.MomentList,
		[]MomentBrief{{StartAt: dqAt(t, "2026-09-20 10:00"), Place: "上海市·黄浦区·人民广场", Shots: 3}}) {
		t.Errorf("09-20 detail = %+v / %+v", r.TopChats, r.MomentList)
	}
}

func TestDaysPermissions(t *testing.T) {
	q := dqSeed(t)
	res := dqDaysOf(t, q, DaysQuery{Request: dqMedia, From: "2026-09-27", To: "2026-10-02"})
	byDay := map[string]DayRow{}
	for _, r := range res.Rows {
		byDay[r.Day] = r
	}
	if r := byDay["2026-10-02"]; !reflect.DeepEqual(r, DayRow{Day: "2026-10-02", None: true}) {
		t.Errorf("media-only 10-02 (WeChat only) = %+v, want None", r)
	}
	if r := byDay["2026-09-28"]; r.PhotoShots != 2 || r.People != nil || r.Wx.Total != 0 || r.Events != 0 || r.Trip == nil {
		t.Errorf("media-only 09-28 = %+v", r)
	}
	res = dqDaysOf(t, q, DaysQuery{Request: dqWechat, From: "2026-09-27", To: "2026-09-27"})
	if r := res.Rows[0]; !reflect.DeepEqual(r, DayRow{Day: "2026-09-27",
		Wx: WxCounts{Total: 9, Private: 8, Group: 1, PrivateChats: 2, GroupChats: 1, Mine: qsInt(4)}}) {
		t.Errorf("wechat-only 09-27 = %+v", r)
	}
	// The hidden person is in 09-27's photos and linked to wxid_test_hidden; no row names it.
	res = dqDaysOf(t, q, DaysQuery{Request: dqAll, From: "2026-09-20", To: "2026-10-09", Detail: true})
	for _, r := range res.Rows {
		if slices.Contains(r.People, "测试隐藏") {
			t.Errorf("%s names the hidden person", r.Day)
		}
	}
	if _, err := q.svc.Days(DaysQuery{Request: Request{Owner: "u2", Today: "2026-10-09", Media: true}}); !errors.Is(err, ErrOtherAccount) {
		t.Errorf("another account: %v", err)
	}
}

// While a build runs, a request that reads WeChat does not list the days of
// months the build has not reached; a media-only one does (D5, §2 item 19).
func TestDaysLeavesOutUnbuiltMonths(t *testing.T) {
	q := dqSeed(t)
	q.meta(MetaState, StateBuilding)
	q.meta(MetaRebuildReason, ReasonNew)
	q.meta(MetaWechatDoneFrom, "2026-10")
	res := dqDaysOf(t, q, DaysQuery{Request: dqAll, From: "2026-09-26", To: "2026-10-03"})
	if got := dqDays(res.Rows); !slices.Equal(got, []string{"2026-10-03", "2026-10-02", "2026-10-01"}) ||
		res.UnbuiltBefore != "2026-09" || res.Status.State != StateBuilding || res.Status.DoneFrom != "2026-10" ||
		!res.Coverage.Wechat.Partial {
		t.Errorf("building at 2026-10: %v, unbuilt %q, status %+v, partial %v", got, res.UnbuiltBefore, res.Status,
			res.Coverage.Wechat.Partial)
	}
	res = dqDaysOf(t, q, DaysQuery{Request: dqMedia, From: "2026-09-26", To: "2026-10-03"})
	if len(res.Rows) != 8 || res.UnbuiltBefore != "" {
		t.Errorf("media-only: %v, unbuilt %q", dqDays(res.Rows), res.UnbuiltBefore)
	}
	res = dqDaysOf(t, q, DaysQuery{Request: dqAll, From: "2026-10-01", To: "2026-10-03"})
	if len(res.Rows) != 3 || res.UnbuiltBefore != "" {
		t.Errorf("a range of built months: %v, unbuilt %q", dqDays(res.Rows), res.UnbuiltBefore)
	}
	// A WeChat-only request for all time starts at the oldest built day
	// (contract §14.6 P13): the months before it are unbuilt all the same.
	q.meta(MetaWechatDoneFrom, "2026-09")
	res = dqDaysOf(t, q, DaysQuery{Request: dqWechat})
	if got := dqDays(res.Rows); len(got) != 13 || got[12] != "2026-09-27" || res.UnbuiltBefore != "2026-08" ||
		!res.Coverage.Wechat.Partial {
		t.Errorf("WeChat only, all time, built from 2026-09: %v, unbuilt %q, partial %v", got, res.UnbuiltBefore,
			res.Coverage.Wechat.Partial)
	}
	q.meta(MetaWechatDoneFrom, "")
	res = dqDaysOf(t, q, DaysQuery{Request: dqAll, From: "2026-09-26", To: "2026-10-03"})
	if len(res.Rows) != 0 || res.UnbuiltBefore != "2026-10" || res.Remaining != 0 {
		t.Errorf("nothing built yet: %v, unbuilt %q", dqDays(res.Rows), res.UnbuiltBefore)
	}
}
