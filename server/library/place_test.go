package library

import "testing"

func ptr(f float64) *float64 { return &f }

func TestPlaceKey(t *testing.T) {
	for _, c := range []struct {
		lat, lon *float64
		want     string
		ok       bool
	}{
		{ptr(39.99994), ptr(116.27551), "40.000,116.276", true},
		{ptr(34.99490), ptr(135.78500), "34.995,135.785", true},
		{ptr(-33.8568), ptr(151.2153), "-33.857,151.215", true},
		{nil, ptr(116.3), "", false},
		{ptr(0), ptr(0), "", false},
	} {
		got, ok := PlaceKey(c.lat, c.lon)
		if got != c.want || ok != c.ok {
			t.Errorf("PlaceKey(%v,%v) = %q,%v want %q,%v", c.lat, c.lon, got, ok, c.want, c.ok)
		}
	}
}

// Real geocoder output (checked 2026-09-29): a province that repeats the city
// is shown once; a landmark wins over a street name.
func TestPlaceLabel(t *testing.T) {
	for _, c := range []struct {
		p           Place
		label, city string
	}{
		{Place{Country: "中国", Province: "北京市", City: "北京", Name: "颐和园", POI: "颐和园"}, "中国·北京市·颐和园", "中国·北京市"},
		{Place{Country: "日本", Province: "京都府", City: "京都市", District: "东山区", Name: "清水寺", POI: "清水寺"}, "日本·京都府·京都市·东山区·清水寺", "日本·京都府·京都市"},
		{Place{Country: "美国", Province: "NY", City: "纽约", District: "曼哈顿", Name: "自由女神像", POI: "自由女神像、Liberty Island"}, "美国·NY·纽约·曼哈顿·自由女神像", "美国·NY·纽约"},
		{Place{Country: "中国", Province: "北京市", City: "北京", Name: "骑河楼南巷"}, "中国·北京市·骑河楼南巷", "中国·北京市"},
		{Place{Country: "中国", Province: "北京市", City: "北京", District: "东城区", Name: "东城区政府"}, "中国·北京市·东城区·东城区政府", "中国·北京市"},
		{Place{}, "", ""},
	} {
		if got := c.p.Label(); got != c.label {
			t.Errorf("Label(%+v) = %q, want %q", c.p, got, c.label)
		}
		if got := c.p.CityLabel(); got != c.city {
			t.Errorf("CityLabel(%+v) = %q, want %q", c.p, got, c.city)
		}
	}
}
