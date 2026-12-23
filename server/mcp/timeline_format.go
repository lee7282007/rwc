package mcp

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/timeline"
)

const timelineBudget = 6000 // runes in one answer (spec §4.1)

const timelineHint = "先用 timeline_overview 或 list_days 看汇总，再用 get_day 下钻，原文用现有工具打开。"
const timelineCaveat = "某个来源某天没有记录，只说明没有留下数据，不代表那天什么都没发生；叙述请你自己根据这些事实写，并给出句柄方便核对。"

// timelineDescTail ends every timeline tool description.
const timelineDescTail = "时间按常用时区（桌面端设置里的时区，结果第一行写明）切天和显示，第二行说明这段时间每个来源有没有数据。" + timelineHint + timelineCaveat

// timelineZoneLine is the first line of every timeline answer.
func timelineZoneLine(loc *time.Location, now time.Time) string {
	return "时间按 " + loc.String() + "（常用时区）切天和显示，今天是 " + dayLabel(now.In(loc).Format(timeline.DayLayout)) + "\n"
}

// buildingLine says the index is still being built (contract §8.3); "" when ready.
func buildingLine(st timeline.Status, zone string) string {
	switch {
	case st.State == timeline.StateReady:
		return ""
	case st.State == "error":
		return "时间线整理出错（" + st.Error + "），1 小时后重试；已整理的部分照常可查\n"
	case st.Reason == "zone" && st.DoneFrom == "":
		return "常用时区已改为 " + zone + "，时间线正在按新时区重新整理，微信部分还没开始\n"
	case st.Reason == "zone":
		return "常用时区已改为 " + zone + "，时间线正在按新时区重新整理，目前完成到 " + st.DoneFrom + "\n"
	case st.DoneFrom == "":
		return "时间线正在整理，微信部分还没开始\n"
	}
	return "时间线正在整理，目前完成到 " + st.DoneFrom + "；更早的微信还没算进来\n"
}

// coverageRange is a coverage line's range: 全部时间, or the two days and
// how many days they span.
func coverageRange(ci timeline.CoverageInfo) string {
	if ci.AllTime {
		return "全部时间"
	}
	return ci.From + "～" + ci.To + "，共 " + num(timeline.DaysIn(ci.From, ci.To)) + " 天"
}

// coverageLine is the second line of timeline_overview and list_days (contract §8.2).
func coverageLine(ci timeline.CoverageInfo, req timeline.Request, loc *time.Location) string {
	parts := []string{
		coverageEntry("照片", ci.Photo, ci, mediaPermission, req.Media, loc),
		coverageEntry("微信", ci.Wechat, ci, permission, req.Wechat, loc),
		coverageEntry("转写", ci.Transcript, ci, mediaPermission, req.Media, loc),
		coverageEntry("录音", ci.Recording, ci, mediaPermission, req.Media, loc),
		coverageEntry("日程", ci.Calendar, ci, calendarPermission, req.Calendar, loc),
	}
	return "来源覆盖（" + coverageRange(ci) + "）：" + strings.Join(parts, " · ") + peopleSuffix(ci.People, req) + "\n"
}

// peopleSuffix ends a coverage line when people.read is held and 人物识别
// is off, failing or still running (contract §8.2); p is the coverage's
// People.
func peopleSuffix(p timeline.SourceCoverage, req timeline.Request) string {
	switch {
	case !req.People:
		return ""
	case p.State == timeline.SourceOff:
		return " · 人物识别已关闭"
	case p.State == timeline.SourceError:
		return " · 人物暂时读不到（出错，稍后重试）"
	case strings.HasPrefix(p.Note, "人物识别进行中"):
		return " · " + p.Note
	}
	return ""
}

// coverageEntry is one "<名> …" entry of a coverage line (contract §8.2):
// the first matching row of the table, then the body with its notes.
// extra notes come first inside the brackets; the 照片 sparse-year note is
// left out when ci.SparseYears is empty (list_trips passes a copy without it).
// A Partial entry names no start date: while the WeChat build has not
// reached the range's start, FirstDay is only the oldest built day.
func coverageEntry(name string, sc timeline.SourceCoverage, ci timeline.CoverageInfo, perm string, has bool, loc *time.Location, extra ...string) string {
	switch {
	case !has:
		return name + " 未计入（令牌缺少 " + perm + "）"
	case sc.State == timeline.SourceError:
		return name + " 暂时读不到（出错，稍后重试）"
	case name == "日程" && sc.SyncedAt == 0:
		return "日程 还没有同步过"
	case sc.FirstDay == "" && sc.State == timeline.SourceOff:
		return name + " 本机没有记录"
	case sc.Partial:
		// Rows 4–6 would name the oldest built day as the start: skipped.
	case sc.FirstDay == "":
		return name + " 0 天有"
	case ci.To < sc.FirstDay:
		return name + " 0 天有（记录从 " + sc.FirstDay + " 开始）"
	case sc.State == timeline.SourceOff && ci.From > sc.LastDay:
		return name + " 0 天有（记录截至 " + sc.LastDay + "）"
	}
	long := !sc.Partial && (ci.AllTime || timeline.DaysIn(ci.From, ci.To) > 366)
	body := name + " " + num(sc.Days) + " 天有"
	if long {
		body = name + " " + max(ci.From, sc.FirstDay) + " 起 " + num(sc.Days) + " 天有"
	}
	notes := append([]string{}, extra...)
	if !long && !sc.Partial && ci.From < sc.FirstDay {
		notes = append(notes, "记录从 "+sc.FirstDay+" 开始")
	}
	if sc.Partial {
		notes = append(notes, "部分未整理")
	}
	if sc.State == timeline.SourceOff {
		until := sc.LastDay
		if sc.SyncedAt > 0 {
			until = time.Unix(sc.SyncedAt, 0).In(loc).Format("2006-01-02 15:04")
		}
		notes = append(notes, "同步没在运行，记录截至 "+until)
	}
	if name == "照片" && len(ci.SparseYears) > 0 {
		notes = append(notes, "照片很少的年份："+yearRuns(ci.SparseYears))
	}
	if len(notes) == 0 {
		return body
	}
	return body + "（" + strings.Join(notes, "；") + "）"
}

// num writes n with a "," every three digits from 1,000 up.
func num(n int) string {
	s := strconv.Itoa(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// dayLabel is "2026-09-12 周六".
func dayLabel(day string) string {
	t, err := time.Parse(timeline.DayLayout, day)
	if err != nil {
		return day
	}
	return day + " " + weekdayCN[t.Weekday()]
}

// shortDay is "09-12".
func shortDay(day string) string {
	if len(day) != len(timeline.DayLayout) {
		return day
	}
	return day[5:]
}

// dayRange is a, or "2025-04-01～04-06" within a year, else "2025-12-29～2026-01-04".
func dayRange(a, b string) string {
	switch {
	case a == b:
		return a
	case len(a) == len(timeline.DayLayout) && len(b) == len(timeline.DayLayout) && a[:4] == b[:4]:
		return a + "～" + b[5:]
	}
	return a + "～" + b
}

// clockHM is "08:12" in loc.
func clockHM(sec int64, loc *time.Location) string {
	return time.Unix(sec, 0).In(loc).Format("15:04")
}

// instant is a handle's time: "2026-09-12T08:12:00+08:00" in loc.
func instant(sec int64, loc *time.Location) string {
	return time.Unix(sec, 0).In(loc).Format(time.RFC3339)
}

// mineText is a "你发" count, or "—" while the self wxid is unknown.
func mineText(mine *int) string {
	if mine == nil {
		return "—"
	}
	return num(*mine)
}

// durationText is "35 秒", "3 分 20 秒", "3 分", "1 小时 2 分" or "1 小时".
func durationText(ms int64) string {
	sec := ms / 1000
	switch {
	case sec < 60:
		return fmt.Sprintf("%d 秒", sec)
	case sec < 3600 && sec%60 == 0:
		return fmt.Sprintf("%d 分", sec/60)
	case sec < 3600:
		return fmt.Sprintf("%d 分 %d 秒", sec/60, sec%60)
	case sec%3600/60 == 0:
		return fmt.Sprintf("%d 小时", sec/3600)
	}
	return fmt.Sprintf("%d 小时 %d 分", sec/3600, sec%3600/60)
}

// yearRuns writes ascending years with consecutive runs joined by an en
// dash: "2009–2016、2022".
func yearRuns(years []int) string {
	var parts []string
	for i := 0; i < len(years); {
		j := i
		for j+1 < len(years) && years[j+1] == years[j]+1 {
			j++
		}
		if j == i {
			parts = append(parts, strconv.Itoa(years[i]))
		} else {
			parts = append(parts, strconv.Itoa(years[i])+"–"+strconv.Itoa(years[j]))
		}
		i = j + 1
	}
	return strings.Join(parts, "、")
}

// fitBlocks: head, then whole blocks while head+blocks+tail(shown) stays
// within timelineBudget runes (at least one block), then tail(shown).
func fitBlocks(head string, blocks []string, tail func(shown int) string) string {
	used := utf8.RuneCountInString(head)
	shown := 0
	for i, b := range blocks {
		n := utf8.RuneCountInString(b)
		if i > 0 && used+n+utf8.RuneCountInString(tail(i+1)) > timelineBudget {
			break
		}
		used += n
		shown = i + 1
	}
	var out strings.Builder
	out.WriteString(head)
	for _, b := range blocks[:shown] {
		out.WriteString(b)
	}
	out.WriteString(tail(shown))
	return out.String()
}

// timelineRequest is the query's account, read permissions and today.
func timelineRequest(perms map[string]bool, owner, today string) timeline.Request {
	return timeline.Request{Owner: owner, Today: today, Media: perms[mediaPermission], Wechat: perms[permission],
		People: perms[peopleReadPermission], Calendar: perms[calendarPermission]}
}

// timelineDays reads from/to through parseRange and turns each set bound into its home-zone day.
func timelineDays(args map[string]any, loc *time.Location) (from, to, msg string) {
	f, t, msg := parseRange(argStr(args, "from"), argStr(args, "to"), loc)
	if msg != "" {
		return "", "", msg
	}
	if !f.IsZero() {
		from = f.In(loc).Format(timeline.DayLayout)
	}
	if !t.IsZero() {
		to = t.In(loc).Format(timeline.DayLayout)
	}
	return from, to, ""
}

// personArg resolves a person argument (D14, §8.8): id is the canonical people.id.
func personArg(tc timelineCtx, raw string) (id, label, msg string, err error) {
	if tc.people == nil {
		return "", "", "本节点没有开启人物识别", nil
	}
	if !tc.req.People {
		return "", "", "令牌缺少 people.read，请在桌面端重新复制 MCP 配置", nil
	}
	key, label, msg, err := resolvePerson(tc.people, tc.req.Owner, raw)
	if msg != "" || err != nil {
		return "", "", msg, err
	}
	if strings.HasPrefix(key, "g-") {
		return "", "", "“" + label + "”还没有起名；时间线只按起了名的人物整理，请先在桌面端“人物”页面起名", nil
	}
	return strings.TrimPrefix(key, "p-"), label, "", nil
}

// chatArg resolves a chat argument through resolveOneChat (§8.8).
func chatArg(tc timelineCtx, raw string) (chatID, msg string, err error) {
	if !tc.req.Wechat {
		return "", "令牌缺少 wechat.read，请在桌面端重新复制 MCP 配置", nil
	}
	if tc.wc == nil {
		return "", "微信同步未开启", nil
	}
	return resolveOneChat(tc.wc, raw)
}
