package timeline

import (
	"sort"
	"time"
)

// MomentGap: a gap longer than this many seconds starts a new moment; exactly this keeps it.
const MomentGap = 3 * 60 * 60

// Item is one library item (Live Photo motion clips are never items).
type Item struct {
	ID       string
	At       int64    // PhotoTime, unix seconds
	Video    bool     // MimeType starts with "video/"
	Rep      string   // its burst's representative id; "" when not in a burst
	PlaceKey string   // library.PlaceKey; "" without a usable GPS fix
	Lat, Lon float64  // the fix when PlaceKey != ""
	People   []string // canonical people.id of named persons and me in it, sorted
	Shared   bool     // in photo_wechat or photo_chat_media
}

// ShotKey is what "连拍算一张" counts: Rep, else ID.
func ShotKey(it Item) string {
	if it.Rep != "" {
		return it.Rep
	}
	return it.ID
}

// Moment is one cut of items (contract §7.4).
type Moment struct {
	ID             string // "m:" + the first item's ID
	Day, EndDay    string
	StartAt, EndAt int64
	Items, Shots   int
	Videos         int
	CoverID        string
	PlaceKey       string
	Shared         int
	Photos         []Item         // members by (At, ID)
	People         map[string]int // person id → shots in this moment; never nil
}

// CutMoments sorts items by (At, ID) and cuts them (contract §7.4): an item
// more than MomentGap after the one before it starts a new moment; moments
// are never cut at midnight. It does not reorder the caller's slice; nil
// for no items.
func CutMoments(items []Item, loc *time.Location) []Moment {
	if len(items) == 0 {
		return nil
	}
	sorted := append([]Item(nil), items...)
	sort.Slice(sorted, func(i, j int) bool { return itemBefore(sorted[i], sorted[j]) })
	var out []Moment
	start := 0
	for i := 1; i <= len(sorted); i++ {
		if i < len(sorted) && sorted[i].At-sorted[i-1].At <= MomentGap {
			continue
		}
		out = append(out, newMoment(sorted[start:i:i], loc))
		start = i
	}
	return out
}

func itemBefore(a, b Item) bool {
	if a.At != b.At {
		return a.At < b.At
	}
	return a.ID < b.ID
}

// newMoment sums one cut; photos is sorted by (At, ID) and not empty.
func newMoment(photos []Item, loc *time.Location) Moment {
	first, last := photos[0], photos[len(photos)-1]
	m := Moment{
		ID:      "m:" + first.ID,
		Day:     DayOfUnix(first.At, loc),
		EndDay:  DayOfUnix(last.At, loc),
		StartAt: first.At,
		EndAt:   last.At,
		Items:   len(photos),
		Photos:  photos,
		People:  map[string]int{},
	}
	shots := map[string]bool{}
	personShots := map[string]map[string]bool{}
	placeItems := map[string]int{}
	var placeOrder []string // keys in the order of their first item
	cover := first
	for _, it := range photos {
		shot := ShotKey(it)
		shots[shot] = true
		if it.Video {
			m.Videos++
		}
		if it.Shared {
			m.Shared++
		}
		for _, p := range it.People {
			if personShots[p] == nil {
				personShots[p] = map[string]bool{}
			}
			personShots[p][shot] = true
		}
		if it.PlaceKey != "" {
			if placeItems[it.PlaceKey] == 0 {
				placeOrder = append(placeOrder, it.PlaceKey)
			}
			placeItems[it.PlaceKey]++
		}
		if coverBefore(it, cover) {
			cover = it
		}
	}
	m.Shots = len(shots)
	for p, s := range personShots {
		m.People[p] = len(s)
	}
	for _, key := range placeOrder {
		if placeItems[key] > placeItems[m.PlaceKey] {
			m.PlaceKey = key
		}
	}
	m.CoverID = cover.ID
	return m
}

// coverBefore orders cover candidates (contract §7.4 step 3): more people,
// photo before video, burst representative before others, earlier At,
// smaller ID.
func coverBefore(a, b Item) bool {
	if len(a.People) != len(b.People) {
		return len(a.People) > len(b.People)
	}
	if a.Video != b.Video {
		return !a.Video
	}
	if aRep, bRep := a.Rep == a.ID, b.Rep == b.ID; aRep != bRep {
		return aRep
	}
	return itemBefore(a, b)
}
