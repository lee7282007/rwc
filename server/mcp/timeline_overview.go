package mcp

import (
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/timeline"
)

// tripCompanionsShown is how many companions a trip line names.
const tripCompanionsShown = 5

// overviewUnits names a granularity's buckets in the paging line.
var overviewUnits = map[string]string{timeline.GranYear: "年", timeline.GranMonth: "个月", timeline.GranWeek: "周"}

// overviewNames names a granularity in the header line.
var overviewNames = map[string]string{timeline.GranYear: "年", timeline.GranMonth: "月", timeline.GranWeek: "周"}

func toolTimelineOverview(tc timelineCtx, args map[string]any) (string, bool, error) {
	from, to, msg := timelineDays(args, tc.loc)
	if msg != "" {
		return msg, true, nil
	}
	gran := argStr(args, "granularity")
	if gran != "" && overviewNames[gran] == "" {
		return "granularity 只能是 year、month 或 week", true, nil
	}
	res, err := tc.tl.Overview(timeline.OverviewQuery{Request: tc.req, From: from, To: to, Granularity: gran,
		Detail: argBool(args, "detail"), After: argStr(args, "after")})
	if err != nil {
		return "", false, err
	}
	return overviewText(res, tc.req, tc.loc, tc.now), false, nil
}

// overviewText is timeline_overview's answer (contract §8.4).
func overviewText(r timeline.OverviewResult, req timeline.Request, loc *time.Location, now time.Time) string {
	var head strings.Builder
	head.WriteString(timelineZoneLine(loc, now))
	head.WriteString(coverageLine(r.Coverage, req, loc))
	head.WriteString(buildingLine(r.Status, loc.String()))
	week := ""
	if r.Granularity == timeline.GranWeek {
		week = "周一开始；"
	}
	head.WriteString("按" + overviewNames[r.Granularity] + "汇总（" + week + "照片张数里连拍只算一张，Live 动态片段不单独算）：\n")
	blocks := make([]string, len(r.Buckets))
	for i, b := range r.Buckets {
		blocks[i] = bucketBlock(b, r.Granularity, req)
	}
	tail := func(shown int) string {
		if shown == 0 {
			return ""
		}
		out := drillLine(r, req)
		if left := r.Remaining + len(r.Buckets) - shown; left > 0 {
			out += "（还有 " + num(left) + " " + overviewUnits[r.Granularity] + "；继续请传 after=" + r.Buckets[shown-1].Start + "）\n"
		}
		return out
	}
	return fitBlocks(head.String(), blocks, tail)
}

// bucketLabel is "2025", "2025-04" or the week's day range.
func bucketLabel(b timeline.Bucket, gran string) string {
	switch gran {
	case timeline.GranYear:
		return b.Start[:4]
	case timeline.GranMonth:
		return b.Start[:7]
	}
	return dayRange(b.Start, b.End)
}

// wxPart is a bucket's or a day's WeChat part.
func wxPart(w timeline.WxCounts) string {
	switch {
	case w.Total == 0 && w.Unbuilt:
		return "微信 0 条（部分未整理）"
	case w.Total == 0:
		return "微信 0 条"
	}
	unbuilt := ""
	if w.Unbuilt {
		unbuilt = "；部分未整理"
	}
	return "微信 " + num(w.Total) + " 条（私聊 " + num(w.Private) + "，群 " + num(w.Group) + "；你发 " + mineText(w.Mine) + unbuilt + "）"
}

// chatCountText is "老婆 1,104 条（私聊）" or "家族群 860 条（你说了 92）".
func chatCountText(c timeline.ChatCount) string {
	if c.Kind == "group" {
		return c.Name + " " + num(c.Total) + " 条（你说了 " + mineText(c.Mine) + "）"
	}
	return c.Name + " " + num(c.Total) + " 条（私聊）"
}

// nameCounts is "上海市（9 天）、…".
func nameCounts(list []timeline.NameCount) string {
	parts := make([]string, len(list))
	for i, n := range list {
		parts[i] = n.Name + "（" + num(n.Count) + " 天）"
	}
	return strings.Join(parts, "、")
}

// companionNames is up to tripCompanionsShown labels joined with 、.
func companionNames(list []timeline.NameCount) string {
	var names []string
	for _, n := range list[:min(tripCompanionsShown, len(list))] {
		names = append(names, n.Name)
	}
	return strings.Join(names, "、")
}

// cityMore is " 等 N 个城市" when a trip has more cities than its text names.
func cityMore(t timeline.Trip) string {
	if t.CityTotal > 5 {
		return " 等 " + num(t.CityTotal) + " 个城市"
	}
	return ""
}

// bucketBlock is one bucket's line and its sub-lines (contract §8.4).
func bucketBlock(b timeline.Bucket, gran string, req timeline.Request) string {
	var parts []string
	if req.Media {
		if b.PhotoShots == 0 {
			parts = append(parts, "照片 0 张")
		} else {
			parts = append(parts, "照片 "+num(b.PhotoShots)+" 张（"+num(b.Moments)+" 个时刻，"+num(b.PhotoDays)+" 天）")
		}
	}
	if req.Wechat {
		parts = append(parts, wxPart(b.Wx))
	}
	if req.Media {
		parts = append(parts, "转写 "+num(b.Transcripts), "录音 "+num(b.Recordings))
	}
	var out strings.Builder
	out.WriteString(bucketLabel(b, gran) + "  " + strings.Join(parts, " · ") + "\n")
	if req.Media && len(b.Places) > 0 {
		out.WriteString("    地点：" + nameCounts(b.Places) + "\n")
	}
	if req.Media && req.People && len(b.People) > 0 {
		out.WriteString("    人物：" + nameCounts(b.People) + "\n")
	}
	if req.Wechat && len(b.TopChats) > 0 {
		chats := make([]string, len(b.TopChats))
		for i, c := range b.TopChats {
			chats[i] = chatCountText(c)
		}
		out.WriteString("    聊得最多：" + strings.Join(chats, "、") + "\n")
	}
	if req.Media && len(b.Trips) > 0 {
		trips := make([]string, len(b.Trips))
		for i, t := range b.Trips {
			with := ""
			if req.People && len(t.Companions) > 0 {
				with = "，同行：" + companionNames(t.Companions)
			}
			trips[i] = dayRange(t.Start, t.End) + placeSuffix(t.Place) + cityMore(t) + "（" + num(t.Days) + " 天" + with + "）"
		}
		out.WriteString("    旅行：" + strings.Join(trips, "；") + "\n")
	}
	var busiest []string
	if req.Media && len(b.TopPhotoDays) > 0 {
		busiest = append(busiest, "照片最多："+dayCounts(b.TopPhotoDays, "张"))
	}
	if req.Wechat && len(b.TopWxDays) > 0 {
		busiest = append(busiest, "微信最多："+dayCounts(b.TopWxDays, "条"))
	}
	if len(busiest) > 0 {
		out.WriteString("    " + strings.Join(busiest, "；") + "\n")
	}
	if req.Wechat && gran != timeline.GranWeek && b.Undated > 0 {
		which, bound := "这个月", b.Start[:7]
		if gran == timeline.GranYear {
			which, bound = "哪个月", b.Start[:4]
		}
		chats := make([]string, len(b.UndatedTop))
		for i, c := range b.UndatedTop {
			chats[i] = c.Name + " " + num(c.Total) + " 张（get_chat_media chat=" + c.ChatID + " kind=image from=" + bound + " to=" + bound + "）"
		}
		out.WriteString("    另有 " + num(b.Undated) + " 张微信图片只知道是" + which + "的，没算进具体哪天；最多的是 " + strings.Join(chats, "、") + "\n")
	}
	return out.String()
}

// dayCounts is "04-03（96 张）、04-02（71 张）".
func dayCounts(list []timeline.DayCount, unit string) string {
	parts := make([]string, len(list))
	for i, d := range list {
		parts[i] = shortDay(d.Day) + "（" + num(d.Count) + " " + unit + "）"
	}
	return strings.Join(parts, "、")
}

// drillLine is the 下钻 line under the buckets: the first bucket's days,
// the range's trips (media.read) and the first bucket's busiest day.
func drillLine(r timeline.OverviewResult, req timeline.Request) string {
	first := r.Buckets[0]
	parts := []string{"list_days from=" + first.Start + " to=" + first.End}
	if req.Media {
		parts = append(parts, "list_trips from="+r.Coverage.From+" to="+r.Coverage.To)
	}
	switch {
	case req.Media && len(first.TopPhotoDays) > 0:
		parts = append(parts, "get_day date="+first.TopPhotoDays[0].Day)
	case req.Wechat && len(first.TopWxDays) > 0:
		parts = append(parts, "get_day date="+first.TopWxDays[0].Day)
	}
	return "下钻：" + strings.Join(parts, "；") + "\n"
}

func toolListTrips(tc timelineCtx, args map[string]any) (string, bool, error) {
	from, to, msg := timelineDays(args, tc.loc)
	if msg != "" {
		return msg, true, nil
	}
	order := argStr(args, "order")
	if order != "" && order != "desc" && order != "asc" {
		return "order 只能是 desc 或 asc", true, nil
	}
	q := timeline.TripQuery{Request: tc.req, From: from, To: to, Country: argStr(args, "country"), City: argStr(args, "city"),
		Abroad: argBool(args, "abroad"), Asc: order == "asc", Detail: argBool(args, "detail"),
		Limit: clampLimit(argInt(args, "limit", 0), 20, 100), After: argStr(args, "after")}
	if raw := argStr(args, "person"); raw != "" {
		id, _, msg, err := personArg(tc, raw)
		if msg != "" || err != nil {
			return msg, msg != "", err
		}
		q.PersonID = id
	}
	res, err := tc.tl.Trips(q)
	if err != nil {
		return "", false, err
	}
	return tripsText(res, q, tc.loc, tc.now), false, nil
}

// tripsCoverage is list_trips' coverage line (contract §8.2): photos with
// the GPS days, with a person filter the WeChat entry, and the people
// suffix every timeline coverage line ends with (spec §4.1).
func tripsCoverage(r timeline.TripsResult, q timeline.TripQuery, loc *time.Location) string {
	ci := r.Coverage
	plain := ci
	plain.SparseYears = nil
	line := "来源覆盖（" + coverageRange(ci) + "）：" + coverageEntry("照片", ci.Photo, plain, mediaPermission, q.Media, loc) +
		"，其中 " + num(ci.GPSDays) + " 天有定位"
	if len(ci.SparseYears) > 0 {
		line += "（照片很少的年份：" + yearRuns(ci.SparseYears) + "）"
	}
	line += "；旅行只能从带定位的照片看出来，没有定位的出行看不到"
	switch {
	case q.PersonID == "":
	case !q.Wechat:
		line += " · 微信 未计入（令牌缺少 wechat.read）"
	case r.PersonLinked:
		line += " · " + coverageEntry("微信", ci.Wechat, ci, permission, true, loc, "只用来算和 "+r.Person+" 的私聊")
	}
	return line + peopleSuffix(ci.People, q.Request) + "\n"
}

// tripsText is list_trips' answer (contract §8.4).
func tripsText(r timeline.TripsResult, q timeline.TripQuery, loc *time.Location, now time.Time) string {
	var head strings.Builder
	head.WriteString(timelineZoneLine(loc, now))
	head.WriteString(tripsCoverage(r, q, loc))
	head.WriteString(buildingLine(r.Status, loc.String()))
	home, order := r.Home, "倒序"
	if home == "" {
		home = "未知"
	}
	if q.Asc {
		order = "正序"
	}
	head.WriteString("旅行（连续 2 天以上离常住地 50 公里以外；常住地：" + home + "；按开始日期" + order + "；共 " + num(r.Total) + " 次）：\n")
	if len(r.Trips) == 0 {
		return head.String() + "（没有符合条件的旅行）\n"
	}
	blocks := make([]string, len(r.Trips))
	for i, t := range r.Trips {
		blocks[i] = tripBlock(t, r, q, loc)
	}
	tail := func(shown int) string {
		if left := r.Remaining + len(r.Trips) - shown; left > 0 {
			return "（还有 " + num(left) + " 次；继续请传 after=" + r.Trips[shown-1].Start + "）\n"
		}
		return ""
	}
	return fitBlocks(head.String(), blocks, tail)
}

// tripBlock is one trip's line, its handles and (detail) its days.
func tripBlock(t timeline.Trip, r timeline.TripsResult, q timeline.TripQuery, loc *time.Location) string {
	var b strings.Builder
	bridged := ""
	if t.Bridged > 0 {
		bridged = "，其中 " + num(t.Bridged) + " 天没有定位，按前后连了起来"
	}
	b.WriteString(t.Start + "～" + t.End + "（" + num(t.Days) + " 天" + bridged + "）" + t.Place + cityMore(t) + "  照片 " + num(t.Photos) + " 张")
	switch {
	case q.PersonID != "" && t.PersonDays > 0:
		b.WriteString("  同行：" + r.Person + "（照片里 " + num(t.PersonDays) + " 天）")
	case q.PersonID == "" && q.People && len(t.Companions) > 0:
		b.WriteString("  同行：" + companionNames(t.Companions))
	}
	if t.PersonChat > 0 {
		b.WriteString("  期间和 " + r.Person + " 私聊 " + num(t.PersonChat) + " 条（" + num(t.PersonChatDays) + " 天）")
	}
	if t.Abroad {
		b.WriteString("  出国（日期按 " + loc.String() + "，在国外时当地日期可能差一天）")
	}
	b.WriteString("\n    → list_days from=" + t.Start + " to=" + t.End + "；get_day date=" + t.Start + "\n")
	for _, d := range t.DayRows {
		line := "    " + shortDay(d.Day) + placeSuffix(d.City) + " 照片 " + num(d.Photos) + " 张"
		if q.Wechat {
			line += " · 微信 " + num(d.Wx) + " 条"
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}
