package personal

import (
	"testing"
	"time"
)

func withHomeZone(t *testing.T, s *Store, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	s.SetHomeZone(func() *time.Location { return loc })
	return loc
}

// With no event that names a zone, the tools count days in the owner's home
// zone (the node's setting), not in the Mac's.
func TestDisplayZoneFallsBackToTheHomeZone(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	home := withHomeZone(t, s, "Asia/Shanghai")
	at := time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)

	if loc := zoneName(t, s, "u-1"); loc != home {
		t.Fatalf("no events: zone = %v, want the home zone %v", loc, home)
	}
	if got := s.HomeZone(); got != home {
		t.Fatalf("HomeZone() = %v, want %v", got, home)
	}
	zoneSave(t, s, "u-1", at,
		queryAllDay("EV-1", "国庆节", "2026-10-01", "2026-10-07"),
		zoneTimed("EV-2", "喝水", "2026-10-02T00:00:00Z", "2026-10-02T00:05:00Z", ""),
		zoneTimed("EV-3", "亚特兰蒂斯的会", "2026-10-02T01:00:00Z", "2026-10-02T02:00:00Z", "Asia/Atlantis"))
	if loc := zoneName(t, s, "u-1"); loc != home {
		t.Fatalf("all-day, floating and unloadable only: zone = %v, want the home zone", loc)
	}
}

// The phone calendar's own zone still wins over the setting.
func TestDisplayZonePrefersTheCalendarsZoneToTheHomeZone(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	withHomeZone(t, s, "Asia/Shanghai")
	at := time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)
	zoneSave(t, s, "u-1", at, zoneMany("东京", "Asia/Tokyo", 2)...)
	if loc := zoneName(t, s, "u-1"); loc.String() != "Asia/Tokyo" {
		t.Fatalf("Tokyo events: zone = %v, want Asia/Tokyo", loc)
	}
}

// A subscribed UTC feed is not where the user is: the home zone, a place,
// beats it as a place from the calendar would.
func TestDisplayZonePrefersTheHomeZoneToUTC(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	home := withHomeZone(t, s, "Asia/Shanghai")
	at := time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)
	zoneSave(t, s, "u-1", at, zoneMany("英超", "GMT", 3)...)
	if loc := zoneName(t, s, "u-1"); loc != home {
		t.Fatalf("GMT feed only: zone = %v, want the home zone", loc)
	}
}

// A store with no home zone behaves as before: the Mac's zone.
func TestHomeZoneUnsetKeepsTheMacsZone(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	if s.HomeZone() != nil {
		t.Fatalf("HomeZone() = %v, want nil when unset", s.HomeZone())
	}
	if loc := zoneName(t, s, "u-1"); loc != time.Local {
		t.Fatalf("zone = %v, want time.Local", loc)
	}
}
