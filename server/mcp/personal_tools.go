package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/personal"
)

// personalNow is the clock the calendar and contacts tools read; tests set it.
var personalNow = time.Now

const (
	defaultEventLimit   = 100
	maxEventLimit       = 500
	defaultContactLimit = 20
	maxContactLimit     = 100
	defaultBirthdayDays = 30
	maxBirthdayDays     = 366
)

func calendarToolDefs() []toolDef {
	return []toolDef{
		{
			Name:        "list_calendars",
			Description: "列出手机同步到本节点的日历：每台设备的日历名、账户、日程数和最近同步时间。时间按手机日程的时区显示。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		},
		{
			Name: "list_events",
			Description: "按时间查手机日历里的日程（按开始时间升序）。" + rangeArgs + "；默认今天 00:00 起 7 天。" +
				"keyword 匹配标题、地点、备注、参会人；calendar 匹配日历名（包含即可）；" +
				"include_deleted 为 true 时也显示手机上已删除的日程和超过 30 天没有同步的设备上的日程（默认否）；limit 默认 100，最多 500。" +
				"参会人不含组织者。日期和时间按手机日程的时区（结果第一行写明时区和那里现在的日期时间）；" +
				"今天、明天也按这个时区算，不确定那里是哪天时先不带 from/to 调用一次。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"keyword":{"type":"string"},"calendar":{"type":"string"},"include_deleted":{"type":"boolean"},"limit":{"type":"integer"}}}`),
		},
		{
			Name:        "get_event",
			Description: "查看一条日程的全部信息：完整备注、全部参会人与答复、重复规则、链接、日历与账户、同步与删除时间。id 必填（list_events 结果里的 id）。时间按手机日程的时区（结果第一行写明）。",
			InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		},
	}
}

func contactsToolDefs() []toolDef {
	return []toolDef{
		{
			Name: "search_contacts",
			Description: "搜索手机通讯录（这是手机通讯录；微信联系人用 get_contact）。query 匹配名字、昵称、公司、电话、邮箱；" +
				"电话至少 4 位数字，按包含匹配，+86 可省略；不传 query 列出全部。" +
				"include_deleted 为 true 时也显示手机上已删除的联系人和超过 30 天没有同步的设备上的联系人；limit 默认 20，最多 100。" +
				"删除日期按手机日程的时区。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"include_deleted":{"type":"boolean"},"limit":{"type":"integer"}}}`),
		},
		{
			Name: "get_contact_card",
			Description: "查看一个联系人的完整名片：全部电话、邮箱、地址、生日与纪念日、关系、分组、是否有头像。" +
				"这是手机通讯录；微信联系人用 get_contact。id 必填（search_contacts 结果里的 id）。时间按手机日程的时区显示。",
			InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		},
		{
			Name: "upcoming_birthdays",
			Description: "列出手机通讯录里接下来 days 天内（含今天）的生日和纪念日，知道年份时给出岁数或周年；" +
				"2 月 29 日在平年按 2 月 28 日算。days 默认 30，最多 366。“今天”按手机日程的时区（结果第一行写明）。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"days":{"type":"integer"}}}`),
		},
	}
}

func isCalendarTool(name string) bool {
	switch name {
	case "list_calendars", "list_events", "get_event":
		return true
	}
	return false
}

func isContactsTool(name string) bool {
	switch name {
	case "search_contacts", "get_contact_card", "upcoming_birthdays":
		return true
	}
	return false
}

// callCalendarTool answers a calendar tool from owner's rows only.
func callCalendarTool(m Media, owner, name string, args map[string]any) (string, bool, error) {
	switch name {
	case "list_calendars":
		return toolListCalendars(m, owner)
	case "list_events":
		return toolListEvents(m, owner, args)
	default:
		return toolGetEvent(m, owner, args)
	}
}

// callContactsTool answers a contacts tool from owner's rows only.
func callContactsTool(m Media, owner, name string, args map[string]any) (string, bool, error) {
	switch name {
	case "search_contacts":
		return toolSearchContacts(m, owner, args)
	case "get_contact_card":
		return toolGetContactCard(m, owner, args)
	default:
		return toolUpcomingBirthdays(m, owner, args)
	}
}

func argBool(args map[string]any, key string) bool {
	v, _ := args[key].(bool)
	return v
}

func clampLimit(v, def, max int) int {
	if v <= 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}

// eventRange reads list_events' from/to through parseRange, dates being days
// in loc, as a half-open range: "to" is exclusive, one second after
// parseRange's inclusive end, so a date-only "to" covers that whole day and
// an RFC 3339 "to" its own second. With neither, it is today 00:00 in loc
// plus 7 days; with one, the other is 7 days away. The range is never empty:
// parseRange refuses a "from" after "to".
func eventRange(args map[string]any, now time.Time, loc *time.Location) (from, to time.Time, msg string) {
	rawFrom, rawTo := argStr(args, "from"), argStr(args, "to")
	if from, to, msg = parseRange(rawFrom, rawTo, loc); msg != "" {
		return from, to, msg
	}
	if !to.IsZero() {
		to = to.Add(time.Second)
	}
	switch {
	case rawFrom == "" && rawTo == "":
		l := now.In(loc)
		from = time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
		to = from.AddDate(0, 0, 7)
	case rawTo == "":
		to = from.AddDate(0, 0, 7)
	case rawFrom == "":
		from = to.AddDate(0, 0, -7)
	}
	return from, to, ""
}

// parsePersonalID reads "ev12" / "ct7" (or a bare "12").
func parsePersonalID(raw, prefix string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(raw), prefix), 10, 64)
	return id, err == nil && id > 0
}

// deviceNames looks up the phones' names; the ids stand in when it can't.
func deviceNames(m Media, ids []string) map[string]string {
	if m.DB == nil || len(ids) == 0 {
		return map[string]string{}
	}
	names, err := m.DB.GetDeviceNames(ids)
	if err != nil {
		return map[string]string{}
	}
	return names
}

func deviceLabel(names map[string]string, id string) string {
	if n := names[id]; n != "" {
		return n
	}
	return id
}

// staleLabels names the owner's devices whose last sync of kind is more than
// personal.StaleAfter before the newest one, sorted.
func staleLabels(m Media, owner string, kind personal.Kind) ([]string, error) {
	stale, err := m.Personal.StaleDevices(owner, kind)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(stale))
	for id, ok := range stale {
		if ok {
			ids = append(ids, id)
		}
	}
	names := deviceNames(m, ids)
	labels := make([]string, 0, len(ids))
	for _, id := range ids {
		labels = append(labels, deviceLabel(names, id))
	}
	sort.Strings(labels)
	return labels, nil
}

// withNote puts note on its own line after text.
func withNote(text, note string) string {
	if note == "" {
		return text
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + note
}

// zoneLine heads list_events, get_event and upcoming_birthdays: the zone
// their times and "today" are in, so the AI can convert, and the date and
// time there now. The AI takes "today" from the Mac's date, which during the
// Beijing morning is still yesterday in New York; the date here lets it
// notice. loc is personal.Store.DisplayZone's answer; time.Local itself
// means the phone's calendar named no zone and the node's own is used (so is
// a nil loc), and home (personal.Store.HomeZone) that the node's home zone
// setting stood in for it.
func zoneLine(loc, home *time.Location, now time.Time) string {
	if loc == nil || loc == time.Local {
		l := now.In(time.Local)
		return "时间按本机时区（UTC" + l.Format("-07:00") + "）显示，现在是 " + nowText(l) + "\n"
	}
	if loc == home {
		return "时间按 " + loc.String() + "（本机设置的常用时区）显示，那里现在是 " + nowText(now.In(loc)) + "\n"
	}
	return "时间按 " + loc.String() + "（手机日程的时区）显示，那里现在是 " + nowText(now.In(loc)) + "\n"
}

// nowText is the zone line's date and time: "2026-10-02 周五 11:30".
func nowText(t time.Time) string {
	return t.Format("2006-01-02") + " " + weekdayCN[t.Weekday()] + " " + t.Format("15:04")
}

func toolListCalendars(m Media, owner string) (string, bool, error) {
	loc, err := m.Personal.DisplayZone(owner)
	if err != nil {
		return "", false, err
	}
	sums, err := m.Personal.ListCalendars(owner)
	if err != nil {
		return "", false, err
	}
	states, err := m.Personal.SyncStates(owner, personal.KindCalendar)
	if err != nil {
		return "", false, err
	}
	stale, err := m.Personal.StaleDevices(owner, personal.KindCalendar)
	if err != nil {
		return "", false, err
	}
	if len(sums) == 0 && len(states) == 0 {
		return "还没有从手机同步过日历。在手机 App “我的”里打开“备份日历”即可。", false, nil
	}
	synced := map[string]time.Time{}
	for _, st := range states {
		synced[st.DeviceID] = st.LastManifestAt
	}
	byDevice := map[string][]personal.CalendarSummary{}
	for _, c := range sums {
		byDevice[c.DeviceID] = append(byDevice[c.DeviceID], c)
	}
	ids := make([]string, 0, len(synced)+len(byDevice))
	for id := range synced {
		ids = append(ids, id)
	}
	for id := range byDevice {
		if _, ok := synced[id]; !ok {
			ids = append(ids, id)
		}
	}
	names := deviceNames(m, ids)
	sort.Slice(ids, func(i, j int) bool {
		li, lj := deviceLabel(names, ids[i]), deviceLabel(names, ids[j])
		if li != lj {
			return li < lj
		}
		return ids[i] < ids[j]
	})
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(deviceLabel(names, id))
		if at, ok := synced[id]; ok && !at.IsZero() {
			fmt.Fprintf(&b, "（最近同步 %s", at.In(loc).Format(listTimeLayout))
			if stale[id] {
				b.WriteString("，超过 30 天没有同步，默认不显示")
			}
			b.WriteString("）")
		}
		b.WriteString("\n")
		if len(byDevice[id]) == 0 {
			b.WriteString("    （没有日程）\n")
		}
		for _, c := range byDevice[id] {
			b.WriteString("    " + c.CalendarName)
			if c.AccountName != "" {
				fmt.Fprintf(&b, "（%s）", c.AccountName)
			}
			fmt.Fprintf(&b, "：%d 个日程\n", c.Events)
		}
	}
	return b.String(), false, nil
}

func toolListEvents(m Media, owner string, args map[string]any) (string, bool, error) {
	loc, err := m.Personal.DisplayZone(owner)
	if err != nil {
		return "", false, err
	}
	now := personalNow()
	from, to, msg := eventRange(args, now, loc)
	if msg != "" {
		return msg, true, nil
	}
	includeDeleted := argBool(args, "include_deleted")
	events, more, err := m.Personal.ListEvents(personal.EventFilter{
		Owner: owner, From: from, To: to,
		Keyword: argStr(args, "keyword"), Calendar: argStr(args, "calendar"),
		IncludeDeleted: includeDeleted,
		Limit:          clampLimit(argInt(args, "limit", 0), defaultEventLimit, maxEventLimit),
		Location:       loc,
	})
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	b.WriteString(zoneLine(loc, m.Personal.HomeZone(), now))
	if len(events) == 0 {
		b.WriteString("这段时间没有日程。")
	}
	for _, e := range events {
		b.WriteString(eventLine(e, loc))
	}
	if more {
		fmt.Fprintf(&b, "（还有更多，缩小时间范围或提高 limit，最多 %d）\n", maxEventLimit)
	}
	note := ""
	if !includeDeleted {
		labels, err := staleLabels(m, owner, personal.KindCalendar)
		if err != nil {
			return "", false, err
		}
		note = staleNote(labels, true)
	}
	return withNote(b.String(), note), false, nil
}

func toolGetEvent(m Media, owner string, args map[string]any) (string, bool, error) {
	raw := argStr(args, "id")
	id, ok := parsePersonalID(raw, "ev")
	if !ok {
		return "id 必填。", true, nil
	}
	e, err := m.Personal.GetEvent(owner, id)
	if err != nil {
		return "", false, err
	}
	if e == nil {
		return fmt.Sprintf("找不到日程 %q。", raw), true, nil
	}
	stale, err := m.Personal.StaleDevices(owner, personal.KindCalendar)
	if err != nil {
		return "", false, err
	}
	loc, err := m.Personal.DisplayZone(owner)
	if err != nil {
		return "", false, err
	}
	names := deviceNames(m, []string{e.DeviceID})
	return zoneLine(loc, m.Personal.HomeZone(), personalNow()) + eventDetail(*e, deviceLabel(names, e.DeviceID), stale[e.DeviceID], loc), false, nil
}

func toolSearchContacts(m Media, owner string, args map[string]any) (string, bool, error) {
	loc, err := m.Personal.DisplayZone(owner)
	if err != nil {
		return "", false, err
	}
	includeDeleted := argBool(args, "include_deleted")
	contacts, more, err := m.Personal.SearchContacts(personal.ContactFilter{
		Owner: owner, Query: argStr(args, "query"), IncludeDeleted: includeDeleted,
		Limit: clampLimit(argInt(args, "limit", 0), defaultContactLimit, maxContactLimit),
	})
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	if len(contacts) == 0 {
		b.WriteString("没有找到符合条件的联系人。")
	}
	for _, c := range contacts {
		b.WriteString(contactLine(c, loc))
	}
	if more {
		fmt.Fprintf(&b, "（还有更多，换个关键字或提高 limit，最多 %d）\n", maxContactLimit)
	}
	note := ""
	if !includeDeleted {
		labels, err := staleLabels(m, owner, personal.KindContacts)
		if err != nil {
			return "", false, err
		}
		note = staleNote(labels, true)
	}
	return withNote(b.String(), note), false, nil
}

func toolGetContactCard(m Media, owner string, args map[string]any) (string, bool, error) {
	raw := argStr(args, "id")
	id, ok := parsePersonalID(raw, "ct")
	if !ok {
		return "id 必填。", true, nil
	}
	c, err := m.Personal.GetContact(owner, id)
	if err != nil {
		return "", false, err
	}
	if c == nil {
		return fmt.Sprintf("找不到联系人 %q。", raw), true, nil
	}
	stale, err := m.Personal.StaleDevices(owner, personal.KindContacts)
	if err != nil {
		return "", false, err
	}
	loc, err := m.Personal.DisplayZone(owner)
	if err != nil {
		return "", false, err
	}
	names := deviceNames(m, []string{c.DeviceID})
	return contactCard(*c, deviceLabel(names, c.DeviceID), stale[c.DeviceID], loc), false, nil
}

func toolUpcomingBirthdays(m Media, owner string, args map[string]any) (string, bool, error) {
	days := clampLimit(argInt(args, "days", 0), defaultBirthdayDays, maxBirthdayDays)
	contacts, err := m.Personal.DatedContacts(owner)
	if err != nil {
		return "", false, err
	}
	loc, err := m.Personal.DisplayZone(owner)
	if err != nil {
		return "", false, err
	}
	now := personalNow()
	dates := personal.UpcomingDates(contacts, now.In(loc), days)
	var b strings.Builder
	b.WriteString(zoneLine(loc, m.Personal.HomeZone(), now))
	if len(dates) == 0 {
		fmt.Fprintf(&b, "未来 %d 天没有生日或纪念日。", days)
	}
	for _, u := range dates {
		b.WriteString(birthdayLine(u))
	}
	labels, err := staleLabels(m, owner, personal.KindContacts)
	if err != nil {
		return "", false, err
	}
	return withNote(b.String(), staleNote(labels, false)), false, nil
}
