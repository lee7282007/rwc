package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/timeline"
)

// fakeTimeline stands in for *timeline.Service: it answers fixed results,
// acts only for the node's account "u1" (any other gets
// timeline.ErrOtherAccount, as the service does) and records every query.
type fakeTimeline struct {
	status    timeline.Status
	overview  timeline.OverviewResult
	trips     timeline.TripsResult
	err       error // every query fails with it
	overviews []timeline.OverviewQuery
	tripQs    []timeline.TripQuery
	days      timeline.DaysResult  // Task 7: what Days answers
	day       timeline.DayResult   // Task 7: what Day answers
	daysQs    []timeline.DaysQuery // Task 7
	dayQs     []timeline.DayQuery  // Task 7
	// Task 8: search_timeline.
	search   timeline.SearchResult  // Search answers it
	searchQs []timeline.SearchQuery // every Search query, in order
}

func (f *fakeTimeline) Status() timeline.Status { return f.status }

func (f *fakeTimeline) Overview(q timeline.OverviewQuery) (timeline.OverviewResult, error) {
	f.overviews = append(f.overviews, q)
	if q.Owner != "u1" {
		return timeline.OverviewResult{}, timeline.ErrOtherAccount
	}
	return f.overview, f.err
}

func (f *fakeTimeline) Trips(q timeline.TripQuery) (timeline.TripsResult, error) {
	f.tripQs = append(f.tripQs, q)
	if q.Owner != "u1" {
		return timeline.TripsResult{}, timeline.ErrOtherAccount
	}
	return f.trips, f.err
}

func (f *fakeTimeline) Days(q timeline.DaysQuery) (timeline.DaysResult, error) {
	f.daysQs = append(f.daysQs, q)
	if q.Owner != "u1" {
		return timeline.DaysResult{}, timeline.ErrOtherAccount
	}
	return f.days, f.err
}

func (f *fakeTimeline) Day(q timeline.DayQuery) (timeline.DayResult, error) {
	f.dayQs = append(f.dayQs, q)
	if q.Owner != "u1" {
		return timeline.DayResult{}, timeline.ErrOtherAccount
	}
	return f.day, f.err
}

// tlNow is 2026-10-09 (a Friday) 10:00 in Shanghai, 22:00 the day before in New York.
var tlNow = time.Date(2026, 10, 9, 2, 0, 0, 0, time.UTC)

// timelineMCP serves the timeline tools over f (and the people tools over
// p, nil for none) at tlNow, home Shanghai, the Mac on New York time.
func timelineMCP(t *testing.T, f *fakeTimeline, p People) http.Handler {
	t.Helper()
	macZoneNewYork(t)
	saved := timelineNow
	timelineNow = func() time.Time { return tlNow }
	t.Cleanup(func() { timelineNow = saved })
	return NewHandler(Deps{Media: Media{Timeline: f, People: p}, Secret: testSecret, Home: homeShanghai(t)})
}

// listedTools is the tool names tools/list gives a token with perms.
func listedTools(t *testing.T, h http.Handler, perms ...string) []string {
	t.Helper()
	res := decodeResult(t, do(t, h, "tools/list", nil, withToken(tokenWith(t, perms...))))
	tools, _ := res["tools"].([]any)
	var names []string
	for _, tool := range tools {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	return names
}

func TestTimelineToolsListFollowsPermissions(t *testing.T) {
	h := timelineMCP(t, &fakeTimeline{}, nil)
	for _, c := range []struct {
		perms []string
		want  []string
	}{
		{[]string{mediaPermission}, []string{"timeline_overview", "list_days", "get_day", "search_timeline", "list_trips"}},
		{[]string{permission}, []string{"timeline_overview", "list_days", "get_day", "search_timeline"}},
		{[]string{permission, mediaPermission}, []string{"timeline_overview", "list_days", "get_day", "search_timeline", "list_trips"}},
		{[]string{calendarPermission}, nil},
	} {
		if got := listedTools(t, h, c.perms...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v: %v, want %v", c.perms, got, c.want)
		}
	}
	off := NewHandler(Deps{Media: Media{}, Secret: testSecret})
	if got := listedTools(t, off, mediaPermission, permission); len(got) != 0 {
		t.Errorf("no timeline runtime: %v", got)
	}
}

func TestTimelineToolDescriptionsAndSchemas(t *testing.T) {
	defs := timelineToolDefs(map[string]bool{mediaPermission: true})
	want := map[string]string{
		"timeline_overview": "按年、月或周汇总一段时间里的照片、微信、转写和录音：每段的张数、条数，去过的地方、出现的人、聊得最多的会话、旅行和最忙的几天，最后给下钻用的参数。" +
			"from/to 可写 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC 3339，只写日期时 to 含当天；都不填是全部时间。granularity 为 year、month 或 week（周一开始；不填时按范围长短自动选）；detail 为 true 时每段多列几项；after 翻页（传上一页末尾给出的值）。" + timelineDescTail,
		"list_days": "按天列出每天的照片、微信、转写、录音和日程的数量，以及地点、人物和旅行。不带条件时默认最近 30 天，没有记录的天也列出；" +
			"可选 person（这天照片里有他，或和他有私聊）、place（这天照片的地名包含这个词）、chat（会话名或 wxid：改为列出这个会话每天的条数和对话段）、activity（数组，同时满足：photos、chat、private_chat、group_chat、transcript、recording、event、away、trip）、order、detail（每天多列聊得最多的会话和各时刻）、limit（默认 31，最多 100）、after（翻页）。" + rangeArgs + "。" + timelineDescTail,
		"get_day": "看某一天：全天日程在前，其余按时间合并列出私聊对话段（不少于 5 条的）、群聊（每群一行）、照片时刻、视频转写、录音和日程，每行下面给打开原文的句柄。" +
			"date 必填（YYYY-MM-DD）；detail 为 true 时列出时刻的全部照片 id 和对话段的消息编号；start、limit（默认 30，最多 100）翻页。" + timelineDescTail,
		"search_timeline": "一个关键词同时搜微信消息（含图片里的字和语音转写）、照片里的字和场景标签、视频和录音的转写、地名、人物，命中按天归组、按时间排，每条带打开原文的句柄。" +
			"keyword 必填；可选 sources（数组：chat、photo_text、transcript、place、person，默认令牌能读的全部）、order（desc 默认；找“第一次”时用 asc）、detail（每天最多 20 条，默认 5 条）、limit（天数，默认 20，最多 50）、after（翻页）。" + rangeArgs + "。" + timelineDescTail,
		"list_trips": "列出多日旅行（连续 2 天以上离常住地 50 公里以外，只能从带定位的照片看出来）：起止日期、去过的城市、照片张数、同行的人、是否出国。" +
			"可选 from/to（和旅行有重叠就算；" + rangeArgs + "）、country 或 city（地名包含这个词）、person（名字、称呼或“我”，需要 people.read；对上了微信的人也算旅行期间的私聊）、abroad 为 true 只看出国的、order（desc 默认，asc 从最早的开始）、detail 为 true 时每天列一行、limit（默认 20，最多 100）、after（翻页）。" + timelineDescTail,
	}
	schemas := map[string]string{
		"timeline_overview": `{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"granularity":{"type":"string","enum":["year","month","week"]},"detail":{"type":"boolean"},"after":{"type":"string"}}}`,
		"list_days":         `{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"person":{"type":"string"},"place":{"type":"string"},"chat":{"type":"string"},"activity":{"type":"array","items":{"type":"string","enum":["photos","chat","private_chat","group_chat","transcript","recording","event","away","trip"]}},"order":{"type":"string","enum":["desc","asc"]},"detail":{"type":"boolean"},"limit":{"type":"integer"},"after":{"type":"string"}}}`,
		"get_day":           `{"type":"object","required":["date"],"properties":{"date":{"type":"string"},"detail":{"type":"boolean"},"start":{"type":"integer"},"limit":{"type":"integer"}}}`,
		"search_timeline":   `{"type":"object","required":["keyword"],"properties":{"keyword":{"type":"string"},"from":{"type":"string"},"to":{"type":"string"},"sources":{"type":"array","items":{"type":"string","enum":["chat","photo_text","transcript","place","person"]}},"order":{"type":"string","enum":["desc","asc"]},"detail":{"type":"boolean"},"limit":{"type":"integer"},"after":{"type":"string"}}}`,
		"list_trips":        `{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"country":{"type":"string"},"city":{"type":"string"},"person":{"type":"string"},"abroad":{"type":"boolean"},"order":{"type":"string","enum":["desc","asc"]},"detail":{"type":"boolean"},"limit":{"type":"integer"},"after":{"type":"string"}}}`,
	}
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
		if d.Description != want[d.Name] {
			t.Errorf("%s description =\n%s\nwant\n%s", d.Name, d.Description, want[d.Name])
		}
		if !strings.HasSuffix(d.Description, timelineDescTail) {
			t.Errorf("%s does not end with timelineDescTail", d.Name)
		}
		if string(d.InputSchema) != schemas[d.Name] || !json.Valid(d.InputSchema) {
			t.Errorf("%s schema = %s", d.Name, d.InputSchema)
		}
	}
	if wantNames := []string{"timeline_overview", "list_days", "get_day", "search_timeline", "list_trips"}; !reflect.DeepEqual(names, wantNames) {
		t.Errorf("defs %v, want %v", names, wantNames)
	}
}

func TestTimelineToolRefusals(t *testing.T) {
	people := &fakePeople{resolve: map[string]faces.Resolution{
		"#3": {Key: "g-3", Label: "未命名 #3"},
	}}
	f := &fakeTimeline{}
	h := timelineMCP(t, f, people)
	for _, c := range []struct {
		name  string
		tool  string
		args  map[string]any
		perms []string
		want  string
	}{
		{"no read permission", "timeline_overview", nil, []string{peopleReadPermission}, "令牌缺少 media.read 和 wechat.read，请在桌面端重新复制 MCP 配置"},
		{"list_trips without media", "list_trips", nil, []string{permission}, "令牌缺少 media.read，请在桌面端重新复制 MCP 配置"},
		{"granularity", "timeline_overview", map[string]any{"granularity": "day"}, []string{mediaPermission}, "granularity 只能是 year、month 或 week"},
		{"order", "list_trips", map[string]any{"order": "newest"}, []string{mediaPermission}, "order 只能是 desc 或 asc"},
		{"bad from", "timeline_overview", map[string]any{"from": "10/01"}, []string{mediaPermission}, rangeFromBad},
		{"bad to", "list_trips", map[string]any{"to": "明天"}, []string{mediaPermission}, rangeToBad},
		{"reversed", "timeline_overview", map[string]any{"from": "2025-05", "to": "2025-04"}, []string{mediaPermission}, rangeReversed},
		{"person without people.read", "list_trips", map[string]any{"person": "妈妈"}, []string{mediaPermission}, "令牌缺少 people.read，请在桌面端重新复制 MCP 配置"},
		{"unnamed group", "list_trips", map[string]any{"person": "#3"}, []string{mediaPermission, peopleReadPermission},
			"“未命名 #3”还没有起名；时间线只按起了名的人物整理，请先在桌面端“人物”页面起名"},
		{"unknown person", "list_trips", map[string]any{"person": "路人"}, []string{mediaPermission, peopleReadPermission}, notFoundText("路人")},
	} {
		got, isErr := callText(t, h, c.tool, c.args, c.perms...)
		if got != c.want || !isErr {
			t.Errorf("%s: %q (isError %v), want %q", c.name, got, isErr, c.want)
		}
	}
	if len(f.overviews)+len(f.tripQs) != 0 {
		t.Errorf("a refused call reached the timeline: %v %v", f.overviews, f.tripQs)
	}

	for _, tool := range []string{"timeline_overview", "list_trips"} {
		got, isErr := callTextAs(t, h, "u2", tool, nil, mediaPermission)
		if got != "时间线只对本节点绑定的账号开放。" || !isErr {
			t.Errorf("%s for another account: %q %v", tool, got, isErr)
		}
	}

	noPeople := timelineMCP(t, &fakeTimeline{}, nil)
	if got, isErr := callText(t, noPeople, "list_trips", map[string]any{"person": "妈妈"}, mediaPermission, peopleReadPermission); got != "本节点没有开启人物识别" || !isErr {
		t.Errorf("person without 人物识别: %q %v", got, isErr)
	}

	off := NewHandler(Deps{Media: Media{}, Secret: testSecret})
	if got, isErr := callText(t, off, "timeline_overview", nil, mediaPermission); got != "本节点的时间线没有启动，详见节点日志" || !isErr {
		t.Errorf("no timeline runtime: %q %v", got, isErr)
	}

	broken := timelineMCP(t, &fakeTimeline{err: errors.New("disk I/O error")}, nil)
	rec := do(t, broken, "tools/call", map[string]any{"name": "timeline_overview", "arguments": map[string]any{}},
		withToken(tokenWith(t, mediaPermission)))
	var resp struct {
		Error *rpcError `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Error == nil || resp.Error.Message != "disk I/O error" {
		t.Errorf("a timeline fault is not an RPC error: %s", rec.Body.String())
	}
}

func TestTimelineToolsPassTheQuery(t *testing.T) {
	people := &fakePeople{resolve: map[string]faces.Resolution{
		"妈妈": {Key: "p-a1111111-1111-4111-8111-111111111111", Label: "测试妈妈"},
	}}
	f := &fakeTimeline{overview: timeline.OverviewResult{Granularity: timeline.GranMonth}}
	h := timelineMCP(t, f, people)
	// An RFC 3339 "to" is its day in the home zone: 23:30 UTC is the next morning in Shanghai.
	callText(t, h, "timeline_overview", map[string]any{"from": "2025-04", "to": "2025-06-10T23:30:00Z",
		"granularity": "month", "detail": true, "after": "2025-06-01"}, mediaPermission, permission)
	wantReq := timeline.Request{Owner: "u1", Today: "2026-10-09", Media: true, Wechat: true}
	wantO := timeline.OverviewQuery{Request: wantReq, From: "2025-04-01", To: "2025-06-11", Granularity: "month",
		Detail: true, After: "2025-06-01"}
	if len(f.overviews) != 1 || !reflect.DeepEqual(f.overviews[0], wantO) {
		t.Errorf("overview query = %+v\nwant %+v", f.overviews, wantO)
	}

	callText(t, h, "list_trips", map[string]any{"from": "2025", "country": "日本", "city": "京都", "person": "妈妈",
		"abroad": true, "order": "asc", "detail": true, "limit": 500, "after": "2025-04-01"},
		mediaPermission, peopleReadPermission, calendarPermission)
	callText(t, h, "list_trips", nil, mediaPermission)
	wantT := []timeline.TripQuery{
		{Request: timeline.Request{Owner: "u1", Today: "2026-10-09", Media: true, People: true, Calendar: true},
			From: "2025-01-01", Country: "日本", City: "京都", PersonID: "a1111111-1111-4111-8111-111111111111",
			Abroad: true, Asc: true, Detail: true, Limit: 100, After: "2025-04-01"},
		{Request: timeline.Request{Owner: "u1", Today: "2026-10-09", Media: true}, Limit: 20},
	}
	if !reflect.DeepEqual(f.tripQs, wantT) {
		t.Errorf("trip queries = %+v\nwant %+v", f.tripQs, wantT)
	}
}

// Search records q and answers f.search (and f.err); another account than
// "u1" is refused, as the Service refuses it.
func (f *fakeTimeline) Search(q timeline.SearchQuery) (timeline.SearchResult, error) {
	f.searchQs = append(f.searchQs, q)
	if q.Owner != "u1" {
		return timeline.SearchResult{}, timeline.ErrOtherAccount
	}
	return f.search, f.err
}
