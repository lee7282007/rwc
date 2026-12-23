package timeline

import (
	"math"
	"reflect"
	"testing"
)

func TestHaversineKmShanghaiToBeijing(t *testing.T) {
	d := HaversineKm(31.2304, 121.4737, 39.9042, 116.4074)
	if d < 1060 || d > 1075 {
		t.Errorf("Shanghai–Beijing = %.1f km, want 1,060–1,075", d)
	}
	if back := HaversineKm(39.9042, 116.4074, 31.2304, 121.4737); math.Abs(back-d) > 1e-9 {
		t.Errorf("not symmetric: %.6f vs %.6f", back, d)
	}
	if z := HaversineKm(31.2, 121.5, 31.2, 121.5); z != 0 {
		t.Errorf("same point = %v km, want 0", z)
	}
	// One degree along a meridian is 6371.0088 km × π/180 = 111.1950 km.
	if deg := HaversineKm(0, 0, 1, 0); math.Abs(deg-111.1950) > 0.001 {
		t.Errorf("one degree of latitude = %.4f km, want 111.1950 (earth radius 6371.0088 km)", deg)
	}
}

func TestCellKeysRoundToATenthOfADegree(t *testing.T) {
	c := CellOf(31.2304, 121.4737)
	if c.Key() != "31.2,121.5" {
		t.Errorf("CellOf(31.2304, 121.4737).Key() = %q, want 31.2,121.5", c.Key())
	}
	if got := CellOf(-33.8688, 151.2093).Key(); got != "-33.9,151.2" {
		t.Errorf("Sydney cell = %q, want -33.9,151.2", got)
	}
	back, ok := ParseCell(c.Key())
	if !ok || back != c {
		t.Errorf("ParseCell(%q) = %v, %v; want %v, true", c.Key(), back, ok, c)
	}
	for _, bad := range []string{"", "31.2", "31.2;121.5", "x,121.5", "31.2,y", "NaN,1", "91,0", "0,181"} {
		if _, ok := ParseCell(bad); ok {
			t.Errorf("ParseCell(%q) accepted", bad)
		}
	}
}

// Home is the cell with the most distinct days; ties go to more photos, then
// to the smaller key.
func TestFindHomeTies(t *testing.T) {
	shanghai := func(day string) GPSPhoto { return GPSPhoto{Day: day, Lat: 31.23, Lon: 121.47} } // 31.2,121.5
	beijing := func(day string) GPSPhoto { return GPSPhoto{Day: day, Lat: 39.90, Lon: 116.41} }  // 39.9,116.4
	for _, c := range []struct {
		name   string
		photos []GPSPhoto
		want   string
	}{
		{"more days beat more photos",
			[]GPSPhoto{shanghai("2026-01-01"), shanghai("2026-01-01"), shanghai("2026-01-01"), beijing("2026-02-01"), beijing("2026-02-02")},
			"39.9,116.4"},
		{"equal days: more photos",
			[]GPSPhoto{beijing("2026-02-01"), beijing("2026-02-02"), beijing("2026-02-02"), shanghai("2026-01-01"), shanghai("2026-01-02")},
			"39.9,116.4"},
		{"equal days and photos: the smaller key",
			[]GPSPhoto{beijing("2026-02-01"), shanghai("2026-01-01")},
			"31.2,121.5"},
	} {
		home, ok := FindHome(c.photos)
		if !ok || home.Key() != c.want {
			t.Errorf("%s: home %q, %v; want %q", c.name, home.Key(), ok, c.want)
		}
	}
	if _, ok := FindHome(nil); ok {
		t.Error("FindHome(nil) found a home")
	}
}

// A day's distance is the median of its photos' distances from the home
// cell's centre; an even count takes the mean of the middle two.
func TestDayDistancesTakeTheMedian(t *testing.T) {
	home := Cell{Lat: 31.2, Lon: 121.5}
	km := func(lat float64) float64 { return HaversineKm(home.Lat, home.Lon, lat, home.Lon) }
	photos := []GPSPhoto{
		{Day: "2026-05-01", Lat: 31.2, Lon: 121.5},
		{Day: "2026-05-01", Lat: 33.2, Lon: 121.5},
		{Day: "2026-05-01", Lat: 31.7, Lon: 121.5},
		{Day: "2026-05-01", Lat: 32.2, Lon: 121.5},
		{Day: "2026-05-02", Lat: 35.2, Lon: 121.5},
		{Day: "2026-05-02", Lat: 31.2, Lon: 121.5},
		{Day: "2026-05-02", Lat: 32.2, Lon: 121.5},
	}
	got := DayDistances(photos, home)
	want := map[string]float64{
		"2026-05-01": (km(31.7) + km(32.2)) / 2,
		"2026-05-02": km(32.2),
	}
	if len(got) != len(want) {
		t.Fatalf("DayDistances = %v, want %v", got, want)
	}
	for day, w := range want {
		if math.Abs(got[day]-w) > 1e-9 {
			t.Errorf("%s: %.6f km, want %.6f", day, got[day], w)
		}
	}
	if len(DayDistances(nil, home)) != 0 {
		t.Error("DayDistances(nil) is not empty")
	}
}

// FindTrips walks the calendar from each away day (contract §7.5 step 4).
// dist holds only days with GPS photos; a missing day has no GPS.
func TestFindTrips(t *testing.T) {
	for _, c := range []struct {
		name string
		dist map[string]float64
		want []TripSpan
	}{
		{"away, no GPS, away: one 3-day trip with one bridged day",
			map[string]float64{"2025-04-01": 900, "2025-04-03": 950},
			[]TripSpan{{Start: "2025-04-01", End: "2025-04-03", Days: 3, Bridged: 1, MaxKm: 950}}},
		{"away, no GPS, no GPS, away: none",
			map[string]float64{"2025-04-01": 900, "2025-04-04": 900},
			nil},
		{"away, home, away: none",
			map[string]float64{"2025-04-01": 900, "2025-04-02": 10, "2025-04-03": 900},
			nil},
		{"a single away day: none",
			map[string]float64{"2025-04-01": 900, "2025-04-02": 3},
			nil},
		{"exactly 50 km is home",
			map[string]float64{"2025-04-01": 50, "2025-04-02": 50.01, "2025-04-03": 70},
			[]TripSpan{{Start: "2025-04-02", End: "2025-04-03", Days: 2, Bridged: 0, MaxKm: 70}}},
		{"across a month end, MaxKm is the farthest day",
			map[string]float64{"2025-09-30": 120, "2025-10-01": 800, "2025-10-02": 300, "2025-10-03": 2},
			[]TripSpan{{Start: "2025-09-30", End: "2025-10-02", Days: 3, Bridged: 0, MaxKm: 800}}},
		{"two bridges in one trip; a later trip after a home day",
			map[string]float64{"2025-07-01": 400, "2025-07-03": 500, "2025-07-05": 450, "2025-07-06": 1, "2025-07-07": 60, "2025-07-08": 61},
			[]TripSpan{
				{Start: "2025-07-01", End: "2025-07-05", Days: 5, Bridged: 2, MaxKm: 500},
				{Start: "2025-07-07", End: "2025-07-08", Days: 2, Bridged: 0, MaxKm: 61},
			}},
		{"no days", nil, nil},
	} {
		if got := FindTrips(c.dist); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}
