package mcp

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/timeline"
)

func TestTimelineNumbersAndDays(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 12345: "12,345", 1234567: "1,234,567", -4321: "-4,321"} {
		if got := num(n); got != want {
			t.Errorf("num(%d) = %q, want %q", n, got, want)
		}
	}
	for _, c := range [][2]string{
		{dayLabel("2026-09-12"), "2026-09-12 周六"},
		{dayLabel("2026-10-09"), "2026-10-09 周五"},
		{shortDay("2026-09-12"), "09-12"},
		{dayRange("2025-04-01", "2025-04-01"), "2025-04-01"},
		{dayRange("2025-04-01", "2025-04-06"), "2025-04-01～04-06"},
		{dayRange("2025-12-29", "2026-01-04"), "2025-12-29～2026-01-04"},
		{mineText(nil), "—"},
		{mineText(new(int)), "0"},
		{durationText(35_000), "35 秒"},
		{durationText(200_000), "3 分 20 秒"},
		{durationText(180_000), "3 分"},
		{durationText(3_720_000), "1 小时 2 分"},
		{durationText(3_600_000), "1 小时"},
		{yearRuns([]int{2009, 2010, 2011, 2012, 2013, 2014, 2015, 2016, 2022}), "2009–2016、2022"},
		{yearRuns([]int{2011}), "2011"},
		{yearRuns([]int{2009, 2011, 2012}), "2009、2011–2012"},
	} {
		if c[0] != c[1] {
			t.Errorf("got %q, want %q", c[0], c[1])
		}
	}
	n := 1234567
	if got := mineText(&n); got != "1,234,567" {
		t.Errorf("mineText = %q", got)
	}
}

// Times are written in the home zone, never in the Mac's.
func TestTimelineClocksUseTheHomeZone(t *testing.T) {
	macZoneNewYork(t)
	loc := homeShanghai(t)()
	sec := time.Date(2026, 9, 12, 0, 12, 0, 0, time.UTC).Unix()
	if got := clockHM(sec, loc); got != "08:12" {
		t.Errorf("clockHM = %q", got)
	}
	if got := instant(sec, loc); got != "2026-09-12T08:12:00+08:00" {
		t.Errorf("instant = %q", got)
	}
	// 18:00 UTC on 8 October is 02:00 on 9 October in Shanghai, still the 8th in New York.
	if got := timelineZoneLine(loc, time.Date(2026, 10, 8, 18, 0, 0, 0, time.UTC)); got != "时间按 Asia/Shanghai（常用时区）切天和显示，今天是 2026-10-09 周五\n" {
		t.Errorf("zone line = %q", got)
	}
}

func TestBuildingLines(t *testing.T) {
	for _, c := range []struct {
		st   timeline.Status
		want string
	}{
		{timeline.Status{State: timeline.StateReady}, ""},
		{timeline.Status{State: timeline.StateBuilding, DoneFrom: "2019-04", Reason: "new"}, "时间线正在整理，目前完成到 2019-04；更早的微信还没算进来\n"},
		{timeline.Status{State: timeline.StateBuilding, Reason: "self"}, "时间线正在整理，微信部分还没开始\n"},
		{timeline.Status{State: timeline.StateBuilding, DoneFrom: "2026-08", Reason: "zone"}, "常用时区已改为 Asia/Tokyo，时间线正在按新时区重新整理，目前完成到 2026-08\n"},
		{timeline.Status{State: timeline.StateBuilding, Reason: "zone"}, "常用时区已改为 Asia/Tokyo，时间线正在按新时区重新整理，微信部分还没开始\n"},
		{timeline.Status{State: "error", DoneFrom: "2019-04", Error: "disk I/O error"}, "时间线整理出错（disk I/O error），1 小时后重试；已整理的部分照常可查\n"},
	} {
		if got := buildingLine(c.st, "Asia/Tokyo"); got != c.want {
			t.Errorf("%+v: %q, want %q", c.st, got, c.want)
		}
	}
}

// Contract §8.2: the first row that applies, then the body and its notes.
func TestCoverageEntryRows(t *testing.T) {
	macZoneNewYork(t)
	loc := homeShanghai(t)()
	sept := timeline.CoverageInfo{From: "2026-09-01", To: "2026-09-30"}
	all := timeline.CoverageInfo{From: "2009-10-10", To: "2026-10-09", AllTime: true, SparseYears: []int{2009, 2010, 2022}}
	wx := timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", LastDay: "2026-10-08", Days: 30, TotalDays: 4274}
	off := wx
	off.State, off.SyncedAt = timeline.SourceOff, time.Date(2026, 10, 8, 14, 10, 0, 0, time.UTC).Unix()
	for _, c := range []struct {
		name  string
		src   string
		sc    timeline.SourceCoverage
		ci    timeline.CoverageInfo
		has   bool
		extra []string
		want  string
	}{
		{"1 no permission", "微信", wx, sept, false, nil, "微信 未计入（令牌缺少 wechat.read）"},
		{"2 error", "微信", timeline.SourceCoverage{State: timeline.SourceError, FirstDay: "2013-09-17"}, sept, true, nil, "微信 暂时读不到（出错，稍后重试）"},
		{"3 calendar never synced", "日程", timeline.SourceCoverage{State: timeline.SourceEmpty}, sept, true, nil, "日程 还没有同步过"},
		{"4 never on this node", "微信", timeline.SourceCoverage{State: timeline.SourceOff}, sept, true, nil, "微信 本机没有记录"},
		{"4 no data yet", "录音", timeline.SourceCoverage{State: timeline.SourceEmpty}, sept, true, nil, "录音 0 天有"},
		{"5 before the first day", "微信", wx, timeline.CoverageInfo{From: "2012-01-01", To: "2012-12-31"}, true, nil, "微信 0 天有（记录从 2013-09-17 开始）"},
		{"6 after the last day, not running", "微信", off, timeline.CoverageInfo{From: "2026-10-09", To: "2026-10-09"}, true, nil, "微信 0 天有（记录截至 2026-10-08）"},
		{"7 short", "微信", wx, sept, true, nil, "微信 30 天有"},
		{"7 short, starts inside", "微信", wx, timeline.CoverageInfo{From: "2013-09-01", To: "2013-09-30"}, true, nil, "微信 30 天有（记录从 2013-09-17 开始）"},
		{"7 long", "微信", wx, all, true, nil, "微信 2013-09-17 起 30 天有"},
		{"7 partial", "微信", timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", LastDay: "2026-10-08", Days: 28, Partial: true}, sept, true, nil, "微信 28 天有（部分未整理）"},
		// While building, FirstDay is the oldest built day (2019-04-01 here),
		// not where WeChat starts: a partial entry names no start date.
		{"partial, wholly before the built months", "微信", timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2019-04-01", LastDay: "2026-10-08", Partial: true}, timeline.CoverageInfo{From: "2015-01-01", To: "2015-12-31"}, true, nil, "微信 0 天有（部分未整理）"},
		{"partial, nothing built yet", "微信", timeline.SourceCoverage{State: timeline.SourceEmpty, Partial: true}, sept, true, nil, "微信 0 天有（部分未整理）"},
		{"partial, all time", "微信", timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2019-04-01", LastDay: "2026-10-08", Days: 1200, Partial: true}, all, true, nil, "微信 1,200 天有（部分未整理）"},
		{"partial, starts before the oldest built day", "微信", timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2019-04-01", LastDay: "2026-10-08", Days: 20, Partial: true}, timeline.CoverageInfo{From: "2019-03-01", To: "2019-04-30"}, true, nil, "微信 20 天有（部分未整理）"},
		{"partial, not running", "微信", timeline.SourceCoverage{State: timeline.SourceOff, FirstDay: "2019-04-01", LastDay: "2026-10-08", SyncedAt: off.SyncedAt, Days: 2, Partial: true}, timeline.CoverageInfo{From: "2015-01-01", To: "2026-10-09"}, true, nil, "微信 2 天有（部分未整理；同步没在运行，记录截至 2026-10-08 22:10）"},
		{"partial, never on this node", "微信", timeline.SourceCoverage{State: timeline.SourceOff, Partial: true}, sept, true, nil, "微信 本机没有记录"},
		{"7 not running", "微信", off, timeline.CoverageInfo{From: "2026-10-01", To: "2026-10-09"}, true, nil, "微信 30 天有（同步没在运行，记录截至 2026-10-08 22:10）"},
		{"7 not running, never synced", "微信", timeline.SourceCoverage{State: timeline.SourceOff, FirstDay: "2013-09-17", LastDay: "2026-10-08", Days: 2}, timeline.CoverageInfo{From: "2026-10-01", To: "2026-10-09"}, true, nil, "微信 2 天有（同步没在运行，记录截至 2026-10-08）"},
		{"7 extra first", "微信", timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", Days: 3}, timeline.CoverageInfo{From: "2013-01-01", To: "2013-12-31"}, true, []string{"只用来算和 妈妈 的私聊"}, "微信 3 天有（只用来算和 妈妈 的私聊；记录从 2013-09-17 开始）"},
		{"partial, extra first", "微信", timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2019-04-01", Partial: true}, timeline.CoverageInfo{From: "2013-01-01", To: "2013-12-31"}, true, []string{"只用来算和 妈妈 的私聊"}, "微信 0 天有（只用来算和 妈妈 的私聊；部分未整理）"},
		{"7 photo sparse years", "照片", timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2009-10-10", Days: 1831}, all, true, nil, "照片 2009-10-10 起 1,831 天有（照片很少的年份：2009–2010、2022）"},
		{"7 sparse years only for 照片", "转写", timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2020-01-05", Days: 61}, all, true, nil, "转写 2020-01-05 起 61 天有"},
	} {
		perm := permission
		switch c.src {
		case "日程":
			perm = calendarPermission
		case "照片", "转写", "录音":
			perm = mediaPermission
		}
		if got := coverageEntry(c.src, c.sc, c.ci, perm, c.has, loc, c.extra...); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCoverageLineAndPeopleSuffix(t *testing.T) {
	macZoneNewYork(t)
	loc := homeShanghai(t)()
	ci := timeline.CoverageInfo{From: "2026-09-01", To: "2026-09-30",
		Photo:      timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2009-10-10", Days: 22},
		Wechat:     timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2013-09-17", Days: 30},
		Transcript: timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2020-01-05", Days: 6},
		Recording:  timeline.SourceCoverage{State: timeline.SourceOK, FirstDay: "2024-05-01", Days: 1},
		Calendar:   timeline.SourceCoverage{State: timeline.SourceEmpty},
	}
	all := timeline.Request{Media: true, Wechat: true, People: true, Calendar: true}
	want := "来源覆盖（2026-09-01～2026-09-30，共 30 天）：照片 22 天有 · 微信 30 天有 · 转写 6 天有 · 录音 1 天有 · 日程 还没有同步过\n"
	if got := coverageLine(ci, all, loc); got != want {
		t.Errorf("line =\n%q\nwant\n%q", got, want)
	}
	media := timeline.Request{Media: true}
	want = "来源覆盖（2026-09-01～2026-09-30，共 30 天）：照片 22 天有 · 微信 未计入（令牌缺少 wechat.read） · 转写 6 天有 · 录音 1 天有 · 日程 未计入（令牌缺少 calendar.read）\n"
	if got := coverageLine(ci, media, loc); got != want {
		t.Errorf("media-only line =\n%q\nwant\n%q", got, want)
	}
	for _, c := range []struct {
		people timeline.SourceCoverage
		req    timeline.Request
		want   string
	}{
		{timeline.SourceCoverage{State: timeline.SourceOff, Note: "人物识别已关闭"}, all, " · 人物识别已关闭"},
		{timeline.SourceCoverage{State: timeline.SourceError}, all, " · 人物暂时读不到（出错，稍后重试）"},
		{timeline.SourceCoverage{State: timeline.SourceOK, Note: "人物识别进行中（1,200/3,400）"}, all, " · 人物识别进行中（1,200/3,400）"},
		{timeline.SourceCoverage{State: timeline.SourceOK}, all, ""},
		{timeline.SourceCoverage{State: timeline.SourceOff}, media, ""},
	} {
		ci.People = c.people
		if got := peopleSuffix(c.people, c.req); got != c.want {
			t.Errorf("%+v: %q, want %q", c.people, got, c.want)
		}
	}
	ci.AllTime = true
	if got := coverageLine(ci, media, loc); !strings.HasPrefix(got, "来源覆盖（全部时间）：照片 2026-09-01 起 22 天有 · ") {
		t.Errorf("all time line = %q", got)
	}
}

func TestFitBlocksCutsAtWholeBlocks(t *testing.T) {
	block := strings.Repeat("字", 1999) + "\n" // 2,000 runes
	tail := func(shown int) string { return "tail " + num(shown) + "\n" }
	got := fitBlocks("H\n", []string{block, block, block, block}, tail)
	if want := "H\n" + block + block + "tail 2\n"; got != want {
		t.Errorf("cut after %d runes, want 2 blocks", utf8.RuneCountInString(got))
	}
	huge := strings.Repeat("字", 7000) + "\n"
	if got := fitBlocks("H\n", []string{huge, block}, tail); got != "H\n"+huge+"tail 1\n" {
		t.Error("the first block must always be shown")
	}
	if got := fitBlocks("H\n", nil, tail); got != "H\ntail 0\n" {
		t.Errorf("no blocks: %q", got)
	}
}

func TestTimelineArgs(t *testing.T) {
	macZoneNewYork(t)
	loc := homeShanghai(t)()
	for _, c := range []struct {
		args              map[string]any
		from, to, wantMsg string
	}{
		{map[string]any{}, "", "", ""},
		{map[string]any{"from": "2025", "to": "2025-04"}, "2025-01-01", "2025-04-30", ""},
		{map[string]any{"to": "2025-06-10T23:30:00Z"}, "", "2025-06-11", ""},
		{map[string]any{"from": "2025-13"}, "", "", rangeFromBad},
		{map[string]any{"from": "2025-05-02", "to": "2025-05-01"}, "", "", rangeReversed},
	} {
		from, to, msg := timelineDays(c.args, loc)
		if from != c.from || to != c.to || msg != c.wantMsg {
			t.Errorf("%v: %q %q %q, want %q %q %q", c.args, from, to, msg, c.from, c.to, c.wantMsg)
		}
	}
	perms := map[string]bool{mediaPermission: true, peopleReadPermission: true, calendarPermission: true}
	if got := timelineRequest(perms, "u1", "2026-10-09"); got != (timeline.Request{Owner: "u1", Today: "2026-10-09", Media: true, People: true, Calendar: true}) {
		t.Errorf("timelineRequest = %+v", got)
	}

	people := &fakePeople{resolve: map[string]faces.Resolution{
		"妈妈": {Key: "p-a1111111-1111-4111-8111-111111111111", Label: "测试妈妈"},
		"#3": {Key: "g-3", Label: "未命名 #3"},
	}}
	tc := timelineCtx{people: people, req: timeline.Request{Owner: "u1", People: true}}
	if id, label, msg, err := personArg(tc, "妈妈"); id != "a1111111-1111-4111-8111-111111111111" || label != "测试妈妈" || msg != "" || err != nil {
		t.Errorf("personArg 妈妈 = %q %q %q %v", id, label, msg, err)
	}
	for _, c := range []struct {
		tc   timelineCtx
		raw  string
		want string
	}{
		{tc, "#3", "“未命名 #3”还没有起名；时间线只按起了名的人物整理，请先在桌面端“人物”页面起名"},
		{tc, "路人", notFoundText("路人")},
		{timelineCtx{people: people, req: timeline.Request{Owner: "u1"}}, "妈妈", "令牌缺少 people.read，请在桌面端重新复制 MCP 配置"},
		{timelineCtx{req: timeline.Request{Owner: "u1", People: true}}, "妈妈", "本节点没有开启人物识别"},
	} {
		if id, _, msg, err := personArg(c.tc, c.raw); id != "" || msg != c.want || err != nil {
			t.Errorf("personArg %q = %q %q %v, want %q", c.raw, id, msg, err, c.want)
		}
	}

	store := newTestStore(t)
	wtc := timelineCtx{wc: store, req: timeline.Request{Owner: "u1", Wechat: true}}
	if id, msg, err := chatArg(wtc, "老王"); id != "wxid_friend" || msg != "" || err != nil {
		t.Errorf("chatArg 老王 = %q %q %v", id, msg, err)
	}
	for _, c := range []struct {
		tc   timelineCtx
		want string
	}{
		{timelineCtx{wc: store, req: timeline.Request{Owner: "u1"}}, "令牌缺少 wechat.read，请在桌面端重新复制 MCP 配置"},
		{timelineCtx{req: timeline.Request{Owner: "u1", Wechat: true}}, "微信同步未开启"},
		{wtc, `找不到会话 "nobody"。`},
	} {
		raw := "老王"
		if c.want == `找不到会话 "nobody"。` {
			raw = "nobody"
		}
		if id, msg, err := chatArg(c.tc, raw); id != "" || msg != c.want || err != nil {
			t.Errorf("chatArg %q = %q %q %v, want %q", raw, id, msg, err, c.want)
		}
	}
	if !reflect.DeepEqual(people.calls, []string{"Resolve 妈妈", "Resolve #3", "Resolve 路人"}) {
		t.Errorf("people calls = %v (no Resolve without people.read)", people.calls)
	}
}
