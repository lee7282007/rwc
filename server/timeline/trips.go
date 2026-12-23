package timeline

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const AwayKm = 50.0   // a day is away when its median distance is > AwayKm
const MinTripDays = 2 // calendar days, bridged days included

// Cell is a 0.1° grid cell: Lat, Lon are math.Round(x*10)/10.
type Cell struct{ Lat, Lon float64 }

// CellOf is the cell a position falls in.
func CellOf(lat, lon float64) Cell {
	return Cell{Lat: math.Round(lat*10) / 10, Lon: math.Round(lon*10) / 10}
}

// Key is how meta home_cell writes c, e.g. "31.2,121.5".
func (c Cell) Key() string { return fmt.Sprintf("%.1f,%.1f", c.Lat, c.Lon) }

// ParseCell reads a Key back; false for anything that is not two finite
// coordinates in range.
func ParseCell(key string) (Cell, bool) {
	a, b, ok := strings.Cut(key, ",")
	if !ok {
		return Cell{}, false
	}
	lat, err1 := strconv.ParseFloat(a, 64)
	lon, err2 := strconv.ParseFloat(b, 64)
	if err1 != nil || err2 != nil || math.IsNaN(lat) || math.IsNaN(lon) || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
		return Cell{}, false
	}
	return Cell{Lat: lat, Lon: lon}, true
}

// HaversineKm is the great-circle distance in km (mean earth radius 6371.0088 km).
func HaversineKm(lat1, lon1, lat2, lon2 float64) float64 {
	const earthKm = 6371.0088
	rad := math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLon := (lon2 - lon1) * rad
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthKm * math.Asin(math.Min(1, math.Sqrt(h)))
}

// GPSPhoto is one item with a fix, on its home-zone day.
type GPSPhoto struct {
	Day      string
	Lat, Lon float64
}

// FindHome picks the cell with the most distinct days; ties: more photos,
// then the smaller Key(). ok false without photos.
func FindHome(photos []GPSPhoto) (home Cell, ok bool) {
	cells := map[Cell]*homeTally{}
	for _, p := range photos {
		c := CellOf(p.Lat, p.Lon)
		t := cells[c]
		if t == nil {
			t = &homeTally{cell: c, days: map[string]bool{}}
			cells[c] = t
		}
		t.days[p.Day] = true
		t.photos++
	}
	var best *homeTally
	for _, t := range cells {
		if best == nil || t.before(best) {
			best = t
		}
	}
	if best == nil {
		return Cell{}, false
	}
	return best.cell, true
}

type homeTally struct {
	cell   Cell
	days   map[string]bool
	photos int
}

// before orders home candidates: more distinct days, then more photos, then
// the smaller key.
func (a *homeTally) before(b *homeTally) bool {
	if len(a.days) != len(b.days) {
		return len(a.days) > len(b.days)
	}
	if a.photos != b.photos {
		return a.photos > b.photos
	}
	return a.cell.Key() < b.cell.Key()
}

// DayDistances is, per day with photos, the median haversine distance of its
// photos from the home cell's centre (an even count: the mean of the middle two).
func DayDistances(photos []GPSPhoto, home Cell) map[string]float64 {
	perDay := map[string][]float64{}
	for _, p := range photos {
		perDay[p.Day] = append(perDay[p.Day], HaversineKm(home.Lat, home.Lon, p.Lat, p.Lon))
	}
	out := make(map[string]float64, len(perDay))
	for day, km := range perDay {
		sort.Float64s(km)
		n := len(km)
		if n%2 == 1 {
			out[day] = km[n/2]
		} else {
			out[day] = (km[n/2-1] + km[n/2]) / 2
		}
	}
	return out
}

// TripSpan is one trip found by FindTrips.
type TripSpan struct {
	Start, End string
	Days       int     // DaysIn(Start, End)
	Bridged    int     // days without GPS joined in
	MaxKm      float64 // the largest median distance among its days
}

// FindTrips walks the calendar from each away day (contract §7.5). dist
// holds only days with GPS photos. Sorted by Start.
//
// From an away day the walk takes the next day when it is away, or the day
// after a day without GPS when that one is away (bridging one day); it
// stops at a home day or at two days without GPS. A span of at least
// MinTripDays calendar days is a trip.
func FindTrips(dist map[string]float64) []TripSpan {
	days := make([]string, 0, len(dist))
	for d := range dist {
		days = append(days, d)
	}
	sort.Strings(days)
	var trips []TripSpan
	lastEnd := ""
	for _, d := range days {
		if dist[d] <= AwayKm || d <= lastEnd {
			continue
		}
		end, bridged, maxKm := d, 0, dist[d]
		for {
			next := AddDays(end, 1)
			if km, ok := dist[next]; ok {
				if km > AwayKm {
					end, maxKm = next, math.Max(maxKm, km)
					continue
				}
				break
			}
			after := AddDays(end, 2)
			if km, ok := dist[after]; ok && km > AwayKm {
				end, bridged, maxKm = after, bridged+1, math.Max(maxKm, km)
				continue
			}
			break
		}
		if n := DaysIn(d, end); n >= MinTripDays {
			trips = append(trips, TripSpan{Start: d, End: end, Days: n, Bridged: bridged, MaxKm: maxKm})
			lastEnd = end
		}
	}
	return trips
}
