package timeline

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

// momentClockForTest is 2026-09-12 09:00 in Shanghai plus h hours, as unix seconds.
func momentClockForTest(t *testing.T, h float64) int64 {
	t.Helper()
	shanghai := zoneForTest(t, "Asia/Shanghai")
	return time.Date(2026, 9, 12, 9, 0, 0, 0, shanghai).Unix() + int64(h*3600)
}

func momentIDsForTest(ms []Moment) [][]string {
	var out [][]string
	for _, m := range ms {
		var ids []string
		for _, it := range m.Photos {
			ids = append(ids, it.ID)
		}
		out = append(out, ids)
	}
	return out
}

// A gap of exactly 3:00:00 keeps one moment; 3:00:01 starts the next.
// Items come in any order and are sorted by (At, ID).
func TestCutMomentsSplitsOnlyAfterMoreThanThreeHours(t *testing.T) {
	macInNewYorkForTest(t)
	shanghai := zoneForTest(t, "Asia/Shanghai")
	t0 := momentClockForTest(t, 0)
	items := []Item{
		{ID: "c", At: t0 + MomentGap + MomentGap + 1},
		{ID: "b", At: t0 + MomentGap},
		{ID: "a2", At: t0},
		{ID: "a1", At: t0},
	}
	ms := CutMoments(items, shanghai)
	if got, want := momentIDsForTest(ms), [][]string{{"a1", "a2", "b"}, {"c"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("moments = %v, want %v", got, want)
	}
	if items[0].ID != "c" {
		t.Error("CutMoments reordered the caller's slice")
	}
	first := ms[0]
	if first.ID != "m:a1" || first.StartAt != t0 || first.EndAt != t0+MomentGap || first.Items != 3 || first.Shots != 3 {
		t.Errorf("first moment = %+v", first)
	}
	if ms[1].ID != "m:c" {
		t.Errorf("second moment id = %s, want m:c", ms[1].ID)
	}
	if CutMoments(nil, shanghai) != nil {
		t.Error("CutMoments(nil) is not nil")
	}
}

// A moment is never cut at midnight: 22:30 to 01:10 is one moment whose
// Day and EndDay differ. Days are home-zone days: 08:00 in Shanghai is still
// the evening before on the Mac's New York clock.
func TestCutMomentsKeepsAMomentAcrossMidnight(t *testing.T) {
	macInNewYorkForTest(t)
	shanghai := zoneForTest(t, "Asia/Shanghai")
	at := func(d, h, m int) int64 { return time.Date(2026, 9, d, h, m, 0, 0, shanghai).Unix() }
	ms := CutMoments([]Item{
		{ID: "m1", At: at(12, 8, 0)},
		{ID: "m2", At: at(12, 8, 30)},
		{ID: "p1", At: at(12, 22, 30)},
		{ID: "p2", At: at(12, 23, 50)},
		{ID: "p3", At: at(13, 1, 10)},
	}, shanghai)
	if got, want := momentIDsForTest(ms), [][]string{{"m1", "m2"}, {"p1", "p2", "p3"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("moments = %v, want %v", got, want)
	}
	if ms[0].Day != "2026-09-12" || ms[0].EndDay != "2026-09-12" {
		t.Errorf("morning Day, EndDay = %s, %s; want 2026-09-12 twice", ms[0].Day, ms[0].EndDay)
	}
	if ms[1].Day != "2026-09-12" || ms[1].EndDay != "2026-09-13" {
		t.Errorf("night Day, EndDay = %s, %s; want 2026-09-12, 2026-09-13", ms[1].Day, ms[1].EndDay)
	}
}

// A 30-shot burst is one shot; People and the counts follow ShotKey.
func TestCutMomentsCountsABurstAsOneShot(t *testing.T) {
	shanghai := zoneForTest(t, "Asia/Shanghai")
	t0 := momentClockForTest(t, 0)
	var items []Item
	for i := 0; i < 30; i++ {
		it := Item{ID: fmt.Sprintf("b%02d", i), At: t0 + int64(i), Rep: "b00"}
		if i < 3 {
			it.People = []string{"person-p"}
		}
		items = append(items, it)
	}
	items = append(items,
		Item{ID: "solo", At: t0 + 60, People: []string{"person-p", "person-q"}, Shared: true},
		Item{ID: "clip", At: t0 + 120, Video: true},
	)
	ms := CutMoments(items, shanghai)
	if len(ms) != 1 {
		t.Fatalf("got %d moments, want 1", len(ms))
	}
	m := ms[0]
	if m.Items != 32 || m.Shots != 3 || m.Videos != 1 || m.Shared != 1 {
		t.Errorf("Items %d, Shots %d, Videos %d, Shared %d; want 32, 3, 1, 1", m.Items, m.Shots, m.Videos, m.Shared)
	}
	if want := map[string]int{"person-p": 2, "person-q": 1}; !reflect.DeepEqual(m.People, want) {
		t.Errorf("People = %v, want %v", m.People, want)
	}
	if ShotKey(Item{ID: "b07", Rep: "b00"}) != "b00" || ShotKey(Item{ID: "solo"}) != "solo" {
		t.Error("ShotKey is not Rep, else ID")
	}
	none := CutMoments([]Item{{ID: "x", At: t0}}, shanghai)[0]
	if none.People == nil || len(none.People) != 0 {
		t.Errorf("People of a moment without people = %#v, want an empty map", none.People)
	}
}

// Each cover rule decides one case: more people, then photo over video,
// then the burst representative, then the earlier time, then the smaller id.
func TestCutMomentsCoverOrder(t *testing.T) {
	shanghai := zoneForTest(t, "Asia/Shanghai")
	t0 := momentClockForTest(t, 0)
	for _, c := range []struct {
		name  string
		items []Item
		want  string
	}{
		{"more people wins over every later rule", []Item{
			{ID: "a", At: t0, Rep: "a"},
			{ID: "b", At: t0 + 60, Video: true, People: []string{"person-p"}},
		}, "b"},
		{"a photo wins over a video", []Item{
			{ID: "a", At: t0, Video: true, Rep: "a"},
			{ID: "b", At: t0 + 60},
		}, "b"},
		{"a burst representative wins over a photo outside any burst", []Item{
			{ID: "a", At: t0},
			{ID: "b", At: t0 + 60, Rep: "b"},
		}, "b"},
		{"a burst representative wins over another member of its burst", []Item{
			{ID: "a", At: t0, Rep: "b"},
			{ID: "b", At: t0 + 60, Rep: "b"},
		}, "b"},
		{"the earlier item wins", []Item{
			{ID: "a", At: t0 + 60},
			{ID: "b", At: t0},
		}, "b"},
		{"the smaller id wins at the same second", []Item{
			{ID: "b", At: t0},
			{ID: "a", At: t0},
		}, "a"},
	} {
		ms := CutMoments(c.items, shanghai)
		if len(ms) != 1 || ms[0].CoverID != c.want {
			t.Errorf("%s: cover %v, want %s", c.name, ms, c.want)
		}
	}
}

// PlaceKey is the key most items carry; on a tie, the key whose first item
// comes first; "" when no item has a fix.
func TestCutMomentsPlaceKey(t *testing.T) {
	shanghai := zoneForTest(t, "Asia/Shanghai")
	t0 := momentClockForTest(t, 0)
	for _, c := range []struct {
		name  string
		items []Item
		want  string
	}{
		{"majority", []Item{
			{ID: "a", At: t0, PlaceKey: "31.230,121.474"},
			{ID: "b", At: t0 + 60, PlaceKey: "31.195,121.437"},
			{ID: "c", At: t0 + 120, PlaceKey: "31.195,121.437"},
			{ID: "d", At: t0 + 180},
			{ID: "e", At: t0 + 240},
			{ID: "f", At: t0 + 300},
		}, "31.195,121.437"},
		{"tie goes to the key seen first", []Item{
			{ID: "a", At: t0, PlaceKey: "31.230,121.474"},
			{ID: "b", At: t0 + 60, PlaceKey: "31.195,121.437"},
			{ID: "c", At: t0 + 120, PlaceKey: "31.195,121.437"},
			{ID: "d", At: t0 + 180, PlaceKey: "31.230,121.474"},
		}, "31.230,121.474"},
		{"no fix", []Item{{ID: "a", At: t0}, {ID: "b", At: t0 + 60}}, ""},
	} {
		ms := CutMoments(c.items, shanghai)
		if len(ms) != 1 {
			t.Fatalf("%s: got %d moments, want 1", c.name, len(ms))
		}
		if ms[0].PlaceKey != c.want {
			t.Errorf("%s: PlaceKey %q, want %q", c.name, ms[0].PlaceKey, c.want)
		}
	}
}
