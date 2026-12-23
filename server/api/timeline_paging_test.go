package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

// timelinePage is one GET /api/photos response, as a client reads it.
type timelinePage struct {
	Photos       []*model.Photo `json:"photos"`
	NextCursor   string         `json:"next_cursor"`
	NextBeforeID string         `json:"next_before_id"`
}

// sortTime is what the timeline sorts a photo by: capture time, or upload
// time when it has none — Photo.displayDate on the clients.
func sortTime(p *model.Photo) time.Time {
	if p.TakenAt != nil {
		return *p.TakenAt
	}
	return p.CreatedAt
}

// sameSecondLibrary stores a library whose seconds hold several photos each,
// the way a burst, a Live Photo pair or a folder import does, some with a
// capture time and some (taken_at NULL) sorted by upload time only. Every
// photo is from device phone-1 and belongs to the family member "member",
// except "other-*", which belong to another account. It returns every id.
func sameSecondLibrary(t *testing.T, db *database.DB) []string {
	t.Helper()
	day := func(h, m, s, ns int) time.Time { return time.Date(2026, 7, 1, h, m, s, ns, time.UTC) }
	put := func(id, owner string, at time.Time) {
		t.Helper()
		if err := db.CreatePhoto(&model.Photo{
			ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1,
			Checksum: id + "-sum", DeviceID: "phone-1", TakenAt: &at, OwnerUserID: owner,
		}); err != nil {
			t.Fatalf("CreatePhoto(%s) error = %v", id, err)
		}
	}
	// No capture time: the row sorts by created_at, which SQLite writes as
	// "YYYY-MM-DD HH:MM:SS" text, not in taken_at's form.
	putUploadedAt := func(id, owner, createdAt string) {
		t.Helper()
		put(id, owner, day(0, 0, 0, 0))
		if _, err := db.SQL().Exec(`UPDATE photos SET taken_at = NULL, created_at = ? WHERE id = ?`, createdAt, id); err != nil {
			t.Fatalf("clear taken_at of %s: %v", id, err)
		}
	}

	put("s1", "member", day(12, 0, 7, 0))
	put("f1", "member", day(12, 0, 5, 250_000_000)) // same instant, under a second
	put("f2", "member", day(12, 0, 5, 250_000_000))
	for i := 1; i <= 5; i++ {
		put(fmt.Sprintf("a%d", i), "member", day(12, 0, 5, 0))
	}
	put("other-a", "other", day(12, 0, 5, 0))
	for i := 1; i <= 4; i++ {
		putUploadedAt(fmt.Sprintf("c%d", i), "member", "2026-07-01 12:00:03")
	}
	putUploadedAt("other-c", "other", "2026-07-01 12:00:03")
	// One instant, both ways of storing it.
	put("m1", "member", day(12, 0, 1, 0))
	put("m2", "member", day(12, 0, 1, 0))
	putUploadedAt("m3", "member", "2026-07-01 12:00:01")
	putUploadedAt("m4", "member", "2026-07-01 12:00:01")
	put("s2", "member", day(11, 59, 0, 0))
	putUploadedAt("s3", "member", "2026-07-01 11:58:00")

	return []string{"s1", "f1", "f2", "a1", "a2", "a3", "a4", "a5", "other-a",
		"c1", "c2", "c3", "c4", "other-c", "m1", "m2", "m3", "m4", "s2", "s3"}
}

// timelineRouter serves GET /api/photos over db. With a caller it sits behind
// the real auth middleware as that account of a node owned by "owner"; with
// none it is the desktop app beside the node (AuthLocal), which sees
// everything when it asks for the 管理视图 (view=all).
func timelineRouter(t *testing.T, db *database.DB, caller string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatalf("storage.New() error = %v", err)
	}
	h := &PhotoHandler{db: db, store: store, cfg: &config.Config{UserID: "owner"}}
	r := gin.New()
	if caller != "" {
		r.Use(ShadowAuth(auth.New(stubLookup{userID: caller}, time.Minute, time.Hour), NewAuthStats(), db))
	} else {
		r.Use(func(c *gin.Context) { c.Set(authStatusKey, AuthLocal) })
	}
	r.Use(DeviceIdentity())
	r.GET("/api/photos", h.List)
	return r
}

func getTimelinePage(t *testing.T, r *gin.Engine, target, deviceID string) timelinePage {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", "Bearer tok")
	if deviceID != "" {
		req.Header.Set("X-Device-ID", deviceID)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d; body=%s", target, w.Code, w.Body.String())
	}
	var page timelinePage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode %s: %v; body=%s", target, err, w.Body.String())
	}
	return page
}

// pageTimeline reads a whole view a page at a time, the way a client does,
// and returns the ids in the order it got them. fromLastPhoto takes the
// cursor from the last photo of each page, as the apps do; otherwise it takes
// next_cursor / next_before_id from the response.
func pageTimeline(t *testing.T, r *gin.Engine, query, deviceID string, limit int, fromLastPhoto bool) []string {
	t.Helper()
	var ids []string
	before, beforeID := "", ""
	for n := 0; n < 100; n++ {
		target := fmt.Sprintf("/api/photos?%s&limit=%d", query, limit)
		if before != "" {
			target += "&before=" + url.QueryEscape(before) + "&before_id=" + url.QueryEscape(beforeID)
		}
		page := getTimelinePage(t, r, target, deviceID)
		for _, p := range page.Photos {
			ids = append(ids, p.ID)
		}
		if page.NextCursor == "" {
			return ids
		}
		last := page.Photos[len(page.Photos)-1]
		// The cursor is the exact time the next query compares: rounded to
		// the second it would leave out the rest of that second.
		cursor, err := time.Parse(time.RFC3339Nano, page.NextCursor)
		if err != nil {
			t.Fatalf("next_cursor %q: %v", page.NextCursor, err)
		}
		if !cursor.Equal(sortTime(last)) {
			t.Fatalf("next_cursor = %s, want the last photo's own time %s", page.NextCursor, sortTime(last).Format(time.RFC3339Nano))
		}
		if page.NextBeforeID != last.ID {
			t.Fatalf("next_before_id = %q, want the last photo's id %q", page.NextBeforeID, last.ID)
		}
		if fromLastPhoto {
			before, beforeID = sortTime(last).Format(time.RFC3339Nano), last.ID
		} else {
			before, beforeID = page.NextCursor, page.NextBeforeID
		}
	}
	t.Fatalf("%s at limit %d did not end after 100 pages; got %v", query, limit, ids)
	return nil
}

// A page that ends inside a second holding several photos must not lose the
// rest of that second: before_id resumes right after the photo the page ended
// on. Checked for every variant of the timeline — the desktop's whole library,
// the phone's own photos, an explicit device, and a family member's scoped
// view — at limits that cut through every shared second.
func TestTimelinePagingReturnsEveryPhotoOnceAcrossSharedSeconds(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	all := sameSecondLibrary(t, db)
	var mine []string
	for _, id := range all {
		if !strings.HasPrefix(id, "other-") {
			mine = append(mine, id)
		}
	}

	desktop := timelineRouter(t, db, "")
	member := timelineRouter(t, db, "member")

	views := []struct {
		name     string
		r        *gin.Engine
		query    string
		deviceID string
		want     int
	}{
		{"whole library (ListPhotos)", desktop, "scope=all&view=all", "", len(all)},
		{"phone's own (ListPhotosByDevice)", desktop, "scope=mine&view=all", "phone-1", len(all)},
		{"one device (ListPhotosForDevice)", desktop, "device_id=phone-1&view=all", "", len(all)},
		{"member's scoped library", member, "scope=all", "", len(mine)},
		{"member's own device", member, "scope=mine", "phone-1", len(mine)},
		{"member's device filter", member, "device_id=phone-1", "", len(mine)},
	}
	for _, v := range views {
		whole := getTimelinePage(t, v.r, "/api/photos?"+v.query+"&limit=200", v.deviceID)
		var want []string
		for _, p := range whole.Photos {
			want = append(want, p.ID)
		}
		if len(want) != v.want {
			t.Fatalf("%s: one page holds %d photos, want %d: %v", v.name, len(want), v.want, want)
		}
		for limit := 1; limit <= 8; limit++ {
			for _, fromLast := range []bool{false, true} {
				got := pageTimeline(t, v.r, v.query, v.deviceID, limit, fromLast)
				if strings.Join(got, ",") != strings.Join(want, ",") {
					t.Errorf("%s, limit %d (cursor from last photo: %v):\n got %v\nwant %v", v.name, limit, fromLast, got, want)
				}
			}
		}
	}
}

// A client that predates before_id sends the time alone. Its page starts
// strictly before that time, compared as it always was — including its
// quirks — so an old app behaves exactly as before the compound cursor.
func TestTimelineOldClientCursorIsTimeAlone(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	sameSecondLibrary(t, db)
	r := timelineRouter(t, db, "")

	ids := func(before string) string {
		page := getTimelinePage(t, r, "/api/photos?scope=all&view=all&limit=200&before="+url.QueryEscape(before), "")
		var s []string
		for _, p := range page.Photos {
			s = append(s, p.ID)
		}
		sort.Strings(s)
		return strings.Join(s, ",")
	}
	// Every photo of 12:00:05 sits at or after the cursor: none comes back.
	if got, want := ids("2026-07-01T12:00:05Z"), "c1,c2,c3,c4,m1,m2,m3,m4,other-c,s2,s3"; got != want {
		t.Errorf("before 12:00:05 = %s, want %s", got, want)
	}
	// Upload-time rows of the cursor's own second have always come back again
	// for a time-only cursor (created_at text sorts below the bound time).
	if got, want := ids("2026-07-01T12:00:03Z"), "c1,c2,c3,c4,m1,m2,m3,m4,other-c,s2,s3"; got != want {
		t.Errorf("before 12:00:03 = %s, want %s", got, want)
	}
	if got, want := ids("2026-07-01T12:00:01Z"), "m3,m4,s2,s3"; got != want {
		t.Errorf("before 12:00:01 = %s, want %s", got, want)
	}
}

// albumPage is one GET /api/albums/:id response.
type albumPage struct {
	Photos []struct {
		ID      string    `json:"id"`
		AddedAt time.Time `json:"added_at"`
	} `json:"photos"`
	NextCursor   string `json:"next_cursor"`
	NextBeforeID string `json:"next_before_id"`
}

// Adding photos to an album stores the whole batch in one second. An album
// page that ends inside that second must resume after its last photo, or the
// phone, which pages an album 100 at a time, shows the first 100 of a larger
// batch over and over and never the rest.
func TestAlbumPagingReturnsAWholeSameSecondBatchOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.SQL().Exec(`INSERT INTO shared_albums (id, name, created_by) VALUES ('al', 'trip', 'dev')`); err != nil {
		t.Fatalf("insert album: %v", err)
	}
	added := []struct{ id, at string }{
		{"n1", "2026-10-03 04:00:02"},
		{"b1", "2026-10-03 04:00:00"}, {"b2", "2026-10-03 04:00:00"}, {"b3", "2026-10-03 04:00:00"},
		{"b4", "2026-10-03 04:00:00"}, {"b5", "2026-10-03 04:00:00"}, {"b6", "2026-10-03 04:00:00"},
		{"o1", "2026-10-03 03:59:59"},
	}
	shot := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, a := range added {
		if err := db.CreatePhoto(&model.Photo{
			ID: a.id, Filename: a.id + ".jpg", MimeType: "image/jpeg", Size: 1,
			Checksum: a.id + "-sum", DeviceID: "phone-1", TakenAt: &shot,
		}); err != nil {
			t.Fatalf("CreatePhoto(%s) error = %v", a.id, err)
		}
		if _, err := db.SQL().Exec(`INSERT INTO shared_album_photos (album_id, photo_id, added_by, added_at) VALUES ('al', ?, 'dev', ?)`, a.id, a.at); err != nil {
			t.Fatalf("insert album photo: %v", err)
		}
	}
	ah := &AlbumHandler{db: db}
	r := gin.New()
	r.GET("/api/albums/:id", ah.Get)
	get := func(target string) albumPage {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d; body=%s", target, w.Code, w.Body.String())
		}
		var page albumPage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return page
	}

	var want []string
	for _, p := range get("/api/albums/al?limit=200").Photos {
		want = append(want, p.ID)
	}
	if len(want) != len(added) {
		t.Fatalf("one page holds %v, want all %d", want, len(added))
	}
	for limit := 1; limit <= 7; limit++ {
		var got []string
		target := fmt.Sprintf("/api/albums/al?limit=%d", limit)
		for n := 0; ; n++ {
			if n == 50 {
				t.Fatalf("limit %d: paging did not end; got %v", limit, got)
			}
			page := get(target)
			for _, p := range page.Photos {
				got = append(got, p.ID)
			}
			if page.NextCursor == "" {
				break
			}
			last := page.Photos[len(page.Photos)-1]
			if page.NextBeforeID != last.ID {
				t.Fatalf("next_before_id = %q, want %q", page.NextBeforeID, last.ID)
			}
			target = fmt.Sprintf("/api/albums/al?limit=%d&before=%s&before_id=%s", limit,
				url.QueryEscape(page.NextCursor), url.QueryEscape(page.NextBeforeID))
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("limit %d:\n got %v\nwant %v", limit, got, want)
		}
	}
}
