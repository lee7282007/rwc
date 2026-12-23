package timeline

import (
	"cmp"
	"database/sql"
	"slices"
	"strconv"
	"strings"

	"github.com/lee7282007/rwc/server/library"
)

type TripQuery struct {
	Request
	From, To      string // overlap; "" = all time
	Country, City string // §7.12: a word matches a trip when one of its days' named place keys has Country, Province or City containing it; both given: both match (through any keys)
	PersonID      string // canonical people.id (D14)
	Abroad, Asc   bool
	Detail        bool
	Limit         int    // default 20, at most 100
	After         string // a trip's Start: older (Asc: newer) trips only
}

type TripsResult struct {
	Status       Status
	Coverage     CoverageInfo
	Home         string // the home cell's city label (CityLabelIn home of its most frequent place key); "" unknown
	Total        int    // trips matching, all pages
	Trips        []Trip
	Remaining    int
	Person       string // the person's label (PersonID set)
	PersonLinked bool   // the person has a linked wxid and Request.Wechat
}

const (
	defaultTripLimit = 20
	maxTripLimit     = 100
	tripCities       = 5 // cities written in TripRef.Place
)

// Trips lists the trips (spec §4.3). It needs media.read; a person filter
// needs people.read, and its private chats wechat.read. An unknown, hidden
// or unreadable person matches no trip.
func (s *Service) Trips(q TripQuery) (TripsResult, error) {
	if err := s.ownerErr(q.Request); err != nil {
		return TripsResult{}, err
	}
	from, to, allTime, err := s.resolveRange(q.Request, q.From, q.To)
	if err != nil {
		return TripsResult{}, err
	}
	env, err := s.newEnv(q.Request)
	if err != nil {
		return TripsResult{}, err
	}
	res := TripsResult{Status: env.st}
	if res.Coverage, err = s.coverageIn(env, from, to, allTime); err != nil {
		return TripsResult{}, err
	}
	if !q.Media {
		return res, nil
	}
	if res.Home, err = s.homeLabel(env); err != nil {
		return TripsResult{}, err
	}
	var who *person
	if q.PersonID != "" {
		who = env.people.get(q.PersonID)
		if who == nil || who.Hidden {
			return res, nil
		}
		res.Person = personLabel(who)
		res.PersonLinked = q.Wechat && len(env.people.wxids(who.ID)) > 0
	}
	rows, err := tripsOverlapping(s.c.Index.ReadDB(), q.From, q.To)
	if err != nil {
		return TripsResult{}, err
	}
	type found struct {
		trip  Trip
		spots []spotTally
	}
	var match []found
	for _, r := range rows {
		t, spots, err := s.fillTrip(env, r, who)
		if err != nil {
			return TripsResult{}, err
		}
		switch {
		case q.Abroad && !t.Abroad,
			q.Country != "" && !placeWordIn(spots, env.places, q.Country),
			q.City != "" && !placeWordIn(spots, env.places, q.City),
			who != nil && t.PersonDays == 0 && t.PersonChat == 0:
			continue
		}
		match = append(match, found{t, spots})
	}
	if !q.Asc {
		slices.Reverse(match)
	}
	res.Total = len(match)
	if q.After != "" {
		kept := match[:0]
		for _, m := range match {
			if (q.Asc && m.trip.Start > q.After) || (!q.Asc && m.trip.Start < q.After) {
				kept = append(kept, m)
			}
		}
		match = kept
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultTripLimit
	}
	limit = min(limit, maxTripLimit)
	page := match[:min(limit, len(match))]
	res.Remaining = len(match) - len(page)
	for _, m := range page {
		if q.Detail {
			if m.trip.DayRows, err = s.tripDays(env, m.trip, m.spots); err != nil {
				return TripsResult{}, err
			}
		}
		res.Trips = append(res.Trips, m.trip)
	}
	return res, nil
}

// personLabel names a person in an answer: its label, else 我 for the me person.
func personLabel(p *person) string {
	if p.Label == "" && p.Me {
		return "我"
	}
	return p.Label
}

// queryTrip is one trips row.
type queryTrip struct {
	id, start, end        string
	days, bridged, photos int
	maxKm                 float64
}

// tripsOverlapping reads the trips overlapping [from, to] ("" leaves that end
// open), oldest first.
func tripsOverlapping(db *sql.DB, from, to string) ([]queryTrip, error) {
	query := `SELECT trip_id, start_day, end_day, days, bridged_days, max_km, photos FROM trips WHERE 1 = 1`
	var args []any
	if to != "" {
		query += ` AND start_day <= ?`
		args = append(args, to)
	}
	if from != "" {
		query += ` AND end_day >= ?`
		args = append(args, from)
	}
	rows, err := db.Query(query+` ORDER BY start_day`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []queryTrip
	for rows.Next() {
		var r queryTrip
		if err := rows.Scan(&r.id, &r.start, &r.end, &r.days, &r.bridged, &r.maxKm, &r.photos); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// fillTrip is one trip with its places (contract §7.5 step 6), its
// companions (people.read) and, for who, the days he is in its photos and
// the private messages with his linked wxids (wechat.read; never for 我).
// spots are the trip days' day_spots rows.
func (s *Service) fillTrip(env *queryEnv, r queryTrip, who *person) (Trip, []spotTally, error) {
	t := Trip{TripRef: TripRef{Start: r.start, End: r.end}, Days: r.days, Bridged: r.bridged,
		Photos: r.photos, MaxKm: r.maxKm}
	db := s.c.Index.ReadDB()
	spots, err := spotsBetween(db, r.start, r.end)
	if err != nil {
		return t, nil, err
	}
	t.Place, t.CityTotal, t.Abroad = tripPlace(spots, env.places, env.country)
	if env.req.People {
		pairs, err := peopleBetween(db, r.start, r.end)
		if err != nil {
			return t, nil, err
		}
		t.Companions = countPeople(env.people, pairs)
		if who != nil {
			days := map[string]bool{}
			for _, p := range pairs {
				if env.people.canonical(p[1]) == who.ID {
					days[p[0]] = true
				}
			}
			t.PersonDays = len(days)
		}
	}
	if who != nil && env.req.Wechat {
		days := map[string]bool{}
		for _, wxid := range env.people.wxids(who.ID) {
			n, err := privateDays(db, wxid, r.start, r.end, days)
			if err != nil {
				return t, nil, err
			}
			t.PersonChat += n
		}
		t.PersonChatDays = len(days)
	}
	return t, spots, nil
}

// privateDays adds the days of [from, to] with a private message in the
// chat with wxid to days and returns those messages.
func privateDays(db *sql.DB, wxid, from, to string, days map[string]bool) (int, error) {
	rows, err := db.Query(`SELECT day, total FROM chat_days
		WHERE chat_id = ? AND kind = 'private' AND day BETWEEN ? AND ?`, wxid, from, to)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var day string
		var n int
		if err := rows.Scan(&day, &n); err != nil {
			return 0, err
		}
		days[day] = true
		total += n
	}
	return total, rows.Err()
}

// tripCity is one city of a trip's place text.
type tripCity struct {
	country, province, city, label string
	photos                         int
}

// tripPlace writes a trip's cities (contract §7.5 step 6): the distinct
// (Country, Province, City) of its named spots with a City, by photos desc
// then CityLabelIn(home); the text of the first tripCities, their count, and
// whether one of them is outside the home country. Each city follows its
// prefix (the country abroad, else the province) when the prefix differs
// from the previous city's; a prefix that already says the city ("北京市"
// for "北京") stands alone, as library's joinPlace writes it.
func tripPlace(spots []spotTally, places map[string]library.Place, home string) (text string, cities int, abroad bool) {
	byCity := map[[3]string]*tripCity{}
	for _, sp := range spots {
		p, ok := places[sp.key]
		if !ok || strings.TrimSpace(p.City) == "" {
			continue
		}
		k := [3]string{strings.TrimSpace(p.Country), strings.TrimSpace(p.Province), strings.TrimSpace(p.City)}
		c := byCity[k]
		if c == nil {
			c = &tripCity{country: k[0], province: k[1], city: k[2], label: p.CityLabelIn(home)}
			byCity[k] = c
		}
		c.photos += sp.photos
	}
	list := make([]*tripCity, 0, len(byCity))
	for _, c := range byCity {
		list = append(list, c)
		if home != "" && c.country != "" && c.country != home {
			abroad = true
		}
	}
	slices.SortFunc(list, func(a, b *tripCity) int {
		if a.photos != b.photos {
			return cmp.Compare(b.photos, a.photos)
		}
		return strings.Compare(a.label, b.label)
	})
	var parts []string
	prev := ""
	for _, c := range list[:min(tripCities, len(list))] {
		prefix := c.province
		if abroad && c.country != "" && c.country != home {
			prefix = c.country
		}
		part := c.city
		if prefix != "" && prefix != prev {
			if strings.HasPrefix(prefix, c.city) {
				part = prefix
			} else {
				part = prefix + "·" + c.city
			}
		}
		parts = append(parts, part)
		prev = prefix
	}
	return strings.Join(parts, "、"), len(list), abroad
}

// placeWordIn reports whether one of spots' named places has a Country,
// Province or City containing word (contract §7.12, list_trips).
func placeWordIn(spots []spotTally, places map[string]library.Place, word string) bool {
	for _, sp := range spots {
		if p, ok := places[sp.key]; ok &&
			(strings.Contains(p.Country, word) || strings.Contains(p.Province, word) || strings.Contains(p.City, word)) {
			return true
		}
	}
	return false
}

// tripDays is one row per calendar day of a trip: the City of its top
// named spot, its photos and (wechat.read) its messages; without wechat.read
// the WeChat column is not selected.
func (s *Service) tripDays(env *queryEnv, t Trip, spots []spotTally) ([]TripDay, error) {
	byDay := map[string][]spotTally{}
	for _, sp := range spots {
		byDay[sp.day] = append(byDay[sp.day], sp)
	}
	wx := "0" // the WeChat column only with wechat.read
	if env.req.Wechat {
		wx = "wx_total"
	}
	rows, err := s.c.Index.ReadDB().Query(`SELECT day, photo_shots, `+wx+` FROM days WHERE day BETWEEN ? AND ?`,
		t.Start, t.End)
	if err != nil {
		return nil, err
	}
	counts := map[string][2]int{}
	for rows.Next() {
		var day string
		var c [2]int
		if err := rows.Scan(&day, &c[0], &c[1]); err != nil {
			rows.Close()
			return nil, err
		}
		counts[day] = c
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var out []TripDay
	for d := t.Start; d != "" && d <= t.End; d = AddDays(d, 1) {
		row := TripDay{Day: d, Photos: counts[d][0], Wx: counts[d][1]}
		if p, ok := topPlace(byDay[d], env.places); ok {
			row.City = p.City
		}
		out = append(out, row)
	}
	return out, nil
}

// homeLabel is the home cell's city (TripsResult.Home): CityLabelIn the home
// country of the named place key with the most photos inside the cell (ties:
// the smaller key); "" without a home cell or a named key in it.
func (s *Service) homeLabel(env *queryEnv) (string, error) {
	cell, err := s.c.Index.Meta(MetaHomeCell)
	if err != nil || cell == "" {
		return "", err
	}
	rows, err := s.c.Index.ReadDB().Query(`SELECT place_key, sum(photos) FROM day_spots GROUP BY place_key`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	best, bestN := "", -1
	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			return "", err
		}
		if _, ok := env.places[key]; !ok || placeKeyCell(key) != cell {
			continue
		}
		if n > bestN || (n == bestN && key < best) {
			best, bestN = key, n
		}
	}
	if err := rows.Err(); err != nil || bestN < 0 {
		return "", err
	}
	return env.places[best].CityLabelIn(env.country), nil
}

// placeKeyCell is the 0.1° cell (Cell.Key) a place key ("lat,lon") falls in; ""
// for a malformed key.
func placeKeyCell(key string) string {
	a, b, ok := strings.Cut(key, ",")
	if !ok {
		return ""
	}
	lat, err1 := strconv.ParseFloat(a, 64)
	lon, err2 := strconv.ParseFloat(b, 64)
	if err1 != nil || err2 != nil {
		return ""
	}
	return CellOf(lat, lon).Key()
}
