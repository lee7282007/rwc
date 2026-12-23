package timeline

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lee7282007/rwc/server/library"
)

// list_days' activities (DaysQuery.Activity); every one given must hold.
const (
	ActPhotos     = "photos"
	ActChat       = "chat"
	ActPrivate    = "private_chat"
	ActGroup      = "group_chat"
	ActTranscript = "transcript"
	ActRecording  = "recording"
	ActEvent      = "event"
	ActAway       = "away"
	ActTrip       = "trip"
)

// DaysQuery is one list_days call.
type DaysQuery struct {
	Request
	From, To string   // resolved by MCP (defaults in §8.5)
	PersonID string   // D14
	Place    string   // §7.12: a day with a day_spots row of a matching place key
	ChatID   string   // resolved by MCP
	Activity []string // Act* values, all must hold
	Asc      bool
	Detail   bool
	Limit    int    // default 31, at most 100
	After    string // the previous page's last day
}

// DayRow is one day as list_days shows it (and get_day's summary line).
type DayRow struct {
	Day                             string
	None                            bool // no data from any source the Request may read (only listed without filters); a media-only request's WeChat-only day is None
	Trip                            *TripRef
	PhotoShots, Moments             int
	City                            string // CityLabelIn(home) of the day's top cell
	Wx                              WxCounts
	Transcripts, Recordings, Events int
	People                          []string      // labels, by photos desc
	Chat                            *DayChat      // DaysQuery.ChatID
	Person                          *PersonDay    // DaysQuery.PersonID
	TopChats                        []ChatCount   // Detail: 2
	MomentList                      []MomentBrief // Detail
}

// DayChat is one chat on one day as list_days chat= shows it (built from
// Task 4's chat_days row, which is the type ChatDay).
type DayChat struct {
	Name, Kind      string
	Total           int
	Mine            *int
	Big, Small      int // segments touching the day with >= BigSegment / fewer messages
	FirstAt, LastAt int64
}

// PersonDay is one person on one day as list_days person= shows it.
type PersonDay struct {
	Label               string
	PhotoShots, Moments int
	Private             int // private messages with his linked wxids that day (Request.Wechat)
	PrivateMine         *int
}

// MomentBrief is one moment of a day in list_days detail.
type MomentBrief struct {
	StartAt int64
	Place   string // LabelIn(home) of its place key, else ""
	Shots   int
}

// DaysResult is list_days' answer.
type DaysResult struct {
	Status        Status
	Coverage      CoverageInfo
	Rows          []DayRow
	Remaining     int    // matching days after this page
	UnbuiltBefore string // D5, §2 item 19: set only for a Request with Wechat, while building, when the range reaches an unbuilt month (exactly when Coverage.Wechat.Partial, contract §14.6 P13); days of this month and earlier are not listed. Value: min(PrevMonth(wechat_done_from), MonthOf(resolved To)); MonthOf(resolved To) when wechat_done_from is "" (then no day is listed). "" otherwise
}

// list_days' page and detail sizes (contract §8.5).
const (
	daysDefaultLimit = 31
	daysMaxLimit     = 100
	daysTopChats     = 2
)

// Days answers list_days (contract §6.7.9, §8.5): every day of the range
// without filters (days without readable data as None), else only the days
// every filter holds on; newest first unless Asc, one page after After.
// While a build runs, a request that reads WeChat does not list the days of
// months the build has not reached (UnbuiltBefore); a media-only one does.
func (s *Service) Days(q DaysQuery) (DaysResult, error) {
	if err := s.ownerErr(q.Request); err != nil {
		return DaysResult{}, err
	}
	for _, a := range q.Activity {
		if !daysActivity(a) {
			return DaysResult{}, fmt.Errorf("timeline: unknown activity %q", a)
		}
	}
	from, to, allTime, err := s.resolveRange(q.Request, q.From, q.To)
	if err != nil {
		return DaysResult{}, err
	}
	env, err := s.newEnv(q.Request)
	if err != nil {
		return DaysResult{}, err
	}
	res := DaysResult{Status: env.st}
	if res.Coverage, err = s.coverageIn(env, from, to, allTime); err != nil {
		return DaysResult{}, err
	}
	res.UnbuiltBefore = daysUnbuiltBefore(env, res.Coverage.Wechat.Partial, to)
	v := s.newDaysView(env)
	stored, err := v.storedDays(from, to)
	if err != nil {
		return DaysResult{}, err
	}
	days, err := v.matching(q, from, to, stored)
	if err != nil {
		return DaysResult{}, err
	}
	days = daysOrdered(days, res.UnbuiltBefore, q.Asc, q.After)
	limit := q.Limit
	if limit <= 0 {
		limit = daysDefaultLimit
	}
	page := days[:min(limit, daysMaxLimit, len(days))]
	res.Remaining = len(days) - len(page)
	if len(page) == 0 {
		return res, nil
	}
	lo, hi := page[0], page[len(page)-1]
	if lo > hi {
		lo, hi = hi, lo
	}
	if err := v.load(lo, hi); err != nil {
		return DaysResult{}, err
	}
	for _, d := range page {
		row, err := v.row(d, stored[d], q)
		if err != nil {
			return DaysResult{}, err
		}
		res.Rows = append(res.Rows, row)
	}
	return res, nil
}

// daysActivity reports whether a is one of the Act* values.
func daysActivity(a string) bool {
	switch a {
	case ActPhotos, ActChat, ActPrivate, ActGroup, ActTranscript, ActRecording, ActEvent, ActAway, ActTrip:
		return true
	}
	return false
}

// daysUnbuiltBefore is DaysResult.UnbuiltBefore (D5, contract §2 item 19):
// while a build runs, a month older than wechat_done_from (every month while
// it is "") has no WeChat rows yet, so a request that reads WeChat does not
// list its days. partial is the range's Coverage.Wechat.Partial (contract
// §14.6 P13), which also holds for an open range that starts at the oldest
// built day.
func daysUnbuiltBefore(env *queryEnv, partial bool, to string) string {
	if !env.req.Wechat || !partial {
		return ""
	}
	if env.gate.doneFrom == "" {
		return MonthOf(to)
	}
	return min(PrevMonth(env.gate.doneFrom), MonthOf(to))
}

// daysOrdered drops the days of months up to cut and the days on the far
// side of after, and sorts the rest (newest first unless asc).
func daysOrdered(days []string, cut string, asc bool, after string) []string {
	out := make([]string, 0, len(days))
	for _, d := range days {
		switch {
		case cut != "" && MonthOf(d) <= cut:
		case after != "" && asc && d <= after:
		case after != "" && !asc && d >= after:
		default:
			out = append(out, d)
		}
	}
	slices.Sort(out)
	if !asc {
		slices.Reverse(out)
	}
	return out
}

// daysStored is one days row as Days and Day read it; a day without a row
// reads as the zero value.
type daysStored struct {
	photoItems, photoShots, moments int
	away                            sql.NullInt64
	tripID                          sql.NullString
	wxTotal, wxPrivate, wxGroup     int
	wxMine                          sql.NullInt64
	wxPrivateChats, wxGroupChats    int
	transcripts, recordings, events int
}

// readable reports whether the day holds data of a source req may read.
func (d daysStored) readable(req Request) bool {
	return (req.Media && (d.photoItems > 0 || d.transcripts > 0 || d.recordings > 0)) ||
		(req.Wechat && d.wxTotal > 0) || (req.Calendar && d.events > 0)
}

// holds reports whether activity a holds on the day; never for a source
// req may not read.
func (d daysStored) holds(a string, req Request) bool {
	switch a {
	case ActPhotos:
		return req.Media && d.photoItems > 0
	case ActChat:
		return req.Wechat && d.wxTotal > 0
	case ActPrivate:
		return req.Wechat && d.wxPrivate > 0
	case ActGroup:
		return req.Wechat && d.wxGroup > 0
	case ActTranscript:
		return req.Media && d.transcripts > 0
	case ActRecording:
		return req.Media && d.recordings > 0
	case ActEvent:
		return req.Calendar && d.events > 0
	case ActAway:
		return req.Media && d.away.Valid && d.away.Int64 == 1
	case ActTrip:
		return req.Media && d.tripID.Valid && d.tripID.String != ""
	}
	return false
}

// wx is the day's WeChat counts (contract §7.3 step 5).
func (d daysStored) wx(unbuilt bool) WxCounts {
	return WxCounts{Total: d.wxTotal, Private: d.wxPrivate, Group: d.wxGroup, PrivateChats: d.wxPrivateChats,
		GroupChats: d.wxGroupChats, Mine: daysOptInt(d.wxMine), Unbuilt: unbuilt}
}

// daysOptInt is n as an *int; nil for NULL.
func daysOptInt(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

// daysView is what one Days or Day answer reads once: the query's
// environment (Task 6), the rows' spots and people, the trips over them,
// and the chat names asked so far.
type daysView struct {
	s      *Service
	env    *queryEnv
	db     *sql.DB
	trips  []TripRef
	spots  map[string][]spotTally    // day → its day_spots rows (load)
	people map[string]map[string]int // day → people.id → photos (load, people.read)
	names  map[string]string         // chat id → name (D12)
}

func (s *Service) newDaysView(env *queryEnv) *daysView {
	return &daysView{s: s, env: env, db: s.c.Index.ReadDB(), spots: map[string][]spotTally{},
		people: map[string]map[string]int{}, names: map[string]string{}}
}

// storedDays reads the days rows of [from, to].
func (v *daysView) storedDays(from, to string) (map[string]daysStored, error) {
	rows, err := v.db.Query(`SELECT day, photo_items, photo_shots, moments, away, trip_id,
		wx_total, wx_private, wx_group, wx_mine, wx_private_chats, wx_group_chats,
		transcripts, recordings, events FROM days WHERE day BETWEEN ? AND ?`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]daysStored{}
	for rows.Next() {
		var day string
		var d daysStored
		if err := rows.Scan(&day, &d.photoItems, &d.photoShots, &d.moments, &d.away, &d.tripID,
			&d.wxTotal, &d.wxPrivate, &d.wxGroup, &d.wxMine, &d.wxPrivateChats, &d.wxGroupChats,
			&d.transcripts, &d.recordings, &d.events); err != nil {
			return nil, err
		}
		out[day] = d
	}
	return out, rows.Err()
}

// matching is every calendar day of [from, to] without filters, else the
// days with a days row on which every filter holds (unsorted).
func (v *daysView) matching(q DaysQuery, from, to string, stored map[string]daysStored) ([]string, error) {
	if q.PersonID == "" && q.Place == "" && q.ChatID == "" && len(q.Activity) == 0 {
		var all []string
		for d := from; d != "" && d <= to; d = AddDays(d, 1) {
			all = append(all, d)
		}
		return all, nil
	}
	var sets []map[string]bool
	if q.PersonID != "" {
		set, err := v.personDays(q.PersonID, from, to)
		if err != nil {
			return nil, err
		}
		sets = append(sets, set)
	}
	if q.Place != "" {
		set, err := v.placeDays(q.Place, from, to)
		if err != nil {
			return nil, err
		}
		sets = append(sets, set)
	}
	if q.ChatID != "" {
		set, err := v.chatDays(q.ChatID, from, to)
		if err != nil {
			return nil, err
		}
		sets = append(sets, set)
	}
	var out []string
	for d, st := range stored {
		ok := true
		for _, set := range sets {
			ok = ok && set[d]
		}
		for _, a := range q.Activity {
			ok = ok && st.holds(a, v.env.req)
		}
		if ok {
			out = append(out, d)
		}
	}
	return out, nil
}

// personDays is the days of [from, to] with the person in a photo
// (media.read; a merged member's rows count) or a private message with one
// of his linked wxids (wechat.read, D14; never for 我). An unknown or hidden
// person, or a request without people.read, has none.
func (v *daysView) personDays(id, from, to string) (map[string]bool, error) {
	set := map[string]bool{}
	p := v.env.people.get(id)
	if p == nil || p.Hidden {
		return set, nil
	}
	if v.env.req.Media {
		pairs, err := peopleBetween(v.db, from, to)
		if err != nil {
			return nil, err
		}
		for _, pr := range pairs {
			if v.env.people.get(pr[1]) == p {
				set[pr[0]] = true
			}
		}
	}
	if v.env.req.Wechat && !p.Me {
		for _, wxid := range p.Wxids {
			if _, err := privateDays(v.db, wxid, from, to, set); err != nil {
				return nil, err
			}
		}
	}
	return set, nil
}

// placeDays is the days of [from, to] with a photo at a place whose names
// hold word (contract §7.12); none without media.read.
func (v *daysView) placeDays(word, from, to string) (map[string]bool, error) {
	set := map[string]bool{}
	if !v.env.req.Media {
		return set, nil
	}
	keys := placeKeysMatching(v.env.places, word)
	if len(keys) == 0 {
		return set, nil
	}
	spots, err := spotsBetween(v.db, from, to)
	if err != nil {
		return nil, err
	}
	for _, sp := range spots {
		if keys[sp.key] {
			set[sp.day] = true
		}
	}
	return set, nil
}

// chatDays is the days of [from, to] with a message in chatID; none
// without wechat.read.
func (v *daysView) chatDays(chatID, from, to string) (map[string]bool, error) {
	set := map[string]bool{}
	if !v.env.req.Wechat {
		return set, nil
	}
	rows, err := v.db.Query(`SELECT day FROM chat_days WHERE chat_id = ? AND day BETWEEN ? AND ?`, chatID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var day string
		if err := rows.Scan(&day); err != nil {
			return nil, err
		}
		set[day] = true
	}
	return set, rows.Err()
}

// placeKeysMatching is the place keys whose names hold word (contract
// §7.12): the six fields and the case-sensitive test of search_photos
// place=, so its handle finds the same photos. A blank word matches nothing.
func placeKeysMatching(places map[string]library.Place, word string) map[string]bool {
	out := map[string]bool{}
	word = strings.TrimSpace(word)
	if word == "" {
		return out
	}
	for key, p := range places {
		if strings.Contains(strings.Join([]string{p.Country, p.Province, p.City, p.District, p.Name, p.POI}, " "), word) {
			out[key] = true
		}
	}
	return out
}

// load reads what the rows of [lo, hi] share, with media.read only: their
// spots, the people in their photos (people.read) and the trips over them.
func (v *daysView) load(lo, hi string) error {
	if !v.env.req.Media {
		return nil
	}
	spots, err := spotsBetween(v.db, lo, hi)
	if err != nil {
		return err
	}
	for _, sp := range spots {
		v.spots[sp.day] = append(v.spots[sp.day], sp)
	}
	if v.env.req.People {
		rows, err := v.db.Query(`SELECT day, person_id, photos FROM day_people WHERE day BETWEEN ? AND ?`, lo, hi)
		if err != nil {
			return err
		}
		for rows.Next() {
			var day, id string
			var n int
			if err := rows.Scan(&day, &id, &n); err != nil {
				rows.Close()
				return err
			}
			if v.people[day] == nil {
				v.people[day] = map[string]int{}
			}
			v.people[day][id] += n
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	trips, err := tripsOverlapping(v.db, lo, hi)
	if err != nil {
		return err
	}
	for _, t := range trips {
		tripSpots, err := spotsBetween(v.db, t.start, t.end)
		if err != nil {
			return err
		}
		place, _, abroad := tripPlace(tripSpots, v.env.places, v.env.country)
		v.trips = append(v.trips, TripRef{Start: t.start, End: t.end, Place: place, Abroad: abroad})
	}
	return nil
}

// tripOf is the loaded trip holding day, or nil.
func (v *daysView) tripOf(day string) *TripRef {
	for _, t := range v.trips {
		if t.Start <= day && day <= t.End {
			ref := t
			return &ref
		}
	}
	return nil
}

// labels names the listed persons of counts (people.id → photos; a merged
// member counts with its canonical person), most photos first, then label.
// Hidden persons and 我 are left out (D13).
func (v *daysView) labels(counts map[string]int) []string {
	sums := map[*person]int{}
	for id, n := range counts {
		if p := v.env.people.get(id); p.listed() {
			sums[p] += n
		}
	}
	list := make([]*person, 0, len(sums))
	for p := range sums {
		list = append(list, p)
	}
	slices.SortFunc(list, func(a, b *person) int {
		if sums[a] != sums[b] {
			return cmp.Compare(sums[b], sums[a])
		}
		if c := strings.Compare(a.Label, b.Label); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	var out []string
	for _, p := range list {
		out = append(out, p.Label)
	}
	return out
}

// chatName is a chat's name (D12), asked once per answer.
func (v *daysView) chatName(chatID string) (string, error) {
	if name, ok := v.names[chatID]; ok {
		return name, nil
	}
	names, err := v.s.chatNames([]string{chatID})
	if err != nil {
		return "", err
	}
	v.names[chatID] = names[chatID]
	return names[chatID], nil
}

// row is the day as list_days and get_day's summary show it; each part
// only with its permission (spec §4.4 "行内各部分按来源过滤").
func (v *daysView) row(day string, d daysStored, q DaysQuery) (DayRow, error) {
	req := v.env.req
	r := DayRow{Day: day, None: !d.readable(req)}
	if req.Media {
		r.PhotoShots, r.Moments, r.Transcripts, r.Recordings = d.photoShots, d.moments, d.transcripts, d.recordings
		r.Trip = v.tripOf(day)
		if p, ok := topPlace(v.spots[day], v.env.places); ok {
			r.City = p.CityLabelIn(v.env.country)
		}
		r.People = v.labels(v.people[day])
	}
	if req.Wechat {
		r.Wx = d.wx(v.env.gate.unbuilt(MonthOf(day)))
	}
	if req.Calendar {
		r.Events = d.events
	}
	var err error
	if q.ChatID != "" && req.Wechat {
		if r.Chat, err = v.dayChat(q.ChatID, day); err != nil {
			return DayRow{}, err
		}
	}
	if q.PersonID != "" {
		if r.Person, err = v.personDay(q.PersonID, day); err != nil {
			return DayRow{}, err
		}
	}
	if q.Detail && req.Wechat {
		if r.TopChats, err = v.s.topChats(daySpan{start: day, end: day}, daysTopChats); err != nil {
			return DayRow{}, err
		}
	}
	if q.Detail && req.Media {
		if r.MomentList, err = v.momentBriefs(day); err != nil {
			return DayRow{}, err
		}
	}
	return r, nil
}

// dayChat is chatID's chat_days row of day, or nil.
func (v *daysView) dayChat(chatID, day string) (*DayChat, error) {
	var c DayChat
	var mine sql.NullInt64
	var segments int
	err := v.db.QueryRow(`SELECT kind, total, mine, first_at, last_at, segments, big_segments
		FROM chat_days WHERE chat_id = ? AND day = ?`, chatID, day).
		Scan(&c.Kind, &c.Total, &mine, &c.FirstAt, &c.LastAt, &segments, &c.Big)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.Mine, c.Small = daysOptInt(mine), segments-c.Big
	if c.Name, err = v.chatName(chatID); err != nil {
		return nil, err
	}
	return &c, nil
}

// personDay is the person's photos and moments (media.read) and private
// messages (wechat.read, never for 我) on day; nil for an unknown or
// hidden person.
func (v *daysView) personDay(id, day string) (*PersonDay, error) {
	p := v.env.people.get(id)
	if p == nil || p.Hidden {
		return nil, nil
	}
	pd := &PersonDay{Label: personLabel(p)}
	if v.env.req.Media {
		for pid, n := range v.people[day] {
			if v.env.people.get(pid) == p {
				pd.PhotoShots += n
			}
		}
		rows, err := v.db.Query(`SELECT mp.moment_id, mp.person_id FROM moments m
			JOIN moment_people mp ON mp.moment_id = m.moment_id WHERE m.day <= ? AND m.end_day >= ?`, day, day)
		if err != nil {
			return nil, err
		}
		with := map[string]bool{}
		for rows.Next() {
			var mid, pid string
			if err := rows.Scan(&mid, &pid); err != nil {
				rows.Close()
				return nil, err
			}
			if v.env.people.get(pid) == p {
				with[mid] = true
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		pd.Moments = len(with)
	}
	if v.env.req.Wechat && !p.Me {
		mine, known := 0, true
		for _, wxid := range p.Wxids {
			var total int
			var m sql.NullInt64
			err := v.db.QueryRow(`SELECT total, mine FROM chat_days WHERE chat_id = ? AND day = ? AND kind = 'private'`,
				wxid, day).Scan(&total, &m)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			pd.Private += total
			if m.Valid {
				mine += int(m.Int64)
			} else {
				known = false
			}
		}
		if pd.Private > 0 && known {
			pd.PrivateMine = &mine
		}
	}
	return pd, nil
}

// momentBriefs is the moments touching day, by start.
func (v *daysView) momentBriefs(day string) ([]MomentBrief, error) {
	rows, err := v.db.Query(`SELECT start_at, place_key, shots FROM moments
		WHERE day <= ? AND end_day >= ? ORDER BY start_at, moment_id`, day, day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MomentBrief
	for rows.Next() {
		var m MomentBrief
		var key string
		if err := rows.Scan(&m.StartAt, &key, &m.Shots); err != nil {
			return nil, err
		}
		if p, ok := v.env.places[key]; ok {
			m.Place = p.LabelIn(v.env.country)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
