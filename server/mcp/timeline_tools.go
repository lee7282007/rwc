package mcp

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/lee7282007/rwc/server/timeline"
	"github.com/lee7282007/rwc/server/wechat"
)

// Timeline answers the timeline tools and the "timeline" status (implemented by *timeline.Service).
type Timeline interface {
	Status() timeline.Status                                            // Task 5
	Overview(q timeline.OverviewQuery) (timeline.OverviewResult, error) // Task 6
	Trips(q timeline.TripQuery) (timeline.TripsResult, error)           // Task 6
	Days(q timeline.DaysQuery) (timeline.DaysResult, error)             // Task 7
	Day(q timeline.DayQuery) (timeline.DayResult, error)                // Task 7
	Search(q timeline.SearchQuery) (timeline.SearchResult, error)       // Task 8
}

var _ Timeline = (*timeline.Service)(nil)

// timelineNow is the clock the timeline tools read; tests set it.
var timelineNow = time.Now

// timelineCtx is one timeline call.
type timelineCtx struct {
	tl     Timeline
	people People        // nil without 人物识别
	wc     *wechat.Store // nil when WeChat is off
	req    timeline.Request
	loc    *time.Location
	now    time.Time // timelineNow() in loc
}

// timelineToolDefs lists the timeline tools the token may call (contract
// §8.8): timeline_overview, list_days, get_day and search_timeline with
// wechat.read or media.read, list_trips with media.read.
func timelineToolDefs(perms map[string]bool) []toolDef {
	var defs []toolDef
	if perms[permission] || perms[mediaPermission] {
		defs = append(defs, toolDef{
			Name: "timeline_overview",
			Description: "按年、月或周汇总一段时间里的照片、微信、转写和录音：每段的张数、条数，去过的地方、出现的人、聊得最多的会话、旅行和最忙的几天，最后给下钻用的参数。" +
				rangeArgs + "；都不填是全部时间。granularity 为 year、month 或 week（周一开始；不填时按范围长短自动选）；detail 为 true 时每段多列几项；after 翻页（传上一页末尾给出的值）。" + timelineDescTail,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"granularity":{"type":"string","enum":["year","month","week"]},"detail":{"type":"boolean"},"after":{"type":"string"}}}`),
		})
		defs = append(defs, listDaysDef(), getDayDef())
		defs = append(defs, searchTimelineDef())
	}
	if perms[mediaPermission] {
		defs = append(defs, toolDef{
			Name: "list_trips",
			Description: "列出多日旅行（连续 2 天以上离常住地 50 公里以外，只能从带定位的照片看出来）：起止日期、去过的城市、照片张数、同行的人、是否出国。" +
				"可选 from/to（和旅行有重叠就算；" + rangeArgs + "）、country 或 city（地名包含这个词）、person（名字、称呼或“我”，需要 people.read；对上了微信的人也算旅行期间的私聊）、abroad 为 true 只看出国的、order（desc 默认，asc 从最早的开始）、detail 为 true 时每天列一行、limit（默认 20，最多 100）、after（翻页）。" + timelineDescTail,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"country":{"type":"string"},"city":{"type":"string"},"person":{"type":"string"},"abroad":{"type":"boolean"},"order":{"type":"string","enum":["desc","asc"]},"detail":{"type":"boolean"},"limit":{"type":"integer"},"after":{"type":"string"}}}`),
		})
	}
	return defs
}

func isTimelineTool(name string) bool {
	switch name {
	case "timeline_overview", "list_trips", "list_days", "get_day", "search_timeline":
		return true
	}
	return false
}

// callTimelineTool answers a timeline tool for userID (contract §8.8): the
// refusals in order, then the tool; another account's token is refused.
func (s *server) callTimelineTool(name string, args map[string]any, perms map[string]bool, userID string) (string, bool, error) {
	tl := s.timeline()
	if tl == nil {
		return "本节点的时间线没有启动，详见节点日志", true, nil
	}
	if !perms[permission] && !perms[mediaPermission] {
		return "令牌缺少 media.read 和 wechat.read，请在桌面端重新复制 MCP 配置", true, nil
	}
	if name == "list_trips" && !perms[mediaPermission] {
		return "令牌缺少 media.read，请在桌面端重新复制 MCP 配置", true, nil
	}
	loc := s.home()
	now := timelineNow().In(loc)
	tc := timelineCtx{tl: tl, people: s.people(), wc: s.wechatState().Store,
		req: timelineRequest(perms, userID, now.Format(timeline.DayLayout)), loc: loc, now: now}
	var text string
	var isErr bool
	var err error
	switch name {
	case "timeline_overview":
		text, isErr, err = toolTimelineOverview(tc, args)
	case "list_days":
		text, isErr, err = toolListDays(tc, args)
	case "get_day":
		text, isErr, err = toolGetDay(tc, args)
	case "search_timeline":
		text, isErr, err = toolSearchTimeline(tc, args)
	case "list_trips":
		text, isErr, err = toolListTrips(tc, args)
	}
	if errors.Is(err, timeline.ErrOtherAccount) {
		return "时间线只对本节点绑定的账号开放。", true, nil
	}
	return text, isErr, err
}
