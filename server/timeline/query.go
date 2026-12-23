package timeline

import (
	"database/sql"
	"strings"

	"github.com/lee7282007/rwc/server/library"
)

// Request is what every query carries: the token's account and its read
// permissions, and today's date in the home zone (the MCP clock).
type Request struct {
	Owner    string
	Today    string // "2006-01-02"
	Media    bool   // media.read
	Wechat   bool   // wechat.read
	People   bool   // people.read
	Calendar bool   // calendar.read
}

type NameCount struct {
	Name  string
	Count int
}

// WxCounts are WeChat totals over a day or a range.
type WxCounts struct {
	Total, Private, Group    int
	PrivateChats, GroupChats int  // chats with a message (a day: that day; a range: distinct over the range)
	Mine                     *int // nil when the self wxid was unknown for any counted day
	Unbuilt                  bool // part of the span is in months the build has not reached (D5)
}

type ChatCount struct {
	ChatID, Name, Kind string // Name per D12; Kind wechat.ChatPrivate|ChatGroup|ChatSelf
	Total              int
	Mine               *int
}

type DayCount struct {
	Day   string
	Count int
}

// TripRef names a trip in another answer.
type TripRef struct {
	Start, End string
	Place      string // contract §7.5 step 6, at most 5 cities
	Abroad     bool
}

// Trip is one trip with what list_trips and the overview show.
type Trip struct {
	TripRef
	Days, Bridged, Photos int
	MaxKm                 float64
	CityTotal             int         // distinct cities over the trip (§7.5 step 6)
	Companions            []NameCount // people (not me, not hidden) by days in the trip's photos; needs Request.People
	PersonDays            int         // TripQuery.PersonID: days he is in the trip's photos
	PersonChat            int         // TripQuery.PersonID linked + Request.Wechat: private messages with him during the trip
	PersonChatDays        int
	DayRows               []TripDay // TripQuery.Detail
}

type TripDay struct {
	Day, City  string // City: Place.City of the day's top cell
	Photos, Wx int
}

// ownerErr refuses a query from another account (contract §6.7.9).
func (s *Service) ownerErr(req Request) error {
	if req.Owner != s.c.Owner {
		return ErrOtherAccount
	}
	return nil
}

// wechatGate is the WeChat build state one query reads (D5): while the
// index is building, a month before doneFrom, or any month while doneFrom
// is "", has not been reached by the WeChat build.
type wechatGate struct {
	building bool
	doneFrom string
}

func gateOf(st Status) wechatGate {
	return wechatGate{building: st.State != StateReady, doneFrom: st.DoneFrom}
}

// unbuilt reports a month ("2006-01") the WeChat build has not reached.
func (g wechatGate) unbuilt(month string) bool {
	return g.building && (g.doneFrom == "" || month < g.doneFrom)
}

// liveSpan is a source's first and last day with data in the days table:
// the first_day and last_day contract §7.9 defines, read live, so they are
// current while a build is running.
type liveSpan struct{ first, last string }

// dayColumns is each dated source's days column: a day has the source's
// data when its column is > 0 (contract §7.9).
var dayColumns = map[string]string{SourcePhoto: "photo_items", SourceWechat: "wx_total",
	SourceTranscript: "transcripts", SourceRecording: "recordings", SourceCalendar: "events"}

// readLiveSpans reads the spans of sources (dated Source* names) in one
// pass over days; it selects no other source's column.
func readLiveSpans(db *sql.DB, sources []string) (map[string]liveSpan, error) {
	out := map[string]liveSpan{}
	if len(sources) == 0 {
		return out, nil
	}
	var cols []string
	for _, src := range sources {
		c := dayColumns[src]
		cols = append(cols, "coalesce(min(CASE WHEN "+c+" > 0 THEN day END), '')",
			"coalesce(max(CASE WHEN "+c+" > 0 THEN day END), '')")
	}
	v := make([]string, len(cols))
	dest := make([]any, len(cols))
	for i := range v {
		dest[i] = &v[i]
	}
	if err := db.QueryRow(`SELECT ` + strings.Join(cols, ", ") + ` FROM days`).Scan(dest...); err != nil {
		return nil, err
	}
	for i, src := range sources {
		out[src] = liveSpan{v[2*i], v[2*i+1]}
	}
	return out, nil
}

// readableSources lists the dated sources req may read.
func readableSources(req Request) []string {
	var out []string
	if req.Media {
		out = append(out, SourcePhoto, SourceTranscript, SourceRecording)
	}
	if req.Wechat {
		out = append(out, SourceWechat)
	}
	if req.Calendar {
		out = append(out, SourceCalendar)
	}
	return out
}

// rangeOf is a query's [from, to] (contract §7.1) over the sources' spans:
// from "" is the earliest first day among the sources req may read
// (req.Today when none), to "" is req.Today; allTime when both were "". A
// defaulted end never lands on the wrong side of the given one: it takes
// the given one's value.
func rangeOf(req Request, spans map[string]liveSpan, from, to string) (string, string, bool) {
	allTime := from == "" && to == ""
	gotFrom, gotTo := from != "", to != ""
	if !gotFrom {
		from = req.Today
		for _, src := range readableSources(req) {
			if f := spans[src].first; f != "" && f < from {
				from = f
			}
		}
	}
	if !gotTo {
		to = req.Today
	}
	switch {
	case from <= to:
	case gotFrom && !gotTo:
		to = from
	case gotTo && !gotFrom:
		from = to
	}
	return from, to, allTime
}

// resolveRange is a query's resolved range (contract §7.1, rangeOf), with
// the sources' first days read live from the days table.
func (s *Service) resolveRange(req Request, from, to string) (rf, rt string, allTime bool, err error) {
	spans, err := readLiveSpans(s.c.Index.ReadDB(), readableSources(req))
	if err != nil {
		return "", "", false, err
	}
	rf, rt, allTime = rangeOf(req, spans, from, to)
	return rf, rt, allTime, nil
}

// queryEnv is what one query reads once: the build state, the people
// (with people.read) and the place names (with media.read).
type queryEnv struct {
	req     Request
	st      Status
	gate    wechatGate
	people  *peopleBook              // never nil; empty without Request.People
	places  map[string]library.Place // never nil; empty without Request.Media
	country string                   // meta home_country ("" unknown); read with Request.Media
}

// newEnv reads a query's environment. The caller has checked the owner.
func (s *Service) newEnv(req Request) (*queryEnv, error) {
	st := s.Status()
	env := &queryEnv{req: req, st: st, gate: gateOf(st), people: emptyBook(), places: map[string]library.Place{}}
	var err error
	if req.People {
		if env.people, err = s.people(); err != nil {
			return nil, err
		}
	}
	if req.Media {
		env.places = s.placeIndex()
		if env.country, err = s.homeCountry(); err != nil {
			return nil, err
		}
	}
	return env, nil
}

// spotTally is one day_spots row.
type spotTally struct {
	day, key string
	photos   int
}

// spotsBetween reads the day_spots rows of [from, to].
func spotsBetween(db *sql.DB, from, to string) ([]spotTally, error) {
	rows, err := db.Query(`SELECT day, place_key, photos FROM day_spots WHERE day BETWEEN ? AND ?`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []spotTally
	for rows.Next() {
		var r spotTally
		if err := rows.Scan(&r.day, &r.key, &r.photos); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// peopleBetween reads the (day, person_id) pairs of day_people in [from, to].
func peopleBetween(db *sql.DB, from, to string) ([][2]string, error) {
	rows, err := db.Query(`SELECT day, person_id FROM day_people WHERE day BETWEEN ? AND ?`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var r [2]string
		if err := rows.Scan(&r[0], &r[1]); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
