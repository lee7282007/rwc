package mcp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/timeline"
	"github.com/lee7282007/rwc/server/wechat"
)

// listDaysActivities are list_days' activity values, in the order its
// description and its refusal name them.
var listDaysActivities = []string{timeline.ActPhotos, timeline.ActChat, timeline.ActPrivate, timeline.ActGroup,
	timeline.ActTranscript, timeline.ActRecording, timeline.ActEvent, timeline.ActAway, timeline.ActTrip}

// Refusals of list_days and get_day (contract §8.8).
const (
	activityBad     = "activity 只能是 photos、chat、private_chat、group_chat、transcript、recording、event、away、trip"
	orderBad        = "order 只能是 desc 或 asc"
	dateBad         = "date 必填，格式 YYYY-MM-DD"
	placeNeedsMedia = "令牌缺少 media.read，请在桌面端重新复制 MCP 配置"
)

// Page sizes of list_days (days) and get_day (entries), contract §8.8.
const (
	listDaysLimit = 31
	listDaysMax   = 100
	getDayLimit   = 30
	getDayMax     = 100
)

// listDaysDef is list_days' tools/list entry (contract §8.9, exact).
func listDaysDef() toolDef {
	return toolDef{
		Name: "list_days",
		Description: "按天列出每天的照片、微信、转写、录音和日程的数量，以及地点、人物和旅行。不带条件时默认最近 30 天，没有记录的天也列出；" +
			"可选 person（这天照片里有他，或和他有私聊）、place（这天照片的地名包含这个词）、chat（会话名或 wxid：改为列出这个会话每天的条数和对话段）、activity（数组，同时满足：photos、chat、private_chat、group_chat、transcript、recording、event、away、trip）、order、detail（每天多列聊得最多的会话和各时刻）、limit（默认 31，最多 100）、after（翻页）。" + rangeArgs + "。" + timelineDescTail,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"person":{"type":"string"},"place":{"type":"string"},"chat":{"type":"string"},"activity":{"type":"array","items":{"type":"string","enum":["photos","chat","private_chat","group_chat","transcript","recording","event","away","trip"]}},"order":{"type":"string","enum":["desc","asc"]},"detail":{"type":"boolean"},"limit":{"type":"integer"},"after":{"type":"string"}}}`),
	}
}

// getDayDef is get_day's tools/list entry (contract §8.9, exact).
func getDayDef() toolDef {
	return toolDef{
		Name: "get_day",
		Description: "看某一天：全天日程在前，其余按时间合并列出私聊对话段（不少于 5 条的）、群聊（每群一行）、照片时刻、视频转写、录音和日程，每行下面给打开原文的句柄。" +
			"date 必填（YYYY-MM-DD）；detail 为 true 时列出时刻的全部照片 id 和对话段的消息编号；start、limit（默认 30，最多 100）翻页。" + timelineDescTail,
		InputSchema: json.RawMessage(`{"type":"object","required":["date"],"properties":{"date":{"type":"string"},"detail":{"type":"boolean"},"start":{"type":"integer"},"limit":{"type":"integer"}}}`),
	}
}

// toolListDays answers list_days (contract §8.5, §8.8). Without person,
// place, chat or activity and without from/to it lists the last 30 days
// including today; with a filter and no range, all time.
func toolListDays(tc timelineCtx, args map[string]any) (string, bool, error) {
	from, to, msg := timelineDays(args, tc.loc)
	if msg != "" {
		return msg, true, nil
	}
	q := timeline.DaysQuery{Request: tc.req, Detail: argBool(args, "detail"), After: argStr(args, "after"),
		Limit: clampLimit(argInt(args, "limit", 0), listDaysLimit, listDaysMax)}
	switch argStr(args, "order") {
	case "", "desc":
	case "asc":
		q.Asc = true
	default:
		return orderBad, true, nil
	}
	for _, a := range argStrings(args, "activity") {
		if !slices.Contains(listDaysActivities, a) {
			return activityBad, true, nil
		}
		q.Activity = append(q.Activity, a)
	}
	if raw := argStr(args, "person"); raw != "" {
		id, _, msg, err := personArg(tc, raw)
		if msg != "" || err != nil {
			return msg, msg != "", err
		}
		q.PersonID = id
	}
	if place := argStr(args, "place"); place != "" {
		if !tc.req.Media {
			return placeNeedsMedia, true, nil
		}
		q.Place = place
	}
	if raw := argStr(args, "chat"); raw != "" {
		chatID, msg, err := chatArg(tc, raw)
		if msg != "" || err != nil {
			return msg, msg != "", err
		}
		q.ChatID = chatID
	}
	filtered := q.PersonID != "" || q.Place != "" || q.ChatID != "" || len(q.Activity) > 0
	if !filtered && from == "" && to == "" {
		from, to = timeline.AddDays(tc.req.Today, -29), tc.req.Today
	}
	q.From, q.To = from, to
	res, err := tc.tl.Days(q)
	if err != nil {
		return "", false, err
	}
	return listDaysText(res, q, tc.loc, tc.now), false, nil
}

// toolGetDay answers get_day (contract §8.6, §8.8).
func toolGetDay(tc timelineCtx, args map[string]any) (string, bool, error) {
	day := argStr(args, "date")
	if _, err := time.ParseInLocation(timeline.DayLayout, day, tc.loc); err != nil {
		return dateBad, true, nil
	}
	q := timeline.DayQuery{Request: tc.req, Day: day, Detail: argBool(args, "detail"),
		Start: max(argInt(args, "start", 0), 0), Limit: clampLimit(argInt(args, "limit", 0), getDayLimit, getDayMax)}
	res, err := tc.tl.Day(q)
	if err != nil {
		return "", false, err
	}
	return getDayText(res, q, tc.loc, tc.now), false, nil
}

// listDaysText is list_days' answer (contract §8.5).
func listDaysText(res timeline.DaysResult, q timeline.DaysQuery, loc *time.Location, now time.Time) string {
	head := timelineZoneLine(loc, now) + coverageLine(res.Coverage, q.Request, loc) + buildingLine(res.Status, loc.String())
	unbuilt := ""
	if res.UnbuiltBefore != "" {
		unbuilt = res.UnbuiltBefore + " 及更早的天还没整理完\n"
	}
	if len(res.Rows) == 0 {
		return head + "这段时间没有符合条件的天。\n" + unbuilt
	}
	blocks := make([]string, len(res.Rows))
	for i, r := range res.Rows {
		blocks[i] = dayRowBlock(r, q.Request, loc)
	}
	return fitBlocks(head, blocks, func(shown int) string {
		tail := unbuilt
		if more := res.Remaining + len(res.Rows) - shown; more > 0 {
			tail += "（还有 " + num(more) + " 天；继续请传 after=" + res.Rows[shown-1].Day + "）\n"
		}
		return tail
	})
}

// dayRowBlock is one list_days row and its detail lines.
func dayRowBlock(r timeline.DayRow, req timeline.Request, loc *time.Location) string {
	var b strings.Builder
	b.WriteString(dayLabel(r.Day) + "  ")
	switch {
	case r.Chat != nil:
		b.WriteString(dayChatText(*r.Chat, loc))
	case r.Person != nil:
		b.WriteString(personDayText(*r.Person))
	default:
		var parts []string
		if req.Media && r.PhotoShots > 0 {
			parts = append(parts, "照片 "+num(r.PhotoShots)+" 张（"+num(r.Moments)+" 个时刻）"+r.City)
		}
		if req.Wechat && r.Wx.Total > 0 {
			parts = append(parts, dayWxText(r.Wx))
		}
		parts = append(parts, dayMediaParts(r, req, false)...)
		if r.None || len(parts) == 0 {
			b.WriteString("没有任何记录")
			break
		}
		b.WriteString(dayTripTag(r.Trip) + strings.Join(parts, " · "))
		if len(r.People) > 0 {
			b.WriteString("  人物：" + strings.Join(r.People, "、"))
		}
	}
	b.WriteString("\n")
	if len(r.TopChats) > 0 {
		chats := make([]string, len(r.TopChats))
		for i, c := range r.TopChats {
			chats[i] = c.Name + " " + num(c.Total) + " 条"
			if c.Kind == wechat.ChatGroup {
				chats[i] += "（你说了 " + mineText(c.Mine) + "）"
			}
		}
		b.WriteString("    聊得最多：" + strings.Join(chats, "、") + "\n")
	}
	if len(r.MomentList) > 0 {
		moments := make([]string, len(r.MomentList))
		for i, m := range r.MomentList {
			moments[i] = clockHM(m.StartAt, loc) + placeSuffix(m.Place) + " " + num(m.Shots) + " 张"
		}
		b.WriteString("    时刻：" + strings.Join(moments, "、") + "\n")
	}
	return b.String()
}

// dayMediaParts is the 转写, 录音 and 日程 parts of a day line: each with
// its permission and, unless always, above 0 (日程 only above 0).
func dayMediaParts(r timeline.DayRow, req timeline.Request, always bool) []string {
	var parts []string
	if req.Media && (always || r.Transcripts > 0) {
		parts = append(parts, "转写 "+num(r.Transcripts))
	}
	if req.Media && (always || r.Recordings > 0) {
		parts = append(parts, "录音 "+num(r.Recordings))
	}
	if req.Calendar && r.Events > 0 {
		parts = append(parts, "日程 "+num(r.Events)+"（计划）")
	}
	return parts
}

// dayWxText is a day's WeChat part (contract §8.5).
func dayWxText(w timeline.WxCounts) string {
	return "微信 " + num(w.Total) + " 条（私聊 " + num(w.PrivateChats) + " 个会话 " + num(w.Private) + " 条，群 " +
		num(w.GroupChats) + " 个 " + num(w.Group) + " 条；你发 " + mineText(w.Mine) + "）"
}

// dayTripTag is "[旅行 <range> <place>] ", or "" off a trip.
func dayTripTag(t *timeline.TripRef) string {
	if t == nil {
		return ""
	}
	return "[旅行 " + dayRange(t.Start, t.End) + placeSuffix(t.Place) + "] "
}

// dayChatText is a list_days chat= row after the date.
func dayChatText(c timeline.DayChat, loc *time.Location) string {
	kind, said := "私聊", "你发"
	if c.Kind == wechat.ChatGroup {
		kind, said = "群聊", "你说了"
	}
	var segments string
	switch {
	case c.Big > 0 && c.Small > 0:
		segments = num(c.Big) + " 段对话 + 零星 " + num(c.Small) + " 段"
	case c.Big > 0:
		segments = num(c.Big) + " 段对话"
	default:
		segments = "零星 " + num(c.Small) + " 段"
	}
	return "与 " + c.Name + "：" + kind + " " + num(c.Total) + " 条（" + said + " " + mineText(c.Mine) + "），" + segments + "，" +
		clockHM(c.FirstAt, loc) + "–" + clockHM(c.LastAt, loc)
}

// personDayText is a list_days person= row after the date.
func personDayText(p timeline.PersonDay) string {
	var parts []string
	if p.PhotoShots > 0 {
		parts = append(parts, "照片 "+num(p.PhotoShots)+" 张（"+num(p.Moments)+" 个时刻）")
	}
	if p.Private > 0 {
		parts = append(parts, "私聊 "+num(p.Private)+" 条（你发 "+mineText(p.PrivateMine)+"）")
	}
	return p.Label + "：" + strings.Join(parts, " · ")
}

// getDayText is get_day's answer (contract §8.6).
func getDayText(res timeline.DayResult, q timeline.DayQuery, loc *time.Location, now time.Time) string {
	var head strings.Builder
	head.WriteString(timelineZoneLine(loc, now))
	head.WriteString(daySummaryLine(res, q.Request) + "\n")
	if t := res.Trip; t != nil {
		head.WriteString("这天在旅行中：" + dayRange(t.Start, t.End) + placeSuffix(t.Place) + "（第 " + num(res.TripDayN) + " 天）\n")
	}
	head.WriteString(dayCoverageLine(res, q.Request))
	head.WriteString(buildingLine(res.Status, loc.String()))
	var where []string
	if len(res.Places) > 0 {
		where = append(where, "地点："+strings.Join(res.Places, "、"))
	}
	if len(res.People) > 0 {
		where = append(where, "人物："+strings.Join(res.People, "、"))
	}
	if len(where) > 0 {
		head.WriteString(strings.Join(where, "；") + "\n")
	}
	blocks := make([]string, len(res.Entries))
	for i, e := range res.Entries {
		blocks[i] = entryBlock(e, res.Day, q.Detail, loc)
	}
	tail := func(shown int) string {
		var b strings.Builder
		end := q.Start + shown
		if end >= res.Total && res.SmallChats > 0 {
			b.WriteString("另有零星消息：私聊 " + num(res.SmallChats) + " 个会话共 " + num(res.SmallMessages) +
				" 条（每段不到 5 条，未列出；list_chats from=" + res.Day + " to=" + res.Day + " sort=messages 可看是哪些会话）\n")
		}
		if end < res.Total {
			fmt.Fprintf(&b, "（共 %s 条，这页是第 %d–%d 条；继续请传 start=%d）\n", num(res.Total), q.Start+1, end, end)
		}
		return b.String()
	}
	if len(blocks) == 0 {
		return head.String() + tail(0)
	}
	return fitBlocks(head.String(), blocks, tail)
}

// daySummaryLine is get_day's second line (contract §8.6).
func daySummaryLine(res timeline.DayResult, req timeline.Request) string {
	head := dayLabel(res.Day) + "  "
	r := res.Summary
	if r.None {
		return head + "这天没有任何记录（" + emptyDayReason(res.Sources) + "）"
	}
	var parts []string
	if req.Media {
		parts = append(parts, "照片 "+num(r.PhotoShots)+" 张（"+num(r.Moments)+" 个时刻）")
	}
	if req.Wechat {
		if r.Wx.Total == 0 {
			parts = append(parts, "微信 0 条")
		} else {
			parts = append(parts, dayWxText(r.Wx))
		}
	}
	parts = append(parts, dayMediaParts(r, req, true)...)
	return head + strings.Join(parts, " · ")
}

// emptyDayReason says why a day without any record is empty (contract
// §8.6): the sources whose records start later or ended earlier, then
// those with nothing that day; the fixed sentence when no source is out of
// its range.
func emptyDayReason(sources []timeline.DaySource) string {
	var out, none []string
	for _, s := range sources {
		switch s.Status {
		case "before":
			out = append(out, s.Name+"记录从 "+s.Since+" 开始")
		case "after":
			out = append(out, s.Name+"记录截至 "+s.Until)
		case "none":
			none = append(none, s.Name+"这天没有")
		}
	}
	switch {
	case len(out) > 0:
		return strings.Join(append(out, none...), "；")
	case len(none) > 0:
		return "照片、微信、转写都没有数据；没有记录不代表没发生什么"
	}
	return "没有记录不代表没发生什么"
}

// dayCoverageLine is get_day's coverage line (contract §8.2).
func dayCoverageLine(res timeline.DayResult, req timeline.Request) string {
	var parts []string
	group := func(status, text string) {
		var names []string
		for _, s := range res.Sources {
			if s.Status == status {
				names = append(names, s.Name)
			}
		}
		if len(names) > 0 {
			parts = append(parts, strings.Join(names, "、")+text)
		}
	}
	group("has", "这天有记录")
	group("none", "这天没有")
	for _, s := range res.Sources {
		switch s.Status {
		case "before":
			parts = append(parts, s.Name+"不在记录范围内（记录从 "+s.Since+" 开始）")
		case "after":
			parts = append(parts, s.Name+"不在记录范围内（记录截至 "+s.Until+"）")
		}
	}
	group("unbuilt", "这天还没整理")
	group("never", "还没有同步过")
	group("error", "暂时读不到（出错，稍后重试）")
	group("off", "本机没有记录")
	var perms []string
	byPerm := map[string][]string{}
	for _, s := range res.Sources {
		if s.Status != "missing" {
			continue
		}
		if _, seen := byPerm[s.Perm]; !seen {
			perms = append(perms, s.Perm)
		}
		byPerm[s.Perm] = append(byPerm[s.Perm], s.Name)
	}
	for _, p := range perms {
		parts = append(parts, strings.Join(byPerm[p], "、")+"未计入（令牌缺少 "+p+"）")
	}
	return "来源覆盖：" + strings.Join(parts, "；") + peopleSuffix(res.Coverage.People, req) + "\n"
}

// entryBlock is one get_day entry, its handle and, with detail, a moment's
// photo ids (contract §8.6).
func entryBlock(e timeline.Entry, day string, detail bool, loc *time.Location) string {
	t := entryTime(e, loc)
	var line, handle, more string
	switch e.Kind {
	case timeline.EntryPrivate:
		line = t + " 私聊 " + e.ChatName
		if len(e.Persons) > 0 {
			line += "（人物：" + strings.Join(e.Persons, "、") + "）"
		}
		line += "：" + num(e.Total) + " 条"
		if e.Mine != nil {
			line += "，你说了 " + num(*e.Mine) + " 条"
			switch {
			case e.FirstMine != nil && *e.FirstMine:
				line += "，你先说"
			case e.FirstMine != nil:
				line += "，对方先说"
			}
		}
		if k := entryKindsText(e.Kinds); k != "" {
			line += "；" + k
		}
		if len(e.LibraryPhotos) > 0 {
			line += "；相册里的照片 " + num(len(e.LibraryPhotos)) + " 张：" + strings.Join(e.LibraryPhotos, "、")
		}
		if detail {
			line += fmt.Sprintf("；消息 #%d–#%d", e.FirstLocalID, e.LastLocalID)
		}
		handle = "get_messages chat=" + e.ChatID + " from=" + instant(e.StartAt, loc) + " to=" + instant(e.EndAt, loc)
	case timeline.EntryGroup:
		line = t + " 群 " + e.ChatName + "：" + num(e.Total) + " 条，你说了 " + mineText(e.Mine) + " 条"
		handle = "get_messages chat=" + e.ChatID + " from=" + day + " to=" + day
	case timeline.EntryMoment:
		line = t + " 照片 " + num(e.Shots) + " 张"
		if e.Videos > 0 {
			line += "（含视频 " + num(e.Videos) + "）"
		}
		line += placeSuffix(e.Place)
		if len(e.People) > 0 {
			line += "  人物：" + strings.Join(e.People, "、")
		}
		line += "  封面 " + e.CoverID
		handle = "search_photos from=" + instant(e.StartAt, loc) + " to=" + instant(e.EndAt, loc) + "；单张用 get_photo"
		if detail && len(e.PhotoIDs) > 0 {
			more = "    照片：" + strings.Join(e.PhotoIDs, "、")
			if e.Total > len(e.PhotoIDs) {
				more += "（共 " + num(e.Total) + " 张，列出前 50）"
			}
			more += "\n"
		}
	case timeline.EntryVideo:
		line = t + " 视频转写 " + e.MediaID + "：" + durationText(e.DurationMs) + "，" + num(e.Chars) + " 字"
		handle = "get_transcript id=" + e.MediaID
	case timeline.EntryRecording:
		line = t + " 录音 " + e.MediaID + "：" + durationText(e.DurationMs) + "，"
		switch {
		case e.Transcribed && e.Chars > 0:
			line += "已转写 " + num(e.Chars) + " 字"
		case e.Transcribed:
			line += "已转写，没有说话内容"
		default:
			line += "还没转写"
		}
		if e.LocalOffsetMin != nil {
			line += "（当地 " + time.Unix(e.StartAt, 0).In(time.FixedZone("", *e.LocalOffsetMin*60)).Format("15:04") + "）"
		}
		handle = "get_transcript id=" + e.MediaID + " kind=recording"
	default: // timeline.EntryAllDayEvent, timeline.EntryEvent
		if e.Event == nil {
			return ""
		}
		line = t + " 日程（计划）：" + e.Event.Title
		if e.Event.Location != "" {
			line += " @" + e.Event.Location
		}
		if e.Kind == timeline.EntryEvent {
			line += eventZoneText(*e.Event, loc)
		}
		handle = fmt.Sprintf("get_event id=ev%d", e.Event.ID)
	}
	return line + "\n    → " + handle + "\n" + more
}

// entryTime is an entry's time in brackets (contract §8.6); a span whose two
// ends read the same is written as a point.
func entryTime(e timeline.Entry, loc *time.Location) string {
	switch e.Kind {
	case timeline.EntryAllDayEvent:
		return "[全天]"
	case timeline.EntryVideo, timeline.EntryRecording:
		return "[" + clockHM(e.StartAt, loc) + "]"
	}
	from, to := clockHM(e.StartAt, loc), clockHM(e.EndAt, loc)
	if e.FromPrevDay {
		from = "前一天 " + from
	}
	if e.ToNextDay {
		to = "次日 " + to
	}
	if from == to {
		return "[" + from + "]"
	}
	return "[" + from + "–" + to + "]"
}

// entryKinds is the order and wording of a private row's non-text counts.
var entryKinds = []struct{ key, label, unit string }{
	{"image", "图片", ""}, {"video", "视频", ""}, {"voice", "语音", ""}, {"emoji", "表情", ""},
	{"app", "链接或文件", ""}, {"call", "通话", " 次"}, {"location", "位置", ""}, {"card", "名片", ""}, {"other", "其他", ""},
}

// entryKindsText is "图片 2、语音 3、通话 1 次".
func entryKindsText(kinds map[string]int) string {
	var parts []string
	for _, k := range entryKinds {
		if n := kinds[k.key]; n > 0 {
			parts = append(parts, k.label+" "+num(n)+k.unit)
		}
	}
	return strings.Join(parts, "、")
}
