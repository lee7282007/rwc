package mcp

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/timeline"
)

func tlInt(n int) *int { return &n }

// overviewFixture is a month overview of 2025 while the WeChat build is at
// 2025-04: April in full, March with nothing but WeChat, one month left.
func overviewFixture() timeline.OverviewResult {
	ok := timeline.SourceOK
	return timeline.OverviewResult{
		Status: timeline.Status{State: timeline.StateBuilding, DoneFrom: "2025-04", Reason: "new"},
		Coverage: timeline.CoverageInfo{From: "2025-01-01", To: "2025-12-31",
			Photo:      timeline.SourceCoverage{State: ok, FirstDay: "2009-10-10", LastDay: "2026-10-01", Days: 204},
			Wechat:     timeline.SourceCoverage{State: ok, FirstDay: "2013-09-17", LastDay: "2026-10-08", Days: 365, Partial: true},
			Transcript: timeline.SourceCoverage{State: ok, FirstDay: "2020-01-05", LastDay: "2026-09-30", Days: 61},
			Recording:  timeline.SourceCoverage{State: timeline.SourceEmpty},
			Calendar:   timeline.SourceCoverage{State: timeline.SourceEmpty},
			People:     timeline.SourceCoverage{State: ok, Note: "人物识别进行中（1,200/3,400）"},
		},
		Granularity: timeline.GranMonth,
		Buckets: []timeline.Bucket{
			{Start: "2025-04-01", End: "2025-04-30", PhotoShots: 412, Moments: 18, PhotoDays: 14,
				Wx:          timeline.WxCounts{Total: 8210, Private: 2930, Group: 5280, Mine: tlInt(1912)},
				Transcripts: 12,
				Places:      []timeline.NameCount{{Name: "上海市", Count: 9}, {Name: "日本·京都府·京都市", Count: 3}, {Name: "日本·大阪府·大阪市", Count: 2}},
				People:      []timeline.NameCount{{Name: "女儿", Count: 11}, {Name: "老婆", Count: 8}, {Name: "妈妈", Count: 3}},
				TopChats: []timeline.ChatCount{
					{ChatID: "wxid_test_wife", Name: "老婆", Kind: "private", Total: 1104},
					{ChatID: "1001@chatroom", Name: "家族群", Kind: "group", Total: 860, Mine: tlInt(92)},
					{ChatID: "filehelper", Name: "文件传输助手（发给自己）", Kind: "self", Total: 30, Mine: tlInt(30)},
				},
				Trips: []timeline.Trip{
					{TripRef: timeline.TripRef{Start: "2025-04-01", End: "2025-04-06", Place: "日本·京都市、大阪市、奈良市", Abroad: true},
						Days: 6, CityTotal: 3, Companions: []timeline.NameCount{{Name: "女儿", Count: 6}, {Name: "老婆", Count: 5}}},
					{TripRef: timeline.TripRef{Start: "2025-03-29", End: "2025-04-02", Place: "浙江省·杭州市、宁波市、江苏省·苏州市、南京市、浙江省·温州市"},
						Days: 5, CityTotal: 6},
				},
				TopPhotoDays: []timeline.DayCount{{Day: "2025-04-03", Count: 96}, {Day: "2025-04-02", Count: 71}},
				TopWxDays:    []timeline.DayCount{{Day: "2025-04-18", Count: 612}, {Day: "2025-04-21", Count: 540}},
				Undated:      37,
				UndatedTop:   []timeline.ChatCount{{ChatID: "wxid_test_wife", Name: "老婆", Kind: "private", Total: 20}},
			},
			{Start: "2025-03-01", End: "2025-03-31",
				Wx: timeline.WxCounts{Total: 6902, Private: 2410, Group: 4492, Unbuilt: true}},
		},
		Remaining: 1,
	}
}

func TestTimelineOverviewTextByteForByte(t *testing.T) {
	f := &fakeTimeline{overview: overviewFixture()}
	h := timelineMCP(t, f, nil)
	got, isErr := callText(t, h, "timeline_overview", map[string]any{"from": "2025", "to": "2025"},
		mediaPermission, permission, peopleReadPermission, calendarPermission)
	want := `时间按 Asia/Shanghai（常用时区）切天和显示，今天是 2026-10-09 周五
来源覆盖（2025-01-01～2025-12-31，共 365 天）：照片 204 天有 · 微信 365 天有（部分未整理） · 转写 61 天有 · 录音 0 天有 · 日程 还没有同步过 · 人物识别进行中（1,200/3,400）
时间线正在整理，目前完成到 2025-04；更早的微信还没算进来
按月汇总（照片张数里连拍只算一张，Live 动态片段不单独算）：
2025-04  照片 412 张（18 个时刻，14 天） · 微信 8,210 条（私聊 2,930，群 5,280；你发 1,912） · 转写 12 · 录音 0
    地点：上海市（9 天）、日本·京都府·京都市（3 天）、日本·大阪府·大阪市（2 天）
    人物：女儿（11 天）、老婆（8 天）、妈妈（3 天）
    聊得最多：老婆 1,104 条（私聊）、家族群 860 条（你说了 92）、文件传输助手（发给自己） 30 条（私聊）
    旅行：2025-04-01～04-06 日本·京都市、大阪市、奈良市（6 天，同行：女儿、老婆）；2025-03-29～04-02 浙江省·杭州市、宁波市、江苏省·苏州市、南京市、浙江省·温州市 等 6 个城市（5 天）
    照片最多：04-03（96 张）、04-02（71 张）；微信最多：04-18（612 条）、04-21（540 条）
    另有 37 张微信图片只知道是这个月的，没算进具体哪天；最多的是 老婆 20 张（get_chat_media chat=wxid_test_wife kind=image from=2025-04 to=2025-04）
2025-03  照片 0 张 · 微信 6,902 条（私聊 2,410，群 4,492；你发 —；部分未整理） · 转写 0 · 录音 0
下钻：list_days from=2025-04-01 to=2025-04-30；list_trips from=2025-01-01 to=2025-12-31；get_day date=2025-04-03
（还有 1 个月；继续请传 after=2025-03-01）
`
	if isErr || got != want {
		t.Errorf("overview (isError %v) =\n%s\nwant\n%s", isErr, got, want)
	}
}

// Each line follows its permission: a WeChat-only token sees no photo,
// place, people, trip or transcript part, and a week overview no undated line.
func TestTimelineOverviewTextForAWechatOnlyToken(t *testing.T) {
	r := overviewFixture()
	r.Status = timeline.Status{State: timeline.StateReady}
	r.Granularity = timeline.GranWeek
	r.Coverage = timeline.CoverageInfo{From: "2025-04-14", To: "2025-04-27",
		Wechat: timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", Days: 14}}
	r.Buckets[0].Start, r.Buckets[0].End = "2025-04-21", "2025-04-27"
	r.Buckets[1].Start, r.Buckets[1].End = "2025-04-14", "2025-04-20"
	r.Buckets[1].Wx.Unbuilt = false
	r.Remaining = 0
	got := overviewText(r, timeline.Request{Owner: "u1", Today: "2026-10-09", Wechat: true}, homeShanghai(t)(), tlNow)
	want := `时间按 Asia/Shanghai（常用时区）切天和显示，今天是 2026-10-09 周五
来源覆盖（2025-04-14～2025-04-27，共 14 天）：照片 未计入（令牌缺少 media.read） · 微信 14 天有 · 转写 未计入（令牌缺少 media.read） · 录音 未计入（令牌缺少 media.read） · 日程 未计入（令牌缺少 calendar.read）
按周汇总（周一开始；照片张数里连拍只算一张，Live 动态片段不单独算）：
2025-04-21～04-27  微信 8,210 条（私聊 2,930，群 5,280；你发 1,912）
    聊得最多：老婆 1,104 条（私聊）、家族群 860 条（你说了 92）、文件传输助手（发给自己） 30 条（私聊）
    微信最多：04-18（612 条）、04-21（540 条）
2025-04-14～04-20  微信 6,902 条（私聊 2,410，群 4,492；你发 —）
下钻：list_days from=2025-04-21 to=2025-04-27；get_day date=2025-04-18
`
	if got != want {
		t.Errorf("wechat-only overview =\n%s\nwant\n%s", got, want)
	}
}

func TestTimelineOverviewYearUndatedHandle(t *testing.T) {
	r := overviewFixture()
	r.Granularity = timeline.GranYear
	r.Buckets = r.Buckets[:1]
	r.Buckets[0].Start, r.Buckets[0].End = "2025-01-01", "2025-12-31"
	got := overviewText(r, timeline.Request{Owner: "u1", Media: true, Wechat: true}, homeShanghai(t)(), tlNow)
	mustContain(t, got, "按年汇总（照片张数里连拍只算一张",
		"\n2025  照片 412 张",
		"另有 37 张微信图片只知道是哪个月的，没算进具体哪天；最多的是 老婆 20 张（get_chat_media chat=wxid_test_wife kind=image from=2025 to=2025）",
		"（还有 1 年；继续请传 after=2025-01-01）")
	if strings.Contains(got, "人物：") || strings.Contains(got, "同行") {
		t.Errorf("names people without people.read:\n%s", got)
	}
}

// Spec §4.1: at most about 6,000 characters, cut at a whole bucket, with
// the after to go on from.
func TestTimelineOverviewCutsAtTheBudget(t *testing.T) {
	r := overviewFixture()
	r.Status = timeline.Status{State: timeline.StateReady}
	r.Granularity = timeline.GranWeek
	long := strings.Repeat("很长的地名", 40)
	r.Buckets = nil
	start := "2025-12-29"
	for i := 0; i < 36; i++ {
		r.Buckets = append(r.Buckets, timeline.Bucket{Start: start, End: start, PhotoShots: 1, Moments: 1, PhotoDays: 1,
			Places: []timeline.NameCount{{Name: long, Count: 1}}})
		start = timeline.AddDays(start, -7)
	}
	r.Remaining = 4
	f := &fakeTimeline{overview: r}
	h := timelineMCP(t, f, nil)
	got, _ := callText(t, h, "timeline_overview", nil, mediaPermission)
	if n := utf8.RuneCountInString(got); n > timelineBudget {
		t.Fatalf("%d runes", n)
	}
	shown := strings.Count(got, "    地点：")
	if shown == 0 || shown == 36 {
		t.Fatalf("%d buckets shown", shown)
	}
	last := r.Buckets[shown-1].Start
	if want := "（还有 " + num(36-shown+4) + " 周；继续请传 after=" + last + "）\n"; !strings.HasSuffix(got, want) {
		t.Errorf("paging line: want suffix %q in\n%s", want, got[len(got)-200:])
	}
}

// tripsFixture is the all-time list_trips answer of spec §4.3.
func tripsFixture() timeline.TripsResult {
	return timeline.TripsResult{
		Status: timeline.Status{State: timeline.StateReady},
		Coverage: timeline.CoverageInfo{From: "2009-10-10", To: "2026-10-09", AllTime: true,
			Photo:       timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2009-10-10", LastDay: "2026-10-01", Days: 1831},
			Wechat:      timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", LastDay: "2026-10-08", Days: 4274},
			GPSDays:     998,
			SparseYears: []int{2009, 2010, 2011, 2012, 2013, 2014, 2015, 2016, 2022},
		},
		Home:  "上海市",
		Total: 27,
		Trips: []timeline.Trip{
			{TripRef: timeline.TripRef{Start: "2025-04-01", End: "2025-04-06", Place: "日本·京都市、大阪市、奈良市", Abroad: true},
				Days: 6, Photos: 412, CityTotal: 3,
				Companions: []timeline.NameCount{{Name: "女儿", Count: 6}, {Name: "老婆", Count: 5}},
				DayRows:    []timeline.TripDay{{Day: "2025-04-01", City: "京都市", Photos: 80, Wx: 120}, {Day: "2025-04-02", Wx: 3}}},
			{TripRef: timeline.TripRef{Start: "2024-10-02", End: "2024-10-05", Place: "浙江省·杭州市、绍兴市、宁波市、温州市、湖州市"},
				Days: 4, Bridged: 1, Photos: 188, CityTotal: 7,
				Companions: []timeline.NameCount{{Name: "妈妈", Count: 2}},
				DayRows:    []timeline.TripDay{{Day: "2024-10-02", City: "杭州市", Photos: 100}}},
		},
		Remaining: 25,
	}
}

func TestListTripsTextByteForByte(t *testing.T) {
	f := &fakeTimeline{trips: tripsFixture()}
	h := timelineMCP(t, f, nil)
	got, isErr := callText(t, h, "list_trips", map[string]any{"detail": true}, mediaPermission, permission, peopleReadPermission)
	want := `时间按 Asia/Shanghai（常用时区）切天和显示，今天是 2026-10-09 周五
来源覆盖（全部时间）：照片 2009-10-10 起 1,831 天有，其中 998 天有定位（照片很少的年份：2009–2016、2022）；旅行只能从带定位的照片看出来，没有定位的出行看不到
旅行（连续 2 天以上离常住地 50 公里以外；常住地：上海市；按开始日期倒序；共 27 次）：
2025-04-01～2025-04-06（6 天）日本·京都市、大阪市、奈良市  照片 412 张  同行：女儿、老婆  出国（日期按 Asia/Shanghai，在国外时当地日期可能差一天）
    → list_days from=2025-04-01 to=2025-04-06；get_day date=2025-04-01
    04-01 京都市 照片 80 张 · 微信 120 条
    04-02 照片 0 张 · 微信 3 条
2024-10-02～2024-10-05（4 天，其中 1 天没有定位，按前后连了起来）浙江省·杭州市、绍兴市、宁波市、温州市、湖州市 等 7 个城市  照片 188 张  同行：妈妈
    → list_days from=2024-10-02 to=2024-10-05；get_day date=2024-10-02
    10-02 杭州市 照片 100 张 · 微信 0 条
（还有 25 次；继续请传 after=2024-10-02）
`
	if isErr || got != want {
		t.Errorf("list_trips (isError %v) =\n%s\nwant\n%s", isErr, got, want)
	}
}

func TestListTripsTextWithAPerson(t *testing.T) {
	r := tripsFixture()
	r.Person, r.PersonLinked = "妈妈", true
	r.Trips = r.Trips[:1]
	r.Trips[0].DayRows = nil
	r.Trips[0].PersonDays, r.Trips[0].PersonChat, r.Trips[0].PersonChatDays = 5, 23, 3
	r.Total, r.Remaining = 1, 0
	people := &fakePeople{resolve: map[string]faces.Resolution{"妈妈": {Key: "p-a1111111-1111-4111-8111-111111111111", Label: "测试妈妈"}}}
	f := &fakeTimeline{trips: r}
	h := timelineMCP(t, f, people)
	got, _ := callText(t, h, "list_trips", map[string]any{"person": "妈妈"}, mediaPermission, permission, peopleReadPermission)
	want := `时间按 Asia/Shanghai（常用时区）切天和显示，今天是 2026-10-09 周五
来源覆盖（全部时间）：照片 2009-10-10 起 1,831 天有，其中 998 天有定位（照片很少的年份：2009–2016、2022）；旅行只能从带定位的照片看出来，没有定位的出行看不到 · 微信 2013-09-17 起 4,274 天有（只用来算和 妈妈 的私聊）
旅行（连续 2 天以上离常住地 50 公里以外；常住地：上海市；按开始日期倒序；共 1 次）：
2025-04-01～2025-04-06（6 天）日本·京都市、大阪市、奈良市  照片 412 张  同行：妈妈（照片里 5 天）  期间和 妈妈 私聊 23 条（3 天）  出国（日期按 Asia/Shanghai，在国外时当地日期可能差一天）
    → list_days from=2025-04-01 to=2025-04-06；get_day date=2025-04-01
`
	if got != want {
		t.Errorf("list_trips person =\n%s\nwant\n%s", got, want)
	}

	r.PersonLinked = false
	r.Trips[0].PersonChat, r.Trips[0].PersonChatDays = 0, 0
	f.trips = r
	got, _ = callText(t, h, "list_trips", map[string]any{"person": "妈妈"}, mediaPermission, peopleReadPermission)
	mustContain(t, got, "没有定位的出行看不到 · 微信 未计入（令牌缺少 wechat.read）\n", "  同行：妈妈（照片里 5 天）  出国")
	got, _ = callText(t, h, "list_trips", map[string]any{"person": "妈妈"}, mediaPermission, permission, peopleReadPermission)
	if strings.Contains(got, "只用来算和") {
		t.Errorf("an unlinked person gets the WeChat entry:\n%s", got)
	}
}

// Spec §4.1 and 出错处理: with people.read the coverage line says when
// 人物识别 is off, failing or still running, as every timeline tool's does.
func TestListTripsCoverageEndsWithThePeopleState(t *testing.T) {
	r := tripsFixture()
	r.Coverage.People = timeline.SourceCoverage{State: timeline.SourceOff, Note: "人物识别已关闭"}
	q := timeline.TripQuery{Request: timeline.Request{Owner: "u1", Media: true, People: true}}
	mustContain(t, tripsText(r, q, homeShanghai(t)(), tlNow), "没有定位的出行看不到 · 人物识别已关闭\n")
	q.PersonID, r.Person, r.PersonLinked = "a1111111-1111-4111-8111-111111111111", "妈妈", true
	q.Wechat = true
	mustContain(t, tripsText(r, q, homeShanghai(t)(), tlNow), "（只用来算和 妈妈 的私聊） · 人物识别已关闭\n")
	q.People = false
	if got := tripsText(r, q, homeShanghai(t)(), tlNow); strings.Contains(got, "人物识别") {
		t.Errorf("without people.read the line names the people state:\n%s", got)
	}
}

func TestListTripsTextWithoutTrips(t *testing.T) {
	r := tripsFixture()
	r.Trips, r.Total, r.Remaining, r.Home = nil, 0, 0, ""
	got := tripsText(r, timeline.TripQuery{Request: timeline.Request{Media: true}, Asc: true}, homeShanghai(t)(), tlNow)
	if !strings.HasSuffix(got, "旅行（连续 2 天以上离常住地 50 公里以外；常住地：未知；按开始日期正序；共 0 次）：\n（没有符合条件的旅行）\n") {
		t.Errorf("no trips:\n%s", got)
	}
}
