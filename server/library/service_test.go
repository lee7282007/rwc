package library

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/vision"
)

// serviceFixture: three photos and a video over two places and two devices.
func serviceFixture(t *testing.T) (*Service, *fakeLibrary, *Index, *fakeFiles) {
	t.Helper()
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.devices = map[string]string{"d1": "任我存 iPhone", "d2": "电脑导入"}
	kyoto := time.Date(2025, 4, 3, 10, 21, 0, 0, time.Local)
	lib.add("temple", "image/jpeg", kyoto, ptr(34.99490), ptr(135.78501))
	lib.add("gate", "image/jpeg", kyoto.Add(time.Hour), ptr(34.99492), ptr(135.78503))
	p := lib.add("desk", "image/jpeg", time.Date(2026, 9, 20, 9, 0, 0, 0, time.Local), ptr(39.94340), ptr(116.32630))
	p.DeviceID = "d2"
	lib.add("talk", "video/mp4", time.Date(2026, 9, 21, 15, 0, 0, 0, time.Local), nil, nil)
	lib.transcripts = map[string]*model.Transcript{"talk": {Kind: "video", MediaID: "talk", Status: model.TranscriptDone, Text: "明天下午三点开会", DurationMs: 12000}}
	lib.phoneAlbums = map[string][]string{"日本旅行": {"temple", "gate"}}
	if err := x.SavePlace(Place{Key: "34.995,135.785", Country: "日本", Province: "京都府", City: "京都市", District: "东山区", Name: "清水寺", POI: "清水寺"}); err != nil {
		t.Fatal(err)
	}
	if err := x.SavePlace(Place{Key: "39.943,116.326", Country: "中国", Province: "北京市", City: "北京", Name: "国家图书馆"}); err != nil {
		t.Fatal(err)
	}
	if err := x.SaveAnalysis("desk", Analysis{Text: "发票 抬头 某某公司", Labels: []vision.Label{{ID: "document", Confidence: 0.9}}, Source: "original"}); err != nil {
		t.Fatal(err)
	}
	files := newFakeFiles(t)
	return NewService(x, lib, files, "owner-1"), lib, x, files
}

func ids(p Page) string {
	var out []string
	for _, h := range p.Hits {
		out = append(out, h.ID)
	}
	return strings.Join(out, ",")
}

func TestSearchFilters(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	for name, c := range map[string]struct {
		q    Query
		want string
	}{
		"all newest first": {Query{}, "talk,desk,gate,temple"},
		"place 京都":         {Query{Place: "京都"}, "gate,temple"},
		"place 国家图书馆":      {Query{Place: "国家图书馆"}, "desk"},
		"text in picture":  {Query{Text: "发票"}, "desk"},
		"label":            {Query{Text: "document"}, "desk"},
		"album":            {Query{Album: "日本"}, "gate,temple"},
		"device":           {Query{Device: "电脑"}, "desk"},
		"videos only":      {Query{Kind: "video"}, "talk"},
		"photos in 2025":   {Query{Kind: "photo", From: time.Date(2025, 1, 1, 0, 0, 0, 0, time.Local), To: time.Date(2025, 12, 31, 23, 59, 59, 0, time.Local)}, "gate,temple"},
		"combined":         {Query{Place: "京都", Album: "日本", From: time.Date(2025, 4, 3, 11, 0, 0, 0, time.Local)}, "gate"},
		"nothing matches":  {Query{Place: "巴黎"}, ""},
	} {
		page, err := s.Search(c.q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := ids(page); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestSearchFillsEachHit(t *testing.T) {
	s, _, _, files := serviceFixture(t)
	page, err := s.Search(Query{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Hit{}
	for _, h := range page.Hits {
		byID[h.ID] = h
	}
	if h := byID["temple"]; h.Place != "日本·京都府·京都市·东山区·清水寺" || h.Device != "任我存 iPhone" || h.Kind != "photo" ||
		h.Preview != files.ThumbnailPath("temple", "preview") {
		t.Errorf("temple hit = %+v", h)
	}
	if h := byID["desk"]; h.Text != "发票 抬头 某某公司" || h.Labels[0].ID != "document" || h.Device != "电脑导入" {
		t.Errorf("desk hit = %+v", h)
	}
	if h := byID["talk"]; h.Kind != "video" || h.Heard != "明天下午三点开会" || h.Place != "" {
		t.Errorf("talk hit = %+v", h)
	}
}

func TestSearchPagesWithACursor(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	first, err := s.Search(Query{Limit: 3})
	if err != nil || ids(first) != "talk,desk,gate" || first.Next == "" {
		t.Fatalf("first page = %q next %q, %v", ids(first), first.Next, err)
	}
	second, err := s.Search(Query{Limit: 3, After: first.Next})
	if err != nil || ids(second) != "temple" || second.Next != "" {
		t.Fatalf("second page = %q next %q, %v", ids(second), second.Next, err)
	}
	if _, err := s.Search(Query{Limit: 1000}); err != nil {
		t.Fatal(err)
	}
}

func TestPhotoDetail(t *testing.T) {
	s, _, _, files := serviceFixture(t)
	d, ok, err := s.Photo("temple")
	if err != nil || !ok {
		t.Fatalf("Photo = %v, %v", ok, err)
	}
	if d.Coordinates != "34.99490,135.78501" || len(d.Albums) != 1 || d.Albums[0] != "日本旅行" {
		t.Errorf("detail = %+v", d)
	}
	if want, _ := files.OriginalPath("temple", ".jpg"); d.Original != want {
		t.Errorf("original = %q, want %q", d.Original, want)
	}
	if _, ok, _ := s.Photo("nope"); ok {
		t.Error("Photo(nope) reported a photo")
	}
	v, _, _ := s.Photo("talk")
	if v.Transcript == nil || v.Transcript.DurationMs != 12000 {
		t.Errorf("video detail transcript = %+v", v.Transcript)
	}
}

func TestPlacesGroupsByCityOrSpot(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	cities, err := s.Places("city", time.Time{}, time.Time{}, 10)
	if err != nil || len(cities) != 2 || cities[0].Label != "日本·京都府·京都市" || cities[0].Count != 2 {
		t.Fatalf("cities = %+v, %v", cities, err)
	}
	if !cities[0].First.Before(cities[0].Last) {
		t.Errorf("Kyoto dates = %v..%v", cities[0].First, cities[0].Last)
	}
	spots, err := s.Places("spot", time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local), time.Time{}, 10)
	if err != nil || len(spots) != 1 || spots[0].Label != "中国·北京市·国家图书馆" {
		t.Fatalf("spots in 2026 = %+v, %v", spots, err)
	}
}

func TestStatusCountsProgress(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	st, err := s.Status()
	if err != nil {
		t.Fatal(err)
	}
	want := Status{OCR: Progress{Done: 1, Total: 4}, Places: Progress{Done: 2, Total: 2}, Transcripts: Progress{Done: 1, Total: 1}}
	if st != want {
		t.Fatalf("Status = %+v, want %+v", st, want)
	}
}

// TestAlbumsMarksOnlyAIAlbums covers a phone album (from phoneAlbums), a
// RWC album seeded directly through the fake's albums map (so its id
// is the fake's "album-<name>" fallback, as if it were made outside the AI
// index), and a second RWC album whose id is recorded with
// x.markAIAlbum. It also marks the phone album's own id in ai_albums, to
// pin that Albums' "!a.Phone" guard keeps a phone album's ByAI false even
// when its id happens to collide with a marked one.
func TestAlbumsMarksOnlyAIAlbums(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.phoneAlbums = map[string][]string{"手机相册": {"p1", "p2"}}
	lib.albums = map[string][]string{"AI相册": {"p3"}, "普通相册": {"p4", "p5"}}
	if err := x.markAIAlbum("album-AI相册"); err != nil {
		t.Fatal(err)
	}
	if err := x.markAIAlbum("d1/手机相册"); err != nil {
		t.Fatal(err)
	}
	s := NewService(x, lib, newFakeFiles(t), "owner-1")

	albums, err := s.Albums()
	if err != nil {
		t.Fatal(err)
	}
	if len(albums) != 3 {
		t.Fatalf("Albums() = %+v, want 3 albums", albums)
	}
	byName := map[string]Album{}
	for _, a := range albums {
		byName[a.Name] = a
	}
	if a := byName["手机相册"]; !a.Phone || a.Count != 2 || a.ByAI {
		t.Errorf("phone album = %+v, want Phone=true Count=2 ByAI=false (guard)", a)
	}
	if a := byName["AI相册"]; a.Phone || a.Count != 1 || !a.ByAI {
		t.Errorf("AI album = %+v, want Phone=false Count=1 ByAI=true", a)
	}
	if a := byName["普通相册"]; a.Phone || a.Count != 2 || a.ByAI {
		t.Errorf("plain album = %+v, want Phone=false Count=2 ByAI=false", a)
	}
}

// TestSearchAfterMalformedCursor pins the current behavior of an After that
// does not look like a real cursor. Without a "|" at all, strings.Cut fails
// and after() takes that as "no cursor" (unfiltered, i.e. page one, same as
// After: ""). With a "|" but a tiny (still valid) number before it, the
// cursor parses fine and is read literally as "after nanosecond 12" -- since
// every real photo's time is far later than that, none of them qualify and
// the page comes back empty. Neither case errors or panics.
func TestSearchAfterMalformedCursor(t *testing.T) {
	s, _, _, _ := serviceFixture(t)
	noPipe, err := s.Search(Query{Limit: 3, After: "garbage"})
	if err != nil || ids(noPipe) != "talk,desk,gate" || noPipe.Next == "" {
		t.Fatalf(`Search(After: "garbage") = %q next %q, %v; want same as no cursor`, ids(noPipe), noPipe.Next, err)
	}
	tinyTimestamp, err := s.Search(Query{Limit: 3, After: "12|"})
	if err != nil || ids(tinyTimestamp) != "" || tinyTimestamp.Next != "" {
		t.Fatalf(`Search(After: "12|") = %q next %q, %v; want an empty page`, ids(tinyTimestamp), tinyTimestamp.Next, err)
	}
}

// TestVideoWithoutTranscriptYet covers a video the transcriber has not
// reached yet: Hit.Heard stays empty (not, say, a zero-value placeholder)
// and Detail.Transcript is nil, distinguishing "not yet processed" from a
// transcript that came back empty.
func TestVideoWithoutTranscriptYet(t *testing.T) {
	s, lib, _, _ := serviceFixture(t)
	lib.add("silent", "video/mp4", time.Date(2026, 9, 22, 10, 0, 0, 0, time.Local), nil, nil)

	page, err := s.Search(Query{Kind: "video"})
	if err != nil {
		t.Fatal(err)
	}
	var h Hit
	var found bool
	for _, x := range page.Hits {
		if x.ID == "silent" {
			h, found = x, true
		}
	}
	if !found {
		t.Fatalf("silent video not found in %+v", page)
	}
	if h.Heard != "" {
		t.Errorf("Heard = %q, want empty", h.Heard)
	}

	d, ok, err := s.Photo("silent")
	if err != nil || !ok {
		t.Fatalf("Photo(silent) = %v, %v", ok, err)
	}
	if d.Transcript != nil {
		t.Errorf("Transcript = %+v, want nil", d.Transcript)
	}
}

// TestSearchLimitIsCapped covers both ends of the limit: a request over
// MaxLimit is capped to it (with a non-empty Next, since more remain), and
// no limit at all falls back to DefaultLimit.
func TestSearchLimitIsCapped(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	for i := 0; i < 205; i++ {
		lib.add(fmt.Sprintf("p%03d", i), "image/jpeg", base.Add(time.Duration(i)*time.Minute), nil, nil)
	}
	s := NewService(x, lib, newFakeFiles(t), "owner-1")

	over, err := s.Search(Query{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(over.Hits) != MaxLimit || over.Next == "" {
		t.Fatalf("Search(Limit: 1000) = %d hits, next %q; want %d hits and a next cursor", len(over.Hits), over.Next, MaxLimit)
	}

	unset, err := s.Search(Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(unset.Hits) != DefaultLimit {
		t.Fatalf("Search(Query{}) = %d hits; want %d", len(unset.Hits), DefaultLimit)
	}
}

// Available follows the drive, not only the flag set at startup: once the
// originals folder is gone (drive unplugged while the node runs) the tools
// say the files cannot be opened now.
func TestAvailableFollowsTheDrive(t *testing.T) {
	s, _, _, files := serviceFixture(t)
	if !s.Available() {
		t.Fatal("Available() = false with the drive present")
	}
	files.unplug(t)
	if s.Available() {
		t.Fatal("Available() = true after the drive was unplugged")
	}
	files.unavailable = true
	if s.Available() {
		t.Fatal("Available() = true with the store unavailable")
	}
}
