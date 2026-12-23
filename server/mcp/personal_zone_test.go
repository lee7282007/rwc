package mcp

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/personal"
)

// The node's Mac runs New York time; the phone and its user are on Beijing
// time. The calendar and contacts tools must count days and show times the
// way the phone does.

// personalClockNewYork pins the tools' clock to now and the Mac's zone to
// America/New_York, this node's real zone, for one test.
func personalClockNewYork(t *testing.T, now time.Time) {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	savedLocal, savedNow := time.Local, personalNow
	time.Local = ny
	personalNow = func() time.Time { return now }
	t.Cleanup(func() { time.Local, personalNow = savedLocal, savedNow })
}

// zoneNow is 2026-10-01 23:30 in New York, already 2026-10-02 (a Friday)
// 11:30 in Beijing.
var zoneNow = time.Date(2026, 10, 2, 3, 30, 0, 0, time.UTC)

// The phone first synced at 00:30 on 10-02 Beijing time (12:30 on 10-01 in
// New York); its next manifest, at 04:00 on 10-02 Beijing time (still 16:00
// on 10-01 in New York), no longer had 取消的会议.
var (
	zoneSyncAt   = time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)
	zoneDeleteAt = time.Date(2026, 10, 1, 20, 0, 0, 0, time.UTC)

	zoneReview    = phoneEvent(workCal, "工作", "2B3C4D5E-6F7A-4B8C-9D0E-1F2A3B4C5D6E", "项目评审", "2026-10-02T01:20:00Z", "2026-10-02T02:00:00Z")  // 09:20 Beijing
	zoneLunch     = phoneEvent(workCal, "工作", "3C4D5E6F-7A8B-4C9D-8E0F-2A3B4C5D6E7F", "午饭", "2026-10-02T04:00:00Z", "2026-10-02T05:00:00Z")    // 12:00 Beijing
	zoneYesterday = phoneEvent(workCal, "工作", "4D5E6F7A-8B9C-4DAE-9F10-3B4C5D6E7F8A", "客户电话", "2026-10-01T07:00:00Z", "2026-10-01T08:00:00Z")  // 10-01 15:00 Beijing
	zoneLate      = phoneEvent(workCal, "工作", "5E6F7A8B-9CAD-4EBF-8021-4C5D6E7F8A9B", "夜间发布", "2026-10-08T15:00:00Z", "2026-10-08T15:30:00Z")  // 10-08 23:00 Beijing
	zoneCancelled = phoneEvent(workCal, "工作", "6F7A8B9C-ADBE-4FC0-9132-5D6E7F8A9BAC", "取消的会议", "2026-10-03T02:00:00Z", "2026-10-03T03:00:00Z") // 10-03 10:00 Beijing

	zoneHewei = personal.ContactItem{Key: "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson", FP: phoneFP("zone-hewei"), DisplayName: "何伟",
		Dates: []personal.ContactDate{{Year: 1990, Month: 10, Day: 2, Label: "birthday"}}}
	zoneYang = personal.ContactItem{Key: "7C2B9A10-3D4E-4F5A-8B6C-9D0E1F2A3B4C:ABPerson", FP: phoneFP("zone-yang"), DisplayName: "杨云鹏",
		Dates: []personal.ContactDate{{Month: 10, Day: 1, Label: "birthday"}}}
	zoneZhang = personal.ContactItem{Key: "5B6C7D8E-9F0A-4B1C-8D3E-4F5A6B7C8D9E:ABPerson", FP: phoneFP("zone-zhang"), DisplayName: "张伟",
		Phones: []personal.LabeledValue{{Value: "137 0000 1111", Label: "mobile"}}}
)

// seedZoneCalendar syncs a Beijing phone's calendar for u1.
func seedZoneCalendar(t *testing.T, ps *personal.Store, db *database.DB) {
	t.Helper()
	nameDevice(t, db, iphoneID, "iPhone 15 Pro")
	all := []personal.EventItem{zoneReview, zoneLunch, zoneYesterday, zoneLate, zoneCancelled, evHoliday}
	applyManifest(t, ps, personal.KindCalendar, "u1", iphoneID, zoneSyncAt, eventManifest(all...))
	saveEvents(t, ps, "u1", iphoneID, zoneSyncAt, all...)
	applyManifest(t, ps, personal.KindCalendar, "u1", iphoneID, zoneDeleteAt,
		eventManifest(zoneReview, zoneLunch, zoneYesterday, zoneLate, evHoliday))
}

// seedZoneContacts syncs the same phone's address book for u1; 张伟 is
// deleted on the phone before the second sync.
func seedZoneContacts(t *testing.T, ps *personal.Store) {
	t.Helper()
	all := []personal.ContactItem{zoneHewei, zoneYang, zoneZhang}
	applyManifest(t, ps, personal.KindContacts, "u1", iphoneID, zoneSyncAt, contactManifest(all...))
	saveContacts(t, ps, "u1", iphoneID, zoneSyncAt, all...)
	applyManifest(t, ps, personal.KindContacts, "u1", iphoneID, zoneDeleteAt, contactManifest(zoneHewei, zoneYang))
}

// zoneShanghaiLine heads list_events, get_event and upcoming_birthdays at
// zoneNow: Beijing's zone, and the date and time there, already 10-02 while
// the Mac (and so the AI's "today") is still on 10-01.
const zoneShanghaiLine = "时间按 Asia/Shanghai（手机日程的时区）显示，那里现在是 2026-10-02 周五 11:30\n"

// zoneMacLine heads them at zoneNow when no timed event names a zone: the
// Mac's zone, and the date and time on the Mac.
const zoneMacLine = "时间按本机时区（UTC-04:00）显示，现在是 2026-10-01 周四 23:30\n"

func TestCalendarToolsUseThePhonesTimeZone(t *testing.T) {
	personalClockNewYork(t, zoneNow)
	h, ps, db := personalMCP(t)
	seedZoneCalendar(t, ps, db)
	id := func(e personal.EventItem) int64 { return personalRowID(t, db, "phone_events", "u1", e.Key) }
	call := func(tool string, args map[string]any) string {
		text, isErr := callTextAs(t, h, "u1", tool, args, calendarPermission)
		if isErr {
			t.Fatalf("%s %v: error %q", tool, args, text)
		}
		return text
	}

	// 10-02 asked for: the 09:20 meeting is on 10-02 at 09:20, with lunch at
	// 12:00. An AI that takes "today" from the Mac (10-01) asks for 10-02 as
	// "明天" during the Beijing morning; the first line tells it that 10-02
	// is already today there.
	want := zoneShanghaiLine + fmt.Sprintf("[2026-10-01–10-07 全天] 国庆节（中国节假日）\n"+
		"    id：ev%d\n"+
		"[2026-10-02 09:20–10:00] 项目评审（工作）\n"+
		"    id：ev%d\n"+
		"[2026-10-02 12:00–13:00] 午饭（工作）\n"+
		"    id：ev%d\n", id(evHoliday), id(zoneReview), id(zoneLunch))
	if text := call("list_events", map[string]any{"from": "2026-10-02", "to": "2026-10-02"}); text != want {
		t.Fatalf("list_events 2026-10-02:\n%s\nwant:\n%s", text, want)
	}

	// The default week starts at 00:00 today in Beijing (10-02), not in New
	// York (10-01), and runs to the end of 10-08 in Beijing.
	want = zoneShanghaiLine + fmt.Sprintf("[2026-10-01–10-07 全天] 国庆节（中国节假日）\n"+
		"    id：ev%d\n"+
		"[2026-10-02 09:20–10:00] 项目评审（工作）\n"+
		"    id：ev%d\n"+
		"[2026-10-02 12:00–13:00] 午饭（工作）\n"+
		"    id：ev%d\n"+
		"[2026-10-08 23:00–23:30] 夜间发布（工作）\n"+
		"    id：ev%d\n", id(evHoliday), id(zoneReview), id(zoneLunch), id(zoneLate))
	if text := call("list_events", map[string]any{}); text != want {
		t.Fatalf("list_events default week:\n%s\nwant:\n%s", text, want)
	}

	// The deletion date is the Beijing one.
	if text := call("list_events", map[string]any{"from": "2026-10-03", "to": "2026-10-03", "include_deleted": true}); !strings.Contains(text,
		"（已删除 10月2日）[2026-10-03 10:00–11:00] 取消的会议（工作）\n") {
		t.Fatalf("list_events include_deleted:\n%s", text)
	}

	want = zoneShanghaiLine + fmt.Sprintf("项目评审\n"+
		"时间：2026-10-02 09:20 – 2026-10-02 10:00（Asia/Shanghai）\n"+
		"日历：工作（iCloud）\n"+
		"设备：iPhone 15 Pro\n"+
		"首次同步：2026-10-02 00:30:00\n"+
		"最近更新：2026-10-02 00:30:00\n"+
		"id：ev%d\n", id(zoneReview))
	if text := call("get_event", map[string]any{"id": fmt.Sprintf("ev%d", id(zoneReview))}); text != want {
		t.Fatalf("get_event:\n%s\nwant:\n%s", text, want)
	}
	if text := call("get_event", map[string]any{"id": fmt.Sprintf("ev%d", id(zoneCancelled))}); !strings.Contains(text, "已删除：2026-10-02 04:00:00\n") {
		t.Fatalf("get_event of a deleted event:\n%s", text)
	}

	want = "iPhone 15 Pro（最近同步 2026-10-02 04:00）\n" +
		"    中国节假日（订阅日历）：1 个日程\n" +
		"    工作（iCloud）：4 个日程\n"
	if text := call("list_calendars", map[string]any{}); text != want {
		t.Fatalf("list_calendars:\n%s\nwant:\n%s", text, want)
	}
}

func TestContactsToolsUseThePhonesTimeZone(t *testing.T) {
	personalClockNewYork(t, zoneNow)
	h, ps, db := personalMCP(t)
	seedZoneCalendar(t, ps, db)
	seedZoneContacts(t, ps)
	id := func(c personal.ContactItem) int64 { return personalRowID(t, db, "phone_contacts", "u1", c.Key) }
	call := func(tool string, args map[string]any) string {
		text, isErr := callTextAs(t, h, "u1", tool, args, contactsPermission)
		if isErr {
			t.Fatalf("%s %v: error %q", tool, args, text)
		}
		return text
	}

	// Today is 10-02 in Beijing: 何伟's birthday is today, and 杨云鹏's
	// (10-01) has passed until next year.
	want := zoneShanghaiLine + fmt.Sprintf("10月2日 周五（今天）何伟 生日，36 岁   id：ct%d\n", id(zoneHewei))
	if text := call("upcoming_birthdays", map[string]any{}); text != want {
		t.Fatalf("upcoming_birthdays:\n%s\nwant:\n%s", text, want)
	}
	if text := call("search_contacts", map[string]any{"query": "张伟", "include_deleted": true}); text != fmt.Sprintf("（已删除 10月2日）张伟 137 0000 1111 id：ct%d\n", id(zoneZhang)) {
		t.Fatalf("search_contacts include_deleted:\n%s", text)
	}
	if text := call("get_contact_card", map[string]any{"id": fmt.Sprintf("ct%d", id(zoneZhang))}); !strings.Contains(text,
		"首次同步：2026-10-02 00:30:00\n最近更新：2026-10-02 00:30:00\n已删除：2026-10-02 04:00:00\n") {
		t.Fatalf("get_contact_card:\n%s", text)
	}
}

// With no timed event that names a zone (here only an all-day holiday), the
// tools keep the Mac's zone and say so.
func TestPersonalToolsFallBackToTheMacsZone(t *testing.T) {
	personalClockNewYork(t, zoneNow)
	h, ps, db := personalMCP(t)
	nameDevice(t, db, iphoneID, "iPhone 15 Pro")
	applyManifest(t, ps, personal.KindCalendar, "u1", iphoneID, zoneSyncAt, eventManifest(evHoliday))
	saveEvents(t, ps, "u1", iphoneID, zoneSyncAt, evHoliday)
	seedZoneContacts(t, ps)
	evID := personalRowID(t, db, "phone_events", "u1", evHoliday.Key)
	ctID := func(c personal.ContactItem) int64 { return personalRowID(t, db, "phone_contacts", "u1", c.Key) }

	text, isErr := callTextAs(t, h, "u1", "list_events", map[string]any{"from": "2026-10-01", "to": "2026-10-01"}, calendarPermission)
	if want := zoneMacLine + fmt.Sprintf("[2026-10-01–10-07 全天] 国庆节（中国节假日）\n    id：ev%d\n", evID); isErr || text != want {
		t.Fatalf("list_events:\n%s\nwant:\n%s", text, want)
	}
	// Today is still 10-01 in New York.
	text, isErr = callTextAs(t, h, "u1", "upcoming_birthdays", map[string]any{"days": 2}, contactsPermission)
	if want := zoneMacLine + fmt.Sprintf("10月1日 周四（今天）杨云鹏 生日   id：ct%d\n"+
		"10月2日 周五（明天）何伟 生日，36 岁   id：ct%d\n", ctID(zoneYang), ctID(zoneHewei)); isErr || text != want {
		t.Fatalf("upcoming_birthdays:\n%s\nwant:\n%s", text, want)
	}
	if text, isErr := callTextAs(t, h, "u2", "list_events", map[string]any{}, calendarPermission); isErr || text != zoneMacLine+"这段时间没有日程。" {
		t.Fatalf("list_events for an account without data = %q, %v", text, isErr)
	}
}

// The AI takes "today" from the Mac's date. list_events' description says
// that today and tomorrow are the phone calendar's, and how to find out.
func TestListEventsDescriptionSaysWhoseTodayItIs(t *testing.T) {
	const want = "按时间查手机日历里的日程（按开始时间升序）。from/to 可写 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC 3339，只写日期时 to 含当天；默认今天 00:00 起 7 天。" +
		"keyword 匹配标题、地点、备注、参会人；calendar 匹配日历名（包含即可）；" +
		"include_deleted 为 true 时也显示手机上已删除的日程和超过 30 天没有同步的设备上的日程（默认否）；limit 默认 100，最多 500。" +
		"参会人不含组织者。日期和时间按手机日程的时区（结果第一行写明时区和那里现在的日期时间）；" +
		"今天、明天也按这个时区算，不确定那里是哪天时先不带 from/to 调用一次。"
	for _, d := range calendarToolDefs() {
		if d.Name == "list_events" {
			if d.Description != want {
				t.Fatalf("list_events description:\n%s\nwant:\n%s", d.Description, want)
			}
			return
		}
	}
	t.Fatal("no list_events tool")
}

// zoneEvent is a timed work event in zone.
func zoneEvent(eventID, title, startUTC, endUTC, zone string) personal.EventItem {
	e := phoneEvent(workCal, "工作", eventID, title, startUTC, endUTC)
	e.TimeZone = zone
	return e
}

// An event in another zone than the display zone (a trip's Tokyo meeting)
// shows its times in the display zone, then names its own zone as the
// event's, with its times there, so neither reads as the other.
func TestGetEventGivesTheTimesInTheEventsOwnZone(t *testing.T) {
	personalClockNewYork(t, zoneNow)
	h, ps, db := personalMCP(t)
	seedZoneCalendar(t, ps, db)
	tokyo := zoneEvent("7A8B9CAD-BECF-40D1-A243-6E7F8A9BACBD", "东京会面",
		"2026-10-20T01:00:00Z", "2026-10-20T02:00:00Z", "Asia/Tokyo") // 10:00 in Tokyo, 09:00 in Beijing
	newYork := zoneEvent("8B9CADBE-CFD0-41E2-B354-7F8A9BACBDCE", "纽约晚饭",
		"2026-10-21T00:00:00Z", "2026-10-21T01:30:00Z", "America/New_York") // 20:00 on 10-20 in New York, 08:00 on 10-21 in Beijing
	exchange := zoneEvent("9CADBECF-D0E1-42F3-C465-8A9BACBDCEDF", "交换服务器的会",
		"2026-10-22T01:00:00Z", "2026-10-22T02:00:00Z", "GMT+0800") // the same clock times as Beijing's
	atlantis := zoneEvent("ADBECFD0-E1F2-4304-D576-9BACBDCEDFE0", "亚特兰蒂斯的会",
		"2026-10-23T01:00:00Z", "2026-10-23T02:00:00Z", "Asia/Atlantis") // a zone this node can't read
	saveEvents(t, ps, "u1", iphoneID, zoneSyncAt, tokyo, newYork, exchange, atlantis)

	for _, tc := range []struct {
		e    personal.EventItem
		line string
	}{
		{tokyo, "时间：2026-10-20 09:00 – 2026-10-20 10:00（日程时区 Asia/Tokyo，当地 2026-10-20 10:00–11:00）\n"},
		{newYork, "时间：2026-10-21 08:00 – 2026-10-21 09:30（日程时区 America/New_York，当地 2026-10-20 20:00–21:30）\n"},
		{exchange, "时间：2026-10-22 09:00 – 2026-10-22 10:00（GMT+0800）\n"},
		{atlantis, "时间：2026-10-23 09:00 – 2026-10-23 10:00（日程时区 Asia/Atlantis）\n"},
		{zoneReview, "时间：2026-10-02 09:20 – 2026-10-02 10:00（Asia/Shanghai）\n"},
	} {
		id := personalRowID(t, db, "phone_events", "u1", tc.e.Key)
		text, isErr := callTextAs(t, h, "u1", "get_event", map[string]any{"id": fmt.Sprintf("ev%d", id)}, calendarPermission)
		if want := zoneShanghaiLine + tc.e.Title + "\n" + tc.line; isErr || !strings.HasPrefix(text, want) {
			t.Fatalf("get_event %s:\n%s\nwant it to start:\n%s", tc.e.Title, text, want)
		}
	}

	// On the Mac's zone: u2's only zoned event, a Tokyo meeting, is deleted
	// on the phone.
	trip := zoneEvent("BECFD0E1-F203-4415-E687-ACBDCEDFE0F1", "u2 的东京会面",
		"2026-10-20T01:00:00Z", "2026-10-20T02:00:00Z", "Asia/Tokyo")
	applyManifest(t, ps, personal.KindCalendar, "u2", iphoneID, zoneSyncAt, eventManifest(trip, evHoliday))
	saveEvents(t, ps, "u2", iphoneID, zoneSyncAt, trip)
	applyManifest(t, ps, personal.KindCalendar, "u2", iphoneID, zoneDeleteAt, eventManifest(evHoliday))
	id := personalRowID(t, db, "phone_events", "u2", trip.Key)
	text, isErr := callTextAs(t, h, "u2", "get_event", map[string]any{"id": fmt.Sprintf("ev%d", id)}, calendarPermission)
	if want := zoneMacLine + "u2 的东京会面\n时间：2026-10-19 21:00 – 2026-10-19 22:00（日程时区 Asia/Tokyo，当地 2026-10-20 10:00–11:00）\n"; isErr || !strings.HasPrefix(text, want) {
		t.Fatalf("get_event on the Mac's zone:\n%s\nwant it to start:\n%s", text, want)
	}
}
