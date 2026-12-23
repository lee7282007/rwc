package timeline

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// The query tests write the index row by row (contract §5.1), so each one
// states exactly the days, spots, people, chats and trips it reads; the
// builders that write these rows on the node are tested on their own.

const qsOwner = "u1"

// Synthetic people ids (people.id is a UUID on the node).
const (
	qsMom      = "a1111111-1111-4111-8111-111111111111"
	qsMomA     = "a2222222-2222-4222-8222-222222222222" // merged into qsMom, edited last
	qsMomB     = "a3333333-3333-4333-8333-333333333333" // merged into qsMom, edited first
	qsMomC     = "a4444444-4444-4444-8444-444444444444" // merged into qsMomB: a chain
	qsWife     = "b1111111-1111-4111-8111-111111111111"
	qsDaughter = "c1111111-1111-4111-8111-111111111111"
	qsMe       = "d1111111-1111-4111-8111-111111111111"
	qsHidden   = "e1111111-1111-4111-8111-111111111111"
)

// qsPlaces is a PlaceSource that counts its reads.
type qsPlaces struct {
	places map[string]library.Place
	reads  int
	err    error
}

func (p *qsPlaces) PlaceIndex() (map[string]library.Place, error) {
	p.reads++
	if p.err != nil {
		return nil, p.err
	}
	out := make(map[string]library.Place, len(p.places))
	for k, v := range p.places {
		out[k] = v
	}
	return out, nil
}

// querySeed is an index plus the stores the queries name things from.
type querySeed struct {
	t      *testing.T
	idx    *Index
	users  *personal.Store
	wc     *wechat.Store
	places *qsPlaces
	wechat WechatState // what Config.Wechat answers
	now    time.Time   // what Config.Now answers
	kicks  int
	svc    *Service
}

// newQuerySeed opens an empty index that reads as ready in Asia/Shanghai
// (home country 中国, home cell 31.2,121.5), with the Mac on New York time.
func newQuerySeed(t *testing.T) *querySeed {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	saved := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = saved })

	idx, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	users, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	wc, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wc.Close() })

	q := &querySeed{t: t, idx: idx, users: users, wc: wc, places: &qsPlaces{places: map[string]library.Place{}},
		now: time.Date(2026, 10, 9, 12, 0, 0, 0, shanghai)}
	q.wechat = WechatState{On: true, Store: wc}
	q.meta(MetaState, StateReady)
	q.meta(MetaHomeZone, "Asia/Shanghai")
	q.meta(MetaHomeCountry, "中国")
	q.meta(MetaHomeCell, "31.2,121.5")
	q.svc = NewService(Config{
		Index:  idx,
		Owner:  qsOwner,
		Home:   func() *time.Location { return shanghai },
		Users:  users,
		Places: q.places,
		Wechat: func() WechatState { return q.wechat },
		Kick:   func() { q.kicks++ },
		Now:    func() time.Time { return q.now },
	})
	return q
}

// req is a request of the node's owner with today 2026-10-09 and the given reads.
func qsReq(media, wx, people, calendar bool) Request {
	return Request{Owner: qsOwner, Today: "2026-10-09", Media: media, Wechat: wx, People: people, Calendar: calendar}
}

// qsAll is a request with every read permission.
var qsAll = qsReq(true, true, true, true)

func (q *querySeed) exec(query string, args ...any) {
	q.t.Helper()
	if _, err := q.idx.DB().Exec(query, args...); err != nil {
		q.t.Fatalf("%s: %v", query, err)
	}
}

func (q *querySeed) meta(key, value string) {
	q.t.Helper()
	q.exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
}

func (q *querySeed) source(name, state string, synced int64, note string) {
	q.t.Helper()
	q.exec(`INSERT OR REPLACE INTO sources (source, state, synced_at, note) VALUES (?, ?, ?, ?)`, name, state, synced, note)
}

// qsDay is a days row; shots defaults to photos, and mine nil leaves the
// wx_mine column NULL (self wxid unknown).
type qsDay struct {
	photos, shots, gps, transcripts, recordings, events int
	wx, private, group                                  int
	mine                                                *int
	trip                                                string
}

func (q *querySeed) day(day string, r qsDay) {
	q.t.Helper()
	if r.shots == 0 {
		r.shots = r.photos
	}
	var trip any
	if r.trip != "" {
		trip = r.trip
	}
	q.exec(`INSERT OR REPLACE INTO days (day, photo_items, photo_shots, gps_items, transcripts, recordings, events,
		wx_total, wx_private, wx_group, wx_mine, trip_id, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,1)`,
		day, r.photos, r.shots, r.gps, r.transcripts, r.recordings, r.events, r.wx, r.private, r.group, r.mine, trip)
}

func (q *querySeed) spot(day, key string, photos int) {
	q.t.Helper()
	q.exec(`INSERT INTO day_spots (day, place_key, photos) VALUES (?, ?, ?)`, day, key, photos)
}

func (q *querySeed) dayPerson(day, personID string, photos int) {
	q.t.Helper()
	q.exec(`INSERT INTO day_people (day, person_id, photos) VALUES (?, ?, ?)`, day, personID, photos)
}

func (q *querySeed) chatDay(chatID, day, kind string, total int, mine *int) {
	q.t.Helper()
	q.exec(`INSERT INTO chat_days (chat_id, day, kind, total, mine, first_at, last_at, segments, big_segments)
		VALUES (?, ?, ?, ?, ?, 0, 0, 1, 0)`, chatID, day, kind, total, mine)
}

func (q *querySeed) moment(id, day, endDay string) {
	q.t.Helper()
	q.exec(`INSERT INTO moments (moment_id, day, end_day, start_at, end_at, items, shots, videos, cover_id)
		VALUES (?, ?, ?, 0, 0, 1, 1, 0, 'cover')`, id, day, endDay)
}

func (q *querySeed) trip(start, end string, days, bridged, photos int, maxKm float64) {
	q.t.Helper()
	q.exec(`INSERT INTO trips (trip_id, start_day, end_day, days, bridged_days, max_km, photos) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"t:"+start, start, end, days, bridged, maxKm, photos)
}

func (q *querySeed) undated(month, chatID string, images int) {
	q.t.Helper()
	q.exec(`INSERT INTO undated_media (month, chat_id, images) VALUES (?, ?, ?)`, month, chatID, images)
}

func (q *querySeed) place(key string, p library.Place) {
	p.Key = key
	q.places.places[key] = p
}

// people writes one people change of the owner at the given time.
func (q *querySeed) people(at time.Time, c personal.PeopleChange) {
	q.t.Helper()
	if c.Kind == "" {
		c.Kind, c.Summary = "name", "测试"
	}
	if _, err := q.users.ApplyPeopleChange(qsOwner, at, c); err != nil {
		q.t.Fatal(err)
	}
}

// family writes the people most tests share: 妈妈 (three merged rows, one
// of them through a chain, linked to two wxids), 老婆, 女儿, 我 and a hidden
// person.
func (q *querySeed) family() {
	q.t.Helper()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	q.people(t0, personal.PeopleChange{Upsert: []personal.Person{
		{ID: qsMom, Aliases: []string{"妈妈"}},
		{ID: qsWife, Name: "测试老婆"},
		{ID: qsDaughter, Name: "测试女儿", Aliases: []string{"女儿"}},
		{ID: qsMe, Name: "测试我", IsMe: true},
		{ID: qsHidden, Name: "测试隐藏", Hidden: true},
	}})
	q.people(t0.Add(time.Hour), personal.PeopleChange{Upsert: []personal.Person{
		{ID: qsMomB, Name: "王秀兰", Aliases: []string{"妈"}, MergedInto: qsMom},
	}})
	q.people(t0.Add(2*time.Hour), personal.PeopleChange{Upsert: []personal.Person{
		{ID: qsMomA, Name: "测试妈妈", Aliases: []string{"老妈", "妈妈"}, MergedInto: qsMom},
		{ID: qsMomC, MergedInto: qsMomB},
	}})
	q.people(t0.Add(3*time.Hour), personal.PeopleChange{Kind: "link", Summary: "测试", Link: []personal.PersonLink{
		{PersonID: qsMomB, Kind: personal.LinkWechat, Ref: "wxid_test_mom"},
		{PersonID: qsMom, Kind: personal.LinkWechat, Ref: "wxid_test_mom2"},
		{PersonID: qsWife, Kind: personal.LinkPhoneContact, Ref: "12"},
	}})
}

func qsInt(n int) *int { return &n }
