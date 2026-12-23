package mcp

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/timeline"
	"github.com/lee7282007/rwc/server/wechat"
)

const (
	searchTimelineLimit = 20 // days per page by default (contract §6.7.9)
	searchTimelineMax   = 50
	searchKeywordBad    = "keyword 必填"
	searchSourcesBad    = "sources 只能从 chat、photo_text、transcript、place、person 里选"
	searchAfterBad      = "after 只能是上一页末尾给出的日期（YYYY-MM-DD）"
)

// searchSourceOrder is the five sources in the order the coverage line
// and the cap notes name them (contract §8.2).
var searchSourceOrder = []string{timeline.SrcChat, timeline.SrcPhotoText, timeline.SrcTranscript, timeline.SrcPlace, timeline.SrcPerson}

// searchSourceNames names a capped source in its cap note.
var searchSourceNames = map[string]string{timeline.SrcChat: "微信", timeline.SrcPhotoText: "图中文字", timeline.SrcTranscript: "转写"}

// searchTimelineDef is search_timeline's listing (contract §8.9).
func searchTimelineDef() toolDef {
	return toolDef{
		Name: "search_timeline",
		Description: "一个关键词同时搜微信消息（含图片里的字和语音转写）、照片里的字和场景标签、视频和录音的转写、地名、人物，命中按天归组、按时间排，每条带打开原文的句柄。" +
			"keyword 必填；可选 sources（数组：chat、photo_text、transcript、place、person，默认令牌能读的全部）、order（desc 默认；找“第一次”时用 asc）、detail（每天最多 20 条，默认 5 条）、limit（天数，默认 20，最多 50）、after（翻页）。" + rangeArgs + "。" + timelineDescTail,
		InputSchema: json.RawMessage(`{"type":"object","required":["keyword"],"properties":{"keyword":{"type":"string"},"from":{"type":"string"},"to":{"type":"string"},"sources":{"type":"array","items":{"type":"string","enum":["chat","photo_text","transcript","place","person"]}},"order":{"type":"string","enum":["desc","asc"]},"detail":{"type":"boolean"},"limit":{"type":"integer"},"after":{"type":"string"}}}`),
	}
}

// toolSearchTimeline answers search_timeline (contract §8.7, §8.8).
func toolSearchTimeline(tc timelineCtx, args map[string]any) (string, bool, error) {
	keyword := argStr(args, "keyword")
	if keyword == "" {
		return searchKeywordBad, true, nil
	}
	from, to, msg := timelineDays(args, tc.loc)
	if msg != "" {
		return msg, true, nil
	}
	q := timeline.SearchQuery{Request: tc.req, Keyword: keyword, From: from, To: to, Detail: argBool(args, "detail"),
		Limit: clampLimit(argInt(args, "limit", 0), searchTimelineLimit, searchTimelineMax), After: argStr(args, "after")}
	switch argStr(args, "order") {
	case "", "desc":
	case "asc":
		q.Asc = true
	default:
		return orderBad, true, nil
	}
	for _, src := range argStrings(args, "sources") {
		if !slices.Contains(searchSourceOrder, src) {
			return searchSourcesBad, true, nil
		}
		if !slices.Contains(q.Sources, src) {
			q.Sources = append(q.Sources, src)
		}
	}
	if q.After != "" {
		if _, err := time.Parse(timeline.DayLayout, q.After); err != nil {
			return searchAfterBad, true, nil
		}
	}
	res, err := tc.tl.Search(q)
	if err != nil {
		return "", false, err
	}
	return searchTimelineText(res, q, tc.loc, tc.now), false, nil
}

// searchTimelineText is search_timeline's answer (contract §8.7).
func searchTimelineText(r timeline.SearchResult, q timeline.SearchQuery, loc *time.Location, now time.Time) string {
	var head strings.Builder
	head.WriteString(timelineZoneLine(loc, now))
	head.WriteString(searchCoverageLine(r, q, loc))
	if q.Asc {
		head.WriteString("按时间正序；最早的命中只是记录里最早的，早于各来源起始日的事查不到\n")
	}
	head.WriteString(buildingLine(r.Status, loc.String()))
	if len(r.Days) == 0 {
		return head.String() + "“" + q.Keyword + "”：没有命中。\n"
	}
	order, perDay := "倒序", 5
	if q.Asc {
		order = "正序"
	}
	if q.Detail {
		perDay = 20
	}
	head.WriteString("“" + q.Keyword + "”：命中 " + num(r.DayTotal) + " 天，按时间" + order + "，每天最多 " + strconv.Itoa(perDay) + " 条\n")
	blocks := make([]string, len(r.Days))
	for i, d := range r.Days {
		blocks[i] = searchDayBlock(d, q.Keyword, loc)
	}
	tail := func(shown int) string {
		if left := r.Remaining + len(r.Days) - shown; left > 0 {
			return "（还有 " + num(left) + " 天；继续请传 after=" + r.Days[shown-1].Day + "）\n"
		}
		return ""
	}
	return fitBlocks(head.String(), blocks, tail)
}

// searchCoverageLine is search_timeline's coverage line (contract §8.2):
// the sources asked for (all five when none), each as the token reads it;
// the people suffix when the person entry is left out (that entry says the
// people state itself); then a note per capped source.
func searchCoverageLine(r timeline.SearchResult, q timeline.SearchQuery, loc *time.Location) string {
	ci := r.Coverage
	var parts []string
	person := false
	for _, src := range searchSourceOrder {
		if len(q.Sources) > 0 && !slices.Contains(q.Sources, src) {
			continue
		}
		switch src {
		case timeline.SrcChat:
			parts = append(parts, coverageEntry("微信", ci.Wechat, ci, permission, q.Wechat, loc))
		case timeline.SrcPhotoText:
			parts = append(parts, "图中文字 "+coverageEntry("照片", ci.Photo, ci, mediaPermission, q.Media, loc))
		case timeline.SrcTranscript:
			parts = append(parts, coverageEntry("转写", ci.Transcript, ci, mediaPermission, q.Media, loc))
		case timeline.SrcPlace:
			if q.Media {
				parts = append(parts, "地名 "+num(ci.GPSDays)+" 天有定位")
			} else {
				parts = append(parts, "地名 未计入（令牌缺少 "+mediaPermission+"）")
			}
		case timeline.SrcPerson:
			person = true
			switch {
			case !q.People:
				parts = append(parts, "人物 未计入（令牌缺少 "+peopleReadPermission+"）")
			case ci.People.State == timeline.SourceOff:
				parts = append(parts, "人物 未计入（人物识别已关闭）")
			case ci.People.State == timeline.SourceError:
				parts = append(parts, "人物 暂时读不到（出错，稍后重试）")
			case strings.HasPrefix(ci.People.Note, "人物识别进行中"):
				parts = append(parts, "人物 "+num(ci.People.Days)+" 天有（"+ci.People.Note+"）")
			default:
				parts = append(parts, "人物 "+num(ci.People.Days)+" 天有")
			}
		}
	}
	line := "来源覆盖（" + coverageRange(ci) + "）：" + strings.Join(parts, " · ")
	if !person {
		line += peopleSuffix(ci.People, q.Request)
	}
	edge := "最近"
	if q.Asc {
		edge = "最早"
	}
	for _, src := range searchSourceOrder {
		if name, ok := searchSourceNames[src]; ok && slices.Contains(r.Capped, src) {
			n := num(timeline.MaxSourceHits)
			line += "；" + name + "命中超过 " + n + " 条，只按" + edge + "的 " + n + " 条归组；缩小时间范围可以看全"
		}
	}
	return line + "\n"
}

// searchDayBlock is one day: its line, each shown hit with its handle, and
// how many more the day has.
func searchDayBlock(d timeline.SearchDay, keyword string, loc *time.Location) string {
	var b strings.Builder
	b.WriteString(dayLabel(d.Day))
	if d.Trip != nil {
		b.WriteString("  [旅行 " + dayRange(d.Trip.Start, d.Trip.End) + "]")
	}
	b.WriteString("\n")
	for _, h := range d.Hits {
		b.WriteString(searchHitBlock(h, d.Day, keyword, loc))
	}
	if more := d.HitCount - len(d.Hits); more > 0 {
		b.WriteString("    （这天还有 " + num(more) + " 条）\n")
	}
	return b.String()
}

// searchHitBlock is one hit's line and, under it, the handle that opens it
// (contract §8.7).
func searchHitBlock(h timeline.Hit, day, keyword string, loc *time.Location) string {
	clock := "[" + clockHM(h.At, loc) + "] "
	var line, handle string
	switch h.Source {
	case timeline.SrcChat:
		kind := "私聊"
		if h.ChatKind == wechat.ChatGroup {
			kind = "群"
		}
		who := ""
		if h.Speaker != "" {
			who = " " + h.Speaker
		}
		line = clock + kind + " " + h.ChatName + " #" + strconv.FormatInt(h.LocalID, 10) + who + "：" + h.Snippet
		handle = "get_messages chat=" + h.ChatID + " from=" + instant(h.At-1800, loc) + " to=" + instant(h.At+1800, loc)
	case timeline.SrcPhotoText:
		line = clock + "图中文字 照片 " + h.PhotoID + "：" + h.Snippet
		if len(h.AlsoChats) > 0 {
			sent := make([]string, len(h.AlsoChats))
			for i, c := range h.AlsoChats {
				sent[i] = c.Name + " #" + strconv.FormatInt(c.LocalID, 10) + " 发过"
			}
			line += "（也在微信 " + strings.Join(sent, "、") + "）"
		}
		handle = "get_photo id=" + h.PhotoID
	case timeline.SrcTranscript:
		label, kind := "视频转写", ""
		if h.MediaKind == "recording" {
			label, kind = "录音转写", " kind=recording"
		}
		line = clock + label + " " + h.MediaID + "：" + h.Snippet
		handle = "get_transcript id=" + h.MediaID + kind
	case timeline.SrcPlace:
		line = clock + "地点 " + h.Place + "：照片 " + num(h.Shots) + " 张"
		handle = "search_photos from=" + day + " to=" + day + " place=" + keyword
	case timeline.SrcPerson:
		var parts []string
		if h.Shots > 0 {
			parts = append(parts, "照片 "+num(h.Shots)+" 张")
		}
		if h.Private > 0 {
			parts = append(parts, "私聊 "+num(h.Private)+" 条")
		}
		line = "人物 " + h.Person + "：" + strings.Join(parts, " · ")
		handle = "list_days person=p-" + h.PersonID + " from=" + day + " to=" + day
	}
	return "    " + line + "\n        → " + handle + "\n"
}
