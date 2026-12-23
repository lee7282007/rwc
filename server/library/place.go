package library

import (
	"fmt"
	"strings"
)

// PlaceKey is the ~100 m cell a GPS position falls in, e.g. "39.999,116.276".
// ok is false for photos without a usable position (missing, or exactly 0,0).
func PlaceKey(lat, lon *float64) (string, bool) {
	if lat == nil || lon == nil || (*lat == 0 && *lon == 0) {
		return "", false
	}
	return fmt.Sprintf("%.3f,%.3f", *lat, *lon), true
}

// Place is a position's names in Chinese, as the geocoder gave them. POI
// holds every landmark, joined with "、"; the first one names the place.
type Place struct {
	Key      string
	Country  string
	Province string
	City     string
	District string
	Name     string
	POI      string
}

// Label names the place broadest first, e.g. "日本·京都府·京都市·东山区·清水寺".
func (p Place) Label() string {
	return joinPlace(p.Country, p.Province, p.City, p.District, p.spot())
}

// CityLabel names the place down to its city, for grouping by city.
func (p Place) CityLabel() string {
	return joinPlace(p.Country, p.Province, p.City)
}

// CityLabelIn is CityLabel without the country when it is home (the
// owner's country, e.g. "中国"; "" keeps every country): "上海市",
// "日本·京都府·京都市".
func (p Place) CityLabelIn(home string) string {
	return joinPlace(p.countryUnless(home), p.Province, p.City)
}

// DistrictLabelIn names the place down to its district, without the
// country when it is home: "北京市·海淀区", "日本·京都府·京都市·东山区".
func (p Place) DistrictLabelIn(home string) string {
	return joinPlace(p.countryUnless(home), p.Province, p.City, p.District)
}

// LabelIn is Label without the country when it is home:
// "北京市·海淀区·国家图书馆", "日本·京都府·京都市·东山区·清水寺".
func (p Place) LabelIn(home string) string {
	return joinPlace(p.countryUnless(home), p.Province, p.City, p.District, p.spot())
}

// countryUnless is the place's country, or "" when it is home.
func (p Place) countryUnless(home string) string {
	if home != "" && p.Country == home {
		return ""
	}
	return p.Country
}

// spot is the first landmark, else the place's own name (often a street).
func (p Place) spot() string {
	if poi, _, _ := strings.Cut(p.POI, "、"); strings.TrimSpace(poi) != "" {
		return poi
	}
	return p.Name
}

// joinPlace joins the non-empty parts with "·", dropping a part the one before
// it already says ("北京" after "北京市"). A longer part that merely starts
// the same ("东城区某某" after "东城区") is kept.
func joinPlace(parts ...string) string {
	var kept []string
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if n := len(kept); n > 0 && strings.HasPrefix(kept[n-1], part) {
			continue
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, "·")
}
