package timeline

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/lee7282007/rwc/server/wechat"
)

const (
	GranYear  = "year"
	GranMonth = "month"
	GranWeek  = "week" // Monday to Sunday
)

type OverviewQuery struct {
	Request
	From, To    string // days; "" From = the first day any source has; "" To = Request.Today
	Granularity string // "" = by span: > 1096 days year, > 92 days month, else week
	Detail      bool
	After       string // a bucket's Start: only buckets that start before it
}

type Bucket struct {
	Start, End              string
	PhotoShots, Moments     int // Moments: starting in the bucket
	PhotoDays               int
	Wx                      WxCounts
	Transcripts, Recordings int
	Places                  []NameCount // cities (CityLabelIn home) by days; 3 (Detail 8)
	People                  []NameCount // by days; 3 (Detail 8)
	TopChats                []ChatCount // by messages; 3 (Detail 8)
	Trips                   []Trip      // overlapping the bucket (Companions filled, DayRows empty)
	TopPhotoDays, TopWxDays []DayCount  // 2 (Detail 5)
	Undated                 int         // month and year buckets only: undated_media images in the bucket's months
	UndatedTop              []ChatCount // Total = images; 1 (Detail 3)
}

type OverviewResult struct {
	Status      Status
	Coverage    CoverageInfo
	Granularity string
	Buckets     []Bucket // newest first, at most 36
	Remaining   int      // buckets older than the last one returned
}

// maxBuckets is one overview page (spec §4.2).
const maxBuckets = 36

// Overview sums the index by year, month or week (spec §4.2). Each part
// needs its permission: photos, places, trips, transcripts and recordings
// media.read; people media.read and people.read; WeChat wechat.read.
func (s *Service) Overview(q OverviewQuery) (OverviewResult, error) {
	if err := s.ownerErr(q.Request); err != nil {
		return OverviewResult{}, err
	}
	from, to, allTime, err := s.resolveRange(q.Request, q.From, q.To)
	if err != nil {
		return OverviewResult{}, err
	}
	env, err := s.newEnv(q.Request)
	if err != nil {
		return OverviewResult{}, err
	}
	gran := q.Granularity
	if gran == "" {
		gran = autoGranularity(from, to)
	}
	if gran != GranYear && gran != GranMonth && gran != GranWeek {
		return OverviewResult{}, fmt.Errorf("timeline: granularity %q", gran)
	}
	res := OverviewResult{Status: env.st, Granularity: gran}
	if res.Coverage, err = s.coverageIn(env, from, to, allTime); err != nil {
		return OverviewResult{}, err
	}
	var spans []daySpan
	for _, sp := range bucketSpans(gran, from, to) {
		if q.After == "" || sp.start < q.After {
			spans = append(spans, sp)
		}
	}
	page := spans[:min(maxBuckets, len(spans))]
	res.Remaining = len(spans) - len(page)
	trips := map[string]Trip{}
	for _, sp := range page {
		b, err := s.bucket(env, sp, gran, q.Detail, trips)
		if err != nil {
			return OverviewResult{}, err
		}
		res.Buckets = append(res.Buckets, b)
	}
	return res, nil
}

// autoGranularity picks by span (spec §4.2): over 1096 days by year, over
// 92 by month, else by week.
func autoGranularity(from, to string) string {
	switch n := DaysIn(from, to); {
	case n > 1096:
		return GranYear
	case n > 92:
		return GranMonth
	}
	return GranWeek
}

// daySpan is a bucket's first and last day.
type daySpan struct{ start, end string }

// bucketSpans cuts [from, to] into year, month or week buckets (weeks start
// on Monday), newest first; the first and last are clipped to the range.
func bucketSpans(gran, from, to string) []daySpan {
	var out []daySpan
	for end := to; end != "" && end >= from; {
		start := bucketStart(gran, end)
		out = append(out, daySpan{start: max(start, from), end: end})
		end = AddDays(start, -1)
	}
	return out
}

// bucketStart is the first day of the year, month or week holding day.
func bucketStart(gran, day string) string {
	switch gran {
	case GranYear:
		return day[:4] + "-01-01"
	case GranMonth:
		return day[:7] + "-01"
	}
	t, err := time.Parse(DayLayout, day)
	if err != nil {
		return ""
	}
	return AddDays(day, -((int(t.Weekday()) + 6) % 7))
}

// bucket sums one bucket. trips caches each trip's details by trip id
// across the buckets of one call.
func (s *Service) bucket(env *queryEnv, sp daySpan, gran string, detail bool, trips map[string]Trip) (Bucket, error) {
	b := Bucket{Start: sp.start, End: sp.end}
	top, topDays, undatedTop := 3, 2, 1
	if detail {
		top, topDays, undatedTop = 8, 5, 3
	}
	db := s.c.Index.ReadDB()
	req := env.req
	if req.Media {
		if err := db.QueryRow(`SELECT coalesce(sum(photo_shots), 0), coalesce(sum(photo_items > 0), 0),
			coalesce(sum(transcripts), 0), coalesce(sum(recordings), 0) FROM days WHERE day BETWEEN ? AND ?`,
			sp.start, sp.end).Scan(&b.PhotoShots, &b.PhotoDays, &b.Transcripts, &b.Recordings); err != nil {
			return b, err
		}
		if err := db.QueryRow(`SELECT count(*) FROM moments WHERE day BETWEEN ? AND ?`, sp.start, sp.end).
			Scan(&b.Moments); err != nil {
			return b, err
		}
		cities, err := s.cityDays(env, sp)
		if err != nil {
			return b, err
		}
		b.Places = cities[:min(top, len(cities))]
		if req.People {
			pairs, err := peopleBetween(db, sp.start, sp.end)
			if err != nil {
				return b, err
			}
			people := countPeople(env.people, pairs)
			b.People = people[:min(top, len(people))]
		}
		if b.TopPhotoDays, err = topDayCounts(db, `SELECT day, photo_shots FROM days
			WHERE day BETWEEN ? AND ? AND photo_shots > 0 ORDER BY photo_shots DESC, day LIMIT ?`, sp, topDays); err != nil {
			return b, err
		}
		if b.Trips, err = s.bucketTrips(env, sp, trips); err != nil {
			return b, err
		}
	}
	if req.Wechat {
		var mine, mineUnknown int
		if err := db.QueryRow(`SELECT coalesce(sum(wx_total), 0), coalesce(sum(wx_private), 0), coalesce(sum(wx_group), 0),
			coalesce(sum(wx_mine), 0), coalesce(sum(wx_total > 0 AND wx_mine IS NULL), 0)
			FROM days WHERE day BETWEEN ? AND ?`, sp.start, sp.end).
			Scan(&b.Wx.Total, &b.Wx.Private, &b.Wx.Group, &mine, &mineUnknown); err != nil {
			return b, err
		}
		b.Wx.Unbuilt = env.gate.unbuilt(MonthOf(sp.start))
		if mineUnknown == 0 {
			b.Wx.Mine = &mine
		}
		if err := db.QueryRow(`SELECT count(DISTINCT CASE WHEN kind = 'group' THEN NULL ELSE chat_id END),
			count(DISTINCT CASE WHEN kind = 'group' THEN chat_id END) FROM chat_days WHERE day BETWEEN ? AND ?`,
			sp.start, sp.end).Scan(&b.Wx.PrivateChats, &b.Wx.GroupChats); err != nil {
			return b, err
		}
		var err error
		if b.TopChats, err = s.topChats(sp, top); err != nil {
			return b, err
		}
		if b.TopWxDays, err = topDayCounts(db, `SELECT day, wx_total FROM days
			WHERE day BETWEEN ? AND ? AND wx_total > 0 ORDER BY wx_total DESC, day LIMIT ?`, sp, topDays); err != nil {
			return b, err
		}
		if gran != GranWeek {
			if b.Undated, b.UndatedTop, err = s.undatedIn(sp, undatedTop); err != nil {
				return b, err
			}
		}
	}
	return b, nil
}

// cityDays ranks the cities (CityLabelIn the home country) of a span's
// named spots by the days they appear on, then by name.
func (s *Service) cityDays(env *queryEnv, sp daySpan) ([]NameCount, error) {
	spots, err := spotsBetween(s.c.Index.ReadDB(), sp.start, sp.end)
	if err != nil {
		return nil, err
	}
	days := map[string]map[string]bool{}
	for _, r := range spots {
		p, ok := env.places[r.key]
		if !ok {
			continue
		}
		city := p.CityLabelIn(env.country)
		if city == "" {
			continue
		}
		if days[city] == nil {
			days[city] = map[string]bool{}
		}
		days[city][r.day] = true
	}
	var out []NameCount
	for city, set := range days {
		out = append(out, NameCount{Name: city, Count: len(set)})
	}
	sortCounts(out)
	return out, nil
}

// topDayCounts runs a (day, count) query over a span with a limit.
func topDayCounts(db *sql.DB, query string, sp daySpan, limit int) ([]DayCount, error) {
	rows, err := db.Query(query, sp.start, sp.end, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DayCount
	for rows.Next() {
		var d DayCount
		if err := rows.Scan(&d.Day, &d.Count); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// topChats is a span's chats by messages (then chat id), named per D12.
// Mine is nil when any of the chat's rows has it unknown.
func (s *Service) topChats(sp daySpan, limit int) ([]ChatCount, error) {
	rows, err := s.c.Index.ReadDB().Query(`SELECT chat_id, max(kind), sum(total),
		CASE WHEN count(mine) = count(*) THEN sum(mine) END
		FROM chat_days WHERE day BETWEEN ? AND ? GROUP BY chat_id ORDER BY sum(total) DESC, chat_id LIMIT ?`,
		sp.start, sp.end, limit)
	if err != nil {
		return nil, err
	}
	var out []ChatCount
	for rows.Next() {
		var c ChatCount
		var mine sql.NullInt64
		if err := rows.Scan(&c.ChatID, &c.Kind, &c.Total, &mine); err != nil {
			rows.Close()
			return nil, err
		}
		if mine.Valid {
			n := int(mine.Int64)
			c.Mine = &n
		}
		out = append(out, c)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return s.nameChats(out)
}

// nameChats fills each ChatCount's Name (D12).
func (s *Service) nameChats(list []ChatCount) ([]ChatCount, error) {
	ids := make([]string, len(list))
	for i, c := range list {
		ids[i] = c.ChatID
	}
	names, err := s.chatNames(ids)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].Name = names[list[i].ChatID]
	}
	return list, nil
}

// undatedIn is the undated_media images of a span's months and its chats
// with the most of them (Total = images; Kind private, group or self).
func (s *Service) undatedIn(sp daySpan, limit int) (int, []ChatCount, error) {
	rows, err := s.c.Index.ReadDB().Query(`SELECT chat_id, sum(images) FROM undated_media
		WHERE month BETWEEN ? AND ? GROUP BY chat_id ORDER BY sum(images) DESC, chat_id`,
		MonthOf(sp.start), MonthOf(sp.end))
	if err != nil {
		return 0, nil, err
	}
	total := 0
	var top []ChatCount
	for rows.Next() {
		var c ChatCount
		if err := rows.Scan(&c.ChatID, &c.Total); err != nil {
			rows.Close()
			return 0, nil, err
		}
		total += c.Total
		if len(top) < limit {
			top = append(top, c)
		}
	}
	if err := rows.Close(); err != nil {
		return 0, nil, err
	}
	for i := range top {
		top[i].Kind, _ = wechat.ChatKindOf(top[i].ChatID)
	}
	top, err = s.nameChats(top)
	return total, top, err
}

// bucketTrips is the trips overlapping a span, newest first, with their
// places and companions (filled once per trip and call).
func (s *Service) bucketTrips(env *queryEnv, sp daySpan, cache map[string]Trip) ([]Trip, error) {
	rows, err := tripsOverlapping(s.c.Index.ReadDB(), sp.start, sp.end)
	if err != nil {
		return nil, err
	}
	var out []Trip
	for i := len(rows) - 1; i >= 0; i-- {
		t, ok := cache[rows[i].id]
		if !ok {
			if t, _, err = s.fillTrip(env, rows[i], nil); err != nil {
				return nil, err
			}
			cache[rows[i].id] = t
		}
		out = append(out, t)
	}
	return out, nil
}
