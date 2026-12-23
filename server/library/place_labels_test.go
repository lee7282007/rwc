package library

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func TestPlaceLabelsNamesSpotAndCityPerPhoto(t *testing.T) {
	s, lib, _, _ := serviceFixture(t)
	// GPS in a ~100 m cell the geocoder has not named yet.
	unnamed := lib.add("harbour", "image/jpeg", time.Date(2026, 9, 22, 8, 0, 0, 0, time.Local), ptr(59.90730), ptr(10.72290))
	photos := append([]*model.Photo{}, lib.photos...)
	spot, city, err := s.PlaceLabels(photos)
	if err != nil {
		t.Fatal(err)
	}
	wantSpot := map[string]string{
		"temple": "日本·京都府·京都市·东山区·清水寺",
		"gate":   "日本·京都府·京都市·东山区·清水寺",
		"desk":   "中国·北京市·国家图书馆",
	}
	wantCity := map[string]string{
		"temple": "日本·京都府·京都市",
		"gate":   "日本·京都府·京都市",
		"desk":   "中国·北京市",
	}
	if len(spot) != len(wantSpot) || len(city) != len(wantCity) {
		t.Fatalf("spot = %v, city = %v", spot, city)
	}
	for id, want := range wantSpot {
		if spot[id] != want || city[id] != wantCity[id] {
			t.Errorf("%s: spot %q city %q; want %q and %q", id, spot[id], city[id], want, wantCity[id])
		}
	}
	// No GPS (the video) and an unnamed place are absent, not "".
	for _, id := range []string{"talk", unnamed.ID} {
		if _, ok := spot[id]; ok {
			t.Errorf("%s has a spot", id)
		}
		if _, ok := city[id]; ok {
			t.Errorf("%s has a city", id)
		}
	}
	if spot, city, err := s.PlaceLabels(nil); err != nil || spot == nil || city == nil || len(spot)+len(city) != 0 {
		t.Fatalf("no photos: %v, %v, %v", spot, city, err)
	}
}
