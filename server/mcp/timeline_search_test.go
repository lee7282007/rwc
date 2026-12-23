package mcp

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/timeline"
	"github.com/lee7282007/rwc/server/wechat"
)

// searchAt is a Shanghai time ("2006-01-02 15:04") in unix seconds.
func searchAt(t *testing.T, s string) int64 {
	t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04", s, homeShanghai(t)())
	if err != nil {
		t.Fatal(err)
	}
	return at.Unix()
}

const searchMom = "a1111111-1111-4111-8111-111111111111"

// searchResultFixture is a search for 京都 over all time: three days of a
// page of three, every kind of hit, a day with more hits than it shows.
func searchResultFixture(t *testing.T) timeline.SearchResult {
	return timeline.SearchResult{
		Status: timeline.Status{State: timeline.StateReady},
		Coverage: timeline.CoverageInfo{From: "2009-10-10", To: "2026-10-09", AllTime: true,
			Photo:      timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2009-10-10", LastDay: "2026-10-08", Days: 1831},
			Wechat:     timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", LastDay: "2026-10-09", Days: 4274},
			Transcript: timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2017-05-02", LastDay: "2026-09-30", Days: 610},
			People:     timeline.SourceCoverage{State: timeline.SourceOK, Days: 594},
			GPSDays:    998, SparseYears: []int{2009, 2010, 2011, 2012, 2013, 2014, 2015, 2016, 2022}},
		Days: []timeline.SearchDay{
			{Day: "2025-04-03", Trip: &timeline.TripRef{Start: "2025-04-01", End: "2025-04-06", Place: "日本·京都市", Abroad: true},
				HitCount: 7, Hits: []timeline.Hit{
					{Source: timeline.SrcPerson, Person: "妈妈", PersonID: searchMom, Shots: 6, Private: 36},
					{Source: timeline.SrcPlace, At: searchAt(t, "2025-04-03 10:21"), Place: "日本·京都府·京都市·东山区·清水寺", Shots: 32},
					{Source: timeline.SrcPhotoText, At: searchAt(t, "2025-04-03 11:02"), PhotoID: "0b7c5e2a-1f3d-4c8e-9a6b-2d4f6a8c0e1f",
						Snippet: "……京都駅 八条口……", AlsoChats: []timeline.ChatRef{
							{ChatID: "wxid_test_wife", Name: "测试老婆", LocalID: 48300}, {ChatID: "1002@chatroom", Name: "测试家庭群", LocalID: 777}}},
					{Source: timeline.SrcChat, At: searchAt(t, "2025-04-03 21:14"), ChatID: "wxid_test_wife", ChatName: "测试老婆",
						ChatKind: wechat.ChatPrivate, LocalID: 48213, Speaker: "我", Snippet: "明天几点去京都站……"},
					{Source: timeline.SrcTranscript, At: searchAt(t, "2025-04-03 22:05"), MediaKind: "recording", MediaID: "r_meet", Snippet: "讨论京都行程"},
				}},
			{Day: "2024-11-20", HitCount: 2, Hits: []timeline.Hit{
				{Source: timeline.SrcChat, At: searchAt(t, "2024-11-20 09:30"), ChatID: "1001@chatroom", ChatName: "测试项目群",
					ChatKind: wechat.ChatGroup, LocalID: 10234, Speaker: "测试同事", Snippet: "京都那边的样品已经寄出……"},
				{Source: timeline.SrcTranscript, At: searchAt(t, "2024-11-20 15:00"), MediaKind: "video", MediaID: "v_talk", Snippet: "我们明天去京都"},
			}},
			{Day: "2024-06-01", HitCount: 1, Hits: []timeline.Hit{
				{Source: timeline.SrcPerson, Person: "妈妈", PersonID: searchMom, Private: 4},
			}},
		},
		DayTotal: 6, Remaining: 3,
	}
}

var searchAllReq = timeline.Request{Owner: "u1", Today: "2026-10-09", Media: true, Wechat: true, People: true, Calendar: true}

func TestSearchTimelineText(t *testing.T) {
	loc := homeShanghai(t)()
	got := searchTimelineText(searchResultFixture(t), timeline.SearchQuery{Request: searchAllReq, Keyword: "京都", Limit: 3}, loc, tlNow)
	want := "时间按 Asia/Shanghai（常用时区）切天和显示，今天是 2026-10-09 周五\n" +
		"来源覆盖（全部时间）：微信 2013-09-17 起 4,274 天有 · 图中文字 照片 2009-10-10 起 1,831 天有（照片很少的年份：2009–2016、2022） · 转写 2017-05-02 起 610 天有 · 地名 998 天有定位 · 人物 594 天有\n" +
		"“京都”：命中 6 天，按时间倒序，每天最多 5 条\n" +
		"2025-04-03 周四  [旅行 2025-04-01～04-06]\n" +
		"    人物 妈妈：照片 6 张 · 私聊 36 条\n" +
		"        → list_days person=p-a1111111-1111-4111-8111-111111111111 from=2025-04-03 to=2025-04-03\n" +
		"    [10:21] 地点 日本·京都府·京都市·东山区·清水寺：照片 32 张\n" +
		"        → search_photos from=2025-04-03 to=2025-04-03 place=京都\n" +
		"    [11:02] 图中文字 照片 0b7c5e2a-1f3d-4c8e-9a6b-2d4f6a8c0e1f：……京都駅 八条口……（也在微信 测试老婆 #48300 发过、测试家庭群 #777 发过）\n" +
		"        → get_photo id=0b7c5e2a-1f3d-4c8e-9a6b-2d4f6a8c0e1f\n" +
		"    [21:14] 私聊 测试老婆 #48213 我：明天几点去京都站……\n" +
		"        → get_messages chat=wxid_test_wife from=2025-04-03T20:44:00+08:00 to=2025-04-03T21:44:00+08:00\n" +
		"    [22:05] 录音转写 r_meet：讨论京都行程\n" +
		"        → get_transcript id=r_meet kind=recording\n" +
		"    （这天还有 2 条）\n" +
		"2024-11-20 周三\n" +
		"    [09:30] 群 测试项目群 #10234 测试同事：京都那边的样品已经寄出……\n" +
		"        → get_messages chat=1001@chatroom from=2024-11-20T09:00:00+08:00 to=2024-11-20T10:00:00+08:00\n" +
		"    [15:00] 视频转写 v_talk：我们明天去京都\n" +
		"        → get_transcript id=v_talk\n" +
		"2024-06-01 周六\n" +
		"    人物 妈妈：私聊 4 条\n" +
		"        → list_days person=p-a1111111-1111-4111-8111-111111111111 from=2024-06-01 to=2024-06-01\n" +
		"（还有 3 天；继续请传 after=2024-06-01）\n"
	if got != want {
		t.Errorf("search_timeline =\n%s\nwant\n%s", got, want)
	}
}

// order=asc adds its line under the coverage; a capped source says how the
// hits were cut; a building index says so; only the sources asked for are
// covered, in the fixed order; a hit without a sender names nobody.
func TestSearchTimelineTextOldestFirstCappedAndBuilding(t *testing.T) {
	loc := homeShanghai(t)()
	r := timeline.SearchResult{
		Status: timeline.Status{State: timeline.StateBuilding, DoneFrom: "2019-04"},
		Coverage: timeline.CoverageInfo{From: "2024-01-01", To: "2024-12-31",
			Wechat: timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", LastDay: "2026-10-09", Days: 300, Partial: true}},
		Days: []timeline.SearchDay{{Day: "2024-03-02", HitCount: 1, Hits: []timeline.Hit{
			{Source: timeline.SrcChat, At: searchAt(t, "2024-03-02 08:05"), ChatID: "1001@chatroom", ChatName: "测试项目群",
				ChatKind: wechat.ChatGroup, LocalID: 9, Snippet: "京都"}}}},
		DayTotal: 1,
		Capped:   []string{timeline.SrcChat},
	}
	q := timeline.SearchQuery{Request: timeline.Request{Owner: "u1", Today: "2026-10-09", Wechat: true}, Keyword: "京都",
		From: "2024-01-01", To: "2024-12-31", Sources: []string{timeline.SrcPerson, timeline.SrcChat}, Asc: true, Limit: 20}
	want := "时间按 Asia/Shanghai（常用时区）切天和显示，今天是 2026-10-09 周五\n" +
		"来源覆盖（2024-01-01～2024-12-31，共 366 天）：微信 300 天有（部分未整理） · 人物 未计入（令牌缺少 people.read）；微信命中超过 1,000 条，只按最早的 1,000 条归组；缩小时间范围可以看全\n" +
		"按时间正序；最早的命中只是记录里最早的，早于各来源起始日的事查不到\n" +
		"时间线正在整理，目前完成到 2019-04；更早的微信还没算进来\n" +
		"“京都”：命中 1 天，按时间正序，每天最多 5 条\n" +
		"2024-03-02 周六\n" +
		"    [08:05] 群 测试项目群 #9：京都\n" +
		"        → get_messages chat=1001@chatroom from=2024-03-02T07:35:00+08:00 to=2024-03-02T08:35:00+08:00\n"
	if got := searchTimelineText(r, q, loc, tlNow); got != want {
		t.Errorf("search_timeline =\n%s\nwant\n%s", got, want)
	}
}

// No hit: the first lines, then one sentence. Every source is covered by
// default; those the token cannot read say why.
func TestSearchTimelineTextNoHit(t *testing.T) {
	loc := homeShanghai(t)()
	r := timeline.SearchResult{Status: timeline.Status{State: timeline.StateReady},
		Coverage: timeline.CoverageInfo{From: "2013-09-17", To: "2026-10-09", AllTime: true,
			Wechat: timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", LastDay: "2026-10-09", Days: 4274},
			People: timeline.SourceCoverage{State: timeline.SourceOff, Note: "人物识别已关闭"}}}
	q := timeline.SearchQuery{Request: timeline.Request{Owner: "u1", Today: "2026-10-09", Wechat: true, People: true}, Keyword: "京都", Limit: 20}
	want := "时间按 Asia/Shanghai（常用时区）切天和显示，今天是 2026-10-09 周五\n" +
		"来源覆盖（全部时间）：微信 2013-09-17 起 4,274 天有 · 图中文字 照片 未计入（令牌缺少 media.read） · 转写 未计入（令牌缺少 media.read） · 地名 未计入（令牌缺少 media.read） · 人物 未计入（人物识别已关闭）\n" +
		"“京都”：没有命中。\n"
	if got := searchTimelineText(r, q, loc, tlNow); got != want {
		t.Errorf("search_timeline =\n%s\nwant\n%s", got, want)
	}
}

// With people.read, 人物识别 still running shows on the person entry; when
// sources leave the person entry out, the line ends with the people suffix,
// as every timeline tool's coverage line does (spec §4.1).
func TestSearchTimelineTextPeopleState(t *testing.T) {
	loc := homeShanghai(t)()
	req := timeline.Request{Owner: "u1", Today: "2026-10-09", Wechat: true, People: true}
	wx := timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", LastDay: "2026-10-09", Days: 4274}
	running := timeline.SourceCoverage{State: timeline.SourceOK, Days: 594, Note: "人物识别进行中（1,234/5,678）"}
	off := timeline.SourceCoverage{State: timeline.SourceOff, Note: "人物识别已关闭"}
	for _, c := range []struct {
		people  timeline.SourceCoverage
		sources []string
		line    string
	}{
		{running, []string{timeline.SrcPerson, timeline.SrcChat}, "微信 2013-09-17 起 4,274 天有 · 人物 594 天有（人物识别进行中（1,234/5,678））"},
		{running, []string{timeline.SrcChat}, "微信 2013-09-17 起 4,274 天有 · 人物识别进行中（1,234/5,678）"},
		{off, []string{timeline.SrcChat}, "微信 2013-09-17 起 4,274 天有 · 人物识别已关闭"},
	} {
		r := timeline.SearchResult{Status: timeline.Status{State: timeline.StateReady},
			Coverage: timeline.CoverageInfo{From: "2013-09-17", To: "2026-10-09", AllTime: true, Wechat: wx, People: c.people}}
		q := timeline.SearchQuery{Request: req, Keyword: "京都", Sources: c.sources, Limit: 20}
		want := "时间按 Asia/Shanghai（常用时区）切天和显示，今天是 2026-10-09 周五\n" +
			"来源覆盖（全部时间）：" + c.line + "\n" +
			"“京都”：没有命中。\n"
		if got := searchTimelineText(r, q, loc, tlNow); got != want {
			t.Errorf("sources %v:\n%s\nwant\n%s", c.sources, got, want)
		}
	}
}

func TestSearchTimelineReadsItsArguments(t *testing.T) {
	f := &fakeTimeline{search: searchResultFixture(t)}
	h := timelineMCP(t, f, nil)
	text, isErr := callText(t, h, "search_timeline", map[string]any{"keyword": " 京都 ", "from": "2025", "to": "2025-04-30",
		"sources": []any{"place", "chat", "place"}, "order": "asc", "detail": true, "limit": 99, "after": "2025-04-03"},
		mediaPermission, permission, peopleReadPermission)
	if isErr || !strings.Contains(text, "“京都”：命中 6 天，按时间正序，每天最多 20 条\n") {
		t.Errorf("answer (isError %v):\n%s", isErr, text)
	}
	callText(t, h, "search_timeline", map[string]any{"keyword": "京都"}, permission)
	want := []timeline.SearchQuery{
		{Request: timeline.Request{Owner: "u1", Today: "2026-10-09", Media: true, Wechat: true, People: true}, Keyword: "京都",
			From: "2025-01-01", To: "2025-04-30", Sources: []string{"place", "chat"}, Asc: true, Detail: true, Limit: 50, After: "2025-04-03"},
		{Request: timeline.Request{Owner: "u1", Today: "2026-10-09", Wechat: true}, Keyword: "京都", Limit: 20},
	}
	if !reflect.DeepEqual(f.searchQs, want) {
		t.Errorf("queries = %+v\nwant %+v", f.searchQs, want)
	}
}

func TestSearchTimelineRefusals(t *testing.T) {
	f := &fakeTimeline{}
	h := timelineMCP(t, f, nil)
	for _, c := range []struct {
		name  string
		args  map[string]any
		perms []string
		want  string
	}{
		{"no keyword", map[string]any{"keyword": "  "}, []string{permission}, "keyword 必填"},
		{"unknown source", map[string]any{"keyword": "京都", "sources": []any{"chat", "photos"}}, []string{permission},
			"sources 只能从 chat、photo_text、transcript、place、person 里选"},
		{"order", map[string]any{"keyword": "京都", "order": "newest"}, []string{permission}, "order 只能是 desc 或 asc"},
		{"after", map[string]any{"keyword": "京都", "after": "2025-4-3"}, []string{permission}, "after 只能是上一页末尾给出的日期（YYYY-MM-DD）"},
		{"bad from", map[string]any{"keyword": "京都", "from": "10/01"}, []string{permission}, rangeFromBad},
		{"reversed", map[string]any{"keyword": "京都", "from": "2025-05", "to": "2025-04"}, []string{permission}, rangeReversed},
		{"no read permission", map[string]any{"keyword": "京都"}, []string{peopleReadPermission, calendarPermission},
			"令牌缺少 media.read 和 wechat.read，请在桌面端重新复制 MCP 配置"},
	} {
		if got, isErr := callText(t, h, "search_timeline", c.args, c.perms...); got != c.want || !isErr {
			t.Errorf("%s: %q (isError %v), want %q", c.name, got, isErr, c.want)
		}
	}
	if len(f.searchQs) != 0 {
		t.Errorf("a refused call reached the timeline: %+v", f.searchQs)
	}
	if got, isErr := callTextAs(t, h, "u2", "search_timeline", map[string]any{"keyword": "京都"}, permission); got != "时间线只对本节点绑定的账号开放。" || !isErr {
		t.Errorf("another account: %q %v", got, isErr)
	}
}

func TestSearchTimelineIsListed(t *testing.T) {
	h := timelineMCP(t, &fakeTimeline{}, nil)
	for _, c := range []struct {
		perms  []string
		listed bool
	}{
		{[]string{permission}, true},
		{[]string{mediaPermission}, true},
		{[]string{calendarPermission, peopleReadPermission}, false},
	} {
		got := false
		for _, name := range listedTools(t, h, c.perms...) {
			got = got || name == "search_timeline"
		}
		if got != c.listed {
			t.Errorf("%v: listed %v, want %v", c.perms, got, c.listed)
		}
	}
	d := searchTimelineDef()
	wantDesc := "一个关键词同时搜微信消息（含图片里的字和语音转写）、照片里的字和场景标签、视频和录音的转写、地名、人物，命中按天归组、按时间排，每条带打开原文的句柄。" +
		"keyword 必填；可选 sources（数组：chat、photo_text、transcript、place、person，默认令牌能读的全部）、order（desc 默认；找“第一次”时用 asc）、detail（每天最多 20 条，默认 5 条）、limit（天数，默认 20，最多 50）、after（翻页）。" +
		"from/to 可写 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC 3339，只写日期时 to 含当天。" + timelineDescTail
	if d.Description != wantDesc {
		t.Errorf("description =\n%s\nwant\n%s", d.Description, wantDesc)
	}
	if string(d.InputSchema) != `{"type":"object","required":["keyword"],"properties":{"keyword":{"type":"string"},"from":{"type":"string"},"to":{"type":"string"},"sources":{"type":"array","items":{"type":"string","enum":["chat","photo_text","transcript","place","person"]}},"order":{"type":"string","enum":["desc","asc"]},"detail":{"type":"boolean"},"limit":{"type":"integer"},"after":{"type":"string"}}}` {
		t.Errorf("schema = %s", d.InputSchema)
	}
}

// A long answer stops after the last whole day within 6,000 runes and says
// where to go on, counting the days it cut too.
func TestSearchTimelineCutsAtTheBudget(t *testing.T) {
	loc := homeShanghai(t)()
	r := timeline.SearchResult{Status: timeline.Status{State: timeline.StateReady},
		Coverage: timeline.CoverageInfo{From: "2013-09-17", To: "2026-10-09", AllTime: true,
			Wechat: timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", LastDay: "2026-10-09", Days: 4274}},
		DayTotal: 60, Remaining: 10}
	first := time.Date(2025, 1, 1, 9, 0, 0, 0, loc)
	for i := 0; i < 50; i++ {
		at := first.AddDate(0, 0, -i)
		d := timeline.SearchDay{Day: at.Format("2006-01-02"), HitCount: 5}
		for j := 0; j < 5; j++ {
			d.Hits = append(d.Hits, timeline.Hit{Source: timeline.SrcChat, At: at.Add(time.Duration(j) * time.Minute).Unix(),
				ChatID: "1001@chatroom", ChatName: "测试项目群", ChatKind: wechat.ChatGroup, LocalID: int64(i*10 + j),
				Speaker: "测试同事", Snippet: strings.Repeat("京", 60)})
		}
		r.Days = append(r.Days, d)
	}
	q := timeline.SearchQuery{Request: timeline.Request{Owner: "u1", Today: "2026-10-09", Wechat: true}, Keyword: "京",
		Sources: []string{timeline.SrcChat}, Limit: 50}
	text := searchTimelineText(r, q, loc, tlNow)
	if n := utf8.RuneCountInString(text); n > timelineBudget {
		t.Fatalf("%d runes, over %d", n, timelineBudget)
	}
	shown := strings.Count(text, "\n202")
	if shown == 0 || shown == len(r.Days) {
		t.Fatalf("%d days shown of %d", shown, len(r.Days))
	}
	tail := "（还有 " + num(r.Remaining+len(r.Days)-shown) + " 天；继续请传 after=" + r.Days[shown-1].Day + "）\n"
	if !strings.HasSuffix(text, tail) {
		t.Errorf("answer does not end with %q:\n%s", tail, text[len(text)-200:])
	}
}
