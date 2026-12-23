package timeline

import (
	"time"

	"github.com/lee7282007/rwc/server/wechat"
)

// SegmentGap: a gap longer than this many seconds starts a new segment;
// exactly this keeps it.
const SegmentGap = 30 * 60

// BigSegment: segments with at least this many messages are listed.
const BigSegment = 5

// segmentKinds are the kinds a segment counts in Kinds (contract §7.3 step
// 3); text, system and "" count in Total only.
var segmentKinds = map[string]bool{
	"image": true, "video": true, "voice": true, "emoji": true, "app": true,
	"call": true, "location": true, "card": true, "other": true,
}

// Segment is one cut of a chat's messages (contract §7.3).
type Segment struct {
	ChatID                   string
	StartLocalID, EndLocalID int64
	Day, EndDay              string
	StartAt, EndAt           int64
	Kind                     string // wechat.ChatPrivate | ChatGroup | ChatSelf
	Total                    int
	Mine                     *int           // nil: self wxid unknown
	FirstMine                *bool          // nil: self wxid unknown
	Kinds                    map[string]int // non-text kinds (contract §7.3); never nil
}

// CutSegments cuts one chat's rows (sorted by SentAt, LocalID). self is the
// self wxid ("" = unknown). libraryImage reports a message whose image is a
// library photo (photo_wechat); it is not counted in Kinds["image"].
func CutSegments(rows []wechat.MessageRow, kind, self string, loc *time.Location, libraryImage func(localID int64) bool) []Segment {
	var segs []Segment
	for i, r := range rows {
		if i == 0 || r.SentAt-rows[i-1].SentAt > SegmentGap {
			s := Segment{ChatID: r.ChatID, StartLocalID: r.LocalID, Day: DayOfUnix(r.SentAt, loc), StartAt: r.SentAt,
				Kind: kind, Kinds: map[string]int{}}
			if self != "" {
				mine, first := 0, r.Sender == self
				s.Mine, s.FirstMine = &mine, &first
			}
			segs = append(segs, s)
		}
		s := &segs[len(segs)-1]
		s.EndLocalID, s.EndAt = r.LocalID, r.SentAt
		s.Total++
		if s.Mine != nil && r.Sender == self {
			*s.Mine++
		}
		if segmentKinds[r.Kind] && (r.Kind != "image" || libraryImage == nil || !libraryImage(r.LocalID)) {
			s.Kinds[r.Kind]++
		}
	}
	for i := range segs {
		segs[i].EndDay = DayOfUnix(segs[i].EndAt, loc)
	}
	return segs
}

// ChatDay is one chat_days row.
type ChatDay struct {
	ChatID, Day, Kind     string
	Total                 int
	Mine                  *int
	FirstAt, LastAt       int64
	Segments, BigSegments int
}

// ChatDaysOf counts rows per day and the segments touching each day
// (contract §7.3 step 4), in day order. rows are one chat's, sorted as
// CutSegments wants them; segs may reach days without rows, which get none.
func ChatDaysOf(rows []wechat.MessageRow, segs []Segment, kind, self string, loc *time.Location) []ChatDay {
	var out []ChatDay
	at := map[string]int{} // day → its index in out
	for _, r := range rows {
		d := DayOfUnix(r.SentAt, loc)
		i, ok := at[d]
		if !ok {
			cd := ChatDay{ChatID: r.ChatID, Day: d, Kind: kind, FirstAt: r.SentAt, LastAt: r.SentAt}
			if self != "" {
				cd.Mine = new(int)
			}
			i = len(out)
			at[d] = i
			out = append(out, cd)
		}
		cd := &out[i]
		cd.Total++
		cd.FirstAt, cd.LastAt = min(cd.FirstAt, r.SentAt), max(cd.LastAt, r.SentAt)
		if cd.Mine != nil && r.Sender == self {
			*cd.Mine++
		}
	}
	for _, s := range segs {
		for d := s.Day; d != "" && d <= s.EndDay; d = AddDays(d, 1) {
			if i, ok := at[d]; ok {
				out[i].Segments++
				if s.Total >= BigSegment {
					out[i].BigSegments++
				}
			}
		}
	}
	return out
}

// Window is the time span a change in one chat recomputes (contract §7.8
// step 3): from the change's earliest time minus SegmentGap to its latest
// plus SegmentGap, widened over any stored segment either end falls in, then
// to whole home-zone days, again until neither end falls inside a segment
// (a segment across midnight pulls in its other day). segs are the chat's
// stored segments.
func Window(segs []Segment, minAt, maxAt int64, loc *time.Location) (from, to int64) {
	lo, hi := minAt-SegmentGap, maxAt+SegmentGap
	for _, s := range segs {
		if s.StartAt <= lo && lo <= s.EndAt {
			lo = s.StartAt
		}
	}
	for _, s := range segs {
		if s.StartAt <= hi && hi <= s.EndAt {
			hi = s.EndAt
		}
	}
	for {
		// DayOfUnix always gives a day DayStart and DayEnd can read.
		lo2, _ := DayStart(DayOfUnix(lo, loc), loc)
		hi2, _ := DayEnd(DayOfUnix(hi, loc), loc)
		for _, s := range segs {
			if s.StartAt < lo2 && lo2 <= s.EndAt {
				lo2 = s.StartAt
			}
		}
		for _, s := range segs {
			if s.StartAt <= hi2 && hi2 < s.EndAt {
				hi2 = s.EndAt
			}
		}
		if lo2 == lo && hi2 == hi {
			return lo, hi
		}
		lo, hi = lo2, hi2
	}
}
