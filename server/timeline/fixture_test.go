package timeline

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// fixtureOwner is the node owner's account in the timeline tests (a real-shaped UUID).
const fixtureOwner = "3f2b8c1e-7a4d-4e21-9b6f-0c5d8e7a1b23"

// fixtureEpoch is the fixture clock's start; every Config.Now call moves it one second.
var fixtureEpoch = time.Date(2026, 10, 9, 2, 0, 0, 0, time.UTC)

// fakePeopleSource stands in for the faces runtime.
type fakePeopleSource struct {
	byPhoto  map[string][]string
	progress PeopleProgress
	err      error
	calls    int // NamedPeopleByPhoto calls
}

func (f *fakePeopleSource) NamedPeopleByPhoto(owner string) (map[string][]string, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	out := make(map[string][]string, len(f.byPhoto))
	for id, people := range f.byPhoto {
		out[id] = append([]string(nil), people...)
	}
	return out, nil
}

func (f *fakePeopleSource) PeopleProgress() PeopleProgress { return f.progress }

// fakePlaces stands in for library.Service.PlaceIndex.
type fakePlaces struct {
	places map[string]library.Place
	err    error
}

func (f *fakePlaces) PlaceIndex() (map[string]library.Place, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.places, nil
}

// flakyMainDB is the main database with the reads named in fail failing
// ("LibraryPhotos", "BurstReps", "TranscriptStats", "ListRecordings").
type flakyMainDB struct {
	*database.DB
	fail map[string]error
}

func (f *flakyMainDB) LibraryPhotos() ([]*model.Photo, error) {
	if err := f.fail["LibraryPhotos"]; err != nil {
		return nil, err
	}
	return f.DB.LibraryPhotos()
}

func (f *flakyMainDB) BurstReps() (map[string]string, error) {
	if err := f.fail["BurstReps"]; err != nil {
		return nil, err
	}
	return f.DB.BurstReps()
}

func (f *flakyMainDB) TranscriptStats() ([]database.TranscriptStat, error) {
	if err := f.fail["TranscriptStats"]; err != nil {
		return nil, err
	}
	return f.DB.TranscriptStats()
}

func (f *flakyMainDB) ListRecordings(owner string) ([]*model.Recording, error) {
	if err := f.fail["ListRecordings"]; err != nil {
		return nil, err
	}
	return f.DB.ListRecordings(owner)
}

// tlFixture is a timeline index over a real main database, people store and
// WeChat store, with fake people and place sources. The home zone is
// Asia/Shanghai and time.Local is America/New_York for the test. The index
// has had FullReset(ReasonNew); fx.b is its Builder.
type tlFixture struct {
	t      *testing.T
	home   *time.Location
	idx    *Index
	db     *database.DB
	main   *flakyMainDB
	users  *personal.Store
	wc     *wechat.Store
	people *fakePeopleSource
	places *fakePlaces
	wx     WechatState // what Config.Wechat returns
	cfg    Config
	b      *Builder
	tick   atomic.Int64
}

func newTLFixture(t *testing.T) *tlFixture {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	oldLocal := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = oldLocal })
	fx := &tlFixture{t: t}
	if fx.home, err = time.LoadLocation("Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	if fx.idx, err = Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fx.idx.Close() })
	if fx.db, err = database.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fx.db.Close() })
	if fx.users, err = personal.Open(fx.db.SQL()); err != nil {
		t.Fatal(err)
	}
	if fx.wc, err = wechat.OpenStore(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fx.wc.Close() })
	fx.people = &fakePeopleSource{byPhoto: map[string][]string{}, progress: PeopleProgress{Available: true, Enabled: true, Ready: true}}
	fx.places = &fakePlaces{places: map[string]library.Place{}}
	fx.main = &flakyMainDB{DB: fx.db, fail: map[string]error{}}
	fx.wx = WechatState{On: true, Store: fx.wc}
	fx.cfg = Config{Index: fx.idx, Owner: fixtureOwner, Home: func() *time.Location { return fx.home }, DB: fx.main,
		People: fx.people, Users: fx.users, Places: fx.places, Wechat: func() WechatState { return fx.wx }, Now: fx.now}
	fx.b = NewBuilder(fx.cfg)
	if err := fx.b.FullReset(ReasonNew); err != nil {
		t.Fatal(err)
	}
	return fx
}

// now is the fixture clock: the next second after fixtureEpoch.
func (fx *tlFixture) now() time.Time {
	return fixtureEpoch.Add(time.Duration(fx.tick.Add(1)) * time.Second)
}

// local is "2006-01-02 15:04" in the home zone.
func (fx *tlFixture) local(s string) time.Time {
	fx.t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04", s, fx.home)
	if err != nil {
		fx.t.Fatal(err)
	}
	return at
}

// photoOpt changes a photo before addPhoto stores it.
type photoOpt func(*model.Photo)

func photoGPS(lat, lon float64) photoOpt {
	return func(p *model.Photo) { p.Latitude, p.Longitude = &lat, &lon }
}

func photoVideo() photoOpt {
	return func(p *model.Photo) { p.MimeType, p.Filename = "video/quicktime", p.ID+".mov" }
}

func photoChecksum(sum string) photoOpt { return func(p *model.Photo) { p.Checksum = sum } }

// photoAsset sets the phone's asset id ("<id>#live" marks a Live Photo motion clip).
func photoAsset(id string) photoOpt { return func(p *model.Photo) { p.ClientAssetID = id } }

// addPhoto stores a library photo of the owner (image/heic, checksum "sum-<id>").
func (fx *tlFixture) addPhoto(id string, at time.Time, opts ...photoOpt) {
	fx.t.Helper()
	p := &model.Photo{ID: id, Filename: id + ".heic", MimeType: "image/heic", Size: 1, TakenAt: &at,
		Checksum: "sum-" + id, DeviceID: "d1", ClientAssetID: id, OwnerUserID: fixtureOwner}
	for _, o := range opts {
		o(p)
	}
	if err := fx.db.CreatePhoto(p); err != nil {
		fx.t.Fatal(err)
	}
}

// addMessage stores one WeChat message (text "x").
func (fx *tlFixture) addMessage(chatID string, localID int64, sender string, at time.Time, kind string) {
	fx.t.Helper()
	if _, err := fx.wc.InsertMessages([]wechat.Message{{ChatID: chatID, LocalID: localID, Sender: sender,
		SentAt: at, Kind: kind, Text: "x"}}); err != nil {
		fx.t.Fatal(err)
	}
}

// refresh runs fx.b.RefreshPhotos and fails the test on an error.
func (fx *tlFixture) refresh(rehome bool) RefreshReport {
	fx.t.Helper()
	rep, err := fx.b.RefreshPhotos(context.Background(), rehome)
	if err != nil {
		fx.t.Fatalf("RefreshPhotos: %v", err)
	}
	return rep
}

// tlDay is one days row as the tests read it; nullable columns are pointers.
type tlDay struct {
	Day                                               string
	PhotoItems, PhotoShots, Videos, Moments, GPSItems int
	Away                                              *int64
	AwayKm                                            *float64
	TripID                                            string // "" for NULL
	WxTotal, WxPrivate, WxGroup                       int
	WxMine, WxPrivateMine, WxGroupMine                *int64
	WxPrivateChats, WxGroupChats                      int
	Transcripts, Recordings, Events                   int
	EventsAt                                          int64
	PhotoFP                                           string
	UpdatedAt                                         int64
}

// day reads one days row; ok is false when there is none.
func (fx *tlFixture) day(d string) (tlDay, bool) {
	fx.t.Helper()
	var r tlDay
	var away, wxMine, wxPrivateMine, wxGroupMine sql.NullInt64
	var awayKm sql.NullFloat64
	var trip sql.NullString
	err := fx.idx.DB().QueryRow(`SELECT day, photo_items, photo_shots, videos, moments, gps_items, away, away_km, trip_id,
		wx_total, wx_private, wx_group, wx_mine, wx_private_mine, wx_group_mine, wx_private_chats, wx_group_chats,
		transcripts, recordings, events, events_at, photo_fp, updated_at FROM days WHERE day = ?`, d).Scan(
		&r.Day, &r.PhotoItems, &r.PhotoShots, &r.Videos, &r.Moments, &r.GPSItems, &away, &awayKm, &trip,
		&r.WxTotal, &r.WxPrivate, &r.WxGroup, &wxMine, &wxPrivateMine, &wxGroupMine, &r.WxPrivateChats, &r.WxGroupChats,
		&r.Transcripts, &r.Recordings, &r.Events, &r.EventsAt, &r.PhotoFP, &r.UpdatedAt)
	if err == sql.ErrNoRows {
		return tlDay{}, false
	}
	if err != nil {
		fx.t.Fatal(err)
	}
	ptr := func(n sql.NullInt64) *int64 {
		if !n.Valid {
			return nil
		}
		return &n.Int64
	}
	r.Away, r.WxMine, r.WxPrivateMine, r.WxGroupMine = ptr(away), ptr(wxMine), ptr(wxPrivateMine), ptr(wxGroupMine)
	if awayKm.Valid {
		r.AwayKm = &awayKm.Float64
	}
	r.TripID = trip.String
	return r, true
}

// mustDay is day, failing the test when the row is missing.
func (fx *tlFixture) mustDay(d string) tlDay {
	fx.t.Helper()
	r, ok := fx.day(d)
	if !ok {
		fx.t.Fatalf("no days row for %s", d)
	}
	return r
}

// count runs a SELECT count(*) (or any one-integer query) on the index.
func (fx *tlFixture) count(query string, args ...any) int {
	fx.t.Helper()
	var n int
	if err := fx.idx.DB().QueryRow(query, args...).Scan(&n); err != nil {
		fx.t.Fatal(err)
	}
	return n
}

// dump is every row of query as "a|b|c" lines, in the query's order.
func (fx *tlFixture) dump(query string, args ...any) string {
	fx.t.Helper()
	rows, err := fx.idx.DB().Query(query, args...)
	if err != nil {
		fx.t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var lines []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			fx.t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = fmt.Sprint(v)
		}
		lines = append(lines, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		fx.t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// meta reads one meta value ("" when unset).
func (fx *tlFixture) meta(key string) string {
	fx.t.Helper()
	v, err := fx.idx.Meta(key)
	if err != nil {
		fx.t.Fatal(err)
	}
	return v
}

// source reads one sources row.
func (fx *tlFixture) source(name string) (sourceRow, bool) {
	fx.t.Helper()
	rows, err := readSourceRows(fx.idx.DB())
	if err != nil {
		fx.t.Fatal(err)
	}
	r, ok := rows[name]
	return r, ok
}

// captureLog sends the standard logger to a buffer for the rest of the test.
func (fx *tlFixture) captureLog() *bytes.Buffer {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	fx.t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

// addMessages stores msgs in one InsertMessages call: one commit, so one
// SetOnChanged call.
func (fx *tlFixture) addMessages(msgs ...wechat.Message) {
	fx.t.Helper()
	if _, err := fx.wc.InsertMessages(msgs); err != nil {
		fx.t.Fatal(err)
	}
}

// addMediaLink links a message to the WeChat file whose content hash is sha
// (message_media); a library photo with checksum sha is then that file.
func (fx *tlFixture) addMediaLink(chatID string, localID int64, sha string) {
	fx.t.Helper()
	if err := fx.wc.LinkMessageMedia(chatID, localID, sha, "file_key"); err != nil {
		fx.t.Fatal(err)
	}
}

// addChatMedia stores the image file sha with one media_sources row of month
// ("" and malformed months allowed) and adds it to chatID's chat-level files
// (chat_media), keeping the chat-level images already there.
func (fx *tlFixture) addChatMedia(chatID, sha, month string) {
	fx.t.Helper()
	wxAsset(fx.t, fx.wc, sha, "image", month)
	have, err := fx.wc.ChatMediaImages()
	if err != nil {
		fx.t.Fatal(err)
	}
	entries := []wechat.ChatMedia{{ChatID: chatID, SHA256: sha}}
	for _, c := range have {
		entries = append(entries, wechat.ChatMedia{ChatID: c.ChatID, SHA256: c.SHA256})
	}
	if err := fx.wc.ReplaceChatMedia(entries); err != nil {
		fx.t.Fatal(err)
	}
}
