package mcp

import (
	"fmt"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/personal"
)

// zoneHomeLine heads the tools at zoneNow when no timed event names a zone
// and the node's home zone is Beijing: that zone, said to be the setting
// rather than the phone calendar's.
const zoneHomeLine = "时间按 Asia/Shanghai（本机设置的常用时区）显示，那里现在是 2026-10-02 周五 11:30\n"

// With no timed event that names a zone, the tools use the node's home zone
// setting, not the Mac's own (New York) zone.
func TestPersonalToolsFallBackToTheHomeZone(t *testing.T) {
	personalClockNewYork(t, zoneNow)
	h, ps, db := personalMCP(t)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	ps.SetHomeZone(func() *time.Location { return shanghai })
	nameDevice(t, db, iphoneID, "iPhone 15 Pro")
	applyManifest(t, ps, personal.KindCalendar, "u1", iphoneID, zoneSyncAt, eventManifest(evHoliday))
	saveEvents(t, ps, "u1", iphoneID, zoneSyncAt, evHoliday)
	seedZoneContacts(t, ps)
	ctID := func(c personal.ContactItem) int64 { return personalRowID(t, db, "phone_contacts", "u1", c.Key) }

	// Today is 10-02 in Beijing: 何伟's birthday is today.
	text, isErr := callTextAs(t, h, "u1", "upcoming_birthdays", map[string]any{"days": 1}, contactsPermission)
	if want := zoneHomeLine + fmt.Sprintf("10月2日 周五（今天）何伟 生日，36 岁   id：ct%d\n", ctID(zoneHewei)); isErr || text != want {
		t.Fatalf("upcoming_birthdays:\n%s\nwant:\n%s", text, want)
	}
	if text, isErr := callTextAs(t, h, "u2", "list_events", map[string]any{}, calendarPermission); isErr || text != zoneHomeLine+"这段时间没有日程。" {
		t.Fatalf("list_events for an account without data = %q, %v", text, isErr)
	}
}
