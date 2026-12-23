package timeline

import (
	"database/sql"
	"slices"
	"strconv"
	"strings"
)

// SourceCoverage is one source over a query's range (contract §8.2).
type SourceCoverage struct {
	State     string // sources.state; "" = no row yet
	FirstDay  string
	LastDay   string
	SyncedAt  int64
	Note      string
	Days      int  // days in the range with this source's data
	TotalDays int  // days with this source's data, all time
	Partial   bool // wechat: the range reaches months the build has not reached (contract §14.6 P13)
}

const SparseYearDays = 30

// CoverageInfo is what every coverage line is made of.
type CoverageInfo struct {
	From, To                                               string // the resolved range (never ""); AllTime when the query gave neither
	AllTime                                                bool
	Photo, Wechat, Transcript, Recording, Calendar, People SourceCoverage
	GPSDays                                                int   // days in the range with GPS photos
	SparseYears                                            []int // years in the range whose whole calendar year has photos on fewer than SparseYearDays days, today's year left out (filled when AllTime or the range spans more than 366 days)
}

// Coverage answers for [from, to] (both resolved days).
func (s *Service) Coverage(req Request, from, to string, allTime bool) (CoverageInfo, error) {
	if err := s.ownerErr(req); err != nil {
		return CoverageInfo{}, err
	}
	env, err := s.newEnv(req)
	if err != nil {
		return CoverageInfo{}, err
	}
	return s.coverageIn(env, from, to, allTime)
}

// coverageRow is one sources row.
type coverageRow struct {
	state, first, last, note string
	synced                   int64
}

func readCoverageRows(db *sql.DB) (map[string]coverageRow, error) {
	rows, err := db.Query(`SELECT source, state, first_day, last_day, synced_at, note FROM sources`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]coverageRow{}
	for rows.Next() {
		var name string
		var r coverageRow
		if err := rows.Scan(&name, &r.state, &r.first, &r.last, &r.synced, &r.note); err != nil {
			return nil, err
		}
		out[name] = r
	}
	return out, rows.Err()
}

// rangeDayCounts is, per source of sources (dated Source* names), how many
// days in [from, to] hold its data, and, with SourcePhoto, how many hold GPS
// photos. It selects no other source's column.
func rangeDayCounts(db *sql.DB, from, to string, sources []string) (map[string]int, int, error) {
	out := map[string]int{}
	var cols []string
	for _, src := range sources {
		cols = append(cols, "coalesce(sum("+dayColumns[src]+" > 0), 0)")
	}
	photo := slices.Contains(sources, SourcePhoto)
	if photo {
		cols = append(cols, "coalesce(sum(gps_items > 0), 0)")
	}
	if len(cols) == 0 {
		return out, 0, nil
	}
	n := make([]int, len(cols))
	dest := make([]any, len(cols))
	for i := range n {
		dest[i] = &n[i]
	}
	if err := db.QueryRow(`SELECT `+strings.Join(cols, ", ")+` FROM days WHERE day BETWEEN ? AND ?`, from, to).
		Scan(dest...); err != nil {
		return nil, 0, err
	}
	for i, src := range sources {
		out[src] = n[i]
	}
	gps := 0
	if photo {
		gps = n[len(n)-1]
	}
	return out, gps, nil
}

// coverageIn is Coverage over an environment already read: the sources
// rows give state, synced_at and note; the days table gives the first and
// last days (read live, liveSpan) and the counts. Sources req may not read
// stay zero (MCP prints 未计入). While building, WeChat's first day is the
// oldest built one; Partial marks the ranges that reach past it.
func (s *Service) coverageIn(env *queryEnv, from, to string, allTime bool) (CoverageInfo, error) {
	ci := CoverageInfo{From: from, To: to, AllTime: allTime}
	db := s.c.Index.ReadDB()
	rows, err := readCoverageRows(db)
	if err != nil {
		return ci, err
	}
	readable := readableSources(env.req)
	spans, err := readLiveSpans(db, readable)
	if err != nil {
		return ci, err
	}
	inRange, gps, err := rangeDayCounts(db, from, to, readable)
	if err != nil {
		return ci, err
	}
	all, _, err := rangeDayCounts(db, "0000-01-01", "9999-12-31", readable)
	if err != nil {
		return ci, err
	}
	fill := func(name string) SourceCoverage {
		r, sp := rows[name], spans[name]
		return SourceCoverage{State: r.state, FirstDay: sp.first, LastDay: sp.last, SyncedAt: r.synced,
			Note: r.note, Days: inRange[name], TotalDays: all[name]}
	}
	req := env.req
	if req.Media {
		ci.Photo, ci.Transcript, ci.Recording = fill(SourcePhoto), fill(SourceTranscript), fill(SourceRecording)
		ci.GPSDays = gps
		if allTime || DaysIn(from, to) > 366 {
			if ci.SparseYears, err = sparseYears(db, from, to, req.Today, ci.Photo); err != nil {
				return ci, err
			}
		}
	}
	if req.Wechat {
		ci.Wechat = fill(SourceWechat)
		if w := s.queryWechat(); w.Store != nil && !w.LastRunAt.IsZero() {
			ci.Wechat.SyncedAt = w.LastRunAt.Unix()
		}
		// Contract §14.6 P13: the range reaches unbuilt months when its first
		// month is unbuilt, or, while building, when it starts where an open
		// range starts (all time, or no from): the earliest built day.
		openFrom, _, _ := rangeOf(req, spans, "", to)
		ci.Wechat.Partial = env.gate.unbuilt(MonthOf(from)) || (env.gate.building && (allTime || from == openFrom))
	}
	if req.Calendar {
		ci.Calendar = fill(SourceCalendar)
	}
	if req.People {
		// The state and note come from the sources row (people.read alone
		// may see them); day_people is photo-side, so its day counts need
		// Media too (contract §14.6 P12) and stay zero without it.
		r := rows[SourcePeople]
		ci.People = SourceCoverage{State: r.state, Note: r.note}
	}
	if req.People && req.Media {
		if err := db.QueryRow(`SELECT count(DISTINCT day) FROM day_people WHERE day BETWEEN ? AND ?`, from, to).
			Scan(&ci.People.Days); err != nil {
			return ci, err
		}
		if err := db.QueryRow(`SELECT count(DISTINCT day) FROM day_people`).Scan(&ci.People.TotalDays); err != nil {
			return ci, err
		}
	}
	return ci, nil
}

// sparseYears lists, ascending, the years from the later of from and the
// first photo day to the earlier of to and the last photo day that have
// photos on fewer than SparseYearDays days over the whole calendar year
// (spec §4.1 "全年有照片的天不到 30 天"): the range only picks the years.
// The year of today is left out, because it is not over.
func sparseYears(db *sql.DB, from, to, today string, photo SourceCoverage) ([]int, error) {
	if photo.FirstDay == "" {
		return nil, nil
	}
	lo, hi := max(from, photo.FirstDay), min(to, photo.LastDay)
	if lo > hi {
		return nil, nil
	}
	rows, err := db.Query(`SELECT substr(day, 1, 4), count(*) FROM days
		WHERE photo_items > 0 AND day BETWEEN ? AND ? GROUP BY 1`, lo[:4]+"-01-01", hi[:4]+"-12-31")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	per := map[int]int{}
	for rows.Next() {
		var y string
		var n int
		if err := rows.Scan(&y, &n); err != nil {
			return nil, err
		}
		year, _ := strconv.Atoi(y)
		per[year] = n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	first, _ := strconv.Atoi(lo[:4])
	last, _ := strconv.Atoi(hi[:4])
	current := 0
	if len(today) >= 4 {
		current, _ = strconv.Atoi(today[:4])
	}
	var out []int
	for y := first; y <= last; y++ {
		if y != current && per[y] < SparseYearDays {
			out = append(out, y)
		}
	}
	return out, nil
}
