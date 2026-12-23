package timeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
)

// Positions in the photo tests: the Bund in Shanghai (home) and 清水寺 in Kyoto.
var (
	shanghaiGPS = photoGPS(31.2304, 121.4737) // place key "31.230,121.474", cell "31.2,121.5"
	kyotoGPS    = photoGPS(34.9949, 135.7850) // place key "34.995,135.785", cell "35.0,135.8"
)

// namePlaces names the two test positions.
func namePlaces(fx *tlFixture) {
	fx.places.places = map[string]library.Place{
		"31.230,121.474": {Key: "31.230,121.474", Country: "中国", Province: "上海市", City: "上海市", District: "黄浦区"},
		"34.995,135.785": {Key: "34.995,135.785", Country: "日本", Province: "京都府", City: "京都市", District: "东山区", POI: "清水寺"},
	}
}

func TestRefreshDatesPhotosInTheHomeZone(t *testing.T) {
	fx := newTLFixture(t)
	// 16:30 UTC is 00:30 the next day in Shanghai: the first ten characters
	// of the stored taken_at would say 04-02.
	fx.addPhoto("utc-1630", time.Date(2025, 4, 2, 16, 30, 0, 0, time.UTC))
	// 23:30 in New York (the Mac's zone in this test) is 11:30 the next day in Shanghai.
	fx.addPhoto("ny-2330", time.Date(2025, 7, 1, 23, 30, 0, 0, time.Local))
	fx.refresh(false)
	for _, c := range []struct{ day, wrong string }{{"2025-04-03", "2025-04-02"}, {"2025-07-02", "2025-07-01"}} {
		if d, ok := fx.day(c.day); !ok || d.PhotoItems != 1 || d.Moments != 1 {
			t.Errorf("%s = %+v, %v; want one photo in one moment", c.day, d, ok)
		}
		if _, ok := fx.day(c.wrong); ok {
			t.Errorf("%s has a row: the photo was dated outside the home zone", c.wrong)
		}
	}
}

func TestRefreshCountsLiveClipsNeverAndBurstsOnce(t *testing.T) {
	fx := newTLFixture(t)
	noon := fx.local("2025-05-10 12:00")
	fx.addPhoto("still", noon, photoAsset("A"))
	fx.addPhoto("motion", noon, photoVideo(), photoAsset("A#live"))
	for i, id := range []string{"b1", "b2", "b3"} {
		fx.addPhoto(id, noon.Add(time.Duration(i+1)*time.Second))
	}
	fx.addPhoto("single", noon.Add(time.Minute))
	if err := fx.db.ReplaceBurstMembers(map[string]string{"b1": "b1", "b2": "b1", "b3": "b1"}); err != nil {
		t.Fatal(err)
	}
	fx.people.byPhoto = map[string][]string{"b1": {"person-mom"}, "b2": {"person-mom"}, "b3": {"person-mom"}, "single": {"person-mom"}}
	fx.refresh(false)
	d := fx.mustDay("2025-05-10")
	if d.PhotoItems != 5 || d.PhotoShots != 3 || d.Videos != 0 || d.Moments != 1 {
		t.Errorf("day = %+v; want 5 items (no motion clip), 3 shots (the burst once), 0 videos, 1 moment", d)
	}
	if got := fx.dump(`SELECT person_id, photos FROM day_people`); got != "person-mom|2" {
		t.Errorf("day_people = %q, want person-mom|2 (the burst once)", got)
	}
	if got := fx.dump(`SELECT items, shots, videos FROM moments`); got != "5|3|0" {
		t.Errorf("moment = %q, want 5|3|0", got)
	}
}

func TestRefreshWritesEachMomentPhotoPlaceAndPeople(t *testing.T) {
	fx := newTLFixture(t)
	noon := fx.local("2025-05-10 12:00")
	fx.addPhoto("bund-1", noon, shanghaiGPS, photoChecksum("sha-bund-1"))
	fx.addPhoto("bund-2", noon.Add(time.Minute), shanghaiGPS)
	fx.addPhoto("plain", noon.Add(2*time.Minute))
	fx.people.byPhoto = map[string][]string{"bund-1": {"person-a", "person-b"}, "plain": {"person-b"}}
	fx.addMessage("wxid_test_mom", 7, "wxid_test_mom", noon.Add(time.Hour), "image")
	if err := fx.wc.LinkMessageMedia("wxid_test_mom", 7, "sha-bund-1", "file_key"); err != nil {
		t.Fatal(err)
	}
	fx.refresh(false)
	if got, want := fx.dump(`SELECT photo_id, at, place_key, people FROM moment_photos ORDER BY photo_id`),
		fmt.Sprintf("bund-1|%d|31.230,121.474|person-a,person-b\nbund-2|%d|31.230,121.474|\nplain|%d||person-b",
			noon.Unix(), noon.Add(time.Minute).Unix(), noon.Add(2*time.Minute).Unix()); got != want {
		t.Errorf("moment_photos:\n%s\nwant:\n%s", got, want)
	}
	if got := fx.dump(`SELECT moment_id, items, shots, cover_id, place_key, shared FROM moments`); got != "m:bund-1|3|3|bund-1|31.230,121.474|1" {
		t.Errorf("moment = %q; want the photo with most people as cover, the Bund, 1 shared", got)
	}
	if got := fx.dump(`SELECT person_id, photos FROM moment_people ORDER BY person_id`); got != "person-a|1\nperson-b|2" {
		t.Errorf("moment_people = %q", got)
	}
	if got := fx.dump(`SELECT person_id, photos FROM day_people ORDER BY person_id`); got != "person-a|1\nperson-b|2" {
		t.Errorf("day_people = %q", got)
	}
	if got := fx.dump(`SELECT place_key, photos FROM day_spots`); got != "31.230,121.474|2" {
		t.Errorf("day_spots = %q", got)
	}
	if d := fx.mustDay("2025-05-10"); d.GPSItems != 2 || d.Away != nil {
		t.Errorf("day = %+v; want 2 GPS items and no away state before a home is known", d)
	}
}

func TestRefreshRewritesOnlyTheDaysThatChanged(t *testing.T) {
	fx := newTLFixture(t)
	fx.addPhoto("june1", fx.local("2025-06-01 12:00"))
	fx.addPhoto("june3", fx.local("2025-06-03 12:00"))
	fx.addPhoto("june5", fx.local("2025-06-05 12:00"))
	fx.refresh(false)
	stamp := func(d string) int64 { return fx.mustDay(d).UpdatedAt }
	june3, june5 := stamp("2025-06-03"), stamp("2025-06-05")

	gen := fx.idx.Gen()
	if rep := fx.refresh(false); rep.ChangedDays != 0 || rep.MediaRebuilt || rep.TripsRebuilt || fx.idx.Gen() != gen {
		t.Fatalf("a refresh with nothing changed = %+v, Gen %d → %d; want no write", rep, gen, fx.idx.Gen())
	}

	if err := fx.db.DeletePhoto("june1"); err != nil {
		t.Fatal(err)
	}
	if rep := fx.refresh(false); rep.ChangedDays != 1 {
		t.Errorf("after a delete: ChangedDays = %d, want 1", rep.ChangedDays)
	}
	if _, ok := fx.day("2025-06-01"); ok {
		t.Error("2025-06-01 still has a row after its only photo was deleted")
	}
	if stamp("2025-06-03") != june3 || stamp("2025-06-05") != june5 {
		t.Error("a delete rewrote days it did not touch")
	}

	if err := fx.db.UpdateTakenAt("june3", fx.local("2025-06-05 20:00")); err != nil {
		t.Fatal(err)
	}
	if rep := fx.refresh(false); rep.ChangedDays != 2 {
		t.Errorf("after a new taken_at: ChangedDays = %d, want 2 (the day it left and the day it joined)", rep.ChangedDays)
	}
	if _, ok := fx.day("2025-06-03"); ok {
		t.Error("2025-06-03 still has a row after its photo moved away")
	}
	if d := fx.mustDay("2025-06-05"); d.PhotoItems != 2 || d.Moments != 2 || d.UpdatedAt == june5 {
		t.Errorf("2025-06-05 = %+v; want 2 photos in 2 moments, rewritten", d)
	}

	june5 = stamp("2025-06-05")
	fx.addPhoto("june9", fx.local("2025-06-09 12:00"))
	fx.refresh(false)
	june9 := stamp("2025-06-09")
	fx.people.byPhoto = map[string][]string{"june5": {"person-a"}}
	if rep := fx.refresh(false); rep.ChangedDays != 1 {
		t.Errorf("after a new person list: ChangedDays = %d, want 1", rep.ChangedDays)
	}
	if stamp("2025-06-05") == june5 || stamp("2025-06-09") != june9 {
		t.Error("a new person list must rewrite its day and only that day")
	}
	if got := fx.dump(`SELECT day, person_id, photos FROM day_people`); got != "2025-06-05|person-a|1" {
		t.Errorf("day_people = %q", got)
	}
}

func TestRefreshFollowsAMomentChainAcrossThreeDays(t *testing.T) {
	fx := newTLFixture(t)
	fx.addPhoto("p1", fx.local("2025-08-01 23:00"))
	fx.addPhoto("p2", fx.local("2025-08-02 01:00")) // with p1: one moment over 08-01 and 08-02
	fx.addPhoto("p3", fx.local("2025-08-02 23:00"))
	fx.addPhoto("p4", fx.local("2025-08-03 01:00")) // with p3: one moment over 08-02 and 08-03
	fx.refresh(false)
	if got := fx.dump(`SELECT moment_id, day, end_day, items FROM moments ORDER BY start_at`); got !=
		"m:p1|2025-08-01|2025-08-02|2\nm:p3|2025-08-02|2025-08-03|2" {
		t.Fatalf("moments before = %q", got)
	}
	aug3 := fx.mustDay("2025-08-03").UpdatedAt

	// Only 08-01's photos change, but the moment that held p1 reaches 08-02,
	// and the other moment on 08-02 reaches 08-03: all three days are redone.
	if err := fx.db.DeletePhoto("p1"); err != nil {
		t.Fatal(err)
	}
	if rep := fx.refresh(false); rep.ChangedDays != 3 {
		t.Errorf("ChangedDays = %d, want 3 (08-01, then 08-02 through p1's moment, then 08-03 through p3's)", rep.ChangedDays)
	}
	if got := fx.dump(`SELECT moment_id, day, end_day, items FROM moments ORDER BY start_at`); got !=
		"m:p2|2025-08-02|2025-08-02|1\nm:p3|2025-08-02|2025-08-03|2" {
		t.Errorf("moments after = %q; want p2 alone and p3's moment kept", got)
	}
	if _, ok := fx.day("2025-08-01"); ok {
		t.Error("2025-08-01 still has a row")
	}
	if d := fx.mustDay("2025-08-02"); d.Moments != 2 || d.PhotoItems != 2 {
		t.Errorf("2025-08-02 = %+v; want 2 moments, 2 photos", d)
	}
	if d := fx.mustDay("2025-08-03"); d.Moments != 1 || d.UpdatedAt == aug3 {
		t.Errorf("2025-08-03 = %+v; want 1 moment, rewritten", d)
	}
}

func TestRefreshRebuildsTripsOnlyWhenAwayStateOrHomeChanges(t *testing.T) {
	fx := newTLFixture(t)
	namePlaces(fx)
	for _, d := range []string{"2025-03-01", "2025-03-02", "2025-03-03", "2025-03-04", "2025-03-05", "2025-04-10"} {
		fx.addPhoto("sh-"+d, fx.local(d+" 12:00"), shanghaiGPS)
	}
	for _, d := range []string{"2025-04-01", "2025-04-02"} {
		fx.addPhoto("ky-"+d, fx.local(d+" 12:00"), kyotoGPS)
	}
	rep := fx.refresh(true)
	if !rep.TripsRebuilt || fx.meta(MetaHomeCell) != "31.2,121.5" || fx.meta(MetaHomeCountry) != "中国" {
		t.Fatalf("first refresh = %+v, home %q %q; want trips built from home 31.2,121.5 in 中国", rep,
			fx.meta(MetaHomeCell), fx.meta(MetaHomeCountry))
	}
	if got := fx.dump(`SELECT trip_id, start_day, end_day, days, bridged_days, photos FROM trips`); got != "t:2025-04-01|2025-04-01|2025-04-02|2|0|2" {
		t.Fatalf("trips = %q", got)
	}
	if d := fx.mustDay("2025-04-01"); d.TripID != "t:2025-04-01" || d.Away == nil || *d.Away != 1 || *d.AwayKm < 1000 {
		t.Errorf("2025-04-01 = %+v; want away in the trip", d)
	}
	if d := fx.mustDay("2025-03-01"); d.Away == nil || *d.Away != 0 || d.TripID != "" {
		t.Errorf("2025-03-01 = %+v; want at home", d)
	}
	tamper := func() {
		if _, err := fx.idx.DB().Exec(`UPDATE trips SET max_km = 1`); err != nil {
			t.Fatal(err)
		}
	}

	// A photo without GPS outside every trip: no away state moves, trips stay.
	tamper()
	fx.addPhoto("plain-0302", fx.local("2025-03-02 15:00"))
	if rep := fx.refresh(false); rep.TripsRebuilt || rep.ChangedDays != 1 || fx.count(`SELECT max_km FROM trips`) != 1 {
		t.Errorf("unrelated day: %+v, max_km %d; want trips left alone", rep, fx.count(`SELECT max_km FROM trips`))
	}

	// One more day in Kyoto: its away state is new, the trip grows.
	fx.addPhoto("ky-2025-04-03", fx.local("2025-04-03 12:00"), kyotoGPS)
	if rep := fx.refresh(false); !rep.TripsRebuilt {
		t.Errorf("a new away day: %+v; want trips rebuilt", rep)
	}
	if got := fx.dump(`SELECT start_day, end_day, days, photos, max_km > 1000 FROM trips`); got != "2025-04-01|2025-04-03|3|3|1" {
		t.Errorf("trips = %q", got)
	}

	// A photo without GPS on a trip day: the trip's photo count follows.
	tamper()
	fx.addPhoto("plain-0402", fx.local("2025-04-02 18:00"))
	if rep := fx.refresh(false); !rep.TripsRebuilt || fx.count(`SELECT photos FROM trips`) != 4 {
		t.Errorf("a trip day changed: %+v, photos %d; want trips rebuilt with 4 photos", rep, fx.count(`SELECT photos FROM trips`))
	}

	// Kyoto on more days than Shanghai: the home moves only on a rehome.
	for d := "2025-05-01"; d <= "2025-05-08"; d = AddDays(d, 1) {
		fx.addPhoto("ky-"+d, fx.local(d+" 12:00"), kyotoGPS)
	}
	fx.refresh(false)
	if fx.meta(MetaHomeCell) != "31.2,121.5" {
		t.Fatalf("home moved without a rehome: %q", fx.meta(MetaHomeCell))
	}
	tamper()
	if rep := fx.refresh(false); rep.TripsRebuilt || fx.count(`SELECT max_km FROM trips WHERE trip_id = 't:2025-04-01'`) != 1 {
		t.Errorf("nothing changed: %+v; want trips left alone", rep)
	}
	rep = fx.refresh(true)
	if !rep.TripsRebuilt || rep.ChangedDays != 0 || fx.meta(MetaHomeCell) != "35.0,135.8" || fx.meta(MetaHomeCountry) != "日本" {
		t.Fatalf("rehome = %+v, home %q %q; want the home moved to Kyoto (日本) and trips rebuilt", rep,
			fx.meta(MetaHomeCell), fx.meta(MetaHomeCountry))
	}
	if got := fx.dump(`SELECT trip_id, start_day, end_day, days FROM trips`); got != "t:2025-03-01|2025-03-01|2025-03-05|5" {
		t.Errorf("trips from Kyoto = %q; want Shanghai 03-01…03-05 (04-10 alone is no trip)", got)
	}
	if d := fx.mustDay("2025-03-03"); d.Away == nil || *d.Away != 1 || d.TripID != "t:2025-03-01" {
		t.Errorf("2025-03-03 = %+v; want away now (no photo of it changed)", d)
	}
	if d := fx.mustDay("2025-04-02"); d.Away == nil || *d.Away != 0 || d.TripID != "" {
		t.Errorf("2025-04-02 = %+v; want at home now", d)
	}
}

func TestRefreshLeavesPeopleOutWhileUnavailable(t *testing.T) {
	fx := newTLFixture(t)
	fx.addPhoto("p1", fx.local("2025-05-10 12:00"))
	fx.people.byPhoto = map[string][]string{"p1": {"person-a"}}
	fx.refresh(false)
	if fx.count(`SELECT count(*) FROM day_people`) != 1 {
		t.Fatal("no people written while available")
	}
	fx.people.progress = PeopleProgress{}
	calls := fx.people.calls
	if rep := fx.refresh(false); rep.ChangedDays != 1 || !rep.PeopleCleared {
		t.Errorf("ChangedDays = %d, PeopleCleared = %v; want 1, true (the day lost its people)", rep.ChangedDays, rep.PeopleCleared)
	}
	fx.addPhoto("p2", fx.local("2025-05-11 12:00"))
	fx.people.byPhoto["p2"] = []string{"person-b"}
	if rep := fx.refresh(false); rep.PeopleCleared {
		t.Error("PeopleCleared again with no people row left")
	}
	if got := fmt.Sprint(fx.count(`SELECT count(*) FROM day_people`), fx.count(`SELECT count(*) FROM moment_people`),
		fx.count(`SELECT count(*) FROM moment_photos WHERE people != ''`)); got != "0 0 0" {
		t.Errorf("people rows while unavailable = %s, want 0 0 0", got)
	}
	if fx.people.calls != calls {
		t.Errorf("NamedPeopleByPhoto called %d times while unavailable", fx.people.calls-calls)
	}
	if r, _ := fx.source(SourcePeople); r.State != SourceOff || r.Note != "人物识别已关闭" {
		t.Errorf("people row = %+v", r)
	}
}

func TestRefreshFallsBackToTheIndexWhenASourceFails(t *testing.T) {
	fx := newTLFixture(t)
	namePlaces(fx)
	ctx := context.Background()
	fx.addPhoto("v1", fx.local("2025-09-01 10:00"), photoVideo())
	fx.addPhoto("p1", fx.local("2025-09-01 10:05"), shanghaiGPS)
	fx.people.byPhoto = map[string][]string{"p1": {"person-a"}}
	if err := fx.db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone, Text: "大家好", DurationMs: 4000}); err != nil {
		t.Fatal(err)
	}
	if err := fx.db.CreateRecording(&model.Recording{ID: "r1", Title: "周会", RelPath: "2025/r1.m4a", Size: 1, DurationMs: 19000,
		RecordedAt: fx.local("2025-09-01 14:00"), Checksum: "r1", OwnerUserID: fixtureOwner}); err != nil {
		t.Fatal(err)
	}
	if err := fx.db.SaveTranscript(&model.Transcript{Kind: model.TranscriptRecording, MediaID: "r1", Status: model.TranscriptDone, Text: "开会", DurationMs: 19000}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fx.users.SaveEvents(fixtureOwner, "dev1", []personal.EventItem{{Key: "e1", FP: "f1", Title: "测试日程",
		Start: "2025-09-01T06:00:00Z", End: "2025-09-01T07:00:00Z", TimeZone: "Asia/Shanghai"}}, fixtureEpoch); err != nil {
		t.Fatal(err)
	}
	fx.refresh(true)
	sep1 := fx.mustDay("2025-09-01")
	if sep1.PhotoItems != 2 || sep1.Transcripts != 2 || sep1.Recordings != 1 || sep1.Events != 1 {
		t.Fatalf("2025-09-01 = %+v; want 2 photos, 2 transcripts, 1 recording, 1 event", sep1)
	}
	failDB := func(method string) func() {
		return func() { fx.main.fail[method] = errors.New("database is locked") }
	}
	healDB := func(method string) func() { return func() { delete(fx.main.fail, method) } }
	rename := func(from, to string) func() {
		return func() {
			if _, err := fx.db.SQL().Exec(`ALTER TABLE ` + from + ` RENAME TO ` + to); err != nil {
				t.Fatal(err)
			}
		}
	}
	cases := []struct {
		name, source string
		fail, heal   func()
	}{
		{"people", SourcePeople, func() { fx.people.err = errors.New("people view busy") }, func() { fx.people.err = nil }},
		{"transcripts", SourceTranscript, failDB("TranscriptStats"), healDB("TranscriptStats")},
		{"recordings", SourceRecording, failDB("ListRecordings"), healDB("ListRecordings")},
		{"events", SourceCalendar, rename("phone_events", "phone_events_away"), rename("phone_events_away", "phone_events")},
	}
	for i, c := range cases {
		b := NewBuilder(fx.cfg) // a restart: nothing but the index remembers the last reads
		other := fmt.Sprintf("2025-09-%02d", 10+i)
		fx.addPhoto("new-"+c.name, fx.local(other+" 12:00"))
		c.fail()
		rep, err := b.RefreshPhotos(ctx, false)
		if err != nil || rep.ChangedDays != 1 {
			t.Errorf("%s failing: %+v, %v; want only the new photo's day written", c.name, rep, err)
		}
		if d := fx.mustDay("2025-09-01"); d.UpdatedAt != sep1.UpdatedAt || d.PhotoFP != sep1.PhotoFP {
			t.Errorf("%s failing rewrote 2025-09-01: %+v", c.name, d)
		}
		if _, ok := fx.day(other); !ok {
			t.Errorf("%s failing: the new photo's day %s was not written", c.name, other)
		}
		if r, _ := fx.source(c.source); r.State != SourceError {
			t.Errorf("%s failing: %s row = %+v, want error", c.name, c.source, r)
		}
		c.heal()
		if rep, err := b.RefreshPhotos(ctx, false); err != nil || rep.ChangedDays != 0 {
			t.Errorf("%s healed: %+v, %v; want nothing rewritten", c.name, rep, err)
		}
		if r, _ := fx.source(c.source); r.State != SourceOK {
			t.Errorf("%s healed: %s row = %+v, want ok", c.name, c.source, r)
		}
	}

	// Kyoto on more days than Shanghai, but the place names cannot be read:
	// the rehome keeps the stored home.
	for _, d := range []string{"2025-10-01", "2025-10-02", "2025-10-03"} {
		fx.addPhoto("ky-"+d, fx.local(d+" 12:00"), kyotoGPS)
	}
	fx.places.err = errors.New("library index busy")
	b := NewBuilder(fx.cfg)
	if _, err := b.RefreshPhotos(ctx, true); err != nil {
		t.Fatal(err)
	}
	if fx.meta(MetaHomeCell) != "31.2,121.5" || fx.meta(MetaHomeCountry) != "中国" {
		t.Errorf("home with PlaceIndex failing = %q %q; want the stored home kept", fx.meta(MetaHomeCell), fx.meta(MetaHomeCountry))
	}
	fx.places.err = nil
	if _, err := b.RefreshPhotos(ctx, true); err != nil {
		t.Fatal(err)
	}
	if fx.meta(MetaHomeCell) != "35.0,135.8" || fx.meta(MetaHomeCountry) != "日本" {
		t.Errorf("home after the places came back = %q %q; want Kyoto", fx.meta(MetaHomeCell), fx.meta(MetaHomeCountry))
	}
}

func TestRefreshWithoutThePhotoListWritesOnlyThePhotoRow(t *testing.T) {
	fx := newTLFixture(t)
	fx.addPhoto("p1", fx.local("2025-05-10 12:00"))
	fx.refresh(false)
	for _, method := range []string{"LibraryPhotos", "BurstReps"} {
		days := fx.dump(`SELECT * FROM days ORDER BY day`)
		others := fx.dump(`SELECT * FROM sources WHERE source != 'photo' ORDER BY source`)
		gen := fx.idx.Gen()
		fx.addPhoto("new-"+method, fx.local("2025-05-20 12:00"))
		fx.main.fail[method] = errors.New("database is locked")
		_, err := fx.b.RefreshPhotos(context.Background(), false)
		if err == nil || !strings.Contains(err.Error(), "database is locked") {
			t.Errorf("%s failing: err = %v", method, err)
		}
		if got := fx.dump(`SELECT * FROM days ORDER BY day`); got != days {
			t.Errorf("%s failing changed the days:\n%s\nwas:\n%s", method, got, days)
		}
		if r, _ := fx.source(SourcePhoto); r.State != SourceError || r.FirstDay != "2025-05-10" {
			t.Errorf("%s failing: photo row = %+v; want error, the rest kept", method, r)
		}
		if got := fx.dump(`SELECT * FROM sources WHERE source != 'photo' ORDER BY source`); got != others {
			t.Errorf("%s failing rewrote other sources rows:\n%s", method, got)
		}
		if fx.idx.Gen() != gen+1 {
			t.Errorf("%s failing: Gen moved %d times, want once (the photo row)", method, fx.idx.Gen()-gen)
		}
		delete(fx.main.fail, method)
		fx.refresh(false)
		if r, _ := fx.source(SourcePhoto); r.State != SourceOK || r.LastDay != "2025-05-20" {
			t.Errorf("%s healed: photo row = %+v; want ok through 2025-05-20", method, r)
		}
		if _, err := fx.db.SQL().Exec(`DELETE FROM photos WHERE id = ?`, "new-"+method); err != nil {
			t.Fatal(err)
		}
		fx.refresh(false)
	}
}

func TestRefreshCountsEventsAndTheirLatestUpdate(t *testing.T) {
	fx := newTLFixture(t)
	t1 := time.Date(2026, 9, 1, 1, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	save := func(at time.Time, items ...personal.EventItem) {
		if _, rejected, err := fx.users.SaveEvents(fixtureOwner, "dev1", items, at); err != nil || len(rejected) != 0 {
			t.Fatalf("SaveEvents = %v, %v", rejected, err)
		}
	}
	save(t1, personal.EventItem{Key: "timed", FP: "f1", Title: "测试会议", Start: "2025-10-01T02:00:00Z", End: "2025-10-01T03:00:00Z", TimeZone: "Asia/Shanghai"})
	save(t2, personal.EventItem{Key: "trip", FP: "f2", Title: "测试假期", AllDay: true, StartDate: "2025-10-01", EndDate: "2025-10-03"})
	// 23:30 in New York on 10-04 is 11:30 on 10-05 in Shanghai.
	save(t1, personal.EventItem{Key: "ny", FP: "f3", Title: "测试电话", Start: "2025-10-04T23:30:00-04:00", End: "2025-10-05T00:00:00-04:00", TimeZone: "America/New_York"})
	fx.refresh(false)
	for _, c := range []struct {
		day    string
		events int
		at     time.Time
	}{{"2025-10-01", 2, t2}, {"2025-10-02", 1, t2}, {"2025-10-03", 1, t2}, {"2025-10-05", 1, t1}} {
		if d := fx.mustDay(c.day); d.Events != c.events || d.EventsAt != c.at.Unix() {
			t.Errorf("%s = %d events at %d, want %d at %d", c.day, d.Events, d.EventsAt, c.events, c.at.Unix())
		}
	}
	if _, ok := fx.day("2025-10-04"); ok {
		t.Error("2025-10-04 has a row: the New York event was dated in the Mac's zone")
	}
}
