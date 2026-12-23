package timeline

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// get_day's entry kinds (Entry.Kind).
const (
	EntryAllDayEvent = "allday_event"
	EntryPrivate     = "private"
	EntryGroup       = "group"
	EntryMoment      = "moment"
	EntryVideo       = "video_transcript"
	EntryRecording   = "recording"
	EntryEvent       = "event"
)

// DayQuery is one get_day call.
type DayQuery struct {
	Request
	Day          string
	Detail       bool
	Start, Limit int // Limit default 30, at most 100
}

// Entry is one line of get_day; the fields of its Kind are set.
type Entry struct {
	Kind                      string
	StartAt, EndAt            int64
	FromPrevDay, ToNextDay    bool
	ChatID, ChatName          string
	SelfChat                  bool
	Persons                   []string // private: labels of people linked to this wxid (Request.People)
	Total                     int      // private, group: messages; moment: items (the 共 <Items> 张 of detail)
	Mine                      *int
	FirstMine                 *bool
	Kinds                     map[string]int
	LibraryPhotos             []string // private: photo ids of photo_wechat rows in the segment
	FirstLocalID, LastLocalID int64
	Shots, Videos             int      // moment
	Place                     string   // moment: LabelIn(home)
	People                    []string // moment: labels
	CoverID                   string
	PhotoIDs                  []string // moment, Detail: at most 50
	MediaID                   string   // video, recording
	DurationMs                int64
	Chars                     int
	Transcribed               bool // recording
	LocalOffsetMin            *int // recording: its tz_offset_min when it differs from the home zone's offset then
	Event                     *personal.Event
}

// DaySource is one source on one day (contract §8.6).
type DaySource struct {
	Name   string // 照片 | 微信 | 转写 | 录音 | 日程
	Status string // "has" | "none" | "before" | "after" | "never" | "missing" | "unbuilt" | "error" | "off"
	Since  string // "before": the source's first day
	Until  string // "after": the source's last day
	Perm   string // "missing": the permission, e.g. "wechat.read"
}

// DayResult is get_day's answer.
type DayResult struct {
	Status        Status
	Day           string
	Summary       DayRow
	Places        []string // DistrictLabelIn(home) of the day's cells, by photos desc, at most 5
	People        []string
	Trip          *TripRef
	TripDayN      int // 1-based day of the trip
	Sources       []DaySource
	Coverage      CoverageInfo // contract §14.7 item 1: Coverage(req, Day, Day, false); the people suffix reads Coverage.People
	Entries       []Entry      // the page
	Total         int          // entries in all
	SmallChats    int          // private and self chats with a segment under BigSegment touching the day (the plan review's A3)
	SmallMessages int          // those segments' messages that day
}

// get_day's page size and list caps (contract §8.6).
const (
	dayDefaultLimit = 30
	dayMaxLimit     = 100
	dayPlacesShown  = 5
	dayPhotoIDs     = 50
	dayEventsLimit  = 1000
)

// DaySource.Status values (contract §6.7.9; MCP compares the strings).
const (
	dayHas     = "has"
	dayNone    = "none"
	dayBefore  = "before"
	dayAfter   = "after"
	dayNever   = "never"
	dayMissing = "missing"
	dayUnbuilt = "unbuilt"
	dayError   = "error"
	dayOff     = "off"
)

// dayEntryRank orders entries that start in the same second (contract §8.6).
var dayEntryRank = map[string]int{EntryPrivate: 0, EntryGroup: 1, EntryMoment: 2, EntryVideo: 3, EntryRecording: 4, EntryEvent: 5}

// Day answers get_day (contract §6.7.9, §8.6): the day's summary, places,
// people and trip, what each source holds that day, and one page of its
// entries: all-day events first, then by start time. A segment or a moment
// across midnight is listed on both days; a group chat has one row per day
// from that day's own counts.
func (s *Service) Day(q DayQuery) (DayResult, error) {
	if err := s.ownerErr(q.Request); err != nil {
		return DayResult{}, err
	}
	if _, err := time.Parse(DayLayout, q.Day); err != nil {
		return DayResult{}, fmt.Errorf("timeline: bad day %q", q.Day)
	}
	env, err := s.newEnv(q.Request)
	if err != nil {
		return DayResult{}, err
	}
	res := DayResult{Status: env.st, Day: q.Day}
	if res.Coverage, err = s.coverageIn(env, q.Day, q.Day, false); err != nil {
		return DayResult{}, err
	}
	v := s.newDaysView(env)
	stored, err := v.storedDays(q.Day, q.Day)
	if err != nil {
		return DayResult{}, err
	}
	if err := v.load(q.Day, q.Day); err != nil {
		return DayResult{}, err
	}
	d := stored[q.Day]
	if res.Summary, err = v.row(q.Day, d, DaysQuery{}); err != nil {
		return DayResult{}, err
	}
	res.People, res.Trip = res.Summary.People, res.Summary.Trip
	if res.Trip != nil {
		res.TripDayN = DaysIn(res.Trip.Start, q.Day)
	}
	loc := s.c.homeZone()
	unbuilt := env.gate.unbuilt(MonthOf(q.Day))
	res.Sources = daySources(env.req, res.Coverage, d, unbuilt, q.Day, loc)
	var entries []Entry
	if env.req.Media {
		res.Places = v.districts(q.Day)
		moments, err := v.momentEntries(q.Day, q.Detail)
		if err != nil {
			return DayResult{}, err
		}
		media, err := v.mediaEntries(q.Day, loc)
		if err != nil {
			return DayResult{}, err
		}
		entries = append(append(entries, moments...), media...)
	}
	if env.req.Wechat && !unbuilt {
		chats, smallChats, smallMessages, err := v.chatEntries(q.Day, loc)
		if err != nil {
			return DayResult{}, err
		}
		entries = append(entries, chats...)
		res.SmallChats, res.SmallMessages = smallChats, smallMessages
	}
	if env.req.Calendar {
		events, err := v.eventEntries(q.Day, loc)
		if err != nil {
			return DayResult{}, err
		}
		entries = append(entries, events...)
	}
	dayEntrySort(entries)
	res.Total = len(entries)
	start, limit := max(q.Start, 0), q.Limit
	if limit <= 0 {
		limit = dayDefaultLimit
	}
	if start < len(entries) {
		res.Entries = entries[start:min(start+min(limit, dayMaxLimit), len(entries))]
	}
	return res, nil
}

// daySources says, per source, what the day holds (contract §8.2 get_day
// line), in the order 照片、微信、转写、录音、日程. The first rule that
// applies wins: a missing permission, a read error, WeChat in a month the
// build has not reached, a calendar never synced, data that day, a source
// off and never present, before its first day, after the day of its last
// sync; else nothing that day.
func daySources(req Request, cov CoverageInfo, d daysStored, unbuilt bool, day string, loc *time.Location) []DaySource {
	all := []struct {
		name, perm string
		readable   bool
		sc         SourceCoverage
		has        bool
	}{
		{"照片", "media.read", req.Media, cov.Photo, d.photoItems > 0},
		{"微信", "wechat.read", req.Wechat, cov.Wechat, d.wxTotal > 0},
		{"转写", "media.read", req.Media, cov.Transcript, d.transcripts > 0},
		{"录音", "media.read", req.Media, cov.Recording, d.recordings > 0},
		{"日程", "calendar.read", req.Calendar, cov.Calendar, d.events > 0},
	}
	out := make([]DaySource, 0, len(all))
	for _, s := range all {
		ds := DaySource{Name: s.name}
		switch {
		case !s.readable:
			ds.Status, ds.Perm = dayMissing, s.perm
		case s.sc.State == SourceError:
			ds.Status = dayError
		case s.name == "微信" && unbuilt:
			ds.Status = dayUnbuilt
		case s.name == "日程" && s.sc.SyncedAt == 0:
			ds.Status = dayNever
		case s.has:
			ds.Status = dayHas
		case s.sc.State == SourceOff && s.sc.FirstDay == "":
			ds.Status = dayOff
		case s.sc.FirstDay != "" && day < s.sc.FirstDay:
			ds.Status, ds.Since = dayBefore, s.sc.FirstDay
		case s.sc.SyncedAt > 0 && day > DayOfUnix(s.sc.SyncedAt, loc):
			ds.Status, ds.Until = dayAfter, DayOfUnix(s.sc.SyncedAt, loc)
		default:
			ds.Status = dayNone
		}
		out = append(out, ds)
	}
	return out
}

// dayEntrySort puts all-day events first (by event id), then the rest by
// start; ties by kind (private, group, moment, video, recording, event),
// then by chat id, cover, media id or event id.
func dayEntrySort(es []Entry) {
	slices.SortStableFunc(es, func(a, b Entry) int {
		aAll, bAll := a.Kind == EntryAllDayEvent, b.Kind == EntryAllDayEvent
		switch {
		case aAll && !bAll:
			return -1
		case bAll && !aAll:
			return 1
		case !aAll && a.StartAt != b.StartAt:
			return cmp.Compare(a.StartAt, b.StartAt)
		case dayEntryRank[a.Kind] != dayEntryRank[b.Kind]:
			return cmp.Compare(dayEntryRank[a.Kind], dayEntryRank[b.Kind])
		}
		return strings.Compare(dayEntryTie(a), dayEntryTie(b))
	})
}

// dayEntryTie is the last key of dayEntrySort.
func dayEntryTie(e Entry) string {
	switch e.Kind {
	case EntryPrivate, EntryGroup:
		return e.ChatID
	case EntryMoment:
		return e.CoverID
	case EntryVideo, EntryRecording:
		return e.MediaID
	}
	if e.Event != nil {
		return fmt.Sprintf("%020d", e.Event.ID)
	}
	return ""
}

// districts is DistrictLabelIn(home) of the day's named cells by photos
// desc (ties: the smaller key), distinct, at most dayPlacesShown.
func (v *daysView) districts(day string) []string {
	spots := slices.Clone(v.spots[day])
	slices.SortFunc(spots, func(a, b spotTally) int {
		if a.photos != b.photos {
			return cmp.Compare(b.photos, a.photos)
		}
		return strings.Compare(a.key, b.key)
	})
	var out []string
	for _, sp := range spots {
		p, ok := v.env.places[sp.key]
		if !ok {
			continue
		}
		if l := p.DistrictLabelIn(v.env.country); l != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
		if len(out) == dayPlacesShown {
			break
		}
	}
	return out
}

// momentEntries is the moments touching day, with their people
// (people.read) and, with detail, up to dayPhotoIDs photo ids.
func (v *daysView) momentEntries(day string, detail bool) ([]Entry, error) {
	rows, err := v.db.Query(`SELECT moment_id, day, end_day, start_at, end_at, items, shots, videos, cover_id, place_key
		FROM moments WHERE day <= ? AND end_day >= ? ORDER BY start_at, moment_id`, day, day)
	if err != nil {
		return nil, err
	}
	var es []Entry
	var ids []string
	for rows.Next() {
		e := Entry{Kind: EntryMoment}
		var id, first, last, key string
		if err := rows.Scan(&id, &first, &last, &e.StartAt, &e.EndAt, &e.Total, &e.Shots, &e.Videos, &e.CoverID, &key); err != nil {
			rows.Close()
			return nil, err
		}
		e.FromPrevDay, e.ToNextDay = first < day, last > day
		if p, ok := v.env.places[key]; ok {
			e.Place = p.LabelIn(v.env.country)
		}
		es = append(es, e)
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i, id := range ids {
		if v.env.req.People {
			counts, err := v.momentPeople(id)
			if err != nil {
				return nil, err
			}
			es[i].People = v.labels(counts)
		}
		if detail {
			if es[i].PhotoIDs, err = v.column(`SELECT photo_id FROM moment_photos WHERE moment_id = ?
				ORDER BY at, photo_id LIMIT ?`, id, dayPhotoIDs); err != nil {
				return nil, err
			}
		}
	}
	return es, nil
}

// momentPeople is a moment's moment_people rows (people.id → photos).
func (v *daysView) momentPeople(momentID string) (map[string]int, error) {
	rows, err := v.db.Query(`SELECT person_id, photos FROM moment_people WHERE moment_id = ?`, momentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] += n
	}
	return out, rows.Err()
}

// mediaEntries is the day's video transcripts and recordings
// (transcript_items). A recording made at another UTC offset than the home
// zone's at that moment carries it (contract §7.1).
func (v *daysView) mediaEntries(day string, loc *time.Location) ([]Entry, error) {
	rows, err := v.db.Query(`SELECT kind, media_id, at, duration_ms, status, chars FROM transcript_items
		WHERE day = ? ORDER BY at, kind, media_id`, day)
	if err != nil {
		return nil, err
	}
	var es []Entry
	recordings := false
	for rows.Next() {
		var e Entry
		var kind, status string
		if err := rows.Scan(&kind, &e.MediaID, &e.StartAt, &e.DurationMs, &status, &e.Chars); err != nil {
			rows.Close()
			return nil, err
		}
		e.EndAt = e.StartAt
		switch kind {
		case "video":
			if e.Chars == 0 {
				continue
			}
			e.Kind = EntryVideo
		case "recording":
			e.Kind, e.Transcribed = EntryRecording, status == "done"
			recordings = true
		default:
			continue
		}
		es = append(es, e)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if !recordings || v.s.c.DB == nil {
		return es, nil
	}
	recs, err := v.s.c.DB.ListRecordings(v.s.c.Owner)
	if err != nil {
		return nil, err
	}
	offsets := map[string]int{}
	for _, r := range recs {
		offsets[r.ID] = r.TzOffsetMin
	}
	for i := range es {
		off, ok := offsets[es[i].MediaID]
		if es[i].Kind != EntryRecording || !ok {
			continue
		}
		if _, home := time.Unix(es[i].StartAt, 0).In(loc).Zone(); off*60 != home {
			es[i].LocalOffsetMin = &off
		}
	}
	return es, nil
}

// dayChatRow is one chat_days row of the day.
type dayChatRow struct {
	chatID, kind         string
	total, segments, big int
	mine                 sql.NullInt64
	firstAt, lastAt      int64
}

// chatEntries is the day's group rows and listed private segments, and the
// 零星 count (contract §8.6; the plan review's A3): the private and self
// chats with a segment under BigSegment touching the day, and those
// segments' messages that day. A chat with segments of both sizes is listed
// and counted, as list_days' chat row (DayChat.Big, Small) counts it.
func (v *daysView) chatEntries(day string, loc *time.Location) (es []Entry, smallChats, smallMessages int, err error) {
	rows, err := v.db.Query(`SELECT chat_id, kind, total, mine, first_at, last_at, segments, big_segments
		FROM chat_days WHERE day = ? ORDER BY chat_id`, day)
	if err != nil {
		return nil, 0, 0, err
	}
	var chats []dayChatRow
	for rows.Next() {
		var c dayChatRow
		if err := rows.Scan(&c.chatID, &c.kind, &c.total, &c.mine, &c.firstAt, &c.lastAt, &c.segments, &c.big); err != nil {
			rows.Close()
			return nil, 0, 0, err
		}
		chats = append(chats, c)
	}
	if err := rows.Close(); err != nil {
		return nil, 0, 0, err
	}
	for _, c := range chats {
		if c.kind == wechat.ChatGroup {
			name, err := v.chatName(c.chatID)
			if err != nil {
				return nil, 0, 0, err
			}
			es = append(es, Entry{Kind: EntryGroup, StartAt: c.firstAt, EndAt: c.lastAt, ChatID: c.chatID,
				ChatName: name, Total: c.total, Mine: daysOptInt(c.mine)})
			continue
		}
		if c.big > 0 {
			segs, err := v.bigSegments(c.chatID, day)
			if err != nil {
				return nil, 0, 0, err
			}
			es = append(es, segs...)
		}
		if c.segments > c.big {
			n, err := v.smallOnDay(c, day, loc)
			if err != nil {
				return nil, 0, 0, err
			}
			smallChats++
			smallMessages += n
		}
	}
	return es, smallChats, smallMessages, nil
}

// daySegment is one segment touching a day, as smallOnDay reads it.
type daySegment struct {
	day, endDay    string
	startAt, endAt int64
	total          int
}

// smallOnDay is how many of chat c's messages on day lie in its segments
// under BigSegment. Without a listed segment that is the day's whole count.
// Otherwise a segment inside the day counts whole, and the day's other
// messages belong to the segments that cross a midnight: at most two, one
// from the day before and one into the next day. When the crossing ones are
// all small or all big, those messages are all small or none; when a small
// and a big one cross, crossingOn counts the small one's.
func (v *daysView) smallOnDay(c dayChatRow, day string, loc *time.Location) (int, error) {
	if c.big == 0 {
		return c.total, nil
	}
	rows, err := v.db.Query(`SELECT day, end_day, start_at, end_at, total FROM segments
		WHERE chat_id = ? AND day <= ? AND end_day >= ?`, c.chatID, day, day)
	if err != nil {
		return 0, err
	}
	small, rest, crossBig := 0, c.total, 0
	var crossSmall []daySegment
	for rows.Next() {
		var s daySegment
		if err := rows.Scan(&s.day, &s.endDay, &s.startAt, &s.endAt, &s.total); err != nil {
			rows.Close()
			return 0, err
		}
		inside := s.day == day && s.endDay == day
		switch {
		case inside && s.total < BigSegment:
			small += s.total
			rest -= s.total
		case inside:
			rest -= s.total
		case s.total < BigSegment:
			crossSmall = append(crossSmall, s)
		default:
			crossBig++
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	rest = max(rest, 0)
	switch {
	case len(crossSmall) == 0:
	case crossBig == 0:
		small += rest
	default:
		n, err := v.crossingOn(c.chatID, crossSmall[0], day, rest, loc)
		if err != nil {
			return 0, err
		}
		small += n
	}
	return small, nil
}

// crossingOn is how many of s's messages fall on day when another segment
// crosses the day's other midnight and the two share rest of the day's
// messages: the WeChat store's count of the chat's messages within s and the
// day (every message of the chat between s's first and last one is s's, as
// a gap over SegmentGap would have cut it). Without a store it is all s can
// hold: its total, leaving the other segment at least one message.
func (v *daysView) crossingOn(chatID string, s daySegment, day string, rest int, loc *time.Location) (int, error) {
	st := v.s.queryWechat().Store
	if st == nil {
		return max(min(s.total, rest-1), 0), nil
	}
	start, err := DayStart(day, loc)
	if err != nil {
		return 0, err
	}
	end, err := DayEnd(day, loc)
	if err != nil {
		return 0, err
	}
	msgs, err := st.ChatMessageRows(chatID, max(s.startAt, start), min(s.endAt, end))
	if err != nil {
		return 0, err
	}
	return min(len(msgs), s.total, rest), nil
}

// bigSegments is chatID's segments of at least BigSegment messages touching
// day, as private entries.
func (v *daysView) bigSegments(chatID, day string) ([]Entry, error) {
	name, err := v.chatName(chatID)
	if err != nil {
		return nil, err
	}
	rows, err := v.db.Query(`SELECT start_local_id, end_local_id, day, end_day, start_at, end_at, kind, total,
		mine, first_mine, kinds FROM segments WHERE chat_id = ? AND day <= ? AND end_day >= ? AND total >= ?
		ORDER BY start_at`, chatID, day, day, BigSegment)
	if err != nil {
		return nil, err
	}
	var es []Entry
	for rows.Next() {
		e := Entry{Kind: EntryPrivate, ChatID: chatID, ChatName: name}
		var first, last, kind, kinds string
		var mine, firstMine sql.NullInt64
		if err := rows.Scan(&e.FirstLocalID, &e.LastLocalID, &first, &last, &e.StartAt, &e.EndAt, &kind,
			&e.Total, &mine, &firstMine, &kinds); err != nil {
			rows.Close()
			return nil, err
		}
		e.FromPrevDay, e.ToNextDay, e.SelfChat = first < day, last > day, kind == wechat.ChatSelf
		e.Mine, e.Kinds = daysOptInt(mine), parseKinds(kinds)
		if firstMine.Valid {
			fm := firstMine.Int64 == 1
			e.FirstMine = &fm
		}
		es = append(es, e)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range es {
		if v.env.req.People && !es[i].SelfChat {
			es[i].Persons = v.linkedLabels(chatID)
		}
		if v.env.req.Media {
			ids, err := v.column(`SELECT photo_id FROM photo_wechat WHERE chat_id = ? AND sent_at BETWEEN ? AND ?
				ORDER BY sent_at, photo_id`, chatID, es[i].StartAt, es[i].EndAt)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				if !slices.Contains(es[i].LibraryPhotos, id) {
					es[i].LibraryPhotos = append(es[i].LibraryPhotos, id)
				}
			}
		}
	}
	return es, nil
}

// linkedLabels is the labels of the listed persons linked to wxid (D14: a
// link of a merged member counts for its canonical person), sorted; nil
// when none.
func (v *daysView) linkedLabels(wxid string) []string {
	var out []string
	for _, p := range v.env.people.byID {
		if p.listed() && slices.Contains(p.Wxids, wxid) {
			out = append(out, p.Label)
		}
	}
	slices.Sort(out)
	return out
}

// eventEntries is the day's all-day events and the timed events starting
// on it (contract §7.1), read with the same rules the builder counts with.
func (v *daysView) eventEntries(day string, loc *time.Location) ([]Entry, error) {
	users := v.s.c.Users
	if users == nil {
		return nil, nil
	}
	start, err := DayStart(day, loc)
	if err != nil {
		return nil, err
	}
	end, err := DayEnd(day, loc)
	if err != nil {
		return nil, err
	}
	evs, _, err := users.ListEvents(personal.EventFilter{Owner: v.s.c.Owner, From: time.Unix(start, 0),
		To: time.Unix(end+1, 0), Limit: dayEventsLimit, Location: loc})
	if err != nil {
		return nil, err
	}
	var es []Entry
	for i := range evs {
		e := &evs[i]
		switch {
		case e.AllDay && e.StartDate <= day && day <= e.EndDate:
			es = append(es, Entry{Kind: EntryAllDayEvent, Event: e})
		case !e.AllDay && DayOf(e.Start, loc) == day:
			es = append(es, Entry{Kind: EntryEvent, StartAt: e.Start.Unix(), EndAt: e.End.Unix(),
				ToNextDay: DayOf(e.End, loc) > day, Event: e})
		}
	}
	return es, nil
}

// column reads the first column of every row of query.
func (v *daysView) column(query string, args ...any) ([]string, error) {
	rows, err := v.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// parseKinds reads a segments.kinds value (Task 4 writes json.Marshal of the
// segment's Kinds, contract §14.4 item 5). A malformed value or null reads
// as {}; the result is never nil (contract §14.0 item 3).
func parseKinds(s string) map[string]int {
	out := map[string]int{}
	if err := json.Unmarshal([]byte(s), &out); err != nil || out == nil {
		return map[string]int{}
	}
	return out
}
