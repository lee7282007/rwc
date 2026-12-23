package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/timeline"
	"github.com/lee7282007/rwc/server/wechat"
)

// timelineStatusOf is GET /library/status from a loopback server whose MCP
// media carries tl (nil: no timeline).
func timelineStatusOf(t *testing.T, cfg *config.Config, tl mcp.Timeline) map[string]any {
	t.Helper()
	h := newLocalServer(cfg, mcp.Media{Timeline: tl}, nil, nil, nil).Handler
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/library/status"))
	var got map[string]any
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("/library/status = %d %s", rec.Code, rec.Body)
	}
	return got
}

// startTestTimeline is startTimeline as main calls it, without a photo
// library, stopped at cleanup; it waits for the first build.
func startTestTimeline(t *testing.T, cfg *config.Config, db *database.DB, users *personal.Store, faceRT *facesRuntime, wc *wechatHolder) *timelineRuntime {
	t.Helper()
	rt := startTimeline(context.Background(), cfg, db, users, nil, faceRT, wc)
	if rt == nil {
		t.Fatal("startTimeline returned no runtime")
	}
	t.Cleanup(rt.Stop)
	waitForFaces(t, "the timeline to be ready", func() bool { return rt.service().Status().State == timeline.StateReady })
	return rt
}

// timelineCount runs a one-integer query on the running index (reader handle).
func timelineCount(t *testing.T, rt *timelineRuntime, query string) int {
	t.Helper()
	var n int
	if err := rt.idx.ReadDB().QueryRow(query).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// The timeline starts on the node's state dir, builds its index, and
// /library/status carries its progress under "timeline" (contract §9.2).
func TestStartTimelineReportsItsStatus(t *testing.T) {
	cfg, db, _ := mainDBFixture(t, t.TempDir()) // p1: 2026-09-28 14:30:05 UTC, 22:30 in Shanghai
	if got := timelineStatusOf(t, cfg, nil); got["timeline"] != nil {
		t.Fatalf("status without a timeline = %v; want no timeline key", got)
	}
	rt := startTestTimeline(t, cfg, db, nil, nil, nil)
	if _, err := os.Stat(filepath.Join(cfg.StateDir(), timeline.IndexFile)); err != nil {
		t.Fatalf("no index in the state dir: %v", err)
	}
	got := timelineStatusOf(t, cfg, rt.tools())["timeline"]
	want := map[string]any{"state": "ready", "done_from": "", "reason": "", "days": float64(1), "trips": float64(0),
		"updated_at": got.(map[string]any)["updated_at"], "error": ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("timeline = %v, want %v", got, want)
	}
	if at, _ := got.(map[string]any)["updated_at"].(float64); at <= 0 {
		t.Fatalf("updated_at = %v, want the refresh time", got.(map[string]any)["updated_at"])
	}
	if n := timelineCount(t, rt, `SELECT count(*) FROM days WHERE day = '2026-09-28' AND photo_items = 1`); n != 1 {
		t.Fatal("p1's day is not in the index")
	}
}

// A new photo and a calendar sync reach the index through the hooks
// startTimeline sets (after PhotoDebounce).
func TestStartTimelineFollowsLibraryAndCalendarWrites(t *testing.T) {
	saved := timeline.PhotoDebounce
	timeline.PhotoDebounce = 50 * time.Millisecond
	t.Cleanup(func() { timeline.PhotoDebounce = saved })
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	users, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	rt := startTestTimeline(t, cfg, db, users, nil, nil)

	taken := time.Date(2026, 9, 20, 2, 0, 0, 0, time.UTC) // 10:00 in Shanghai
	if err := db.CreatePhoto(&model.Photo{ID: "p2", Filename: "IMG_4822.HEIC", MimeType: "image/heic", Size: 1,
		Checksum: "sum-p2", DeviceID: "d1", TakenAt: &taken, OwnerUserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	waitForFaces(t, "the new photo's day", func() bool {
		return timelineCount(t, rt, `SELECT count(*) FROM days WHERE day = '2026-09-20' AND photo_items = 1`) == 1
	})

	key := "CAL-1|EV-1|2026-09-30T06:00:00Z"
	if _, _, err := users.SaveEvents("u1", "6F1C2A9E-3B4D-4E5F-8A7B-9C0D1E2F3A4B", []personal.EventItem{{Key: key, FP: "fp-ev-1",
		CalendarID: "CAL-1", CalendarName: "工作", Title: "周会", Start: "2026-09-30T06:00:00Z", End: "2026-09-30T07:00:00Z",
		TimeZone: "Asia/Shanghai", Attendees: []personal.Attendee{}}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitForFaces(t, "the event's day", func() bool {
		return timelineCount(t, rt, `SELECT count(*) FROM days WHERE day = '2026-09-30' AND events = 1`) == 1
	})
}

// The index is copied to <data>/ai-index/timeline_index.db.
func TestTimelineSnapshotLandsInTheDataDir(t *testing.T) {
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	path := timelineSnapshotPath(cfg.DataDir)
	if want := filepath.Join(cfg.DataDir, "ai-index", "timeline_index.db"); path != want {
		t.Fatalf("timelineSnapshotPath = %s, want %s", path, want)
	}
	startTestTimeline(t, cfg, db, nil, nil, nil)
	waitForFaces(t, "the snapshot", func() bool { _, err := os.Stat(path); return err == nil })
	if n := faceIndexCount(t, path, `SELECT count(*) FROM sqlite_master WHERE name = 'days'`); n != 1 {
		t.Fatal("the snapshot holds no days table")
	}
}

// facesPeople says who is in each photo while the face index is there, and
// that 人物识别 is unavailable once it was deleted (or without faces).
func TestFacesPeopleReportsTheFacesService(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	faceRT, _ := statusRuntime(t, cfg, db, store)
	deleted := &atomic.Bool{}
	p := facesPeople{svc: faceRT.svc, deleted: deleted}
	if got, want := p.PeopleProgress(), (timeline.PeopleProgress{Available: true, Enabled: true, Done: 1, Total: 1}); got != want {
		t.Fatalf("PeopleProgress = %+v, want %+v", got, want)
	}
	if byPhoto, err := p.NamedPeopleByPhoto("u1"); err != nil || len(byPhoto) != 0 {
		t.Fatalf("NamedPeopleByPhoto = %v, %v; want nobody named", byPhoto, err)
	}
	deleted.Store(true)
	if got := p.PeopleProgress(); got != (timeline.PeopleProgress{}) {
		t.Fatalf("after the delete: %+v, want unavailable", got)
	}
	if got := (facesPeople{}).PeopleProgress(); got.Available {
		t.Fatal("no faces service, yet people are available")
	}
}

// Deleting the face index turns the timeline's people off: the hook marks
// facesPeople deleted and runs PeopleOff.
func TestStartTimelineTurnsPeopleOffWhenTheFaceIndexIsDeleted(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	faceRT, _ := statusRuntime(t, cfg, db, store)
	logs := captureFacesLog(t)
	rt := startTestTimeline(t, cfg, db, nil, faceRT, nil)
	people := func() string {
		var state string
		_ = rt.idx.ReadDB().QueryRow(`SELECT state FROM sources WHERE source = 'people'`).Scan(&state)
		return state
	}
	if got := people(); got != "ok" {
		t.Fatalf("people source before the delete = %q, want ok", got)
	}
	if _, err := faceRT.svc.DeleteIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForFaces(t, "the people source to turn off", func() bool { return people() == "off" })
	waitForFaces(t, "the people cleared line", func() bool { return strings.Contains(logs.String(), "timeline: people cleared") })
}

// timelineWechat: a nil holder is WeChat off; the switch is read once, at
// start; Starting and the store follow the holder; LastRunAt is the syncer's.
func TestTimelineWechatReadsTheHolder(t *testing.T) {
	cfg := &config.Config{WechatSyncEnabled: true}
	if got := timelineWechat(cfg, nil)(); got != (timeline.WechatState{}) {
		t.Fatalf("nil holder: %+v, want off", got)
	}
	h := &wechatHolder{}
	read := timelineWechat(cfg, h)
	cfg.WechatSyncEnabled = false // a later settings change applies at the next start, as for main
	if got := read(); got != (timeline.WechatState{On: true, Starting: true}) {
		t.Fatalf("starting: %+v", got)
	}
	h.set(nil)
	if got := read(); got != (timeline.WechatState{On: true}) {
		t.Fatalf("failed start: %+v", got)
	}

	ws, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	syncer := wechat.NewSyncer(ws, &wechat.Account{WxID: "wxid_test_self_1a2b", DBStorageDir: t.TempDir()}, t.TempDir())
	up := &wechatHolder{}
	up.set(&wechatRuntime{store: ws, syncer: syncer})
	read = timelineWechat(&config.Config{WechatSyncEnabled: true}, up)
	if got := read(); got != (timeline.WechatState{On: true, Store: ws}) {
		t.Fatalf("up, before the first pass: %+v", got)
	}
	if _, err := syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.LastRunAt.IsZero() || !got.LastRunAt.Equal(syncer.Status().LastRunAt) {
		t.Fatalf("up, after a pass: LastRunAt %v, want %v", got.LastRunAt, syncer.Status().LastRunAt)
	}
}

// Without a timeline nothing is added, and the runtime's methods are safe
// on nil (startTimeline returns nil when the index cannot be opened).
func TestStartTimelineIsOffWithoutItsIndex(t *testing.T) {
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RWC_STATE_DIR", filepath.Join(blocker, "state"))
	logs := captureFacesLog(t)
	rt := startTimeline(context.Background(), cfg, db, nil, nil, nil, nil)
	if rt != nil {
		rt.Stop()
		t.Fatal("startTimeline started without a state dir")
	}
	if !strings.Contains(logs.String(), "timeline: index off: ") {
		t.Fatalf("log = %q", logs.String())
	}
	rt.Stop()
	if rt.service() != nil || rt.tools() != nil {
		t.Fatal("a nil runtime has a service or tools")
	}
	payload := map[string]any{"ready": true}
	if got := withTimelineStatus(payload, rt.tools()); !reflect.DeepEqual(got, map[string]any{"ready": true}) {
		t.Fatalf("withTimelineStatus without a timeline = %v", got)
	}
}

// What the node logs about the timeline names no person, contact, chat or
// message text (contract §0 markers).
func TestTimelineRuntimeLogsNoNames(t *testing.T) {
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	cfg.WechatSyncEnabled = true
	users, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.ApplyPeopleChange("u1", time.Now(), personal.PeopleChange{Kind: "name", Summary: "起名：测试妈妈",
		Upsert: []personal.Person{{ID: "0b6f3c1e-8d2a-4f5b-9c7e-3a1d2e4f5a6b", Name: "测试妈妈"}}}); err != nil {
		t.Fatal(err)
	}
	ws, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	at := time.Date(2026, 9, 28, 13, 0, 0, 0, time.UTC)
	if _, err := ws.InsertMessages([]wechat.Message{
		{ChatID: "marker@chatroom", LocalID: 1, Sender: "wxid_test_marker", SentAt: at, Kind: "text", Text: "标记关键词"},
		{ChatID: "wxid_test_marker", LocalID: 1, Sender: "wxid_test_marker", SentAt: at, Kind: "text", Text: "标记关键词"},
	}); err != nil {
		t.Fatal(err)
	}
	h := &wechatHolder{}
	h.set(&wechatRuntime{store: ws, syncer: wechat.NewSyncer(ws, &wechat.Account{WxID: "wxid_test_self_1a2b", DBStorageDir: t.TempDir()}, t.TempDir())})
	logs := captureFacesLog(t)
	rt := startTestTimeline(t, cfg, db, users, nil, h)
	if n := timelineCount(t, rt, `SELECT count(*) FROM chat_days`); n != 2 {
		t.Fatalf("chat_days rows = %d, want 2", n)
	}
	// Status() reads ready as soon as BuildWechat has finished the state;
	// the Runner logs "build done in" after BuildWechat returns, and the
	// start plan then goes on with its checks and the first nightly
	// reconcile, which writes reconciled_at last. Wait for both, then stop
	// the runtime, so the log read below holds everything the start wrote.
	waitForFaces(t, "the build done line", func() bool { return strings.Contains(logs.String(), "timeline: build done in ") })
	waitForFaces(t, "the start plan to finish", func() bool {
		at, err := rt.idx.Meta(timeline.MetaReconciledAt)
		return err == nil && at != ""
	})
	rt.Stop()
	out := logs.String()
	for _, want := range []string{"timeline: on", "timeline: build done in "} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q", want)
		}
	}
	for _, marker := range []string{"测试妈妈", "wxid_test_marker", "marker@chatroom", "标记关键词"} {
		if strings.Contains(out, marker) {
			t.Errorf("the log names %q:\n%s", marker, out)
		}
	}
}

// The desktop restarts the node right after DeleteIndex, with the switch
// saved off. The restarted faces service has the wiped index and no
// grouping, so the people stay off with 人物识别已关闭 (D11), as they do
// when the switch goes off before the first grouping finished. Every
// refresh brings the sources rows up to date, whether or not a day changed
// (contract §7.9); here a photo backed up after the restart makes one.
func TestStartTimelineKeepsPeopleOffAfterTheRestart(t *testing.T) {
	saved := timeline.PhotoDebounce
	timeline.PhotoDebounce = 50 * time.Millisecond
	t.Cleanup(func() { timeline.PhotoDebounce = saved })
	cfg, db, store := faceNodeFixture(t)
	people := func(rt *timelineRuntime) (state, note string) {
		_ = rt.idx.ReadDB().QueryRow(`SELECT state, note FROM sources WHERE source = 'people'`).Scan(&state, &note)
		return state, note
	}
	faceRT := startTestFaces(t, cfg, db, store)
	rt := startTestTimeline(t, cfg, db, nil, faceRT, nil)
	if state, _ := people(rt); state != "ok" {
		t.Fatalf("people source with the switch on = %q, want ok", state)
	}
	if _, err := faceRT.service().DeleteIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForFaces(t, "the people source to turn off", func() bool { state, _ := people(rt); return state == "off" })
	rt.Stop()
	faceRT.Stop()

	cfg.FaceRecognitionOff = true // saved by the desktop before the delete
	logs := captureFacesLog(t)
	faceRT = startTestFaces(t, cfg, db, store)
	if got := (facesPeople{svc: faceRT.service()}).PeopleProgress(); got != (timeline.PeopleProgress{}) {
		t.Fatalf("after the restart: %+v, want unavailable", got)
	}
	rt = startTestTimeline(t, cfg, db, nil, faceRT, nil)
	taken := time.Date(2026, 9, 20, 2, 0, 0, 0, time.UTC) // 10:00 in Shanghai
	if err := db.CreatePhoto(&model.Photo{ID: "p2", Filename: "IMG_4822.HEIC", MimeType: "image/heic", Size: 1,
		Checksum: "sum-p2", DeviceID: "d1", TakenAt: &taken, OwnerUserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	waitForFaces(t, "the new photo's refresh", func() bool { return strings.Contains(logs.String(), "timeline: refresh: 1 days changed in ") })
	if state, note := people(rt); state != "off" || note != "人物识别已关闭" {
		t.Fatalf("people source after the restart = %q %q, want off 人物识别已关闭", state, note)
	}
}
