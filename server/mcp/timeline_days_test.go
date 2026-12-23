package mcp

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/timeline"
	"github.com/lee7282007/rwc/server/wechat"
)

// daysZoneLine is the first line of every answer at tlNow (Task 6's clock:
// Friday 2026-10-09, 10:00 in Shanghai).
const daysZoneLine = "时间按 Asia/Shanghai（常用时区）切天和显示，今天是 2026-10-09 周五\n"

var (
	daysAllReq    = timeline.Request{Owner: "u1", Today: "2026-10-09", Media: true, Wechat: true, People: true, Calendar: true}
	daysWechatReq = timeline.Request{Owner: "u1", Today: "2026-10-09", Wechat: true}
	daysMediaReq  = timeline.Request{Owner: "u1", Today: "2026-10-09", Media: true}
)

func daysBool(b bool) *bool { return &b }

// dayToolsMCP is Task 6's timelineMCP with a WeChat store (nil for none):
// the timeline tools over f at tlNow, home Shanghai, the Mac on New York time.
func dayToolsMCP(t *testing.T, f *fakeTimeline, people People, wc *wechat.Store) http.Handler {
	t.Helper()
	macZoneNewYork(t)
	saved := timelineNow
	timelineNow = func() time.Time { return tlNow }
	t.Cleanup(func() { timelineNow = saved })
	return NewHandler(Deps{Wechat: wc, Media: Media{Timeline: f, People: people}, Secret: testSecret, Home: homeShanghai(t)})
}

func TestListDaysText(t *testing.T) {
	loc := homeShanghai(t)()
	at := func(day, h, m int) int64 { return time.Date(2026, 9, day, h, m, 0, 0, loc).Unix() }
	cov := timeline.CoverageInfo{From: "2026-09-27", To: "2026-09-30",
		Photo:      timeline.SourceCoverage{State: "ok", FirstDay: "2020-01-01", LastDay: "2026-10-08", Days: 2},
		Wechat:     timeline.SourceCoverage{State: "ok", FirstDay: "2013-09-17", LastDay: "2026-10-09", Days: 3},
		Transcript: timeline.SourceCoverage{State: "ok", FirstDay: "2017-05-02", LastDay: "2026-10-01", Days: 1},
		Recording:  timeline.SourceCoverage{State: "empty"},
		Calendar:   timeline.SourceCoverage{State: "empty"},
		People:     timeline.SourceCoverage{State: "ok"}}
	coverage := "来源覆盖（2026-09-27～2026-09-30，共 4 天）：照片 2 天有 · 微信 3 天有 · 转写 1 天有 · 录音 0 天有 · 日程 还没有同步过\n"
	building := timeline.CoverageInfo{From: "2026-09-26", To: "2026-10-01",
		Wechat: timeline.SourceCoverage{State: "ok", FirstDay: "2013-09-17", Days: 1, Partial: true}}
	buildingCoverage := "来源覆盖（2026-09-26～2026-10-01，共 6 天）：照片 未计入（令牌缺少 media.read） · 微信 1 天有（部分未整理） · " +
		"转写 未计入（令牌缺少 media.read） · 录音 未计入（令牌缺少 media.read） · 日程 未计入（令牌缺少 calendar.read）\n"
	ready := timeline.Status{State: "ready"}
	for name, c := range map[string]struct {
		res  timeline.DaysResult
		q    timeline.DaysQuery
		want string
	}{
		"plain rows": {
			res: timeline.DaysResult{Status: ready, Coverage: cov, Remaining: 6, Rows: []timeline.DayRow{
				{Day: "2026-09-30", PhotoShots: 12, Moments: 1, City: "上海市", Transcripts: 1, People: []string{"女儿"},
					Wx: timeline.WxCounts{Total: 642, Private: 210, Group: 432, PrivateChats: 8, GroupChats: 11, Mine: tlInt(160)}},
				{Day: "2026-09-29", Wx: timeline.WxCounts{Total: 1488, Private: 120, Group: 1368, PrivateChats: 6, GroupChats: 9}},
				{Day: "2026-09-28", Trip: &timeline.TripRef{Start: "2026-09-27", End: "2026-09-29", Place: "浙江省·杭州市"},
					PhotoShots: 61, Moments: 3, City: "浙江省·杭州市", Recordings: 1, Events: 2, People: []string{"老婆", "女儿"}},
				{Day: "2026-09-27", None: true},
			}},
			q: timeline.DaysQuery{Request: daysAllReq},
			want: daysZoneLine + coverage +
				"2026-09-30 周三  照片 12 张（1 个时刻）上海市 · 微信 642 条（私聊 8 个会话 210 条，群 11 个 432 条；你发 160） · 转写 1  人物：女儿\n" +
				"2026-09-29 周二  微信 1,488 条（私聊 6 个会话 120 条，群 9 个 1,368 条；你发 —）\n" +
				"2026-09-28 周一  [旅行 2026-09-27～09-29 浙江省·杭州市] 照片 61 张（3 个时刻）浙江省·杭州市 · 录音 1 · 日程 2（计划）  人物：老婆、女儿\n" +
				"2026-09-27 周日  没有任何记录\n" +
				"（还有 6 天；继续请传 after=2026-09-27）\n",
		},
		"detail": {
			res: timeline.DaysResult{Status: ready, Coverage: cov, Rows: []timeline.DayRow{{
				Day: "2026-09-30", PhotoShots: 23, Moments: 2, City: "上海市",
				Wx: timeline.WxCounts{Total: 180, Private: 120, Group: 60, PrivateChats: 2, GroupChats: 1, Mine: tlInt(61)},
				TopChats: []timeline.ChatCount{
					{ChatID: "wxid_test_wife", Name: "老婆", Kind: wechat.ChatPrivate, Total: 120, Mine: tlInt(51)},
					{ChatID: "1001@chatroom", Name: "家族群", Kind: wechat.ChatGroup, Total: 60, Mine: tlInt(10)},
				},
				MomentList: []timeline.MomentBrief{
					{StartAt: at(30, 9, 3), Place: "上海市·徐汇区·徐家汇公园", Shots: 18},
					{StartAt: at(30, 15, 20), Shots: 5},
				},
			}}},
			q: timeline.DaysQuery{Request: daysAllReq, Detail: true},
			want: daysZoneLine + coverage +
				"2026-09-30 周三  照片 23 张（2 个时刻）上海市 · 微信 180 条（私聊 2 个会话 120 条，群 1 个 60 条；你发 61）\n" +
				"    聊得最多：老婆 120 条、家族群 60 条（你说了 10）\n" +
				"    时刻：09:03 上海市·徐汇区·徐家汇公园 18 张、15:20 5 张\n",
		},
		"chat rows": {
			res: timeline.DaysResult{Status: ready, Coverage: cov, Rows: []timeline.DayRow{
				{Day: "2026-09-30", Chat: &timeline.DayChat{Name: "老婆", Kind: wechat.ChatPrivate, Total: 120, Mine: tlInt(51),
					Big: 3, Small: 2, FirstAt: at(30, 8, 12), LastAt: at(30, 22, 40)}},
				{Day: "2026-09-29", Chat: &timeline.DayChat{Name: "家族群", Kind: wechat.ChatGroup, Total: 23, Mine: tlInt(5),
					Small: 1, FirstAt: at(29, 9, 15), LastAt: at(29, 23, 40)}},
				{Day: "2026-09-28", Chat: &timeline.DayChat{Name: "老婆", Kind: wechat.ChatPrivate, Total: 30,
					Big: 2, FirstAt: at(28, 10, 0), LastAt: at(28, 11, 0)}},
			}},
			q: timeline.DaysQuery{Request: daysAllReq, ChatID: "wxid_test_wife"},
			want: daysZoneLine + coverage +
				"2026-09-30 周三  与 老婆：私聊 120 条（你发 51），3 段对话 + 零星 2 段，08:12–22:40\n" +
				"2026-09-29 周二  与 家族群：群聊 23 条（你说了 5），零星 1 段，09:15–23:40\n" +
				"2026-09-28 周一  与 老婆：私聊 30 条（你发 —），2 段对话，10:00–11:00\n",
		},
		"person rows": {
			res: timeline.DaysResult{Status: ready, Coverage: cov, Rows: []timeline.DayRow{
				{Day: "2026-09-30", Person: &timeline.PersonDay{Label: "妈妈", PhotoShots: 4, Moments: 1, Private: 36, PrivateMine: tlInt(12)}},
				{Day: "2026-09-29", Person: &timeline.PersonDay{Label: "妈妈", Private: 8, PrivateMine: tlInt(3)}},
				{Day: "2026-09-28", Person: &timeline.PersonDay{Label: "妈妈", PhotoShots: 2, Moments: 1}},
			}},
			q: timeline.DaysQuery{Request: daysAllReq, PersonID: "a1111111-1111-4111-8111-111111111111"},
			want: daysZoneLine + coverage +
				"2026-09-30 周三  妈妈：照片 4 张（1 个时刻） · 私聊 36 条（你发 12）\n" +
				"2026-09-29 周二  妈妈：私聊 8 条（你发 3）\n" +
				"2026-09-28 周一  妈妈：照片 2 张（1 个时刻）\n",
		},
		"while the WeChat side builds": {
			res: timeline.DaysResult{Status: timeline.Status{State: "building", DoneFrom: "2026-10"}, Coverage: building,
				UnbuiltBefore: "2026-09", Rows: []timeline.DayRow{
					{Day: "2026-10-01", Wx: timeline.WxCounts{Total: 5, Private: 5, PrivateChats: 1, Mine: tlInt(2)}},
				}},
			q: timeline.DaysQuery{Request: daysWechatReq},
			want: daysZoneLine + buildingCoverage +
				"时间线正在整理，目前完成到 2026-10；更早的微信还没算进来\n" +
				"2026-10-01 周四  微信 5 条（私聊 1 个会话 5 条，群 0 个 0 条；你发 2）\n" +
				"2026-09 及更早的天还没整理完\n",
		},
		"a WeChat-only rebuild before its first month": {
			res: timeline.DaysResult{Status: timeline.Status{State: "building", Reason: "self"}, Coverage: building,
				UnbuiltBefore: "2026-10"},
			q: timeline.DaysQuery{Request: daysWechatReq},
			want: daysZoneLine + buildingCoverage +
				"时间线正在整理，微信部分还没开始\n" +
				"这段时间没有符合条件的天。\n" +
				"2026-10 及更早的天还没整理完\n",
		},
	} {
		if got := listDaysText(c.res, c.q, loc, tlNow); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.want)
		}
	}
}

// A long page is cut at a whole day within the budget, and the paging line
// continues after the last day shown.
func TestListDaysFitsTheBudget(t *testing.T) {
	loc := homeShanghai(t)()
	var names []string
	for i := 0; i < 40; i++ {
		names = append(names, fmt.Sprintf("测试人物%02d", i))
	}
	res := timeline.DaysResult{Status: timeline.Status{State: "ready"}, Remaining: 5,
		Coverage: timeline.CoverageInfo{From: "2026-06-01", To: "2026-09-08"}}
	for i := 0; i < 100; i++ {
		day := time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -i).Format(timeline.DayLayout)
		res.Rows = append(res.Rows, timeline.DayRow{Day: day, PhotoShots: 3, Moments: 1, People: names})
	}
	got := listDaysText(res, timeline.DaysQuery{Request: daysMediaReq}, loc, tlNow)
	if n := utf8.RuneCountInString(got); n > timelineBudget {
		t.Fatalf("%d runes, over the budget", n)
	}
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	shown, last := 0, ""
	for _, l := range lines {
		if strings.HasPrefix(l, "2026-") {
			shown++
			last = l[:10]
		}
	}
	want := fmt.Sprintf("（还有 %d 天；继续请传 after=%s）", 100+5-shown, last)
	if shown == 0 || shown == 100 || lines[len(lines)-1] != want {
		t.Errorf("shown %d, last line %q, want %q", shown, lines[len(lines)-1], want)
	}
}

func TestGetDayText(t *testing.T) {
	loc := homeShanghai(t)()
	at := func(day, h, m int) int64 { return time.Date(2026, 9, day, h, m, 0, 0, loc).Unix() }
	has := func(name string) timeline.DaySource { return timeline.DaySource{Name: name, Status: "has"} }
	none := func(name string) timeline.DaySource { return timeline.DaySource{Name: name, Status: "none"} }
	full := timeline.DayResult{
		Status: timeline.Status{State: "ready"}, Day: "2026-09-28",
		Summary: timeline.DayRow{Day: "2026-09-28", PhotoShots: 23, Moments: 2, Transcripts: 2, Recordings: 1, Events: 2,
			Wx: timeline.WxCounts{Total: 512, Private: 140, Group: 372, PrivateChats: 6, GroupChats: 9, Mine: tlInt(98)}},
		Places: []string{"浙江省·杭州市·西湖区"}, People: []string{"老婆", "女儿"},
		Trip: &timeline.TripRef{Start: "2026-09-27", End: "2026-09-29", Place: "浙江省·杭州市"}, TripDayN: 2,
		Sources:  []timeline.DaySource{has("照片"), has("微信"), has("转写"), has("录音"), has("日程")},
		Coverage: timeline.CoverageInfo{People: timeline.SourceCoverage{State: "ok"}},
		Entries: []timeline.Entry{
			{Kind: timeline.EntryAllDayEvent, Event: &personal.Event{ID: 3, Title: "国庆调休", AllDay: true,
				StartDate: "2026-09-28", EndDate: "2026-09-28", TimeZone: "Asia/Shanghai"}},
			{Kind: timeline.EntryPrivate, StartAt: at(27, 23, 40), EndAt: at(28, 0, 20), FromPrevDay: true,
				ChatID: "wxid_test_wife", ChatName: "老婆", Total: 6, Mine: tlInt(2), FirstMine: daysBool(false),
				Kinds: map[string]int{"voice": 1}, FirstLocalID: 40, LastLocalID: 45},
			{Kind: timeline.EntryGroup, StartAt: at(28, 0, 10), EndAt: at(28, 23, 50), ChatID: "1001@chatroom",
				ChatName: "家族群", Total: 23, Mine: tlInt(5)},
			{Kind: timeline.EntryPrivate, StartAt: at(28, 8, 12), EndAt: at(28, 8, 40), ChatID: "wxid_test_mom",
				ChatName: "王芳", Persons: []string{"妈妈"}, Total: 26, Mine: tlInt(11), FirstMine: daysBool(true),
				Kinds:         map[string]int{"image": 2, "voice": 3, "call": 1, "app": 1},
				LibraryPhotos: []string{"photo-a", "photo-b"}, FirstLocalID: 101, LastLocalID: 126},
			{Kind: timeline.EntryMoment, StartAt: at(28, 9, 3), EndAt: at(28, 11, 40), Total: 60, Shots: 18, Videos: 2,
				Place: "浙江省·杭州市·西湖区·断桥残雪", People: []string{"老婆", "女儿"}, CoverID: "photo-c",
				PhotoIDs: []string{"photo-c", "photo-d"}},
			{Kind: timeline.EntryVideo, StartAt: at(28, 10, 21), EndAt: at(28, 10, 21), MediaID: "video-e",
				DurationMs: 35000, Chars: 120},
			{Kind: timeline.EntryEvent, StartAt: at(28, 14, 0), EndAt: at(28, 15, 0), Event: &personal.Event{ID: 12,
				Title: "项目评审", Location: "会议室 3", TimeZone: "Asia/Tokyo",
				Start: time.Unix(at(28, 14, 0), 0).UTC(), End: time.Unix(at(28, 15, 0), 0).UTC()}},
			{Kind: timeline.EntryRecording, StartAt: at(28, 21, 30), EndAt: at(28, 21, 30), MediaID: "rec-f",
				DurationMs: 19000, Chars: 42, Transcribed: true, LocalOffsetMin: tlInt(540)},
		},
		Total: 8, SmallChats: 4, SmallMessages: 9,
	}
	recordings := timeline.DayResult{
		Status: timeline.Status{State: "error", Error: "磁盘已满"}, Day: "2026-09-28",
		Summary: timeline.DayRow{Day: "2026-09-28", Recordings: 2},
		Sources: []timeline.DaySource{none("照片"), {Name: "微信", Status: "missing", Perm: "wechat.read"},
			none("转写"), has("录音"), {Name: "日程", Status: "missing", Perm: "calendar.read"}},
		Coverage: timeline.CoverageInfo{People: timeline.SourceCoverage{State: "off"}},
		Entries: []timeline.Entry{
			{Kind: timeline.EntryMoment, StartAt: at(28, 8, 0), EndAt: at(28, 8, 0), Total: 1, Shots: 1, CoverID: "photo-z"},
			{Kind: timeline.EntryRecording, StartAt: at(28, 9, 0), EndAt: at(28, 9, 0), MediaID: "rec-g", DurationMs: 200000},
			{Kind: timeline.EntryRecording, StartAt: at(28, 10, 0), EndAt: at(28, 10, 0), MediaID: "rec-h",
				DurationMs: 3720000, Transcribed: true},
			{Kind: timeline.EntryMoment, StartAt: at(28, 23, 30), EndAt: at(29, 0, 40), ToNextDay: true, Total: 4, Shots: 3,
				Place: "上海市·黄浦区·人民广场", CoverID: "photo-y"},
		},
		Total: 12, SmallChats: 3, SmallMessages: 7,
	}
	early := timeline.DayResult{
		Status: timeline.Status{State: "ready"}, Day: "2012-05-03", Summary: timeline.DayRow{Day: "2012-05-03", None: true},
		Sources: []timeline.DaySource{none("照片"), {Name: "微信", Status: "before", Since: "2013-09-17"},
			{Name: "转写", Status: "before", Since: "2017-05-02"}, {Name: "录音", Status: "before", Since: "2026-09-24"},
			{Name: "日程", Status: "never"}},
	}
	empty := timeline.DayResult{
		Status: timeline.Status{State: "ready"}, Day: "2026-09-14", Summary: timeline.DayRow{Day: "2026-09-14", None: true},
		Sources: []timeline.DaySource{none("照片"), none("微信"), none("转写"), none("录音"), {Name: "日程", Status: "never"}},
	}
	for name, c := range map[string]struct {
		res  timeline.DayResult
		q    timeline.DayQuery
		want string
	}{
		"a full day with detail": {full, timeline.DayQuery{Request: daysAllReq, Day: "2026-09-28", Detail: true},
			daysZoneLine +
				"2026-09-28 周一  照片 23 张（2 个时刻） · 微信 512 条（私聊 6 个会话 140 条，群 9 个 372 条；你发 98） · 转写 2 · 录音 1 · 日程 2（计划）\n" +
				"这天在旅行中：2026-09-27～09-29 浙江省·杭州市（第 2 天）\n" +
				"来源覆盖：照片、微信、转写、录音、日程这天有记录\n" +
				"地点：浙江省·杭州市·西湖区；人物：老婆、女儿\n" +
				"[全天] 日程（计划）：国庆调休\n" +
				"    → get_event id=ev3\n" +
				"[前一天 23:40–00:20] 私聊 老婆：6 条，你说了 2 条，对方先说；语音 1；消息 #40–#45\n" +
				"    → get_messages chat=wxid_test_wife from=2026-09-27T23:40:00+08:00 to=2026-09-28T00:20:00+08:00\n" +
				"[00:10–23:50] 群 家族群：23 条，你说了 5 条\n" +
				"    → get_messages chat=1001@chatroom from=2026-09-28 to=2026-09-28\n" +
				"[08:12–08:40] 私聊 王芳（人物：妈妈）：26 条，你说了 11 条，你先说；图片 2、语音 3、链接或文件 1、通话 1 次；相册里的照片 2 张：photo-a、photo-b；消息 #101–#126\n" +
				"    → get_messages chat=wxid_test_mom from=2026-09-28T08:12:00+08:00 to=2026-09-28T08:40:00+08:00\n" +
				"[09:03–11:40] 照片 18 张（含视频 2） 浙江省·杭州市·西湖区·断桥残雪  人物：老婆、女儿  封面 photo-c\n" +
				"    → search_photos from=2026-09-28T09:03:00+08:00 to=2026-09-28T11:40:00+08:00；单张用 get_photo\n" +
				"    照片：photo-c、photo-d（共 60 张，列出前 50）\n" +
				"[10:21] 视频转写 video-e：35 秒，120 字\n" +
				"    → get_transcript id=video-e\n" +
				"[14:00–15:00] 日程（计划）：项目评审 @会议室 3（日程时区 Asia/Tokyo，当地 2026-09-28 15:00–16:00）\n" +
				"    → get_event id=ev12\n" +
				"[21:30] 录音 rec-f：19 秒，已转写 42 字（当地 22:30）\n" +
				"    → get_transcript id=rec-f kind=recording\n" +
				"另有零星消息：私聊 4 个会话共 9 条（每段不到 5 条，未列出；list_chats from=2026-09-28 to=2026-09-28 sort=messages 可看是哪些会话）\n"},
		"a later page of a media-only day": {recordings, timeline.DayQuery{Request: daysMediaReq, Day: "2026-09-28", Start: 2},
			daysZoneLine +
				"2026-09-28 周一  照片 0 张（0 个时刻） · 转写 0 · 录音 2\n" +
				"来源覆盖：录音这天有记录；照片、转写这天没有；微信未计入（令牌缺少 wechat.read）；日程未计入（令牌缺少 calendar.read）\n" +
				"时间线整理出错（磁盘已满），1 小时后重试；已整理的部分照常可查\n" +
				"[08:00] 照片 1 张  封面 photo-z\n" +
				"    → search_photos from=2026-09-28T08:00:00+08:00 to=2026-09-28T08:00:00+08:00；单张用 get_photo\n" +
				"[09:00] 录音 rec-g：3 分 20 秒，还没转写\n" +
				"    → get_transcript id=rec-g kind=recording\n" +
				"[10:00] 录音 rec-h：1 小时 2 分，已转写，没有说话内容\n" +
				"    → get_transcript id=rec-h kind=recording\n" +
				"[23:30–次日 00:40] 照片 3 张 上海市·黄浦区·人民广场  封面 photo-y\n" +
				"    → search_photos from=2026-09-28T23:30:00+08:00 to=2026-09-29T00:40:00+08:00；单张用 get_photo\n" +
				"（共 12 条，这页是第 3–6 条；继续请传 start=6）\n"},
		"a day before most records": {early, timeline.DayQuery{Request: daysAllReq, Day: "2012-05-03"},
			daysZoneLine +
				"2012-05-03 周四  这天没有任何记录（微信记录从 2013-09-17 开始；转写记录从 2017-05-02 开始；录音记录从 2026-09-24 开始；照片这天没有）\n" +
				"来源覆盖：照片这天没有；微信不在记录范围内（记录从 2013-09-17 开始）；转写不在记录范围内（记录从 2017-05-02 开始）；录音不在记录范围内（记录从 2026-09-24 开始）；日程还没有同步过\n"},
		"a day without any record": {empty, timeline.DayQuery{Request: daysAllReq, Day: "2026-09-14"},
			daysZoneLine +
				"2026-09-14 周一  这天没有任何记录（照片、微信、转写都没有数据；没有记录不代表没发生什么）\n" +
				"来源覆盖：照片、微信、转写、录音这天没有；日程还没有同步过\n"},
	} {
		if got := getDayText(c.res, c.q, loc, tlNow); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.want)
		}
	}
}

func TestDayCoverageLineGroups(t *testing.T) {
	for name, c := range map[string]struct {
		res  timeline.DayResult
		req  timeline.Request
		want string
	}{
		"unbuilt, error, missing, people off": {
			res: timeline.DayResult{Sources: []timeline.DaySource{
				{Name: "照片", Status: "missing", Perm: "media.read"}, {Name: "微信", Status: "unbuilt"},
				{Name: "转写", Status: "missing", Perm: "media.read"}, {Name: "录音", Status: "missing", Perm: "media.read"},
				{Name: "日程", Status: "error"}},
				Coverage: timeline.CoverageInfo{People: timeline.SourceCoverage{State: "off"}}},
			req:  timeline.Request{Owner: "u1", Wechat: true, People: true, Calendar: true},
			want: "来源覆盖：微信这天还没整理；日程暂时读不到（出错，稍后重试）；照片、转写、录音未计入（令牌缺少 media.read） · 人物识别已关闭\n",
		},
		"after, off, people in progress": {
			res: timeline.DayResult{Sources: []timeline.DaySource{
				{Name: "照片", Status: "after", Until: "2026-10-08"}, {Name: "微信", Status: "off"},
				{Name: "转写", Status: "none"}, {Name: "录音", Status: "none"}, {Name: "日程", Status: "missing", Perm: "calendar.read"}},
				Coverage: timeline.CoverageInfo{People: timeline.SourceCoverage{State: "ok", Note: "人物识别进行中（1,200/19,303）"}}},
			req:  timeline.Request{Owner: "u1", Media: true, Wechat: true, People: true},
			want: "来源覆盖：转写、录音这天没有；照片不在记录范围内（记录截至 2026-10-08）；微信本机没有记录；日程未计入（令牌缺少 calendar.read） · 人物识别进行中（1,200/19,303）\n",
		},
	} {
		if got := dayCoverageLine(c.res, c.req); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.want)
		}
	}
}

func TestListDaysReadsItsArguments(t *testing.T) {
	f := &fakeTimeline{}
	people := &fakePeople{resolve: map[string]faces.Resolution{
		"妈妈": {Key: "p-a1111111-1111-4111-8111-111111111111", Label: "妈妈"},
	}}
	h := dayToolsMCP(t, f, people, newTestStore(t))
	all := []string{permission, mediaPermission, peopleReadPermission, calendarPermission}
	for name, c := range map[string]struct {
		args map[string]any
		want timeline.DaysQuery
	}{
		"no filter: the last 30 days": {map[string]any{},
			timeline.DaysQuery{From: "2026-09-10", To: "2026-10-09", Limit: 31}},
		"a month": {map[string]any{"from": "2026-09", "to": "2026-09"},
			timeline.DaysQuery{From: "2026-09-01", To: "2026-09-30", Limit: 31}},
		"only to": {map[string]any{"to": "2026-09-30"},
			timeline.DaysQuery{To: "2026-09-30", Limit: 31}},
		"filters: all time, ascending, clamped": {map[string]any{"activity": []any{"photos", "trip"}, "order": "asc",
			"limit": 500, "after": "2026-09-01", "detail": true},
			timeline.DaysQuery{Activity: []string{"photos", "trip"}, Asc: true, Limit: 100, After: "2026-09-01", Detail: true}},
		"person": {map[string]any{"person": "妈妈"},
			timeline.DaysQuery{PersonID: "a1111111-1111-4111-8111-111111111111", Limit: 31}},
		"place": {map[string]any{"place": "西湖"}, timeline.DaysQuery{Place: "西湖", Limit: 31}},
		"chat":  {map[string]any{"chat": "老王"}, timeline.DaysQuery{ChatID: "wxid_friend", Limit: 31}},
	} {
		f.daysQs = nil
		if text, isErr := callText(t, h, "list_days", c.args, all...); isErr {
			t.Fatalf("%s: %s", name, text)
		}
		c.want.Request = daysAllReq
		if len(f.daysQs) != 1 || !reflect.DeepEqual(f.daysQs[0], c.want) {
			t.Errorf("%s: query = %+v\nwant %+v", name, f.daysQs, c.want)
		}
	}
}

func TestListDaysRefusals(t *testing.T) {
	f := &fakeTimeline{}
	people := &fakePeople{resolve: map[string]faces.Resolution{"未命名 #7": {Key: "g-7", Label: "未命名 #7"}}}
	withPeople := dayToolsMCP(t, f, people, newTestStore(t))
	noPeople := dayToolsMCP(t, f, nil, nil)
	all := []string{permission, mediaPermission, peopleReadPermission}
	for name, c := range map[string]struct {
		h     http.Handler
		args  map[string]any
		perms []string
		want  string
	}{
		"order":              {withPeople, map[string]any{"order": "up"}, all, "order 只能是 desc 或 asc"},
		"activity":           {withPeople, map[string]any{"activity": []any{"sleep"}}, all, "activity 只能是 photos、chat、private_chat、group_chat、transcript、recording、event、away、trip"},
		"from":               {withPeople, map[string]any{"from": "2026-13"}, all, rangeFromBad},
		"reversed":           {withPeople, map[string]any{"from": "2026-10", "to": "2026-09"}, all, rangeReversed},
		"place, no media":    {withPeople, map[string]any{"place": "西湖"}, []string{permission}, "令牌缺少 media.read，请在桌面端重新复制 MCP 配置"},
		"person, no people":  {noPeople, map[string]any{"person": "妈妈"}, all, "本节点没有开启人物识别"},
		"person, no perm":    {withPeople, map[string]any{"person": "妈妈"}, []string{permission, mediaPermission}, "令牌缺少 people.read，请在桌面端重新复制 MCP 配置"},
		"an unnamed group":   {withPeople, map[string]any{"person": "未命名 #7"}, all, "“未命名 #7”还没有起名；时间线只按起了名的人物整理，请先在桌面端“人物”页面起名"},
		"chat, no perm":      {withPeople, map[string]any{"chat": "老王"}, []string{mediaPermission}, "令牌缺少 wechat.read，请在桌面端重新复制 MCP 配置"},
		"chat, WeChat off":   {noPeople, map[string]any{"chat": "老王"}, all, "微信同步未开启"},
		"chat, no match":     {withPeople, map[string]any{"chat": "测试没有的会话"}, all, `找不到会话 "测试没有的会话"。`},
		"no read permission": {withPeople, nil, []string{peopleReadPermission}, "令牌缺少 media.read 和 wechat.read，请在桌面端重新复制 MCP 配置"},
	} {
		f.daysQs = nil
		text, isErr := callText(t, c.h, "list_days", c.args, c.perms...)
		if !isErr || text != c.want {
			t.Errorf("%s: %q (isErr %v), want %q", name, text, isErr, c.want)
		}
		if len(f.daysQs) != 0 {
			t.Errorf("%s: asked the timeline %+v", name, f.daysQs)
		}
	}
	if text, isErr := callTextAs(t, noPeople, "u2", "list_days", map[string]any{}, permission); !isErr ||
		text != "时间线只对本节点绑定的账号开放。" {
		t.Errorf("another account: %q (isErr %v)", text, isErr)
	}
}

func TestGetDayReadsItsArguments(t *testing.T) {
	f := &fakeTimeline{day: timeline.DayResult{Day: "2026-09-28", Summary: timeline.DayRow{Day: "2026-09-28", None: true}}}
	h := dayToolsMCP(t, f, nil, nil)
	for _, args := range []map[string]any{{}, {"date": "2026-9-28"}, {"date": "明天"}, {"date": "2026-09-28T10:00:00+08:00"}} {
		if text, isErr := callText(t, h, "get_day", args, mediaPermission); !isErr || text != "date 必填，格式 YYYY-MM-DD" {
			t.Errorf("%v: %q (isErr %v)", args, text, isErr)
		}
	}
	if len(f.dayQs) != 0 {
		t.Fatalf("asked the timeline %+v", f.dayQs)
	}
	callText(t, h, "get_day", map[string]any{"date": "2026-09-28"}, mediaPermission)
	callText(t, h, "get_day", map[string]any{"date": "2026-09-28", "start": -3, "limit": 500, "detail": true}, mediaPermission)
	want := []timeline.DayQuery{
		{Request: daysMediaReq, Day: "2026-09-28", Limit: 30},
		{Request: daysMediaReq, Day: "2026-09-28", Limit: 100, Detail: true},
	}
	if !reflect.DeepEqual(f.dayQs, want) {
		t.Errorf("queries = %+v\nwant %+v", f.dayQs, want)
	}
	if text, isErr := callTextAs(t, h, "u2", "get_day", map[string]any{"date": "2026-09-28"}, mediaPermission); !isErr ||
		text != "时间线只对本节点绑定的账号开放。" {
		t.Errorf("another account: %q (isErr %v)", text, isErr)
	}
}
