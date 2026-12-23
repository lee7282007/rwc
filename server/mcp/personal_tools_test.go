package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/plugin"
)

// Calendar ids as EventKit reports them.
const (
	workCal    = "6A1F3C9E-2B7D-4E8A-9C31-5D2F7B8E0A14"
	holidayCal = "C2D4E6F8-1A3B-4C5D-8E9F-0A1B2C3D4E5F"
	familyCal  = "0B9E8D7C-6F5A-4B3C-9D2E-1F0A9B8C7D6E"
)

// Device ids as the app sends them (identifierForVendor on iOS).
const (
	iphoneID     = "6F1C2A4B-8D3E-4F5A-9B7C-1D2E3F4A5B6C"
	ipadID       = "A1B2C3D4-E5F6-4A7B-8C9D-0E1F2A3B4C5D"
	oldPhoneID   = "3C4D5E6F-7A8B-4C9D-8E0F-1A2B3C4D5E6F"
	workPhoneID  = "1D2E3F4A-5B6C-4D7E-8F9A-0B1C2D3E4F5A"
	otherPhoneID = "9E8D7C6B-5A4F-4E3D-8C2B-1A0F9E8D7C6B"
)

// personalMCP serves the calendar and contacts tools over a real main
// database.
func personalMCP(t *testing.T) (http.Handler, *personal.Store, *database.DB) {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ps, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	return NewHandler(Deps{Media: Media{DB: db, Personal: ps}, Secret: testSecret}), ps, db
}

// tokenAs signs a plugin token for account uid.
func tokenAs(t *testing.T, uid string, perms ...string) string {
	t.Helper()
	tok, err := plugin.Sign(plugin.TokenClaims{UserID: uid, PluginID: pluginID, Permissions: perms,
		ExpiresAt: time.Now().Add(time.Hour).Unix()}, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// callTextAs calls a tool as account uid and returns its text and isError.
func callTextAs(t *testing.T, h http.Handler, uid, tool string, args map[string]any, perms ...string) (string, bool) {
	t.Helper()
	rec := do(t, h, "tools/call", map[string]any{"name": tool, "arguments": args}, withToken(tokenAs(t, uid, perms...)))
	res := decodeResult(t, rec)
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("%s: no content in %v (body %s)", tool, res, rec.Body.String())
	}
	text, _ := content[0].(map[string]any)["text"].(string)
	isErr, _ := res["isError"].(bool)
	return text, isErr
}

// personalClock pins the tools' clock to now and the Mac's zone to Beijing
// time for one test.
func personalClock(t *testing.T, now time.Time) {
	t.Helper()
	savedLocal, savedNow := time.Local, personalNow
	time.Local = time.FixedZone("CST", 8*3600)
	personalNow = func() time.Time { return now }
	t.Cleanup(func() { time.Local, personalNow = savedLocal, savedNow })
}

// shanghaiLine heads list_events, get_event and upcoming_birthdays at testNow
// when the account's timed events are on Beijing time, as the seeded phone's
// are: the zone, and the date and time there.
const shanghaiLine = "时间按 Asia/Shanghai（手机日程的时区）显示，那里现在是 2026-09-30 周三 10:00\n"

// cstMacLine heads them at testNow when the account has no timed event
// naming a zone and the Mac runs Beijing time.
const cstMacLine = "时间按本机时区（UTC+08:00）显示，现在是 2026-09-30 周三 10:00\n"

// testNow is 2026-09-30 (a Wednesday) 10:00 in Beijing.
var testNow = time.Date(2026, 9, 30, 2, 0, 0, 0, time.UTC)

// phoneFP is a fingerprint in the phone's format (64 lowercase hex).
func phoneFP(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// phoneEvent is a timed event as the phone sends it: UTC seconds and the
// event's IANA zone.
func phoneEvent(cal, calName, eventID, title, startUTC, endUTC string) personal.EventItem {
	key := cal + "|" + eventID + "|" + startUTC
	return personal.EventItem{Key: key, FP: phoneFP(key), CalendarID: cal, CalendarName: calName, AccountName: "iCloud",
		Title: title, Start: startUTC, End: endUTC, TimeZone: "Asia/Shanghai", Attendees: []personal.Attendee{}}
}

// phoneAllDay is an all-day event as the phone sends it: dates only, the
// last day inclusive.
func phoneAllDay(cal, calName, eventID, title, first, last string) personal.EventItem {
	key := cal + "|" + eventID + "|" + first
	return personal.EventItem{Key: key, FP: phoneFP(key), CalendarID: cal, CalendarName: calName, AccountName: "iCloud",
		Title: title, AllDay: true, StartDate: first, EndDate: last, Attendees: []personal.Attendee{}}
}

func eventManifest(items ...personal.EventItem) []personal.ManifestItem {
	out := make([]personal.ManifestItem, 0, len(items))
	for _, it := range items {
		out = append(out, personal.ManifestItem{Key: it.Key, FP: it.FP})
	}
	return out
}

func contactManifest(items ...personal.ContactItem) []personal.ManifestItem {
	out := make([]personal.ManifestItem, 0, len(items))
	for _, it := range items {
		out = append(out, personal.ManifestItem{Key: it.Key, FP: it.FP})
	}
	return out
}

// personalRowID is the id the tools show for owner's row with key.
func personalRowID(t *testing.T, db *database.DB, table, owner, key string) int64 {
	t.Helper()
	var id int64
	if err := db.SQL().QueryRow("SELECT id FROM "+table+" WHERE owner_user_id = ? AND item_key = ?", owner, key).Scan(&id); err != nil {
		t.Fatalf("%s %s: %v", table, key, err)
	}
	return id
}

func saveEvents(t *testing.T, ps *personal.Store, owner, device string, at time.Time, items ...personal.EventItem) {
	t.Helper()
	if _, rejected, err := ps.SaveEvents(owner, device, items, at); err != nil || len(rejected) != 0 {
		t.Fatalf("SaveEvents: rejected %v, err %v", rejected, err)
	}
}

func saveContacts(t *testing.T, ps *personal.Store, owner, device string, at time.Time, items ...personal.ContactItem) {
	t.Helper()
	if _, rejected, err := ps.SaveContacts(owner, device, items, at); err != nil || len(rejected) != 0 {
		t.Fatalf("SaveContacts: rejected %v, err %v", rejected, err)
	}
}

func applyManifest(t *testing.T, ps *personal.Store, kind personal.Kind, owner, device string, at time.Time, items []personal.ManifestItem) {
	t.Helper()
	if _, err := ps.ApplyManifest(kind, owner, device, items, at); err != nil {
		t.Fatalf("ApplyManifest: %v", err)
	}
}

func nameDevice(t *testing.T, db *database.DB, id, name string) {
	t.Helper()
	if err := db.CreateDevice(&model.Device{ID: id, Name: name, Platform: "ios"}); err != nil {
		t.Fatal(err)
	}
}

// Seeded calendar for account u1: synced from the iPhone at 08:00 on
// 2026-09-30. The iPad uploaded 取消的会议 at 07:30 on 2026-09-29, and its
// next manifest, at 07:30 on 2026-09-30 (still 09-29 in UTC), no longer had
// it. u2 has one event of its own.
var (
	evReview = func() personal.EventItem {
		e := phoneEvent(workCal, "工作", "A3F1C2D4-5B6E-4F70-8192-A3B4C5D6E7F8", "项目评审", "2026-09-30T01:20:00Z", "2026-09-30T02:00:00Z")
		e.Location, e.Notes = "会议室 3", "带上周报"
		e.Attendees = []personal.Attendee{
			{Name: "何伟", Email: "hewei@example.com", Status: "accepted", Role: "required"},
			{Name: "杨云鹏", Email: "yangyunpeng@example.com", Status: "tentative", Role: "required"},
			{Name: "张丽", Email: "zhangli@example.com", Status: "pending", Role: "optional"},
			{Name: "赵敏", Email: "zhaomin@example.com", Status: "declined", Role: "required"},
			{Name: "", Email: "zhouqiang@example.com", Status: "none", Role: "required"},
		}
		return e
	}()
	evRelease = func() personal.EventItem {
		e := phoneEvent(workCal, "工作", "B4E2D3C5-6A7F-4081-9203-B4C5D6E7F809", "夜间发布", "2026-10-02T14:00:00Z", "2026-10-02T18:00:00Z")
		e.Notes = strings.Repeat("发布步骤", 30)
		return e
	}()
	evWeekly = func() personal.EventItem {
		e := phoneEvent(workCal, "工作", "C5F3E4D6-7B80-4192-A314-C5D6E7F8091A", "周会", "2026-10-05T02:00:00Z", "2026-10-05T03:00:00Z")
		e.Recurring, e.RecurrenceRule, e.URL = true, "FREQ=WEEKLY;BYDAY=MO", "https://meeting.tencent.com/dm/7Hq2kLp9"
		// Up to three names are all listed; one without a name shows its email.
		e.Attendees = []personal.Attendee{
			{Name: "何伟", Email: "hewei@example.com", Status: "accepted", Role: "required"},
			{Name: "", Email: "zhouqiang@example.com", Status: "pending", Role: "required"},
		}
		return e
	}()
	evCheckup = func() personal.EventItem {
		e := phoneEvent(familyCal, "家庭", "D6A4F5E7-8C91-42A3-B425-D6E7F8091A2B", "年度体检", "2026-10-12T00:00:00Z", "2026-10-12T01:00:00Z")
		e.Notes = "空腹，8 点前到\n带身份证和去年的体检报告"
		return e
	}()
	evHoliday = func() personal.EventItem {
		e := phoneAllDay(holidayCal, "中国节假日", "E7B5A6F8-9DA2-43B4-8536-E7F8091A2B3C", "国庆节", "2026-10-01", "2026-10-07")
		e.AccountName = "订阅日历"
		return e
	}()
	evMeeting   = phoneAllDay(familyCal, "家庭", "F8C6B7A9-AEB3-44C5-9647-F8091A2B3C4D", "家长会", "2026-10-05", "2026-10-05")
	evCancelled = phoneEvent(workCal, "工作", "09D7C8BA-BFC4-45D6-A758-091A2B3C4D5E", "取消的会议", "2026-10-01T07:00:00Z", "2026-10-01T08:00:00Z")
	evOther     = phoneEvent("5E4D3C2B-1A09-4F8E-9D7C-6B5A4F3E2D1C", "工作", "1A2B3C4D-5E6F-4071-8293-A4B5C6D7E8F9", "u2 的面试", "2026-10-01T02:00:00Z", "2026-10-01T03:00:00Z")
)

func seedCalendar(t *testing.T, ps *personal.Store, db *database.DB) {
	t.Helper()
	syncAt := time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)     // 08:00 on 09-30 in Beijing
	deleteAt := time.Date(2026, 9, 29, 23, 30, 0, 0, time.UTC) // 07:30 on 09-30 in Beijing, still 09-29 in UTC
	nameDevice(t, db, iphoneID, "iPhone 15 Pro")
	nameDevice(t, db, ipadID, "iPad Air")
	phone := []personal.EventItem{evReview, evRelease, evWeekly, evCheckup, evHoliday, evMeeting}
	applyManifest(t, ps, personal.KindCalendar, "u1", iphoneID, syncAt, eventManifest(phone...))
	saveEvents(t, ps, "u1", iphoneID, syncAt, phone...)
	firstAt := deleteAt.Add(-24 * time.Hour)
	applyManifest(t, ps, personal.KindCalendar, "u1", ipadID, firstAt, eventManifest(evCancelled))
	saveEvents(t, ps, "u1", ipadID, firstAt, evCancelled)
	// The iPad's next manifest no longer has it (only an event not uploaded yet).
	applyManifest(t, ps, personal.KindCalendar, "u1", ipadID, deleteAt,
		[]personal.ManifestItem{{Key: workCal + "|7B6A5F4E-3D2C-4B1A-8F9E-8D7C6B5A4F3E|2026-10-09T02:00:00Z", FP: phoneFP("new")}})
	saveEvents(t, ps, "u2", otherPhoneID, syncAt, evOther)
}

func TestPersonalToolsFollowPermissions(t *testing.T) {
	h, _, _ := personalMCP(t)
	calendarTools := []string{`"list_calendars"`, `"list_events"`, `"get_event"`}
	contactTools := []string{`"search_contacts"`, `"get_contact_card"`, `"upcoming_birthdays"`}
	for _, tc := range []struct {
		perm       string
		cal, conts bool
	}{
		{calendarPermission, true, false},
		{contactsPermission, false, true},
		{mediaPermission, false, false},
	} {
		rec := do(t, h, "tools/list", map[string]any{}, withToken(tokenAs(t, "u1", tc.perm)))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: tools/list code = %d, want 200", tc.perm, rec.Code)
		}
		body := rec.Body.String()
		for _, name := range calendarTools {
			if strings.Contains(body, name) != tc.cal {
				t.Errorf("%s: listed %s = %v, want %v", tc.perm, name, !tc.cal, tc.cal)
			}
		}
		for _, name := range contactTools {
			if strings.Contains(body, name) != tc.conts {
				t.Errorf("%s: listed %s = %v, want %v", tc.perm, name, !tc.conts, tc.conts)
			}
		}
	}

	if text, isErr := callTextAs(t, h, "u1", "list_events", map[string]any{}, contactsPermission); !isErr || text != "令牌缺少 calendar.read，请在桌面端重新复制 MCP 配置" {
		t.Fatalf("list_events without calendar.read = %q, %v", text, isErr)
	}
	if text, isErr := callTextAs(t, h, "u1", "search_contacts", map[string]any{}, calendarPermission); !isErr || text != "令牌缺少 contacts.read，请在桌面端重新复制 MCP 配置" {
		t.Fatalf("search_contacts without contacts.read = %q, %v", text, isErr)
	}
}

func TestPersonalToolsWithoutStore(t *testing.T) {
	h := NewHandler(Deps{Media: Media{}, Secret: testSecret})
	rec := do(t, h, "tools/list", map[string]any{}, withToken(tokenAs(t, "u1", calendarPermission, contactsPermission)))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "list_events") || strings.Contains(rec.Body.String(), "search_contacts") {
		t.Fatalf("tools/list without a store: %d %s", rec.Code, rec.Body.String())
	}
	for _, tool := range []string{"list_events", "upcoming_birthdays"} {
		text, isErr := callTextAs(t, h, "u1", tool, map[string]any{}, calendarPermission, contactsPermission)
		if !isErr || text != "本节点未接入日历和通讯录" {
			t.Fatalf("%s without a store = %q, %v", tool, text, isErr)
		}
	}
}

func TestListEventsDefaultWeek(t *testing.T) {
	personalClock(t, testNow)
	h, ps, db := personalMCP(t)
	seedCalendar(t, ps, db)
	id := func(e personal.EventItem) int64 { return personalRowID(t, db, "phone_events", "u1", e.Key) }

	text, isErr := callTextAs(t, h, "u1", "list_events", map[string]any{}, calendarPermission)
	want := shanghaiLine + fmt.Sprintf("[2026-09-30 09:20–10:00] 项目评审 @会议室 3（工作）\n"+
		"    参会：何伟、杨云鹏 等 5 人   备注：带上周报   id：ev%d\n"+
		"[2026-10-01–10-07 全天] 国庆节（中国节假日）\n"+
		"    id：ev%d\n"+
		"[2026-10-02 22:00–10-03 02:00] 夜间发布（工作）\n"+
		"    备注：%s…   id：ev%d\n"+
		"[2026-10-05 全天] 家长会（家庭）\n"+
		"    id：ev%d\n"+
		"[2026-10-05 10:00–11:00] 周会（工作）\n"+
		"    参会：何伟、zhouqiang@example.com   id：ev%d\n",
		id(evReview), id(evHoliday), strings.Repeat("发布步骤", 25), id(evRelease), id(evMeeting), id(evWeekly))
	if isErr || text != want {
		t.Fatalf("list_events default week:\n%s\nwant:\n%s", text, want)
	}
}

func TestListEventsFilters(t *testing.T) {
	personalClock(t, testNow)
	h, ps, db := personalMCP(t)
	seedCalendar(t, ps, db)
	id := func(e personal.EventItem) int64 { return personalRowID(t, db, "phone_events", "u1", e.Key) }
	call := func(args map[string]any) (string, bool) {
		return callTextAs(t, h, "u1", "list_events", args, calendarPermission)
	}

	// A date-only "to" includes that day; an RFC3339 "to" includes its own second.
	// calendar keeps only 家庭 (国庆节, 夜间发布 and 周会 are in range too),
	// and a multi-line note previews on one line.
	text, _ := call(map[string]any{"calendar": "家庭", "from": "2026-10-01", "to": "2026-10-12"})
	if want := shanghaiLine + fmt.Sprintf("[2026-10-05 全天] 家长会（家庭）\n"+
		"    id：ev%d\n"+
		"[2026-10-12 08:00–09:00] 年度体检（家庭）\n"+
		"    备注：空腹，8 点前到 带身份证和去年的体检报告   id：ev%d\n", id(evMeeting), id(evCheckup)); text != want {
		t.Fatalf("calendar 家庭 with a date-only to:\n%s\nwant:\n%s", text, want)
	}
	if text, _ := call(map[string]any{"calendar": "家庭", "from": "2026-10-01", "to": "2026-10-12T00:00:00+08:00"}); !strings.Contains(text, "家长会") || strings.Contains(text, "年度体检") {
		t.Fatalf("RFC3339 to:\n%s", text)
	}
	// Only from: 7 days from it. Only to: 7 days up to it.
	if text, _ := call(map[string]any{"from": "2026-10-06"}); !strings.Contains(text, "国庆节") || !strings.Contains(text, "年度体检") || strings.Contains(text, "周会") {
		t.Fatalf("only from:\n%s", text)
	}
	if text, _ := call(map[string]any{"to": "2026-10-01"}); !strings.Contains(text, "项目评审") || !strings.Contains(text, "国庆节") || strings.Contains(text, "夜间发布") {
		t.Fatalf("only to:\n%s", text)
	}
	if text, _ := call(map[string]any{"keyword": "何伟"}); !strings.Contains(text, "项目评审") || strings.Contains(text, "国庆节") {
		t.Fatalf("keyword matches attendees:\n%s", text)
	}
	if text, _ := call(map[string]any{"include_deleted": true}); !strings.Contains(text, "（已删除 9月30日）[2026-10-01 15:00–16:00] 取消的会议（工作）") {
		t.Fatalf("include_deleted:\n%s", text)
	}
	if text, _ := call(map[string]any{}); strings.Contains(text, "取消的会议") || strings.Contains(text, "u2 的面试") {
		t.Fatalf("default shows a deleted event or another account's:\n%s", text)
	}
	if text, _ := call(map[string]any{"limit": 2}); strings.Count(text, "id：ev") != 2 || !strings.HasSuffix(text, "（还有更多，缩小时间范围或提高 limit，最多 500）\n") {
		t.Fatalf("limit 2:\n%s", text)
	}
	if text, isErr := call(map[string]any{"from": "2026-11-01", "to": "2026-11-02"}); isErr || text != shanghaiLine+"这段时间没有日程。" {
		t.Fatalf("empty range = %q, %v", text, isErr)
	}
	if text, isErr := call(map[string]any{"from": "2026-10-05", "to": "2026-10-01"}); !isErr || text != "from 晚于 to。" {
		t.Fatalf("to before from = %q, %v", text, isErr)
	}
	if text, isErr := call(map[string]any{"from": "明天"}); !isErr || text != "from 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。" {
		t.Fatalf("bad from = %q, %v", text, isErr)
	}
}

func TestGetEventShowsEverything(t *testing.T) {
	personalClock(t, testNow)
	h, ps, db := personalMCP(t)
	seedCalendar(t, ps, db)
	id := func(e personal.EventItem) int64 { return personalRowID(t, db, "phone_events", "u1", e.Key) }
	get := func(uid, raw string) (string, bool) {
		return callTextAs(t, h, uid, "get_event", map[string]any{"id": raw}, calendarPermission)
	}

	text, isErr := get("u1", fmt.Sprintf("ev%d", id(evReview)))
	want := shanghaiLine + fmt.Sprintf("项目评审\n"+
		"时间：2026-09-30 09:20 – 2026-09-30 10:00（Asia/Shanghai）\n"+
		"地点：会议室 3\n"+
		"日历：工作（iCloud）\n"+
		"设备：iPhone 15 Pro\n"+
		"参会（5 人）：\n"+
		"    何伟 <hewei@example.com>：已接受\n"+
		"    杨云鹏 <yangyunpeng@example.com>：暂定\n"+
		"    张丽 <zhangli@example.com>：未答复（可选）\n"+
		"    赵敏 <zhaomin@example.com>：已拒绝\n"+
		"    zhouqiang@example.com：未知\n"+
		"备注：\n"+
		"带上周报\n"+
		"首次同步：2026-09-30 08:00:00\n"+
		"最近更新：2026-09-30 08:00:00\n"+
		"id：ev%d\n", id(evReview))
	if isErr || text != want {
		t.Fatalf("get_event:\n%s\nwant:\n%s", text, want)
	}

	if text, _ := get("u1", fmt.Sprint(id(evWeekly))); !strings.Contains(text, "重复：FREQ=WEEKLY;BYDAY=MO\n") || !strings.Contains(text, "链接：https://meeting.tencent.com/dm/7Hq2kLp9\n") {
		t.Fatalf("recurring event (bare id):\n%s", text)
	}
	// Notes come in full, not as list_events' 100-character preview, and
	// keep their line breaks.
	if text, _ := get("u1", fmt.Sprintf("ev%d", id(evRelease))); !strings.Contains(text, "备注：\n"+strings.Repeat("发布步骤", 30)+"\n首次同步：") {
		t.Fatalf("long notes:\n%s", text)
	}
	if text, _ := get("u1", fmt.Sprintf("ev%d", id(evCheckup))); !strings.Contains(text, "备注：\n空腹，8 点前到\n带身份证和去年的体检报告\n首次同步：") {
		t.Fatalf("multi-line notes:\n%s", text)
	}
	if text, _ := get("u1", fmt.Sprintf("ev%d", id(evHoliday))); !strings.Contains(text, "时间：2026-10-01 至 2026-10-07（全天）\n日历：中国节假日（订阅日历）\n") {
		t.Fatalf("multi-day all-day event:\n%s", text)
	}
	if text, _ := get("u1", fmt.Sprintf("ev%d", id(evMeeting))); !strings.Contains(text, "时间：2026-10-05（全天）\n") {
		t.Fatalf("one-day all-day event:\n%s", text)
	}
	if text, _ := get("u1", fmt.Sprintf("ev%d", id(evCancelled))); !strings.Contains(text, "设备：iPad Air\n") || !strings.Contains(text, "已删除：2026-09-30 07:30:00\n") {
		t.Fatalf("deleted event:\n%s", text)
	}
	if text, isErr := get("u1", ""); !isErr || text != "id 必填。" {
		t.Fatalf("no id = %q, %v", text, isErr)
	}
	// Another account's event is as absent as a missing one.
	other := fmt.Sprintf("ev%d", personalRowID(t, db, "phone_events", "u2", evOther.Key))
	if text, isErr := get("u1", other); !isErr || text != fmt.Sprintf("找不到日程 %q。", other) {
		t.Fatalf("u1 reading u2's event = %q, %v", text, isErr)
	}
	if text, isErr := get("u2", other); isErr || !strings.HasPrefix(text, shanghaiLine+"u2 的面试\n") {
		t.Fatalf("u2 reading its own event = %q, %v", text, isErr)
	}
}

func TestListCalendarsPerDevice(t *testing.T) {
	personalClock(t, testNow)
	h, ps, db := personalMCP(t)
	seedCalendar(t, ps, db)
	text, isErr := callTextAs(t, h, "u1", "list_calendars", map[string]any{}, calendarPermission)
	want := "iPad Air（最近同步 2026-09-30 07:30）\n" +
		"    （没有日程）\n" +
		"iPhone 15 Pro（最近同步 2026-09-30 08:00）\n" +
		"    中国节假日（订阅日历）：1 个日程\n" +
		"    家庭（iCloud）：2 个日程\n" +
		"    工作（iCloud）：3 个日程\n"
	if isErr || text != want {
		t.Fatalf("list_calendars:\n%s\nwant:\n%s", text, want)
	}
	if text, isErr := callTextAs(t, h, "u3", "list_calendars", map[string]any{}, calendarPermission); isErr || text != "还没有从手机同步过日历。在手机 App “我的”里打开“备份日历”即可。" {
		t.Fatalf("list_calendars for an account without data = %q, %v", text, isErr)
	}
}

// Seeded address book for account u1 on the iPhone, as the phone sends it.
// The iPhone uploaded all six at 07:30 on 2026-09-29; 张伟 was then deleted
// on the phone, so its manifest at 07:30 on 2026-09-30 (still 09-29 in UTC)
// no longer had him. u2 has one contact.
var (
	ctHewei = personal.ContactItem{
		Key: "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson", FP: phoneFP("hewei"), DisplayName: "何伟",
		Name:   personal.Name{Given: "伟", Family: "何", PhoneticGiven: "wei", PhoneticFamily: "he"},
		Phones: []personal.LabeledValue{{Value: "+86 138-0013-8000", Label: "mobile"}, {Value: "010-12345678", Label: "custom", CustomLabel: "工作2"}},
		Emails: []personal.LabeledValue{{Value: "hewei@example.com", Label: "work"}},
		Addresses: []personal.Address{{Street: "中关村大街 1 号", City: "北京", State: "北京", PostalCode: "100080",
			Country: "中国", Label: "work"}},
		Organizations: []personal.Organization{{Company: "某某科技", Department: "产品部", JobTitle: "产品经理"}},
		Dates:         []personal.ContactDate{{Year: 1990, Month: 10, Day: 3, Label: "birthday"}, {Month: 5, Day: 20, Label: "anniversary"}},
		Websites:      []personal.LabeledValue{},
		Social:        []personal.LabeledValue{{Value: "12345", Label: "qq"}},
		Relations:     []personal.LabeledValue{},
		Groups:        []string{"同事"},
		Avatar:        "/9j/4AAQSkZJRgABAQ==",
	}
	// A year-less birthday as the iOS plugin sends it: year 0.
	ctYang = personal.ContactItem{
		Key: "7C2B9A10-3D4E-4F5A-8B6C-9D0E1F2A3B4C:ABPerson", FP: phoneFP("yang"), DisplayName: "杨云鹏",
		Name:          personal.Name{Given: "云鹏", Family: "杨"},
		Phones:        []personal.LabeledValue{{Value: "139 1234 5678", Label: "mobile"}},
		Organizations: []personal.Organization{{Company: "某某科技", JobTitle: "工程师"}},
		Dates:         []personal.ContactDate{{Month: 9, Day: 30, Label: "birthday"}},
	}
	// An address with a multi-line formatted form next to its parts.
	ctLina = personal.ContactItem{
		Key: "2E3F4A5B-6C7D-4E8F-9A0B-1C2D3E4F5A6B:ABPerson", FP: phoneFP("lina"), DisplayName: "李娜",
		Name: personal.Name{Given: "娜", Family: "李"},
		Addresses: []personal.Address{{Formatted: "望京西路 8 号院 3 号楼\n北京市朝阳区\n100102", Street: "望京西路 8 号院 3 号楼",
			City: "北京", State: "北京", PostalCode: "100102", Country: "中国", Label: "home"}},
		Dates:     []personal.ContactDate{{Year: 2016, Month: 10, Day: 1, Label: "anniversary"}},
		Relations: []personal.LabeledValue{{Value: "王强", Label: "spouse"}},
	}
	// A year-less birthday from a synced address book that stores it as 1604.
	ctWang = personal.ContactItem{
		Key: "3F4A5B6C-7D8E-4F9A-8B1C-2D3E4F5A6B7C:ABPerson", FP: phoneFP("wang"), DisplayName: "王芳",
		Dates: []personal.ContactDate{{Year: 1604, Month: 10, Day: 5, Label: "birthday"}},
	}
	ctChen = personal.ContactItem{
		Key: "4A5B6C7D-8E9F-4A0B-9C2D-3E4F5A6B7C8D:ABPerson", FP: phoneFP("chen"), DisplayName: "陈刚",
		Dates: []personal.ContactDate{{Year: 1992, Month: 2, Day: 29, Label: "birthday"}},
	}
	ctZhang = personal.ContactItem{
		Key: "5B6C7D8E-9F0A-4B1C-8D3E-4F5A6B7C8D9E:ABPerson", FP: phoneFP("zhang"), DisplayName: "张伟",
		Phones: []personal.LabeledValue{{Value: "137 0000 1111", Label: "mobile"}},
		Dates:  []personal.ContactDate{{Year: 1985, Month: 10, Day: 2, Label: "birthday"}},
	}
	ctOther = personal.ContactItem{
		Key: "6C7D8E9F-0A1B-4C2D-9E4F-5A6B7C8D9E0F:ABPerson", FP: phoneFP("liu"), DisplayName: "刘洋",
		Dates: []personal.ContactDate{{Year: 1991, Month: 10, Day: 2, Label: "birthday"}},
	}
)

func seedContacts(t *testing.T, ps *personal.Store, db *database.DB) {
	t.Helper()
	deleteAt := time.Date(2026, 9, 29, 23, 30, 0, 0, time.UTC) // 07:30 on 09-30 in Beijing, still 09-29 in UTC
	firstAt := deleteAt.Add(-24 * time.Hour)                   // 07:30 on 09-29 in Beijing
	nameDevice(t, db, iphoneID, "iPhone 15 Pro")
	all := []personal.ContactItem{ctHewei, ctYang, ctLina, ctWang, ctChen, ctZhang}
	applyManifest(t, ps, personal.KindContacts, "u1", iphoneID, firstAt, contactManifest(all...))
	saveContacts(t, ps, "u1", iphoneID, firstAt, all...)
	applyManifest(t, ps, personal.KindContacts, "u1", iphoneID, deleteAt, contactManifest(all[:5]...))
	saveContacts(t, ps, "u2", otherPhoneID, firstAt, ctOther)
}

func TestSearchContacts(t *testing.T) {
	personalClock(t, testNow)
	h, ps, db := personalMCP(t)
	seedContacts(t, ps, db)
	id := func(c personal.ContactItem) int64 { return personalRowID(t, db, "phone_contacts", "u1", c.Key) }
	search := func(uid string, args map[string]any) (string, bool) {
		return callTextAs(t, h, uid, "search_contacts", args, contactsPermission)
	}

	text, isErr := search("u1", map[string]any{"query": "何伟"})
	if want := fmt.Sprintf("何伟（某某科技·产品经理） +86 138-0013-8000、010-12345678 hewei@example.com id：ct%d\n", id(ctHewei)); isErr || text != want {
		t.Fatalf("search 何伟 = %q, want %q", text, want)
	}
	for _, q := range []string{"13800138000", "+86 138 0013 8000", "0013"} {
		if text, _ := search("u1", map[string]any{"query": q}); !strings.HasPrefix(text, "何伟（") {
			t.Fatalf("search by phone %q:\n%s", q, text)
		}
	}
	if text, _ := search("u1", map[string]any{"query": "某某科技", "limit": 1}); text != fmt.Sprintf("何伟（某某科技·产品经理） +86 138-0013-8000、010-12345678 hewei@example.com id：ct%d\n（还有更多，换个关键字或提高 limit，最多 100）\n", id(ctHewei)) {
		t.Fatalf("limit 1:\n%s", text)
	}
	if text, isErr := search("u1", map[string]any{"query": "张伟"}); isErr || text != "没有找到符合条件的联系人。" {
		t.Fatalf("deleted contact by default = %q, %v", text, isErr)
	}
	if text, _ := search("u1", map[string]any{"query": "张伟", "include_deleted": true}); text != fmt.Sprintf("（已删除 9月30日）张伟 137 0000 1111 id：ct%d\n", id(ctZhang)) {
		t.Fatalf("deleted contact with include_deleted:\n%s", text)
	}
	if text, _ := search("u2", map[string]any{}); !strings.HasPrefix(text, "刘洋 id：ct") || strings.Contains(text, "何伟") {
		t.Fatalf("u2 lists only its own contacts:\n%s", text)
	}
}

func TestGetContactCard(t *testing.T) {
	personalClock(t, testNow)
	h, ps, db := personalMCP(t)
	seedContacts(t, ps, db)
	id := func(c personal.ContactItem) int64 { return personalRowID(t, db, "phone_contacts", "u1", c.Key) }
	card := func(uid, raw string) (string, bool) {
		return callTextAs(t, h, uid, "get_contact_card", map[string]any{"id": raw}, contactsPermission)
	}

	text, isErr := card("u1", fmt.Sprintf("ct%d", id(ctHewei)))
	want := fmt.Sprintf("何伟\n"+
		"姓：何   名：伟\n"+
		"拼音：he wei\n"+
		"公司：某某科技 · 产品部 · 产品经理\n"+
		"电话：\n"+
		"    手机：+86 138-0013-8000\n"+
		"    工作2：010-12345678\n"+
		"邮箱：\n"+
		"    工作：hewei@example.com\n"+
		"地址：\n"+
		"    工作：中国 北京 北京 中关村大街 1 号 100080\n"+
		"纪念日：\n"+
		"    生日：1990-10-03\n"+
		"    纪念日：5月20日（年份未知）\n"+
		"社交账号：\n"+
		"    QQ：12345\n"+
		"分组：同事\n"+
		"头像：有\n"+
		"设备：iPhone 15 Pro\n"+
		"首次同步：2026-09-29 07:30:00\n"+
		"最近更新：2026-09-29 07:30:00\n"+
		"id：ct%d\n", id(ctHewei))
	if isErr || text != want {
		t.Fatalf("get_contact_card:\n%s\nwant:\n%s", text, want)
	}
	if text, _ := card("u1", fmt.Sprintf("ct%d", id(ctLina))); !strings.Contains(text, "地址：\n    住宅：望京西路 8 号院 3 号楼 北京市朝阳区 100102\n") ||
		!strings.Contains(text, "关系：\n    配偶：王强\n") || !strings.Contains(text, "头像：无\n") {
		t.Fatalf("李娜's card:\n%s", text)
	}
	if text, _ := card("u1", fmt.Sprintf("ct%d", id(ctWang))); !strings.Contains(text, "    生日：10月5日（年份未知）\n") {
		t.Fatalf("synced year-less birthday (1604):\n%s", text)
	}
	if text, _ := card("u1", fmt.Sprintf("ct%d", id(ctZhang))); !strings.Contains(text, "已删除：2026-09-30 07:30:00\n") {
		t.Fatalf("deleted contact's card:\n%s", text)
	}
	mine := fmt.Sprintf("ct%d", id(ctHewei))
	if text, isErr := card("u2", mine); !isErr || text != fmt.Sprintf("找不到联系人 %q。", mine) {
		t.Fatalf("u2 reading u1's contact = %q, %v", text, isErr)
	}
}

func TestUpcomingBirthdays(t *testing.T) {
	personalClock(t, testNow)
	h, ps, db := personalMCP(t)
	seedContacts(t, ps, db)
	id := func(c personal.ContactItem) int64 { return personalRowID(t, db, "phone_contacts", "u1", c.Key) }
	upcoming := func(uid string, args map[string]any) (string, bool) {
		return callTextAs(t, h, uid, "upcoming_birthdays", args, contactsPermission)
	}

	text, isErr := upcoming("u1", map[string]any{})
	want := cstMacLine + fmt.Sprintf("9月30日 周三（今天）杨云鹏 生日   id：ct%d\n"+
		"10月1日 周四（明天）李娜 纪念日，10 周年   id：ct%d\n"+
		"10月3日 周六（3 天后）何伟 生日，36 岁   id：ct%d\n"+
		"10月5日 周一（5 天后）王芳 生日   id：ct%d\n",
		id(ctYang), id(ctLina), id(ctHewei), id(ctWang))
	if isErr || text != want {
		t.Fatalf("upcoming_birthdays (30 days):\n%s\nwant:\n%s", text, want)
	}
	if text, _ := upcoming("u1", map[string]any{"days": 366}); !strings.Contains(text, fmt.Sprintf("2月28日 周日（151 天后）陈刚 生日，35 岁（2月29日，平年按 2月28日）   id：ct%d\n", id(ctChen))) ||
		!strings.Contains(text, "5月20日 周四（232 天后）何伟 纪念日   id：ct") {
		t.Fatalf("upcoming_birthdays (366 days):\n%s", text)
	}
	if text, _ := upcoming("u1", map[string]any{"days": 1}); text != cstMacLine+fmt.Sprintf("9月30日 周三（今天）杨云鹏 生日   id：ct%d\n", id(ctYang)) {
		t.Fatalf("upcoming_birthdays (1 day):\n%s", text)
	}
	if text, _ := upcoming("u2", map[string]any{}); !strings.HasPrefix(text, cstMacLine+"10月2日 周五（2 天后）刘洋 生日，35 岁   id：ct") || strings.Contains(text, "何伟") {
		t.Fatalf("u2's birthdays:\n%s", text)
	}
	// days defaults to 30 (also for 0) and is capped at 366.
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "未来 30 天没有生日或纪念日。"},
		{map[string]any{"days": 0}, "未来 30 天没有生日或纪念日。"},
		{map[string]any{"days": 1000}, "未来 366 天没有生日或纪念日。"},
	} {
		if text, isErr := upcoming("u3", tc.args); isErr || text != cstMacLine+tc.want {
			t.Fatalf("no birthdays with %v = %q, %v; want %q", tc.args, text, isErr, tc.want)
		}
	}
}

// A device whose last sync of a kind is more than 30 days older than the
// owner's newest sync of that kind is hidden for that kind only. u1 has four
// devices: the iPhone 15 Pro in use; the phone it replaced, silent in both
// kinds for 40 days and since removed from the device list, so it has no
// name and shows as its id; the iPad Air, whose calendar backup was switched
// off 40 days ago while its contacts still sync; and the work phone, the
// other way round.
func TestStaleDeviceIsHiddenAndNamed(t *testing.T) {
	personalClock(t, testNow)
	h, ps, db := personalMCP(t)
	nameDevice(t, db, iphoneID, "iPhone 15 Pro")
	nameDevice(t, db, ipadID, "iPad Air")
	nameDevice(t, db, workPhoneID, "工作手机")
	oldAt, newAt := testNow.Add(-40*24*time.Hour), testNow.Add(-time.Hour)
	syncEvent := func(device string, at time.Time, e personal.EventItem) {
		applyManifest(t, ps, personal.KindCalendar, "u1", device, at, eventManifest(e))
		saveEvents(t, ps, "u1", device, at, e)
	}
	syncContact := func(device string, at time.Time, c personal.ContactItem) {
		applyManifest(t, ps, personal.KindContacts, "u1", device, at, contactManifest(c))
		saveContacts(t, ps, "u1", device, at, c)
	}

	oldEv := phoneEvent(workCal, "工作", "8E9F0A1B-2C3D-4E5F-9A6B-7C8D9E0F1A2B", "旧手机上的周会", "2026-10-01T01:00:00Z", "2026-10-01T02:00:00Z")
	newEv := phoneEvent(workCal, "工作", "9F0A1B2C-3D4E-4F5A-8B7C-8D9E0F1A2B3C", "项目评审", "2026-10-01T06:00:00Z", "2026-10-01T07:00:00Z")
	ipadEv := phoneEvent(workCal, "工作", "0A1B2C3D-4E5F-4A6B-9C7D-9E0F1A2B3C4D", "季度复盘", "2026-10-02T02:00:00Z", "2026-10-02T03:00:00Z")
	workEv := phoneEvent(workCal, "工作", "1B2C3D4E-5F6A-4B7C-8D9E-0F1A2B3C4D5E", "客户拜访", "2026-10-02T06:00:00Z", "2026-10-02T08:00:00Z")
	syncEvent(oldPhoneID, oldAt, oldEv)
	syncEvent(ipadID, oldAt, ipadEv)
	syncEvent(workPhoneID, newAt.Add(-time.Hour), workEv)
	syncEvent(iphoneID, newAt, newEv)

	oldCt := personal.ContactItem{Key: "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson", FP: phoneFP("old-hewei"), DisplayName: "何伟",
		Phones: []personal.LabeledValue{{Value: "+86 138-0013-8000", Label: "mobile"}},
		Dates:  []personal.ContactDate{{Year: 1990, Month: 10, Day: 3, Label: "birthday"}}}
	newCt := personal.ContactItem{Key: "7C2B9A10-3D4E-4F5A-8B6C-9D0E1F2A3B4C:ABPerson", FP: phoneFP("new-yang"), DisplayName: "杨云鹏",
		Phones: []personal.LabeledValue{{Value: "139 1234 5678", Label: "mobile"}},
		Dates:  []personal.ContactDate{{Year: 1988, Month: 10, Day: 1, Label: "birthday"}}}
	ipadCt := personal.ContactItem{Key: "2E3F4A5B-6C7D-4E8F-9A0B-1C2D3E4F5A6B:ABPerson", FP: phoneFP("ipad-lina"), DisplayName: "李娜",
		Dates: []personal.ContactDate{{Year: 2016, Month: 10, Day: 4, Label: "anniversary"}}}
	workCt := personal.ContactItem{Key: "8D9E0F1A-2B3C-4D5E-8F6A-7B8C9D0E1F2A:ABPerson", FP: phoneFP("work-zhou"), DisplayName: "周强",
		Phones: []personal.LabeledValue{{Value: "186 2233 4455", Label: "work"}},
		Dates:  []personal.ContactDate{{Year: 1991, Month: 10, Day: 6, Label: "birthday"}}}
	syncContact(oldPhoneID, oldAt, oldCt)
	syncContact(workPhoneID, oldAt, workCt)
	syncContact(ipadID, newAt.Add(-time.Hour), ipadCt)
	syncContact(iphoneID, newAt, newCt)

	evID := func(e personal.EventItem) int64 { return personalRowID(t, db, "phone_events", "u1", e.Key) }
	ctID := func(c personal.ContactItem) int64 { return personalRowID(t, db, "phone_contacts", "u1", c.Key) }
	cal := func(tool string, args map[string]any) string {
		text, _ := callTextAs(t, h, "u1", tool, args, calendarPermission)
		return text
	}
	contacts := func(tool string, args map[string]any) string {
		text, _ := callTextAs(t, h, "u1", tool, args, contactsPermission)
		return text
	}
	// Each kind names its own stale devices, sorted by label; the removed
	// phone shows as its id.
	calNote := "（已隐藏超过 30 天没有同步的设备：" + oldPhoneID + "、iPad Air；include_deleted 为 true 时显示）\n"
	contactsNote := "（已隐藏超过 30 天没有同步的设备：" + oldPhoneID + "、工作手机；include_deleted 为 true 时显示）\n"

	want := shanghaiLine + fmt.Sprintf("[2026-10-01 14:00–15:00] 项目评审（工作）\n"+
		"    id：ev%d\n"+
		"[2026-10-02 14:00–16:00] 客户拜访（工作）\n"+
		"    id：ev%d\n", evID(newEv), evID(workEv)) + calNote
	if text := cal("list_events", map[string]any{}); text != want {
		t.Fatalf("list_events with stale devices:\n%s\nwant:\n%s", text, want)
	}
	if text := cal("list_events", map[string]any{"keyword": "发布会"}); text != shanghaiLine+"这段时间没有日程。\n"+calNote {
		t.Fatalf("empty list_events with stale devices = %q", text)
	}
	if text := cal("list_events", map[string]any{"include_deleted": true}); !strings.Contains(text, "旧手机上的周会") || !strings.Contains(text, "季度复盘") || strings.Contains(text, "已隐藏") {
		t.Fatalf("list_events include_deleted:\n%s", text)
	}
	want = oldPhoneID + "（最近同步 2026-08-21 10:00，超过 30 天没有同步，默认不显示）\n" +
		"    工作（iCloud）：1 个日程\n" +
		"iPad Air（最近同步 2026-08-21 10:00，超过 30 天没有同步，默认不显示）\n" +
		"    工作（iCloud）：1 个日程\n" +
		"iPhone 15 Pro（最近同步 2026-09-30 09:00）\n" +
		"    工作（iCloud）：1 个日程\n" +
		"工作手机（最近同步 2026-09-30 08:00）\n" +
		"    工作（iCloud）：1 个日程\n"
	if text := cal("list_calendars", map[string]any{}); text != want {
		t.Fatalf("list_calendars with stale devices:\n%s\nwant:\n%s", text, want)
	}
	for _, tc := range []struct {
		e    personal.EventItem
		line string
	}{
		{oldEv, "设备：" + oldPhoneID + "（超过 30 天没有同步）\n"},
		{ipadEv, "设备：iPad Air（超过 30 天没有同步）\n"},
		{workEv, "设备：工作手机\n"}, // its contacts are stale, not its calendar
	} {
		if text := cal("get_event", map[string]any{"id": fmt.Sprintf("ev%d", evID(tc.e))}); !strings.Contains(text, tc.line) {
			t.Fatalf("get_event %s: want %q in\n%s", tc.e.Title, tc.line, text)
		}
	}

	want = fmt.Sprintf("李娜 id：ct%d\n"+
		"杨云鹏 139 1234 5678 id：ct%d\n", ctID(ipadCt), ctID(newCt)) + contactsNote
	if text := contacts("search_contacts", map[string]any{}); text != want {
		t.Fatalf("search_contacts with stale devices:\n%s\nwant:\n%s", text, want)
	}
	if text := contacts("search_contacts", map[string]any{"include_deleted": true}); !strings.Contains(text, "何伟") || !strings.Contains(text, "周强") || strings.Contains(text, "已隐藏") {
		t.Fatalf("search_contacts include_deleted:\n%s", text)
	}
	want = shanghaiLine + fmt.Sprintf("10月1日 周四（明天）杨云鹏 生日，38 岁   id：ct%d\n"+
		"10月4日 周日（4 天后）李娜 纪念日，10 周年   id：ct%d\n"+
		"（已隐藏超过 30 天没有同步的设备：%s、工作手机）\n", ctID(newCt), ctID(ipadCt), oldPhoneID)
	if text := contacts("upcoming_birthdays", map[string]any{}); text != want {
		t.Fatalf("upcoming_birthdays with stale devices:\n%s\nwant:\n%s", text, want)
	}
	for _, tc := range []struct {
		c    personal.ContactItem
		line string
	}{
		{oldCt, "设备：" + oldPhoneID + "（超过 30 天没有同步）\n"},
		{workCt, "设备：工作手机（超过 30 天没有同步）\n"},
		{ipadCt, "设备：iPad Air\n"}, // its calendar is stale, not its contacts
	} {
		if text := contacts("get_contact_card", map[string]any{"id": fmt.Sprintf("ct%d", ctID(tc.c))}); !strings.Contains(text, tc.line) {
			t.Fatalf("get_contact_card %s: want %q in\n%s", tc.c.DisplayName, tc.line, text)
		}
	}
}

// §9.5's defaults and caps as the tools pass them on: list_events shows 100
// events by default and at most 500, search_contacts 20 and at most 100.
func TestPersonalToolsDefaultLimits(t *testing.T) {
	personalClock(t, testNow)
	h, ps, _ := personalMCP(t)
	// 501 ten-minute interview slots from 08:00 today, uploaded in the
	// phone's batches of 500.
	first := time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)
	events := make([]personal.EventItem, 0, 501)
	for i := 1; i <= 501; i++ {
		start := first.Add(time.Duration(i-1) * 10 * time.Minute)
		events = append(events, phoneEvent(workCal, "工作", fmt.Sprintf("%08X-1C2D-4E3F-8A4B-5C6D7E8F9A0B", i), fmt.Sprintf("电话面试 %03d", i),
			start.Format(time.RFC3339), start.Add(10*time.Minute).Format(time.RFC3339)))
	}
	saveEvents(t, ps, "u4", iphoneID, testNow, events[:500]...)
	saveEvents(t, ps, "u4", iphoneID, testNow, events[500:]...)
	contacts := make([]personal.ContactItem, 0, 101)
	for i := 1; i <= 101; i++ {
		contacts = append(contacts, personal.ContactItem{
			Key: fmt.Sprintf("%08X-2D3E-4F5A-9B6C-7D8E9F0A1B2C:ABPerson", i), FP: phoneFP(fmt.Sprintf("client-%d", i)),
			DisplayName: fmt.Sprintf("客户 %03d", i),
			Phones:      []personal.LabeledValue{{Value: fmt.Sprintf("138 0013 %04d", i), Label: "mobile"}},
		})
	}
	saveContacts(t, ps, "u4", iphoneID, testNow, contacts...)

	for _, tc := range []struct {
		tool, id, more string
		perm           string
		args           map[string]any
		want           int
	}{
		{"list_events", "id：ev", "（还有更多，缩小时间范围或提高 limit，最多 500）\n", calendarPermission, map[string]any{}, 100},
		{"list_events", "id：ev", "（还有更多，缩小时间范围或提高 limit，最多 500）\n", calendarPermission, map[string]any{"limit": 1000}, 500},
		{"search_contacts", "id：ct", "（还有更多，换个关键字或提高 limit，最多 100）\n", contactsPermission, map[string]any{}, 20},
		{"search_contacts", "id：ct", "（还有更多，换个关键字或提高 limit，最多 100）\n", contactsPermission, map[string]any{"limit": 1000}, 100},
	} {
		text, isErr := callTextAs(t, h, "u4", tc.tool, tc.args, tc.perm)
		if n := strings.Count(text, tc.id); isErr || n != tc.want || !strings.HasSuffix(text, tc.more) {
			t.Fatalf("%s %v: %d rows, ends with the more line = %v; want %d rows and the more line", tc.tool, tc.args, n, strings.HasSuffix(text, tc.more), tc.want)
		}
	}
}

func TestEventWhen(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		e    personal.Event
		want string
	}{
		{personal.Event{Start: at("2026-09-30T01:20:00Z"), End: at("2026-09-30T02:00:00Z")}, "2026-09-30 09:20–10:00"},
		{personal.Event{Start: at("2026-09-30T14:00:00Z"), End: at("2026-09-30T18:00:00Z")}, "2026-09-30 22:00–10-01 02:00"},
		{personal.Event{Start: at("2026-12-31T15:00:00Z"), End: at("2026-12-31T17:00:00Z")}, "2026-12-31 23:00–2027-01-01 01:00"},
		{personal.Event{AllDay: true, StartDate: "2026-10-01", EndDate: "2026-10-01"}, "2026-10-01 全天"},
		{personal.Event{AllDay: true, StartDate: "2026-10-01", EndDate: "2026-10-07"}, "2026-10-01–10-07 全天"},
		{personal.Event{AllDay: true, StartDate: "2026-12-31", EndDate: "2027-01-01"}, "2026-12-31–2027-01-01 全天"},
	} {
		if got := eventWhen(tc.e, cst); got != tc.want {
			t.Errorf("eventWhen = %q, want %q", got, tc.want)
		}
	}
	// A nil zone is the Mac's.
	saved := time.Local
	time.Local = cst
	t.Cleanup(func() { time.Local = saved })
	if got := eventWhen(personal.Event{Start: at("2026-09-30T01:20:00Z"), End: at("2026-09-30T02:00:00Z")}, nil); got != "2026-09-30 09:20–10:00" {
		t.Errorf("eventWhen with a nil zone = %q", got)
	}
}

func TestEventRange(t *testing.T) {
	personalClock(t, testNow)
	day := func(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, time.Local) }
	for _, tc := range []struct {
		args     map[string]any
		from, to time.Time
		msg      string
	}{
		{map[string]any{}, day(2026, 9, 30, 0), day(2026, 10, 7, 0), ""},
		{map[string]any{"from": "2026-10-06"}, day(2026, 10, 6, 0), day(2026, 10, 13, 0), ""},
		{map[string]any{"to": "2026-10-01"}, day(2026, 9, 25, 0), day(2026, 10, 2, 0), ""},
		{map[string]any{"from": "2026-10-01", "to": "2026-10-12"}, day(2026, 10, 1, 0), day(2026, 10, 13, 0), ""},
		{map[string]any{"to": "2026-10-01T12:00:00+08:00"}, day(2026, 9, 24, 12).Add(time.Second), day(2026, 10, 1, 12).Add(time.Second), ""},
		{map[string]any{"from": "2026-10-01", "to": "2026-10-01T00:00:00+08:00"}, day(2026, 10, 1, 0), day(2026, 10, 1, 0).Add(time.Second), ""},
		{map[string]any{"from": "2026-10-02", "to": "2026-10-01T23:59:59+08:00"}, time.Time{}, time.Time{}, "from 晚于 to。"},
		{map[string]any{"to": "10/01"}, time.Time{}, time.Time{}, "to 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"},
	} {
		from, to, msg := eventRange(tc.args, personalNow(), time.Local)
		if msg != tc.msg || (msg == "" && (!from.Equal(tc.from) || !to.Equal(tc.to))) {
			t.Errorf("eventRange(%v) = %v, %v, %q; want %v, %v, %q", tc.args, from, to, msg, tc.from, tc.to, tc.msg)
		}
	}
	// Days are the given zone's, not the Mac's: at 10:00 on 09-30 in
	// Beijing it is still 09-29 in New York.
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	nyDay := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, ny) }
	for _, tc := range []struct {
		args     map[string]any
		from, to time.Time
	}{
		{map[string]any{}, nyDay(9, 29), nyDay(10, 6)},
		{map[string]any{"from": "2026-10-01", "to": "2026-10-01"}, nyDay(10, 1), nyDay(10, 2)},
	} {
		from, to, msg := eventRange(tc.args, personalNow(), ny)
		if msg != "" || !from.Equal(tc.from) || !to.Equal(tc.to) {
			t.Errorf("eventRange(%v) in New York = %v, %v, %q; want %v, %v", tc.args, from, to, msg, tc.from, tc.to)
		}
	}
}

func TestPersonalArgHelpers(t *testing.T) {
	for _, tc := range []struct {
		raw, prefix string
		id          int64
		ok          bool
	}{
		{"ev12", "ev", 12, true}, {" 12 ", "ev", 12, true}, {"ct7", "ev", 0, false}, {"ev0", "ev", 0, false}, {"", "ct", 0, false},
	} {
		if id, ok := parsePersonalID(tc.raw, tc.prefix); id != tc.id || ok != tc.ok {
			t.Errorf("parsePersonalID(%q, %q) = %d, %v", tc.raw, tc.prefix, id, ok)
		}
	}
	for _, tc := range [][4]int{{0, 100, 500, 100}, {-3, 100, 500, 100}, {50, 100, 500, 50}, {900, 100, 500, 500}} {
		if got := clampLimit(tc[0], tc[1], tc[2]); got != tc[3] {
			t.Errorf("clampLimit(%d, %d, %d) = %d, want %d", tc[0], tc[1], tc[2], got, tc[3])
		}
	}
	if got := labelText("custom", "工作2", phoneLabels); got != "工作2" {
		t.Errorf("custom label = %q", got)
	}
	if got := labelText("appleWatch", "", phoneLabels); got != "appleWatch" {
		t.Errorf("unmapped label = %q", got)
	}
	if got := labelText("", "", phoneLabels); got != "其他" {
		t.Errorf("empty label = %q", got)
	}
	if got := staleNote(nil, true); got != "" {
		t.Errorf("staleNote with no devices = %q", got)
	}
	if !argBool(map[string]any{"include_deleted": true}, "include_deleted") || argBool(map[string]any{"include_deleted": "true"}, "include_deleted") {
		t.Error("argBool reads only JSON booleans")
	}
}
